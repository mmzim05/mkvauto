# mkvauto

Go app for automated disc ripping (MakeMKV) + encoding (HandBrake). Targets Linux (Arch).

## Build & Run

Desktop GUI built with Wails v2 (WebView). Needs `webkit2gtk-4.1`.

```bash
go generate ./internal/tools   # builds the embedded grav1synth (needs cargo, clang, ffmpeg headers)
go build -tags desktop,production,webkit2_41 -o mkvauto .
./mkvauto
```

`go generate ./internal/tools` runs `scripts/build-grav1synth.sh`: it builds a pinned grav1synth commit into `internal/tools/bin/` (gitignored), which `go build` embeds; `tools.Grav1synth()` unpacks it to `~/.cache/mkvauto/bin/` at first use. Skip it and grain tables use a `grav1synth` on the PATH, else fall back to keeping the real grain. Only rerun it to change the pinned commit.

Wails CLI (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0`) is
optional; `wails dev` may fail on newer Go toolchains. For browser-based UI
testing, build with `-tags dev,webkit2_41` and run with
`devserver=localhost:34115 assetdir=$PWD/frontend`: the UI and Go bindings
are then served at http://localhost:34115.

Headless (no WebKit; serves the same frontend over HTTP on `$MKVAUTO_LISTEN`, default `127.0.0.1:8080`):
```bash
go build -tags headless -o mkvauto .
docker build -t mkvauto:local .   # image with makemkvcon + HandBrakeCLI; stack template in deploy/
```
The page is **not** built in: both builds read it from disk on every request (`frontendAssets` in `main.go`), from `frontend/` next to the binary, else `~/.local/share/mkvauto/web`, else `/usr/share/mkvauto/web` (the Docker image's copy). Page edits go live on a reload (F5 / Ctrl+R also works in the desktop window); only Go changes need a rebuild. `gui.go` (`!headless`) runs Wails; `headless.go` runs `internal/web`, which binds `ui.WailsApp` methods at `POST /api/call/{Method}` and streams events over SSE (`/api/events`, with replay for late-joining browsers). `/bridge.js` fakes `window.go`/`window.runtime` so `frontend/js/*.js` is unchanged. Headless first run writes a default config from `MKVAUTO_RAW_DIR`, `MKVAUTO_ENCODED_DIR` without prompting; optical drives are found automatically.

Install script (Arch: dependencies, the `sg` module and optical group, build, then install to `~/.local` (self-updating), `/usr/local` or a local pacman repository); `./uninstall.sh` undoes it and never touches the library:
```bash
./install.sh
```

**Releases and updates** (`internal/update`, `internal/app/update.go`, `scripts/release.sh`): the version is `update.Version` (`mkvauto --version`). `scripts/release.sh` builds the desktop binary, packs it with `frontend/` into `mkvauto-<version>-linux-x86_64.tar.gz` plus `.sha256`, tags `v<version>` and creates the GitHub release with `gh`. The app asks where `releases/latest` redirects at start and every minute (`MKVAUTO_NO_UPDATE_CHECK=1` turns it off; the Docker stack sets it), raises a desktop notification (`notify-send`) once per new version, and shows an update card left of Settings with the next version (`#btn-update`). Only a copy in the user's home updates itself (`update.Kind`: `/usr` is a system package, `go.mod` beside the binary a source checkout; those only link the release page). Installing never stops work: the archive is checked (SHA-256, the new binary must report the version), the binary is renamed over the running one, and the page waits in `<web dir>.next` until `update.ApplyStaged` swaps it in at the next start. **Restart to update** never stops an encode or a rip: no new rips, detections or encodes start (`takesJobs`, claims answer 204), and the restart (`startAfterExit`, a `sh` that waits for the PID) happens once no scan, question, rip filing, local settings detection or movie task working inside the app runs (`busyNow`; uploads go on in their own process, and a drive whose only work is `makemkvcon` ripping a title with its movie settled does not count, `ripOnlyFollowed`). Rips go on too: `makemkvcon` runs in a session of its own (`makemkv.Client.RipTitle` through `internal/detach`; output `~/.mkvauto/rip-<drive>.log`, exit code `.exit`), the job registry keeps a `rip` record per drive with the disc, its titles, the title ripping, the staging folder and the movie (`ripState`, `internal/app/ripstate.go`), `restartNow` saves them again (`saveRips`) and calls `Client.Detach`, and the next start follows each record before it watches the drives (`adoptRips`: the log is read from its start, the title is filed and the later titles are ripped); a record whose `makemkvcon` died with a reboot is dropped with a log line and its staging folder is left. Quitting still kills the rip (`Client.Shutdown`). Encodes go on: this machine's HandBrake runs in a session of its own (`internal/encode/run.go`: `sh` writes its output to `<partial>.log` and its exit code to `<partial>.exit`, recorded in the job registry (`~/.mkvauto/jobs/`)), `restartNow` calls `HandBrake.Detach`, and the next start keeps the item encoding (`Queue.LoadState`, `RunningItem`) and follows it (`HandBrake.Adopt`: log tail for progress, then grain table and rename); remote workers keep their jobs (`LoadState` renews their leases for `RestartGrace`; they retry for 10 min while the server is down). Quitting still kills the local encode, and an encode the next start cannot follow starts over. `MKVAUTO_UPDATE_URL` points the updater at a server laid out like GitHub releases (`releases/latest` redirect, `releases/download/vX/…`) to try an update end to end.

**Desktop app** (`gui.go`, `tray.go`): closing the window only hides it while a tray host exists (StatusNotifierWatcher on the session bus; `fyne.io/systray`); the tray icon opens the window or the web UI, or quits. Starting it again shows the running window (Wails `SingleInstanceLock`); the app's own lock file would otherwise SIGTERM the running instance and its rips. `WEBKIT_DISABLE_DMABUF_RENDERER=1` is set by default: WebKitGTK's DMABUF renderer dies on Wayland with NVIDIA explicit sync ("Missing acquire timeline", Gdk error 71). The icon is `build/appicon.png` (copy in `frontend/icon.png`).

## Package Layout

```
main.go                   Entry point, flag parsing, --add flow
gui.go                    Wails desktop window (default build)
headless.go               Web server mode (`-tags headless`)
internal/web/             HTTP bridge: method calls + SSE events for headless
frontend/                 Plain HTML/CSS and ES modules (`js/`, one per part of the page; `app.js` loads them), read from disk at runtime; `tests/` has the browser tests (see its README)
internal/tasks/           Movie tasks after an encode (report, clean raw, send): runner, saved, one at a time
internal/hub/             The encode workers: registry, HTTP API, job claims (Deps: what it needs from the app)
internal/app/app.go       Main orchestrator: goroutines, drive/encode lifecycle,
                          emits events through the emit func it is started with
internal/config/          Config: config.yaml (people) + settings.json (app) merged by Load; Store = live snapshots
internal/disk/            Drive detection, disc types, eject
internal/encode/          HandBrake wrapper, queue (JSON), worker, state
internal/makemkv/         makemkvcon client, license, output parser, title selector
internal/network/         SMB/NFS mount helpers (GVFS + mount.cifs)
internal/notify/          Discord webhook + ntfy notifications
internal/setup/           First-run wizard, dependency checker, preset updater
internal/tmdb/            TMDB metadata + asset download
internal/fsutil/          Small file helpers (atomic write)
internal/library/         Jellyfin movie library on disk (layout, listing, renames)
internal/worker/          `mkvauto worker`: takes encode jobs from a main server
workercmd.go              Flags/env (`MKVAUTO_WORKER_*`) for worker mode
internal/profile/         Movie inspection (ffprobe/ffmpeg), grain measuring/matching, grain tables + rules that pick encoder settings
internal/tools/           Helper programs embedded in the binary (grav1synth); pinned downloads (Fetch)
analyzecmd.go             `mkvauto analyze FILE...`: show the classification and chosen settings
internal/setup/system.go  Startup checks (programs, sg module, drive access) and one-click fixes (pkexec)
internal/ui/              API: methods bound to the frontend (window.go.ui.API)
internal/rescue/          Recovery of a damaged disc: ddrescue image, damage finder, segment rips, join, gap report
internal/subtitle/        PGS decoding, OCR (Tesseract + PP-OCR), vision model, SRT text tracks
internal/update/          GitHub release check, download and self-install
internal/sysstats/        CPU, memory, GPU and temperature readings (worker cards)
scripts/release.sh        Builds and publishes a release (gh)
```

## Runtime Files

| Path | Purpose |
|------|---------|
| `~/.config/mkvauto/config.yaml` | Main config for people (also `$MKVAUTO_CONFIG`); never rewritten by the app |
| `~/.config/mkvauto/settings.json` | What the Settings dialog and the card switches saved; wins over config.yaml (`config.SettingsPath`) |
| `~/.mkvauto/queue.json` | Persistent encode queue |
| `~/.mkvauto/mkvauto.lock` | Single-instance lock (PID inside) |
| `~/.mkvauto/mkvauto.log`, `.1` | Session log; the last session's stays as `.1` |
| `~/.mkvauto/stderr.log`, `.1` | What the program writes to stderr (a crash's stack trace); the last session's stays as `.1` |
| `~/.mkvauto/errors.log`, `.1` | Warnings and errors of all sessions (JSON lines, `logs.Journal`) |
| `~/.mkvauto/reports/` | Problem reports (`mkvauto-report-<time>.md`, newest 20, and `latest.md`) |
| `~/.mkvauto/workers.json` | Joined encode workers (token hashes only) |
| `~/.mkvauto/network-logins.json` | Network folder logins (0600) |
| `~/.mkvauto/archive-index.json` | Target drive listing cache (folder times) |
| `~/.mkvauto/movie-tasks.json` | Waiting and running movie tasks (send, clean, report) |
| `~/.mkvauto/recovery.json` | The recoveries of damaged discs (running and over) |
| `<recovery dir>/<id>/` | One recovery's work folder: `disc.iso`, `disc.map`, `backup/`, `segments/`, `rip/`, `join/`, `plan.json`, `progress.json`, `result.json`, `film.mkv` |
| `~/.mkvauto/jobs/<kind>-<ref>.json` | The job registry (`detach.Registry`): one record per detached process (`encode`, `upload`, `recovery`) so the next session follows it; the kind keeps what it needs in `data`. Older versions kept `encoding.json` and `upload.json`; they are imported at start |
| `~/.mkvauto/upload-plan.json`, `upload-progress.json`, `upload.log`, `upload.exit` | The running upload: plan, progress, output, exit code |
| `<worker dir>/worker.json` | On a worker: its server, token and current job |
| `<clips_dir>/<film>.mkv`, `.json` | The encoder test clips of each film and their manifest (`clips_dir` in settings.json, default `~/.local/share/mkvauto/clips`, `<repo>/testclips/` on the development machine, git-ignored) |
| `~/.MakeMKV/settings.conf` | MakeMKV license key (never in config.yaml) |

## Key Design Constraints

The long design notes live in `docs/`; read the file for the area you change:

- `docs/page.md`: the board, cards, phones, hints, header and the other parts of the page.
- `docs/recovery.md`: ddrescue, damage finder, segment rips, join, reports.
- `docs/workers.md`: the worker API, leases, updates, per-worker settings, machine stats.
- `docs/target-drive.md`: sending to the target drive, network folders, movie tasks, listing.
- `docs/profile.md`: how encoder settings are chosen: samples, grain, subtitles, OCR.

- **`interactionMu`** — serializes all UI prompts (title selection, already-ripped, TMDB movie/artwork) across concurrent drives; every prompt goes through `askUser` and times out to a safe default.
- **One card per title, queued when the disc is done** (#98): while a disc rips (film and extras) the title lives on the drive's card only; nothing is queued for detection or encoding until the whole disc's rip is over (`discRip.queueFiled`, from the library, so a rip an earlier session started is queued by the one that finishes it, and a failed or cancelled extra still queues what was filed). `GetRippedMovies` flags a movie of a disc still ripping (`Movie.Ripping`) and the page hides it, and hides any queue item of a title a busy drive shows (`boardEntries`); `rip:complete` resets the drive card at once, so the card moves from the drive to the queue. A crash mid-disc leaves the filed film unqueued: **Scan for missing** queues it.
- **No transcode question:** every rip is queued for encoding (with the disc type's preset, or the profile selector when none is set). Whether it encodes right away is per worker: **Auto encode** on a worker card (`WorkerSettings.AutoEncode`, stored inverted as `hub.Worker.Manual`) lets it take queued jobs by itself; off, it finishes its job and `Claim` returns 204 (the local encoder checks `encode.Worker.TakeJobs`). The Workers panel button sets all (`SetAutoEncodeAll`). The Ripped card's **Encode** (`EncodeRip`) queues older rips; its badge reads **Encoded** once the encode exists. **Edit** (`SetRipMovie`) names an earlier rip after a TMDB movie: renames its folder/files, saves artwork, and moves its queue items (`Queue.Relocate`). Changing a disc's movie before its rip lands removes the artwork-only folder of the earlier choice (`Library.RemoveArtworkOnly`, also when the lookup finishes after the edit).
- **Problem report** (`internal/report`, `App.CreateReport`, `internal/app/problem.go`, `frontend/js/report.js`): the header's **Report a problem** button and the flag icon on a failed drive, encode or recovery card and on ripped movie cards collect one Markdown file in `~/.mkvauto/reports/` (also `latest.md`): versions of the program and its tools, setup checks, settings, drives, queue, workers, tasks, recoveries, detached jobs, then what belongs to the card (its log, the encoder's own output, the movie folder's listing and notes, ffprobe of the raw and the encode, the recovery's plan, progress and report) and the logs (the warnings and errors of every session, stderr, this and the last session's log). Secrets (TMDB key, webhook, ntfy URL, vision key, MakeMKV key, tokens, URL logins) are removed by `report.Redact`. Nothing is sent: the user tells Claude "read the latest report".
- **Logs:** every entry is a `logs.Entry` (`internal/logs`: time, source, level, message); the source is a drive (`/dev/srN`) or `encode:<item id>`. `logStore` (`internal/app/logs.go`) keeps them per source for the card log popups (`GetLogs`, which the page filters by level), the file log gets `[source] message` lines, and each movie folder gets its rip log as `.mkvauto.log` (`GetMovieLog`).
- **Edit while ripping:** `driveRip` (`internal/app/driverip.go`) holds the disc's movie; a user edit cancels the TMDB lookup's questions and wins over its result; after the rip reaches the library it renames the folder instead.
- **Detector** (`internal/disk/detector.go`) fires once per insertion: it re-arms only on no-disc/tray-open, never on transient not-ready states.
- **Library layout** (`internal/library`): `encoded_dir/Movies/<Name>/` with `<Name> - Raw.mkv`, `<Name> - Encoded.mkv` (Jellyfin shows them as two versions), the disc's other titles as extras (the raw in the hidden `.raw-extras/<Extra>.mkv`, never scanned by Jellyfin, which would show a raw and an encoded copy as two extras; the encode in `extras/<Extra>.mkv` once done; each is queued behind every film, `QueueItem.Extra`/`Movie`, with the film's settings choice; named by MakeMKV's title name when it says something, else `Extra N`), `poster`/`backdrop`/`logo`, and `.mkvauto.json` (disc info). `<Name>` is `Title (Year) [tmdbid-N]` or the cleaned disc label. The Ripped list is read from these folders (`GetRippedMovies`); there is no separate rip history.
- **Partial encodes:** HandBrake writes `.<Name> - Encoded.encoding.mkv` (`encode.PartialPath`, hidden from Jellyfin and the library) and renames it once the encode and its grain table are done, so a stopped or killed encode never looks encoded. At start `removeLeftovers` deletes partial encodes and inspection work folders (`profile.WorkPatterns`, including `.grain-*.tbl`) a killed session left in the movie folders; remote upload `.part` files stay for resuming.
- **Ripping:** MakeMKV writes into a fresh `raw_dir/.mkvauto-rip-<uuid>/` per disc, so it can never overwrite an earlier rip; finished titles are moved into the library (`AddRaw` never replaces an existing raw file unless the user chose Overwrite; otherwise it keeps both as `Raw 2`).
- **Overwrite guard:** the movie is identified before ripping (`driveRip.awaitIdentity`: the lookup's pick, or the user's drive card edit), then `Library.FindDuplicates` looks for an earlier rip: the same TMDB film when identified, else the same disc label among rips never named after a film (discs of different films share labels like `LOGICAL_VOLUME_ID`). A hit triggers `rip:exists`; no answer keeps the existing rip and skips the disc. A duplicate of a named film keeps that folder's artwork.
- **Disc type:** MakeMKV calls UHD discs "Blu-ray disc"; `makemkv.ParseInfo` marks a Blu-ray with a 2160-line video stream as `UHD Blu-ray`. `makemkvcon` gets `Pdeathsig: SIGKILL`, so killing mkvauto never leaves it holding a drive; HandBrakeCLI runs detached (see Restart to update).
- **Live config** (`config.Store`, `App.cfg()`, `App.UpdateConfig`): the config is published as immutable snapshots. A rip takes one when it starts (`discRip.cfg`), HandBrake takes one per encode (`encode.NewLiveHandBrake`), so a changed setting applies to the next job. Never edit a snapshot; change it with `UpdateConfig`, which copies, edits and swaps (replace slices, do not edit them in place). Settings writers (`config.Write*`) save only to `settings.json`; `Load` merges it over `config.yaml`.
- **One program per drive** (`internal/disk/lock.go`, #102): a scan, rip or recovery of a drive first takes `flock` on `$XDG_RUNTIME_DIR/mkvauto/drive-srN.lock` (`MKVAUTO_LOCK_DIR` overrides; outside every HOME, so a test instance with another HOME is covered; the kernel drops it when the process dies). A process that cannot take it leaves the disc alone and the drive card shows an error `In use by another mkvauto`, never waiting; a drive another program has open (`disk.HeldBy`, from `/proc`) says `In use by <name>`. A new `makemkvcon` gets the lock's file handed down (`detach.StartHolding`, `RipRequest.Hold`), so a rip that outlives an update restart keeps the drive locked, and the next start's adoption does not take it (`discRip.drive` nil until the next title: `holdDrive`). Offering a recovery releases it for `mkvauto recover`, which takes it itself. Drive handles are opened close-on-exec (`disk.openDevice`): a detached encode once inherited `/dev/sr1` from the detector.
- **`scanMu`** — serializes `makemkvcon info` scans; concurrent scans interfere via MakeMKV's shared settings file.
- **`activeDrives` map** — prevents the same drive being processed twice if the detector fires duplicate events.
- Queue items are added by `app.go`; the encode worker (`internal/encode/worker.go`) consumes them independently.
- **Setup checks** (`setup.RunChecks`, `SystemCheck`/`FixSystem`): the window shows what is missing (MakeMKV, HandBrake, ffmpeg, the `sg` kernel module loaded and set to load at boot, read access to each drive) with a Fix button (polkit `pkexec`) or the command. First start never prompts on the terminal: `setup.EnsureConfig` writes a default config (detected drives, `~/Videos/mkvauto`).
- TMDB: the lookup runs in a goroutine alongside the rip (`fetchArtwork`), so ripping never waits on the user; rip records and queue items get the artwork folder when it resolves. Labels with run-together words (`NIGHTMAREBEFOREXMAS`) fall back to `searchSquashed` (search the label's start, keep titles whose squashed form is ≥ 0.8 similar). A single match is taken with its top voted artwork, no questions (Edit changes it), but only when it looks like the label (`tmdb.Resembles`: squashed forms ≥ 0.6 similar or one holds the other); a generic label like `LOGICAL_VOLUME_ID` (Polar Express) found "Emotional Logical". A best match that does not resemble the label is asked about, and when the question times out the disc keeps its label instead. Zero or several matches → `tmdb:select` prompt with a manual search box (`SearchTMDB`, picked IDs fetched via `MovieByID`); then `artwork:select` offers up to 24 covers and banners (backdrops), shown 3 at a time ("Load more"), or the user uploads their own (base64 `[]byte` in the answer; `tmdb.UploadExt` allows JPEG/PNG/WebP ≤ 20 MB; headless calls are capped at 64 MB). The artwork question only follows a movie the user picked. Escape closes the movie and artwork dialogs (`closeMovieSelection`: an edit changes nothing, a rip's question keeps its default). Prompts go through `askUser` (`internal/app/tmdb.go`): they hold `interactionMu`, carry `seconds` for the dialog's countdown, and fall back to the best match / top-voted art / keeping the earlier rip after `promptTimeout` (10 s) so unattended rips continue; the dialog's first touch calls `HoldPrompt`, which waits `promptHold` (2 min) instead and emits `prompt:held` so every UI stops counting. Artwork (`poster`, `backdrop`, `logo`, `movie.txt`) goes into the movie's library folder; after a save from the page every artwork URL carries `?v=<artworkRev>` so cards load the new image. Rips, queue items and drive cards keep that folder name (`artwork`); `ui.ArtworkHandler` serves `/artwork/<folder>/{cover,backdrop}` in both builds (Wails `AssetServer.Handler`, headless `Server.Handle`), and every list renders through `mediaCard` in `frontend/js/*.js`. The TMDB key may be a v3 API key or a v4 read token (`eyJ…`, sent as Bearer).
- MakeMKV license is written to `~/.MakeMKV/settings.conf` via `makemkv.SetKey()`, not stored in config.

## Config Shape

See `example.config.txt` for full reference. Key fields:
- `encoded_dir` — library root (movies under `Movies/`, no `raw/`/`encoded/` subfolders); `raw_dir` — optional rip staging, empty stages in a hidden `.mkvauto-rip-<uuid>` folder inside the library (rename, no copy); both take network addresses (smb://, nfs://, sftp:// …) via GVFS
- Optical drives are not configured: `watchDrives` (`internal/app/app.go`) reads `disk.Drives()` (`/dev/sr*`; none with `MKVAUTO_NO_DRIVES=1`, for a test instance beside the running app) every 3 s, gives each new drive a card and a detector, and drops unplugged ones (`drive:removed`); an old `drive:` section is ignored
- `handbrake.presets_dir` — directory of HandBrake JSON preset files (default `~/.config/mkvauto/hbpresets`). The measured recommended presets (`internal/setup/recommended/mkvauto-*.json`) are embedded and written there on every start (`setup.InstallRecommendedPresets`), so the Presets dialog always lists them
- `handbrake.{bluray,dvd,uhd4k}.preset_file` — preset filename per disc type
- `handbrake.{bluray,dvd,uhd4k}.subtitle_languages` — set together by the Settings **Subtitle language** dropdown (one language or All; a list set in the file shows as its own choice); audio languages stay per disc type
- `handbrake.threads` — core limit for HandBrake, applied with `taskset` (0 = all)
- `handbrake.adaptive` — encodes and detections at idle CPU/I/O priority (default true)
- `handbrake.auto_profile`, `handbrake.encoder_preset`, `handbrake.no_local_encode`, `worker_listen` — see the sections above
- `web_listen` — web UI address (default `127.0.0.1:8080`: the page has no login, so only this computer; `MKVAUTO_LISTEN` wins; `tailscale serve --bg 8080` shows it on the tailnet; `:8080` opens it to the network). The desktop build serves it too (same `App`, events fan out to the window and the SSE hub; `off` = window only), so the window and every browser share one app, queue and worker list. Prompts emit `prompt:expired` once answered so the other UIs close them
- `thresholds.movie_min_minutes` / `episode_min_minutes` — title auto-selection cutoffs
- `discord_webhook` / `ntfy_url` — optional notifications

## Dependencies

External binaries required at runtime: `makemkvcon`, `HandBrakeCLI`, `ffmpeg`/`ffprobe` (the profile selector; without them the settings fall back to the disc type). MakeMKV also needs the `sg` kernel module (the window offers to load it and make it permanent).

Go deps (key): `wailsapp/wails/v2`, `spf13/viper`, `google/uuid`.

Queue items reach the frontend as `encode.QueueItem` JSON (snake_case, numeric
`status`); keep `frontend/js/` in sync with its tags.
