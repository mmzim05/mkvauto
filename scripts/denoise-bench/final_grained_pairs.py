"""By-eye pairs of a finished film against its raw, with the film grain applied (#123, #132).

The final is decoded the way a player shows it: libdav1d with film grain synthesis
on (its default). Both sides are converted to RGB as BT.709, limited range. Each spot gives two PNGs: the full frames side by side
(raw | final, 1:1 pixels) and a 640x720 1:1 crop of each around the most detailed
tile, also side by side. A third value per spot, the mean absolute difference of
blurred thumbnails, shows the two frames are the same picture.

usage: final_grained_pairs.py RAW FINAL OUTDIR  (spots below: label, seconds)
"""
import subprocess
import sys

import cv2
import numpy as np

SPOTS = [
    ('g13_face_s241', 3789.0),
    ('g115_flat_face_wall_s377', 6865.5),
    ('g116_face_closeup_s380', 6887.8),
    ('g4001_face_s184', 2904.0),
    ('g4001_face_s73', 1347.0),
    ('g62_tv_scanlines_s215', 3331.6),
    ('g120_dark_grainy_s386', 6930.3),
    ('g57_dark_face_s116', 1972.4),
    ('g92_dark_dialogue_s253', 4271.0),
    ('g26_fog_sky_s49', 980.8),
    ('g4_warm_interior_s269', 4702.0),
    ('g11_s15', 349.3),
    ('g7_s224', 3453.2),
    ('g121_paper_text_s387', 6937.5),
]


def frame(path, at, decoder=None):
    cmd = ['ffmpeg', '-nostdin', '-v', 'error']
    if decoder:
        cmd += ['-c:v', decoder]
    # both sides through the same conversion, from 10-bit: BT.709, limited range.
    # swscale takes another path for 8-bit input; the raw alone came out
    # +1 level in blue and red that way, which the pairs showed as a cast.
    # (an untagged stream decodes as BT.601 by default: redder skin, #133)
    cmd += ['-ss', f'{at:.3f}', '-i', path, '-map', '0:v:0', '-frames:v', '1',
            '-vf', 'format=yuv420p10le,scale=in_color_matrix=bt709:in_range=tv:out_range=pc,format=bgr24',
            '-f', 'rawvideo', '-']
    out = subprocess.run(cmd, capture_output=True, check=True).stdout
    return np.frombuffer(out, np.uint8).reshape(1080, 1920, 3)


def detailed_crop(img, w=640, h=720):
    g = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY).astype(np.float32)
    hp = np.abs(g - cv2.GaussianBlur(g, (0, 0), 2))
    best, at = -1, (0, 0)
    for y in range(0, 1080 - h + 1, 60):
        for x in range(0, 1920 - w + 1, 80):
            v = float(hp[y:y + h, x:x + w].mean())
            if v > best:
                best, at = v, (x, y)
    return at


def main():
    raw, final, out = sys.argv[1:4]
    for label, at in SPOTS:
        r = frame(raw, at)
        f = frame(final, at, 'libdav1d')
        small = lambda i: cv2.GaussianBlur(cv2.resize(i, (240, 135), interpolation=cv2.INTER_AREA), (0, 0), 2).astype(float)
        same = np.abs(small(r) - small(f)).mean()
        cv2.imwrite(f'{out}/{label}_full.png', np.hstack([r, f]))
        x, y = detailed_crop(r)
        cv2.imwrite(f'{out}/{label}_crop.png', np.hstack([r[y:y + 720, x:x + 640], f[y:y + 720, x:x + 640]]))
        print(f'{label} t={at} crop=({x},{y}) thumb-diff={same:.2f}', flush=True)


if __name__ == '__main__':
    main()
