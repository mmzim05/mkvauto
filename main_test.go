package main

import (
	"testing"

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
