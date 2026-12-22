"""By-eye pairs of group members that miss the strict 95% (#95): raw | denoised with the group's choice, 1:1 crops, for the
member nearest each target of detail kept at the leader's strength. Usage: member_pairs.py TUNE_DIR GRID.json GROUP OUT_DIR [targets: 0.92,0.90]
Only hqdn3d groups (the filter is rebuilt from its setting)."""
import sys, os, json, subprocess, cv2, numpy as np
tune, grid, group, out = sys.argv[1:5]; targets = [float(x) for x in (sys.argv[5] if len(sys.argv) > 5 else '0.92,0.90').split(',')]
os.makedirs(out, exist_ok=True)
G = [g for g in json.load(open(grid)) if g['Group'] == int(group)][0]
groups = {g['id']: g for g in json.load(open(tune + '/groups.json'))}; scenes = {s['id']: s for s in json.load(open(tune + '/scenes.json'))}
memo = json.load(open(f'{tune}/denoise-search/group-{group}.json'))['choice']
assert memo['denoiser'] == 'hqdn3d', memo['denoiser']
s = memo['setting']; filt = f'hqdn3d={s:g}:{0.75 * s:g}:{1.5 * s:g}:{1.5 * s:g}'
ids = groups[int(group)]['scenes']
def frame(p, k, vf=None):
    a = ['ffmpeg', '-nostdin', '-v', 'error', '-i', p] + (['-vf', vf + f',select=eq(n\\,{k})'] if vf else ['-vf', f'select=eq(n\\,{k})']) + ['-frames:v', '1', '-f', 'image2pipe', '-vcodec', 'png', '-']
    return cv2.imdecode(np.frombuffer(subprocess.run(a, capture_output=True).stdout, np.uint8), 1)
done = set()
for t in targets:
    best = min(range(1, len(G['Members'])), key=lambda i: abs(G['Members'][i][0]['Kept'] - t) + (1 if i in done else 0)); done.add(best)
    kept = G['Members'][best][0]['Kept']; clip = f"{tune}/{scenes[ids[best]]['clip']}"
    a, b = frame(clip, 24), frame(clip, 24, filt)
    gr = cv2.cvtColor(a, cv2.COLOR_BGR2GRAY).astype(np.float32); H, W = gr.shape
    hp = gr - cv2.GaussianBlur(gr, (0, 0), 1.0); bs = 64
    hb = hp[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).std(axis=(1, 3)); mb = gr[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).mean(axis=(1, 3))
    ok = mb > 15; q = np.percentile(hb[ok] if ok.any() else hb, 90)  # the busiest area: where lost detail shows
    idx = np.argwhere(ok & (np.abs(hb - q) == np.abs(hb[ok] - q).min()))[0] if ok.any() else np.array([0, 0])
    x0 = int(min(max(idx[1] * bs + 32 - 320, 0), W - 640)); y0 = int(min(max(idx[0] * bs + 32 - 270, 0), H - 540))
    fn = f'{out}/g{group}_scene{ids[best]}_kept{kept:.3f}.png'
    cv2.imwrite(fn, np.hstack([a[y0:y0 + 540, x0:x0 + 640], b[y0:y0 + 540, x0:x0 + 640]])); print(fn, filt)
