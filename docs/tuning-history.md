# Encoder tuning history

> Since #129 the selector, `MatchDetail`, the knowledge ledger and `mkvauto clips`/`analyze` named in older entries
> are removed; their code is in git history (before commit 0696027).

Append-only: each tuning experiment is one dated entry (what changed, why, the
numbers before and after, the frames looked at, the verdict, the ledger
findings it added, the issue and the commit). Never rewrite an old entry; a
later experiment that contradicts one says so in its own entry. A new entry of
`internal/profile/knowledge.json` or a rewrite of the baseline
(`internal/profile/testdata/baseline.json`) comes with an entry here that names
its id (`TestEveryFindingHasAnEntryInTheHistory`).

The ledger and the loop that reads it: `docs/profile.md` (Encoder tuning loop).

## 2026-12-11: two steps, detail then grain (#75)

Changed: MatchDetail picks the CRF on the busiest places with no grain
handling, then MatchGrain tunes the grain at that CRF. Before, quality and grain
were fitted together and a change to one moved the other.
Measured: Taken loses 1.3% of the detail at CRF 26, Robin Hood 2.5% (2.0% at
CRF 12 for 2.7 times the size), so neither changed CRF.
Verdict: kept. Ledger: `robin-hood-crf-below-12`. Issue #75.

## 2026-12-12: Robin Hood, CRF 24 with the encoder's grain (#96)

The encode of this day is the example of a bad one: detail 0.82 at its worst
section, fine grain 25% under the raw's on average, 48% of the raw. Judged by eye
as soft in places. Ledger: `robin-hood-crf24-encoder-grain` (about this film;
the floors of the loop judge other heavy-grain films). Issue #96.

## 2026-12-18: x265 on three films (#69)

Changed: nothing in the selector; measured HEVC Main10 against the same
scenes: CRF per category (animation 26, live action 18, heavy grain 16),
`tune=grain` costs 3 to 6% more for no VMAF, preset slower 1 to 3% smaller for 4
times the time. Table and frames: `docs/encode-tuning-report.md`.
Verdict: three x265 presets as choices only; AV1 stays the library's.
Ledger: `x265-tune-grain`, `x265-preset-slower`, `x265-for-grainy-live-action`.
Issue #69.

## 2026-12-18: Charlie Brown, how far the CRF can rise (#96, #105)

Measured on two 20 s scenes of A Charlie Brown Christmas (1965), SVT-AV1 preset
6 with the film's grain denoise: CRF 23, 27 and 31 gave 87, 61 and 42 MB per
minute and VMAF 95.9, 94.9, 93.7 (scene at 330 s); 76, 52, 36 MB per minute and
VMAF 98.0, 97.4, 96.7 (scene at 996 s). The selector chose CRF 23 and the encode
came out at 55% of the raw although the detail check lost 0%: the CRF search only
ever went down. Verdict: the CRF search must be able to go up (#105).
Ledger: `svt-av1-crf23-31-animation` (good, animation).
Issue #96, #105.

## 2026-12-18: per-chunk CRF, av1an (#116, desk research, no encodes)

Question: split the film into chunks of 30 to 90 s at scene changes and give each
chunk its own CRF aimed at the same target, instead of one CRF for the film.
Nothing was encoded for this entry: the machine is at its load cap, so it is
reasoning from how the tools work, and the test below is what would settle it.

Finding scenes: the chunks need not be exact scenes. `internal/profile/scenes.go`
already finds scene cuts for the clip selector; ffmpeg `select='gt(scene,x)'` and
av1an's own detector (PySceneDetect or av-scenechange; their cuts differ) are the
alternatives. Cut at the strongest cut nearest each 30 to 90 s mark.

What per-chunk CRF buys: SVT-AV1 already spends bits unevenly inside one encode:
adaptive quantization and variance boost lower the quantizer in flat, dark and
low-contrast areas and raise it in busy ones, and the rate model is CRF (capped
quality), so an easy scene already comes out small. A per-chunk CRF adds a second
layer on top. It helps where the floors, not the encoder's own model, decide:
chunks whose VMAF 1% low or banding floor needs a lower CRF than the film's mean,
and long easy stretches the one-CRF search kept low only because a short hard
stretch needed it. Expected gain: a few percent of size at equal floors on films
with a wide spread of difficulty (the #109 sampling already measures that spread:
easy, typical, hard thirds); about nothing on even films and on animation, where
the spread is small. These are estimates, not measurements.

Costs and interactions:
- Chunk joins: every chunk starts on a keyframe. SVT-AV1 already inserts keyframes
  at scene changes, so cuts at scene changes cost nothing extra; cuts forced inside
  a scene cost one extra intra frame and a visible quality step if CRFs differ much.
  Limit the CRF difference between neighbouring chunks (about 3) to keep steps
  invisible.
- Film grain: the grain table (grav1synth, `internal/tools`) is per frame range and
  already carries a scale per scene, so chunks can use the film's one table by
  timestamp; the table's times must be shifted to each chunk's start and the chunks
  must be encoded without a table and joined, or with `--fgs-table` per chunk. Either
  way the table has to be cut per chunk: this is the part with real work and risk.
- Time: per-chunk tuning means trial encodes per chunk. With the #115 budget (hard
  cap 6 h, target 4 h) there is room only if trials stay at 2 or 3 per chunk and
  use the warm start (#114) and the parallel runner seam (#115). Chunks can encode in
  parallel on one machine or on workers, which is the main practical benefit of
  av1an: lower wall time, not size.
- av1an itself: it brings chunking, joining, a per-scene target quality (VMAF in
  a 85 to 97 range; per frame for SVT-AV1 only) and worker parallelism. Its target
  quality uses VMAF alone, not our floors (1% low, detail, CAMBI, softness) or the
  ledger, and not the grain table. Using it would hand the decision to a model
  that lacks our floors; copying only its chunk and join approach (ffmpeg concat of
  keyframe-aligned chunks) is much less code than the dependency.

Verdict: NO-GO for now on per-chunk CRF as a size feature; GO for a measurement
first. The one CRF per film already follows SVT-AV1's own variance handling, the
floors are judged on difficulty-weighted places (#109), and the grain table makes
chunking the riskiest part. Test that would change the verdict (about 1 h of CPU,
with the saved clips, each 10 sections of 15 s treated as a chunk): per film,
find the CRF per section that just meets the film's floors (the #105 loop on one
section), encode once with each section's CRF and once with the film CRF, compare
size and floors. If the per-section CRFs save at least 5% at equal floors on live
action, build chunking with our own scene cuts and the existing loop, without av1an;
otherwise stay with one CRF. Owner decision on #95.
Issue #116.

## 2026-12-19: selector floors against ab-av1, five test clips (#108, #105, #110)

Run: `scripts/encode-tuning/shire-run.sh` on the five test clips (SVT-AV1, 10-bit,
cores 0-7). ab-av1 `crf-search` aims at VMAF 96 on the mean (its default
sample encodes); `mkvauto clips curve` is the selector's own trial score at a run of
CRFs, whose last CRF with every floor met (score at most 1) is the one the loop would
keep. Saving is against the clip. Full tables: `~/mkvauto-tuning-results/` (kept).

| film | ab-av1 CRF (VMAF 96) | ab-av1 predicted size | selector: last CRF within the floors | binding floor there | saving |
|---|---|---|---|---|---|
| Charlie Brown (animation, heavy grain) | 30 | 11% | 27 (31 fails) | VMAF mean | 38% |
| Home Alone 2 (live action, grain) | none found (16.5 still 95.9) | 102% at 16.5 | 27 | VMAF mean | 3% |
| Robin Hood (live action, grain) | 13.25 | 56% | 25 | VMAF 1% low | 53% |
| Taken (live action, dark, grain) | 15.75 | 55% | 29 | VMAF mean | 35% |
| The Grinch (animation, light grain) | 36.25 | 3% | none: detail loss 4.8% already at CRF 20 | detail loss | n/a |

Reading: for live action the selector keeps a CRF 10 to 14 higher than ab-av1's
VMAF-96 point, because ab-av1 judges the grain-stripped encode against the grainy
source and so pays for grain the viewer does not need; the selector's detail check
discounts that. On animation they agree on direction (a high CRF) but the Grinch clip
fails the detail floor at every CRF tried, so the floor, not the CRF, is wrong for it
(open: the clip's flat CG may make the detail measure read noise; needs a look at the
frames and a verdict from the owner via #111). Home Alone 2 is the opposite: the saving
at the floor is only 3% because the clip is mostly grain at its source bitrate, and
ab-av1 cannot reach VMAF 96 either, so a saving goal below 10% should stop the search
early, not search further (#105). XPSNR (column `xpsnr` in the curve) falls 0.5 to 0.6 dB
per 2 CRF on Robin Hood and tracks VMAF mean; it is reported, not yet a floor (#110).
Not done: the encode time of each tool and the Robin Hood soft-versus-clean frame
comparison with XPSNR (needs the owner's verdicts, #111).
Issue #108, #105, #110.

## 2026-12-19: first baseline, five test clips (#107, #109, #114)

Changed: nothing in the selector; `internal/profile/testdata/baseline.json` and
`internal/profile/warmstart.json` written by `clips tune --update` (difficulty
sampling #109, XPSNR #110, time budget #115). Binary built from the checkout, preset 4
final encodes, cores 0-7, nice 19; 681 to 1387 s per clip.

| film | CRF (rules start) | trials | encode vs clip | VMAF mean / 1% low | detail avg |
|---|---|---|---|---|---|
| Charlie Brown | 27 (23) | 3 | 52% | 96.2 / 91.9 | 0.983 |
| Home Alone 2 | 28 (23) | 3 | 80% | 95.8 / 86.5 | 0.984 |
| Robin Hood | 23 (23) | 1 | 50% | 98.3 / 89.8 | 0.992 |
| Taken | 29 (21) | 5 | 41% | 96.1 / 89.9 | 0.979 |
| The Grinch | 22 (24) | 2 | 9% | 92.2 / 79.8 | 0.995 |

Findings:
- The clips' time stamps start a frame late and jump at every join, so the first run's
  final report paired neighbouring frames (VMAF 30 to 66 on a clean encode). `clips tune`
  now encodes and measures an evenly stamped FFV1 copy of the clip. Trial scores were never
  affected (they compare clips with clips).
- The Grinch ends below the VMAF mean floor (92.2 against 96) and the 1% low floor: the
  detail loss floor binds at every CRF (see the 2026-12-19 ab-av1 entry), so the loop stops
  at its lowest bound. The baseline records this as it is; the floor or the measure needs
  review for this film (verdicts, #111).
- Robin Hood took 1 trial and Taken 5: the rules' start is near the answer for the first and
  far (8 CRF) for the second; this is what the warm start (#114) is for.
- Warm start: with 3 live action and 2 animation films the table has fewer than 3 films of a
  kind once one is left out, so `clips warm` shows every film cold and the error equal (3.8
  CRF mean for the rules' start). The prediction starts working with 4 or more films of a kind;
  until then nothing changes. Trials against a cold start cannot be measured yet.
Issue #107, #109, #114.

## 2026-12-20 Scene pass: first measurements (#123, #124)

Prototype (Python and ffmpeg, kept outside the repo: it has machine paths): one low-resolution
pass over the film; ffmpeg decodes with `-skip_loop_filter all -threads 4`, `fps=8`, scale to
128x72 gray, and per sampled frame a row of numbers is computed: 16-bin brightness histogram,
dark/mid/bright share, edge density, flat share, motion (mean difference to the previous
sample), contrast, mean.

- **Time:** Home Alone 2 (2 h, 1080p H.264, 22 GB raw): 328 s wall, 22x real time, cores 0-7 at
  nice 19, idle I/O, while the app ripped two discs to the same disk. About 5.5 min for the
  deferred "time of the scene pass on a 2 h film" item. The five 150 s test clips run at 7x
  (Charlie Brown, Robin Hood: noisy 1080p) to 17x.
- **Cut detector tried:** histogram distance between consecutive samples above an absolute
  limit and above 3x the local median (8 samples each side). Cuts found on Home Alone 2:
  0.15 -> 1481, 0.2 -> 1139, 0.3 -> 562, 0.4 -> 252 (mean shot 4.9, 6.3, 12.8, 28.5 s). A
  comedy at about 6 s per shot suggests 0.15 to 0.2; 0.3 and above misses real cuts.
- **By eye:** 8 random cuts at 0.2, the frame before and after each, side by side: all 8 are
  real cuts (different room, angle or subject). Precision is good at 0.2; recall (dissolves,
  fades, cuts between similar frames) is not measured yet.
- **The test clips cannot score a detector:** they are 10 sections of about 15.6 s joined, and the
  manifest keeps no section offsets, so the joins are not known. Home Alone 2's full raw is the
  test film; the two new Blu-rays follow.
- Not done: fades and slow changes (the running-average merge), the fingerprint cost per shot,
  clustering for groups, the merge threshold and grouping tolerance. They need the shots first.
Issue #123, #124.

## 2026-12-20 Scene pass: merge and grouping on Home Alone 2 (#123, #124)

Shots (1140 cuts at limit 0.2) are merged into scenes by comparing each new shot with the scene's
running average fingerprint (16-bin histogram, dark/mid/bright share, edge density, flat share,
motion, contrast; distance = half the histogram L1 plus half the mean difference of the other
numbers). Groups: greedy leader clustering of the scenes of at least 4 s.

| merge limit | scenes | scenes of 4 s or more (share of film) | groups at 0.10 / 0.15 / 0.20 |
|---|---|---|---|
| 0.05 | 1137 | 480 (83%) | 452 (at 0.04) / - / - |
| 0.15 | 1046 | 436 (84%) | 226 / 125 / 70 |
| 0.20 | 963 | 395 (85%) | 212 / 121 / 70 |
| 0.25 | 781 | 329 (88%) | 185 / 109 / 64 |
| 0.30 | 540 | 256 (93%) | 150 / 98 / 54 |
| 0.40 | 248 | 138 (98%) | 91 / 62 / 41 |

- Adjacent shots differ by 0.2 to 0.4 on this scale, so limits under 0.15 merge almost nothing;
  the count falls fast from 0.25 to 0.4 (dialogue cut back and forth merges into one scene).
- Leaning granular (owner): start at merge 0.25 and grouping tolerance 0.15: 781 scenes, 329 of at
  least 4 s covering 88% of the film, 109 groups for about 3 h of 4 s clips to tune. The shorter
  scenes join the closest group (no clips of their own).
- By eye, 18 frames from 3 groups at 0.15 (largest groups of 28, 22 and 11 scenes): the dark night
  group and the bright daylight group look alike inside the group; the 28-scene group (bright interiors)
  is mixed in colour and content, as intended (the fingerprint has no colour or content), but holds
  more variety than the others, so the tolerance may need to go lower.
- Not settled: fades (gradual change under the limit are merged or missed), the check that every member
  passes at the group's settings (belongs to phases 2 and 3), and the thresholds on the other four films.
Issue #123, #124.

## 2026-12-20 Denoise candidates at a fixed CRF (#119, #123)

Test: 4 lossless cuts of 2 s from each test clip (8 s, 192 frames, even time stamps), 11 denoisers
and none, each encoded with SVT-AV1 (ffmpeg libsvtav1, CRF 28, preset 8, 10-bit, no film grain).
Table: encoded size against the undenoised encode, and the project's detail loss (`clips detail`,
grain smoothed) of the denoised cut against its source. Run on gandalf (nice 10); stills in
`~/mkvauto-dev/archive/stills-denoise/<film>/` on shire (outdated), raw rows in `~/mkvauto-dev/bench/results/denoise-results.tsv`.

| film (none = MB) | hqdn3d 2:1.5:3:3 | hqdn3d 4:3:6:6 | hqdn3d 8:6:10:10 | atadenoise s9 | vaguedenoiser 3 | vaguedenoiser 6 | fftdnoiz 4 | fftdnoiz 8 | nlmeans s2 | nlmeans s4 |
|---|---|---|---|---|---|---|---|---|---|---|
| Charlie Brown (8.2) | 77%/.000 | 51%/.001 | 36%/.004 | 79%/.000 | 74%/.000 | 55%/.001 | 55%/.001 | 45%/.001 | 41%/.001 | 30%/.002 |
| Home Alone 2 (8.9) | 86%/.001 | 65%/.005 | 44%/.023 | 89%/.001 | 75%/.001 | 54%/.005 | 54%/.003 | 40%/.006 | 40%/.004 | 25%/.015 |
| Robin Hood (2.4) | 77%/.007 | 64%/.038 | 52%/.144 | 82%/.006 | 68%/.005 | 54%/.017 | 56%/.012 | 51%/.021 | 50%/.016 | 42%/.042 |
| Taken (3.7) | 88%/.002 | 66%/.009 | 40%/.042 | 93%/.001 | 65%/.002 | 37%/.005 | 34%/.004 | 28%/.008 | 38%/.004 | 23%/.013 |
| The Grinch (2.3) | 97%/.001 | 94%/.004 | 90%/.014 | 99%/.000 | 91%/.001 | 87%/.002 | 84%/.001 | 81%/.003 | 86%/.001 | 75%/.005 |

(Each cell: size against none / detail loss. Atadenoise at its strong setting and the two strength
steps of the other filters are in the raw file.)

- **Grain is what drives the size on the grainy films.** At the same CRF a mild multi-frame denoise
  (fftdnoiz 4, nlmeans 2) makes Home Alone 2 54% / 40% of the size, Taken 34% / 38%, Charlie Brown
  55% / 41%; the clean CGI Grinch saves only 14% to 16%. This is the cause of the 3% saving on Home
  Alone 2 found by the old loop: it scored trials on the grainy clips.
- **By eye** (1:1 crops, source / hqdn3d 4:3:6:6 / fftdnoiz 4 / nlmeans 2): on Home Alone 2 and Taken the
  source shows grain on skin and walls; hqdn3d leaves part of it; fftdnoiz and nlmeans clear it and keep
  the eye, eyelash, teeth, earring and edge detail; nlmeans looks slightly waxy on skin. No ghosting
  seen in these single stills (motion is not judged by stills).
- **The old detail measure cannot grade denoise.** It stays under 0.01 for all the mild and medium
  settings, though by eye hqdn3d 8:6:10:10 and nlmeans 4 are visibly stronger; only Robin Hood (a soft,
  dark film) shows a clear rise (hqdn3d 8:6:10:10: .144). The flow-aligned reference and ColorVideoVDP
  (decided on #121) are needed, as planned.
- Speed was not timed in this run (six jobs ran side by side). nlmeans and fftdnoiz are expected to be the
  slow ones; the half-film-length speed limit needs a timing on a whole film before either is chosen.
- Not done: bm3d, SVT-AV1 and grav1synth denoise, AI denoisers, the strength scale (share of noise
  removed), optical flow, ColorVideoVDP. Nothing is chosen from this table.
Issue #119, #123.

## 2026-12-20 Scene pass: fades and dissolves on Home Alone 2 (#123, #124)

Question: does the scene pass need its own rule for fades and dissolves, beyond the histogram cut
detector? Data: the 8 fps fingerprint of the whole film (2 h), checked by eye on the raw (stills at
three points around each candidate).

- **Black-level rule (mean brightness under 20 for 2 samples or more) is wrong.** 302 runs, 203 of
  them 3 s or shorter. Six random short runs by eye: all dark moments inside a scene, none a fade
  between scenes. A stricter level (under 4) gives 16 runs, 9 of them 3 s or shorter; six by eye: dark
  beats inside a scene or a cut through a dark frame, plus the end credits. No real fade to black among
  them.
- **Dissolve rule (histogram distance over 0.75 s above 0.35 with no single step a cut)** gives 77
  candidates. Six by eye: one real dissolve (radar to plane), five fast camera moves or pans inside a
  scene. Precision about 1 in 6 on this sample; recall not measured.
- **Settled:** no fade or dissolve rule goes into the default scene pass. The cut detector plus the
  running-average merge already find the boundaries that matter, and a rule that fires on dark scenes
  and pans would split scenes that belong together. A dissolve rule would need the motion feature to
  exclude camera moves; it is not worth building until a film shows scenes the merge cannot separate.
- **Not settled:** recall of the cut detector for real dissolves (no ground truth). Test clips of the
  other four films have the same counts pattern (cuts 20 to 49 per 2.6 min; black runs and dissolve
  candidates are few) but were not checked by eye. Two new Blu-rays are not yet filed.
Issue #123, #124.

## 2026-12-20 Flow-aligned noise and detail measure on the denoise variants (#123)

Method (prototype, not in the repo yet): Home Alone 2 and Taken, two 2 s lossless cuts each (24 fps,
1080p, taken at 20 s and 70 s of the test clips), ten denoise variants per cut (hqdn3d 2:1.5:3:3,
4:3:6:6, 8:6:10:10; fftdnoiz sigma 2, 4, 8; nlmeans s 1, 2, 4; atadenoise default). Optical flow
(OpenCV DIS, medium) between neighbouring frames comes from the source only, so every variant is aligned
the same way. Pixels kept: forward-backward flow error under 1 px and flow under 16 px (fast motion
dropped). Fine-detail band = frame minus a Gaussian of sigma 1. **Noise** = what two aligned frames do
not share, mean((A-B)^2)/2. **Consistent detail** = what they do share, mean(A*B) (uncorrelated noise
cancels). Reported: noise removed = 1 - noise(variant)/noise(source); detail kept =
detail(variant)/detail(source).

| variant | HA2 20 s | HA2 70 s | Taken 20 s | Taken 70 s |
|---|---|---|---|---|
| hqdn3d 2:1.5:3:3 | .10 / .99 | .11 / .99 | .24 / .97 | .05 / .97 |
| hqdn3d 4:3:6:6 | .36 / .94 | .36 / .97 | .49 / .94 | .23 / .89 |
| hqdn3d 8:6:10:10 | .71 / .83 | .64 / .89 | .66 / .90 | .58 / .78 |
| fftdnoiz 2 | .50 / .86 | .50 / .89 | .73 / .86 | .46 / .83 |
| fftdnoiz 4 | .65 / .78 | .63 / .84 | .76 / .82 | .67 / .74 |
| fftdnoiz 8 | .78 / .68 | .74 / .78 | .76 / .77 | .85 / .63 |
| nlmeans 1 | .00 / 1.00 | .02 / 1.00 | .47 / .96 | .02 / .98 |
| nlmeans 2 | .48 / .86 | .40 / .95 | .77 / .91 | .12 / .95 |
| nlmeans 4 | .96 / .70 | .82 / .82 | .86 / .83 | .91 / .73 |
| atadenoise | .02 / 1.00 | .03 / 1.00 | .08 / .98 | .02 / .97 |

(noise removed / detail kept; share of pixels kept by the flow mask: 0.52 on Home Alone 2, 0.84 and
0.45 on the two Taken cuts.)

- **The measure grades denoise.** Inside each family noise removed rises and detail kept falls with the
  setting, in all four cuts; the old detail measure stayed under 0.01 on the same files. Strength steps
  are visible as numbers (hqdn3d 4:3:6:6 about a third of the noise, nlmeans 4 about nine tenths).
- **Settings do not line up across families.** nlmeans s=1 removes none, s=2 about half, s=4 most
  of it; the jump is steep. Per-denoiser strength maps (the 0 to 100 scale) are needed, as planned.
- **Not settled:** (a) agreement with ColorVideoVDP (the second criterion): torch and cvvdp 0.5.8 are
  installed on gandalf and a 2 s 1080p pair takes about 4 s, but gandalf was ordered free for the owner,
  so the check waits. (b) Size at CRF 28 does not follow noise removed alone: on Home Alone 2 nlmeans 2
  gave the smaller encode (40% of none) but removed less noise than fftdnoiz 4 (54%); spatial smoothing
  of fine texture also shrinks the file. Noise removed is a visibility criterion, not a size predictor.
  (c) A cut with a low mask share (0.45 to 0.52) is graded on the pixels that stay in the mask only.
Issue #123.

## 2026-12-20 Phase 2 denoise search on one real clip (#125)

Code: `internal/profile/denoise.go` (candidates hqdn3d, fftdnoiz, nlmeans with strength maps; rough pass in
10% steps of noise removed until the criterion fails, then a bisection of the setting; member check;
python flow meter; `PipeChunk`: ffmpeg filter straight into an encoder's stdin). Criterion for now: the
clip keeps at least 85% of its consistent detail, a first guess, not a measured limit; ColorVideoVDP
replaces or confirms it once gandalf is free.

Run: Taken, 2 s cut at 20 s, cores 0-7 at idle priority, no other tuning running:
**nlmeans s=3.29, removes 84% of the noise, keeps 85% of the detail**; 581 s wall for about 21 variants,
because every variant recomputes the clip's optical flow (about 20 s at 1080p). Not judged by eye yet.

- **Noise-free skip cannot use the absolute noise number.** Absolute noise of the source cuts: Grinch
  (clean CGI) 4.27, Charlie Brown 1.68, Home Alone 2 7.69, Taken 0.78, Robin Hood 0.57. The clean
  Grinch reads higher than the grainy Taken: fast motion leaves flow residual (only 32% of its pixels
  pass the mask). So a group is skipped by the search itself: when no candidate removes at least 10% of
  the noise within the criterion, the group is left alone and the reason says so.
- **Open:** flow cached once per clip (speed); the criterion limit; strength maps on more films; AI
  denoisers; whole-film timing (all need gandalf).
Issue #125.

## 2026-12-20 Grain on a lossless AV1 carrier, first real run (#127)

Test: Taken, 2 s cut at 20 s (raw), the same cut denoised by nlmeans 3 (FFV1). Both encoded as 10-bit AV1 with
SVT-AV1 `lossless=1` through ffmpeg libsvtav1 (4 s each at preset 8, files 50 MB and 34 MB), grav1synth `diff` of
the two gave a table (13 s), `grav1synth apply` into the denoised carrier took under 1 s and the result is AV1.
`TuneSceneGrain` (rough 8 strengths, fine 5 steps, brightness shaping): **strength x0.83, loss 0.25, 90% of the
source's grain**, 36 s in all on cores 0-7 at idle priority. Settles: SVT-AV1 lossless together with a grain table
and grav1synth apply works, and the decoder path judges it. Not settled: by-eye check of the restored grain; the
end-to-end check that the final lossy encode does not shift the grain; whether a lossy carrier would give the same
strength (the setting exists, not compared); more films.
Issue #127.

## 2026-12-20 First whole run on a real film excerpt (#128)

Film: a 40 s, 1080p excerpt of the Taken test clip re-encoded with x264 crf 12 (so its file size says nothing
about savings). Mainline SVT-AV1 v4.3.0 `SvtAv1EncApp` built in user space (`scripts/build-svtav1.sh`), flags
checked (`-i stdin --crf --preset --film-grain 0 --input-depth 10 -b out.ivf`). `RunTuning` then `RunFinal` on
shire, cores 0-7 at idle priority: **1148 s wall in all**, 5 scenes in 4 groups, candidates hqdn3d and fftdnoiz
only (nlmeans left out for time), 3 sweep CRFs (24, 32, 40), VMAF scorer only.

- Denoise chosen: hqdn3d 8 (88% of the noise, 87% of the detail kept) for groups 1, 3; fftdnoiz 8 (94%, 86%) for
  group 2, fftdnoiz 5.6 (82%, 85%), hqdn3d 4.5 (68%, 86%). Grain strengths x0.83 to x1.2, loss 0.17 to 0.26;
  scene 3 left group 1 for its own grain strength.
- Presets (CRF per scene): quality 24 to 30, balanced 31 to 34, saver 38 to 40. Saver sits on the sweep's last
  point: three points are too few for a knee; the sweep needs single steps around it (#126).
- Final film (balanced) joined from 5 piped chunks, audio kept, grain table written in. End-to-end against the
  original: at 2 s VMAF mean 78.4, 1% low 70.8, grain 80% of the original's, detail loss 0.056; at 20 s VMAF mean
  73.6, 1% low 66.4, grain 84%, detail loss 0.105. VMAF against a grainy original punishes removed grain by design;
  the sweeps scored against the denoised clips (VMAF 90.7 to 94.9). By eye: not judged.
- Fixed from the run: the report's notes listed "metric left out" once per group and preset (now one line); times
  under a minute show in seconds.
- Not settled: CVVDP, detail, XPSNR, softness scorers in the CRF choice; sweep refinement; nlmeans; a whole film;
  by-eye check; the app's own use of the tuned pipeline and its preset prompt (settings exist, nothing reads them).
Issue #128.

## 2026-12-20 ColorVideoVDP on shire's CPU, agreement with VMAF across CRF (#126)

Torch 2.16 CPU + cvvdp 0.5.8 (`standard_fhd`), cores 0-7 at idle priority. **0.73 s per 1080p frame** (12 frames 8.8 s;
a 24-frame pair 23-24 s), so a 4 s clip pair costs about 70 s: a full film's sweeps (126 groups x 3 clips x 12 CRFs)
would take days on CPU; usable for a few 1 s samples only. Sweeps with cvvdp belong on a GPU machine.

First 24 frames of four 2 s cuts, SVT-AV1 preset 8 at CRF 18 to 48 by 6, against the lossless cut:

| cut | JOD 18 -> 48 | JOD drop | VMAF mean 18 -> 48 | VMAF drop |
|---|---|---|---|---|
| Taken (dark, grainy) | 9.56 -> 9.11 | 0.45 | 95.6 -> 87.5 | 8.2 |
| Grinch (animation) | 9.77 -> 8.98 | 0.79 | 99.8 -> 89.2 | 10.6 |
| Robin Hood (old film) | 9.48 -> 8.76 | 0.72 | 91.7 -> 76.9 | 14.8 |
| Home Alone 2 (bright) | 9.70 -> 7.64 | 2.06 | 99.4 -> 82.6 | 16.8 |

- Both rank the CRFs identically on all four (Spearman 1.0; that is only monotonic, not agreement on where to stop).
- They disagree on how much the steps matter: on Taken CVVDP stays above 9 through CRF 48 while VMAF falls 8 points;
  on Home Alone 2 CVVDP falls 2 JOD (below the provisional floor 8.0 at about CRF 40, where VMAF mean is still 87-91).
  CVVDP therefore binds on bright, clean scenes and hardly at all on dark grainy ones; VMAF binds on both. That is the
  reason to score both with weights, not to pick one.
- The 8.0 floor only ever binds on the Home Alone 2 cut here. Not judged by eye; the floors stay provisional.
- XPSNR was not read (regex on ffmpeg's output matched nothing); not part of this table.

## 2026-12-20 ColorVideoVDP against the flow measure on the denoise variants (#123, #125)

gandalf (GPU), four 2 s cuts (Home Alone 2 at 20 s and 70 s, Taken at 20 s and 70 s), ten variants each, JOD of the
variant against the noisy lossless cut, next to the flow-aligned noise removed / detail kept of the same pair:

- JOD follows detail kept (Spearman 0.87, 0.82, 0.78, 0.92 per cut; 0.81 over the 40 variants) and falls as noise
  removed rises (-0.90, -0.89, -0.75, -0.93): CVVDP judges against the noisy original, so removing noise costs JOD
  by itself. As a "this denoise is too strong" criterion it is blunter than detail kept.
- Every variant with detail kept >= 0.85 has JOD >= 9.04 (25 of 25); of the 15 with detail kept < 0.85, JOD is
  up to 9.81. A JOD floor therefore cannot reproduce the detail rule; at 9.0 it vetoes nothing the detail rule lets
  through. It only bites on the strongest settings (nlmeans 4 on Home Alone 2: 7.62 and 8.23; fftdnoiz 8: 8.82).
- Decision: the denoise criterion stays detail kept >= 0.85 (provisional). CVVDP is kept as a veto in the encoder
  weighting (#126), not the denoise search. No by-eye check done; the 0.85 is unproved.

## 2026-12-20 Strength maps per denoiser, from a dense sweep (#125)

gandalf, the same four 2 s cuts (Home Alone 2 and Taken, 20 s and 70 s), 32 settings each (hqdn3d x 1 to 16 with the
ratios 1:.75:1.5:1.5, fftdnoiz sigma 1 to 16, nlmeans s 1 to 8), flow measure (noise removed / detail kept), medians over
the four cuts; the range over cuts in brackets.

- hqdn3d: 2 0.10/0.98, 4 0.36/0.94, 6 0.57/0.90, 8 0.66/0.85, 12 0.79/0.78, 16 0.85/0.72 (ranges narrow: .05-.24 at 2,
  .61-.73 at 8). The map predicts well.
- fftdnoiz: already 0.37/0.90 at sigma 1 (no mild end, it always removes a third); 2 0.50/0.86, 4 0.66/0.80, 8 0.77/0.72,
  16 0.86/0.63; tops out near 0.86.
- nlmeans: steep and cut dependent: s 1 0.02, 2 0.44 (cuts 0.12 to 0.77), 2.5 0.67 (0.28 to 0.81), 3 0.76/0.86, 4 0.88/0.78,
  8 0.95/0.59. A map from medians is only a first guess for nlmeans: the fine pass has to find the setting.
- Detail kept at the same removed share: hqdn3d 0.85 at 66% removed, nlmeans 0.86 at 76%, fftdnoiz 0.83 at 58%: for
  the same detail budget nlmeans removes the most noise, then hqdn3d, then fftdnoiz (cost: nlmeans is by far the slowest).
- `DefaultDenoisers` maps now hold these medians. Not settled: other film types (animation, old film not in the set),
  the combined hqdn3d ratios (only one ratio set tried), whole-film timing.

## 2026-12-20 Denoise speed on gandalf, for the whole-film limit (#125)

240 frames of a 1080p lossless Home Alone 2 cut (looped) through ffmpeg to null, gandalf (24 cores, GPU idle), nice 10.
The limit is half the film's length: a 2 h film at 24 fps (172,800 frames) must denoise in 1 h or less, i.e. at least
48 fps.

| filter | fps | 2 h film | within the limit |
|---|---|---|---|
| hqdn3d 4 or 8 | 194 to 198 (decoding the lossless cut is part of it) | 15 min | yes |
| fftdnoiz sigma 4 or 8 | 136 | 21 min | yes |
| nlmeans s 2 or 4, p 7, r 15 (default), CPU | 1.5 | 32 h | no |
| nlmeans s 3, p 5, r 9, CPU | 4.3 | 11 h | no |
| nlmeans s 3, p 3, r 7, CPU | 7.7 | 6.2 h | no |
| nlmeans_vulkan s 3, p 7, r 15 (GPU) | 29 | 99 min | no (close) |
| nlmeans_vulkan s 3, p 5 to 7, r 11 | 51 | 56 min | yes |
| nlmeans_vulkan s 3, p 3, r 7 | 97 | 30 min | yes |

- CPU nlmeans cannot denoise a whole film in time at any window size tried: it can only be used where a vetted GPU
  version is missing on scenes that are short (the search runs on 4 s clips, where it takes minutes, #125).
- ffmpeg's `nlmeans_vulkan` runs the same filter 20 to 60 times faster on the GPU and meets the limit at p 5 / r 11 or
  smaller. Its strength is not known to equal the CPU filter's `s`: a strength map for it still has to be measured, and the
  search would need a Vulkan device check (`-init_hw_device vulkan`, `hwupload`, `hwdownload`) and a fallback when there is
  none. Not built yet; the default denoisers are unchanged.

## 2026-12-20 First real sweep with every metric; the knee rule had no knee (#126)

`mkvauto sweep DIR CLIP...` (new): AdaptiveSweep with `FullScore` (VMAF mean and 1% low, CAMBI, XPSNR, detail loss,
softness, ColorVideoVDP on the GPU). gandalf, two denoised cuts as one group (Home Alone 2 20 s fftdnoiz 4, Taken 20 s
hqdn3d 8), SVT-AV1 preset 8, coarse CRFs 18 to 46 by 4 then single steps around the pick (11 points, 6 minutes):

- Every metric falls smoothly with CRF; goodness against ln(size) is close to a straight line (cvvdp gains 0.27 to 0.38
  JOD per unit of ln size, no falling returns). The old rule (knee of goodness against ln size, preset = a factor of the
  slope there) found no bend: per-metric CRFs were the sweep's ends (18 or 46) and the three presets all fell back to
  the vmaf_mean floor (CRF 32 for all).
- Fix: knee and slope in goodness per byte (size scaled linearly 0 to 1 for the knee, slope = d goodness / d ln size
  over size). Then the per-metric CRFs agree: balanced 29.3 to 31.3 on all seven metrics (cvvdp 29.4, vmaf_mean 30.2,
  detail loss 31.3), quality 19.7 to 27.9, saver 34.4 to 36.1. Chosen: quality 23, balanced 30, saver 32 (saver lifted
  from 35 by the vmaf_mean floor 85: vmaf_mean 82.6 there).
- Sizes: CRF 18 1376 kB/s, 23 about 950, 30 452, 32 328, 46 58. The sweep scored against the denoised clips themselves.
- Not settled: the floors (vmaf_mean 85 binds saver here; the clips are not typical), the weights, other film types,
  encoder screening (preset, tune and other SVT-AV1 parameters), CVVDP on a CPU-only machine (0.7 s a frame).
