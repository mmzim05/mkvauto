"""What masks smoothing (#123): per group, from the leader clip (raw): noise (robust sigma of the high-pass in flat tiles),
edge density, flat share, mean luma. Usage: group_features.py TUNE_DIR > features.json  (needs groups.json, scenes.json)"""
import sys, json, cv2, numpy as np
tune = sys.argv[1]
groups = json.load(open(tune + '/groups.json')); scenes = {s['id']: s for s in json.load(open(tune + '/scenes.json'))}
groups = groups if isinstance(groups, list) else groups.get('groups', groups)
out = {}
for g in groups:
    clip = f"{tune}/{scenes[g['scenes'][0]]['clip']}"; cap = cv2.VideoCapture(clip); N = int(cap.get(cv2.CAP_PROP_FRAME_COUNT)); fs = []
    for k in np.linspace(2, max(N - 3, 2), 4).astype(int):
        cap.set(cv2.CAP_PROP_POS_FRAMES, int(k)); ok, f = cap.read()
        if ok: fs.append(cv2.cvtColor(f, cv2.COLOR_BGR2GRAY).astype(np.float32))
    nz, ed, fl, lu = [], [], [], []
    for a in fs:
        H, W = a.shape; hp = a - cv2.GaussianBlur(a, (0, 0), 1.2); bs = 32
        t = lambda x: x[:H // bs * bs, :W // bs * bs].reshape(H // bs, bs, W // bs, bs)
        lowv = t(cv2.GaussianBlur(a, (0, 0), 2.0)).std(axis=(1, 3)); mean = t(a).mean(axis=(1, 3)); ok = mean > 16
        flat = (lowv < np.percentile(lowv[ok], 30)) & ok
        nz.append(float(np.median(t(hp).std(axis=(1, 3))[flat]))); lu.append(float(a[a > 16].mean()))
        gx = cv2.Sobel(cv2.GaussianBlur(a, (0, 0), 1.0), cv2.CV_32F, 1, 0); gy = cv2.Sobel(cv2.GaussianBlur(a, (0, 0), 1.0), cv2.CV_32F, 0, 1)
        ed.append(float((np.hypot(gx, gy) > 40).mean())); fl.append(float(flat.sum() / ok.sum()))
    out[g['id']] = dict(noise=np.mean(nz), edges=np.mean(ed), flat=np.mean(fl), luma=np.mean(lu), scenes=len(g['scenes']))
print(json.dumps(out, indent=1))
