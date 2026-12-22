"""Fixed small subset of groups for developing a tuning phase (#123).

usage: subset.py TUNE_DIR [N=12] [pinned group ids...]
Picks N groups that cover the film's scene types: farthest-point sampling over the groups'
fingerprints (histogram and statistics vectors from the scene pass), starting from the group with
most footage, so grain-heavy, soft, dark, flat, motion and text scenes are all represented. The ids
given after N are known problem groups, always included. Writes TUNE_DIR/subset.json; the same list
is reused by every phase, then widened (25, 60, all) only once the subset is stable."""
import json, sys, os
import numpy as np
d=sys.argv[1]; n=int(sys.argv[2]) if len(sys.argv)>2 else 12; pins=[int(x) for x in sys.argv[3:]]
G=json.load(open(d+'/groups.json')); S={s['id']:s for s in json.load(open(d+'/scenes.json'))}
V=np.array([g['fingerprint']['vec'] for g in G],float); V=(V-V.mean(0))/(V.std(0)+1e-9)
dur={g['id']:sum(S[i]['end']-S[i]['start'] for i in g['scenes']) for g in G}
ids=[g['id'] for g in G]
pick=[ids.index(p) for p in pins if p in ids] or [max(range(len(G)),key=lambda i:dur[ids[i]])]
while len(pick)<n:
    dist=np.min([np.linalg.norm(V-V[p],axis=1) for p in pick],axis=0)
    pick.append(int(np.argmax(dist)))
out=dict(n=n,groups=sorted(ids[i] for i in pick),pinned=pins,method='farthest-point sampling over group fingerprints')
json.dump(out,open(d+'/subset.json','w'),indent=1); print(out)
