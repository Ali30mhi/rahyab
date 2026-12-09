package main

import (
	"strings"
	"testing"
)

func TestUvWithIndex(t *testing.T) {
	in := "# my settings\nnative-tls = true\n\n[pip]\nindex-url = \"https://keep.me/simple\"\n"
	out := uvWithIndex(in, "https://m.ir/simple/")
	if !strings.HasPrefix(out, `index-url = "https://m.ir/simple/"`) || !strings.Contains(out, `[pip]`+"\n"+`index-url = "https://keep.me/simple"`) {
		t.Fatalf("new key: got\n%s", out)
	}
	again := uvWithIndex(out, "https://other.ir/simple/")
	if strings.Count(again, "index-url") != 2 || !strings.Contains(again, "other.ir") || strings.Contains(again, "m.ir") {
		t.Fatalf("replace key: got\n%s", again)
	}
}

func TestApkRewrite(t *testing.T) {
	in := "https://dl-cdn.alpinelinux.org/alpine/v3.20/main\n#https://dl-cdn.alpinelinux.org/alpine/v3.20/community\n@edge https://dl-cdn.alpinelinux.org/alpine/edge/testing\n/media/cdrom/apks\n"
	out, n := apkRewrite(in, "https://m.ir/alpine/")
	want := "https://m.ir/alpine/v3.20/main\n#https://dl-cdn.alpinelinux.org/alpine/v3.20/community\n@edge https://m.ir/alpine/edge/testing\n/media/cdrom/apks\n"
	if n != 2 || out != want {
		t.Fatalf("got %d\n%s", n, out)
	}
}

func TestPacmanWithServers(t *testing.T) {
	in := "## Worldwide\nServer = https://geo.mirror.pkgbuild.com/$repo/os/$arch\n"
	out := pacmanWithServers(in, []string{"https://a.ir/archlinux/", "https://b.ir/archlinux"})
	if !strings.HasPrefix(out, pacmanMarker+"\nServer = https://a.ir/archlinux/$repo/os/$arch\nServer = https://b.ir/archlinux/$repo/os/$arch\n\n## Worldwide") {
		t.Fatalf("got\n%s", out)
	}
	// A second fix replaces rahyab's block instead of stacking another one.
	out2 := pacmanWithServers(out, []string{"https://c.ir/archlinux"})
	if strings.Count(out2, pacmanMarker) != 1 || strings.Contains(out2, "a.ir") || !strings.HasSuffix(out2, in) {
		t.Fatalf("second fix: got\n%s", out2)
	}
}
