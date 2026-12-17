- [ ] pull cover images from the movie database and display it in the "drives" card the encoding queue cards

- [ ] fix card selection

- [ ] move settings to the very last tab

- [ ] remove the license tab and move the license key into the settings

- [ ] when cancelling the error message stays there even when a new encode starts so that needs to get fixed

- [ ] send movies to a Jellyfin server (future feature, not started)
  - Settings: Jellyfin URL, API key, and where the server's movie library
    can be written (a mounted/SMB path, or SFTP host + path).
  - Jellyfin's API cannot receive media files: copy the file to the
    server's library folder first, then call
    `POST /Library/Media/Updated` (`{"Updates":[{"Path": "<folder>",
    "UpdateType": "Created"}]}`, header `X-Emby-Token: <api key>`) so
    Jellyfin scans just that folder.
  - New upload queue (separate from encoding) with progress, retry and
    cancel; uploads never delete or move the local files.
  - Per movie, choose to send the Raw or the Encoded version.
  - On the server the file is named without the version label:
    `Movies/Title (Year) [tmdbid-N]/Title (Year) [tmdbid-N].mkv`, plus
    poster/backdrop/logo.

- [~] multiple machines: one main server plus encode workers (done and stress tested: join codes, workers panel with per-worker colour/cores/pause, worker name tags on tasks, resumable transfers, leases; still to do: ripping-only machines that report to the main server, an official worker package/service unit)
  - Roles, same program in different modes: the main server owns the
    library, encode queue, web UI and TMDB; encode workers (any number)
    take jobs from it; machines with drives can rip and report to it.
  - Joining: the main server's UI creates a one-time join code; on the
    worker, `mkvauto worker --server <url> --join <code>` trades it for the
    worker's own access token (stored locally, sent with every request).
    The UI lists workers and can revoke a token.
  - Jobs: a worker holds one job at a time. It asks for the next queue item
    only after its current job is finished (encoded, uploaded and
    confirmed), so queued items stay free for idle workers. While working it
    sends heartbeats; if it goes quiet, the item goes back to the queue
    after a timeout. Each machine shows in the UI with what it is encoding.
  - Transfer (copy first, never encode over the network): the worker
    downloads the raw rip to local scratch, encodes locally, uploads the
    encode into the movie folder, and deletes its local copy only after the
    server confirms the upload (size + SHA-256 match). The user never picks
    a protocol: it is HTTP on its own port (`worker_listen`, default :8081;
    meant for a LAN or Tailscale, not the open internet), chunked and
    resumable (an interrupted copy continues from where it stopped), with a
    checksum check at the end; the encode appears in the library only once
    complete (written as a temp file, then renamed).
  - Paths never leave the main server: a worker only sees job IDs and
    fetches the source and preset through the API.
  - Open: a firewall on the main server must allow the port (ufw:
    `sudo ufw allow from 192.168.1.0/24 to any port 8081 proto tcp`).

- [x] automatic encoder profile per movie (`internal/profile`): inspects the
  rip (ffprobe format, HDR/Dolby Vision, 12 sampled segments for brightness
  and grain, interlacing) plus TMDB genres, and picks SVT-AV1 10-bit
  settings with a stated reason for each choice. Loose files queued as clips
  (`QueueItem.Clip`) get a smaller-file profile; nothing queues them since
  `QueueFile` was removed (#85). `mkvauto analyze FILE...`
  shows the classification and settings without encoding.
  - [ ] still to tune with measured results on full films: the CRF per
    picture size, grain synthesis levels, and whether Dolby Vision sources
    need their own handling (HandBrake's AV1 cannot carry the Dolby Vision
    layer; the HDR10 base is kept).

- [ ] Arch package: PKGBUILD that installs the sg module setting
  (`/usr/lib/modules-load.d/mkvauto.conf`) and depends on makemkv,
  handbrake-cli and ffmpeg, so a fresh install needs no manual steps.
