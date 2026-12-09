# Encoder tuning for the movie re-rip (run on gandalf)

Brief for a Claude session on **gandalf**. The user rips a few Blu-ray remuxes there with MakeMKV. Your job: find the
x265 settings that give the **smallest files with no visible quality loss**, measured and backed by evidence, then
hand back a report. The final batch encode will run later on `shire` (Ryzen 9 7900X, 24 threads).

## Background
- Jellyfin library of ~150 1080p movies and 10 4K movies. Current files are starved AV1 (e.g. 1.6 Mbps at 1080p) with
  **visible banding in dark scenes**. Everything will be re-ripped from disc.
- Main clients are **Amazon Fire TV Sticks**: AV1 behaves badly on them. They direct-play HEVC Main10.
- Decisions already made:
  - Codec: **HEVC 10-bit (libx265, CPU)**, Main10, `yuv420p10le` even for 8-bit sources (it reduces banding).
  - No hardware encoders (NVENC/QSV/AMF) for the archive copies. They need more bits for the same quality.
  - Keep **real film grain** (no denoising, no grain synthesis). Grain also dithers dark gradients.
  - The remux is kept as the source archive, so the encode only has to be visually transparent for playback.
  - Audio and subtitles are stream-copied (`-map 0 -c copy`). Only the video is tuned.

## Inputs
The user puts 4–5 remuxes in a test folder (ask for the path), covering:
1. Grainy live action (35 mm look)
2. Clean animation
3. Dark film with the banding problem
4. 4K HDR (HDR10, maybe Dolby Vision)
5. One of the user's choice

**Never modify or delete the source remuxes.** Write everything to a separate `work/` folder.

## 0. Tools
Check, and install what's missing (ask before installing system packages):
- `ffmpeg` built with `--enable-libx265` and `--enable-libvmaf` (libvmaf ≥ 2.3 for the **CAMBI** banding metric).
  Check: `ffmpeg -hide_banner -filters | grep vmaf` and `ffmpeg -h encoder=libx265`.
- `ffprobe`, `mediainfo`
- For the 4K disc: `dovi_tool` (only if the source has Dolby Vision)
- Optional: `ab-av1` (has `crf-search` with `--encoder libx265`) as a cross-check.

Record the CPU and thread count. gandalf's encode speed differs from shire's, so report fps and give a shire estimate.

## 1. Inventory each source
For every file: video codec, resolution, bit depth, bitrate, frame rate, duration, HDR side data and DV:
```
ffprobe -v error -select_streams v:0 -show_entries stream=codec_name,profile,width,height,pix_fmt,r_frame_rate,bit_rate,color_transfer,color_primaries,color_space:stream_side_data -of json IN.mkv
ffprobe -v error -select_streams v:0 -read_intervals "%+#1" -show_frames -show_entries frame=side_data_list -of json IN.mkv   # mastering display / content light level
```

## 2. Pick test scenes
3–4 scenes of about 20 s per film:
- the **darkest smooth gradients** (night sky, fades, shadows on walls): this is where banding shows
- the **heaviest grain / motion** scene
- one normal scene

Find dark scenes with `signalstats` (low `YAVG`, low `YDIF`) and confirm by looking at extracted frames. Note each
scene's start time. Don't cut with `-c copy` (it snaps to keyframes). Encode straight from the source with
`-ss <t> -t 20` placed before `-i`, and use the same `-ss/-t` for the reference in the metrics step.

## 3. Encode matrix
Base command (1080p):
```
ffmpeg -ss T -t 20 -i IN.mkv -map 0:v:0 -c:v libx265 -preset slow -crf CRF -pix_fmt yuv420p10le \
  -x265-params "PARAMS" -an -sn out/NAME_sceneX_SETNAME_crfCRF.mkv
```
- CRF: 14, 16, 18, 20, 22, 24 (go higher for clean animation if everything passes)
- Parameter sets:
  - **A (baseline):** `aq-mode=3:aq-strength=0.9:deblock=-1,-1:psy-rd=2:psy-rdoq=1:no-sao=1`
  - **B (grain):** `tune=grain` (x265's preset for grain), plus `aq-mode=3`
  - **C:** A with `aq-strength=1.0` (only if A shows banding near the chosen CRF)
- Also run `-preset slower` on the winning CRF for one scene, to see if the size saving is worth the time.
- **4K HDR:** add `hdr10=1:hdr10-opt=1:repeat-headers=1:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc`
  plus the source's `master-display=...` and `max-cll=...` (from step 1). If the source has Dolby Vision, test a
  `dovi_tool` extract/inject on one sample and report whether it works end to end. Also report the remux bitrate:
  keeping the 4K remux unencoded is a valid outcome.

## 4. Measure
For every encode, compute against the same source segment (both sides converted to the same pixel format):
```
ffmpeg -i DIST.mkv -ss T -t 20 -i IN.mkv -lavfi \
 "[0:v]setpts=PTS-STARTPTS,format=yuv420p10le[d];[1:v]setpts=PTS-STARTPTS,format=yuv420p10le[r];\
  [d][r]libvmaf=model=version=vmaf_v0.6.1:feature=name=cambi:n_threads=16:log_fmt=json:log_path=DIST.json" -f null -
```
- Use the `vmaf_4k_v0.6.1` model for 4K. VMAF isn't reliable on HDR (PQ), so for 4K lean on CAMBI and the visual check.
- Also run CAMBI on the **source alone**. Some banding may already be in the master, and only the increase counts.
- Record: VMAF mean, VMAF 1%-low (1st percentile of per-frame scores), CAMBI mean and max (encode and source),
  file size, bitrate, encode fps.

**Pass criteria** (adjust if the visual check disagrees, and say so):
- VMAF mean ≥ 96 and 1%-low ≥ 92
- CAMBI max of the encode ≤ source CAMBI max + 0.5 (CAMBI < 1 is generally invisible, ~5 is clearly visible)

For each film, the chosen CRF is the **highest CRF that passes in every scene**.

## 5. Visual check
- From each dark scene, extract the same frame from the source and from the encodes at the chosen CRF and at +2/+4,
  as PNG. Also make a copy brightened with `eq=gamma=2.0:brightness=0.1` so banding is easy to see. Look at them
  yourself (view the images) and note any banding, smearing or lost grain.
- Make 30 s **TV test clips** of the darkest scene (source vs chosen CRF vs chosen CRF+2, with audio copied) for the
  user to play on the Fire Stick through Jellyfin. Confirm that they direct-play (Jellyfin dashboard: "Direct Play",
  not "Transcode").

## 6. One full-length encode
Encode one complete 1080p film at the recommended settings. Report the size against the remux, the average bitrate
and the encode time (also scaled to the 7900X if gandalf's CPU differs). Spot-check one dark scene in the result.

## Deliverable
Write `REPORT.md` in the work folder with:
1. Results table: film, category, scene, param set, CRF, VMAF mean / 1%-low, CAMBI (source/encode), size MB per
   minute, bitrate, fps.
2. The recommendation: CRF per category (clean/animation, normal live action, grainy, 4K HDR), the param set, and the
   final ffmpeg command for each category (1080p and 4K HDR), plus whether DV survived.
3. Expected library size: 150 × 1080p + 10 × 4K at those settings.
4. Anything surprising, e.g. sources that are already banded or settings that failed the visual check while passing
   the metrics.

Keep the comparison PNGs and TV clips in the work folder, and delete the other test encodes when you're done.
Stop when the report is written. Don't start batch-encoding the library: that will be set up on shire.
