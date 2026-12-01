package library

import (
	"os"
	"path/filepath"
	"strings"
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

	found, err := lib.FindDuplicates("HEAT", 0)
	if err != nil || len(found) != 1 {
		t.Fatalf("FindDuplicates = %v, %v; want the HEAT folder", found, err)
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

func TestFindDuplicatesByFilmThenLabel(t *testing.T) {
	root := t.TempDir()
	lib := New(root)
	staging := t.TempDir()
	add := func(name string, info Info) {
		t.Helper()
		if _, err := lib.AddRaw(name, writeTemp(t, staging, name+".mkv"), info, false); err != nil {
			t.Fatal(err)
		}
	}
	// Two films whose discs share the label DISC_1; one is named.
	add("Heat (1995) [tmdbid-949]", Info{DiscName: "DISC_1", TMDBID: 949, MovieTitle: "Heat (1995)"})
	add("DISC_1", Info{DiscName: "DISC_1"})

	cases := []struct {
		disc   string
		tmdbID int
		want   []string
	}{
		{"DISC_1", 949, []string{"Heat (1995) [tmdbid-949]"}}, // same film
		{"DISC_1", 680, nil},              // another film with the same label
		{"DISC_1", 0, []string{"DISC_1"}}, // unnamed: the unnamed rip only
		{"OTHER", 0, nil},
	}
	for _, c := range cases {
		found, err := lib.FindDuplicates(c.disc, c.tmdbID)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range found {
			got = append(got, m.ID)
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("FindDuplicates(%q, %d) = %v, want %v", c.disc, c.tmdbID, got, c.want)
		}
	}
}

func TestRemoveArtworkOnlyKeepsRealMovies(t *testing.T) {
	lib := New(t.TempDir())
	staging := t.TempDir()
	artworkOnly := "The Polar Express (2004) [tmdbid-5255]"
	if err := os.MkdirAll(lib.Dir(artworkOnly), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"poster.jpg", "backdrop.jpg", "logo.png", "movie.txt"} {
		writeTemp(t, lib.Dir(artworkOnly), name)
	}
	ripped := "Avatar (2009) [tmdbid-19995]"
	if _, err := lib.AddRaw(ripped, writeTemp(t, staging, "t.mkv"), Info{TMDBID: 19995}, false); err != nil {
		t.Fatal(err)
	}
	writeTemp(t, lib.Dir(ripped), "poster.jpg")

	if err := lib.RemoveArtworkOnly(artworkOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lib.Dir(artworkOnly)); !os.IsNotExist(err) {
		t.Errorf("artwork-only folder kept: %v", err)
	}
	if err := lib.RemoveArtworkOnly(ripped); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lib.Dir(ripped)); err != nil {
		t.Errorf("folder with a rip removed: %v", err)
	}
	if err := lib.RemoveArtworkOnly("Missing (2000) [tmdbid-1]"); err != nil {
		t.Errorf("missing folder: %v", err)
	}
}
