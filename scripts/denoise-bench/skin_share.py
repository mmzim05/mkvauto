"""Share of skin-tone pixels in lit, moderately saturated areas of the leader clips (#123), per group: a content test for
the faces that nothing masks. Usage: skin_share.py TUNE_DIR > skin.json"""
import sys, json, cv2, numpy as np
tune = sys.argv[1]; groups = json.load(open(tune + '/groups.json')); scenes = {s['id']: s for s in json.load(open(tune + '/scenes.json'))}
out = {}
for g in groups:
    cap = cv2.VideoCapture(f"{tune}/{scenes[g['scenes'][0]]['clip']}"); N = int(cap.get(cv2.CAP_PROP_FRAME_COUNT)); v = []
    for k in np.linspace(2, max(N - 3, 2), 4).astype(int):
        cap.set(cv2.CAP_PROP_POS_FRAMES, int(k)); ok, f = cap.read()
        if not ok: continue
        y = cv2.cvtColor(f, cv2.COLOR_BGR2YCrCb); Y, Cr, Cb = y[..., 0], y[..., 1], y[..., 2]
        m = (Cr > 135) & (Cr < 173) & (Cb > 85) & (Cb < 127) & (Y > 40)
        v.append(float(m.mean()))
    out[g['id']] = float(np.mean(v))
print(json.dumps(out))
