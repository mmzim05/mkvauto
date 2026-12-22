"""By-eye pairs at equal size (#123): raw | default settings | a config, CRF of the config chosen to match the default's
size at the group's chosen CRF (interpolated on its sweep). Usage: config_pairs.py TUNE_DIR CMP_JSON OUT_DIR CONFIG GROUPS_CSV
CONFIG is a name of compareConfigs in screen_real_test.go (given as k=v,k=v here: tune=0,enable-tf=2,enable-qm=1,qm-min=4)"""
import sys, os, json, glob, math, subprocess, cv2, numpy as np
tune, cmp_json, out, cfg, groups = sys.argv[1:6]
cfg_name = sys.argv[6]
extra = [kv.split('=') for kv in cfg.split(',') if kv]
os.makedirs(out + '/w', exist_ok=True)
res = json.load(open(tune + '/tuning.json'))
scene = {s['Group']: s['Scene'] for s in [p for p in res['plans'] if p['Name'] == 'balanced'][0]['Scenes']}
cmp = {g['Group']: g for g in json.load(open(cmp_json))}
def enc(src, crf, extra, dst):
    sp = ':'.join(f'{k}={v}' for k, v in extra)
    a = ['ffmpeg', '-nostdin', '-v', 'error', '-y', '-i', src, '-map', '0:v:0', '-an', '-pix_fmt', 'yuv420p10le', '-c:v', 'libsvtav1',
         '-crf', f'{crf:g}', '-preset', '8'] + (['-svtav1-params', sp] if sp else []) + [dst]
    subprocess.run(a, check=True, capture_output=True)
    return os.path.getsize(dst)
def frame(p, k):
    o = subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-i', p, '-vf', f'select=eq(n\\,{k})', '-frames:v', '1', '-f', 'image2pipe', '-vcodec', 'png', '-'], capture_output=True).stdout
    return cv2.imdecode(np.frombuffer(o, np.uint8), 1)
for g in [int(x) for x in groups.split(',')]:
    c = cmp[g]; sc = scene[g]
    dp = {p['CRF']: p for p in c['Configs']['default']}; target = math.log(dp[c['CRF']]['BytesPerSecond'])
    pts = sorted(c['Configs'][cfg_name], key=lambda p: p['CRF'])
    crf = pts[-1]['CRF']
    for a, b in zip(pts, pts[1:]):
        la, lb = math.log(a['BytesPerSecond']), math.log(b['BytesPerSecond'])
        if lb <= target <= la: crf = a['CRF'] + (b['CRF'] - a['CRF']) * (la - target) / (la - lb); break
    crf = round(crf * 2) / 2
    name = f'scene-{sc:04d}.mkv'
    den = (glob.glob(f'{tune}/ckpt-*/denoised/{name}') or [f'{tune}/clips/{name}'])[0]; raw = f'{tune}/clips/{name}'
    s0 = enc(den, c['CRF'], [], out + '/w/d.mkv'); s1 = enc(den, crf, extra, out + '/w/c.mkv')
    ims = [frame(raw, 24), frame(out + '/w/d.mkv', 24), frame(out + '/w/c.mkv', 24)]
    gr = cv2.cvtColor(ims[0], cv2.COLOR_BGR2GRAY).astype(np.float32); H, W = gr.shape
    hp = gr - cv2.GaussianBlur(gr, (0, 0), 1.0); bs = 64
    hb = hp[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).std(axis=(1, 3)); mb = gr[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs).mean(axis=(1, 3))
    ok = mb > 15; t = np.percentile(hb[ok] if ok.any() else hb, 75)
    idx = np.argwhere(ok & (np.abs(hb - t) == np.abs(hb[ok] - t).min()))[0] if ok.any() else np.array([0, 0])
    x0 = int(min(max(idx[1] * bs + 32 - 240, 0), W - 480)); y0 = int(min(max(idx[0] * bs + 32 - 270, 0), H - 540))
    fn = f'{out}/g{g:03d}_raw_default{c["CRF"]:g}_{cfg_name}{crf:g}.png'
    cv2.imwrite(fn, np.hstack([i[y0:y0 + 540, x0:x0 + 480] for i in ims])); print(fn, 'bytes', s0, s1, flush=True)
