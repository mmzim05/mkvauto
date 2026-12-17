# mkvauto

Rips discs with MakeMKV and encodes them with HandBrake, hands-off. Put a
disc in: mkvauto names the movie from TMDB, rips it into a Jellyfin-style
library, picks encoder settings for that film (resolution, grain, dark
scenes, subtitles) and encodes it to AV1, on this machine or on other
machines that join as workers.

Linux only; the installer targets Arch.

## Features

- **Automatic ripping**: drives are found on their own; the main feature
  is chosen by length, and the movie is identified before ripping so an
  earlier rip is never overwritten.
- **Library layout** for Jellyfin: `Movies/Title (Year) [tmdbid-N]/` with
  the raw rip and the encode as two versions, plus cover, banner and logo.
- **Settings per film**: SVT-AV1 quality by picture size, the film's own
  grain restored with a grain table, the source's exact frame (no
  cropping), and the right subtitles shown by default (translations of
  foreign dialogue, or the full track for a foreign-language film).
- **Text subtitles**: Blu-ray picture subtitles are read with two OCR
  engines (Tesseract and PP-OCR) into styled text tracks that keep italics
  and position; the picture tracks stay. An optional vision model
  (GLM-OCR, downloaded from the settings, or any OpenAI-compatible server)
  checks the lines the engines read differently.
- **Encode workers**: other machines join with a one-time code and take
  settings detections and encodes, one movie at a time.
- **Board** of every movie by stage, with progress and time left, hold
  and release, and an optional suspend or shutdown once everything is done.
- **Desktop window and web UI** sharing one app; a headless build and a
  Docker image for servers.
- **Updates** from GitHub releases, without stopping running work.

## Install

```bash
git clone https://github.com/mmzim05/mkvauto.git
cd mkvauto
./install.sh
```

The installer adds the dependencies (MakeMKV from the AUR, HandBrake,
ffmpeg, Tesseract), loads the `sg` kernel module MakeMKV needs, builds mkvauto and
installs it. On its first start mkvauto writes its config, finds the drives
and asks for the MakeMKV key. `./uninstall.sh` removes it again and keeps
your library.

## Build

```bash
go generate ./internal/tools   # the embedded grav1synth (cargo, clang, ffmpeg headers)
go build -tags desktop,production,webkit2_41 -o mkvauto .
./mkvauto
```

Headless (web UI on `127.0.0.1:8080`: it has no login, so it stays on this computer; the Docker image opens `:8080`; `tailscale serve --bg 8080` shows it on your tailnet) and Docker:

```bash
go build -tags headless -o mkvauto .
docker build -t mkvauto:local .   # stack template in deploy/
```

An encode worker on another machine:

```bash
mkvauto worker --server http://main:8081 --join CODE
```

## Releases

Raise `Version` in `internal/update/update.go`, commit, then run
`scripts/release.sh`: it builds the binary, packs it with the page, tags the
version and publishes the GitHub release that installed copies update from.

## Licence

mkvauto is free software under the GNU General Public License, version 3
or later: see [LICENSE](LICENSE). The OCR engines and models it downloads
on use (Tesseract, ONNX Runtime and PP-OCR: Apache-2.0; GLM-OCR and
llama.cpp: MIT) keep their own licences.
