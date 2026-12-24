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
  detail 3, VMAF mean, 1% low and CAMBI 2, XPSNR and softness 1). A broken floor lowers the CRF a step at a time,
  never below the lowest CRF swept (18): nothing is measured there. A floor that CRF 18 misses, or that the
  fitted line misses all the way down to it, is left out for the group (#139).
- **Clamp** (`ClampSteps`): neighbouring scenes differ by at most `MaxStep` CRF; only ever lowers a CRF.
- **Plan** (`PlanPresets`): size and encoder time of the whole film per preset from the sweeps; a warning (not a
  limit) when the time is over `Ideal` (default 6 h).
- **Screening** (`SweepRunner.Screen`): each value of each parameter against the default at one CRF; ranked by
  `Gain`, the size saved plus the quality change valued at the default's own curve.
- **Encoder settings** (`DefaultEncoderExtra`, saved in `tuning.json` as `encoder`, used by the sweeps and the final encode): tune 0, enable-tf 2, enable-qm 1 with qm-min 4, found by screening each SVT-AV1 setting on the Home Alone 2 subset and comparing configs at matched quality (`scripts/denoise-bench/config_compare.py`): about 8% fewer bytes for the same scores, no visible difference at equal size. Preset 8 default; presets 6 and 10 are a time/size choice (6: about 12% smaller at 1.4x the time).
- PROVISIONAL, all to be set by the testing step (#123): the floors, the slope factors, `MaxStep`, the weights.

## Grain (phases 2 and 4, #123)

The owner's rule: grain to add = the raw's grain minus what the finished encode still has, in size and strength
(`internal/profile/grainmissing.go`), set a little under the raw (below).

- **Record** (`RecordGrain`, end of phase 2): each scene is read in up to 6 pieces of 2 s spread over it
  (`grainPieces`), raw and denoised. Flat blocks of 32 pixels are picked on the denoised frames, up to 6000 per plane.
  Blocks whose pattern in the raw shows again 5 frames later, up to 8 pixels away, are left out (`dropRepeating`):
  that is fine detail the denoiser took for grain. Counted as grain it came back as colour specks (HA2 s388: Cb noise
  4 times the raw's from frame to frame at middle brightness, 1.3 times without those blocks).
  There the raw's grain is measured: its autocovariance up to 3 pixels away (the size) and its variance per brightness
  bin (the strength). Saved as `grain-record-NNNN.json` in the group's `ckpt-<stamp>/`.
- **Missing** (`MissingGrain`, phase 4, after the presets are planned): the same pieces are encoded with the scene's
  denoise at its CRF in the **balanced** plan, whichever preset the film gets, and measured in the same blocks. Raw
  less encode gives the missing autocovariance and variance. Yule-Walker turns the first into the table's AR
  coefficients (`fitTexture`), the second into its strengths by brightness. The table is written into the sample,
  measured and corrected, 4 rounds; each plane keeps its best round, or no grain when no round is nearer to the raw.
  Saved as `grain-scene-NNNN.json` with its CRF; another CRF or `grainFitVersion` does it again. The record has its
  own `grainRecordVersion`, so a new strength fits again without measuring the raw again.
- The film gets 84% of the raw's strength (`grainShare`), set by the owner's eye on HA2 in motion: all of it was a little
  too strong, though every size band and the frame differences measured like the raw; 85% with finer grain was slightly
  too soft; 92% at the raw's own size still a little too strong over the whole film (#135). The owner found 84% slightly light in some clips,
  perfect in others, and approved it.
- Colour grain is no coarser than what is missing (`grainCov.area`). AV1 cuts all of a frame's grain from one
  small sample, so very coarse colour grain changes the whole frame's tint from frame to frame (HA2 s49: Cb jumped
  1.31 per frame, the raw 0.69; 0.67 with the limit). Means and stills do not show it: compare frame to frame.
- Compare clips of the same bit depth. A player that turns 10-bit colour into RGB with the 8-bit constants (ommata does)
  shows every 10-bit film about 1.5 levels darker in red and blue than the 8-bit disc: a slight green cast on skin and
  sky that no measurement of the files finds. Make the raw's clip 10-bit too (lossless HEVC Main 10).
- `JoinGrainTables` joins the scenes' tables into the film's. A scene without grain is an entry of strength 0, never
  apply_grain 0 (#132).
- `mkvauto tune -stage grain SRC DIR` redoes only this for a finished `tuning.json` (`RetuneGrain`).

**Why not the earlier way.** The table was fitted to raw minus *denoised*, but the denoise and the encode both leave
the coarse part of the grain in the picture, so the coarse grain was there twice: too large. Its strength was then
raised until luma matched the raw's 99th percentile: too strong (125% of the raw's grain on HA2 s269). The owner saw
both in playback; still frames had not shown it.

**Measured** on HA2 (at 92%), with the tables put into the film's own chunks, over frames that are not the fitted ones (share
of the raw's grain, Y / Cb / Cr): s269 89 / 107 / 115%, s49 104 / 106 / 115%, s116 102 / 105 / 104%, s224
92 / 81 / 92%. s269's luma by size, large to fine: 97 / 93 / 88 / 84 / 85% (the earlier table: 155 / 118 / 107 / 129 /
173%). s224's large grain is over (131%) because the encode already has it there; a table can only add. One stretch of
4 s per scene was not enough: s269 had 86% of its luma grain ten seconds from it. About 28 s per scene with 4 at once
on 8 CPU cores without a GPU.

**Not matched:** the raw's grain is slightly alike from frame to frame (correlation 0.07 to 0.18), AV1's is new in each
frame, so it can look a little livelier at the same strength.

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

## Encoder build

`scripts/build-svtav1.sh` builds mainline SVT-AV1 (default v4.3.0) into `~/.local/bin/SvtAv1EncApp` without sudo
(needs git, cmake, nasm, a compiler; `PREFIX`, `VERSION`, `JOBS` change it); `svtav1Check` in the setup checks
reports it. A real run: SvtAv1EncApp took the piped 10-bit y4m (`-i stdin --crf --preset --film-grain 0
--input-depth 10 -b out.ivf`), three chunks at two CRFs joined into one AV1 film of exactly the source's frames.

## Tuning run (#121)

`RunTuning` (`internal/profile/tuningrun.go`) takes the film through phases 1 to 4 and the report in one call, with the
heavy steps as `TuneDeps` (the real ones come from `NewTuneDeps`; tests use fakes):

1. scenes and groups (`PassScenes`);
2. denoise search on each group's leader, then the members checked; a member that fails leaves the group and is tuned
   alone (a note says so); the denoised clips are written to `denoised/`, each scene's grain is recorded;
3. CRF sweep per group on the first `SweepClips` (3) denoised clips. Steps 2 and 3 go group by group (`denoiseGroup`,
   `tunedGroup.finish`): a job takes a group from its search to its sweep, so with several jobs one group's denoise on
   the GPU overlaps with another's sweep on the CPU (#131). The result does not depend on which group finishes first;
4. three presets planned; the preset is `TuneSettings.Preset` ("quality", "balanced", "saver") or, for "" or "ask",
   `Deps.Ask`; asking with nobody to ask is an error, never a silent pick;
5. the grain each scene's encode lacks, tables joined into the film's table;
6. `tuning.json` in the work folder and the PDF report in `ReportDir`.

`RunFinal` then encodes the chosen preset: chunks with the scene filters piped into SvtAv1EncApp, joined, the film
grain written in, and `EndToEndCheck` on chosen stretches.

### Checking a changed tuner against an approved film (#138)

`internal/profile/testdata/reference-ha2/` records the approved Home Alone 2 result, and `reference_test.go` checks that a changed
tuner still picks the same. Two parts run with every `go test`: the presets' CRFs from the saved sweeps and the film's grain table.
Two need files that are not in the repo, and no film: the scene cuts and groups from saved scene features (seconds), and the denoise,
sweeps, grain and encode of 22 scenes from their lossless clips (about an hour). Run all four before merging a change to how the
tuner chooses; the folder's README says how.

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
(`denoise-search/group-N.json`), the denoised clips, each group's sweep, each scene's grain record and
grain (`ckpt-<stamp>/`); a restart or `mkvauto tune` on the same folder skips them and redoes only the unit that was
running (SIGINT/SIGTERM drop it cleanly). The stamp (`TuneDeps.Stamp`, `tuneStamp`) covers the settings, the algorithm
version (`tuneStampVersion`) and the denoise choices, so a changed setting redoes the units instead of mixing
results; chunk markers hold the CRF, filter and frames of the chunk. `mkvauto tune -jobs N` (default cores/6) runs
groups, then the grain pass's scenes, side by side. Stop and Delete cancel it (`ErrKilled`); Pause does nothing to it. The PDF report lands in the movie's folder.

`handbrake.tune_preset`: `balanced` (default), `quality`, `saver`, or `ask`: after tuning the page asks
(`tune:preset`, `SubmitTunePreset`, the usual countdown; no answer takes balanced).

The CRF sweep is five CRFs per group (`SweepCRFs`, `SweepRunner.CurveSweep`): replayed on 285 full sweeps of 13 to 15
points, the balanced CRF stays within one step in 280 and two in the rest (#131). ColorVideoVDP is scored at three of them,
and without a GPU not at all, unless `MKVAUTO_CVVDP_FRAMES` is set: it takes most of the time there and hardly moves the
balanced and saver plans (the quality plan gets less exact).
