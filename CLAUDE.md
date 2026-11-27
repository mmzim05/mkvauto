# mkvauto

Go app for automated disc ripping (MakeMKV) + encoding (HandBrake). Targets Linux (Arch).

## Build & Run

Desktop GUI built with Wails v2 (WebView). Needs `webkit2gtk-4.1`.

```bash
go build -tags desktop,production,webkit2_41 -o mkvauto .
./mkvauto
```

Wails CLI (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0`) is
optional; `wails dev` may fail on newer Go toolchains. For browser-based UI
testing, build with `-tags dev,webkit2_41` and run with
`devserver=localhost:34115 assetdir=$PWD/frontend`: the UI and Go bindings
are then served at http://localhost:34115.

Headless (no WebKit; serves the same frontend over HTTP on `$MKVAUTO_LISTEN`, default `:8080`):
```bash
go build -tags headless -o mkvauto .
docker build -t mkvauto:local .   # image with makemkvcon + HandBrakeCLI; stack template in deploy/
```
The page is **not** built in: both builds read it from disk on every request (`frontendAssets` in `main.go`), from `frontend/` next to the binary, else `~/.local/share/mkvauto/web`, else `/usr/share/mkvauto/web` (the Docker image's copy; the local stack mounts the repo's `frontend/` there). Page edits go live on a reload (F5 / Ctrl+R also works in the desktop window); only Go changes need a rebuild. `gui.go` (`!headless`) runs Wails; `headless.go` runs `internal/web`, which binds `ui.WailsApp` methods at `POST /api/call/{Method}` and streams events over SSE (`/api/events`, with replay for late-joining browsers). `/bridge.js` fakes `window.go`/`window.runtime` so `frontend/app.js` is unchanged. Headless first run writes a default config from `MKVAUTO_RAW_DIR`, `MKVAUTO_ENCODED_DIR`, `MKVAUTO_DRIVE` without prompting.

Install script (Arch, handles deps + MakeMKV license setup):
```bash
./install.sh
```

## Package Layout

```
main.go                   Entry point, flag parsing, --add flow
gui.go                    Wails desktop window (default build)
headless.go               Web server mode (`-tags headless`)
internal/web/             HTTP bridge: method calls + SSE events for headless
frontend/                 Plain HTML/CSS/JS UI, read from disk at runtime; wailsjs/ is generated
internal/app/app.go       Main orchestrator: goroutines, drive/encode lifecycle,
                          emits events through the emit func it is started with
internal/config/          Config load/write (Viper, YAML)
internal/disk/            Drive detection, disc types, eject
internal/encode/          HandBrake wrapper, queue (JSON), worker, state
internal/makemkv/         makemkvcon client, license, output parser, title selector
internal/network/         SMB/NFS mount helpers (GVFS + mount.cifs)
internal/notify/          Discord webhook + ntfy notifications
internal/setup/           First-run wizard, dependency checker, preset updater
internal/tmdb/            TMDB metadata + asset download
internal/library/         Jellyfin movie library on disk (layout, listing, renames)
internal/worker/          `mkvauto worker`: takes encode jobs from a main server
workercmd.go              Flags/env (`MKVAUTO_WORKER_*`) for worker mode
internal/profile/         Movie inspection (ffprobe/ffmpeg) + rules that pick encoder settings
analyzecmd.go             `mkvauto analyze FILE...`: show the classification and chosen settings
internal/setup/system.go  Startup checks (programs, sg module, drive access) and one-click fixes (pkexec)
internal/ui/              WailsApp: methods bound to the frontend
```

## Runtime Files

| Path | Purpose |
|------|---------|
| `~/.config/mkvauto/config.yaml` | Main config (also `$MKVAUTO_CONFIG`) |
| `~/.mkvauto/queue.json` | Persistent encode queue |
| `~/.mkvauto/mkvauto.lock` | Single-instance lock (PID inside) |
| `~/.mkvauto/mkvauto.log` | Session log (truncated on each start) |
| `~/.mkvauto/workers.json` | Joined encode workers (token hashes only) |
| `<worker dir>/worker.json` | On a worker: its server, token and current job |
| `~/.MakeMKV/settings.conf` | MakeMKV license key (never in config.yaml) |

## Key Design Constraints

- **`interactionMu`** — serializes all UI prompts (title selection, already-ripped, TMDB movie/artwork) across concurrent drives; every prompt goes through `askUser` and times out to a safe default.
- **No transcode question:** auto encode is `handbrake.{bluray,dvd,uhd4k}.auto_transcode` (header switch sets all three); with it off a disc is ripped only, and the Ripped card's **Encode** (`EncodeRip`) queues it later. **Edit** (`SetRipMovie`) names an earlier rip after a TMDB movie: renames its folder/files, saves artwork, and moves its queue items (`Queue.Relocate`).
- **Cards:** every list renders through `mediaCard`; hover icons (pause/resume, stop, delete, logs, encode) run `cardAction`, a click elsewhere edits the movie (`editCard`: drive → `SetDriveMovie`, rip/encode → `SetRipMovie`). Rips pause via SIGSTOP (`makemkv.Client.PauseRip`); **Pause all** = `PauseAll`. Auto encode lives in the Presets dialog.
- **Logs:** lines are tagged `[/dev/srN]` or `[encode:<item id>]`; `logStore` (`internal/app/logs.go`) keeps them per source for the card log popups (`GetLogs`), and each movie folder gets its rip log as `.mkvauto.log` (`GetMovieLog`).
- **Edit while ripping:** `driveRip` (`internal/app/driverip.go`) holds the disc's movie; a user edit cancels the TMDB lookup's questions and wins over its result; after the rip reaches the library it renames the folder instead.
- **Detector** (`internal/disk/detector.go`) fires once per insertion: it re-arms only on no-disc/tray-open, never on transient not-ready states.
- **Library layout** (`internal/library`): `encoded_dir/Movies/<Name>/` with `<Name> - Raw.mkv`, `<Name> - Encoded.mkv` (Jellyfin shows them as two versions), other disc titles in `extras/`, `poster`/`backdrop`/`logo`, and `.mkvauto.json` (disc info). `<Name>` is `Title (Year) [tmdbid-N]` or the cleaned disc label. The Ripped list is read from these folders (`GetRippedMovies`); there is no separate rip history.
- **Ripping:** MakeMKV writes into a fresh `raw_dir/.mkvauto-rip-<uuid>/` per disc, so it can never overwrite an earlier rip; finished titles are moved into the library (`AddRaw` never replaces an existing raw file unless the user chose Overwrite; otherwise it keeps both as `Raw 2`).
- **Overwrite guard:** a disc whose label matches a library folder's `.mkvauto.json` triggers `rip:exists`; no answer keeps the existing rip and skips the disc.
- **`scanMu`** — serializes `makemkvcon info` scans; concurrent scans interfere via MakeMKV's shared settings file.
- **`activeDrives` map** — prevents the same drive being processed twice if the detector fires duplicate events.
- Queue items are added by `app.go`; the encode worker (`internal/encode/worker.go`) consumes them independently.
- **Encode workers** (`internal/app/cluster.go`, API on `worker_listen`, default `:8081`, `off` disables): a one-time join code (`CreateWorkerJoinCode`) buys a worker its token. Workers `Claim` one job at a time with a lease (2 min, renewed by heartbeats every 10 s); `ReapExpired` returns jobs of silent workers; a restart of the main server requeues all remote jobs (the worker sees 410 and re-claims). Source download uses HTTP ranges; upload is chunked at `?offset=` (409 returns the real offset), then `complete` checks size + SHA-256 before renaming the `.part` file into the movie folder. The local encoder only takes unleased items (`GetNext` = `Claim("")`); `handbrake.no_local_encode` makes the main server a pure hub. A saved worker token wins over `--join`, so restarts with a spent code work. Run a worker: `docker run mkvauto:local worker --server http://main:8081 --join CODE`; the Add worker dialog shows the exact commands with copy buttons.
- **Per-worker settings** (left Workers panel, `UpdateWorker`): name, colour, cores per encode (`threads`), explicit core pin (`cpus`, so two workers on one machine can use separate cores) and pause. They live in `workers.json` and ride along with each job (`Job.Threads/CPUs`), so cores are managed from the hub; the worker's own `--threads/--cpus` are only defaults. Pause: the heartbeat answer carries `paused`; the worker SIGSTOPs HandBrake and the item's `stage` becomes `paused`, the lease keeps being renewed, and `Claim` returns 204 to a paused worker. The task card is outlined in the worker's colour with a name tag; workers also report their core count (`X-Mkvauto-Cores`).
- **Profile selector** (`internal/profile`, `internal/app/profile.go`): with `handbrake.auto_profile`, or for any disc type with no preset set, a queue item is created `Analyzing` (not claimable) and `chooseProfile` inspects the file (max 2 inspections at once), then `Queue.SetProfile` stores `Settings` on the item (it travels to workers). Settings pick SVT-AV1 10-bit CRF by picture size, lower it for dark or grainy film, add grain synthesis only for medium/heavy grain, never upscale, copy all audio/subtitles. Loose files (`QueueFile`) use the smaller-file clip profile. A failed inspection falls back to disc-type defaults and says so in the reasons. Numbers are constants at the top of `select.go`.
- **Setup checks** (`setup.RunChecks`, `SystemCheck`/`FixSystem`): the window shows what is missing (MakeMKV, HandBrake, ffmpeg, the `sg` kernel module loaded and set to load at boot, read access to each drive) with a Fix button (polkit `pkexec`) or the command. First start never prompts on the terminal: `setup.EnsureConfig` writes a default config (detected drives, `~/Videos/mkvauto`).
- TMDB: the lookup runs in a goroutine alongside the rip (`fetchArtwork`), so ripping never waits on the user; rip records and queue items get the artwork folder when it resolves. Labels with run-together words (`NIGHTMAREBEFOREXMAS`) fall back to `searchSquashed` (search the label's start, keep titles whose squashed form is ≥ 0.8 similar). Zero or several matches → `tmdb:select` prompt with a manual search box (`SearchTMDB`, picked IDs fetched via `MovieByID`); then `artwork:select` offers up to 24 covers and banners (backdrops), shown 3 at a time ("Load more"), or the user uploads their own (base64 `[]byte` in the answer; `tmdb.UploadExt` allows JPEG/PNG/WebP ≤ 20 MB; headless calls are capped at 64 MB). Both prompts go through `askUser` (`internal/app/tmdb.go`): they hold `interactionMu` and fall back to the best match / top-voted art after `tmdbPromptTimeout` (2 min) so unattended rips continue. Artwork (`poster`, `backdrop`, `logo`, `movie.txt`) goes into the movie's library folder. Rips, queue items and drive cards keep that folder name (`artwork`); `ui.ArtworkHandler` serves `/artwork/<folder>/{cover,backdrop}` in both builds (Wails `AssetServer.Handler`, headless `Server.Handle`), and every list renders through `mediaCard` in `frontend/app.js`. The TMDB key may be a v3 API key or a v4 read token (`eyJ…`, sent as Bearer).
- MakeMKV license is written to `~/.MakeMKV/settings.conf` via `makemkv.SetKey()`, not stored in config.

## Config Shape

See `example.config.txt` for full reference. Key fields:
- `raw_dir` — rip staging (temporary); `encoded_dir` — library root (movies under `Movies/`); both support `smb://` URIs via GVFS
- `drive.path` or `drive.paths[]` — one or more optical drives
- `handbrake.presets_dir` — directory of HandBrake JSON preset files
- `handbrake.{bluray,dvd,uhd4k}.preset_file` — preset filename per disc type
- `handbrake.threads` — CPU cores HandBrake is pinned to via `taskset` (0 = all); `handbrake.cpus` — explicit core list (wins)
- `handbrake.auto_profile`, `handbrake.encoder_preset`, `handbrake.no_local_encode`, `worker_listen` — see the sections above
- `skip_encoding.{bluray,dvd,uhd4k}` — rip-only mode per disc type
- `handbrake.{bluray,dvd,uhd4k}.auto_transcode` — encode without prompting (set in the Presets dialog)
- `thresholds.movie_min_minutes` / `episode_min_minutes` — title auto-selection cutoffs
- `discord_webhook` / `ntfy_url` — optional notifications

## Dependencies

External binaries required at runtime: `makemkvcon`, `HandBrakeCLI`, `ffmpeg`/`ffprobe` (the profile selector; without them the settings fall back to the disc type). MakeMKV also needs the `sg` kernel module (the window offers to load it and make it permanent).

Go deps (key): `wailsapp/wails/v2`, `spf13/viper`, `google/uuid`.

Queue items reach the frontend as `encode.QueueItem` JSON (snake_case, numeric
`status`); keep `frontend/app.js` in sync with its tags.
