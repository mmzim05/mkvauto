// Package hub is the main server's side of the encode workers: other
// machines that take encode jobs from it.
//
// A worker joins with a one-time code from the UI and gets its own token.
// It then claims one job at a time, downloads the raw rip (resumable HTTP
// ranges), encodes it locally, uploads the result in chunks (resumable),
// and asks this server to check size + SHA-256 before the encode is moved
// into the movie folder. While it works it sends heartbeats; if it goes
// quiet its job returns to the queue (see encode.Queue.ReapExpired).
//
// The hub knows nothing of the app around it: everything it needs from
// there comes in through Deps.
package hub
