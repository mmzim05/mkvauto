"""Per group and whole-film projection of a subset tune (#123, #131).
Usage: projection.py SUBSET_TUNE_DIR FULL_TUNE_DIR RAW_BYTES [preset]
SUBSET_TUNE_DIR has tuning.json (sweeps, plans); FULL_TUNE_DIR has the whole film's groups.json and scenes.json.
Bytes per second at each group's chosen CRF are taken from its sweep (log-linear between the two nearest points)."""
import sys, json, math
sub, full, raw_bytes = sys.argv[1], sys.argv[2], float(sys.argv[3]); preset = sys.argv[4] if len(sys.argv) > 4 else 'balanced'
r = json.load(open(sub + '/tuning.json')); G = json.load(open(full + '/groups.json')); S = {s['id']: s for s in json.load(open(full + '/scenes.json'))}
dur = r['duration']; raw_bps = raw_bytes / dur
plan = [p for p in r['plans'] if p['Name'] == preset][0]
crf = {}
for s in plan['Scenes']: crf.setdefault(s['Group'], s['CRF'])
def at(sw, c):
    pts = sorted(sw['Points'], key=lambda p: p['CRF'])
    for a, b in zip(pts, pts[1:]):
        if a['CRF'] <= c <= b['CRF']:
            t = (c - a['CRF']) / (b['CRF'] - a['CRF'])
            return [math.exp(math.log(a[k]) * (1 - t) + math.log(b[k]) * t) for k in ('BytesPerSecond', 'Seconds')]
    p = min(pts, key=lambda p: abs(p['CRF'] - c)); return [p['BytesPerSecond'], p['Seconds']]
rows = []; tf = tb = tt = 0.0
print(f"{preset}: group scenes footage_s CRF  MB/min  %ofRawRate  enc_s_per_s")
for sw in r['sweeps']:
    g = sw['Group']; grp = [x for x in G if x['id'] == g][0]
    f = sum(S[i]['end'] - S[i]['start'] for i in grp['scenes'])
    bps, sec = at(sw, crf[g]); tf += f; tb += f * bps; tt += f * sec
    print(f"{g:5d} {len(grp['scenes']):4d} {f:8.0f} {crf[g]:3d} {bps * 60 / 1e6:7.1f} {100 * bps / raw_bps:8.1f}% {sec:6.2f}")
    rows.append(bps)
w = tb / tf
print(f"subset groups cover {tf:.0f} s of the film ({100 * tf / dur:.0f}%); footage-weighted mean {w * 8 / 1e6:.2f} Mbit/s = {100 * w / raw_bps:.0f}% of the raw rate ({raw_bps * 8 / 1e6:.1f} Mbit/s)")
print(f"unweighted mean {sum(rows) / len(rows) * 8 / 1e6:.2f} Mbit/s; min {min(rows) * 8 / 1e6:.2f}, max {max(rows) * 8 / 1e6:.2f}")
print(f"projection if the film looked like these groups: {w * dur / 1e9:.1f} GB (raw {raw_bytes / 1e9:.1f} GB), encoder {tt / tf * dur / 3600:.1f} h at the sweep's measured rate (3 jobs side by side on gandalf)")
