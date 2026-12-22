package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// doctorCheck is one line of `rahyab doctor`.
type doctorCheck struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	OK        bool   `json:"ok"`
	HTTP      int    `json:"http_status,omitempty"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`

	domestic bool // Iranian mirror: any HTTP answer means it's reachable
}

type doctorReport struct {
	Version       string            `json:"version"`
	International bool              `json:"international"`
	DNS           bool              `json:"dns"`
	Checks        []doctorCheck     `json:"checks"`
	Overrides     map[string]string `json:"env_overrides"`
}

func (ch *doctorCheck) run(c *http.Client) {
	var code int
	var d time.Duration
	var err error
	if ch.URL == upstream["docker"].URL {
		// A 401 from /v2/ isn't enough: a pull also needs a token and a manifest.
		code, d, err = probeDocker(c, ch.URL)
	} else {
		code, _, d, err = httpGet(c, ch.URL, "")
	}
	ch.HTTP, ch.LatencyMS = code, d.Milliseconds()
	if err != nil {
		ch.Error = shortErr(err)
		return
	}
	ch.OK = ch.domestic || code < 400
}

func (ch doctorCheck) verdict() string {
	switch {
	case ch.Error != "":
		return badMark() + " " + ch.Error
	case ch.OK:
		return okMark() + " ok"
	case ch.HTTP == 403 || ch.HTTP == 451:
		return badMark() + fmt.Sprintf(" HTTP %d (blocked)", ch.HTTP)
	}
	return warnMark() + fmt.Sprintf(" HTTP %d", ch.HTTP)
}

func runDoctor(o options) error {
	fmt.Fprintln(textOut, "Checking access (nothing will be changed)...")
	c := newClient(o.timeout)
	rep := doctorReport{
		Version: version,
		DNS:     true,
		Checks: []doctorCheck{
			{Name: "PyPI (pip)", URL: "https://pypi.org/simple/pip/"},
			{Name: "npm registry", URL: "https://registry.npmjs.org/-/ping"},
			{Name: "Go proxy", URL: "https://proxy.golang.org/golang.org/x/text/@latest"},
			{Name: "Packagist (composer)", URL: "https://repo.packagist.org/packages.json"},
			{Name: "Docker Hub (pull)", URL: upstream["docker"].URL},
			{Name: "GitHub", URL: "https://github.com/"},
			{Name: "Google", URL: "https://www.google.com/"},
		},
		Overrides: map[string]string{},
	}
	host := domesticHost()
	if host != "" {
		rep.Checks = append(rep.Checks, doctorCheck{
			Name: "Iranian mirror (" + host + ")", URL: "https://" + host + "/", domestic: true})
	}
	prog := startProgress("checking", len(rep.Checks))
	var wg sync.WaitGroup
	for i := range rep.Checks {
		wg.Add(1)
		go func(ch *doctorCheck) {
			defer wg.Done()
			defer tick()
			ch.run(c)
		}(&rep.Checks[i])
	}
	wg.Wait()
	prog.finish()
	if host != "" && (noProxy || !usingProxy()) { // behind a proxy, the proxy resolves names
		rep.DNS = dnsWorks(host)
	}
	rep.International = intlUp()
	for _, t := range toolOrder {
		if ov := envOverride(t); ov != "" {
			rep.Overrides[t] = ov
		}
	}
	if o.json {
		return printJSON(rep)
	}

	var table [][]string
	for _, ch := range rep.Checks {
		lat := (time.Duration(ch.LatencyMS) * time.Millisecond).String()
		table = append(table, []string{ch.Name, ch.verdict(), gray(lat)})
	}
	printTable(textOut, "  ", table)
	if !rep.DNS {
		fmt.Fprintln(textOut, "\n  "+dnsHint)
	}
	if !rep.International {
		fmt.Fprintln(textOut, "\nInternational internet looks down: `rahyab fix` will use Iranian mirrors only.")
	}
	for _, t := range toolOrder {
		if ov := rep.Overrides[t]; ov != "" {
			fmt.Fprintf(textOut, "\nnote: %s is set in your environment; it overrides %s's config file.\n", ov, t)
		}
	}
	fmt.Fprintln(textOut, "\nRun `rahyab fix` to switch your tools to the best working mirror.")
	return nil
}

// printJSON writes to stdout even though text output is on stderr then.
func printJSON(v interface{}) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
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
		// Named explicitly but not root: say so now, not after testing mirrors.
		if !implicit && changes && isSystemTool(t) && adapters[t].available() == nil && needRoot() != nil {
			needSudo = append(needSudo, t)
			continue
		}
		if !implicit && changes && sudoUser && !isSystemTool(t) {
			fmt.Fprintf(textOut, "note: running with sudo, so %s will be set up for root, not for you.\n", t)
		}
		todo = append(todo, t)
	}

	failed := false
	if len(todo) > 0 {
		online := intlUp()
		if !online {
			fmt.Fprintln(textOut, "International internet looks down: skipping official sources, using Iranian mirrors only.")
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
				fmt.Fprintf(textOut, "  %s: %v\n", p.tool, err)
				failed = true
			}
		}
	}

	if len(needSudo) > 0 {
		cmd := "sudo rahyab fix"
		if !implicit {
			cmd += " " + strings.Join(needSudo, " ")
		}
		fmt.Fprintf(textOut, "\nSystem settings need root (%s): run `%s`.\n", strings.Join(needSudo, ", "), cmd)
	}
	if len(skippedUser) > 0 {
		fmt.Fprintf(textOut, "\nskipped %s under sudo (they're per-user): run `rahyab fix` without sudo.\n", strings.Join(skippedUser, ", "))
	}
	if failed {
		return errors.New("some tools could not be fixed (see above)")
	}
	if len(needSudo) > 0 && !implicit {
		return errors.New("needs root (see above)")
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
	if p.kind == "docker" {
		preferPlainHosts(p.res)
	}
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
			fmt.Fprintln(textOut, "  "+dnsHint)
		}
		return fmt.Errorf("no working mirror right now; try again later or pass --mirrors=FILE")
	}

	var urls []string
	if p.kind == "docker" {
		// Docker Hub isn't a mirror: "use the official one" means no registry-mirrors.
		if best.URL != p.official.URL {
			urls = dropPathMirrors(pick(p.res, len(p.res), p.official.URL))
			if len(urls) > p.ad.keep {
				urls = urls[:p.ad.keep]
			}
		}
	} else {
		urls = pick(p.res, p.ad.keep, "")
	}

	if o.print {
		fmt.Println(p.ad.printCmd(urls)) // stdout, unlike everything else
		shutdownNotes(p, best, online)
		return nil
	}
	if cur := p.ad.current(); (p.tool != "apt" || cur != "") && sameURL(cur, best.URL, p.official.URL) {
		fmt.Fprintf(textOut, "  %s already using the best option (%s)\n", okMark(), best.Name)
		shutdownNotes(p, best, online)
		return nil
	}
	if ov := envOverride(p.tool); ov != "" {
		return fmt.Errorf("%s is set in your environment and overrides the config file; remove it from your shell profile, then run this again", ov)
	}
	fmt.Fprintf(textOut, "  → best: %s  %s\n", best.Name, best.URL)
	if len(urls) > 1 {
		fmt.Fprintf(textOut, "    fallback: %s\n", strings.Join(urls[1:], ", "))
	}
	shutdownNotes(p, best, online)
	if o.dryRun {
		fmt.Fprintln(textOut, "  (dry run, nothing changed)")
		return nil
	}
	if !confirm(o, fmt.Sprintf("  switch %s to %s?", p.tool, best.Name)) {
		fmt.Fprintln(textOut, "  not changed")
		return nil
	}
	return applyChange(p.tool, p.ad, urls)
}

// toolStatus is one line of `rahyab status`.
type toolStatus struct {
	Tool       string `json:"tool"`
	Installed  bool   `json:"installed"`
	Current    string `json:"current,omitempty"` // empty: the tool's default
	Overridden string `json:"overridden_by,omitempty"`
	Changed    bool   `json:"changed_by_rahyab"`
}

type statusReport struct {
	Version string       `json:"version"`
	Tools   []toolStatus `json:"tools"`
	// SystemUnknown: something was changed with sudo, but only root may see what.
	SystemUnknown bool `json:"system_changes_need_root,omitempty"`
}

func runStatus(o options) error {
	if err := checkTools(o.tools); err != nil {
		return err
	}
	if ml, err := loadMirrors(o.mirrors, true, o.timeout); err == nil {
		noteAptMirrors(ml)
	}
	rep := statusReport{Version: version}
	changed := map[string]bool{}
	for _, sys := range stateStores() {
		st, err := loadState(sys)
		if sys && errors.Is(err, os.ErrPermission) {
			rep.SystemUnknown = true
			continue
		}
		if err != nil {
			fmt.Fprintln(textOut, "warning:", err)
			continue
		}
		for k := range st {
			changed[k] = true
		}
	}
	for _, t := range toolOrder {
		if len(o.tools) > 0 && !contains(o.tools, t) {
			continue
		}
		s := toolStatus{Tool: t, Installed: adapters[t].available() == nil, Overridden: envOverride(t), Changed: changed[t]}
		if s.Installed {
			s.Current = adapters[t].current()
		}
		rep.Tools = append(rep.Tools, s)
	}
	if o.json {
		return printJSON(rep)
	}

	var rows [][]string
	for _, s := range rep.Tools {
		val := s.Current
		switch {
		case !s.Installed:
			val = gray("not installed")
		case s.Tool == "apt" && val == "":
			val = "(main archive not recognized, see /etc/apt/sources.list.d)"
		case val == "":
			val = gray("(default)")
		}
		if s.Overridden != "" {
			val += "   " + yellow("[overridden by "+s.Overridden+"]")
		}
		rows = append(rows, []string{bold(s.Tool), val})
	}
	printTable(textOut, "  ", rows)

	var names []string
	for _, t := range toolOrder {
		if changed[t] {
			names = append(names, t)
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(textOut, "\nChanged by rahyab: %s. Run `rahyab undo` to restore.\n", strings.Join(names, ", "))
	}
	if rep.SystemUnknown {
		fmt.Fprintln(textOut, "\nSystem settings were changed with sudo. Run `sudo rahyab undo` to restore them.")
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
		if sys && needRoot() != nil && errors.Is(err, os.ErrPermission) {
			// Root-only on purpose: saved originals can contain tokens.
			var names []string
			for _, t := range o.tools {
				if isSystemTool(t) {
					names = append(names, t)
				}
			}
			if len(o.tools) == 0 || len(names) > 0 {
				found = true
				fmt.Fprintf(textOut, "  System settings were changed with sudo; run: %s\n",
					strings.TrimSpace("sudo rahyab undo "+strings.Join(names, " ")))
			}
			continue
		}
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
				fmt.Fprintf(textOut, "  %s was changed with sudo; run: sudo rahyab undo %s\n", t, t)
				continue
			}
			// Don't clobber a setting the user changed by hand after rahyab.
			if ch.Set != nil && !o.force {
				cur := ad.current()
				if !ch.Had && isDefault(cur, upstream[ad.kind].URL, yarnDefaultRegistry) {
					fmt.Fprintf(textOut, "  %s %s is already back to its default\n", okMark(), t)
					if !o.dryRun {
						delete(st, t)
						changed = true
					}
					continue
				}
				if normURL(cur) != normURL(*ch.Set) {
					fmt.Fprintf(textOut, "  %s %s was changed after rahyab (now %q); skipped. Use --force to restore it anyway.\n", warnMark(), t, cur)
					continue
				}
			}
			if o.dryRun {
				fmt.Fprintf(textOut, "  would restore %s\n", t)
				continue
			}
			if err := ad.restore(ch.Prev, ch.Had); err != nil {
				fmt.Fprintf(textOut, "  %s %s: %v\n", badMark(), t, err)
				failed = true
				continue
			}
			delete(st, t)
			changed = true
			fmt.Fprintf(textOut, "  %s %s restored\n", okMark(), t)
		}
		if changed {
			if err := saveState(sys, st); err != nil {
				return err
			}
		}
	}
	if !found {
		fmt.Fprintln(textOut, "Nothing to undo.")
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
	return parseOSRelease(string(b), runtime.GOARCH)
}

func parseOSRelease(content, arch string) (kind, codename string, err error) {
	kv := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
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
	case kv["DEBIAN_CODENAME"] != "": // derivatives like LMDE have their own VERSION_CODENAME
		kind, codename = "debian", kv["DEBIAN_CODENAME"]
	case strings.Contains(like, "debian"):
		kind, codename = "debian", kv["VERSION_CODENAME"]
	default:
		return "", "", fmt.Errorf("unsupported distro %q", kv["ID"])
	}
	if codename == "" {
		return "", "", fmt.Errorf("couldn't detect release codename")
	}
	// Ubuntu on ARM etc. lives on ports.ubuntu.com, which these mirrors don't carry.
	if kind == "ubuntu" && arch != "amd64" && arch != "386" {
		return "", "", fmt.Errorf("ubuntu on %s uses ports.ubuntu.com, which these mirrors don't carry", arch)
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

type mirrorGroup struct {
	Kind    string       `json:"kind"`
	Tools   []string     `json:"tools"`
	Mirrors []mirrorInfo `json:"mirrors"`
}

type mirrorInfo struct {
	Mirror
	Test *mirrorTest `json:"test,omitempty"` // only with --test
}

type mirrorTest struct {
	OK        bool       `json:"ok"`
	Status    string     `json:"status"`
	LatencyMS int64      `json:"latency_ms"`
	Version   string     `json:"version,omitempty"`
	Updated   *time.Time `json:"updated,omitempty"`
	Outdated  bool       `json:"outdated"`
}

func testInfo(r Result) *mirrorTest {
	t := &mirrorTest{OK: r.OK, Status: r.Status, LatencyMS: r.Latency.Milliseconds(), Version: r.Version, Outdated: r.Stale}
	if !r.Date.IsZero() {
		d := r.Date.UTC()
		t.Updated = &d
	}
	return t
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
		if o.json {
			var rep []mirrorGroup
			for _, g := range groups {
				mg := mirrorGroup{Kind: g.kind, Tools: g.tools}
				for _, m := range append([]Mirror{upstream[g.kind]}, ml[g.kind]...) {
					mg.Mirrors = append(mg.Mirrors, mirrorInfo{Mirror: m})
				}
				rep = append(rep, mg)
			}
			return printJSON(rep)
		}
		for _, g := range groups {
			fmt.Fprintf(textOut, "\n%s\n", bold("== "+strings.Join(g.tools, ", ")+" ("+g.kind+") =="))
			rows := [][]string{{gray(upstream[g.kind].Name), gray(upstream[g.kind].URL)}}
			for _, m := range ml[g.kind] {
				rows = append(rows, []string{m.Name, m.URL})
			}
			printTable(textOut, "  ", rows)
		}
		fmt.Fprintln(textOut, "\nAdd --test to check which ones work from here (changes nothing).")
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
	if o.json {
		var rep []mirrorGroup
		for i, g := range groups {
			mg := mirrorGroup{Kind: g.kind, Tools: g.tools, Mirrors: []mirrorInfo{}}
			for _, r := range results[i] {
				mg.Mirrors = append(mg.Mirrors, mirrorInfo{Mirror: r.Mirror, Test: testInfo(r)})
			}
			rep = append(rep, mg)
		}
		return printJSON(rep)
	}
	for i, g := range groups {
		title := strings.Join(g.tools, ", ") + " (" + g.kind + ")"
		if results[i] == nil {
			fmt.Fprintf(textOut, "\n%s\n  can't test from here: not a %s system\n", bold("== "+title+" =="), g.kind)
			continue
		}
		printResults(title, results[i])
	}
	return nil
}
