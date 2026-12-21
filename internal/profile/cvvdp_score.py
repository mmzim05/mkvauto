"""ColorVideoVDP of a distorted clip against its reference: prints the JOD.
Usage: cvvdp_score.py REF DIST MAXFRAMES   (MAXFRAMES 0: every frame; on CPU a frame takes ~0.7 s)
Uses the GPU when torch finds one."""
import sys
import cv2
import numpy as np
import torch
import pycvvdp


def frames(path, limit):
    cap = cv2.VideoCapture(path)
    out = []
    while limit <= 0 or len(out) < limit:
        ok, f = cap.read()
        if not ok:
            break
        out.append(cv2.cvtColor(f, cv2.COLOR_BGR2RGB))
    fps = cap.get(cv2.CAP_PROP_FPS) or 24.0
    return np.stack(out), fps


ref_path, dist_path, limit = sys.argv[1], sys.argv[2], int(sys.argv[3])
ref, fps = frames(ref_path, limit)
dist, _ = frames(dist_path, limit)
n = min(len(ref), len(dist))
if n == 0:
    sys.exit("no frames")
device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
metric = pycvvdp.cvvdp(display_name="standard_fhd", device=device)
jod, _ = metric.predict(dist[:n], ref[:n], dim_order="FHWC", frames_per_second=fps)
print(float(jod))
