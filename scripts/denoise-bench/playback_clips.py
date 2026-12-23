"""Playback clips of a finished film beside its raw, for judging the grain in motion (#123).

Per scene, from its first frame: SCENE-raw.mkv (lossless) and SCENE-new.mkv (the final's own
stream, copied with its grain table). Both have the same frames; the script checks that.

usage: playback_clips.py RAW FINAL TUNING.json OUTDIR SECONDS SCENE[=name]...
"""
import json
import subprocess
import sys

import numpy as np

FPS = 24000 / 1001


def ff(*args):
    return subprocess.run(['ffmpeg', '-nostdin', '-v', 'error', '-y', *args], capture_output=True, check=True).stdout


def thumbs(path):
    out = ff('-i', path, '-vf', 'format=yuv420p,format=gray,scale=96:54', '-f', 'rawvideo', '-')
    return np.frombuffer(out, np.uint8).reshape(-1, 96 * 54).astype(np.int16)


def main():
    raw, final, tuning, outdir, seconds = sys.argv[1:6]
    with open(tuning) as f:
        scenes = {s['id']: s for s in json.load(f)['scenes']}
    for arg in sys.argv[6:]:
        number, _, name = arg.partition('=')
        scene = scenes[int(number)]
        first, end = round(scene['start'] * FPS), round(scene['end'] * FPS)
        count = min(round(float(seconds) * FPS), end - first)
        at = f'{max(0, (first - 0.25) / FPS):.4f}'
        base = f'{outdir}/s{int(number):03d}' + (f'-{name}' if name else '')
        colour = ['-color_primaries', 'bt709', '-color_trc', 'bt709', '-colorspace', 'bt709', '-color_range', 'tv']
        ff('-ss', at, '-i', raw, '-map', '0:v:0', '-frames:v', str(count), '-c:v', 'libx264', '-preset', 'fast', '-qp', '0',
           *colour, base + '-raw.mkv')
        # a scene starts on a key frame: the copy starts there, not before it
        ff('-ss', f'{(first + 0.5) / FPS:.4f}', '-i', final, '-map', '0:v:0', '-frames:v', str(count), '-c', 'copy', base + '-new.mkv')
        a, b = thumbs(base + '-raw.mkv'), thumbs(base + '-new.mkv')
        if len(a) != len(b):
            sys.exit(f'{base}: {len(a)} raw frames, {len(b)} new')
        off = [k for k in range(2, len(a) - 2) if np.argmin([np.abs(a[k + d] - b[k]).mean() for d in range(-2, 3)]) != 2]
        print(f'{base}: {len(a)} frames, {len(off)} nearer to a neighbour, mean difference {np.abs(a - b).mean():.2f}')


if __name__ == '__main__':
    main()
