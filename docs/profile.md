# How encoder settings are chosen

Moved out of CLAUDE.md. Each paragraph is one design constraint.

The old settings selector (inspection rules, `MatchDetail`, `MatchGrain`, the knowledge ledger, the quality check, test
clips, subtitle OCR into SRT, detect jobs for workers) was removed in #129; git history keeps it. Every film is encoded
by the tuned pipeline below, scene by scene. Extras, and films on a machine with `handbrake.no_local_encode`, are
encoded by HandBrake with the preset file of their disc type (`handbrake.<type>.preset_file`). A missing tool or a failed
tuning fails the encode loudly with the reason; nothing falls back silently.

**x265 presets** (#69, `docs/encode-tuning-report.md`, `scripts/encode-tuning/tune.py`): `internal/setup/recommended/mkvauto-x265-{animation,live-action,grain}.json` are HEVC Main10 presets (libx265, preset slow, CRF 26, 18 and 16, `aq-mode=3:aq-strength=0.9:deblock=-1,-1:psy-rd=2:psy-rdoq=1:no-sao=1`) from the VMAF/CAMBI matrix of the report. They are only choices in the Presets dialog for people whose players cannot take AV1 (Fire TV Sticks); no disc type uses them and the profile selector still plans SVT-AV1. At the same VMAF they are several times larger than the SVT-AV1 presets on grainy live action.

## Scene pass (phase 1 of the encoder tuning, #121, #124)

`profile.PassScenes` (`internal/profile/scenepass.go`, `mkvauto scenes FILE DIR [nofiles]`) reads the
whole film at 8 fps, 128x72 gray (brightness and structure only), and writes into DIR `scenes.json`,
`groups.json` and `clips/scene-NNNN.mkv`, one 4 s FFV1 clip per scene.

- **Shots:** a cut is a step of the 16-bin brightness histogram over 0.2 and over 3 times the median
  step 8 samples each side. Fades and dissolves: none (`detectFades` is a marked stub; the by-eye
  test of two rules is in `docs/tuning-history.md`, the open question on #95).
- **Scenes:** a shot joins the scene before it when its fingerprint is under 0.25 from the scene's running
  average. Fingerprint: histogram, dark/mid/bright share, edge density, flat share, motion, contrast.
  A scene under 4 s joins the neighbour (before or after) it looks most like, shortest first, so every
  second of the film is in exactly one scene of at least 4 s. No maximum.
- **Groups:** scenes in time order join the first group whose first scene is under 0.15 away. `MemberCheck`
  (nil accepts) lets a later measurement refuse a member; the scene then starts a group.
- **Clip:** the 4 s window (starts one second apart) closest to the scene's fingerprint.
- **Free space:** a clip cut stops with an error when the disk would fall under `PassMinFree` (50 GB).
- Home Alone 2 (2 h): 203 s wall on 8 cores at idle priority, 398 scenes in 126 groups (79 of them one
  scene), shortest 4.0 s, median 10 s, longest 293 s.

### Setup checks for the denoise tuning (#125)

`pythonCheck` needs a python that imports `cv2` and `numpy` (the flow meter, `internal/profile/denoise.go`); it
is `MKVAUTO_PYTHON` when set (a virtual environment's python), else `python3` on the PATH. A miss fails the
check and says the film is not denoised. `cvvdpCheck` (torch and ColorVideoVDP) is `Optional`: it shows in the
list but `setup.Failing` leaves it out; until it judges, the tuning uses the flow-aligned detail measure alone.

## Encoder tuning arithmetic (phase 3, #121, #126)

`internal/profile/encoderfit.go` and `encoderscreen.go`. The encoder and the scorers are passed in (`EncodeFunc`,
`ScoreFunc`), so a sweep can run anywhere and tests use fakes. `SVTEncode` encodes with ffmpeg's libsvtav1 (same
parameter names as SvtAv1EncApp, `EncodeParams.Extra`); `VMAFScore` gives VMAF mean, 1% low and CAMBI.

- **Sweep** (`SweepRunner.Sweep`): a group's denoised clips at each CRF; bytes and encoder seconds per second of
  footage, scores weighted by footage.
- **Fit and knee** (`fitCurve`): per metric a least-squares parabola (a line for two points) of goodness against
  ln(bytes per second); the knee is the point farthest above the chord between the ends, both axes scaled to 0..1.
- **Presets** (`PresetSlope`): the point where the slope is 0.5 (quality), 1 (balanced, the knee) or 2 (saver) times
  the knee's slope. Each metric gives a CRF; they are averaged by weight (`DefaultMetrics`: ColorVideoVDP and
  detail 3, VMAF mean, 1% low and CAMBI 2, XPSNR and softness 1). A broken floor lowers the CRF a step at a time.
- **Clamp** (`ClampSteps`): neighbouring scenes differ by at most `MaxStep` CRF; only ever lowers a CRF.
- **Plan** (`PlanPresets`): size and encoder time of the whole film per preset from the sweeps; a warning (not a
  limit) when the time is over `Ideal` (default 6 h).
- **Screening** (`SweepRunner.Screen`): each value of each parameter against the default at one CRF; ranked by
  `Gain`, the size saved plus the quality change valued at the default's own curve.
- **Encoder settings** (`DefaultEncoderExtra`, saved in `tuning.json` as `encoder`, used by the sweeps and the final encode): tune 0, enable-tf 2, enable-qm 1 with qm-min 4, found by screening each SVT-AV1 setting on the Home Alone 2 subset and comparing configs at matched quality (`scripts/denoise-bench/config_compare.py`): about 8% fewer bytes for the same scores, no visible difference at equal size. Preset 8 default; presets 6 and 10 are a time/size choice (6: about 12% smaller at 1.4x the time).
- PROVISIONAL, all to be set by the testing step (#123): the floors, the slope factors, `MaxStep`, the weights.

## Grain pass (phase 4, #121, #127)

`internal/profile/grainpass.go`. Per clip (a scene, or a group's leader): raw clip and its denoised clip are encoded
as AV1 carriers (`GrainOptions.Lossless`: SVT-AV1 `lossless=1`; off: a lossy carrier at `CarrierCRF`), grav1synth
`diff` writes the table between the two, the table is written into copies of the denoised carrier at x0.3 to x1.4
(8 strengths, rough), then steps around the best (fine), each copy decoded and judged with `compareGrain` against
the raw clip. The table is then shaped by brightness (`bandFactors`) and kept only if it fits better.
`CheckGrainMembers` tries a group's table and strength on each other clip (a member fails above 1.25 times its own
best loss); `SmoothScales` limits the jump between neighbouring scenes (x1.5); `JoinGrainTables` joins per-scene
tables into one for the film. Carrier, compare, apply and table steps are replaceable, so tests use fakes. The
"run parallel with phase 3" setting belongs to the orchestration (#128), not to this file.

## Report and final encode (#128)

- **Report** (`tuningreport.go`, `pdf.go`): `WriteReport(dir, TuningReport)` writes `Tuning report.pdf` (own PDF
  writer, no dependency): a summary page (presets with estimated size and encoder time, warnings over the ideal, the
  chosen preset, notes), denoise charts (detail kept against noise removed per denoiser, the longest groups) and one
  page per charted group with a chart per metric: measured points, fit line, knee, the three presets' CRFs in colour.
  An earlier report is renamed with its date.
- **Preset** (`PickPreset`): "ask" (or empty) tells the caller to ask the owner; "quality", "balanced" or "saver" fixes it.
- **Final encode** (`finalencode.go`): `ChunkFrames` cuts at the scene starts into whole frames (every frame once);
  `EncodeChunks` runs ffmpeg (scene denoise filter, 10-bit y4m) into the encoder's stdin (`SvtAv1App` builds
  SvtAv1EncApp's command line: CRF per scene, film-grain 0), `Parallel` chunks at once, finished chunks kept in a
  `.done` marker so a restart goes on; `JoinChunks` concat-copies them and muxes the film's other streams and chapters
  back; `WriteFilmGrain` writes the joined table (`JoinGrainTables`) into the film once, instead of slicing a table
  per chunk (same result, one grav1synth run). `EndToEndCheck` cuts stretches of the original and the final film and
  reports scores, grain ratio and loss, detail loss; it reports, it does not pass or fail.
- **Colour tags** (#133): `JoinChunks` writes the source's colour description (primaries, transfer, matrix, range,
  chroma siting) into the AV1 stream (`av1_metadata`). An untagged film is decoded as BT.601 by ffmpeg and many
  players, which turns BT.709 skin red.

## Grain calibration in the final encode (#123)

The phase 4 strength is judged on a lossless copy of the denoised clip, luma only. The final encode smooths away
part of the denoise's leftover noise, so the film came out with 62-87% of the raw's grain. The owner saw it as
fainter. `CalibrateGrain` (`graincalib.go`) therefore sets each scene's strengths on its own encoded chunk, after
`EncodeChunks` and before the film's table is written.

**Measure.** The raw and the chunk are compared over the same frames, in the raw's flat blocks: Y blocks 32 pixels
across, chroma 16, at the plane's own size; a block is flat when its 4x4 cell means spread less than 6 (10-bit). The
grain is a pixel less its 3x3 mean. Luma is compared at the 99th percentile of the grain's magnitude
(`lumaGrainShare`), also per brightness band (`compareBands`); chroma by its summed block deviation. Film grain has
heavy tails (HA2's raw: kurtosis 4.5 to 7) and AV1's synthetic grain is Gaussian, so at the same deviation the raw
shows more distinct specks: matched on the deviation, the film kept 60-88% at the 99th percentile and the owner saw
it too weak. The raw's Cr has sparse compression spikes (kurtosis 93), which a percentile would follow, so chroma
stays on the deviation. Frames come from up to 8 stretches of 1 s spread over the scene, every 5th frame.

**Factor.** Each plane is measured on the chunk without grain (`off`) and with the scene's table (`on`), both
against the raw (1 = all of its grain). Grain adds in power, so the factor that gives back all of it is
`sqrt((1 - off²) / (on² - off²))`, kept within x0.1 to x4 (`planeFactor`). Luma gets one factor per band
(`shapeGrainTable`), Cb and Cr one each (`scalePlanes`). The table's AR coefficients are kept, so the grain keeps its
size. A chroma plane whose table has no grain starts at a tenth of the luma strength (`seedChroma`). Results are kept
per scene in `final/calib-NNNN.json`, keyed by the chunk's marker and the table.

**How it was found** (HA2, one clip first: s49, a foggy sky; then s269, a face, and s116, a pool; whole scene,
every frame, Y / Cb / Cr kept):

| Step | s49 | Change that followed |
|---|---|---|
| Tuned strength x0.81, no calibration | 78 / 81 / 111% | calibrate on the chunk |
| 1. one 2 s stretch at 4 fps, chroma measured doubled to luma size | Y 89%, Cb 40%, Cr 51% | measure chroma at its own size |
| 2. chroma at its own size, flat blocks | 98-109 / 104 / 94-99% | s75 had 90% where measured, 57% elsewhere |
| 3. 8 stretches of 1 s, every 5th frame, luma by band | 95 / 99 / 98% | none: s49 passes by eye |

Every 5th frame: SVT-AV1's frame hierarchy keeps more grain in some frames (s75: 70% and 81% in turn), and 4 frames
a second at 24 fps always took the same kind. With step 3 the other clips measured s269 98 / 97 / 99% and s116
95 / 94 / 97% (before: 84 / 76 / 96% and 59 / 103 / 98%). The luma spectrum (fine / mid / coarse) after calibration
was s49 95 / 91 / 93%, s269 97 / 86 / 96% and s116 96 / 78 / 85%. The coarse grain of dark shots stays a little
short: that is the table's texture, not its strength.

Step 3's film (v14) still looked weaker than the raw to the owner. At the 99th percentile it kept s49 79%, s269 69%
and s116 81%. With luma at the 99th percentile (step 4) these are 101%, 111% and 108%; the 99.9th stays under the
raw, and by eye at 3x the three match the raw. Over the 14 HA2 check spots luma sits at 86-120% (most 97-111%) of
the raw's 99th percentile, chroma at 88-103% except s215 (its table has no chroma grain). The pairs once showed a
colour cast: `final_grained_pairs.py` turned the 8-bit raw and the 10-bit final into RGB by different swscale paths,
which alone puts the raw a level lower in blue and red. Both now go from 10-bit.

`scripts/build-svtav1.sh` builds mainline SVT-AV1 (default v4.3.0) into `~/.local/bin/SvtAv1EncApp` without sudo
(needs git, cmake, nasm, a compiler; `PREFIX`, `VERSION`, `JOBS` change it); `svtav1Check` in the setup checks
reports it. A real run: SvtAv1EncApp took the piped 10-bit y4m (`-i stdin --crf --preset --film-grain 0
--input-depth 10 -b out.ivf`), three chunks at two CRFs joined into one AV1 film of exactly the source's frames.

## Tuning run (#121)

`RunTuning` (`internal/profile/tuningrun.go`) takes the film through phases 1 to 4 and the report in one call, with the
heavy steps as `TuneDeps` (the real ones come from `NewTuneDeps`; tests use fakes):

1. scenes and groups (`PassScenes`);
2. denoise search on each group's leader, then the members checked; a member that fails leaves the group and is tuned
   alone (a note says so); the denoised clips are written to `denoised/`;
3. CRF sweep per group on the first `SweepClips` (3) denoised clips;
4. grain per group leader, members checked (a failed member gets its own strength); `ParallelWithEncoder` runs this
   at the same time as step 3 (same result, tested under the race detector);
5. grain strengths smoothed across cuts, tables joined into the film's table;
6. three presets planned; the preset is `TuneSettings.Preset` ("quality", "balanced", "saver") or, for "" or "ask",
   `Deps.Ask`; asking with nobody to ask is an error, never a silent pick;
7. `tuning.json` in the work folder and the PDF report in `ReportDir`.

`RunFinal` then encodes the chosen preset: chunks with the scene filters piped into SvtAv1EncApp, joined, the film
grain written in, and `EndToEndCheck` on chosen stretches.

### The tuned pipeline in the app (#128)

Every film is queued as `QueueItem.Tuned` (`useTuned`, `internal/app/tuned.go`: true unless `no_local_encode`).
Extras use their disc type's HandBrake preset. A missing tool (`tunedMissing`: SvtAv1EncApp, ffmpeg, grav1synth, Python
with OpenCV/numpy) fails the encode with `the tuned encode needs <tools>`. Tuned items are never handed to a remote
worker (`Queue.claim`). Items an earlier version queued for the selector (no preset, not tuned) are retargeted at start
(`Queue.Retarget`). This machine's worker runs `App.encodeTuned` through `Worker.Tuned`:
`RunTuning` into `<tune_dir>/<item id>/` (default `~/.local/share/mkvauto/tune`; scene clips and denoised clips take
tens of GB per film), then `RunFinal` into the hidden partial file, renamed over the film's encode when done; the work
folder is then removed. `tuning.json` survives a restart, which skips tuning and goes on with the chunks that are not
done. Inside tuning every finished unit is kept (#130): the scene pass, each group's denoise search
(`denoise-search/group-N.json`), the denoised clips, each group's sweep and grain result
(`ckpt-<stamp>/`); a restart or `mkvauto tune` on the same folder skips them and redoes only the unit that was
running (SIGINT/SIGTERM drop it cleanly). The stamp (`TuneDeps.Stamp`, `tuneStamp`) covers the settings, the algorithm
version (`tuneStampVersion`) and the denoise choices, so a changed setting redoes the units instead of mixing
results; chunk markers hold the CRF, filter and frames of the chunk. `mkvauto tune -jobs N` (default cores/6) runs
groups or scenes side by side in every phase. Stop and Delete cancel it (`ErrKilled`); Pause does nothing to it. The PDF report lands in the movie's folder.

`handbrake.tune_preset`: `balanced` (default), `quality`, `saver`, or `ask`: after tuning the page asks
(`tune:preset`, `SubmitTunePreset`, the usual countdown; no answer takes balanced). `handbrake.tune_parallel`
tunes grain beside the encoder sweeps.

The CRF sweep is two rounds (`SweepRunner.AdaptiveSweep`): eight coarse CRFs (18 to 46 by 4), then single steps
around the CRF each preset picked, so no preset sits on the last point.
