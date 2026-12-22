package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

var version = "dev"

// One shared reader, so piped input (e.g. `yes | rahyab fix`) isn't lost between questions.
var stdin = bufio.NewReader(os.Stdin)

// textOut is where text for people goes. With --print and --json stdout carries
// only the commands or the JSON, and everything else moves to stderr.
var textOut io.Writer = os.Stdout

type options struct {
	yes     bool
	dryRun  bool
	print   bool
	force   bool
	offline bool
	help    bool
	test    bool
	json    bool
	timeout time.Duration
	mirrors string
	tools   []string
}

const usage = `rahyab - fix package downloads in Iran with one command

Usage:
  rahyab doctor              check what is blocked (changes nothing)
  rahyab fix [tool...]       test mirrors and switch to the best one
  rahyab status              show current settings
  rahyab undo [tool...]      restore what rahyab changed
  rahyab mirrors [tool...]   list known mirrors (--test to probe them, changes nothing)
  rahyab completion SHELL    print shell completion (bash, zsh, fish, powershell)
  rahyab version

Tools:
  pip uv npm pnpm yarn go composer    your user settings, no sudo
  docker apt apk pacman               system settings, need sudo (Linux)
  With no tools named, every installed one is used.

Flags:
  -y, --yes          don't ask for confirmation
  --dry-run          show what would change, change nothing
  --print            print the commands instead of running them (scripts, Dockerfiles);
                     only the commands go to stdout
  --force            undo: restore even if you changed the setting yourself since
  --no-proxy         ignore the proxy/VPN and test the direct connection
  --offline          don't fetch the latest mirror list, use the built-in or cached one
  --timeout=10s      timeout per request (--timeout 10s and --timeout 10 work too)
  --mirrors=FILE     use a custom mirrors.json
  --json             doctor, status, mirrors: machine-readable output
  --no-color         plain output (also: NO_COLOR=1)

Examples:
  rahyab doctor
  rahyab fix                       pip, npm, go... for you
  sudo rahyab fix                  docker and apt for the whole system
  rahyab fix pip apt --print       commands to paste into a Dockerfile
  rahyab undo npm
`

// valueFlags take the next argument as their value when written without "=".
var valueFlags = map[string]bool{"--timeout": true, "--mirrors": true}

// splitCommand finds the command among the arguments, so flags can come
// before it too: `rahyab --no-proxy doctor` works like `rahyab doctor --no-proxy`.
func splitCommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if valueFlags[a] {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			rest := append(append([]string{}, args[:i]...), args[i+1:]...)
			return a, rest
		}
	}
	// No command: `rahyab --version`, `rahyab -h` and the like.
	for _, a := range args {
		switch a {
		case "-v", "--version":
			return "version", nil
		case "-h", "--help":
			return "help", nil
		}
	}
	return "", args
}

func parseArgs(args []string) (options, error) {
	o := options{timeout: 10 * time.Second}
	for i := 0; i < len(args); i++ {
		a := args[i]
		// "--timeout 5s" means the same as "--timeout=5s".
		if valueFlags[a] {
			if i+1 >= len(args) {
				return o, fmt.Errorf("%s needs a value", a)
			}
			i++
			a += "=" + args[i]
		}
		switch {
		case a == "-h" || a == "--help":
			o.help = true
		case a == "-y" || a == "--yes":
			o.yes = true
		case a == "--no-proxy":
			noProxy = true
		case a == "--no-color":
			colorOn = false
		case a == "--dry-run":
			o.dryRun = true
		case a == "--print":
			o.print = true
		case a == "--force":
			o.force = true
		case a == "--offline":
			o.offline = true
		case a == "--json":
			o.json = true
		case a == "--test":
			o.test = true
		case strings.HasPrefix(a, "--timeout="):
			d, err := parseTimeout(strings.TrimPrefix(a, "--timeout="))
			if err != nil {
				return o, err
			}
			o.timeout = d
		case strings.HasPrefix(a, "--mirrors="):
			o.mirrors = strings.TrimPrefix(a, "--mirrors=")
			if o.mirrors == "" {
				return o, fmt.Errorf("--mirrors needs a file")
			}
		case strings.HasPrefix(a, "-"):
			return o, fmt.Errorf("unknown flag %s (see rahyab --help)", a)
		default:
			if t := strings.ToLower(a); !contains(o.tools, t) {
				o.tools = append(o.tools, t)
			}
		}
	}
	return o, nil
}

// parseTimeout accepts Go durations ("5s", "1m") and plain seconds ("5").
func parseTimeout(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		n, nerr := strconv.Atoi(s)
		if nerr != nil {
			return 0, fmt.Errorf("bad --timeout %q: use e.g. 10s or 1m", s)
		}
		d = time.Duration(n) * time.Second
	}
	if d <= 0 {
		return 0, fmt.Errorf("--timeout must be greater than zero")
	}
	return d, nil
}

// buildVersion reports the module version for `go install ...@v1.2.3`
// builds, which don't get -X main.version from the release workflow.
func buildVersion() string {
	if version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return version
}

func main() {
	initColor()
	version = buildVersion()
	cmd, rest := splitCommand(os.Args[1:])
	if cmd == "" {
		fmt.Print(usage)
		os.Exit(2)
	}
	o, err := parseArgs(rest)
	if err != nil {
		fail(err, 2)
	}
	if o.help || cmd == "help" {
		fmt.Print(usage)
		return
	}
	if o.json {
		switch cmd {
		case "doctor", "status", "mirrors", "list":
		default:
			fail(fmt.Errorf("--json works with doctor, status and mirrors, not %s", cmd), 2)
		}
	}
	if o.json || o.print {
		textOut = os.Stderr
	}
	switch cmd {
	case "doctor":
		err = runDoctor(o)
	case "fix":
		err = runFix(o)
	case "status":
		err = runStatus(o)
	case "undo":
		err = runUndo(o)
	case "mirrors", "list":
		err = runMirrors(o)
	case "completion":
		err = runCompletion(o.tools)
	case "version":
		fmt.Println("rahyab", version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fail(err, 1)
	}
}

func fail(err error, code int) {
	fmt.Fprintln(os.Stderr, red("error:"), err)
	os.Exit(code)
}

func confirm(o options, question string) bool {
	if o.yes {
		return true
	}
	fmt.Fprintf(textOut, "%s [y/N] ", question)
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		// No terminal and nothing piped in: end the prompt line, answer no.
		fmt.Fprintln(textOut)
	}
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}
