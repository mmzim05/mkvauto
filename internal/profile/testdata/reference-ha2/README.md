# Reference: the approved Home Alone 2 result (#138)

The owner approved this encode on 2026-12-23 (#135). These files record how it was made, and
`internal/profile/reference_test.go` checks that a changed tuner still picks the same and makes the same output.

| File | What |
|---|---|
| `record.json` | Commit, settings, sizes, end check, SHA-256 of the raw, the film and its grain table |
| `tuning.json` | The film's whole tuning, a line per scene: cuts and clip places, each scene's denoise, grain table, every group's CRF sweep, the three presets' CRF per scene |
| `groups.json` | The groups of the scene pass, before the denoise split some |
| `clips.sha256` | The 389 lossless 4 s scene clips |
| `clips-cpu.json`, `clips-gpu.json` | What the approved tuner makes of the clips of 14 groups, on a machine without and with a GPU denoiser |

## What is checked

| Test | Needs | Checks |
|---|---|---|
| `TestReferencePlan` | nothing, always runs | the CRF of all 389 scenes in the three presets, from the saved sweeps |
| `TestReferenceFilmGrain` | nothing, always runs | the film's grain table from the scenes' tables |
| `TestReferenceScenes` | `scene-features.gz` | scene cuts, clip places and groups |
| `TestReferenceClips` | the scene clips | denoise, groups, CRFs, grain tables and the finished encode of 22 scenes, bit for bit |

None needs the film. Two things only the film can show: whether the low-resolution features are still sampled the same
(`sampleFeatures`), and the film's own grain tables. The tuner measures grain on pieces spread over a scene, the check on the
scene's clip, so its tables differ from the film's and have their own reference.

SVT-AV1 with `enable-tf 2` writes a slightly different file each time it uses more than one thread (measured 2026-12-23,
v4.3.0: four runs, four files; without it, or with `--lp 1`, always the same file). Bytes differ by about 0.1%, and a CRF
choice of the quality preset moved by up to 4. So the check encodes with one thread, which repeats exactly, and the film
itself, made with many threads, cannot be made again bit for bit; its choices can.

Scene 389 (group 123, nothing to denoise, VMAF 99.97 at every CRF) gets a lower CRF from the clips than the film's 28: its
banding score jumps at another CRF in each encode, and the choice follows the jump.

`clips-cpu.json` was remade on 2026-12-24 for the sweep of five CRFs (#131), which the owner approved on four clips: the balanced
CRF is the same in all 22 scenes, the quality CRF moved by one in some and the saver CRF in one. `clips-gpu.json` is still of the
older, fuller sweep: remake it on a machine with a GPU before relying on it. The check scores ColorVideoVDP
(`MKVAUTO_CVVDP_FRAMES=24`), which the tuner itself leaves out on a machine without a GPU.

The approved choices were made on gandalf's GPU, so `clips-cpu.json` is not the film's choices. The test's log tells how many
scenes match the film.

## Running it

On shire, from `internal/profile` (`dev` is described in its README; about 50 min on shire with 4 cores):

```
R=/home/mmzim/Dev/github/mkvauto/dev/runs/ha2/reference
go test -c -o $R/profile.test . && $R/run.sh $R/work-new
RUN=TestReferenceScenes $R/run.sh $R/work-new MKVAUTO_REFERENCE_FEATURES=$R/scene-features.gz
```

On gandalf the same script is in its `dev/runs/ha2/reference`, with a copy of the source in `src/`: copy the changed
`internal/profile` there first and build `profile.test` there.

Always start with an empty work folder: a folder of an older build holds finished steps, and the tuner takes them over
instead of choosing again. A folder is only for going on after a stop.

Anywhere else: `MKVAUTO_REFERENCE_CLIPS=<clips folder> MKVAUTO_CVVDP_FRAMES=24 go test ./internal/profile -run TestReferenceClips -v
-timeout 0`, with the tuner's programs on the PATH.

A failure lists each scene's changed choice next to the reference, with size and VMAF. Another SVT-AV1, ffmpeg or OpenCV can
change the result too; the log says when a version differs. If the owner approves a change, `MKVAUTO_REFERENCE_UPDATE=1` saves the
new result as the reference; commit it with the change.

The clips are kept on gandalf (`dev/runs/ha2/balanced/ha2/clips`, 31 GB, never delete); shire has the 22 the check uses.
