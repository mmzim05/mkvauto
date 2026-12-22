"""By-eye test of a floor (#123): raw | the group's clip at the CRF before the floors lifted it | at the CRF after.
Usage: floor_pairs.py TUNE_DIR OUT_DIR GROUP:BEFORE:AFTER ...   (encoder setup from tuning.json)"""
import sys, os, json, glob, subprocess, cv2, numpy as np
tune, out = sys.argv[1], sys.argv[2]; os.makedirs(out + '/w', exist_ok=True)
res = json.load(open(tune + '/tuning.json')); es = res.get('encoder') or {}
sp = ':'.join(f'{k}={v}' for k, v in sorted((es.get('extra') or {}).items()))
scene = {s['Group']: s['Scene'] for s in [p for p in res['plans'] if p['Name'] == 'balanced'][0]['Scenes']}
def enc(src, crf, dst):
    subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-y', '-i', src, '-map', '0:v:0', '-an', '-pix_fmt', 'yuv420p10le', '-c:v', 'libsvtav1',
                    '-preset', str(es.get('preset') or 8), '-crf', str(crf)] + (['-svtav1-params', sp] if sp else []) + [dst], check=True, capture_output=True)
    return os.path.getsize(dst)
def frame(p, k):
    o = subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-i', p, '-vf', f'select=eq(n\\,{k})', '-frames:v', '1', '-f', 'image2pipe', '-vcodec', 'png', '-'], capture_output=True).stdout
    return cv2.imdecode(np.frombuffer(o, np.uint8), 1)
for spec in sys.argv[3:]:
    g, a, b = [int(x) for x in spec.split(':')]; name = f'scene-{scene[g]:04d}.mkv'
    den = (glob.glob(f'{tune}/ckpt-*/denoised/{name}') or [f'{tune}/clips/{name}'])[0]; raw = f'{tune}/clips/{name}'
    sa, sb = enc(den, a, out + '/w/a.mkv'), enc(den, b, out + '/w/b.mkv')
    n = int(subprocess.check_output(['ffprobe', '-v', 'error', '-count_packets', '-select_streams', 'v:0', '-show_entries', 'stream=nb_read_packets', '-of', 'csv=p=0', raw])); k = min(24, n // 2)
    ims = [frame(raw, k), frame(out + '/w/a.mkv', k), frame(out + '/w/b.mkv', k)]
    gr = cv2.cvtColor(ims[0], cv2.COLOR_BGR2GRAY).astype(np.float32); H, W = gr.shape
    hp = gr - cv2.GaussianBlur(gr, (0, 0), 1.0); bs = 64
    hb = hp[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).std(axis=(1, 3)); mb = gr[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).mean(axis=(1, 3))
    ok = mb > 15; t = np.percentile(hb[ok] if ok.any() else hb, 75)
    idx = np.argwhere(ok & (np.abs(hb - t) == np.abs(hb[ok] - t).min()))[0] if ok.any() else np.array([0, 0])
    x0 = int(min(max(idx[1] * bs + 32 - 240, 0), W - 480)); y0 = int(min(max(idx[0] * bs + 32 - 270, 0), H - 540))
    fn = f'{out}/g{g:03d}_raw_crf{a}_crf{b}.png'
    cv2.imwrite(fn, np.hstack([i[y0:y0 + 540, x0:x0 + 480] for i in ims])); print(fn, 'bytes', sa, sb, f'{sb / sa:.2f}x', flush=True)
