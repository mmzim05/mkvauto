"""Candidate floor metrics for visible smoothing (#123): encode a group's denoised leader clip at several CRFs and, on
sampled frames, compare tile by tile (64x64, luma) the detail left in the encode with the clip's own detail:
 mean / p10 / p5 of the per-tile kept share of high-pass energy (tiles with real detail only), in two bands (fine sigma 1, mid sigma 2).
Usage: tile_detail.py TUNE_DIR GROUP:CRF,CRF;GROUP:CRF,... (encoder setup from tuning.json)"""
import sys, os, json, glob, subprocess, tempfile, cv2, numpy as np
tune = sys.argv[1]; res = json.load(open(tune + '/tuning.json')); es = res.get('encoder') or {}
sp = ':'.join(f'{k}={v}' for k, v in sorted((es.get('extra') or {}).items()))
scene = {s['Group']: s['Scene'] for s in [p for p in res['plans'] if p['Name'] == 'balanced'][0]['Scenes']}
def frames(p, n=6):
    cap = cv2.VideoCapture(p); N = int(cap.get(cv2.CAP_PROP_FRAME_COUNT)); out = []
    for k in np.linspace(2, max(N - 3, 2), n).astype(int):
        cap.set(cv2.CAP_PROP_POS_FRAMES, int(k)); ok, f = cap.read()
        if ok: out.append(cv2.cvtColor(f, cv2.COLOR_BGR2GRAY).astype(np.float32))
    return out
def band(g, s):
    return g - cv2.GaussianBlur(g, (0, 0), s)
def tiles(a, bs=64):
    H, W = a.shape; return a[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).std(axis=(1, 3))
def metrics(ref, enc):
    out = {}
    for name, s in (('fine', 1.0), ('mid', 2.0)):
        kept = []
        for r, e in zip(ref, enc):
            tr, te = tiles(band(r, s)), tiles(band(e, s)); m = tr > np.percentile(tr, 50)  # the detailed half of the tiles
            kept += list(np.minimum(te[m] / tr[m], 1.0))
        k = np.array(kept); out[name] = (k.mean(), np.percentile(k, 10), np.percentile(k, 5))
    return out
for spec in sys.argv[2].split(';'):
    g, crfs = spec.split(':'); g = int(g); name = f'scene-{scene[g]:04d}.mkv'
    den = (glob.glob(f'{tune}/ckpt-*/denoised/{name}') or [f'{tune}/clips/{name}'])[0]; ref = frames(den)
    for c in crfs.split(','):
        d = tempfile.mkdtemp(); dst = d + '/e.mkv'
        subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-y', '-i', den, '-map', '0:v:0', '-an', '-pix_fmt', 'yuv420p10le', '-c:v', 'libsvtav1',
                        '-preset', str(es.get('preset') or 8), '-crf', c] + (['-svtav1-params', sp] if sp else []) + [dst], check=True, capture_output=True)
        m = metrics(ref, frames(dst))
        print(f'g{g} crf {c}: ' + '  '.join(f'{b} mean {v[0]:.3f} p10 {v[1]:.3f} p5 {v[2]:.3f}' for b, v in m.items()), flush=True)
