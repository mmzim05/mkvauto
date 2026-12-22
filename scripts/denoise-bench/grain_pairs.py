"""By-eye pairs with grain (#123): raw | encode without grain | encode with the grain table, 480x540 crops at 1:1.
Usage: grain_pairs.py TUNE_DIR PREVIEW_DIR   (PREVIEW_DIR from TestGrainPreview: gN-nograin.mkv, gN-grain.mkv)"""
import sys, os, json, glob, re, subprocess, cv2, numpy as np
tune, prev = sys.argv[1], sys.argv[2]
res = json.load(open(tune + '/tuning.json'))
scene = {s['Group']: s['Scene'] for s in [p for p in res['plans'] if p['Name'] == 'balanced'][0]['Scenes']}
def frame(p, k):
    o = subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-i', p, '-vf', f'select=eq(n\\,{k})', '-frames:v', '1',
                        '-f', 'image2pipe', '-vcodec', 'png', '-'], capture_output=True).stdout
    return cv2.imdecode(np.frombuffer(o, np.uint8), 1)
for f in sorted(glob.glob(prev + '/g*-grain.mkv')):
    g = int(re.search(r'/g(\d+)-grain', f).group(1))
    raw = f'{tune}/clips/scene-{scene[g]:04d}.mkv'
    n = int(subprocess.check_output(['ffprobe', '-v', 'error', '-count_packets', '-select_streams', 'v:0', '-show_entries', 'stream=nb_read_packets', '-of', 'csv=p=0', raw]))
    k = min(24, n // 2)
    ims = [frame(raw, k), frame(f[:-len('-grain.mkv')] + '-nograin.mkv', k), frame(f, k)]
    gr = cv2.cvtColor(ims[0], cv2.COLOR_BGR2GRAY).astype(np.float32); H, W = gr.shape
    hp = gr - cv2.GaussianBlur(gr, (0, 0), 1.0); bs = 64
    hb = hp[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).std(axis=(1, 3))
    mb = gr[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).mean(axis=(1, 3))
    ok = mb > 15; t = np.percentile(hb[ok] if ok.any() else hb, 75)
    idx = np.argwhere(ok & (np.abs(hb - t) == np.abs(hb[ok] - t).min()))[0] if ok.any() else np.array([0, 0])
    x0 = int(min(max(idx[1] * bs + 32 - 240, 0), W - 480)); y0 = int(min(max(idx[0] * bs + 32 - 270, 0), H - 540))
    out = f'{prev}/g{g:03d}_raw_nograin_grain.png'
    cv2.imwrite(out, np.hstack([i[y0:y0 + 540, x0:x0 + 480] for i in ims])); print(out)
