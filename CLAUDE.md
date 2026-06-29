# mkvauto

Go app for automated disc ripping (MakeMKV) + encoding (HandBrake). Targets Linux (Arch).

## Branches

| Branch | UI | Status |
|--------|-----|--------|
| `main` | Bubble Tea TUI (`internal/ui/tui.go`) | Stable |
| `wails` | Wails v2 desktop GUI (WebView) | In progress — replaces TUI with web frontend |

The `wails` branch removes `internal/ui/tui.go` and the Bubble Tea dependency. `app.go` is adapted to emit Wails events (`runtime.EventsEmit`) instead of `tea.Program.Send`. All backend logic (disk, encode, makemkv, config, etc.) is unchanged.

## Build & Run

```bash
go build -o mkvauto ./cmd/mkvauto
./mkvauto
```

Install script (Arch, handles deps + MakeMKV license setup):
```bash
./install.sh
```

## Package Layout

```
cmd/mkvauto/main.go       CLI entry point, flag parsing, --add flow
internal/app/app.go       Main orchestrator: goroutines, drive/encode lifecycle
internal/config/          Config load/write (Viper, YAML)
internal/disk/            Drive detection, disc types, eject
internal/encode/          HandBrake wrapper, queue (JSON), worker, state
internal/makemkv/         makemkvcon client, license, output parser, title selector
internal/network/         SMB/NFS mount helpers (GVFS + mount.cifs)
internal/notify/          Discord webhook notifications
internal/setup/           First-run wizard, dependency checker, preset updater
internal/tmdb/            TMDB metadata + asset download
internal/ui/              Bubble Tea TUI model and messages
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

- **`interactionMu`** — serializes all TUI prompts (disc type, title selection) across concurrent drives so only one drive uses the interaction channels at a time.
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
- `handbrake.threads` — 0 = auto
- `skip_encoding.{bluray,dvd,uhd4k}` — rip-only mode per disc type
- `thresholds.movie_min_minutes` / `episode_min_minutes` — title auto-selection cutoffs
- `discord_webhook` — optional Discord notifications

## Dependencies

External binaries required at runtime: `makemkvcon`, `HandBrakeCLI`.

Go deps (key): `charmbracelet/bubbletea`, `charmbracelet/bubbles`, `charmbracelet/lipgloss`, `spf13/viper`, `google/uuid`.

On the `wails` branch: Bubble Tea deps are replaced by `github.com/wailsapp/wails/v2`. Build requires Wails CLI (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`) and `webkit2gtk` on Linux.

## TUI Key Bindings

| Key | Action |
|-----|--------|
| X/E | Cancel rip + eject |
| P / R | Pause / resume rip |
| Space | Pause/resume encode |
| S | Stop encode (keep as failed) |
| D | Delete encode from queue |
| C | Clear completed/failed |
| T | Retry all failed |
| A | Scan raw_dir for missing encodes |
| L | Toggle log view |
| Q | Quit |
