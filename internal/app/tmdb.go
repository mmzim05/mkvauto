package app

import (
	"context"
	"fmt"
	"time"

	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/tmdb"
)

// promptTimeout is how long a question waits for an answer; the dialogs
// count it down. After it the safe default is used (the best TMDB match,
// the top voted artwork, keeping an earlier rip), so unattended rips keep
// going. Touching a dialog holds it for promptHold instead (HoldPrompt).
var (
	promptTimeout = 10 * time.Second
	promptHold    = 2 * time.Minute
)

// artworkPick is the cover and backdrop to save for a movie.
type artworkPick struct {
	cover, backdrop tmdb.Artwork
	chosen          bool // the user answered the artwork question
}

// movieMatch is what the TMDB lookup settled on for a disc.
type movieMatch struct {
	title   string // "Title (Year)", shown instead of the disc label
	folder  string // library folder: "Title (Year) [tmdbid-N]"
	tmdbID  int
	artwork string // folder again once artwork is saved, else ""
}

// fetchArtwork looks the disc up on TMDB, lets the user confirm the movie
// and pick artwork, and saves the artwork into the movie's library folder.
// identified is called once the movie is known (before the artwork
// question), or with the zero movieMatch when there is none; the rip waits
// for it to check for duplicates. The zero movieMatch result means no
// movie was found (the rip is then named after the disc label).
func (a *App) fetchArtwork(ctx context.Context, client *tmdb.Client,
	device, discName string, logCh chan<- string, identified func(movieMatch)) movieMatch {
	info, artwork, err := a.lookupMovie(ctx, client, device, discName, logCh, identified)
	defer identified(movieMatch{}) // no-op once the movie was reported
	switch {
	case ctx.Err() != nil:
		return movieMatch{}
	case err != nil:
		logCh <- fmt.Sprintf("[%s] TMDB lookup failed: %v", device, err)
		return movieMatch{}
	case info == nil:
		logCh <- fmt.Sprintf("[%s] No TMDB movie for %q; no artwork", device,
			discName)
		return movieMatch{}
	}
	folder := library.FolderName(info.Title, info.Year, info.ID)
	match := movieMatch{
		title:  movieTitle(info.Title, info.Year),
		folder: folder,
		tmdbID: info.ID,
	}
	logCh <- fmt.Sprintf("[%s] TMDB match: %s -> %s (%s)", device, discName,
		folder, info.WebURL)

	dir := a.lib().Dir(folder)
	if existing, err := a.lib().Get(folder); err == nil && existing.Artwork != "" && !artwork.chosen {
		// The film is in the library already (a duplicate rip): keep the
		// artwork picked for it then, rather than the top voted.
		logCh <- fmt.Sprintf("[%s] %s already has artwork; keeping it", device, folder)
		match.artwork = folder
		return match
	}
	saved, err := client.DownloadArtwork(info, dir, artwork.cover,
		artwork.backdrop)
	if err != nil {
		logCh <- fmt.Sprintf("[%s] Some TMDB artwork failed: %v", device, err)
	}
	logCh <- fmt.Sprintf("[%s] Saved %d TMDB images to %s", device, saved, dir)
	if ctx.Err() != nil {
		// The user chose a movie meanwhile; theirs wins.
		return movieMatch{}
	}
	if saved > 0 {
		match.artwork = folder
		a.emit("drive:artwork", map[string]interface{}{
			"driveID": device,
			"artwork": folder,
		})
	}
	return match
}

func movieTitle(title, year string) string {
	if year == "" {
		return title
	}
	return fmt.Sprintf("%s (%s)", title, year)
}

// lookupMovie finds the TMDB movie for a disc and the artwork to save. A
// single match is taken with its top voted artwork, no questions asked
// (the card's Edit changes it). Otherwise the user picks one, or searches
// by name, then picks a cover and a backdrop from TMDB's or uploads their
// own; each question falls back to the best choice after promptTimeout.
// It returns a nil MovieInfo when there is no match or the user chose
// "none of these".
func (a *App) lookupMovie(ctx context.Context, client *tmdb.Client,
	device, discName string, logCh chan<- string,
	identified func(movieMatch)) (*tmdb.MovieInfo, artworkPick, error) {
	var artwork artworkPick
	// The movie and artwork questions for one disc come one after the
	// other; another drive's questions wait until both are answered.
	a.interactionMu.Lock()
	defer a.interactionMu.Unlock()

	movies, err := client.SearchMovies(discName)
	if err != nil {
		return nil, artwork, err
	}
	movie, askArtwork, err := a.pickMovie(ctx, client, device, discName,
		movies, logCh)
	if err != nil || movie == nil {
		return nil, artwork, err
	}
	identified(movieMatch{
		title:  movieTitle(movie.Title, movie.Year()),
		folder: library.FolderName(movie.Title, movie.Year(), movie.ID),
		tmdbID: movie.ID,
	})

	// Show the movie on the drive card right away, before the artwork
	// question.
	a.emit("drive:movie", map[string]interface{}{
		"driveID": device,
		"title":   movieTitle(movie.Title, movie.Year()),
	})

	info, err := client.MovieInfoFor(*movie)
	if err != nil {
		return nil, artwork, err
	}
	posters := artworkOptions(client, info.Posters, "w342")
	backdrops := artworkOptions(client, info.Backdrops, "w300")
	if len(posters) > 0 {
		artwork.cover.Path = posters[0].Path
	}
	if len(backdrops) > 0 {
		artwork.backdrop.Path = backdrops[0].Path
	}
	if !askArtwork {
		return info, artwork, nil
	}
	artwork, err = a.pickArtwork(ctx, device, info, posters, backdrops,
		artwork, logCh)
	if err != nil {
		return nil, artwork, err
	}
	return info, artwork, nil
}

// pickMovie chooses the TMDB movie of the disc among the search results:
// the one match that looks like the label, else the user's answer, else
// after the timeout the best match when it looks like the label. A nil
// movie means none. askArtwork is true when the user picked the movie, so
// they are there to pick its artwork too.
func (a *App) pickMovie(ctx context.Context, client *tmdb.Client,
	device, discName string, movies []tmdb.Movie, logCh chan<- string,
) (movie *tmdb.Movie, askArtwork bool, err error) {
	if len(movies) == 1 && tmdb.Resembles(discName, movies[0].Title) {
		logCh <- fmt.Sprintf("[%s] One TMDB match, %q: taking it and its top voted artwork",
			device, movies[0].Title)
		return &movies[0], false, nil
	}
	id, answered := ask(ctx, a, device, "tmdb:select",
		map[string]interface{}{
			"driveID":    device,
			"discName":   discName,
			"query":      tmdb.SearchQuery(discName),
			"candidates": movieCandidates(client, movies),
		}, a.movieSelectCh)
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	switch {
	case !answered && len(movies) == 0:
		return nil, false, nil
	case !answered && !tmdb.Resembles(discName, movies[0].Title):
		logCh <- fmt.Sprintf("[%s] No TMDB choice made; best match %q does not look like %q, so the disc keeps its label (Edit names it)",
			device, movies[0].Title, discName)
		return nil, false, nil
	case !answered:
		logCh <- fmt.Sprintf("[%s] No TMDB choice made; using best match %q",
			device, movies[0].Title)
		return &movies[0], false, nil
	case id <= 0:
		logCh <- fmt.Sprintf("[%s] TMDB match skipped by user", device)
		return nil, false, nil
	}
	// The user may have picked a result of their own search, so look the ID
	// up rather than only among the first results.
	picked, err := client.MovieByID(id)
	if err != nil {
		return nil, false, err
	}
	return &picked, true, nil
}

// pickArtwork asks which cover and backdrop to save; without an answer
// after the timeout the top voted ones in artwork stay.
func (a *App) pickArtwork(ctx context.Context, device string,
	info *tmdb.MovieInfo, posters, backdrops []model.ArtworkOption,
	artwork artworkPick, logCh chan<- string) (artworkPick, error) {
	choice, answered := ask(ctx, a, device, "artwork:select",
		map[string]interface{}{
			"driveID":   device,
			"title":     fmt.Sprintf("%s (%s)", info.Title, info.Year),
			"posters":   posters,
			"backdrops": backdrops,
		}, a.artworkSelectCh)
	if err := ctx.Err(); err != nil {
		return artwork, err
	}
	if !answered {
		logCh <- fmt.Sprintf("[%s] No artwork choice made; using top voted",
			device)
		return artwork, nil
	}
	artwork.chosen = true
	var err error
	artwork.cover, err = chosenArtwork(posters, choice.Poster,
		choice.PosterUpload, artwork.cover)
	if err != nil {
		logCh <- fmt.Sprintf("[%s] Uploaded cover rejected: %v", device, err)
	}
	artwork.backdrop, err = chosenArtwork(backdrops, choice.Backdrop,
		choice.BackdropUpload, artwork.backdrop)
	if err != nil {
		logCh <- fmt.Sprintf("[%s] Uploaded banner rejected: %v", device, err)
	}
	return artwork, nil
}

// chosenArtwork returns the user's upload, or the TMDB image they picked.
// Only offered paths are accepted, since they become download URLs and file
// names; anything else keeps the default.
func chosenArtwork(options []model.ArtworkOption, path string, upload []byte,
	def tmdb.Artwork) (tmdb.Artwork, error) {
	if len(upload) > 0 {
		if _, err := tmdb.UploadExt(upload); err != nil {
			return def, err
		}
		return tmdb.Artwork{Upload: upload}, nil
	}
	if offered(options, path) {
		return tmdb.Artwork{Path: path}, nil
	}
	return def, nil
}

// askUser emits a question and waits for its answer on answers. It returns
// false when the question times out or ctx ends. Afterwards the frontend
// is told to close the dialog with a "prompt:expired" event.
func askUser[T any](ctx context.Context, a *App, device, event string,
	payload map[string]interface{}, answers chan T) (T, bool) {
	a.interactionMu.Lock()
	defer a.interactionMu.Unlock()
	return ask(ctx, a, device, event, payload, answers)
}

// ask is askUser for a caller that already holds interactionMu, so a run of
// questions about one disc is never interrupted by another drive's.
func ask[T any](ctx context.Context, a *App, device, event string,
	payload map[string]interface{}, answers chan T) (T, bool) {
	// Drop an answer that arrived after an earlier question timed out.
	select {
	case <-answers:
	default:
	}
	select { // and a hold meant for an earlier question
	case <-a.promptHoldCh:
	default:
	}
	if payload == nil {
		payload = map[string]interface{}{}
	}
	payload["seconds"] = int(promptTimeout / time.Second)
	a.emit(event, payload)

	timer := time.NewTimer(promptTimeout)
	defer timer.Stop()
	// Either way the question is closed in every window and browser: the
	// desktop window and web UI show the same app, and only one answers.
	defer a.emit("prompt:expired", map[string]interface{}{
		"driveID": device,
		"event":   event,
	})
	var zero T
	for {
		select {
		case answer := <-answers:
			return answer, true
		case <-a.promptHoldCh:
			timer.Reset(promptHold)
			a.emit("prompt:held", map[string]interface{}{
				"driveID": device,
				"event":   event,
				"seconds": int(promptHold / time.Second),
			})
			continue
		case <-timer.C:
		case <-ctx.Done():
		}
		return zero, false
	}
}

// HoldPrompt gives the open question promptHold to be answered instead of
// promptTimeout: the dialog calls it when the user starts using it.
func (a *App) HoldPrompt() {
	select {
	case a.promptHoldCh <- struct{}{}:
	default:
	}
}

func artworkOptions(client *tmdb.Client, images []tmdb.Image,
	size string) []model.ArtworkOption {
	options := []model.ArtworkOption{}
	for _, img := range images {
		if len(options) == tmdb.ArtworkOffered {
			break
		}
		options = append(options, model.ArtworkOption{
			Path: img.FilePath,
			URL:  client.ImageURL(img.FilePath, size),
		})
	}
	return options
}

func thumbnail(client *tmdb.Client, path, size string) string {
	if path == "" {
		return ""
	}
	return client.ImageURL(path, size)
}

func offered(options []model.ArtworkOption, path string) bool {
	for _, option := range options {
		if option.Path == path {
			return true
		}
	}
	return false
}

// SearchTMDB searches TMDB by name for the movie dialog's search box.
func (a *App) SearchTMDB(query string) ([]model.MovieCandidate, error) {
	client := a.tmdbClient
	if client == nil {
		return nil, fmt.Errorf("TMDB is not enabled")
	}
	movies, err := client.SearchMovies(query)
	if err != nil {
		return nil, err
	}
	return movieCandidates(client, movies), nil
}

func movieCandidates(client *tmdb.Client,
	movies []tmdb.Movie) []model.MovieCandidate {
	candidates := make([]model.MovieCandidate, len(movies))
	for i, m := range movies {
		candidates[i] = model.MovieCandidate{
			ID:        m.ID,
			Title:     m.Title,
			Year:      m.Year(),
			Overview:  m.Overview,
			PosterURL: thumbnail(client, m.PosterPath, "w154"),
		}
	}
	return candidates
}
