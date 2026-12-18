# x265 encode tuning (issue #69)

Brief: `docs/encode-tuning.md`. Script: `scripts/encode-tuning/tune.py`. Work folder on gandalf:
`/mnt/build/encode-tuning/` (frames, TV clips, the full-length encode, all results).

## What was tested, and what was not

The brief asks for 4 to 5 remuxes in a test folder. The owner was away and no folder was given, so the test
used what was on disk: **The Grinch** (clean animation, 1080p H.264 remux), **Robin Hood: Prince of Thieves** (35 mm,
heavy grain, VC-1 remux) and **Taken** (dark live-action thriller; only the 10 stream-copied clips of the raw that
mkvauto keeps, 157 s). No 4K, no HDR10 and no Dolby Vision file was available, and no Fire TV Stick is attached, so:

- **4K HDR: not tested.** Keep the 4K remuxes as they are until a 4K disc is tested (`dovi_tool` is installed).
- **Direct play on a Fire TV Stick: not tested.** The presets give HEVC Main10 (checked with ffprobe), which the brief
  says direct-plays.
- A dark film with banding problems was only approximated by Taken's darkest clips and Robin Hood's darkest scene.

Machine: AMD Ryzen 9 7900X, 24 threads (the same CPU as shire, so the fps below carry over), 61 GB RAM, x265 4.3,
ffmpeg n9.1 with libvmaf (VMAF 0.6.1 and CAMBI). Everything ran at idle priority, so fps were taken while other
encodes shared the CPU and are low estimates.

Scenes: for each film three windows of 20 s (15 s for Taken's clips), found with `signalstats` on the whole film
(two samples a second): the darkest smooth one (mean luma lowest, no black frames), the busiest one (largest
change from sample to sample) and the most typical one. Encoded straight from the source with `-ss/-t` before `-i`,
`libx265 -preset slow -pix_fmt yuv420p10le`, no audio. Parameter sets: **A** =
`aq-mode=3:aq-strength=0.9:deblock=-1,-1:psy-rd=2:psy-rdoq=1:no-sao=1`, **B** = `tune=grain:aq-mode=3`. Set C was
not needed (no banding appeared). CRF 16 to 24 for all, 26 to 32 added for the Grinch and 12 and 14 for Robin Hood
because their limits were outside the grid.

Pass rule from the brief: VMAF mean >= 96, VMAF 1% low >= 92, CAMBI max of the encode <= the source's + 0.5.

### Measurement pitfalls found on the way

1. libvmaf pairs frames by time stamp. The encode's millisecond stamps drift from the source's 1/90000 stamps, and
   every few frames a frame was compared with its neighbour: VMAF 4 on 2 frames in 7, a mean of 94 for an encode
   that is really 97. Fix: pair by frame number (`setpts=N/FRAME_RATE/TB` on both sides).
2. Without `-fps_mode passthrough` ffmpeg dropped 3 of 324 frames of the Taken clips (their time stamps are not
   monotonic), shifting every later pair. Both the encode and the measurement now use passthrough.
3. CAMBI of every encode is **below** the source's: converting 8-bit to 10-bit and the encoder's noise shaping take
   out the banding that is in the master. CAMBI never limited the CRF here.

## Results (full table at the end)

Highest CRF that passes in every scene of the film:

| Film | Category | Set A | Set B | MB/min at that CRF (3 scenes, mean) |
|---|---|---|---|---|
| The Grinch | clean animation | **26** | 24 | 10 (A 26) |
| Taken | live action, grain, dark | **18** | 18 | 177 (A 18) |
| Robin Hood | heavy 35 mm grain | **16** | 14 | 148 (A 16) |

Reading the numbers:

- **Set A beats set B.** `tune=grain` costs 3 to 6% more bytes at a CRF and gives no VMAF back; it passes one CRF
  step lower or the same. Use A. Set C was not run.
- **Preset slow vs slower vs medium** (Grinch normal scene at CRF 26, Robin Hood normal at CRF 18): slower is 1 to 3%
  smaller for the same VMAF at 4x the time (8.3 fps against 32 fps, 3.3 against 12.7). Medium is 2.6x faster than
  slow (84 fps) but costs 2 VMAF points (94.2 against 96.1 on the Grinch) at the same CRF. **slow** is the sweet spot.
- **Size is a category question.** Animation needs 10 to 16 MB a minute. Live action with grain needs 90 to 250,
  because VMAF 96 with a 92 floor counts every grain speck. For comparison the SVT-AV1 presets of mkvauto (preset
  4, CRF 22, `recommended/mkvauto-bluray.json`) measure about 38 MB a minute (3.4 GB per 90 min) on a dark grainy
  film. At transparent VMAF x265 is several times larger than AV1 on grainy film: x265 only makes sense if the Fire
  TV Sticks cannot play AV1.
- **The metric is stricter than the eye.** Frames of the darkest scene (source against the encodes, brightened with
  `eq=gamma=2.0:brightness=0.1`, in `work/frames/` and the side by sides `cmp_*_bright.png`): on Robin Hood
  CRF 16 and 20 keep the grain and look like the source and 24 smooths the stone; on Taken CRF 18 looks like the
  source and 22 and 24 smooth the skin visibly (frames were looked at for those CRFs only). On the Grinch
  CRF 26, 30 and 32 all look the same on the gradients (no banding, no contours), while VMAF's 1% low falls
  below 92 above 26. So for live action a CRF 2 above the passing one (20) is arguably transparent: that is a taste
  call, the presets use the metric's answer. The TV clips (`work/tvclips/`: 30 s of the darkest scene, source, and
  the chosen and chosen+2 CRFs, audio copied) are for the owner to compare on the Fire TV Stick.
- **No banding was added.** CAMBI max of the encodes is 0.0 to 2.5 against 0.8 to 6.6 in the sources.

## Recommendation

HEVC Main10, `libx265`, preset slow, set A, 10-bit also for 8-bit sources:

| Category | CRF | Evidence |
|---|---|---|
| Clean animation | 26 | Grinch: VMAF 96.0 mean, 92.0 1% low in the worst scene; 10 MB/min |
| Normal live action | 18 (20 if the eye is trusted over the metric) | Taken: 96.2 / 92.3; 177 MB/min |
| Heavy grain | 16 (18 to 20 if the eye is trusted) | Robin Hood: 96.1 / 94.3; 148 MB/min |
| 4K HDR | not measured | keep the remux |

Final command (1080p; audio and subtitles copied; the three categories differ only in `-crf`):

```
ffmpeg -i IN.mkv -map 0 -c copy -c:v:0 libx265 -preset slow -crf CRF -pix_fmt yuv420p10le \
  -x265-params "aq-mode=3:aq-strength=0.9:deblock=-1,-1:psy-rd=2:psy-rdoq=1:no-sao=1" OUT.mkv
```

The three HandBrake presets in `internal/setup/recommended/` (`mkvauto-x265-animation.json`,
`-live-action.json`, `-grain.json`) carry exactly this (x265_10bit, preset slow, Main10, the same extra options).
They were checked with HandBrakeCLI on a 4 s sample: HEVC Main10 yuv420p10le comes out. They are only choices in the
Presets dialog: the disc types still use the SVT-AV1 presets and the profile selector (AV1) as before.

## One full-length encode

The Grinch, 84.9 min, 1080p, `-preset slow -crf 26`, set A, all audio and subtitles copied:

- Video 1.01 GB (11.9 MB/min, 1.6 Mbps), the whole file 4.52 GB against the 23.8 GB remux (the copied TrueHD and AC3
  tracks are 3.5 GB of it). The scenes had predicted 10 MB/min for a normal scene: the film average is 19% above.
- Encode time 60.7 min (1.4x real time) at idle priority beside other jobs. On shire (same CPU) expect about the
  same, 1 h per 1.5 h film, less when it has the CPU to itself.
- Spot check of the darkest scene in the result (20 s at 19:13): VMAF 96.0 mean, 94.0 1% low, CAMBI max 0.92 (source
  4.8). Same as the scene test.

## Expected library size

Assumptions (all estimates, the 4K part untested): 150 films of 105 minutes on average, 15% animation, 65% live
action, 20% heavy grain; film averages 12, 150 and 160 MB/min.

- Animation 150 x 0.15 x 105 min x 12 MB = about 28 GB.
- Live action 150 x 0.65 x 105 x 150 = about 1.5 TB.
- Heavy grain 150 x 0.20 x 105 x 160 = about 0.5 TB.
- **1080p total about 2 TB** (the same films in SVT-AV1 at 38 MB/min: about 0.6 TB).
- 10 x 4K as remux: about 0.6 TB. Not measured.

## Surprising

- The brief's pass rule makes live action nearly as big as half the remux. The size is the price of VMAF 96 with a
  92 floor on grain; the SVT-AV1 pipeline reaches a similar VMAF at a quarter of it. Decide by the Fire TV AV1
  question (issue #95).
- The Taken clips are the busiest places of the film, so their sizes are above a film average; the scene mix
  of the other two films is also skewed towards busy and dark (the Grinch full encode came out 19% above its normal
  scene).
- Measurement alignment, see above: a naive libvmaf run gave 45 (not 97) on the Taken scenes and 90 (not 97) on the
  Grinch.

## All results

| Film | Scene | Set | CRF | VMAF mean | VMAF 1% low | CAMBI max (source) | MB/min | kbps | fps |
|---|---|---|---|---|---|---|---|---|---|
| The Grinch (animation) | busy | A | 16 | 99.5 | 96.8 | 1.03 (6.40) | 66.2 | 8820 | 17 |
| The Grinch (animation) | busy | A | 18 | 99.5 | 96.6 | 1.03 (6.40) | 47.4 | 6321 | 18 |
| The Grinch (animation) | busy | A | 20 | 99.4 | 96.4 | 1.01 (6.40) | 34.9 | 4656 | 19 |
| The Grinch (animation) | busy | A | 22 | 99.2 | 96.1 | 1.13 (6.40) | 26.4 | 3515 | 20 |
| The Grinch (animation) | busy | A | 24 | 99.0 | 95.7 | 1.21 (6.40) | 20.4 | 2714 | 22 |
| The Grinch (animation) | busy | A | 26 | 98.7 | 95.0 | 1.26 (6.40) | 15.9 | 2126 | 9 |
| The Grinch (animation) | busy | A | 28 | 98.2 | 93.1 | 1.33 (6.40) | 12.6 | 1680 | 9 |
| The Grinch (animation) | busy | A | 30 | 97.4 | 90.2 | 1.39 (6.40) | 10.1 | 1344 | 10 |
| The Grinch (animation) | busy | A | 32 | 96.3 | 86.8 | 1.40 (6.40) | 8.1 | 1084 | 10 |
| The Grinch (animation) | busy | B | 16 | 99.5 | 96.7 | 1.27 (6.40) | 68.9 | 9181 | 12 |
| The Grinch (animation) | busy | B | 18 | 99.4 | 96.5 | 1.11 (6.40) | 49.2 | 6565 | 13 |
| The Grinch (animation) | busy | B | 20 | 99.3 | 96.4 | 1.17 (6.40) | 36.3 | 4835 | 19 |
| The Grinch (animation) | busy | B | 22 | 99.2 | 96.1 | 1.20 (6.40) | 27.4 | 3647 | 21 |
| The Grinch (animation) | busy | B | 24 | 99.0 | 95.6 | 1.22 (6.40) | 21.1 | 2810 | 22 |
| The Grinch (animation) | busy | B | 26 | 98.6 | 95.0 | 1.29 (6.40) | 16.5 | 2198 | 8 |
| The Grinch (animation) | busy | B | 28 | 98.1 | 92.6 | 1.13 (6.40) | 13.0 | 1737 | 9 |
| The Grinch (animation) | busy | B | 30 | 97.4 | 90.0 | 1.23 (6.40) | 10.4 | 1386 | 9 |
| The Grinch (animation) | busy | B | 32 | 96.3 | 86.8 | 1.39 (6.40) | 8.4 | 1115 | 9 |
| The Grinch (animation) | dark | A | 16 | 97.5 | 96.4 | 1.30 (4.81) | 26.2 | 3490 | 33 |
| The Grinch (animation) | dark | A | 18 | 97.4 | 96.3 | 1.45 (4.81) | 14.8 | 1968 | 39 |
| The Grinch (animation) | dark | A | 20 | 97.2 | 96.0 | 1.49 (4.81) | 9.0 | 1195 | 44 |
| The Grinch (animation) | dark | A | 22 | 97.0 | 95.7 | 1.52 (4.81) | 5.9 | 792 | 48 |
| The Grinch (animation) | dark | A | 24 | 96.6 | 95.1 | 1.52 (4.81) | 4.2 | 559 | 52 |
| The Grinch (animation) | dark | A | 26 | 96.0 | 94.4 | 1.56 (4.81) | 3.1 | 414 | 23 |
| The Grinch (animation) | dark | A | 28 | 95.2 | 93.3 | 1.66 (4.81) | 2.4 | 316 | 18 |
| The Grinch (animation) | dark | A | 30 | 94.0 | 91.9 | 1.63 (4.81) | 1.9 | 248 | 20 |
| The Grinch (animation) | dark | A | 32 | 92.6 | 90.0 | 1.64 (4.81) | 1.5 | 196 | 21 |
| The Grinch (animation) | dark | B | 16 | 97.3 | 96.2 | 1.39 (4.81) | 29.1 | 3877 | 31 |
| The Grinch (animation) | dark | B | 18 | 97.2 | 96.1 | 1.41 (4.81) | 16.8 | 2242 | 35 |
| The Grinch (animation) | dark | B | 20 | 97.1 | 95.9 | 1.49 (4.81) | 10.2 | 1355 | 38 |
| The Grinch (animation) | dark | B | 22 | 96.8 | 95.6 | 1.51 (4.81) | 6.6 | 877 | 42 |
| The Grinch (animation) | dark | B | 24 | 96.4 | 95.1 | 1.49 (4.81) | 4.6 | 612 | 45 |
| The Grinch (animation) | dark | B | 26 | 95.9 | 94.4 | 1.49 (4.81) | 3.4 | 448 | 17 |
| The Grinch (animation) | dark | B | 28 | 95.0 | 93.5 | 1.52 (4.81) | 2.5 | 338 | 19 |
| The Grinch (animation) | dark | B | 30 | 93.9 | 92.1 | 1.59 (4.81) | 2.0 | 263 | 19 |
| The Grinch (animation) | dark | B | 32 | 92.4 | 90.1 | 1.60 (4.81) | 1.6 | 211 | 17 |
| The Grinch (animation) | normal | A | 16 | 98.4 | 96.4 | 0.29 (4.03) | 49.8 | 6640 | 21 |
| The Grinch (animation) | normal | A | 18 | 98.2 | 96.1 | 0.33 (4.03) | 34.7 | 4624 | 23 |
| The Grinch (animation) | normal | A | 20 | 97.9 | 95.4 | 0.35 (4.03) | 24.7 | 3299 | 25 |
| The Grinch (animation) | normal | A | 22 | 97.5 | 94.5 | 0.37 (4.03) | 18.1 | 2409 | 27 |
| The Grinch (animation) | normal | A | 24 | 97.0 | 93.5 | 0.50 (4.03) | 13.5 | 1806 | 30 |
| The Grinch (animation) | normal | A | 26 | 96.1 | 92.0 | 0.49 (4.03) | 10.3 | 1377 | 11 |
| The Grinch (animation) | normal | A | 28 | 94.9 | 90.4 | 0.55 (4.03) | 8.0 | 1064 | 11 |
| The Grinch (animation) | normal | A | 30 | 93.2 | 87.8 | 0.59 (4.03) | 6.2 | 833 | 12 |
| The Grinch (animation) | normal | A | 32 | 91.0 | 84.8 | 0.57 (4.03) | 4.9 | 659 | 13 |
| The Grinch (animation) | normal | B | 16 | 98.3 | 96.2 | 0.39 (4.03) | 52.5 | 7002 | 21 |
| The Grinch (animation) | normal | B | 18 | 98.1 | 95.9 | 0.47 (4.03) | 36.5 | 4861 | 23 |
| The Grinch (animation) | normal | B | 20 | 97.8 | 95.2 | 0.48 (4.03) | 26.0 | 3461 | 24 |
| The Grinch (animation) | normal | B | 22 | 97.4 | 94.4 | 0.54 (4.03) | 18.9 | 2525 | 27 |
| The Grinch (animation) | normal | B | 24 | 96.8 | 93.3 | 0.56 (4.03) | 14.1 | 1885 | 27 |
| The Grinch (animation) | normal | B | 26 | 96.0 | 92.0 | 0.54 (4.03) | 10.8 | 1434 | 10 |
| The Grinch (animation) | normal | B | 28 | 94.8 | 90.2 | 0.52 (4.03) | 8.3 | 1110 | 11 |
| The Grinch (animation) | normal | B | 30 | 93.2 | 88.0 | 0.48 (4.03) | 6.5 | 868 | 11 |
| The Grinch (animation) | normal | B | 32 | 91.0 | 84.6 | 0.53 (4.03) | 5.1 | 686 | 13 |
| Robin Hood 1991 (heavy grain) | busy | A | 12 | 99.9 | 97.7 | 0.47 (1.20) | 262.5 | 34994 | 4 |
| Robin Hood 1991 (heavy grain) | busy | A | 14 | 99.8 | 97.1 | 0.44 (1.20) | 207.4 | 27657 | 4 |
| Robin Hood 1991 (heavy grain) | busy | A | 16 | 99.7 | 96.3 | 0.40 (1.20) | 160.9 | 21456 | 7 |
| Robin Hood 1991 (heavy grain) | busy | A | 18 | 99.4 | 95.3 | 0.35 (1.20) | 121.7 | 16223 | 7 |
| Robin Hood 1991 (heavy grain) | busy | A | 20 | 99.0 | 93.9 | 0.32 (1.20) | 90.3 | 12040 | 7 |
| Robin Hood 1991 (heavy grain) | busy | A | 22 | 98.3 | 92.6 | 0.32 (1.20) | 65.4 | 8722 | 8 |
| Robin Hood 1991 (heavy grain) | busy | A | 24 | 97.2 | 90.1 | 0.33 (1.20) | 46.3 | 6171 | 8 |
| Robin Hood 1991 (heavy grain) | busy | B | 12 | 99.8 | 97.5 | 0.49 (1.20) | 272.2 | 36288 | 4 |
| Robin Hood 1991 (heavy grain) | busy | B | 14 | 99.8 | 96.9 | 0.45 (1.20) | 215.1 | 28681 | 4 |
| Robin Hood 1991 (heavy grain) | busy | B | 16 | 99.6 | 96.3 | 0.41 (1.20) | 167.0 | 22263 | 6 |
| Robin Hood 1991 (heavy grain) | busy | B | 18 | 99.4 | 95.2 | 0.35 (1.20) | 127.0 | 16933 | 6 |
| Robin Hood 1991 (heavy grain) | busy | B | 20 | 98.9 | 93.9 | 0.28 (1.20) | 94.6 | 12611 | 7 |
| Robin Hood 1991 (heavy grain) | busy | B | 22 | 98.2 | 92.5 | 0.24 (1.20) | 68.8 | 9171 | 7 |
| Robin Hood 1991 (heavy grain) | busy | B | 24 | 97.1 | 89.7 | 0.30 (1.20) | 48.8 | 6510 | 8 |
| Robin Hood 1991 (heavy grain) | dark | A | 12 | 97.3 | 96.5 | 0.00 (0.76) | 196.3 | 26174 | 5 |
| Robin Hood 1991 (heavy grain) | dark | A | 14 | 96.8 | 95.7 | 0.00 (0.76) | 146.2 | 19487 | 6 |
| Robin Hood 1991 (heavy grain) | dark | A | 16 | 96.1 | 94.3 | 0.00 (0.76) | 105.5 | 14064 | 9 |
| Robin Hood 1991 (heavy grain) | dark | A | 18 | 95.2 | 92.6 | 0.00 (0.76) | 73.6 | 9810 | 10 |
| Robin Hood 1991 (heavy grain) | dark | A | 20 | 94.3 | 91.1 | 0.00 (0.76) | 49.2 | 6557 | 11 |
| Robin Hood 1991 (heavy grain) | dark | A | 22 | 93.1 | 88.7 | 0.02 (0.76) | 30.9 | 4119 | 13 |
| Robin Hood 1991 (heavy grain) | dark | A | 24 | 92.0 | 85.9 | 0.04 (0.76) | 17.6 | 2342 | 15 |
| Robin Hood 1991 (heavy grain) | dark | B | 12 | 97.1 | 96.4 | 0.00 (0.76) | 209.0 | 27867 | 5 |
| Robin Hood 1991 (heavy grain) | dark | B | 14 | 96.6 | 95.4 | 0.00 (0.76) | 156.3 | 20844 | 5 |
| Robin Hood 1991 (heavy grain) | dark | B | 16 | 95.9 | 93.8 | 0.00 (0.76) | 113.2 | 15096 | 8 |
| Robin Hood 1991 (heavy grain) | dark | B | 18 | 95.1 | 92.4 | 0.00 (0.76) | 79.4 | 10593 | 9 |
| Robin Hood 1991 (heavy grain) | dark | B | 20 | 94.1 | 90.8 | 0.01 (0.76) | 53.6 | 7144 | 10 |
| Robin Hood 1991 (heavy grain) | dark | B | 22 | 93.0 | 88.6 | 0.02 (0.76) | 34.3 | 4570 | 11 |
| Robin Hood 1991 (heavy grain) | dark | B | 24 | 91.8 | 85.7 | 0.04 (0.76) | 20.1 | 2678 | 14 |
| Robin Hood 1991 (heavy grain) | normal | A | 12 | 99.4 | 97.5 | 0.23 (0.80) | 285.8 | 38104 | 5 |
| Robin Hood 1991 (heavy grain) | normal | A | 14 | 99.1 | 96.6 | 0.21 (0.80) | 228.0 | 30402 | 5 |
| Robin Hood 1991 (heavy grain) | normal | A | 16 | 98.6 | 95.6 | 0.10 (0.80) | 178.2 | 23759 | 8 |
| Robin Hood 1991 (heavy grain) | normal | A | 18 | 97.8 | 94.4 | 0.08 (0.80) | 134.6 | 17942 | 13 |
| Robin Hood 1991 (heavy grain) | normal | A | 20 | 96.7 | 92.8 | 0.07 (0.80) | 98.3 | 13106 | 12 |
| Robin Hood 1991 (heavy grain) | normal | A | 22 | 95.2 | 90.3 | 0.11 (0.80) | 68.7 | 9158 | 15 |
| Robin Hood 1991 (heavy grain) | normal | A | 24 | 93.1 | 87.5 | 0.14 (0.80) | 45.5 | 6063 | 17 |
| Robin Hood 1991 (heavy grain) | normal | B | 12 | 99.3 | 97.3 | 0.27 (0.80) | 294.0 | 39199 | 5 |
| Robin Hood 1991 (heavy grain) | normal | B | 14 | 98.9 | 96.4 | 0.20 (0.80) | 234.7 | 31297 | 6 |
| Robin Hood 1991 (heavy grain) | normal | B | 16 | 98.4 | 95.4 | 0.15 (0.80) | 183.4 | 24460 | 11 |
| Robin Hood 1991 (heavy grain) | normal | B | 18 | 97.6 | 94.3 | 0.07 (0.80) | 139.4 | 18586 | 12 |
| Robin Hood 1991 (heavy grain) | normal | B | 20 | 96.5 | 92.5 | 0.04 (0.80) | 102.3 | 13640 | 13 |
| Robin Hood 1991 (heavy grain) | normal | B | 22 | 94.9 | 90.3 | 0.09 (0.80) | 71.9 | 9593 | 15 |
| Robin Hood 1991 (heavy grain) | normal | B | 24 | 93.0 | 87.4 | 0.10 (0.80) | 48.2 | 6421 | 17 |
| Taken (live action, dark) | busy | A | 16 | 98.7 | 94.5 | 4.23 (6.57) | 246.3 | 32835 | 5 |
| Taken (live action, dark) | busy | A | 18 | 98.3 | 93.1 | 4.22 (6.57) | 192.9 | 25715 | 5 |
| Taken (live action, dark) | busy | A | 20 | 97.7 | 91.5 | 4.09 (6.57) | 144.9 | 19318 | 6 |
| Taken (live action, dark) | busy | A | 22 | 96.9 | 89.5 | 4.27 (6.57) | 101.2 | 13491 | 6 |
| Taken (live action, dark) | busy | A | 24 | 95.9 | 87.3 | 4.60 (6.57) | 62.7 | 8366 | 7 |
| Taken (live action, dark) | busy | B | 16 | 98.7 | 94.5 | 4.28 (6.57) | 253.5 | 33805 | 5 |
| Taken (live action, dark) | busy | B | 18 | 98.2 | 93.1 | 4.18 (6.57) | 199.9 | 26655 | 5 |
| Taken (live action, dark) | busy | B | 20 | 97.6 | 91.3 | 4.00 (6.57) | 151.5 | 20195 | 6 |
| Taken (live action, dark) | busy | B | 22 | 96.8 | 89.2 | 4.00 (6.57) | 107.4 | 14323 | 6 |
| Taken (live action, dark) | busy | B | 24 | 95.6 | 86.8 | 4.12 (6.57) | 68.0 | 9061 | 7 |
| Taken (live action, dark) | dark | A | 16 | 97.8 | 95.9 | 2.23 (4.16) | 130.3 | 17377 | 6 |
| Taken (live action, dark) | dark | A | 18 | 97.3 | 95.0 | 2.33 (4.16) | 88.7 | 11830 | 7 |
| Taken (live action, dark) | dark | A | 20 | 96.7 | 94.3 | 2.44 (4.16) | 55.1 | 7344 | 7 |
| Taken (live action, dark) | dark | A | 22 | 95.9 | 93.4 | 2.48 (4.16) | 30.8 | 4107 | 8 |
| Taken (live action, dark) | dark | A | 24 | 95.0 | 91.9 | 2.37 (4.16) | 15.8 | 2102 | 10 |
| Taken (live action, dark) | dark | B | 16 | 97.8 | 95.8 | 2.25 (4.16) | 138.0 | 18399 | 6 |
| Taken (live action, dark) | dark | B | 18 | 97.2 | 94.9 | 2.17 (4.16) | 95.8 | 12778 | 6 |
| Taken (live action, dark) | dark | B | 20 | 96.5 | 94.2 | 2.34 (4.16) | 60.4 | 8054 | 7 |
| Taken (live action, dark) | dark | B | 22 | 95.7 | 93.1 | 2.27 (4.16) | 34.3 | 4572 | 8 |
| Taken (live action, dark) | dark | B | 24 | 94.8 | 92.2 | 2.24 (4.16) | 17.6 | 2345 | 9 |
| Taken (live action, dark) | normal | A | 16 | 97.2 | 93.9 | 0.32 (2.81) | 311.7 | 41559 | 7 |
| Taken (live action, dark) | normal | A | 18 | 96.2 | 92.3 | 0.33 (2.81) | 248.2 | 33093 | 7 |
| Taken (live action, dark) | normal | A | 20 | 94.9 | 90.5 | 0.33 (2.81) | 189.1 | 25211 | 14 |
| Taken (live action, dark) | normal | A | 22 | 93.2 | 87.7 | 0.49 (2.81) | 133.2 | 17766 | 18 |
| Taken (live action, dark) | normal | A | 24 | 91.0 | 84.2 | 1.20 (2.81) | 84.6 | 11279 | 20 |
| Taken (live action, dark) | normal | B | 16 | 97.2 | 93.8 | 0.40 (2.81) | 321.0 | 42805 | 12 |
| Taken (live action, dark) | normal | B | 18 | 96.2 | 92.2 | 0.38 (2.81) | 257.6 | 34341 | 13 |
| Taken (live action, dark) | normal | B | 20 | 94.8 | 90.1 | 0.30 (2.81) | 198.4 | 26454 | 15 |
| Taken (live action, dark) | normal | B | 22 | 93.1 | 87.5 | 0.69 (2.81) | 142.0 | 18937 | 17 |
| Taken (live action, dark) | normal | B | 24 | 90.8 | 83.6 | 1.01 (2.81) | 92.0 | 12273 | 19 |
