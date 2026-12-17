# Architecture questions (issue #84)

Written after the audit (`docs/audit.md`), for the questioning session. Each
has what I see, what I would do, and what it costs. Nothing here was
changed without an answer.

## 1. How should the web page be structured?

`frontend/app.js` is one 4,350-line ES module: 150 functions, one global
`state`, 25 `innerHTML` uses, no tests, no build step. The page is read from
disk on every request, which is why edits show on reload.

- A. Split into ES modules by feature (`board.js`, `workers.js`,
  `dialogs/*.js`, `settings.js`, `events.js`, `api.js`), still no build
  step. Imports work as is; the server already serves the whole folder.
  Circular imports between board and dialogs need care.
- B. A small framework (Preact or Lit) with a build step.
- C. Leave it.

I would do A, then add browser tests (Playwright against the headless
instance) before touching render code. Do you want a build step at all?

## 2. Should `App` be split into services?

`internal/app` imports 15 packages. `App` holds 47 fields; the
drive/rip flow, the encode hub (`cluster.go`, 1,150 lines), movie tasks
(`archive.go`), recoveries, power and updates all hang off it and share its
mutexes. `discrip.go` and `recovery.go` already show the shape I would use:
a struct per job with its own methods.

I would move the encode hub and the movie tasks into their own packages
(`internal/hub`, `internal/tasks`) with small interfaces to the queue and
the library, so each can be tested without an `App`. Cost: a day of moving
code, no behaviour change. Is that worth it before new features, or only
when one of them needs it?

## 3. `skip_encoding.*`: implement or remove?

CLAUDE.md and the setup wizard document a rip-only mode per disc type; no
code reads it (`deadcode` cannot see it, I grepped). Every rip is queued. Do
you want rip-only back (then it needs a switch on the drive card too), or
should the key, the wizard text and the docs go?

## 4. Which methods are the supported API?

`WailsApp` binds 90 methods; 8 are never called by the page (`QueueFile`,
`StopEncode`, `DeleteEncode`, `ClearCompleted`, `RetryFailed`,
`GetPresets`, `InstallPreset`, `DeletePreset`). The same methods are an
HTTP API (`POST /api/call/{Method}`) on port 8080 with no login. Questions:

- Is the HTTP API meant for other clients (scripts, a phone app)? If yes it
  should be versioned and documented; if no, drop the unused methods.
- Should the web UI have any authentication? It listens on `:8080` on all
  interfaces by default, and anyone on the network can delete a rip or point
  the app at another folder. The Docker stack and the desktop build both do
  this.
- `frontend/wailsjs/` is generated and stale. Delete it from git and
  generate it only for desktop builds?

## 5. Live config

`a.config` is one struct that `ApplyAllSettings` edits while rips, workers
and tasks read it. No lock, and `go test -race` cannot show it because no
test does both. Options: an `RWMutex` behind getters, or an immutable
snapshot swapped with `atomic.Pointer[config.Config]` (readers take a copy
at the start of a job, which is also what users expect: a setting applies to
the next job). I would do the snapshot. Does any setting need to apply to a
job already running?

## 6. Where are the test seams?

`rescue` takes its programs through a `Runner` and is at 84%. `app` is at
33% and `worker` at 42% because MakeMKV, HandBrake, the TMDB client and the
network are called directly. Proposed seams, in order of value:

1. `app` talks to `makemkv`, `tmdb` and `encode` through small interfaces
   (the rip flow could then run end to end in a test with fakes).
2. A worker end-to-end test against a real `app` hub on `httptest`.
3. Browser tests for the page (question 1).

Which of these do you want first? I would do 1.

## 7. One supervisor for detached processes?

Encodes, uploads and recoveries all survive an update restart, each with
its own record file (`encoding.json`, `upload-*.json`, `<recovery>/job.json`)
and its own "follow after restart" code (`Adopt`, `followUpload`,
`resumeRecoveries`). Now that all three use `internal/detach`, one registry
(`~/.mkvauto/jobs/<id>.json`: kind, process, log, exit file, owner state)
could replace them. Quitting still kills the local encode; should it?

## 8. Recovery beyond the desktop and beyond Blu-ray

- The Docker image has no `ddrescue` or `7z`. Add them to the image and
  mount the drive in, or keep recovery desktop-only?
- Recovery handles one damaged film stream per title, and only discs with
  AACS (`FindDamage` looks for all-zero 6144-byte units). A DVD would need a
  2048-byte unit and no key capture. Worth doing, or are DVDs rare enough?
- Auto recover starts at once. Should it wait until no other rip is using
  the disk, or run at idle priority only (it already does)?
- A recovered raw is never deleted by "Delete the raw rip". Good default?

## 9. Hand-editable config or app-owned settings?

Every save through the Settings dialog rewrites `config.yaml` with Viper and
loses its comments (the old preset writer tried to keep them but the dialog
never did). Options: keep YAML but write with `yaml.v3` nodes, which keep
comments; or split into `config.yaml` (read-only, for people) and
`settings.json` (written by the app, wins over the YAML). I lean to the
second: it also fixes questions 5 and the "which file won" confusion.

## 10. State files

`queue.json`, `workers.json`, `movie-tasks.json`, `recovery.json`,
`archive-index.json`, `network-logins.json`, `encoding.json`, `upload*.json`,
each with its own load, save, mutex and corruption handling. Is it time for
one SQLite file (`~/.mkvauto/state.db`) for everything but the logins? It
would also make the Ripped list and the archive index cheap to query. The
cost is a migration and a pure-Go driver (`modernc.org/sqlite`) in a binary
that already carries cgo for ONNX.

## 11. Is the profile selector a library or a program?

`internal/profile` (detector, grain matching, subtitles, report) imports
`subtitle` and `tools`, runs ffmpeg/HandBrake/grav1synth, and is called from
the app, the worker and `mkvauto analyze`. It is about a third of the code.
It could become its own module (or a `mkvauto-detect` subcommand with a JSON
interface, which workers already speak). Benefit: the main binary stops
needing cgo for ONNX unless OCR is on, and the Docker worker image is
smaller. Is that a goal?

## 12. Naming

The code says `archive` for what the page calls the target drive, and
`WailsApp` for the type behind both the desktop window and the web page
(headless is now the primary surface). Rename now while nothing outside the
repo depends on it, or leave? I would rename `WailsApp` to `ui.API` and
`archive` to `target` in one commit.

## 13. Releases and docs

33 commits since v0.2.24 are unreleased and unpushed (installed: 0.2.24).
CLAUDE.md is 47 KB and holds the whole design. Options: cut 0.3.0 now and
push; move the design sections into `docs/` (one file per area) and keep
CLAUDE.md as the map. Which first, and should pushes wait until the
questioning is done?

## 14. Logs

Log lines are strings with a prefix (`[encode:<id>]`, `[/dev/sr0]`) that
`logStore` splits back into sources by parsing. Structured events
(`source`, `level`, `message`) would remove the parsing and let the page
filter by level, at the cost of touching every `recordLog` call (68) and the log channels.
Worth it?


# Answers (questioning session, 2026-12-17)

| # | Decision |
|---|---|
| 1 | ES modules, no build step; Playwright tests against the headless instance first. |
| 2 | Yes, now: encode hub to `internal/hub`, movie tasks to `internal/tasks`, behind small interfaces. |
| 3 | Remove `skip_encoding` (wizard, example config, CLAUDE.md). |
| 4 | Remove the 8 unused methods and take `frontend/wailsjs` out of git. Web login: bind to localhost by default and reach it over Tailscale (`tailscale serve`, an existing tool, instead of our own password code). |
| 5 | Settings swap an immutable snapshot; each job reads one when it starts. |
| 6 | All three, in this order: interfaces for makemkv/tmdb/encode, worker end-to-end test, browser tests. |
| 7 | One registry of detached jobs (`~/.mkvauto/jobs/`), old files migrated at start. |
| 8 | Docker image gets `ddrescue` and `7z`; DVD recovery; several damaged streams per title. |
| 9 | `config.yaml` for people (never rewritten), `settings.json` for the app (wins). |
| 10 | Keep JSON state files. |
| 11 | Keep the profile package in the binary. |
| 12 | Rename `WailsApp` to `ui.API` and `archive` to `target`. |
| 13 | Finish the agreed work, then release 0.3.0 (check emails before pushing); move the design sections of CLAUDE.md into `docs/`. |
| 14 | Structured log entries (source, level, message). |
