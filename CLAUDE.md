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
`gui.go` (`!headless`) runs Wails; `headless.go` runs `internal/web`, which binds `ui.WailsApp` methods at `POST /api/call/{Method}` and streams events over SSE (`/api/events`, with replay for late-joining browsers). `/bridge.js` fakes `window.go`/`window.runtime` so `frontend/app.js` is unchanged. Headless first run writes a default config from `MKVAUTO_RAW_DIR`, `MKVAUTO_ENCODED_DIR`, `MKVAUTO_DRIVE` without prompting.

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
frontend/                 Plain HTML/CSS/JS UI (embedded); wailsjs/ is generated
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
internal/ui/              WailsApp: methods bound to the frontend
```

## Runtime Files

| Path | Purpose |
|------|---------|
| `~/.config/mkvauto/config.yaml` | Main config (also `$MKVAUTO_CONFIG`) |
| `~/.mkvauto/queue.json` | Persistent encode queue |
| `~/.mkvauto/mkvauto.lock` | Single-instance lock (PID inside) |
| `~/.mkvauto/mkvauto.log` | Session log (truncated on each start) |
| `~/.MakeMKV/settings.conf` | MakeMKV license key (never in config.yaml) |

## Key Design Constraints

- **`interactionMu`** — serializes all UI prompts (disc type, title selection) across concurrent drives so only one drive uses the interaction channels at a time.
- **`scanMu`** — serializes `makemkvcon info` scans; concurrent scans interfere via MakeMKV's shared settings file.
- **`activeDrives` map** — prevents the same drive being processed twice if the detector fires duplicate events.
- Ripped files go flat into `raw_dir`; MakeMKV names them with its own scheme. `findNewestMKVFile` locates the output by mtime after rip completes.
- Queue items are added by `app.go`; the encode worker (`internal/encode/worker.go`) consumes them independently.
- MakeMKV license is written to `~/.MakeMKV/settings.conf` via `makemkv.SetKey()`, not stored in config.

## Config Shape

See `example.config.txt` for full reference. Key fields:
- `raw_dir` / `encoded_dir` — flat output directories (support `smb://` URIs via GVFS)
- `drive.path` or `drive.paths[]` — one or more optical drives
- `handbrake.presets_dir` — directory of HandBrake JSON preset files
- `handbrake.{bluray,dvd,uhd4k}.preset_file` — preset filename per disc type
- `handbrake.threads` — CPU cores HandBrake is pinned to via `taskset` (0 = all)
- `skip_encoding.{bluray,dvd,uhd4k}` — rip-only mode per disc type
- `handbrake.{bluray,dvd,uhd4k}.auto_transcode` — encode without prompting (set in the Presets dialog)
- `thresholds.movie_min_minutes` / `episode_min_minutes` — title auto-selection cutoffs
- `discord_webhook` / `ntfy_url` — optional notifications

## Dependencies

External binaries required at runtime: `makemkvcon`, `HandBrakeCLI`.

Go deps (key): `wailsapp/wails/v2`, `spf13/viper`, `google/uuid`.

Queue items reach the frontend as `encode.QueueItem` JSON (snake_case, numeric
`status`); keep `frontend/app.js` in sync with its tags.
