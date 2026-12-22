package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

var errManual = errors.New("manual step required")

type adapter struct {
	kind   string
	keep   int  // how many mirrors to configure: the best, then fallbacks
	system bool // changes system files: needs root on Linux, undo info kept in /var/lib
	// detect returns the mirror kind and a probe context for this system
	// (e.g. apt: "ubuntu" + release codename). forPrint: the commands are
	// for another machine, so fall back to sensible defaults if possible.
	// Optional; without it kind is used and the context is empty.
	detect    func(forPrint bool) (kind, ctx string, err error)
	available func() error
	current   func() string
	snapshot  func() (prev string, had bool)
	value     func(urls []string) string // what current() reports after set(urls)
	set       func(urls []string) error
	restore   func(prev string, had bool) error
	printCmd  func(urls []string) string
}

// toolOrder is the order tools are shown and fixed in: per-user ones first.
var toolOrder = []string{"pip", "uv", "npm", "pnpm", "yarn", "go", "composer", "docker", "apt", "apk", "pacman"}

var adapters = map[string]adapter{
	"pip":      pipAdapter(),
	"uv":       uvAdapter(),
	"npm":      npmAdapter(),
	"pnpm":     pnpmAdapter(),
	"yarn":     yarnAdapter(),
	"go":       goAdapter(),
	"composer": composerAdapter(),
	"docker":   dockerAdapter(),
	"apt":      aptAdapter(),
	"apk":      apkAdapter(),
	"pacman":   pacmanAdapter(),
}

// Environment variables beat config files: if one is set, `pip config set`
// and friends succeed but change nothing.
var overrideEnv = map[string][]string{
	"pip":      {"PIP_INDEX_URL"},
	"uv":       {"UV_DEFAULT_INDEX", "UV_INDEX_URL"},
	"npm":      {"NPM_CONFIG_REGISTRY", "npm_config_registry"},
	"pnpm":     {"NPM_CONFIG_REGISTRY", "npm_config_registry", "PNPM_CONFIG_REGISTRY", "pnpm_config_registry"},
	"yarn":     {"YARN_REGISTRY", "YARN_NPM_REGISTRY_SERVER"},
	"go":       {"GOPROXY"},
	"composer": {"COMPOSER_REPO_PACKAGIST"},
}

func envOverride(tool string) string {
	for _, k := range overrideEnv[tool] {
		if v := os.Getenv(k); v != "" {
			return k + "=" + v
		}
	}
	return ""
}

func run(name string, args ...string) (string, error) {
	return runIn("", name, args...)
}

// runIn runs a command in dir ("" = here). Tools like yarn pick their
// version and config from the directory they run in.
func runIn(dir, name string, args ...string) (string, error) {
	if name == "" {
		return "", errors.New("command not found")
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %v %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func need(bin string) func() error {
	return func() error {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("%s not installed", bin)
		}
		return nil
	}
}

func first(urls []string) string {
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

func describe(urls []string) string {
	if len(urls) == 0 {
		return "the official registry"
	}
	return strings.Join(urls, ", ")
}

// isDefault reports whether v is empty or one of a tool's built-in
// defaults: then there is nothing to restore on undo, just unset.
func isDefault(v string, defaults ...string) bool {
	if strings.TrimSpace(v) == "" || v == "undefined" {
		return true
	}
	for _, d := range defaults {
		if normURL(v) == normURL(d) {
			return true
		}
	}
	return false
}

func pipBin() string {
	for _, b := range []string{"pip3", "pip"} {
		if _, err := exec.LookPath(b); err == nil {
			return b
		}
	}
	return ""
}

// pipListed finds the index in the output of `pip config list`:
// global.index-url='https://...'
func pipListed(list string) string {
	for _, l := range strings.Split(list, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && k == "global.index-url" {
			return strings.Trim(v, `'"`)
		}
	}
	return ""
}

func pipAdapter() adapter {
	get := func() string {
		if v, err := run(pipBin(), "config", "get", "global.index-url"); err == nil {
			return v
		}
		// "get" doesn't see a file named by PIP_CONFIG_FILE, "list" does.
		v, _ := run(pipBin(), "config", "list")
		return pipListed(v)
	}
	setOne := func(u string) error {
		_, err := run(pipBin(), "config", "--user", "set", "global.index-url", u)
		return err
	}
	return adapter{
		kind: "pypi",
		keep: 1,
		available: func() error {
			if pipBin() == "" {
				return errors.New("pip not installed")
			}
			return nil
		},
		current: get,
		// Only the user file is changed, so only its value is saved: a
		// value from /etc/pip.conf must not be copied into it on undo.
		snapshot: func() (string, bool) {
			v, _ := run(pipBin(), "config", "--user", "get", "global.index-url")
			return v, v != ""
		},
		value: first,
		set:   func(urls []string) error { return setOne(urls[0]) },
		restore: func(prev string, had bool) error {
			if had {
				return setOne(prev)
			}
			_, err := run(pipBin(), "config", "--user", "unset", "global.index-url")
			return err
		},
		printCmd: func(urls []string) string {
			bin := pipBin()
			if bin == "" {
				bin = "pip"
			}
			return bin + " config --user set global.index-url " + urls[0]
		},
	}
}

const npmDefaultRegistry = "https://registry.npmjs.org/"

// npmLikeAdapter covers npm and pnpm, which share the "registry" key.
func npmLikeAdapter(bin string) adapter {
	get := func() string {
		v, _ := run(bin, "config", "get", "registry")
		return v
	}
	setOne := func(u string) error {
		_, err := run(bin, "config", "set", "registry", u)
		return err
	}
	return adapter{
		kind:      "npm",
		keep:      1,
		available: need(bin),
		current:   get,
		snapshot: func() (string, bool) {
			// `npm config get` prints the default when nothing is set;
			// saving that would pin it in ~/.npmrc on undo.
			v := get()
			return v, !isDefault(v, npmDefaultRegistry)
		},
		value: first,
		set:   func(urls []string) error { return setOne(urls[0]) },
		restore: func(prev string, had bool) error {
			if had {
				return setOne(prev)
			}
			_, err := run(bin, "config", "delete", "registry")
			return err
		},
		printCmd: func(urls []string) string {
			return bin + " config set registry " + urls[0]
		},
	}
}

func npmAdapter() adapter  { return npmLikeAdapter("npm") }
func pnpmAdapter() adapter { return npmLikeAdapter("pnpm") }

const goDefaultProxy = "https://proxy.golang.org,direct"

// goProxyValue joins mirrors with "|", so go moves on to the next one on
// any error, not only on 404/410 as with ",".
func goProxyValue(urls []string) string {
	return strings.Join(urls, "|") + ",direct"
}

func goAdapter() adapter {
	get := func() string {
		v, _ := run("go", "env", "GOPROXY")
		return v
	}
	return adapter{
		kind:      "go",
		keep:      2,
		available: need("go"),
		current:   get,
		snapshot: func() (string, bool) {
			v := get()
			return v, v != "" && v != goDefaultProxy
		},
		value: goProxyValue,
		set: func(urls []string) error {
			_, err := run("go", "env", "-w", "GOPROXY="+goProxyValue(urls))
			return err
		},
		restore: func(prev string, had bool) error {
			if had {
				_, err := run("go", "env", "-w", "GOPROXY="+prev)
				return err
			}
			_, err := run("go", "env", "-u", "GOPROXY")
			return err
		},
		printCmd: func(urls []string) string {
			// quoted: "|" means pipe to a shell
			return "go env -w 'GOPROXY=" + goProxyValue(urls) + "'"
		},
	}
}

const dockerDaemon = "/etc/docker/daemon.json"

func dockerAdapter() adapter {
	return adapter{
		kind:      "docker",
		keep:      3, // dockerd tries registry-mirrors in order
		system:    true,
		available: need("docker"),
		current: func() string {
			b, err := os.ReadFile(dockerDaemon)
			if err != nil {
				return ""
			}
			var cfg struct {
				Mirrors []string `json:"registry-mirrors"`
			}
			if json.Unmarshal(b, &cfg) != nil || len(cfg.Mirrors) == 0 {
				return ""
			}
			return cfg.Mirrors[0]
		},
		snapshot: func() (string, bool) {
			b, err := os.ReadFile(dockerDaemon)
			return string(b), err == nil
		},
		value: first,
		set:   dockerSet,
		restore: func(prev string, had bool) error {
			if err := needRoot(); err != nil {
				return err
			}
			content, keep := dockerRestored(readFile(dockerDaemon), prev, had)
			if err := restoreFile(dockerDaemon, content, keep); err != nil {
				return err
			}
			return restartDocker()
		},
		printCmd: func(urls []string) string {
			// Not a command, so comment it out: --print output gets piped to files.
			return "# " + strings.ReplaceAll(dockerHint(urls), "\n", "\n# ")
		},
	}
}

func dockerHint(urls []string) string {
	if len(urls) == 0 {
		return "Remove the \"registry-mirrors\" line from Docker's daemon.json (Docker Desktop: Settings → Docker Engine), then restart Docker."
	}
	b, _ := json.Marshal(urls)
	return fmt.Sprintf("Add this to Docker's daemon.json (Docker Desktop: Settings → Docker Engine), then restart Docker:\n  \"registry-mirrors\": %s", b)
}

func dockerSet(urls []string) error {
	if runtime.GOOS != "linux" {
		fmt.Fprintln(textOut, "  "+dockerHint(urls))
		return errManual
	}
	if err := needRoot(); err != nil {
		return err
	}
	prev, readErr := os.ReadFile(dockerDaemon)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	hadPrev := readErr == nil

	cfg, err := parseDaemon(string(prev))
	if err != nil {
		return fmt.Errorf("%s is not valid JSON, not touching it: %v", dockerDaemon, err)
	}
	if len(urls) == 0 {
		delete(cfg, registryMirrors)
	} else {
		cfg[registryMirrors], _ = json.Marshal(urls)
	}
	if err := writeFileAtomic(dockerDaemon, []byte(formatDaemon(cfg)), filePerm(dockerDaemon)); err != nil {
		return err
	}
	if err := restartDocker(); err != nil {
		// Put the old file back so Docker comes up again.
		_ = restoreFile(dockerDaemon, string(prev), hadPrev)
		_ = restartDocker()
		return fmt.Errorf("docker didn't start with the new config, rolled back: %v", err)
	}
	return nil
}

const registryMirrors = "registry-mirrors"

// parseDaemon reads daemon.json without interpreting the values, so
// settings rahyab doesn't know about are written back as they were.
func parseDaemon(s string) (map[string]json.RawMessage, error) {
	cfg := map[string]json.RawMessage{}
	if strings.TrimSpace(s) == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(s), &cfg); err != nil {
		return nil, err
	}
	if cfg == nil { // the file says "null"
		cfg = map[string]json.RawMessage{}
	}
	return cfg, nil
}

func formatDaemon(cfg map[string]json.RawMessage) string {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return string(b) + "\n"
}

// dockerRestored returns what daemon.json should hold after undo, and
// whether the file should exist at all. If nothing else changed since the
// fix, that is the original file byte for byte. If the user edited other
// settings in the meantime, those stay and only registry-mirrors goes back.
func dockerRestored(cur, prev string, had bool) (content string, keep bool) {
	now, err := parseDaemon(cur)
	old, oldErr := parseDaemon(prev)
	if err != nil || oldErr != nil || strings.TrimSpace(cur) == "" {
		return prev, had
	}
	mirrors, hadMirrors := old[registryMirrors]
	delete(now, registryMirrors)
	delete(old, registryMirrors)
	if formatDaemon(now) == formatDaemon(old) {
		return prev, had
	}
	if hadMirrors {
		now[registryMirrors] = mirrors
	}
	return formatDaemon(now), true
}

// hasPath reports whether a mirror URL has more than a host. Older Docker
// versions (20.10, for one) refuse to start with such a registry mirror.
func hasPath(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.Trim(u.Path, "/") != ""
}

// preferPlainHosts puts Docker mirrors without a path first, so one that
// old Docker versions reject is only used when nothing else works.
func preferPlainHosts(res []Result) {
	sort.SliceStable(res, func(i, j int) bool {
		a, b := res[i], res[j]
		if a.OK != b.OK {
			return a.OK
		}
		return !hasPath(a.URL) && hasPath(b.URL)
	})
}

// dropPathMirrors removes fallbacks with a path: one of them is enough to
// make an old Docker reject the whole file.
func dropPathMirrors(urls []string) []string {
	if len(urls) == 0 || hasPath(urls[0]) {
		return urls
	}
	var out []string
	for _, u := range urls {
		if !hasPath(u) {
			out = append(out, u)
		}
	}
	return out
}

func restartDocker() error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		fmt.Fprintln(textOut, "  restart Docker yourself to apply the change")
		return nil
	}
	if _, err := run("systemctl", "restart", "docker"); err != nil {
		return err
	}
	fmt.Fprintln(textOut, "  Docker restarted")
	return nil
}

func needRoot() error {
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return errors.New("needs root: run it again with sudo")
	}
	return nil
}

// restoreFile puts back a file's saved content, or removes it if it
// didn't exist before rahyab.
func restoreFile(path, prev string, had bool) error {
	if had {
		return writeFileAtomic(path, []byte(prev), filePerm(path))
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func filePerm(p string) os.FileMode {
	if fi, err := os.Stat(p); err == nil {
		return fi.Mode().Perm()
	}
	return 0o644
}

// ---- undo state ----

type change struct {
	Prev string    `json:"prev"`
	Had  bool      `json:"had"`
	Set  *string   `json:"set,omitempty"` // nil in state files from older versions
	When time.Time `json:"when"`
}

// System-wide settings are changed with sudo; keeping their undo info in
// root's home would hide it from a plain `rahyab undo` or `rahyab status`.
func isSystemTool(tool string) bool {
	return runtime.GOOS == "linux" && adapters[tool].system
}

func stateStores() []bool {
	if runtime.GOOS == "linux" {
		return []bool{false, true}
	}
	return []bool{false}
}

func statePath(system bool) string {
	if system {
		return "/var/lib/rahyab/state.json"
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "rahyab", "state.json")
}

func loadState(system bool) (map[string]change, error) {
	st := map[string]change{}
	b, err := os.ReadFile(statePath(system))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		// Never start fresh silently: that would lose the original settings.
		return nil, fmt.Errorf("%s is corrupt: %v", statePath(system), err)
	}
	// The mirror may come from --mirrors=FILE or a newer list than the built-in
	// one; without this, status and undo wouldn't recognize it in /etc/apt.
	if ch, ok := st["apt"]; ok && ch.Set != nil {
		noteAptHost(*ch.Set)
	}
	return st, nil
}

func saveState(system bool, st map[string]change) error {
	p := statePath(system)
	if len(st) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	// The saved originals can include private registry URLs with tokens.
	return writeFileAtomic(p, b, 0o600)
}

// writeFileAtomic never leaves a half-written file behind, even if the
// process dies mid-write. A symlink is followed, so the file it points to
// is replaced and the link stays a link.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".rahyab-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func applyChange(tool string, ad adapter, urls []string) error {
	sys := isSystemTool(tool)
	if sys {
		if err := needRoot(); err != nil {
			return err
		}
	}
	st, err := loadState(sys)
	if err != nil {
		return fmt.Errorf("undo info unreadable, changing nothing: %v", err)
	}
	old, seen := st[tool]
	ch := old
	if !seen {
		prev, had := ad.snapshot()
		ch = change{Prev: prev, Had: had, When: time.Now()}
	}
	v := ad.value(urls)
	ch.Set = &v
	st[tool] = ch
	// Save the undo info before touching anything.
	if err := saveState(sys, st); err != nil {
		return fmt.Errorf("couldn't save undo info, changing nothing: %v", err)
	}
	if err := ad.set(urls); err != nil {
		if seen {
			st[tool] = old
		} else {
			delete(st, tool)
		}
		_ = saveState(sys, st)
		if errors.Is(err, errManual) {
			return nil
		}
		return err
	}
	fmt.Fprintf(textOut, "  %s %s now uses %s\n", okMark(), tool, describe(urls))
	return nil
}
