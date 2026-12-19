package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/profile"
)

func TestTheSavedQualityOfAMovieIsServedAndItsPicturesAreFound(t *testing.T) {
	a, _ := ripApp(t, &fakeRipper{scan: heat()})
	rip(t, a)
	movies, _ := a.lib().Movies()
	id := movies[0].ID

	if q, err := a.GetQuality(id); q != nil || err != nil {
		t.Fatalf("GetQuality of an unchecked movie = %v, %v; want nothing", q, err)
	}
	dir := a.lib().Dir(id)
	if err := profile.SaveQuality(dir, &profile.Quality{Duration: 100,
		Sections: []profile.Section{{At: 10, VMAF: 90, Thumb: "section-10.jpg"}}}); err != nil {
		t.Fatal(err)
	}
	q, err := a.GetQuality(id)
	if err != nil || q == nil || q.Sections[0].VMAF != 90 {
		t.Fatalf("GetQuality = %+v, %v", q, err)
	}
	if _, err := a.GetQuality("no such movie"); err == nil {
		t.Error("the quality of a movie that is not there was served")
	}

	path, err := a.ArtworkFile(id, "section-10.jpg")
	if err != nil || path != filepath.Join(dir, profile.QualityThumbs, "section-10.jpg") {
		t.Fatalf("picture path = %q, %v", path, err)
	}
	for _, bad := range []string{"../x.jpg", "section-1.jpg/../../x", "section-.jpg"} {
		if p, _ := a.ArtworkFile(id, bad); strings.Contains(p, QualityTraversal) {
			t.Errorf("%q gave %q", bad, p)
		}
	}
}

// QualityTraversal is what a path that left the movie folder would hold.
const QualityTraversal = "/x"

func TestMeasuringAgainNeedsTheRawAndTheEncode(t *testing.T) {
	a, _ := ripApp(t, &fakeRipper{scan: heat()})
	rip(t, a)
	movies, _ := a.lib().Movies()
	id := movies[0].ID
	if err := a.MeasureQuality(id); err == nil {
		t.Fatal("measured a movie with no encode")
	}
	if err := os.WriteFile(a.lib().EncodedPath(id), []byte("encode"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.MeasureQuality(id); err != nil {
		t.Fatal(err)
	}
	if got := taskKinds(a, id); !slices.Equal(got, []string{taskClips, taskReport}) {
		t.Fatalf("tasks = %v; want the check queued after the clips", got)
	}
}

func TestTheClipsOfAFilmAreKeptAtOnceAndTheRippedListSaysSo(t *testing.T) {
	t.Setenv("MKVAUTO_CLIPS_DIR", t.TempDir())
	a, _ := ripApp(t, &fakeRipper{scan: heat()})
	rip(t, a)
	movies, _ := a.GetRippedMovies()
	if len(movies) != 1 || movies[0].Clips {
		t.Fatalf("movies %+v; want one without clips yet", movies)
	}
	if got := taskKinds(a, movies[0].ID); !slices.Contains(got, taskClips) {
		t.Fatalf("tasks = %v; want the clips queued when the disc is done", got)
	}
	if err := os.WriteFile(profile.ClipsPath(movies[0].ID), []byte("clips"), 0o644); err != nil {
		t.Fatal(err)
	}
	movies, _ = a.GetRippedMovies()
	if !movies[0].Clips {
		t.Fatalf("movies %+v; want the clips noticed", movies)
	}
}
