#!/usr/bin/env python3
"""Flow-aligned noise and consistent-detail measure (#123, #125).

usage: denoise_measure.py REF TEST...      (video files, 1920x1080-or-any, decoded by ffmpeg on PATH)
Prints one line per file, REF first: name<TAB>noise<TAB>detail<TAB>coverage<TAB>ghost.

The optical flow between neighbouring frames comes from REF only, so every TEST is aligned the same
way. Pixels kept: forward-backward flow error under 1 px and flow under FAST px. A frame's fine band is
the frame minus a Gaussian of sigma 1. noise = mean((A-B)^2)/2 over aligned neighbours (what two frames
do not share); detail = mean(A*B) (what they share; uncorrelated noise cancels).
"""
import subprocess, sys
import cv2
import numpy as np

FAST = 16.0


def size(path):
    out = subprocess.run(["ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries",
                          "stream=width,height", "-of", "csv=p=0:s=x", path],
                         capture_output=True, check=True).stdout.decode().strip()
    w, h = out.split("x")
    return int(w), int(h)


def frames(path):
    w, h = size(path)
    raw = subprocess.run(["ffmpeg", "-v", "error", "-i", path, "-an", "-vf", "format=gray",
                          "-f", "rawvideo", "-"], capture_output=True, check=True).stdout
    a = np.frombuffer(raw, np.uint8)
    n = a.size // (w * h)
    return a[:n * w * h].reshape(n, h, w)


def band(f):
    f = f.astype(np.float32)
    return f - cv2.GaussianBlur(f, (0, 0), 1.0)


def warp(img, flow):
    h, w = img.shape
    gx, gy = np.meshgrid(np.arange(w, dtype=np.float32), np.arange(h, dtype=np.float32))
    return cv2.remap(img, gx + flow[..., 0], gy + flow[..., 1], cv2.INTER_LINEAR,
                     borderMode=cv2.BORDER_REPLICATE)


def masks(src):
    dis = cv2.DISOpticalFlow_create(cv2.DISOPTICAL_FLOW_PRESET_MEDIUM)
    out = []
    for t in range(len(src) - 1):
        f = dis.calc(src[t], src[t + 1], None)
        g = dis.calc(src[t + 1], src[t], None)
        back = np.stack([warp(g[..., 0], f), warp(g[..., 1], f)], -1)
        ok = (np.linalg.norm(f + back, axis=-1) < 1.0) & (np.linalg.norm(f, axis=-1) < FAST)
        out.append((f, ok, g))
    return out


GHOST_MOVE = 3.0    # raw neighbour differs this much from the frame (grey levels): something moved here
GHOST_ALIGNED = 2.0  # but the flow-warped neighbour agrees: the motion is real and tracked


def lp(f):
    """Noise-free view for the ghost check: faint trails are well below the grain."""
    return cv2.GaussianBlur(f.astype(np.float32), (0, 0), 2.0)


def ghost(ref, test, fm):
    """Temporal ghosting: how far the test frame was pulled toward the UNALIGNED neighbour frames.

    A denoiser that averages frames without following the motion (atadenoise, a temporal hqdn3d) leaves
    trails and doubled edges: its change to the frame (test - ref) points along (neighbour - ref) where
    the neighbour differs only because things moved. Where the flow is trusted and the neighbour,
    warped along the flow, agrees with the frame, a spatial or motion-compensated denoiser leaves
    test - ref uncorrelated with that difference. Returns the share of the neighbour difference
    that leaked in (0 = none, 1 = the frame became the neighbour), over those pixels."""
    num = den = 0.0
    for t, (f, ok, _) in enumerate(fm):
        r = lp(ref[t])
        res = lp(test[t]) - r
        for nb in (t + 1,):
            n = lp(ref[nb])
            wn = warp(n, f)
            sel = ok & (np.abs(n - r) > GHOST_MOVE) & (np.abs(wn - r) < GHOST_ALIGNED)
            if sel.any():
                d = (n - r)[sel]
                num += (res[sel] * d).sum()
                den += (d * d).sum()
        if t > 0:
            n = lp(ref[t - 1])
            wn = warp(n, fm[t - 1][2])
            sel = ok & (np.abs(n - r) > GHOST_MOVE) & (np.abs(wn - r) < GHOST_ALIGNED)
            if sel.any():
                d = (n - r)[sel]
                num += (res[sel] * d).sum()
                den += (d * d).sum()
    return num / den if den > 0 else 0.0


def stats(fr, fm):
    noise = detail = count = 0.0
    for t, (f, ok, _) in enumerate(fm):
        a = band(fr[t])
        b = band(warp(fr[t + 1].astype(np.float32), f))
        noise += (((a - b) ** 2)[ok]).sum() / 2
        detail += ((a * b)[ok]).sum()
        count += ok.sum()
    return noise / max(count, 1), detail / max(count, 1), count / (len(fm) * fr.shape[1] * fr.shape[2])


if __name__ == "__main__" and sys.argv[1] == "--serve":
    # REF's flow once, then one TEST path per input line: one output line each
    ref = frames(sys.argv[2])
    if len(ref) < 2:
        sys.exit("need at least 2 frames")
    fm = masks(ref)
    n, d, cov = stats(ref, fm)
    print(f"{sys.argv[2]}\t{n:.6f}\t{d:.6f}\t{cov:.4f}\t0", flush=True)
    for line in sys.stdin:
        path = line.strip()
        if path:
            t = frames(path)[:len(ref)]
            n, d, _ = stats(t, fm)
            print(f"{path}\t{n:.6f}\t{d:.6f}\t{cov:.4f}\t{ghost(ref, t, fm):.5f}", flush=True)
elif __name__ == "__main__":
    ref = frames(sys.argv[1])
    if len(ref) < 2:
        sys.exit("need at least 2 frames")
    fm = masks(ref)
    n, d, cov = stats(ref, fm)
    print(f"{sys.argv[1]}\t{n:.6f}\t{d:.6f}\t{cov:.4f}\t0", flush=True)
    for path in sys.argv[2:]:
        t = frames(path)[:len(ref)]
        n, d, _ = stats(t, fm)
        print(f"{path}\t{n:.6f}\t{d:.6f}\t{cov:.4f}\t{ghost(ref, t, fm):.5f}", flush=True)
