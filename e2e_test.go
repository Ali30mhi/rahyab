package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// sandbox gives a test its own home, a fake uv on PATH, a blocked "official"
// PyPI and one working mirror, so fix and undo run for real without touching
// the machine or the network. It returns uv.toml's path and the mirror's URL.
func sandbox(t *testing.T) (conf, mirror string, o options) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a fake executable on PATH")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("SUDO_USER", "")
	for _, k := range []string{"UV_DEFAULT_INDEX", "UV_INDEX_URL", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(k, "")
	}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "uv"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(blocked.Close)
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<a href="pip-26.2.2-py3-none-any.whl">pip</a>`)
	}))
	t.Cleanup(good.Close)

	oldUp, oldChecks, oldOut, oldAdapter := upstream["pypi"], intlChecks, textOut, adapters["uv"]
	upstream["pypi"] = Mirror{"Official", blocked.URL + "/simple/"}
	intlChecks = []string{blocked.URL}
	intlOnce, intlOK = sync.Once{}, false
	textOut = io.Discard
	adapters["uv"] = uvAdapter() // the config path depends on the environment
	t.Cleanup(func() {
		upstream["pypi"], intlChecks, textOut, adapters["uv"] = oldUp, oldChecks, oldOut, oldAdapter
		intlOnce, intlOK = sync.Once{}, false
	})

	mirror = good.URL + "/simple/"
	list := filepath.Join(dir, "mirrors.json")
	b, _ := json.Marshal(MirrorList{"pypi": {{"Good", mirror}}})
	if err := os.WriteFile(list, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return uvConfigPath(), mirror, options{yes: true, timeout: 5 * time.Second, mirrors: list, tools: []string{"uv"}}
}

func captureStdout(t *testing.T, f func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	ferr := f()
	os.Stdout = old
	_ = w.Close()
	b, _ := io.ReadAll(r)
	if ferr != nil {
		t.Fatal(ferr)
	}
	return string(b)
}

func TestFixThenUndo(t *testing.T) {
	conf, mirror, o := sandbox(t)
	orig := "# mine\nnative-tls = true\n"
	if err := writeFileAtomic(conf, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runFix(o); err != nil {
		t.Fatal(err)
	}
	if got := uvCurrent(); got != mirror {
		t.Fatalf("after fix: index-url %q, want %q", got, mirror)
	}
	if err := runUndo(o); err != nil {
		t.Fatal(err)
	}
	if got := readFile(conf); got != orig {
		t.Fatalf("after undo: got\n%s", got)
	}
}

func TestUndoRemovesFileRahyabCreated(t *testing.T) {
	conf, _, o := sandbox(t)
	if err := runFix(o); err != nil {
		t.Fatal(err)
	}
	if err := runUndo(o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(conf); !os.IsNotExist(err) {
		t.Fatalf("uv.toml should be gone, stat: %v", err)
	}
}

func TestUndoKeepsLaterEdits(t *testing.T) {
	conf, _, o := sandbox(t)
	if err := runFix(o); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(conf, []byte(readFile(conf)+"native-tls = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runUndo(o); err != nil {
		t.Fatal(err)
	}
	if got := readFile(conf); got != "native-tls = true\n" {
		t.Fatalf("the user's own setting was lost: got %q", got)
	}
}

func TestUndoWhenAlreadyDefault(t *testing.T) {
	conf, _, o := sandbox(t)
	if err := runFix(o); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(conf); err != nil {
		t.Fatal(err)
	}
	if err := runUndo(o); err != nil {
		t.Fatal(err)
	}
	if st, err := loadState(false); err != nil || len(st) != 0 {
		t.Fatalf("undo info should be cleared: %v %v", st, err)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	conf, _, o := sandbox(t)
	o.dryRun = true
	if err := runFix(o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(conf); !os.IsNotExist(err) {
		t.Fatal("dry run wrote uv.toml")
	}
}

func TestPrintPutsOnlyCommandsOnStdout(t *testing.T) {
	_, mirror, o := sandbox(t)
	o.print = true
	got := captureStdout(t, func() error { return runFix(o) })
	if !strings.HasPrefix(got, "export UV_DEFAULT_INDEX="+mirror) || strings.Count(got, "\n") != 1 {
		t.Fatalf("stdout: %q", got)
	}
}

func TestStatusJSON(t *testing.T) {
	_, mirror, o := sandbox(t)
	if err := runFix(o); err != nil {
		t.Fatal(err)
	}
	o.json = true
	var rep statusReport
	if err := json.Unmarshal([]byte(captureStdout(t, func() error { return runStatus(o) })), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Tools) != 1 {
		t.Fatalf("got %+v", rep)
	}
	if s := rep.Tools[0]; s.Tool != "uv" || !s.Installed || s.Current != mirror || !s.Changed {
		t.Fatalf("got %+v", s)
	}
}

func TestMirrorsJSON(t *testing.T) {
	_, _, o := sandbox(t)
	o.json, o.test = true, true
	var groups []mirrorGroup
	if err := json.Unmarshal([]byte(captureStdout(t, func() error { return runMirrors(o) })), &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0].Mirrors) != 2 {
		t.Fatalf("got %+v", groups)
	}
	if m := groups[0].Mirrors[0]; m.Name != "Good" || m.Test == nil || !m.Test.OK || m.Test.Version != "26.2.2" {
		t.Fatalf("best first: got %+v", m)
	}
}
