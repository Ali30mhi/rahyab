package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// ---- color ----

// colorOn is decided once at start: a terminal, NO_COLOR unset, TERM not
// "dumb". FORCE_COLOR / CLICOLOR_FORCE turn it on for pipes (e.g. CI logs).
var colorOn bool

func initColor() {
	colorOn = wantColor(os.Getenv, isTerminal(os.Stdout))
	if colorOn && !enableVT() {
		colorOn = false
	}
}

func wantColor(getenv func(string) string, tty bool) bool {
	if getenv("NO_COLOR") != "" {
		return false
	}
	if getenv("FORCE_COLOR") != "" || getenv("CLICOLOR_FORCE") != "" {
		return true
	}
	return tty && getenv("TERM") != "dumb"
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func paint(code, s string) string {
	if !colorOn || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func green(s string) string  { return paint("32", s) }
func red(s string) string    { return paint("31", s) }
func yellow(s string) string { return paint("33", s) }
func cyan(s string) string   { return paint("36", s) }
func gray(s string) string   { return paint("90", s) }
func bold(s string) string   { return paint("1", s) }

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

// visibleWidth is the width on screen: escape codes take no room.
func visibleWidth(s string) int {
	return utf8.RuneCountInString(ansiRe.ReplaceAllString(s, ""))
}

// ---- tables ----

// printTable aligns columns by what is visible, so colored cells line up
// (text/tabwriter counts escape codes as characters).
func printTable(w io.Writer, indent string, rows [][]string) {
	var widths []int
	for _, r := range rows {
		for i, c := range r {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			if n := visibleWidth(c); n > widths[i] {
				widths[i] = n
			}
		}
	}
	for _, r := range rows {
		var b strings.Builder
		b.WriteString(indent)
		for i, c := range r {
			b.WriteString(c)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-visibleWidth(c)+2))
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

// ---- progress ----

// progress shows a spinner with a counter on stderr while mirrors are
// probed, so a slow run during a shutdown doesn't look frozen. It only
// draws on a terminal; in pipes and CI logs it stays silent.
type progress struct {
	label       string
	total, done int64
	stop        chan struct{}
	wg          sync.WaitGroup
}

var (
	activeMu sync.Mutex
	active   *progress
)

func startProgress(label string, total int) *progress {
	p := &progress{label: label, total: int64(total), stop: make(chan struct{})}
	if !isTerminal(os.Stderr) || os.Getenv("TERM") == "dumb" || total == 0 {
		return p
	}
	activeMu.Lock()
	active = p
	activeMu.Unlock()
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			fmt.Fprintf(os.Stderr, "\r%s %s (%d/%d)\x1b[K", cyan(frames[i%len(frames)]), p.label,
				atomic.LoadInt64(&p.done), p.total)
			select {
			case <-p.stop:
				fmt.Fprint(os.Stderr, "\r\x1b[K")
				return
			case <-t.C:
			}
		}
	}()
	return p
}

func (p *progress) finish() {
	activeMu.Lock()
	if active == p {
		active = nil
	}
	activeMu.Unlock()
	close(p.stop)
	p.wg.Wait()
}

// tick counts one finished mirror for whichever progress is showing.
func tick() {
	activeMu.Lock()
	p := active
	activeMu.Unlock()
	if p != nil {
		atomic.AddInt64(&p.done, 1)
	}
}

// ---- marks ----

func okMark() string   { return green("✓") }
func badMark() string  { return red("✗") }
func warnMark() string { return yellow("!") }
