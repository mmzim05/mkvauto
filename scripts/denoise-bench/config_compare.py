"""Settings sets compared at matched quality (#123): the size each config needs to reach the default's scores at the
group's chosen CRF, from parabola fits of every metric against ln(size) (as the tuner's fitCurve), weighted as DefaultMetrics.
Usage: config_compare.py screen-cmp1.json"""
import sys, json, math, collections
import numpy as np
W = {'cvvdp': (3, 1), 'detail_loss': (3, -1), 'vmaf_mean': (2, 1), 'vmaf_low': (2, 1), 'cambi': (2, -1), 'xpsnr': (1, 1), 'softness': (1, -1)}
data = json.load(open(sys.argv[1]))
per = collections.defaultdict(lambda: collections.defaultdict(list))   # config -> metric -> ln ratios (per group)
grp = collections.defaultdict(dict)
tim = collections.defaultdict(list)
def fit(points, m, flip):
    xs = np.array([math.log(p['BytesPerSecond']) for p in points]); ys = flip * np.array([p['Scores'][m] for p in points])
    return xs, np.polyfit(xs, ys, 2 if len(xs) >= 3 else 1)
for g in data:
    cf = g['Configs']
    if 'default' not in cf: continue
    dp = sorted(cf['default'], key=lambda p: p['CRF'])
    p0 = [p for p in dp if abs(p['CRF'] - g['CRF']) < 1e-6][0]
    x0 = math.log(p0['BytesPerSecond'])
    for name, pts in cf.items():
        if name == 'default': continue
        pts = sorted(pts, key=lambda p: p['CRF'])
        num = den = 0.0; ratios = {}
        for m, (w, flip) in W.items():
            try:
                _, cd = fit(dp, m, flip); xs, cc = fit(pts, m, flip)
            except Exception: continue
            g0 = np.polyval(cd, x0)
            grid = np.linspace(xs.min(), xs.max(), 400); vals = np.polyval(cc, grid)
            i = int(np.argmin(np.abs(vals - g0)))
            if abs(vals[i] - g0) > 0.02 * (abs(g0) + 1) and i in (0, len(grid) - 1): continue  # target outside the swept range
            r = grid[i] - x0; ratios[m] = r; per[name][m].append(r); num += w * r; den += w
        if den:
            grp[name][g['Group']] = num / den
        tim[name].append(np.mean([a['Seconds'] / b['Seconds'] for a, b in zip(pts, dp)]))
print("size at matched quality vs default (mean over groups of the weighted ln ratio -> ratio), groups better, time ratio")
for name in sorted(grp, key=lambda n: np.mean(list(grp[n].values()))):
    v = list(grp[name].values())
    print(f"{name:22} size {math.exp(np.mean(v)):.3f}  better in {sum(1 for x in v if x < 0)}/{len(v)}  time {np.mean(tim[name]):.2f}")
    print("   per metric:", " ".join(f"{m}={math.exp(np.mean(r)):.3f}" for m, r in per[name].items()))
