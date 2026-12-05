package tmdb

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL      = "https://api.themoviedb.org/3"
	defaultImageBaseURL = "https://image.tmdb.org/t/p"
	webBaseURL          = "https://www.themoviedb.org/movie"

	maxAttempts   = 3
	maxRetryAfter = 10 * time.Second
	// MaxCandidates is how many search results are offered for a disc.
	MaxCandidates = 5
	// ArtworkOffered is how many covers and backdrops are offered; the UI
	// shows a few at a time.
	ArtworkOffered = 24
	// MaxUploadBytes caps a user's own cover or backdrop.
	MaxUploadBytes = 20 << 20
)

// Artwork is one image to save: a TMDB image path, or the user's own image.
type Artwork struct {
	Path   string
	Upload []byte
}

// uploadTypes maps the image types accepted as uploads to their extension.
var uploadTypes = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
}

// UploadExt checks a user's image (size and content, not its name) and
// returns the extension to save it with.
func UploadExt(data []byte) (string, error) {
	if len(data) > MaxUploadBytes {
		return "", fmt.Errorf("image is %d MB; the limit is %d MB",
			len(data)>>20, MaxUploadBytes>>20)
	}
	ext, ok := uploadTypes[http.DetectContentType(data)]
	if !ok {
		return "", fmt.Errorf("image must be JPEG, PNG or WebP")
	}
	return ext, nil
}

type Client struct {
	apiKey  string
	baseURL string
	// imageBaseURL is followed by a size ("original", "w342") and the path.
	imageBaseURL string
	retryDelay   time.Duration
	httpClient   *http.Client
}

type SearchResult struct {
	Results []Movie `json:"results"`
}

type Movie struct {
	ID          int     `json:"id"`
	Title       string  `json:"title"`
	ReleaseDate string  `json:"release_date"`
	Overview    string  `json:"overview"`
	PosterPath  string  `json:"poster_path"`
	VoteAverage float64 `json:"vote_average"`
	// Genres is only filled by a movie lookup (MovieByID), not by search.
	Genres []Genre `json:"genres,omitempty"`
}

// Genre is a TMDB genre such as "Animation".
type Genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type ImagesResult struct {
	Backdrops []Image `json:"backdrops"`
	Logos     []Image `json:"logos"`
	Posters   []Image `json:"posters"`
}

type Image struct {
	FilePath string  `json:"file_path"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	VoteAvg  float64 `json:"vote_average"`
}

// MovieInfo contains all TMDB data for a movie
type MovieInfo struct {
	ID         int
	Title      string
	Year       string
	FolderName string
	WebURL     string
	Logos      []Image
	Posters    []Image
	Backdrops  []Image
}

// NewClient accepts either a v3 API key or a v4 API Read Access Token.
func NewClient(apiKey string) *Client {
	return &Client{
		apiKey:       strings.TrimSpace(apiKey),
		baseURL:      defaultBaseURL,
		imageBaseURL: defaultImageBaseURL,
		retryDelay:   time.Second,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// MovieInfoFor returns the folder name, web link and images for a movie.
// Missing images are not an error: the movie still names the folder.
func (c *Client) MovieInfoFor(movie Movie) (*MovieInfo, error) {
	images, err := c.GetMovieImages(movie.ID)
	if err != nil {
		images = &ImagesResult{}
	}

	year := movie.Year()
	folderName := sanitizeForFilesystem(movie.Title)
	if year != "" {
		folderName = fmt.Sprintf("%s (%s)", folderName, year)
	}

	return &MovieInfo{
		ID:         movie.ID,
		Title:      movie.Title,
		Year:       year,
		FolderName: folderName,
		WebURL:     fmt.Sprintf("%s/%d", webBaseURL, movie.ID),
		Logos:      images.Logos,
		Posters:    images.Posters,
		Backdrops:  images.Backdrops,
	}, nil
}

// Year returns the release year, or "" when TMDB has no release date.
func (m Movie) Year() string {
	if len(m.ReleaseDate) >= 4 {
		return m.ReleaseDate[:4]
	}
	return ""
}

// ImageURL returns the URL of an image at a TMDB size such as "w342".
func (c *Client) ImageURL(filePath, size string) string {
	return c.imageBaseURL + "/" + size + filePath
}

// SearchMovies returns up to MaxCandidates matches for a disc name, best
// match first. Disc labels often carry words TMDB does not know, so when
// the full name finds nothing it retries with trailing words dropped.
func (c *Client) SearchMovies(discName string) ([]Movie, error) {
	title, year := parseDiscName(discName)
	if c.apiKey == "" {
		return nil, fmt.Errorf("TMDB API key not configured")
	}
	for _, query := range searchQueries(title) {
		movies, err := c.search(query, year)
		if err != nil {
			return nil, err
		}
		if len(movies) == 0 && year != "" {
			if movies, err = c.search(query, ""); err != nil {
				return nil, err
			}
		}
		if len(movies) > 0 {
			return rankMatches(movies, query, year), nil
		}
	}
	return c.searchSquashed(title)
}

// squashedPrefixes are the label prefix lengths tried by searchSquashed,
// longest first: TMDB only matches a query that starts a word, and the
// label's first word has an unknown length.
var squashedPrefixes = []int{10, 8, 6, 4}

// minSquashedSimilarity is how close a squashed title must be to the
// squashed label (1 = identical) to count as a match.
const minSquashedSimilarity = 0.8

// searchSquashed finds movies for labels whose words run together, such as
// "NIGHTMAREBEFOREXMAS": it searches the start of the label and keeps the
// results whose squashed title is close to the squashed label.
func (c *Client) searchSquashed(title string) ([]Movie, error) {
	label := squashTitle(title)
	if len(label) < 6 {
		return nil, nil
	}
	tried := map[string]bool{}
	for _, n := range squashedPrefixes {
		if n > len(label) {
			n = len(label)
		}
		prefix := label[:n]
		if tried[prefix] {
			continue
		}
		tried[prefix] = true
		movies, err := c.search(prefix, "")
		if err != nil {
			return nil, err
		}
		type scored struct {
			movie Movie
			score float64
		}
		var close []scored
		for _, m := range movies {
			score := similarity(squashTitle(m.Title), label)
			if score >= minSquashedSimilarity {
				close = append(close, scored{m, score})
			}
		}
		if len(close) == 0 {
			continue
		}
		sort.SliceStable(close, func(i, j int) bool {
			return close[i].score > close[j].score
		})
		matches := []Movie{}
		for _, sc := range close {
			if len(matches) == MaxCandidates {
				break
			}
			matches = append(matches, sc.movie)
		}
		return matches, nil
	}
	return nil, nil
}

// squashTitle lowercases a title, drops a leading "the", writes
// "christmas" as "xmas" (labels use either) and removes everything but
// letters and digits.
func squashTitle(title string) string {
	s := nonAlnumPattern.ReplaceAllString(strings.ToLower(title), "")
	s = strings.TrimPrefix(s, "the")
	return strings.ReplaceAll(s, "christmas", "xmas")
}

// similarity is 1 minus the edit distance relative to the longer string.
func similarity(a, b string) float64 {
	longest := max(len(a), len(b))
	if longest == 0 {
		return 1
	}
	return 1 - float64(editDistance(a, b))/float64(longest)
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// minResemblance is how close a title must be to a disc label (squashed,
// 1 = identical) to be taken without asking.
const minResemblance = 0.6

// Resembles reports whether title looks like the movie a disc label names:
// their squashed forms are close, or one holds the other. Generic labels
// ("LOGICAL_VOLUME_ID") resemble nothing TMDB finds for them.
func Resembles(discName, title string) bool {
	name, _ := parseDiscName(discName)
	label, movie := squashTitle(name), squashTitle(title)
	if label == "" || movie == "" {
		return false
	}
	return strings.Contains(label, movie) || strings.Contains(movie, label) ||
		similarity(label, movie) >= minResemblance
}

// MovieByID fetches one movie, e.g. one the user picked from a search.
func (c *Client) MovieByID(id int) (Movie, error) {
	var movie Movie
	if err := c.getJSON(fmt.Sprintf("/movie/%d", id), url.Values{},
		&movie); err != nil {
		return Movie{}, fmt.Errorf("TMDB movie %d: %w", id, err)
	}
	return movie, nil
}

// SearchQuery is the cleaned search text for a disc name, to prefill a
// manual search.
func SearchQuery(discName string) string {
	title, year := parseDiscName(discName)
	return strings.TrimSpace(title + " " + year)
}

// SearchTitle searches TMDB for a movie title, of year when it is not
// "", best match first.
func (c *Client) SearchTitle(title, year string) ([]Movie, error) {
	return c.search(title, year)
}

func (c *Client) search(query, year string) ([]Movie, error) {
	params := url.Values{"query": {query}}
	if year != "" {
		params.Set("year", year)
	}
	var result SearchResult
	if err := c.getJSON("/search/movie", params, &result); err != nil {
		return nil, fmt.Errorf("TMDB search for %q: %w", query, err)
	}
	return result.Results, nil
}

// GetMovieImages fetches logos, posters and backdrops, best voted first.
func (c *Client) GetMovieImages(movieID int) (*ImagesResult, error) {
	// English and text-free images only; other languages are rarely wanted.
	params := url.Values{"include_image_language": {"en,null"}}
	var result ImagesResult
	path := fmt.Sprintf("/movie/%d/images", movieID)
	if err := c.getJSON(path, params, &result); err != nil {
		return nil, fmt.Errorf("TMDB images for movie %d: %w", movieID, err)
	}
	sortImages(result.Logos)
	sortImages(result.Posters)
	sortImages(result.Backdrops)
	return &result, nil
}

// DownloadArtwork saves the chosen cover and backdrop, the best voted logo
// and a movie.txt into destDir. An empty Artwork skips that image. It
// returns the number of images saved and an error naming every failure.
func (c *Client) DownloadArtwork(info *MovieInfo, destDir string,
	cover, backdrop Artwork) (int, error) {
	if info == nil {
		return 0, nil
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return 0, fmt.Errorf("create artwork directory: %w", err)
	}

	logo := Artwork{}
	if len(info.Logos) > 0 {
		logo.Path = info.Logos[0].FilePath
	}
	images := []struct {
		name string
		art  Artwork
	}{
		// Jellyfin's artwork names.
		{"poster", cover},
		{"backdrop", backdrop},
		{"logo", logo},
	}
	saved := 0
	var errs []error
	for _, img := range images {
		err := c.saveArtwork(img.art, destDir, img.name)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", img.name, err))
		case img.art.Path != "" || len(img.art.Upload) > 0:
			saved++
		case img.name == "logo":
			// This movie has no logo: drop one left by an earlier movie.
			removeImages(destDir, img.name, "")
		}
	}

	infoPath := filepath.Join(destDir, "movie.txt")
	infoContent := fmt.Sprintf("Title: %s\nYear: %s\nTMDB: %s\n",
		info.Title, info.Year, info.WebURL)
	if err := os.WriteFile(infoPath, []byte(infoContent), 0644); err != nil {
		errs = append(errs, fmt.Errorf("movie.txt: %w", err))
	}
	return saved, errors.Join(errs...)
}

// saveArtwork writes an uploaded image, or downloads a TMDB one, as
// destDir/name plus the image's extension. The same image in another
// format (an earlier movie's poster.png next to a new poster.jpg) is
// removed, so Jellyfin never shows a stale one.
func (c *Client) saveArtwork(art Artwork, destDir, name string) error {
	var dest string
	var err error
	switch {
	case len(art.Upload) > 0:
		ext, extErr := UploadExt(art.Upload)
		if extErr != nil {
			return extErr
		}
		dest = filepath.Join(destDir, name+ext)
		err = writeFileAtomic(dest, bytes.NewReader(art.Upload))
	case art.Path != "":
		dest = filepath.Join(destDir, name+filepath.Ext(art.Path))
		err = c.downloadImage(art.Path, dest)
	default:
		return nil
	}
	if err == nil {
		removeImages(destDir, name, filepath.Base(dest))
	}
	return err
}

// imageExts are the formats artwork is saved in.
var imageExts = []string{".jpg", ".jpeg", ".png", ".webp", ".svg"}

// removeImages deletes destDir/name.<image ext> except the file keep.
func removeImages(destDir, name, keep string) {
	for _, ext := range imageExts {
		if file := name + ext; file != keep {
			os.Remove(filepath.Join(destDir, file))
		}
	}
}

// downloadImage saves one TMDB image at its original size.
func (c *Client) downloadImage(filePath, destPath string) error {
	resp, err := c.get(c.ImageURL(filePath, "original"), false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return writeFileAtomic(destPath, resp.Body)
}

// writeFileAtomic writes to a temp file first so a failed write never
// leaves a truncated image behind.
func writeFileAtomic(destPath string, content io.Reader) error {
	tmpPath := destPath + ".part"
	file, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, content)
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func (c *Client) getJSON(path string, params url.Values, out interface{}) error {
	if !c.usesBearerToken() {
		params.Set("api_key", c.apiKey)
	}
	resp, err := c.get(c.baseURL+path+"?"+params.Encode(), true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// get sends a GET request and retries network errors, 429 and 5xx
// responses. Any other non-200 status fails at once. On success the caller
// closes the body.
func (c *Client) get(rawURL string, authenticate bool) (*http.Response, error) {
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			time.Sleep(c.backoff(attempt, lastErr))
		}
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		if authenticate && c.usesBearerToken() {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		resp.Body.Close()
		statusErr := &statusError{
			code:       resp.StatusCode,
			retryAfter: resp.Header.Get("Retry-After"),
		}
		if !statusErr.retryable() {
			return nil, statusErr
		}
		lastErr = statusErr
	}
	return nil, fmt.Errorf("gave up after %d attempts: %w", maxAttempts, lastErr)
}

func (c *Client) backoff(attempt int, lastErr error) time.Duration {
	var statusErr *statusError
	if errors.As(lastErr, &statusErr) {
		if secs, err := strconv.Atoi(statusErr.retryAfter); err == nil {
			return min(time.Duration(secs)*time.Second, maxRetryAfter)
		}
	}
	return c.retryDelay * time.Duration(attempt-1)
}

// usesBearerToken reports whether the key is a v4 API Read Access Token
// (a JWT), which TMDB only accepts in the Authorization header.
func (c *Client) usesBearerToken() bool {
	return strings.HasPrefix(c.apiKey, "eyJ")
}

type statusError struct {
	code       int
	retryAfter string
}

func (e *statusError) Error() string {
	if e.code == http.StatusUnauthorized {
		return "TMDB rejected the API key (status 401)"
	}
	return fmt.Sprintf("TMDB returned status %d", e.code)
}

func (e *statusError) retryable() bool {
	return e.code == http.StatusTooManyRequests || e.code >= 500
}

func sortImages(images []Image) {
	sort.SliceStable(images, func(i, j int) bool {
		if images[i].VoteAvg != images[j].VoteAvg {
			return images[i].VoteAvg > images[j].VoteAvg
		}
		return images[i].Width > images[j].Width
	})
}

var (
	separatorPattern = regexp.MustCompile(`[._\-\[\](){}]+`)
	spacePattern     = regexp.MustCompile(`\s+`)
	// Words that disc labels add but that are not part of a movie title.
	junkPattern = regexp.MustCompile(`(?i)\b(` + strings.Join([]string{
		`disc\s*\d+`, `disk\s*\d+`,
		`blu\s*ray`, `bluray`, `bd`, `dvd\d*`, `uhd`, `4k`, `hdr\d*`,
		`\d{3,4}p`, `remux`, `retail`, `proper`,
		`widescreen`, `full\s*screen`, `fullscreen`, `ws`, `fs`,
		`16x9`, `4x3`, `ntsc`, `pal`, `region\s*\w`,
		`special\s+edition`, `collectors?\s+edition`, `se`, `ce`,
		`\w+\s+anniversary(\s+edition)?`, `anniversary`, `edition`,
		`extended(\s+cut)?`, `directors?\s+cut`, `theatrical`, `unrated`,
		`remastered`, `digital\s+copy`,
	}, "|") + `)\b`)
	// Disc and title numbers ("D1", "T00") and region codes ("US") only
	// count at the end, so titles like "T2", "D2" or "Us" survive.
	trailingNumberPattern = regexp.MustCompile(
		`(?i)\s+([dt]\d{1,2}|us|usa|uk|eu|ca|au|nz|de|fr|es|it|jp|nl|nordic)$`)
	xmasPattern = regexp.MustCompile(`(?i)\bx-?mas\b`)
)

// cleanDiscName turns a disc label like "ALIEN_SE_WIDESCREEN_D1" into a
// search query ("ALIEN"). If cleaning would remove every word, the label
// with only its separators normalized is used instead.
func cleanDiscName(name string) string {
	spaced := spacePattern.ReplaceAllString(
		separatorPattern.ReplaceAllString(name, " "), " ")
	spaced = strings.TrimSpace(spaced)
	cleaned := strings.TrimSpace(spacePattern.ReplaceAllString(
		junkPattern.ReplaceAllString(spaced, " "), " "))
	for trailingNumberPattern.MatchString(cleaned) {
		cleaned = trailingNumberPattern.ReplaceAllString(cleaned, "")
	}
	cleaned = xmasPattern.ReplaceAllString(cleaned, "Christmas")
	if cleaned == "" {
		return spaced
	}
	return cleaned
}

// parseDiscName returns the search title and, when the label ends in a
// plausible release year, that year.
func parseDiscName(name string) (string, string) {
	title := cleanDiscName(name)
	words := strings.Fields(title)
	if len(words) < 2 {
		return title, ""
	}
	last := words[len(words)-1]
	year, err := strconv.Atoi(last)
	if err != nil || len(last) != 4 || year < 1900 ||
		year > time.Now().Year()+1 {
		return title, ""
	}
	return strings.Join(words[:len(words)-1], " "), last
}

// searchQueries returns the title, then the title with trailing words
// dropped one at a time.
func searchQueries(title string) []string {
	words := strings.Fields(title)
	queries := []string{}
	for n := len(words); n >= 1; n-- {
		queries = append(queries, strings.Join(words[:n], " "))
	}
	return queries
}

// rankMatches moves exact title matches (with the year, if known) ahead of
// TMDB's own ranking and keeps at most MaxCandidates results.
func rankMatches(movies []Movie, query, year string) []Movie {
	want := normalizeTitle(query)
	score := func(m Movie) int {
		if normalizeTitle(m.Title) != want {
			return 0
		}
		if year != "" && m.Year() == year {
			return 2
		}
		return 1
	}
	ranked := append([]Movie(nil), movies...)
	sort.SliceStable(ranked, func(i, j int) bool {
		return score(ranked[i]) > score(ranked[j])
	})
	if len(ranked) > MaxCandidates {
		ranked = ranked[:MaxCandidates]
	}
	return ranked
}

var nonAlnumPattern = regexp.MustCompile(`[^a-z0-9]+`)

func normalizeTitle(title string) string {
	return nonAlnumPattern.ReplaceAllString(strings.ToLower(title), "")
}

// sanitizeForFilesystem removes characters not allowed in filenames
func sanitizeForFilesystem(name string) string {
	replacer := strings.NewReplacer(
		"/", "-",
		"\\", "-",
		":", " -",
		"*", "",
		"?", "",
		"\"", "",
		"<", "",
		">", "",
		"|", "",
	)
	return replacer.Replace(name)
}
