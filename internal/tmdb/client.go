package tmdb

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	baseURL     = "https://api.themoviedb.org/3"
	imageBaseURL = "https://image.tmdb.org/t/p/original"
	webBaseURL   = "https://www.themoviedb.org/movie"
)

type Client struct {
	apiKey     string
	httpClient *http.Client
}

type SearchResult struct {
	Results []Movie `json:"results"`
}

type Movie struct {
	ID          int     `json:"id"`
	Title       string  `json:"title"`
	ReleaseDate string  `json:"release_date"`
	Overview    string  `json:"overview"`
	VoteAverage float64 `json:"vote_average"`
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

func NewClient(apiKey string) *Client {
	return &Client{
		apiKey: apiKey,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// GetMovieInfo searches for a movie and returns all info including images
func (c *Client) GetMovieInfo(discName string) (*MovieInfo, error) {
	if c.apiKey == "" {
		return nil, fmt.Errorf("TMDB API key not configured")
	}

	// Search for the movie
	movie, err := c.SearchMovie(discName)
	if err != nil {
		return nil, err
	}
	if movie == nil {
		return nil, nil
	}

	// Get images
	images, err := c.GetMovieImages(movie.ID)
	if err != nil {
		// Non-fatal - continue without images
		images = &ImagesResult{}
	}

	// Extract year
	year := ""
	if len(movie.ReleaseDate) >= 4 {
		year = movie.ReleaseDate[:4]
	}

	// Build folder name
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

// SearchMovie searches TMDB for a movie by name and returns the best match
func (c *Client) SearchMovie(query string) (*Movie, error) {
	cleanQuery := cleanDiscName(query)

	endpoint := fmt.Sprintf("%s/search/movie?api_key=%s&query=%s",
		baseURL, c.apiKey, url.QueryEscape(cleanQuery))

	resp, err := c.httpClient.Get(endpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to search TMDB: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TMDB API returned status %d", resp.StatusCode)
	}

	var result SearchResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode TMDB response: %w", err)
	}

	if len(result.Results) == 0 {
		return nil, nil
	}

	return &result.Results[0], nil
}

// GetMovieImages fetches logos, posters, and backdrops for a movie
func (c *Client) GetMovieImages(movieID int) (*ImagesResult, error) {
	endpoint := fmt.Sprintf("%s/movie/%d/images?api_key=%s",
		baseURL, movieID, c.apiKey)

	resp, err := c.httpClient.Get(endpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to get movie images: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TMDB images API returned status %d", resp.StatusCode)
	}

	var result ImagesResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode images response: %w", err)
	}

	return &result, nil
}

// DownloadMovieAssets downloads logos, posters, backdrops and creates info file
func (c *Client) DownloadMovieAssets(info *MovieInfo, destDir string) error {
	if info == nil {
		return nil
	}

	// Create destination directory
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	// Download top 3 logos
	for i, img := range info.Logos {
		if i >= 3 {
			break
		}
		ext := filepath.Ext(img.FilePath)
		destPath := filepath.Join(destDir, fmt.Sprintf("logo-%d%s", i+1, ext))
		c.downloadImage(img.FilePath, destPath)
	}

	// Download top 3 covers (posters)
	for i, img := range info.Posters {
		if i >= 3 {
			break
		}
		ext := filepath.Ext(img.FilePath)
		destPath := filepath.Join(destDir, fmt.Sprintf("cover-%d%s", i+1, ext))
		c.downloadImage(img.FilePath, destPath)
	}

	// Download top 3 backdrops
	for i, img := range info.Backdrops {
		if i >= 3 {
			break
		}
		ext := filepath.Ext(img.FilePath)
		destPath := filepath.Join(destDir, fmt.Sprintf("backdrop-%d%s", i+1, ext))
		c.downloadImage(img.FilePath, destPath)
	}

	// Create movie.txt with TMDB link and info
	infoPath := filepath.Join(destDir, "movie.txt")
	infoContent := fmt.Sprintf("Title: %s\nYear: %s\nTMDB: %s\n", info.Title, info.Year, info.WebURL)
	os.WriteFile(infoPath, []byte(infoContent), 0644)

	return nil
}

// downloadImage downloads a single image from TMDB
func (c *Client) downloadImage(filePath, destPath string) error {
	imageURL := imageBaseURL + filePath

	resp, err := c.httpClient.Get(imageURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to download image: status %d", resp.StatusCode)
	}

	file, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer file.Close()

	_, err = io.Copy(file, resp.Body)
	return err
}

// GetMovieFolderName returns a formatted folder name from a TMDB movie (legacy)
func (c *Client) GetMovieFolderName(discName string) (string, error) {
	info, err := c.GetMovieInfo(discName)
	if err != nil {
		return "", err
	}
	if info == nil {
		return "", nil
	}
	return info.FolderName, nil
}

// cleanDiscName removes common disc name artifacts to improve search results
func cleanDiscName(name string) string {
	patterns := []string{
		`(?i)_t\d+$`,
		`(?i)disc\s*\d+`,
		`(?i)d\d+$`,
		`(?i)bluray`,
		`(?i)blu-ray`,
		`(?i)dvd`,
		`(?i)1080p`,
		`(?i)720p`,
		`(?i)2160p`,
		`(?i)4k`,
		`(?i)uhd`,
		`(?i)hdr`,
		`(?i)remux`,
		`(?i)retail`,
		`(?i)proper`,
		`[\[\](){}]`,
		`[._-]+`,
	}

	result := name
	for _, pattern := range patterns {
		re := regexp.MustCompile(pattern)
		result = re.ReplaceAllString(result, " ")
	}

	result = regexp.MustCompile(`\s+`).ReplaceAllString(result, " ")
	result = strings.TrimSpace(result)

	return result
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
