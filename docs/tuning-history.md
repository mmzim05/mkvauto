# Encoder tuning history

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
