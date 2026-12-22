"""Summary of the encoder settings screening (#123): per setting value, mean over groups of size ratio, time ratio and Gain.
Usage: screen_summary.py FILE...   (later files replace the same group/setting/value of earlier ones)"""
import sys, json, collections
got = {}
errs = collections.Counter()
groups = set()
for f in sys.argv[1:]:
    for g in json.load(open(f)):
        groups.add(g['Group'])
        for r in g['Results'] or []:
            got[(g['Group'], r['Name'], r['Value'])] = r
acc = collections.defaultdict(list)
for (grp, n, v), r in got.items():
    if r.get('Err'):
        errs[(n, v)] += 1
        continue
    acc[(n, v)].append((r['SizeRatio'], r['TimeRatio'], r['Gain'], grp))
d = groups
rows = []
for (n, v), xs in acc.items():
    k = len(xs)
    rows.append((sum(x[2] for x in xs) / k, n, v, sum(x[0] for x in xs) / k, sum(x[1] for x in xs) / k,
                 sum(1 for x in xs if x[2] > 0), k))
print(f"groups: {len(d)}")
print(f"{'setting':26} {'value':>6} {'gain':>7} {'size':>6} {'time':>6} {'groups gain>0'}")
for g, n, v, s, t, pos, k in sorted(rows, reverse=True):
    print(f"{n:26} {v:>6} {g:+7.3f} {s:6.3f} {t:6.2f} {pos}/{k}")
for (n, v), c in sorted(errs.items()):
    print(f"refused by the encoder: {n}={v} in {c} groups")
