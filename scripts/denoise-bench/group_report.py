"""Per-group report of a tuning (#123): scenes, footage, CRF per preset, the plan's size per group (the sweep's bytes per
second at the chosen CRF, by footage) against the raw film's video bytes over the same scenes.
Usage: group_report.py TUNE_DIR RAW_FILM [tuning.json name]   (writes a Markdown table to stdout)"""
import sys, json, math, subprocess, collections
tune, film = sys.argv[1], sys.argv[2]; res = json.load(open(f"{tune}/{sys.argv[3] if len(sys.argv) > 3 else 'tuning.json'}"))
sw = {s['Group']: sorted(s['Points'], key=lambda p: p['CRF']) for s in res['sweeps']}
def bps(g, c):
    p = sw[g]; xs = [q['CRF'] for q in p]; ys = [math.log(q['BytesPerSecond']) for q in p]
    i = 0 if c <= xs[0] else (len(xs) - 2 if c >= xs[-1] else max(j for j in range(len(xs) - 1) if xs[j] <= c))
    return math.exp(ys[i] + (c - xs[i]) / (xs[i + 1] - xs[i]) * (ys[i + 1] - ys[i]))
scenes = {s['id']: s for s in json.load(open(f'{tune}/scenes.json'))}
plans = {p['Name']: p for p in res['plans']}
groups = collections.OrderedDict()
for s in plans['balanced']['Scenes']:
    groups.setdefault(s['Group'], []).append(s)
def raw_bytes(a, b):  # video packets of the raw film between a and b seconds
    out = subprocess.run(['ffprobe', '-v', 'error', '-select_streams', 'v:0', '-read_intervals', f'{a}%{b}', '-show_entries', 'packet=pts_time,size', '-of', 'csv=p=0', film], capture_output=True, text=True).stdout
    return sum(int(l.split(',')[1]) for l in out.splitlines() if l.count(',') == 1 and a <= float(l.split(',')[0] or -1) < b)
crf = {n: {s['Group']: s['CRF'] for s in p['Scenes']} for n, p in plans.items()}
tot = collections.Counter()
print('| group | scenes | seconds | CRF q / b / s | balanced MB | raw MB | balanced / raw |\n|---|---|---|---|---|---|---|')
for g, ss in sorted(groups.items(), key=lambda x: -sum(s['Seconds'] for s in x[1])):
    sec = sum(s['Seconds'] for s in ss); raw = sum(raw_bytes(scenes[s['Scene']]['start'], scenes[s['Scene']]['end']) for s in ss)
    enc = {n: bps(g, crf[n][g]) * sec for n in crf}; tot['raw'] += raw; tot['sec'] += sec
    for n in enc: tot[n] += enc[n]
    print(f"| {g} | {len(ss)} | {sec:.0f} | {crf['quality'][g]} / {crf['balanced'][g]} / {crf['saver'][g]} | {enc['balanced'] / 1e6:.1f} | {raw / 1e6:.1f} | {enc['balanced'] / max(raw, 1):.2f} |", flush=True)
print(f"\nall: {tot['sec']:.0f} s, raw video {tot['raw'] / 1e9:.2f} GB; quality {tot['quality'] / 1e9:.2f} GB ({tot['quality'] / tot['raw']:.2f}), balanced {tot['balanced'] / 1e9:.2f} GB ({tot['balanced'] / tot['raw']:.2f}), saver {tot['saver'] / 1e9:.2f} GB ({tot['saver'] / tot['raw']:.2f})")
