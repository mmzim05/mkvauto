package library

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTemp(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(name), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFolderName(t *testing.T) {
	tests := []struct {
		title, year string
		id          int
		want        string
	}{
		{"Heat", "1995", 949, "Heat (1995) [tmdbid-949]"},
		{"Star Wars: Episode IV", "1977", 11, "Star Wars - Episode IV (1977) [tmdbid-11]"},
		{"Who?", "", 0, "Who"},
	}
	for _, tt := range tests {
		if got := FolderName(tt.title, tt.year, tt.id); got != tt.want {
			t.Errorf("FolderName(%q) = %q, want %q", tt.title, got, tt.want)
		}
	}
	if got := LabelFolderName("NIGHTMARE_BEFORE_XMAS"); got != "NIGHTMARE BEFORE XMAS" {
		t.Errorf("LabelFolderName = %q", got)
	}
}

func TestAddRawListAndRename(t *testing.T) {
	root := t.TempDir()
	staging := t.TempDir()
	lib := New(root)
	info := Info{DiscName: "HEAT", TitleName: "title", RippedAt: time.Now()}

	movie, err := lib.AddRaw("HEAT", writeTemp(t, staging, "title_t00.mkv"), info, false)
	if err != nil {
		t.Fatal(err)
	}
	if movie.Path != filepath.Join(root, "Movies", "HEAT", "HEAT - Raw.mkv") {
		t.Fatalf("raw rip at %s", movie.Path)
	}

	// A second rip of the same disc never replaces the first by accident.
	second, err := lib.AddRaw("HEAT", writeTemp(t, staging, "title_t00.mkv"), info, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Movies", "HEAT", "HEAT - Raw 2.mkv")); err != nil {
		t.Fatalf("second rip not kept beside the first: %v (got %s)", err, second.Path)
	}

	found, err := lib.FindByDisc("HEAT")
	if err != nil || len(found) != 1 {
		t.Fatalf("FindByDisc = %v, %v; want the HEAT folder", found, err)
	}

	// Naming the movie renames the folder and the files named after it.
	writeTemp(t, lib.Dir("HEAT"), "HEAT - Encoded.mkv")
	info.MovieTitle = "Heat (1995)"
	renamed, err := lib.Rename("HEAT", "Heat (1995) [tmdbid-949]", info)
	if err != nil {
		t.Fatal(err)
	}
	newDir := lib.Dir("Heat (1995) [tmdbid-949]")
	if renamed.Path != filepath.Join(newDir, "Heat (1995) [tmdbid-949] - Raw.mkv") ||
		renamed.EncodedPath != filepath.Join(newDir, "Heat (1995) [tmdbid-949] - Encoded.mkv") ||
		renamed.MovieTitle != "Heat (1995)" {
		t.Fatalf("renamed movie = %+v", renamed)
	}

	movies, err := lib.Movies()
	if err != nil || len(movies) != 1 || movies[0].ID != "Heat (1995) [tmdbid-949]" {
		t.Fatalf("Movies = %+v, %v", movies, err)
	}
}

func TestNamesStayInsideLibrary(t *testing.T) {
	lib := New(t.TempDir())
	for _, name := range []string{"", ".", "..", "../x", "a/b"} {
		if _, err := lib.Get(name); err == nil {
			t.Errorf("Get(%q) accepted a name outside the library", name)
		}
		if _, err := lib.AddRaw(name, "/nonexistent", Info{}, false); err == nil {
			t.Errorf("AddRaw(%q) accepted a name outside the library", name)
		}
	}
}
