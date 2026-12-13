package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file MakeMKV deletes after a failed rip stays under the partial link.
func TestKeepPartialSurvivesDelete(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	if err := os.Mkdir(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := keepPartial(ctx, staging, filepath.Join(dir, ".partial.mkv"))
	file := filepath.Join(staging, "title_t00.mkv")
	start := make([]byte, 1372)
	copy(start, "This file was not properly finalized\n\n")
	start = append(append(start, tracksID...), "first part"...)
	if err := os.WriteFile(file, start, 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // one poll
	f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(" and more")
	f.Close()
	os.Remove(file) // MakeMKV's delete after the failure

	kept, size := p.finish(cancel, true, filepath.Join(dir, "Film - Partial.mkv"))
	data, err := os.ReadFile(kept)
	if err != nil || !bytes.HasSuffix(data, []byte("first part and more")) ||
		!bytes.HasPrefix(data, matroskaHeader()) || size != int64(len(data)) {
		t.Fatalf("kept %q (%d bytes): %q, %v", kept, size, data, err)
	}
}

func TestKeepPartialDropsASuccessfulRip(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	os.Mkdir(staging, 0o755)
	os.WriteFile(filepath.Join(staging, "t.mkv"), []byte("x"), 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	p := keepPartial(ctx, staging, filepath.Join(dir, ".partial.mkv"))
	time.Sleep(200 * time.Millisecond)
	if kept, _ := p.finish(cancel, false, filepath.Join(dir, "x.mkv")); kept != "" {
		t.Fatalf("kept %q after a good rip", kept)
	}
	if _, err := os.Stat(filepath.Join(dir, ".partial.mkv")); err == nil {
		t.Fatal("link left behind")
	}
}

func TestFixUnfinalized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.mkv")
	data := make([]byte, 5000)
	copy(data, "This file was not properly finalized\n\n\n")
	copy(data[1372:], tracksID)
	copy(data[1376:], "tracks-and-clusters")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fixUnfinalized(path); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	header := matroskaHeader()
	if !bytes.HasPrefix(got, header) || got[len(header)] != 0xec ||
		!bytes.Equal(got[1372:1376], tracksID) || len(got) != len(data) {
		t.Fatalf("not repaired: %x", got[:80])
	}
	if err := fixUnfinalized(path); err != nil { // already fixed: left alone
		t.Fatal(err)
	}
}
