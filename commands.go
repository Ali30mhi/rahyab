package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

func runDoctor(o options) error {
	fmt.Println("Checking access (nothing will be changed)...")
	c := newClient(o.timeout)
	type check struct {
		name, url string
		anyAnswer bool // Iranian mirror: any HTTP answer means it's reachable
	}
	checks := []check{
		{"PyPI (pip)", "https://pypi.org/simple/pip/", false},
		{"npm registry", "https://registry.npmjs.org/-/ping", false},
		{"Go proxy", "https://proxy.golang.org/golang.org/x/text/@latest", false},
		{"Docker Hub (pull)", upstream["docker"].URL, false},
		{"GitHub", "https://github.com/", false},
		{"Google", "https://www.google.com/", false},
	}
	host := domesticHost()
	if host != "" {
		checks = append(checks, check{"Iranian mirror (" + host + ")", "https://" + host + "/", true})
	}
	type row struct{ name, verdict, lat string }
	rows := make([]row, len(checks))
	var wg sync.WaitGroup
	for i, ch := range checks {
		wg.Add(1)
		go func(i int, ch check) {
			defer wg.Done()
			var code int
			var d time.Duration
			var err error
			if ch.url == upstream["docker"].URL {
				// A 401 from /v2/ isn't enough: a pull also needs a token and a manifest.
				code, d, err = probeDocker(c, ch.url)
			} else {
				code, _, d, err = httpGet(c, ch.url, "")
			}
			r := row{name: ch.name, lat: d.Round(time.Millisecond).String()}
			switch {
			case err != nil:
				r.verdict = badMark() + " " + shortErr(err)
			case ch.anyAnswer || code < 400:
				r.verdict = okMark() + " ok"
			case code == 403 || code == 451:
				r.verdict = badMark() + fmt.Sprintf(" HTTP %d (blocked)", code)
			default:
				r.verdict = warnMark() + fmt.Sprintf(" HTTP %d", code)
			}
			rows[i] = r
		}(i, ch)
	}
	wg.Wait()
	var table [][]string
	for _, r := range rows {
		table = append(table, []string{r.name, r.verdict, gray(r.lat)})
	}
	printTable(os.Stdout, "  ", table)

	if host != "" && !dnsWorks(host) {
		fmt.Println("\n  " + dnsHint)
	}
	if !intlUp() {
		fmt.Println("\nInternational internet looks down: `rahyab fix` will use Iranian mirrors only.")
	}
	for _, t := range toolOrder {
		if ov := envOverride(t); ov != "" {
			fmt.Printf("\nnote: %s is set in your environment; it overrides %s's config file.\n", ov, t)
		}
	}
	fmt.Println("\nRun `rahyab fix` to switch your tools to the best working mirror.")
	return nil
}

// plan is one tool's probe results: gathered for all tools in parallel,
// then shown and applied one tool at a time.
type plan struct {
	tool, kind, codename string
	ad                   adapter
	official             Mirror
	res                  []Result
	err                  error
}

// checkTools catches typos before anything is probed or restored.
func checkTools(tools []string) error {
	for _, t := range tools {
		if _, ok := adapters[t]; !ok {
			return fmt.Errorf("unknown tool %q (use: %s)", t, strings.Join(toolOrder, ", "))
		}
	}
	return nil
}

func runFix(o options) error {
	if err := checkTools(o.tools); err != nil {
		return err
	}
	ml, err := loadMirrors(o.mirrors, o.offline, o.timeout)
	if err != nil {
		return err
	}
	noteAptMirrors(ml)

	implicit := len(o.tools) == 0
	tools := o.tools
	if implicit {
		for _, t := range toolOrder {
			if adapters[t].available() == nil {
				tools = append(tools, t)
			}
		}
		if len(tools) == 0 {
			return fmt.Errorf("none of %s found", strings.Join(toolOrder, ", "))
		}
	}

	// pip/npm/go settings are per-user, docker/apt are system-wide. With no
	// tools named, `rahyab fix` does the first group and `sudo rahyab fix`
	// the second, so neither ends up configured for the wrong account.
	changes := !o.dryRun && !o.print
	sudoUser := isRoot() && os.Getenv("SUDO_USER") != ""
	var todo, needSudo, skippedUser []string
	for _, t := range tools {
		if implicit && changes {
			if isSystemTool(t) && needRoot() != nil {
				needSudo = append(needSudo, t)
				continue
			}
			if sudoUser && !isSystemTool(t) {
				skippedUser = append(skippedUser, t)
				continue
			}
		}
		if !implicit && changes && sudoUser && !isSystemTool(t) {
			fmt.Printf("note: running with sudo, so %s will be set up for root, not for you.\n", t)
		}
		todo = append(todo, t)
	}

	failed := false
	if len(todo) > 0 {
		online := intlUp()
		if !online {
			fmt.Println("International internet looks down: skipping official sources, using Iranian mirrors only.")
		}
		// Probe all tools at once: during a shutdown every dead mirror costs
		// a full timeout, and going tool by tool would add those up.
		c := newClient(o.timeout)
		plans := make([]plan, len(todo))
		total := 0
		for _, t := range todo {
			total += 2 + len(ml[adapters[t].kind]) // official + mirrors; apt's kind is a guess
		}
		prog := startProgress("testing mirrors", total)
		var wg sync.WaitGroup
		for i, t := range todo {
			wg.Add(1)
			go func(i int, t string) {
				defer wg.Done()
				plans[i] = prepare(c, o, ml, t, online)
			}(i, t)
		}
		wg.Wait()
		prog.finish()
		for _, p := range plans {
			if err := apply(o, p, online); err != nil {
				fmt.Printf("  %s: %v\n", p.tool, err)
				failed = true
			}
		}
	}

	if len(needSudo) > 0 {
		fmt.Printf("\n%s change system files: run `sudo rahyab fix` for them.\n", strings.Join(needSudo, " and "))
	}
	if len(skippedUser) > 0 {
		fmt.Printf("\nskipped %s under sudo (they're per-user): run `rahyab fix` without sudo.\n", strings.Join(skippedUser, ", "))
	}
	if failed {
		return errors.New("some tools could not be fixed (see above)")
	}
	return nil
}

func prepare(c *http.Client, o options, ml MirrorList, tool string, online bool) plan {
	p := plan{tool: tool}
	ad, ok := adapters[tool]
	if !ok {
		p.err = fmt.Errorf("unknown tool (use: %s)", strings.Join(toolOrder, ", "))
		return p
	}
	p.ad = ad
	// --print is for other machines (e.g. a Dockerfile), so the tool
	// doesn't have to be installed here.
	if !o.print {
		if err := ad.available(); err != nil {
			p.err = err
			return p
		}
	}
	p.kind = ad.kind
	if ad.detect != nil {
		kind, ctx, err := ad.detect(o.print)
		if err != nil {
			p.err = err
			return p
		}
		p.kind, p.codename = kind, ctx
	}
	p.official = officialFor(tool, p.kind)
	list := ml[p.kind]
	if online {
		list = append([]Mirror{p.official}, list...)
	}
	p.res = probeAll(c, p.kind, list, p.codename)
	if !online {
		p.res = append(p.res, Result{Mirror: p.official, Status: "skipped (no international internet)", Skipped: true})
		if p.kind == "go" {
			preferSumDB(p.res)
		}
	}
	return p
}

func apply(o options, p plan, online bool) error {
	if p.err != nil {
		return p.err
	}
	printResults(p.tool, p.res)
	best := p.res[0]
	if !best.OK {
		if allDNSFailed(p.res) {
			fmt.Println("  " + dnsHint)
		}
		return fmt.Errorf("no working mirror right now; try again later or pass --mirrors=FILE")
	}

	var urls []string
	if p.kind == "docker" {
		// Docker Hub isn't a mirror: "use the official one" means no registry-mirrors.
		if best.URL != p.official.URL {
			urls = pick(p.res, p.ad.keep, p.official.URL)
		}
	} else {
		urls = pick(p.res, p.ad.keep, "")
	}

	if o.print {
		fmt.Println(p.ad.printCmd(urls))
		shutdownNotes(p, best, online)
		return nil
	}
	if cur := p.ad.current(); !(p.tool == "apt" && cur == "") && sameURL(cur, best.URL, p.official.URL) {
		fmt.Printf("  %s already using the best option (%s)\n", okMark(), best.Name)
		shutdownNotes(p, best, online)
		return nil
	}
	if ov := envOverride(p.tool); ov != "" {
		return fmt.Errorf("%s is set in your environment and overrides the config file; remove it from your shell profile, then run this again", ov)
	}
	fmt.Printf("  → best: %s  %s\n", best.Name, best.URL)
	if len(urls) > 1 {
		fmt.Printf("    fallback: %s\n", strings.Join(urls[1:], ", "))
	}
	shutdownNotes(p, best, online)
	if o.dryRun {
		fmt.Println("  (dry run, nothing changed)")
		return nil
	}
	if !confirm(o, fmt.Sprintf("  switch %s to %s?", p.tool, best.Name)) {
		return nil
	}
	return applyChange(p.tool, p.ad, urls)
}

func runStatus(o options) error {
	if err := checkTools(o.tools); err != nil {
		return err
	}
	var rows [][]string
	for _, t := range toolOrder {
		if len(o.tools) > 0 && !contains(o.tools, t) {
			continue
		}
		ad := adapters[t]
		var val string
		switch {
		case ad.available() != nil:
			val = gray("not installed")
		case t == "apt" && ad.current() == "":
			val = "(main archive not recognized, see /etc/apt/sources.list.d)"
		default:
			val = ad.current()
			if val == "" {
				val = gray("(default)")
			}
		}
		if ov := envOverride(t); ov != "" {
			val += "   " + yellow("[overridden by "+ov+"]")
		}
		rows = append(rows, []string{bold(t), val})
	}
	printTable(os.Stdout, "  ", rows)

	var names []string
	for _, sys := range stateStores() {
		st, err := loadState(sys)
		if err != nil {
			fmt.Println("warning:", err)
			continue
		}
		for k := range st {
			names = append(names, k)
		}
	}
	if len(names) > 0 {
		sort.Strings(names)
		fmt.Printf("\nChanged by rahyab: %s. Run `rahyab undo` to restore.\n", strings.Join(names, ", "))
	}
	return nil
}

func runUndo(o options) error {
	if err := checkTools(o.tools); err != nil {
		return err
	}
	found, failed := false, false
	for _, sys := range stateStores() {
		st, err := loadState(sys)
		if err != nil {
			return err
		}
		canWrite := !sys || needRoot() == nil
		changed := false
		for _, t := range toolOrder {
			ch, ok := st[t]
			if !ok || (len(o.tools) > 0 && !contains(o.tools, t)) {
				continue
			}
			found = true
			ad := adapters[t]
			if !canWrite {
				fmt.Printf("  %s was changed with sudo; run: sudo rahyab undo %s\n", t, t)
				continue
			}
			// Don't clobber a setting the user changed by hand after rahyab.
			if ch.Set != nil && !o.force {
				if cur := ad.current(); normURL(cur) != normURL(*ch.Set) {
					fmt.Printf("  %s %s was changed after rahyab (now %q); skipped. Use --force to restore it anyway.\n", warnMark(), t, cur)
					continue
				}
			}
			if o.dryRun {
				fmt.Printf("  would restore %s\n", t)
				continue
			}
			if err := ad.restore(ch.Prev, ch.Had); err != nil {
				fmt.Printf("  %s %s: %v\n", badMark(), t, err)
				failed = true
				continue
			}
			delete(st, t)
			changed = true
			fmt.Printf("  %s %s restored\n", okMark(), t)
		}
		if changed {
			if err := saveState(sys, st); err != nil {
				return err
			}
		}
	}
	if !found {
		fmt.Println("Nothing to undo.")
	}
	if failed {
		return errors.New("some settings could not be restored (see above)")
	}
	return nil
}

func detectApt() (kind, codename string, err error) {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "", "", err
	}
	kv := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[k] = strings.Trim(v, `"'`)
		}
	}
	like := kv["ID"] + " " + kv["ID_LIKE"]
	switch {
	case kv["UBUNTU_CODENAME"] != "":
		kind, codename = "ubuntu", kv["UBUNTU_CODENAME"]
	case strings.Contains(like, "ubuntu"):
		kind, codename = "ubuntu", kv["VERSION_CODENAME"]
	case strings.Contains(like, "debian"):
		kind, codename = "debian", kv["VERSION_CODENAME"]
	default:
		return "", "", fmt.Errorf("unsupported distro %q", kv["ID"])
	}
	if codename == "" {
		return "", "", fmt.Errorf("couldn't detect release codename")
	}
	// Ubuntu on ARM etc. lives on ports.ubuntu.com, which these mirrors don't carry.
	if kind == "ubuntu" && runtime.GOARCH != "amd64" && runtime.GOARCH != "386" {
		return "", "", fmt.Errorf("ubuntu on %s uses ports.ubuntu.com, which these mirrors don't carry", runtime.GOARCH)
	}
	return kind, codename, nil
}

// normURL reduces a setting to its first URL without scheme or trailing
// slash, so "https://a/|https://b,direct" compares equal to "http://a".
func normURL(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexAny(s, ",|"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	return strings.TrimRight(s, "/")
}

func sameURL(cur, best, official string) bool {
	if strings.TrimSpace(cur) == "" {
		cur = official
	}
	return normURL(cur) == normURL(best)
}

func isRoot() bool {
	return runtime.GOOS != "windows" && os.Geteuid() == 0
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// runMirrors lists the known mirrors per tool; with --test it probes them
// too. Either way nothing is changed.
func runMirrors(o options) error {
	if err := checkTools(o.tools); err != nil {
		return err
	}
	ml, err := loadMirrors(o.mirrors, o.offline, o.timeout)
	if err != nil {
		return err
	}
	tools := o.tools
	if len(tools) == 0 {
		tools = toolOrder
	}

	// Tools that share a registry (pip and uv, npm/pnpm/yarn) share a list.
	type group struct {
		kind, ctx string
		tools     []string
	}
	var groups []*group
	byKind := map[string]*group{}
	add := func(kind, ctx, tool string) {
		if g, ok := byKind[kind]; ok {
			if !contains(g.tools, tool) {
				g.tools = append(g.tools, tool)
			}
			return
		}
		g := &group{kind: kind, ctx: ctx, tools: []string{tool}}
		byKind[kind] = g
		groups = append(groups, g)
	}
	for _, t := range tools {
		ad := adapters[t]
		if ad.detect == nil {
			add(ad.kind, "", t)
			continue
		}
		if kind, ctx, err := ad.detect(true); err == nil {
			add(kind, ctx, t)
		} else if t == "apt" {
			// Not on Debian/Ubuntu here: show both lists.
			add("ubuntu", "", t)
			add("debian", "", t)
		}
	}

	if !o.test {
		for _, g := range groups {
			fmt.Printf("\n%s\n", bold("== "+strings.Join(g.tools, ", ")+" ("+g.kind+") =="))
			rows := [][]string{{gray(upstream[g.kind].Name), gray(upstream[g.kind].URL)}}
			for _, m := range ml[g.kind] {
				rows = append(rows, []string{m.Name, m.URL})
			}
			printTable(os.Stdout, "  ", rows)
		}
		fmt.Println("\nAdd --test to check which ones work from here (changes nothing).")
		return nil
	}

	c := newClient(o.timeout)
	total := 0
	for _, g := range groups {
		if g.ctx == "" && (g.kind == "ubuntu" || g.kind == "debian") {
			continue
		}
		total += 1 + len(ml[g.kind])
	}
	prog := startProgress("testing mirrors", total)
	results := make([][]Result, len(groups))
	var wg sync.WaitGroup
	for i, g := range groups {
		if g.ctx == "" && (g.kind == "ubuntu" || g.kind == "debian") {
			continue // needs a release codename to probe
		}
		wg.Add(1)
		go func(i int, g *group) {
			defer wg.Done()
			list := append([]Mirror{upstream[g.kind]}, ml[g.kind]...)
			results[i] = probeAll(c, g.kind, list, g.ctx)
		}(i, g)
	}
	wg.Wait()
	prog.finish()
	for i, g := range groups {
		title := strings.Join(g.tools, ", ") + " (" + g.kind + ")"
		if results[i] == nil {
			fmt.Printf("\n%s\n  can't test from here: not a %s system\n", bold("== "+title+" =="), g.kind)
			continue
		}
		printResults(title, results[i])
	}
	return nil
}
