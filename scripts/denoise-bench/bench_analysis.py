"""Analysis of the denoise benchmark (#125). Winner per group = the smallest fixed-CRF encode among the
candidates that keep >= 95% of the detail (tie within 1%: the faster search). usage: bench_analysis.py BENCH_DIR OUT_CSV"""
import json, glob, sys, csv, collections
D,OUT=sys.argv[1],sys.argv[2]
CUT={'bm3d','bm3d_group8','drunet','fftdnoiz','vaguedenoiser','dctdnoiz'}   # cut by the owner after the size table: saved, not rerun
recs=[json.load(open(f)) for f in sorted(glob.glob(D+'/group-*.json'))]
names=sorted({a for r in recs for a in r['algos']})
active=[n for n in names if n not in CUT]
ok=lambda r,n: n in r['algos'] and 'error' not in r['algos'][n]
full=[r for r in recs if all(ok(r,n) for n in active)]
with open(OUT,'w',newline='') as f:
    w=csv.writer(f); w.writerow(['group','scene','algorithm','removed_from_search','setting','removed_pct','kept_pct','search_seconds','variants','seconds_per_variant','size_at_crf30','raw_size_at_crf30','size_ratio','error'])
    for r in recs:
        for n,a in sorted(r['algos'].items()):
            w.writerow([r['group'],r['scene'],n,int(n in CUT),a.get('setting'),a.get('removed'),a.get('kept'),a.get('seconds'),a.get('variants'),a.get('per_variant'),a.get('size'),r.get('raw_size'),a.get('size_ratio'),a.get('error','')])
print(f"{len(recs)} groups saved, {len(full)} with every active algorithm ({len(active)}): {', '.join(active)}")
def ratio(a): return a['size_ratio'] if a.get('setting') is not None else 1.0   # no denoise passes = the raw size
def winner(r,S):
    c=[(n,r['algos'][n]) for n in S if ok(r,n) and r['algos'][n].get('setting') is not None]
    if not c: return None
    m=min(ratio(a) for _,a in c)
    return min((x for x in c if ratio(x[1])<=m*1.01), key=lambda x:x[1]['seconds'])[0]
def mean(x): return sum(x)/len(x) if x else float('nan')
def table(S,groups,title):
    win=collections.Counter(winner(r,S) for r in groups); 
    print(f"\n{title} ({len(groups)} groups)\n{'algorithm':17}{'wins':>5}{'mean size/raw':>14}{'gap to best':>12}{'mean removed%':>14}{'search s':>9}{'no-pass':>8}")
    for n in sorted(S,key=lambda n:-win[n]):
        rs=[r for r in groups if ok(r,n)]
        gap=mean([ratio(r['algos'][n])-min(ratio(r['algos'][m]) for m in S if ok(r,m)) for r in rs])
        print(f"{n:17}{win[n]:5}{mean([ratio(r['algos'][n]) for r in rs]):14.3f}{gap:12.3f}{mean([r['algos'][n]['removed'] for r in rs]):14.1f}{mean([r['algos'][n]['seconds'] for r in rs]):9.1f}{sum(1 for r in rs if r['algos'][n].get('setting') is None):8}")
    return win
first=[r for r in recs if all(ok(r,n) for n in names)]
table(names,first,"ALL algorithms, groups where all were run")
table(active,full,"ACTIVE algorithms")
def cover(S,groups):
    best=lambda S2: mean([min(ratio(r['algos'][n]) for n in S2 if ok(r,n)) for r in groups])
    allv=best(S); print(f"\ngreedy cover over {len(S)} active, best-of-all mean size/raw {allv:.4f}"); picked=[]
    for _ in range(min(4,len(S))):
        n=min((n for n in S if n not in picked),key=lambda n:best(picked+[n])); picked.append(n)
        print(f"  +{n:16} mean size/raw {best(picked):.4f} (gap to best-of-all {best(picked)-allv:+.4f})")
    return picked
P=cover(active,full) if full else []
# a cut algorithm: would it have won among the groups it ran on?
print("\ncut algorithms vs the best active one on the groups both ran:")
for n in sorted(CUT & set(names)):
    rs=[r for r in recs if ok(r,n) and all(ok(r,m) for m in active)]
    if rs:
        beat=sum(1 for r in rs if r['algos'][n].get('setting') is not None and ratio(r['algos'][n])<min(ratio(r['algos'][m]) for m in active)*0.99)
        print(f"  {n:17} runs {len(rs):3}  smaller than every active one: {beat}")
json.dump(dict(groups=len(recs),complete_active=len(full),greedy=P),open(OUT.replace('.csv','-summary.json'),'w'),indent=1)
