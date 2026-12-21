# Denoise benchmark, Home Alone 2 (#125)

123 groups (`~/mkvauto-dev/tune/ha2`), 36-frame excerpt per group. For each algorithm: the strongest setting that
keeps at least 95% of the flow-aligned detail (rough steps, then 3 bisections), then a quick SVT-AV1 encode of the
denoised excerpt (10-bit, CRF 30, preset 10). Size ratio = that encode over the same encode of the undenoised excerpt
(1.0 when even the weakest setting loses detail). The winner of a group is the smallest encode (tie within 1%: the
faster search). Goal is size at kept detail, not the noise removed.

`ha2.csv` has every group and algorithm (setting, noise removed, detail kept, search time, size). The raw
`group-N.json` stay in the tune folder. Tools: `scripts/denoise-bench/`.

## Active algorithms, 117 groups where all ran

| algorithm | wins | mean size/raw | gap to best | mean removed % | search s/group | no pass |
|---|---|---|---|---|---|---|
| nlmeans_vulkan | 42 | 0.661 | 0.098 | 35.5 | 49.0 | 15 |
| atadenoise | 40 | 0.649 | 0.086 | 19.5 | 12.0 | 0 |
| fastdvdnet | 14 | 0.845 | 0.282 | 26.0 | 71.8 | 61 |
| hqdn3d_temporal | 11 | 0.733 | 0.170 | 28.5 | 8.7 | 41 |
| hqdn3d | 7 | 0.628 | 0.065 | 37.8 | 12.5 | 0 |
| nlmeans_opencl | 3 | 0.906 | 0.343 | 10.2 | 26.7 | 78 |
| nlmeans_p5r7 (CPU) | 0 | 0.719 | 0.156 | 34.0 | 53.2 | 22 |

Best of all seven: 0.563 of raw. Greedy cover (mean size/raw, gap to best-of-all): hqdn3d 0.628 (+0.065),
+ nlmeans_vulkan 0.594 (+0.031), + atadenoise 0.575 (+0.011), + fastdvdnet 0.567 (+0.004).

## Cut after the first 28 groups (results kept, not rerun)

Cut by the owner's order: no win in 28 groups, and in none of them a smaller encode than the best active algorithm.

| algorithm | wins | mean size/raw | search s/group |
|---|---|---|---|
| bm3d | 0 | 0.818 | 88 |
| bm3d_group8 | 0 | 0.694 | 311 |
| dctdnoiz | 0 | 0.807 | 75 |
| drunet | 0 | 0.807 | 159 |
| fftdnoiz | 0 | 0.794 | 14 |
| vaguedenoiser | 0 | 0.795 | 21 |

DRUNet removes the most noise but gives big files. Not tested: owdenoise (27 s for 36 frames),
SVT-AV1's own denoising (gives no denoised clip to measure).

The CSV's error rows are CUDA out-of-memory on the two AI models in 6 groups (parallel workers shared the GPU); they count as not run.

## By eye (raw left, denoised right, 1:1 crops of the winners)

Pairs: gandalf `~/mkvauto-dev/pairs/ha2-size-winners/` (two per algorithm, `pairs.json` lists them).
- nlmeans_vulkan, fastdvdnet, hqdn3d_temporal (dark scene): grain gone, detail intact, no artifacts.
- **atadenoise (40 wins) ghosts on motion**: group 121 (setting 8) smears the moving text into trails and group 57
  shows a faint trail on the moving hands. The flow-aligned detail criterion does not see temporal ghosting, so an
  atadenoise win is not yet a safe win. Needs a ghosting check (difference between the denoised frame and the raw
  frame warped along the flow) before it can be a candidate.
