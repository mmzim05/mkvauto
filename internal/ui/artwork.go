package ui

import (
	"net/http"
	"strings"
)

// ArtworkHandler serves saved movie artwork at /artwork/<folder>/<kind>,
// where kind is "cover" or "backdrop". Both the desktop asset server and
// the headless web server mount it.
func ArtworkHandler(w *WailsApp) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/artwork/")
		folder, kind, found := strings.Cut(rest, "/")
		if !ok || !found || r.Method != http.MethodGet {
			http.NotFound(rw, r)
			return
		}
		find := w.backend.ArtworkFile
		if r.URL.Query().Get("archive") == "1" {
			find = w.backend.ArchiveArtworkFile
		}
		path, err := find(folder, kind)
		if err != nil {
			http.NotFound(rw, r)
			return
		}
		// Artwork can change when a disc is ripped again.
		rw.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(rw, r, path)
	})
}
