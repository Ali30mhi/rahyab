package main

import (
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestDockerRestored(t *testing.T) {
	prev := "{\n    \"log-driver\": \"local\"\n}\n"
	fixed := `{"log-driver": "local", "registry-mirrors": ["https://a.ir"]}`
	if got, keep := dockerRestored(fixed, prev, true); got != prev || !keep {
		t.Fatalf("untouched file must come back byte for byte, got %q %v", got, keep)
	}
	if _, keep := dockerRestored(`{"registry-mirrors": ["https://a.ir"]}`, "", false); keep {
		t.Fatal("a file rahyab created must be removed")
	}

	// The user turned on data-root after the fix: it has to survive undo.
	edited := `{"data-root": "/big", "max-concurrent-downloads": 10000000, "registry-mirrors": ["https://a.ir"]}`
	got, keep := dockerRestored(edited, `{"registry-mirrors": ["https://old.example"]}`, true)
	if !keep || !strings.Contains(got, `"/big"`) || !strings.Contains(got, "10000000") ||
		!strings.Contains(got, "old.example") || strings.Contains(got, "a.ir") {
		t.Fatalf("got %s", got)
	}
	got, keep = dockerRestored(edited, "", false)
	if !keep || strings.Contains(got, registryMirrors) || !strings.Contains(got, `"/big"`) {
		t.Fatalf("got %v %s", keep, got)
	}
	if got, _ := dockerRestored("{broken", prev, true); got != prev {
		t.Fatalf("broken file: got %q", got)
	}
}

// Docker 20.10 rejects a whole daemon.json over one mirror with a path.
func TestDockerPathMirrorsComeLast(t *testing.T) {
	res := []Result{
		{Mirror: Mirror{URL: "https://gov.ir/docker"}, OK: true},
		{Mirror: Mirror{URL: "https://a.ir"}, OK: true},
		{Mirror: Mirror{URL: "https://b.ir/"}},
	}
	preferPlainHosts(res)
	if res[0].URL != "https://a.ir" || res[1].URL != "https://gov.ir/docker" {
		t.Fatalf("order: %+v", res)
	}
	if got := dropPathMirrors([]string{"https://a.ir", "https://gov.ir/docker"}); !reflect.DeepEqual(got, []string{"https://a.ir"}) {
		t.Fatalf("got %v", got)
	}
	only := []string{"https://gov.ir/docker"}
	if got := dropPathMirrors(only); !reflect.DeepEqual(got, only) {
		t.Fatalf("the only working mirror must stay: %v", got)
	}
}

func TestUvIndexWithComment(t *testing.T) {
	in := "native-tls = true\n\nindex-url = \"https://old.ir/simple\" # work\n\nno-cache = true\n"
	out := uvWithIndex(in, "https://m.ir/simple/")
	if want := "native-tls = true\n\nindex-url = \"https://m.ir/simple/\"\n\nno-cache = true\n"; out != want {
		t.Fatalf("got\n%s", out)
	}
	if got := uvRestored(out, in); got != in {
		t.Fatalf("undo: got\n%s", got)
	}
	if got := uvRestored(out+"offline = true\n", in); !strings.Contains(got, "offline = true") || !strings.Contains(got, "old.ir") {
		t.Fatalf("undo after an edit: got\n%s", got)
	}
}

func TestApkRestored(t *testing.T) {
	prev := "https://dl-cdn.alpinelinux.org/alpine/v3.20/main\n"
	if got := apkRestored("https://m.ir/alpine/v3.20/main\n", prev); got != prev {
		t.Fatalf("got %q", got)
	}
	// Upgraded to v3.21 since: keep the new release.
	if got := apkRestored("https://m.ir/alpine/v3.21/main\n", prev); got != "https://dl-cdn.alpinelinux.org/alpine/v3.21/main\n" {
		t.Fatalf("after upgrade: got %q", got)
	}
}

func TestPacmanUndo(t *testing.T) {
	for _, prev := range []string{"## Worldwide\nServer = https://x.org/$repo/os/$arch\n", "Server = https://x.org/$repo/os/$arch\n", ""} {
		if got := pacmanWithoutBlock(pacmanWithServers(prev, []string{"https://a.ir", "https://b.ir"})); got != prev {
			t.Errorf("got %q want %q", got, prev)
		}
	}
}

func TestAptRestored(t *testing.T) {
	const list, deb822 = "/etc/apt/sources.list", "/etc/apt/sources.list.d/ubuntu.sources"
	const arvan = "https://mirror.arvancloud.ir/ubuntu"
	prev := "deb   http://archive.ubuntu.com/ubuntu jammy main\n"
	orig := map[string]string{list: prev}

	now := map[string]string{list: "deb " + arvan + " jammy main\n", "/etc/apt/sources.list.d/docker.list": "deb https://download.docker.com/linux/ubuntu jammy stable\n"}
	if got := aptRestored(now, orig, arvan); !reflect.DeepEqual(got, orig) {
		t.Fatalf("untouched: got %v", got)
	}

	// Upgraded to noble, which also moved the sources to a new file: undo must
	// not bring jammy back.
	now = map[string]string{
		list:   "# moved to ubuntu.sources\n",
		deb822: "Types: deb\nURIs: " + arvan + "\nSuites: noble noble-updates\n",
	}
	want := map[string]string{deb822: "Types: deb\nURIs: http://archive.ubuntu.com/ubuntu\nSuites: noble noble-updates\n"}
	if got := aptRestored(now, orig, arvan); !reflect.DeepEqual(got, want) {
		t.Fatalf("after upgrade: got %v", got)
	}
}

func TestParseOSRelease(t *testing.T) {
	cases := []struct{ name, in, arch, kind, code string }{
		{"ubuntu", "ID=ubuntu\nID_LIKE=debian\nVERSION_CODENAME=noble\nUBUNTU_CODENAME=noble\n", "amd64", "ubuntu", "noble"},
		{"mint", "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\nVERSION_CODENAME=wilma\nUBUNTU_CODENAME=noble\n", "amd64", "ubuntu", "noble"},
		{"lmde", "ID=linuxmint\nID_LIKE=debian\nVERSION_CODENAME=faye\nDEBIAN_CODENAME=bookworm\n", "amd64", "debian", "bookworm"},
		{"debian arm", "ID=debian\nVERSION_CODENAME=trixie\n", "arm64", "debian", "trixie"},
	}
	for _, c := range cases {
		kind, code, err := parseOSRelease(c.in, c.arch)
		if err != nil || kind != c.kind || code != c.code {
			t.Errorf("%s: got %s %s %v", c.name, kind, code, err)
		}
	}
	for name, in := range map[string]string{"fedora": "ID=fedora\n", "no codename": "ID=debian\n"} {
		if _, _, err := parseOSRelease(in, "amd64"); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, _, err := parseOSRelease("ID=ubuntu\nVERSION_CODENAME=noble\n", "arm64"); err == nil {
		t.Error("ubuntu on arm64: want error")
	}
}

func TestShortErrDropsURL(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://a-very-long-mirror-name.example/simple/", Err: errors.New("EOF")}
	if got := shortErr(err); got != "EOF" {
		t.Fatalf("got %q", got)
	}
}

func TestDockerPrintIsAComment(t *testing.T) {
	for _, l := range strings.Split(adapters["docker"].printCmd([]string{"https://a.ir"}), "\n") {
		if !strings.HasPrefix(l, "#") {
			t.Errorf("not a comment: %q", l)
		}
	}
}

func TestPipListed(t *testing.T) {
	in := "global.no-cache-dir='true'\nglobal.index-url='https://m.ir/simple/'\n:env:.cert='/x.crt'\n"
	if got := pipListed(in); got != "https://m.ir/simple/" {
		t.Fatalf("got %q", got)
	}
	if got := pipListed("global.timeout='5'\n"); got != "" {
		t.Fatalf("got %q", got)
	}
}
