package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ---- shared helpers for tools configured through one file ----

// fileSnapshot saves a config file's whole content, so undo puts back
// exactly what was there (or removes the file if there was none).
func fileSnapshot(path string) func() (string, bool) {
	return func() (string, bool) {
		b, err := os.ReadFile(path)
		return string(b), err == nil
	}
}

// fileRestore undoes rahyab's change in one config file. restored gets the
// file as it is now and as it was before the fix, and takes back only what
// rahyab changed, so edits the user made in between survive.
func fileRestore(path string, system bool, restored func(cur, prev string) string) func(string, bool) error {
	return func(prev string, had bool) error {
		if system {
			if err := needRoot(); err != nil {
				return err
			}
		}
		content := restored(readFile(path), prev)
		return restoreFile(path, content, had || strings.TrimSpace(content) != "")
	}
}

func readFile(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// ---- uv ----

// uvConfigPath is uv's user config: ~/.config/uv/uv.toml, or
// %APPDATA%\uv\uv.toml on Windows.
func uvConfigPath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("APPDATA"), "uv", "uv.toml")
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(homeDir(), ".config")
	}
	return filepath.Join(dir, "uv", "uv.toml")
}

var (
	uvIndexRe = regexp.MustCompile(`(?m)^[ \t]*index-url[ \t]*=[ \t]*["']([^"']*)["'][ \t]*(?:#.*)?\r?$`)
	tomlTable = regexp.MustCompile(`(?m)^\s*\[`)
)

// uvTopLevel returns the part of a TOML file before the first [table]:
// only keys there are top-level settings.
func uvTopLevel(s string) (top, rest string) {
	if loc := tomlTable.FindStringIndex(s); loc != nil {
		return s[:loc[0]], s[loc[0]:]
	}
	return s, ""
}

func uvCurrent() string {
	top, _ := uvTopLevel(readFile(uvConfigPath()))
	if m := uvIndexRe.FindStringSubmatch(top); m != nil {
		return m[1]
	}
	return ""
}

// uvWithIndex sets the top-level index-url in a uv.toml, keeping
// everything else as it was.
func uvWithIndex(content, u string) string {
	top, rest := uvTopLevel(content)
	line := fmt.Sprintf("index-url = %q", u)
	if uvIndexRe.MatchString(top) {
		top = uvIndexRe.ReplaceAllLiteralString(top, line)
	} else {
		top = line + "\n" + top
	}
	return top + rest
}

// uvWithoutIndex drops the top-level index-url line.
func uvWithoutIndex(content string) string {
	top, rest := uvTopLevel(content)
	if loc := uvIndexRe.FindStringIndex(top); loc != nil {
		top = top[:loc[0]] + strings.TrimPrefix(top[loc[1]:], "\n")
	}
	return top + rest
}

func uvRestored(cur, prev string) string {
	if uvWithoutIndex(cur) == uvWithoutIndex(prev) {
		return prev
	}
	top, _ := uvTopLevel(prev)
	if m := uvIndexRe.FindStringSubmatch(top); m != nil {
		return uvWithIndex(cur, m[1])
	}
	return uvWithoutIndex(cur)
}

func uvAdapter() adapter {
	return adapter{
		kind:      "pypi",
		keep:      1,
		available: need("uv"),
		current:   uvCurrent,
		snapshot:  fileSnapshot(uvConfigPath()),
		value:     first,
		set: func(urls []string) error {
			p := uvConfigPath()
			return writeFileAtomic(p, []byte(uvWithIndex(readFile(p), urls[0])), filePerm(p))
		},
		restore: fileRestore(uvConfigPath(), false, uvRestored),
		printCmd: func(urls []string) string {
			return "export UV_DEFAULT_INDEX=" + urls[0] + "   # or add  index-url = \"" + urls[0] + "\"  to uv.toml"
		},
	}
}

// ---- yarn ----

const yarnDefaultRegistry = "https://registry.yarnpkg.com"

// yarnBerry reports whether the yarn found in the home directory is v2+,
// which uses npmRegistryServer in ~/.yarnrc.yml instead of "registry".
func yarnBerry() bool {
	v, err := runIn(homeDir(), "yarn", "--version")
	return err == nil && !strings.HasPrefix(v, "1.")
}

func yarnAdapter() adapter {
	key := func() string {
		if yarnBerry() {
			return "npmRegistryServer"
		}
		return "registry"
	}
	get := func() string {
		v, _ := runIn(homeDir(), "yarn", "config", "get", key())
		return v
	}
	setOne := func(u string) error {
		args := []string{"config", "set"}
		if yarnBerry() {
			args = append(args, "-H")
		}
		_, err := runIn(homeDir(), "yarn", append(args, key(), u)...)
		return err
	}
	return adapter{
		kind:      "npm",
		keep:      1,
		available: need("yarn"),
		current:   get,
		snapshot: func() (string, bool) {
			v := get()
			return v, !isDefault(v, yarnDefaultRegistry, npmDefaultRegistry)
		},
		value: first,
		set:   func(urls []string) error { return setOne(urls[0]) },
		restore: func(prev string, had bool) error {
			if had {
				return setOne(prev)
			}
			var err error
			if yarnBerry() {
				_, err = runIn(homeDir(), "yarn", "config", "unset", "-H", key())
			} else {
				_, err = runIn(homeDir(), "yarn", "config", "delete", key())
			}
			return err
		},
		printCmd: func(urls []string) string {
			return "yarn config set registry " + urls[0] + "   # yarn 2+: yarn config set -H npmRegistryServer " + urls[0]
		},
	}
}

// ---- composer ----

func composerAdapter() adapter {
	get := func() string {
		// Composer 2 stores "packagist" but only answers to "packagist.org".
		for _, key := range []string{"repos.packagist.org", "repos.packagist"} {
			v, err := run("composer", "config", "-g", key)
			if err != nil {
				continue
			}
			var r struct {
				URL string `json:"url"`
			}
			if json.Unmarshal([]byte(v), &r) == nil && r.URL != "" {
				return r.URL
			}
		}
		return ""
	}
	setOne := func(u string) error {
		_, err := run("composer", "config", "-g", "repos.packagist", "composer", u)
		return err
	}
	return adapter{
		kind:      "composer",
		keep:      1,
		available: need("composer"),
		current:   get,
		snapshot: func() (string, bool) {
			v := get()
			return v, !isDefault(v, upstream["composer"].URL)
		},
		value: first,
		set:   func(urls []string) error { return setOne(urls[0]) },
		restore: func(prev string, had bool) error {
			if had {
				return setOne(prev)
			}
			_, err := run("composer", "config", "-g", "--unset", "repos.packagist")
			return err
		},
		printCmd: func(urls []string) string {
			return "composer config -g repos.packagist composer " + urls[0]
		},
	}
}

// ---- apk (Alpine) ----

const apkRepos = "/etc/apk/repositories"

// apkBase returns the mirror part of a repositories line
// ("https://dl-cdn.alpinelinux.org/alpine" in ".../alpine/v3.20/main").
func apkBase(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return ""
	}
	// An optional @tag comes first: "@edge https://.../alpine/edge/main".
	if f := strings.Fields(line); len(f) == 2 && strings.HasPrefix(f[0], "@") {
		line = f[1]
	}
	i := strings.Index(line, "/alpine/")
	if i < 0 || !strings.HasPrefix(line, "http") {
		return ""
	}
	return line[:i+len("/alpine")]
}

func apkCurrent() string { return apkFirstBase(readFile(apkRepos)) }

func apkFirstBase(content string) string {
	for _, l := range strings.Split(content, "\n") {
		if b := apkBase(l); b != "" {
			return b
		}
	}
	return ""
}

// apkRewrite points every repository line at newBase, keeping the
// release and repo (v3.20/main) and any @tag.
func apkRewrite(content, newBase string) (string, int) {
	lines := strings.SplitAfter(content, "\n")
	n := 0
	for i, l := range lines {
		body := strings.TrimRight(l, "\r\n")
		b := apkBase(body)
		if b == "" {
			continue
		}
		lines[i] = strings.Replace(body, b, strings.TrimRight(newBase, "/"), 1) + l[len(body):]
		n++
	}
	return strings.Join(lines, ""), n
}

// apkRestored compares both versions with the mirror masked out: if only the
// mirror differs, undo is exact. Otherwise (say, a release upgrade changed
// v3.20 to v3.21) it keeps the current lines and puts the old mirror back.
func apkRestored(cur, prev string) string {
	const mask = "http://masked.invalid/alpine"
	a, _ := apkRewrite(cur, mask)
	b, _ := apkRewrite(prev, mask)
	old := apkFirstBase(prev)
	if a == b || old == "" {
		return prev
	}
	out, _ := apkRewrite(cur, old)
	return out
}

// detectAlpine returns the release branch to probe, e.g. "v3.20".
func detectAlpine(forPrint bool) (string, string, error) {
	b, err := os.ReadFile("/etc/alpine-release")
	if err != nil {
		if forPrint {
			return "alpine", "latest-stable", nil
		}
		return "", "", errors.New("not Alpine Linux")
	}
	parts := strings.Split(strings.TrimSpace(string(b)), ".")
	if len(parts) < 2 {
		return "alpine", "latest-stable", nil
	}
	if strings.Contains(parts[1], "_") { // e.g. 3.21_alpha: edge
		return "alpine", "edge", nil
	}
	return "alpine", "v" + parts[0] + "." + parts[1], nil
}

func alpineArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "x86"
	case "arm":
		return "armv7"
	}
	return runtime.GOARCH
}

func apkAdapter() adapter {
	return adapter{
		kind:   "alpine",
		keep:   1,
		system: true,
		detect: detectAlpine,
		available: func() error {
			if runtime.GOOS != "linux" {
				return errors.New("only available on Linux")
			}
			return need("apk")()
		},
		current:  apkCurrent,
		snapshot: fileSnapshot(apkRepos),
		value:    func(urls []string) string { return strings.TrimRight(first(urls), "/") },
		set: func(urls []string) error {
			if err := needRoot(); err != nil {
				return err
			}
			out, n := apkRewrite(readFile(apkRepos), urls[0])
			if n == 0 {
				return errors.New("no repositories found in " + apkRepos + "; nothing changed")
			}
			if err := writeFileAtomic(apkRepos, []byte(out), filePerm(apkRepos)); err != nil {
				return err
			}
			fmt.Fprintln(textOut, "  now run: apk update")
			return nil
		},
		restore: fileRestore(apkRepos, true, apkRestored),
		printCmd: func(urls []string) string {
			return `sed -i -E 's#https?://[^ ]*/alpine/#` + strings.TrimRight(urls[0], "/") + `/#' ` + apkRepos
		},
	}
}

// ---- pacman (Arch) ----

const pacmanMirrorlist = "/etc/pacman.d/mirrorlist"

// pacmanMarker starts the block rahyab adds at the top of the mirrorlist:
// pacman uses Server lines in order, so the first one wins.
const pacmanMarker = "# rahyab: mirrors below were added by rahyab (`rahyab undo pacman` removes them)"

func pacmanServer(u string) string {
	return "Server = " + strings.TrimRight(u, "/") + "/$repo/os/$arch"
}

func pacmanCurrent() string {
	for _, l := range strings.Split(readFile(pacmanMirrorlist), "\n") {
		l = strings.TrimSpace(l)
		k, v, ok := strings.Cut(l, "=")
		if !ok || strings.TrimSpace(k) != "Server" {
			continue
		}
		v = strings.TrimSpace(v)
		v = strings.TrimSuffix(v, "/$repo/os/$arch")
		return v
	}
	return ""
}

// pacmanWithoutBlock drops the block rahyab added, if there is one.
func pacmanWithoutBlock(content string) string {
	var kept []string
	skip := false
	for _, l := range strings.SplitAfter(content, "\n") {
		t := strings.TrimSpace(l)
		if t == pacmanMarker {
			skip = true
			continue
		}
		if skip {
			if strings.HasPrefix(t, "Server") {
				continue
			}
			skip = false
			if t == "" {
				continue
			}
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, "")
}

// pacmanWithServers puts a rahyab block on top, replacing an earlier one.
func pacmanWithServers(content string, urls []string) string {
	var b strings.Builder
	b.WriteString(pacmanMarker + "\n")
	for _, u := range urls {
		b.WriteString(pacmanServer(u) + "\n")
	}
	b.WriteString("\n")
	return b.String() + pacmanWithoutBlock(content)
}

func pacmanAdapter() adapter {
	return adapter{
		kind:   "archlinux",
		keep:   3,
		system: true,
		available: func() error {
			if runtime.GOOS != "linux" {
				return errors.New("only available on Linux")
			}
			return need("pacman")()
		},
		current:  pacmanCurrent,
		snapshot: fileSnapshot(pacmanMirrorlist),
		value:    func(urls []string) string { return strings.TrimRight(first(urls), "/") },
		set: func(urls []string) error {
			if err := needRoot(); err != nil {
				return err
			}
			if len(urls) == 0 {
				return errors.New("no mirror to set")
			}
			out := pacmanWithServers(readFile(pacmanMirrorlist), urls)
			if err := writeFileAtomic(pacmanMirrorlist, []byte(out), filePerm(pacmanMirrorlist)); err != nil {
				return err
			}
			fmt.Fprintln(textOut, "  now run: sudo pacman -Syy")
			return nil
		},
		restore: fileRestore(pacmanMirrorlist, true, func(cur, _ string) string { return pacmanWithoutBlock(cur) }),
		printCmd: func(urls []string) string {
			var lines []string
			for _, u := range urls {
				lines = append(lines, pacmanServer(u))
			}
			return "sed -i '1i " + strings.Join(lines, `\n`) + "' " + pacmanMirrorlist
		},
	}
}
