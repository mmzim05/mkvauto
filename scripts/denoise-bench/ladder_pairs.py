"""By-eye labelling of smoothing (#123): per group, raw | denoised clip encoded at each CRF of a ladder, 1:1 crop at the
busiest detailed area (same crop each). Usage: ladder_pairs.py TUNE_DIR OUT_DIR GROUPS(comma) CRFS(comma)"""
import sys, os, json, glob, subprocess, cv2, numpy as np
tune, out, gl, cl = sys.argv[1:5]; os.makedirs(out + '/w', exist_ok=True)
res = json.load(open(tune + '/tuning.json')); es = res.get('encoder') or {}
sp = ':'.join(f'{k}={v}' for k, v in sorted((es.get('extra') or {}).items()))
groups = {g['id']: g for g in json.load(open(tune + '/groups.json'))}; scenes = {s['id']: s for s in json.load(open(tune + '/scenes.json'))}
def frame(p, k):
    o = subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-i', p, '-vf', f'select=eq(n\\,{k})', '-frames:v', '1', '-f', 'image2pipe', '-vcodec', 'png', '-'], capture_output=True).stdout
    return cv2.imdecode(np.frombuffer(o, np.uint8), 1)
for g in [int(x) for x in gl.split(',')]:
    sc = groups[g]['scenes'][0]; name = f'scene-{sc:04d}.mkv'; raw = f"{tune}/{scenes[sc]['clip']}"
    den = (glob.glob(f'{tune}/ckpt-*/denoised/{name}') or [raw])[0]
    n = int(subprocess.check_output(['ffprobe', '-v', 'error', '-count_packets', '-select_streams', 'v:0', '-show_entries', 'stream=nb_read_packets', '-of', 'csv=p=0', raw])); k = min(24, n // 2)
    ims = [frame(raw, k)]; sizes = []
    for c in cl.split(','):
        dst = f'{out}/w/e.mkv'
        subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-y', '-i', den, '-map', '0:v:0', '-an', '-pix_fmt', 'yuv420p10le', '-c:v', 'libsvtav1', '-preset', str(es.get('preset') or 8), '-crf', c] + (['-svtav1-params', sp] if sp else []) + [dst], check=True, capture_output=True)
        ims.append(frame(dst, k)); sizes.append(os.path.getsize(dst))
    gr = cv2.cvtColor(ims[0], cv2.COLOR_BGR2GRAY).astype(np.float32); H, W = gr.shape; bs = 64
    hp = gr - cv2.GaussianBlur(gr, (0, 0), 1.0)
    hb = hp[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).std(axis=(1, 3)); mb = gr[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).mean(axis=(1, 3))
    ok = mb > 25; t = np.percentile(hb[ok] if ok.any() else hb, 75)
    idx = np.argwhere(ok & (np.abs(hb - t) == np.abs(hb[ok] - t).min()))[0] if ok.any() else np.array([0, 0])
    x0 = int(min(max(idx[1] * bs + 32 - 240, 0), W - 480)); y0 = int(min(max(idx[0] * bs + 32 - 200, 0), H - 400))
    fn = f'{out}/g{g:03d}.png'; cv2.imwrite(fn, np.hstack([i[y0:y0 + 400, x0:x0 + 480] for i in ims])); print(fn, 'crfs', cl, 'bytes', sizes, flush=True)
