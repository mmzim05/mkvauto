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

func TestSendMovesEncodeAndKeepsRaw(t *testing.T) {
	lib := New(t.TempDir())
	target := NewTarget(t.TempDir(), NewTargetIndex(filepath.Join(t.TempDir(), "index.json")), nil)
	staging := t.TempDir()
	const name = "Heat (1995) [tmdbid-949]"
	if _, err := lib.AddRaw(name, writeTemp(t, staging, "t.mkv"), Info{TMDBID: 949}, false); err != nil {
		t.Fatal(err)
	}
	dir := lib.Dir(name)
	writeTemp(t, dir, name+" - Encoded.mkv")
	writeTemp(t, dir, "poster.jpg")
	os.MkdirAll(filepath.Join(dir, "extras"), 0755)
	writeTemp(t, filepath.Join(dir, "extras"), "t01.mkv")

	removed, err := lib.Send(name, target, name, func(int64, int64) {})
	if err != nil || removed {
		t.Fatalf("Send = %v, %v; want kept folder (raw stays)", removed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "poster.jpg")); err != nil {
		t.Errorf("artwork left with the raw rip: %v", err)
	}
	for _, file := range []string{name + ".mkv", "poster.jpg", "extras/t01.mkv", ".mkvauto.json"} {
		if _, err := os.Stat(filepath.Join(target.Dir(name), file)); err != nil {
			t.Errorf("archive lacks %s: %v", file, err)
		}
	}
	movie, err := lib.Get(name)
	if err != nil || movie.EncodedPath != "" || movie.Path == "" || movie.ArchivedTo == "" {
		t.Fatalf("local movie after send = %+v, %v; want raw only, archived", movie, err)
	}
	removed, err = lib.RemoveRaw(name)
	if err != nil || !removed {
		t.Fatalf("RemoveRaw = %v, %v; want the folder gone", removed, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("local folder still there: %v", err)
	}

	renamed, err := target.Rename(name, "Heat (1995)", Info{MovieTitle: "Heat (1995)"})
	if err != nil || renamed.Path != filepath.Join(target.Dir("Heat (1995)"), "Heat (1995).mkv") {
		t.Fatalf("archive rename = %+v, %v", renamed, err)
	}
	movies, err := target.Movies()
	if err != nil || len(movies) != 1 || movies[0].Artwork != "Heat (1995)" {
		t.Fatalf("archive movies = %+v, %v", movies, err)
	}
}

func TestRemoveRawKeepsUnsentEncode(t *testing.T) {
	lib := New(t.TempDir())
	staging := t.TempDir()
	if _, err := lib.AddRaw("Up", writeTemp(t, staging, "t.mkv"), Info{}, false); err != nil {
		t.Fatal(err)
	}
	writeTemp(t, lib.Dir("Up"), "Up - Encoded.mkv")
	if removed, err := lib.RemoveRaw("Up"); err != nil || removed {
		t.Fatalf("RemoveRaw = %v, %v; want folder kept", removed, err)
	}
	movie, err := lib.Get("Up")
	if err != nil || movie.Path != "" || movie.EncodedPath == "" {
		t.Fatalf("after RemoveRaw = %+v, %v; want encode only", movie, err)
	}
}

// TestArchiveIndex: a second listing takes unchanged folders from the
// index, and a folder whose files changed is read again.
func TestTargetIndex(t *testing.T) {
	root := t.TempDir()
	indexPath := filepath.Join(t.TempDir(), "index.json")
	dir := filepath.Join(root, "Film (2000)")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Film (2000).mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	movies, err := NewTarget(root, NewTargetIndex(indexPath), nil).Movies()
	if err != nil || len(movies) != 1 || movies[0].Artwork != "" {
		t.Fatalf("first listing: %+v, %v", movies, err)
	}

	// The folder's time stays: a new index from the file still answers
	// from what it saved, without seeing the cover.
	cover := filepath.Join(dir, "cover.webp")
	if err := os.WriteFile(cover, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	movies, _ = NewTarget(root, NewTargetIndex(indexPath), nil).Movies()
	if len(movies) != 1 || movies[0].Artwork != "" {
		t.Fatalf("unchanged folder was read again: %+v", movies)
	}

	// Now the folder's time moves: it is read again and the cover counts.
	if err := os.Chtimes(dir, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	movies, _ = NewTarget(root, NewTargetIndex(indexPath), nil).Movies()
	if len(movies) != 1 || movies[0].Artwork != "Film (2000)" {
		t.Fatalf("changed folder: %+v", movies)
	}
}

func TestMatchFolder(t *testing.T) {
	folders := []string{"Avengers_ Infinity War (2018)", "WALL·E (2008)", "Avatar (2009)"}
	cases := map[string]string{
		"Avengers: Infinity War (2018) [tmdbid-299536]": "Avengers_ Infinity War (2018)",
		"Avatar (2009) [tmdbid-19995]":                  "Avatar (2009)",
		"Avatar The Way of Water (2022) [tmdbid-76600]": "",
		"WALL-E (2008)": "WALL·E (2008)",
	}
	for name, want := range cases {
		if got := MatchFolder(name, folders); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

// TestSendOverExisting: sending into the folder of the same film names the
// encode after it and deletes the earlier version, keeping its extras.
func TestSendOverExisting(t *testing.T) {
	lib := New(t.TempDir())
	name := "Avatar (2009) [tmdbid-19995]"
	dir := lib.Dir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+" - Encoded.mkv"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	old := filepath.Join(root, "Avatar (2009)")
	if err := os.MkdirAll(filepath.Join(old, "extras"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Avatar (2009).mkv", "Avatar 2009.mp4", "extras/Trailer.mkv", "cover.webp"} {
		if err := os.WriteFile(filepath.Join(old, f), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	target := NewTarget(root, nil, nil)
	if _, err := lib.Send(name, target, "Avatar (2009)", func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(old, "Avatar (2009).mkv")); string(data) != "new" {
		t.Errorf("encode not sent over the old one: %q", data)
	}
	for f, want := range map[string]bool{"Avatar 2009.mp4": false, "extras/Trailer.mkv": true, "cover.webp": true} {
		if _, err := os.Stat(filepath.Join(old, f)); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", f, err == nil, want)
		}
	}
}

func TestExtrasKeepTheirRawHiddenAndTheirEncodeWhereJellyfinLooks(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	lib := New(root)
	if _, err := lib.AddRaw("HEAT", writeTemp(t, staging, "title_t00.mkv"),
		Info{DiscName: "HEAT"}, false); err != nil {
		t.Fatal(err)
	}
	extra, err := lib.AddExtra("HEAT", writeTemp(t, staging, "title_t01.mkv"), "Making of")
	if err != nil {
		t.Fatal(err)
	}
	dir := lib.Dir("HEAT")
	if extra.Name != "Making of" ||
		extra.Raw != filepath.Join(dir, ".raw-extras", "Making of.mkv") ||
		extra.Encoded != filepath.Join(dir, "extras", "Making of.mkv") {
		t.Fatalf("extra = %+v", extra)
	}
	if data, err := os.ReadFile(extra.Raw); err != nil || string(data) != "title_t01.mkv" {
		t.Fatalf("raw extra %q, %v; want the ripped file moved there", data, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "extras")); len(entries) != 0 {
		t.Fatalf("extras/ holds %d files before any encode; the raw must stay out of it", len(entries))
	}

	movie, err := lib.Get("HEAT")
	if err != nil || len(movie.Extras) != 1 || movie.Extras[0].Encoded != "" ||
		movie.Extras[0].Raw != extra.Raw {
		t.Fatalf("movie extras %+v, %v; want one with no encode yet", movie.Extras, err)
	}
	writeTemp(t, filepath.Join(dir, "extras"), "Making of.mkv")
	movie, _ = lib.Get("HEAT")
	if movie.Extras[0].Encoded != extra.Encoded {
		t.Fatalf("movie extras %+v; want the encode found once it exists", movie.Extras)
	}
}

func TestExtrasWithNoNameOrATakenNameGetNumbers(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	lib := New(root)
	lib.AddRaw("HEAT", writeTemp(t, staging, "title_t00.mkv"), Info{}, false)
	var names []string
	for _, title := range []string{"", "", "Bonus", "Bonus", "Bonus"} {
		extra, err := lib.AddExtra("HEAT", writeTemp(t, staging, "t.mkv"), title)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, extra.Name)
	}
	if got := strings.Join(names, ","); got != "Extra 1,Extra 2,Bonus,Bonus 2,Bonus 3" {
		t.Fatalf("names = %s", got)
	}
}

func TestRenamingAMovieCarriesItsExtrasAlong(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	lib := New(root)
	lib.AddRaw("HEAT", writeTemp(t, staging, "title_t00.mkv"), Info{}, false)
	lib.AddExtra("HEAT", writeTemp(t, staging, "t.mkv"), "Making of")
	writeTemp(t, filepath.Join(lib.Dir("HEAT"), "extras"), "Making of.mkv")
	renamed, err := lib.Rename("HEAT", "Heat (1995) [tmdbid-949]", Info{})
	if err != nil {
		t.Fatal(err)
	}
	if len(renamed.Extras) != 1 || renamed.Extras[0].Encoded == "" ||
		!strings.Contains(renamed.Extras[0].Raw, "Heat (1995)") {
		t.Fatalf("extras after the rename = %+v", renamed.Extras)
	}
}
