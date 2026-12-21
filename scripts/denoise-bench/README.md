# Denoise benchmark (#125)

Research tools, not part of the app. Every denoise candidate on every group of a film: the strongest setting that
keeps at least 95% of the flow-aligned detail (`internal/profile/denoise_measure.py`), its share of noise removed,
the time, and the size of a fixed-CRF (30, preset 10) encode of the denoised 36-frame excerpt.

- `dn_bench.py WORKERS [group ids]`: the run; one `group-N.json` per group in `~/mkvauto-dev/ai/bench/` (kept, never
  deleted), resumes where it stopped. The film's tune dir (scene clips, `groups.json`) must be at
  `~/mkvauto-dev/tune/ha2/` (paths at the top of the script).
- `ai_denoise.py MODEL SIGMA IN OUT`: DRUNet (DPIR) and FastDVDnet on CUDA (PyTorch; weights from the authors'
  repositories cloned into `~/mkvauto-dev/ai/`).
- `bench_analysis.py BENCH_DIR OUT.csv`: the CSV of all results, the per-algorithm table, dominated algorithms and
  a greedy cover (which few algorithms together reach the best result).
- `timestudy.py SCENE...`: time per step on a quiet machine.

Results: `docs/denoise-bench/`.
