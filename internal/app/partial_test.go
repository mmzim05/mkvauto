package app

import (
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
	if err := os.WriteFile(file, []byte("first part"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // one poll
	f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(" and more")
	f.Close()
	os.Remove(file) // MakeMKV's delete after the failure

	kept, size := p.finish(cancel, true, filepath.Join(dir, "Film - Partial.mkv"))
	data, err := os.ReadFile(kept)
	if err != nil || string(data) != "first part and more" || size != int64(len(data)) {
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
