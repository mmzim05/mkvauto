# Code audit (issue #84)

Date: 2026-12-17. Measured against the `standards` skill (§0, §3 JS, §7 Go,
§12 design, §13 checklist). Tools: `go vet`, `gofmt -l`, `go test -race`,
`go test -cover`, `deadcode` (golang.org/x/tools), `jscpd`, and a small
script that lists functions over 50 lines and exported names without a doc
comment. Nothing was run against a real disc or a real worker; the web page
was checked on an isolated headless instance.

## Before and after

| Measure | Before | After |
|---|---|---|
| Go functions over 60 lines | 24 | 4 |
| Longest Go function | 122 lines (`RipTitle`) | 66 lines (`WriteDefaultConfig`) |
| JS functions over 100 lines | 3 (405, 254, 106) | 2 (`renderRipCard` 106, `setupSettingsDialog` 102) |
| Clones (jscpd, non-test code) | 6 (105 lines) | 0 Go, 0 CSS |
| Unreachable functions (`deadcode`) | 7 | 2 (`profile/repack.go`, not mine) |
| Exported names without a doc comment | 36 | 14 (interface methods: `Error`, `Write`, `Send*`) |
| Packages without tests that hold logic | `detach`, `notify` | none (`wire` is two small helpers) |
| `go vet`, `gofmt`, `go test -race` | clean | clean |

Coverage after: `proc` 95%, `rescue` 84%, `detach` 79%, `tmdb` 75%,
`sysstats` 74%, `library` 72%, `config` 72%, `encode` 68%, `makemkv` 66%,
`profile` 45%, `worker` 44%, `subtitle` 35%, `disk` 36%, `app` 33%,
`update` 31%, `setup` 30%, `network` 23%, the `main` package 5%.

## Findings fixed

1. **Two copies of the detached-process code.** `encode/run.go` kept its own
   `Start`, `Alive`, signal, exit-code and `/proc/PID/stat` parsing (32 lines
   cloned from `detach`). Encodes now run through `detach.Start`; `detach`
   gained `Signal` and `ExitCode`, and its first tests.
2. **The server/worker protocol was written twice** (`app.Job` and
   `worker.Job` with a comment "mirrors app.Job", plus two `fileSHA256`).
   Both now use `internal/wire`.
3. **Dead code.** The transcode Y/N prompt was removed from the product long
   ago but its config (`transcode.*`), setting, bound method
   (`UpdateSettings`), channel, handler and writer were still there, as were
   `disk.Close`, `DetectDiscTypeFromInfo`, `ParseDiscName`, `DiscSelection`,
   `WriteSkipEncoding` and my own unused `WriteRecovery`.
4. **Branching on error text.** `encodeItem` decided between "stopped by the
   user" and "failed" with `strings.Contains(err.Error(), "killed")`. It uses
   `encode.ErrKilled` now (§0).
5. **Causes lost.** Errors built with `%v` in `disk.Eject`, `encode.Verify`,
   the grain frame reader and the local vision model now keep the cause with
   `%w` or `errors.Join`.
6. **Ignored errors.** `queue.Add` in `--add` (a failed add reported success),
   the worker's fail handler (`readJSON`, `os.Remove`, `FinishRemote`), a
   damaged archive index, and `saveState` in the worker are handled or
   logged.
7. **Hand-made YAML patch.** `setup.patchYAMLPreset` (104 lines of text
   surgery to keep comments) was the only writer that did not use the
   config writer, and every settings save already rewrites the file through
   Viper. `config.WriteDiscTypePreset` replaces it. Comments in
   `config.yaml` are not kept by either path (see question 9).
8. **Long functions split**, each along the steps its comments already
   named: `App.Startup`, `lookupMovie`, `makemkv.RipTitle` and `ScanDisc`,
   `Worker.encodeItem`, `HandBrake.follow`, `tryGrainTable`, `MatchGrain`,
   `Select`, `chooseSubtitles`, `Report`, `ParseInfo`, `network.mount`,
   `Archive.Movies`, `worker.runJob` and `download`, `MatchDetail`, `analyze`, `GetWorkers`, `main`/`addFileToQueue`,
   `setupControls`, `setupEvents`. Two helpers that were buried in them are
   now tested directly: answering `gio mount` prompts and sorting its
   failures.
9. **Small behaviour fixes found on the way:** a scan's titles came back in
   random map order (now by ID); `RipTitle` did not wait for its stderr reader
   before `Wait`; the notification webhook returned an error for an empty URL
   in `SendMessage` but not in `sendEmbed` (both are no-ops now).
10. **Auto recover** (`recovery.auto`) added, tested, documented.

## Findings left, with the reason

| Finding | Why it stays |
|---|---|
| 4 Go functions of 61 to 66 lines: `WriteDefaultConfig`, `subtitle.Convert`, `network.mount`, `drawRLE` | Each is one pass with little shared state; splitting gains little. |
| `renderRipCard` (106 lines), `setupSettingsDialog` (102), `setupMovieDialogs` (94), `setupDriveEvents` (94), `renderQueueCard` (89) | The page has no tests; splitting render functions without them is risky. See question 1. |
| `frontend/app.js` is one 4,350-line module with 150 functions and one shared `state` | Needs a design decision (question 1). |
| `internal/app` imports 15 packages and holds `App` with 47 fields (`app.go` 960 lines, `cluster.go` 1,150) | Needs a design decision (question 2). |
| `SkipEncodingConfig` / `skip_encoding.*`: documented in CLAUDE.md and written by the setup wizard, read by nothing | Question 3. |
| 8 methods bound to the page that the page never calls (`QueueFile`, `StopEncode`, `DeleteEncode`, `ClearCompleted`, `RetryFailed`, `GetPresets`, `InstallPreset`, `DeletePreset`) | They are part of the HTTP API (`POST /api/call/{Method}`); removing them is an API decision (question 4). |
| `frontend/wailsjs/` is committed but stale (it still lists `UpdateSettings`, lacks the recovery methods) | Generated by Wails for the desktop build; the page does not import it. Question 4. |
| `ApplyAllSettings` writes `a.config` while goroutines read it, with no lock | `go test -race` is clean because no test does both; a real race is plausible. Question 5. |
| 25 uses of `innerHTML` in `app.js` | Spot-checked: values pass through `escapeHTML` or are constants. A full review is not done. |
| Docker image has no `ddrescue` or `7z`, so recovery is desktop-only | Question 8. |
| `internal/profile/repack.go` (untracked, not mine, 2 unreachable functions) and the uncommitted dark-band change in `profile/compare.go` | Not mine; left alone. |
| Coverage is lowest where the failure costs most: `app` 33%, `network` 23%, `setup` 30%, `update` 31% | Tests were added where a function was split; the rest needs the seams in question 6. |

## Method notes

- Every split kept behaviour: `go test ./...` and `go test -race` were run
  after each, and the page (settings dialog, auto recover saved to
  `config.yaml`) was exercised on a headless instance with
  `MKVAUTO_NO_DRIVES=1`.
- The Grinch's raw, encodes and `/mnt/build` recovery files were not touched.

## After the questioning session (2026-12-17)

| Issue | Decision | Status |
|---|---|---|
| #85 | Remove `skip_encoding`, 8 unused methods, `frontend/wailsjs` | Done |
| #86 | Web page on `127.0.0.1` by default, `tailscale serve` for other devices | Done |
| #87 | Config snapshots per job, `settings.json` for the app | Done |
| #88 | `ui.API`, `target` | Done |
| #89 | Structured log entries | Done |
| #90 | Split `App` (hub, tasks, interfaces) | Done: `internal/hub`, `internal/tasks`, the `ripper` interface and rip-flow tests |
| #91 | One registry of detached jobs | Done, with import of the older records |
| #92 | Page as ES modules, browser tests | Done (20 modules, 6 tests, eslint `no-undef`); the large render functions are not split |
| #93 | Recovery: Docker tools, DVD, several streams | Docker tools done; DVD and several streams are not (no disc to check them on) |
| #94 | Design notes to `docs/`, release 0.3.0 | Notes moved; release waits for a go-ahead |
