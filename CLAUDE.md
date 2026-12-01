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

Headless (no WebKit; serves the same frontend over HTTP on `$MKVAUTO_LISTEN`, default `:8080`):
```bash
go build -tags headless -o mkvauto .
docker build -t mkvauto:local .   # image with makemkvcon + HandBrakeCLI; stack template in deploy/
```
The page is **not** built in: both builds read it from disk on every request (`frontendAssets` in `main.go`), from `frontend/` next to the binary, else `~/.local/share/mkvauto/web`, else `/usr/share/mkvauto/web` (the Docker image's copy). Page edits go live on a reload (F5 / Ctrl+R also works in the desktop window); only Go changes need a rebuild. `gui.go` (`!headless`) runs Wails; `headless.go` runs `internal/web`, which binds `ui.WailsApp` methods at `POST /api/call/{Method}` and streams events over SSE (`/api/events`, with replay for late-joining browsers). `/bridge.js` fakes `window.go`/`window.runtime` so `frontend/app.js` is unchanged. Headless first run writes a default config from `MKVAUTO_RAW_DIR`, `MKVAUTO_ENCODED_DIR` without prompting; optical drives are found automatically.

Install script (Arch: dependencies, the `sg` module and optical group, build, then install to `~/.local` (self-updating), `/usr/local` or a local pacman repository); `./uninstall.sh` undoes it and never touches the library:
```bash
./install.sh
```

**Releases and updates** (`internal/update`, `internal/app/update.go`, `scripts/release.sh`): the version is `update.Version` (`mkvauto --version`). `scripts/release.sh` builds the desktop binary, packs it with `frontend/` into `mkvauto-<version>-linux-x86_64.tar.gz` plus `.sha256`, tags `v<version>` and creates the GitHub release with `gh`. The app asks where `releases/latest` redirects at start and every 6 h (`MKVAUTO_NO_UPDATE_CHECK=1` turns it off; the Docker stack sets it) and shows a header button. Only a copy in the user's home updates itself (`update.Kind`: `/usr` is a system package, `go.mod` beside the binary a source checkout; those only link the release page). Installing never stops work: the archive is checked (SHA-256, the new binary must report the version), the binary is renamed over the running one, and the page waits in `<web dir>.next` until `update.ApplyStaged` swaps it in at the next start. **Restart to update** drains first: no new rips, detections or encodes start (`takesJobs`, claims answer 204) and the restart (`startAfterExit`, a `sh` that waits for the PID) happens once nothing runs (`busyNow`); queued movies resume afterwards.

**Desktop app** (`gui.go`, `tray.go`): closing the window only hides it while a tray host exists (StatusNotifierWatcher on the session bus; `fyne.io/systray`); the tray icon opens the window or the web UI, or quits. Starting it again shows the running window (Wails `SingleInstanceLock`); the app's own lock file would otherwise SIGTERM the running instance and its rips. `WEBKIT_DISABLE_DMABUF_RENDERER=1` is set by default: WebKitGTK's DMABUF renderer dies on Wayland with NVIDIA explicit sync ("Missing acquire timeline", Gdk error 71). The icon is `build/appicon.png` (copy in `frontend/icon.png`).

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
internal/profile/         Movie inspection (ffprobe/ffmpeg), grain measuring/matching, grain tables + rules that pick encoder settings
internal/tools/           Helper programs embedded in the binary (grav1synth)
analyzecmd.go             `mkvauto analyze FILE...`: show the classification and chosen settings
internal/setup/system.go  Startup checks (programs, sg module, drive access) and one-click fixes (pkexec)
internal/ui/              WailsApp: methods bound to the frontend
internal/update/          GitHub release check, download and self-install
scripts/release.sh        Builds and publishes a release (gh)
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
- **No transcode question:** every rip is queued for encoding (with the disc type's preset, or the profile selector when none is set). Whether it encodes right away is per worker: **Auto encode** on a worker card (`WorkerSettings.AutoEncode`, stored inverted as `workerRecord.Manual`) lets it take queued jobs by itself; off, it finishes its job and `Claim` returns 204 (the local encoder checks `encode.Worker.TakeJobs`). The Workers panel button sets all (`SetAutoEncodeAll`). The Ripped card's **Encode** (`EncodeRip`) queues older rips; its badge reads **Encoded** once the encode exists. **Edit** (`SetRipMovie`) names an earlier rip after a TMDB movie: renames its folder/files, saves artwork, and moves its queue items (`Queue.Relocate`). Changing a disc's movie before its rip lands removes the artwork-only folder of the earlier choice (`Library.RemoveArtworkOnly`, also when the lookup finishes after the edit).
- **Board:** drives have their own row (DRIVES, outlined idle or ripping) above the MOVIES board (`renderBoard` in `frontend/app.js`), where rips and encodes share one board: `boardEntries` makes one entry per film (a rip with an unfinished queue item shows as that item, a finished encode as its rip) with a stage (`STAGES`: drive, ripping, ripped, queued, analyzing, encoding, failed, encoded), each outlined in its own colour (`.stage-<name>`), with its stage as a browser-style tab in that colour standing on the outline, flush with its left edge (`.card-tags`; the card's top-left corner is square under it). A movie a worker holds (`workerOf`: detecting its settings or encoding it; one at a time) leaves the board and is shown inside that worker's card in the Workers panel (`.worker-slot`), with a progress bar for every stage (download, detection, encode, upload). A movie waiting for settings detection shows as Ripped; it is Queued only once its settings exist. Renders go through `morphChildren`, which patches only changed attributes and text, so updates never rebuild cards or reload cover images. A queued item (not yet claimed by a worker) can be removed from the queue (files are kept) or put **On Hold** with the hand button at its bottom right (`SetQueueItemHeld`, `QueueItem.Held`): no worker detects or encodes it until it is released; a held card keeps its stage tab and gets a second **On Hold** tab beside it (the rightmost tab's colour sets the outline), shows a fist, is darkened and always sorts last. Stage sort runs from the furthest stage (encoded) down to the drives. Every progress bar shows the time left, estimated from its rate since it was first seen (`timeLeft`). Sort by stage (default, process order), title, date or disc type. Each legend chip is a switch that hides or shows its stage (`view.hidden`). Views: cards (S/M/L), list (wide cards) and details (table whose rows reuse the cards' icons); the choice is kept in `localStorage` (`mkvauto.view`). The web server sends page files with `Cache-Control: no-cache` so edits show on reload.
- **Cards:** every card renders through `mediaCard`; its status lines are not shown on the card but as the stage tab's hover title (errors stay on the card); hover icons (pause/resume, stop, delete, file location, logs, encode) run `cardAction`. **File location** on the computer running mkvauto opens the folder at once (`OpenMovieFolder(id)`, a library movie id, never a path: FileManager1 `ShowItems`, else `xdg-open`); in a browser elsewhere it shows the folder, raw and encode paths and copies the folder path to the clipboard. The server tells the page which (`window.mkvautoLocal`, injected by `handleIndex` from `isLocal`: loopback or one of this machine's addresses); the desktop window is always local. A click elsewhere on a card edits the movie (`editCard`: drive → `SetDriveMovie`, rip/encode → `SetRipMovie`). Rips pause via SIGSTOP (`makemkv.Client.PauseRip`); **Pause all** = `PauseAll`. Auto encode lives on the worker cards.
- **Logs:** lines are tagged `[/dev/srN]` or `[encode:<item id>]`; `logStore` (`internal/app/logs.go`) keeps them per source for the card log popups (`GetLogs`), and each movie folder gets its rip log as `.mkvauto.log` (`GetMovieLog`).
- **Edit while ripping:** `driveRip` (`internal/app/driverip.go`) holds the disc's movie; a user edit cancels the TMDB lookup's questions and wins over its result; after the rip reaches the library it renames the folder instead.
- **Detector** (`internal/disk/detector.go`) fires once per insertion: it re-arms only on no-disc/tray-open, never on transient not-ready states.
- **Library layout** (`internal/library`): `encoded_dir/Movies/<Name>/` with `<Name> - Raw.mkv`, `<Name> - Encoded.mkv` (Jellyfin shows them as two versions), other disc titles in `extras/`, `poster`/`backdrop`/`logo`, and `.mkvauto.json` (disc info). `<Name>` is `Title (Year) [tmdbid-N]` or the cleaned disc label. The Ripped list is read from these folders (`GetRippedMovies`); there is no separate rip history.
- **Partial encodes:** HandBrake writes `.<Name> - Encoded.encoding.mkv` (`encode.PartialPath`, hidden from Jellyfin and the library) and renames it once the encode and its grain table are done, so a stopped or killed encode never looks encoded. At start `removeLeftovers` deletes partial encodes and inspection work folders (`profile.WorkPatterns`) a killed session left in the movie folders; remote upload `.part` files stay for resuming.
- **Ripping:** MakeMKV writes into a fresh `raw_dir/.mkvauto-rip-<uuid>/` per disc, so it can never overwrite an earlier rip; finished titles are moved into the library (`AddRaw` never replaces an existing raw file unless the user chose Overwrite; otherwise it keeps both as `Raw 2`).
- **Overwrite guard:** the movie is identified before ripping (`driveRip.awaitIdentity`: the lookup's pick, or the user's drive card edit), then `Library.FindDuplicates` looks for an earlier rip: the same TMDB film when identified, else the same disc label among rips never named after a film (discs of different films share labels like `LOGICAL_VOLUME_ID`). A hit triggers `rip:exists`; no answer keeps the existing rip and skips the disc. A duplicate of a named film keeps that folder's artwork.
- **Disc type:** MakeMKV calls UHD discs "Blu-ray disc"; `makemkv.ParseInfo` marks a Blu-ray with a 2160-line video stream as `UHD Blu-ray`. `makemkvcon` and `HandBrakeCLI` get `Pdeathsig: SIGKILL`, so killing mkvauto never leaves them holding a drive or encoding.
- **`scanMu`** — serializes `makemkvcon info` scans; concurrent scans interfere via MakeMKV's shared settings file.
- **`activeDrives` map** — prevents the same drive being processed twice if the detector fires duplicate events.
- Queue items are added by `app.go`; the encode worker (`internal/encode/worker.go`) consumes them independently.
- **Encode workers** (`internal/app/cluster.go`, API on `worker_listen`, default `:8081`, `off` disables): a one-time join code (`CreateWorkerJoinCode`) buys a worker its token. Workers `Claim` one job at a time with a lease (2 min, renewed by heartbeats every 10 s); `ReapExpired` returns jobs of silent workers; a restart of the main server requeues all remote jobs (the worker sees 410 and re-claims). Source download uses HTTP ranges; upload is chunked at `?offset=` (409 returns the real offset), then `complete` checks size + SHA-256 before renaming the `.part` file into the movie folder. The local encoder only takes unleased items (`GetNext` = `Claim("")`); `handbrake.no_local_encode` makes the main server a pure hub. A saved worker token wins over `--join`, so restarts with a spent code work. Run a worker: `docker run mkvauto:local worker --server http://main:8081 --join CODE`; the Add worker dialog shows the exact commands with copy buttons.
- **When all done** (bottom right, next to Pause all; `SetWhenDone`, `internal/app/power.go`): do nothing, suspend or shut down (`systemctl`) once no drive is busy and no unheld movie waits or runs. It arms only after work was seen since it was set, then waits `powerGrace` (1 min, UI countdown with Cancel); it clears itself after running. Not saved across restarts.
- **Storage:** the bottom of the Workers panel shows the free space of the library's disk, and the rips' disk when `raw_dir` is on another one (`GetStorage`, `statfs`; refreshed every 30 s and after each encode; red at 90% used).
- **Per-worker settings** (left Workers panel, `UpdateWorker`): name, colour, core limit (`threads`, applied with `taskset` on the first N cores), pause, and **encode first** (`EncodeFirst`: take queued encodes before settings detections; `claimFor`, and `encode.Worker.EncodeFirst` locally). They live in `workers.json` and ride along with each job (`Job.Threads`), so cores are managed from the hub; the worker's own `--threads` is only a default. Pause: the heartbeat answer carries `paused`; the worker SIGSTOPs HandBrake and the item's `stage` becomes `paused`, the lease keeps being renewed, and `Claim` returns 204 to a paused worker. The task card is outlined in the worker's colour with a name tag; workers also report their core count (`X-Mkvauto-Cores`). This machine's own encoder is listed first as the `local` worker (no token, cannot be removed, hidden with `no_local_encode`): its pause is the encode pause and its core limit is `handbrake.threads` in the config (`updateLocalWorker`).
- **Profile selector** (`internal/profile`, `internal/app/profile.go`): with `handbrake.auto_profile`, or for any disc type with no preset set, a queue item is created `Analyzing` (not claimable for encoding) and settings detection is a job of its own: `Queue.ClaimAnalysis` hands it to one worker, under the same gate as encodes (auto encode on, not paused). Every worker does one job at a time, detection or encode; this machine's encode worker calls `detectNext` (`encode.Worker.Detect`, `profile.Detect`, under `handbrake.threads` via `profile.WithCores`) before it takes an encode. A remote worker that sends `X-Mkvauto-Detect: 1` on claim gets a `detect` job: it downloads the source, detects, posts the settings to `/worker/jobs/{id}/profile` (step text rides on heartbeats), and keeps the source. Its next claim (`X-Mkvauto-Have`) encodes that movie first, so the source is downloaded once. A worker claims in this order: that kept movie's encode, then a detection, then any encode (a worker set to encode first swaps the last two). `finishDetect` applies the config's encoder preset, logs the reasons and stores `Settings` with `Queue.SetProfile` (holder-checked; it travels to workers). Settings pick SVT-AV1 10-bit CRF by picture size, lower it for dark film and heavy grain, and keep the source's exact frame (`--crop-mode none --auto-anamorphic`, max size = source; the recommended presets also have crop off), copy all audio/subtitles. **Subtitles** (`subtitles.go`, for an English viewer): `analyzeTracks` reads the default audio language and counts each English PGS track's captions and forced captions (forced flag 0x40 in the presentation segments) in one ffmpeg pass; `chooseSubtitles` keeps every track and marks one default: the full English track for a non-English film, else an added forced-only copy (`--subtitle 1..N,k --subtitle-forced=N+1 --subtitle-default=N+1`) when forced captions exist, else a short (≤20%) English track; a configured subtitle language list limits the kept tracks but never drops the planned default or forced source track, and a configured audio language list always keeps the film's own language (`Settings.AudioLanguage`; Passion is Aramaic). **Grain** (`grain.go`) is measured only in dark, plain blocks (robust 3x3 residual spread, fine and 2x2-binned coarse, full-range 10-bit values), never assumed from the genre (stop-motion and some digital animation have grain). **Grain matching** (`match.go`, `MatchGrain`, also run by `mkvauto analyze`) cuts lossless 4 s clips (ffv1) from the two samples with the most plain dark area and trial-encodes them uncropped at preset 8. Preferred: a **grain table** (`table.go`): SVT-AV1 denoises (`film-grain-denoise=1`), `grav1synth remove` + `diff` measure the film's grain against the denoised clip, `filmGrainTable` keeps the median-strength entry stretched over the whole film, and it is kept only if the table brings the clip's grain back within 20% fine / 25% coarse. It rides on `Settings.GrainTable` and `HandBrake.Encode` writes it in after the encode (`Settings.ApplyGrainTable`, on workers too; a failure keeps the encoder's grain). Fallback: keep the real grain and interpolate the `film-grain` level whose output has the source's grain, stopping when a step adds almost nothing. While this runs the queue item's `AnalysisStep` names the step and `Progress` how much is done (`profile.Step`: Analyze's samples take the first 35%, MatchGrain's trial encodes the rest; remote workers send both on heartbeats); the card, inside its worker's card, shows **Detecting Settings**. A movie no worker has taken yet shows "Waiting for a worker" (`profile.DetectTimeout` 30 min). A restart starts detection over. Loose files (`QueueFile`) use the smaller-file clip profile. A failed inspection falls back to disc-type defaults and says so in the reasons. Numbers are constants at the top of `select.go`, set from VMAF measurements (see the comment there).
- **Setup checks** (`setup.RunChecks`, `SystemCheck`/`FixSystem`): the window shows what is missing (MakeMKV, HandBrake, ffmpeg, the `sg` kernel module loaded and set to load at boot, read access to each drive) with a Fix button (polkit `pkexec`) or the command. First start never prompts on the terminal: `setup.EnsureConfig` writes a default config (detected drives, `~/Videos/mkvauto`).
- TMDB: the lookup runs in a goroutine alongside the rip (`fetchArtwork`), so ripping never waits on the user; rip records and queue items get the artwork folder when it resolves. Labels with run-together words (`NIGHTMAREBEFOREXMAS`) fall back to `searchSquashed` (search the label's start, keep titles whose squashed form is ≥ 0.8 similar). A single match is taken with its top voted artwork, no questions (Edit changes it). Zero or several matches → `tmdb:select` prompt with a manual search box (`SearchTMDB`, picked IDs fetched via `MovieByID`); then `artwork:select` offers up to 24 covers and banners (backdrops), shown 3 at a time ("Load more"), or the user uploads their own (base64 `[]byte` in the answer; `tmdb.UploadExt` allows JPEG/PNG/WebP ≤ 20 MB; headless calls are capped at 64 MB). The artwork question only follows a movie the user picked. Escape closes the movie and artwork dialogs (`closeMovieSelection`: an edit changes nothing, a rip's question keeps its default). Prompts go through `askUser` (`internal/app/tmdb.go`): they hold `interactionMu`, carry `seconds` for the dialog's countdown, and fall back to the best match / top-voted art / keeping the earlier rip after `promptTimeout` (10 s) so unattended rips continue; the dialog's first touch calls `HoldPrompt`, which waits `promptHold` (2 min) instead and emits `prompt:held` so every UI stops counting. Artwork (`poster`, `backdrop`, `logo`, `movie.txt`) goes into the movie's library folder. Rips, queue items and drive cards keep that folder name (`artwork`); `ui.ArtworkHandler` serves `/artwork/<folder>/{cover,backdrop}` in both builds (Wails `AssetServer.Handler`, headless `Server.Handle`), and every list renders through `mediaCard` in `frontend/app.js`. The TMDB key may be a v3 API key or a v4 read token (`eyJ…`, sent as Bearer).
- MakeMKV license is written to `~/.MakeMKV/settings.conf` via `makemkv.SetKey()`, not stored in config.

## Config Shape

See `example.config.txt` for full reference. Key fields:
- `encoded_dir` — library root (movies under `Movies/`, no `raw/`/`encoded/` subfolders); `raw_dir` — optional rip staging, empty stages in a hidden `.mkvauto-rip-<uuid>` folder inside the library (rename, no copy); both support `smb://` URIs via GVFS
- Optical drives are not configured: `watchDrives` (`internal/app/app.go`) reads `disk.Drives()` (`/dev/sr*`) every 3 s, gives each new drive a card and a detector, and drops unplugged ones (`drive:removed`); an old `drive:` section is ignored
- `handbrake.presets_dir` — directory of HandBrake JSON preset files (default `~/.config/mkvauto/hbpresets`). The measured recommended presets (`internal/setup/recommended/mkvauto-*.json`) are embedded and written there on every start (`setup.InstallRecommendedPresets`), so the Presets dialog always lists them
- `handbrake.{bluray,dvd,uhd4k}.preset_file` — preset filename per disc type
- `handbrake.threads` — core limit for HandBrake, applied with `taskset` (0 = all)
- `handbrake.auto_profile`, `handbrake.encoder_preset`, `handbrake.no_local_encode`, `worker_listen` — see the sections above
- `web_listen` — web UI address (default `:8080`; `MKVAUTO_LISTEN` wins). The desktop build serves it too (same `App`, events fan out to the window and the SSE hub; `off` = window only), so the window and every browser share one app, queue and worker list. Prompts emit `prompt:expired` once answered so the other UIs close them
- `skip_encoding.{bluray,dvd,uhd4k}` — rip-only mode per disc type
- `thresholds.movie_min_minutes` / `episode_min_minutes` — title auto-selection cutoffs
- `discord_webhook` / `ntfy_url` — optional notifications

## Dependencies

External binaries required at runtime: `makemkvcon`, `HandBrakeCLI`, `ffmpeg`/`ffprobe` (the profile selector; without them the settings fall back to the disc type). MakeMKV also needs the `sg` kernel module (the window offers to load it and make it permanent).

Go deps (key): `wailsapp/wails/v2`, `spf13/viper`, `google/uuid`.

Queue items reach the frontend as `encode.QueueItem` JSON (snake_case, numeric
`status`); keep `frontend/app.js` in sync with its tags.
