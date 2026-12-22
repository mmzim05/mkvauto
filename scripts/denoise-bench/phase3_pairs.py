"""By-eye pairs of phase 3 (#123): raw | the denoised clip encoded at the group's chosen CRF, 640x720 crops at 1:1.
Usage: phase3_pairs.py TUNE_DIR OUT_DIR [preset] [tuning file name]  (TUNE_DIR holds tuning.json and ckpt-*/denoised/;
of several denoised copies of a scene the newest is the run's: older ones are from earlier settings)"""
import sys, os, json, glob, subprocess, cv2, numpy as np
tune, out = sys.argv[1], sys.argv[2]; preset = sys.argv[3] if len(sys.argv) > 3 else 'balanced'
os.makedirs(out + '/w', exist_ok=True)
res = json.load(open(tune + '/' + (sys.argv[4] if len(sys.argv) > 4 else 'tuning.json')))
plan = [p for p in res['plans'] if p['Name'] == preset][0]
seen = set(); meta = []
def frame(p, k):
    o = subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-i', p, '-vf', f'select=eq(n\\,{k})', '-frames:v', '1',
                        '-f', 'image2pipe', '-vcodec', 'png', '-'], capture_output=True).stdout
    return cv2.imdecode(np.frombuffer(o, np.uint8), 1)
for s in plan['Scenes']:
    g, sc, crf = s['Group'], s['Scene'], s['CRF']
    if g in seen: continue
    seen.add(g)
    raw = f'{tune}/clips/scene-{sc:04d}.mkv'
    den = glob.glob(f'{tune}/ckpt-*/denoised/scene-{sc:04d}.mkv')
    den = max(den, key=os.path.getmtime) if den else raw  # no denoise chosen: the raw clip itself
    d = float(subprocess.check_output(['ffprobe', '-v', 'error', '-show_entries', 'format=duration', '-of', 'csv=p=0', raw]))
    ss = str(max(0, (d - 1.5) / 2)); w = out + '/w'
    ex, enc = f'{w}/ex.mkv', f'{w}/enc.mkv'
    subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-y', '-ss', ss, '-i', raw, '-map', '0:v:0', '-an', '-frames:v', '36', '-c:v', 'ffv1', ex], check=True)
    es = res.get('encoder') or {}
    sp = ':'.join(f'{k}={v}' for k, v in sorted((es.get('extra') or {}).items()))
    subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-y', '-ss', ss, '-i', den, '-map', '0:v:0', '-an', '-frames:v', '36',
                    '-pix_fmt', 'yuv420p10le', '-c:v', 'libsvtav1', '-preset', str(es.get('preset') or 8), '-crf', str(crf)]
                   + (['-svtav1-params', sp] if sp else []) + [enc], check=True, capture_output=True)
    sz = os.path.getsize(enc)
    ra, rb = frame(ex, 18), frame(enc, 18)
    gr = cv2.cvtColor(ra, cv2.COLOR_BGR2GRAY).astype(np.float32); H, W = gr.shape
    hp = gr - cv2.GaussianBlur(gr, (0, 0), 1.0); bs = 64
    hb = hp[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).std(axis=(1, 3))
    mb = gr[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).mean(axis=(1, 3))
    ok = mb > 15; t = np.percentile(hb[ok] if ok.any() else hb, 75)
    idx = np.argwhere(ok & (np.abs(hb - t) == np.abs(hb[ok] - t).min()))[0] if ok.any() else np.array([0, 0])
    x0 = int(min(max(idx[1] * bs + 32 - 320, 0), W - 640)); y0 = int(min(max(idx[0] * bs + 32 - 360, 0), H - 720))
    fn = f'{out}/g{g:03d}_scene{sc}_crf{crf}_{preset}.png'
    cv2.imwrite(fn, np.hstack([ra[y0:y0 + 720, x0:x0 + 640], rb[y0:y0 + 720, x0:x0 + 640]]))
    meta.append(dict(group=g, scene=sc, crf=crf, denoised=den != raw, encode_bytes=sz, file=os.path.basename(fn)))
    print(fn, flush=True)
json.dump(meta, open(out + '/pairs.json', 'w'), indent=1)
