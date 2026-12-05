package tmdb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanDiscName(t *testing.T) {
	tests := map[string]string{
		"ALIEN_SE_WIDESCREEN_D1":        "ALIEN",
		"HEAT_16X9":                     "HEAT",
		"The.Matrix.1999.1080p.BluRay":  "The Matrix 1999",
		"T2":                            "T2",
		"D2_THE_MIGHTY_DUCKS":           "D2 THE MIGHTY DUCKS",
		"GLADIATOR_EXTENDED_EDITION_D2": "GLADIATOR",
		"JAWS_25TH_ANNIVERSARY_EDITION": "JAWS",
		"US":                            "US",
		"SE7EN":                         "SE7EN",
		"STAR_WARS_EPISODE_IV_DISC_1":   "STAR WARS EPISODE IV",
		"Blade Runner 2049 [4K UHD]":    "Blade Runner 2049",
		"BACK_TO_THE_FUTURE_T00":        "BACK TO THE FUTURE",
		"NIGHTMAREBEFOREXMAS_US":        "NIGHTMAREBEFOREXMAS",
		"THE_NIGHTMARE_BEFORE_XMAS_UK":  "THE NIGHTMARE BEFORE Christmas",
	}
	for label, want := range tests {
		if got := cleanDiscName(label); got != want {
			t.Errorf("cleanDiscName(%q) = %q, want %q", label, got, want)
		}
	}
}

func TestParseDiscNameYear(t *testing.T) {
	tests := []struct{ label, title, year string }{
		{"WAR_OF_THE_WORLDS_2005", "WAR OF THE WORLDS", "2005"},
		{"2001_A_SPACE_ODYSSEY", "2001 A SPACE ODYSSEY", ""},
		{"1917", "1917", ""},
		{"BLADE_RUNNER_2049", "BLADE RUNNER 2049", ""}, // future year
	}
	for _, tt := range tests {
		title, year := parseDiscName(tt.label)
		if title != tt.title || year != tt.year {
			t.Errorf("parseDiscName(%q) = %q, %q; want %q, %q",
				tt.label, title, year, tt.title, tt.year)
		}
	}
}

// fakeTMDB serves search results keyed by query and counts requests.
func fakeTMDB(t *testing.T, results map[string][]Movie,
	failFirst int) (*httptest.Server, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls <= failFirst {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if r.URL.Path != "/search/movie" {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(SearchResult{
				Results: results[r.URL.Query().Get("query")],
			})
		}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func testClient(baseURL, key string) *Client {
	c := NewClient(key)
	c.baseURL = baseURL
	c.imageBaseURL = baseURL
	c.retryDelay = 0
	return c
}

func TestSearchMovieDropsTrailingWords(t *testing.T) {
	srv, _ := fakeTMDB(t, map[string][]Movie{
		"HEAT": {{ID: 949, Title: "Heat", ReleaseDate: "1995-12-15"}},
	}, 0)
	movies, err := testClient(srv.URL, "key").SearchMovies("HEAT_LIMITED_PRINT")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) == 0 || movies[0].ID != 949 {
		t.Fatalf("got %+v, want Heat (949)", movies)
	}
}

func TestSearchMoviePrefersExactTitleAndYear(t *testing.T) {
	srv, _ := fakeTMDB(t, map[string][]Movie{
		"Dune": {
			{ID: 1, Title: "Dune: Part Two", ReleaseDate: "2024-02-27"},
			{ID: 2, Title: "Dune", ReleaseDate: "1984-12-14"},
			{ID: 3, Title: "Dune", ReleaseDate: "2021-09-15"},
		},
	}, 0)
	movies, err := testClient(srv.URL, "key").SearchMovies("Dune_2021")
	if err != nil {
		t.Fatal(err)
	}
	// Exact title and year first, then the other exact title, then the rest.
	got := []int{}
	for _, m := range movies {
		got = append(got, m.ID)
	}
	if len(got) != 3 || got[0] != 3 || got[1] != 2 || got[2] != 1 {
		t.Fatalf("ranked IDs = %v, want [3 2 1]", got)
	}
}

func TestSearchMovieRetriesServerErrors(t *testing.T) {
	srv, calls := fakeTMDB(t, map[string][]Movie{
		"ALIEN": {{ID: 348, Title: "Alien"}},
	}, 2)
	movies, err := testClient(srv.URL, "key").SearchMovies("ALIEN")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].ID != 348 || *calls != 3 {
		t.Fatalf("got %+v after %d calls, want Alien after 3", movies, *calls)
	}
}

func TestBearerTokenUsesAuthorizationHeader(t *testing.T) {
	const token = "eyJhbGciOiJIUzI1NiJ9.test"
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token ||
				r.URL.Query().Has("api_key") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(SearchResult{
				Results: []Movie{{ID: 7, Title: "Heat"}},
			})
		}))
	defer srv.Close()
	movies, err := testClient(srv.URL, token).SearchMovies("HEAT")
	if err != nil || len(movies) != 1 {
		t.Fatalf("search with bearer token: %+v, %v", movies, err)
	}
}

func TestDownloadArtworkSavesChoicesAndReportsFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/original/missing.jpg" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte("image"))
		}))
	defer srv.Close()
	dir := t.TempDir()
	info := &MovieInfo{Title: "Heat", Year: "1995",
		Logos: []Image{{FilePath: "/logo.png"}}}

	saved, err := testClient(srv.URL, "key").DownloadArtwork(info, dir,
		Artwork{Path: "/poster2.jpg"}, Artwork{Path: "/missing.jpg"})
	if saved != 2 || err == nil {
		t.Fatalf("saved %d, err %v; want 2 saved and an error", saved, err)
	}
	for _, name := range []string{"poster.jpg", "logo.png", "movie.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s missing: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "backdrop.jpg.part")); err == nil {
		t.Errorf("partial download left behind")
	}
}

func TestDownloadArtworkSavesUpload(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n" + "rest of image")
	dir := t.TempDir()
	info := &MovieInfo{Title: "Heat"}
	saved, err := NewClient("key").DownloadArtwork(info, dir,
		Artwork{Upload: png}, Artwork{})
	if err != nil || saved != 1 {
		t.Fatalf("saved %d, err %v; want 1, nil", saved, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "poster.png")); err != nil {
		t.Errorf("poster.png missing: %v", err)
	}
}

func TestUploadExtRejectsNonImages(t *testing.T) {
	if _, err := UploadExt([]byte("<html><script>")); err == nil {
		t.Error("HTML accepted as an image")
	}
	big := make([]byte, MaxUploadBytes+1)
	copy(big, "\xff\xd8\xff")
	if _, err := UploadExt(big); err == nil {
		t.Error("oversized image accepted")
	}
	if ext, err := UploadExt([]byte("\xff\xd8\xff\xe0 jpeg")); err != nil ||
		ext != ".jpg" {
		t.Errorf("UploadExt(jpeg) = %q, %v; want .jpg", ext, err)
	}
}

func TestSearchMoviesRunTogetherLabel(t *testing.T) {
	catalog := []Movie{
		{ID: 23, Title: "A Nightmare on Elm Street"},
		{ID: 9479, Title: "The Nightmare Before Christmas"},
		{ID: 77, Title: "Nightmare Alley"},
	}
	// Like TMDB: a query matches titles with a word that starts with it.
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			query := strings.ToLower(r.URL.Query().Get("query"))
			var found []Movie
			for _, m := range catalog {
				for _, word := range strings.Fields(strings.ToLower(m.Title)) {
					if strings.HasPrefix(word, query) {
						found = append(found, m)
						break
					}
				}
			}
			json.NewEncoder(w).Encode(SearchResult{Results: found})
		}))
	defer srv.Close()

	movies, err := testClient(srv.URL, "key").SearchMovies("NIGHTMAREBEFOREXMAS_US")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].ID != 9479 {
		t.Fatalf("got %+v, want only The Nightmare Before Christmas", movies)
	}
}

func TestSimilarity(t *testing.T) {
	if got := similarity(squashTitle("The Nightmare Before Christmas"),
		squashTitle("NIGHTMAREBEFOREXMAS")); got != 1 {
		t.Errorf("squashed titles differ: similarity %v", got)
	}
	if got := similarity("nightmareonelmstreet", "nightmarebeforexmas"); got >= minSquashedSimilarity {
		t.Errorf("unrelated titles scored %v", got)
	}
}

func TestSaveArtworkReplacesOtherFormats(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"poster.jpg", "poster.webp", "logo.svg", "backdrop.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("old"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	c := &Client{}
	if err := c.saveArtwork(Artwork{Upload: png}, dir, "poster"); err != nil {
		t.Fatal(err)
	}
	removeImages(dir, "logo", "")
	for file, want := range map[string]bool{
		"poster.png": true, "poster.jpg": false, "poster.webp": false,
		"logo.svg": false, "backdrop.jpg": true,
	} {
		if _, err := os.Stat(filepath.Join(dir, file)); (err == nil) != want {
			t.Errorf("%s present = %v, want %v", file, err == nil, want)
		}
	}
}

func TestResembles(t *testing.T) {
	cases := []struct {
		label, title string
		want         bool
	}{
		{"LOGICAL_VOLUME_ID", "Emotional Logical", false},
		{"THE_PASSION_OF_THE_CHRIST", "The Passion of the Christ", true},
		{"NIGHTMAREBEFOREXMAS", "The Nightmare Before Christmas", true},
		{"INTERSTELLAR", "Interstellar", true},
		{"AVATAR_2009", "Avatar", true},
		{"FLYBOYS", "Flyboys", true},
	}
	for _, c := range cases {
		if got := Resembles(c.label, c.title); got != c.want {
			t.Errorf("Resembles(%q, %q) = %v, want %v", c.label, c.title, got, c.want)
		}
	}
}
