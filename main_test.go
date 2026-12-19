package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
)

func TestDiscTypeComesFromTheFlagOrTheFileSize(t *testing.T) {
	cases := []struct {
		text string
		size int64
		want disk.DiscType
	}{
		{"BluRay", 0, disk.DiscTypeBluRay},
		{"4k", 0, disk.DiscTypeUHD4K},
		{"dvd", 50 << 30, disk.DiscTypeDVD},
		{"auto", 9 << 30, disk.DiscTypeBluRay},
		{"auto", 4 << 30, disk.DiscTypeDVD},
	}
	for _, c := range cases {
		got, err := parseDiscType(c.text, c.size)
		if err != nil || got != c.want {
			t.Errorf("%s at %d bytes: %v, %v; want %v", c.text, c.size, got, err, c.want)
		}
	}
	if _, err := parseDiscType("vhs", 0); err == nil {
		t.Error("accepted an unknown disc type")
	}
}

func TestEncodeGoesNextToTheSource(t *testing.T) {
	cases := map[string]string{
		"/lib/Heat (1995)/Heat (1995) - Raw.mkv": "/lib/Heat (1995)/Heat (1995) - Encoded.mkv",
		"/home/me/clip.mkv":                      "/home/me/clip_encoded.mkv",
	}
	for source, want := range cases {
		if got := defaultOutput(source); got != want {
			t.Errorf("%s: %s; want %s", source, got, want)
		}
	}
}

func TestWebPageStaysOnThisComputerUnlessAsked(t *testing.T) {
	t.Setenv("MKVAUTO_LISTEN", "")
	cases := map[string]string{"": "127.0.0.1:8080", ":8080": ":8080", "off": ""}
	for configured, want := range cases {
		cfg := &config.Config{WebListen: configured}
		if got := webListen(cfg); got != want {
			t.Errorf("web_listen %q: %q; want %q", configured, got, want)
		}
	}
	t.Setenv("MKVAUTO_LISTEN", ":9000")
	if got := webListen(&config.Config{WebListen: "127.0.0.1:1"}); got != ":9000" {
		t.Errorf("MKVAUTO_LISTEN did not win: %q", got)
	}
}

// TestNoLargeOrMediaFilesAreTracked keeps film material out of the
// repository: the encoder test clips live in an ignored folder (#106), and
// a stray sample, rip or disc image must never be committed.
func TestNoLargeOrMediaFilesAreTracked(t *testing.T) {
	out, err := exec.Command("git", "ls-files", "-z").Output()
	if err != nil {
		t.Skip("not a git checkout")
	}
	const limit = 10 << 20
	for _, name := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if name == "" {
			continue
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".mkv", ".m2ts", ".iso", ".mp4", ".mts":
			t.Errorf("%s is a media file and must not be tracked", name)
			continue
		}
		info, err := os.Stat(name)
		if err != nil {
			continue // deleted in the working tree
		}
		if info.Size() > limit {
			t.Errorf("%s is %d MB; tracked files stay under 10 MB", name, info.Size()>>20)
		}
	}
}
