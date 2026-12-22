"""Ways to keep every member of a denoise group at >= 95% detail (#95, #123), from TestGroupStrengthGrid output.
Usage: member_options.py GRID.json... [--film-groups 123 --film-members 266]
Per group: scenes measured at several strengths (shares of noise removed) of the leader's denoiser; the leader's quick-encode size
at each. A member that fails at the group's strength leaves and is denoised alone at its own best strength (found by
interpolating its kept(share); size from the leader's size curve: a proxy, exact for the leader only). The group's total
size over 'every scene alone' is the loss; ejected members each cost one more sweep and grain pass."""
import sys, json, glob
import numpy as np
args = sys.argv[1:]
film_groups, film_members = 123, 266
if '--film-groups' in args:
    i = args.index('--film-groups'); film_groups = int(args[i + 1]); del args[i:i + 2]
if '--film-members' in args:
    i = args.index('--film-members'); film_members = int(args[i + 1]); del args[i:i + 2]
KEEP, GHOST = 0.95, 0.05
groups = []
for f in args:
    groups += json.load(open(f))
def curve(g, i, key):  # scene i's value at each share, shares ascending
    sh = np.array(g['Shares']); order = np.argsort(sh)
    v = np.array([c[key] for c in g['Members'][i]]); return sh[order], v[order]
def at(g, i, key, s):
    sh, v = curve(g, i, key); return float(np.interp(s, sh, v))
def size_at(g, s):
    sh = np.array(g['Shares']); o = np.argsort(sh); return float(np.interp(s, sh[o], np.array(g['Sizes'])[o]))
def own_best(g, i, keep=KEEP):  # highest share where scene i still passes
    sh, kept = curve(g, i, 'Kept'); _, gh = curve(g, i, 'Ghost')
    ok = (kept >= keep) & (gh <= GHOST)
    if not ok.any(): return sh[0] - 0.05
    j = int(np.where(ok)[0].max())
    if j + 1 < len(sh):  # crossing to the next share
        k0, k1 = kept[j], kept[j + 1]
        if k0 > k1 and k1 < keep: return float(sh[j] + (sh[j + 1] - sh[j]) * (k0 - keep) / (k0 - k1))
    return float(sh[j])
def evaluate(g, s, keep=KEEP):
    n = len(g['Members']); ej = 0; total = 0.0; alone = 0.0
    for i in range(n):
        own = own_best(g, i, keep); alone += size_at(g, max(own, g['Shares'][-1] if False else own))
        passes = at(g, i, 'Kept', s) >= keep and at(g, i, 'Ghost', s) <= GHOST
        if i and not passes: ej += 1
        total += size_at(g, s) if (passes or i == 0) else size_at(g, own)
    return ej, total, alone
def options(g):
    s0 = g['Share0']; sh = sorted(g['Shares']); fine = np.linspace(sh[0], max(sh[-1], s0), 120)
    out = {}
    out['now (leader at 95%)'] = s0
    for m in (0.96, 0.97, 0.98):  # (c) leader margin
        lk = [(at(g, 0, 'Kept', s), s) for s in fine]
        cand = [s for k, s in lk if k >= m]
        out[f'(c) leader margin {int(m * 100)}%'] = max(cand) if cand else sh[0]
    good = [s for s in fine if s <= s0 and evaluate(g, s)[0] == 0]
    out['(e) group strength lowered until all pass'] = max(good) if good else sh[0]
    # (e3) lowest ejections with at most 3% size loss against every scene alone
    best = None
    for s in fine[fine <= s0]:
        ej, tot, al = evaluate(g, s)
        if tot / al - 1 <= 0.03 and (best is None or (ej, -s) < (best[0], -best[1])): best = (ej, s)
    out['(e3) lowered, <= 3% size loss, rest ejected'] = best[1] if best else s0
    return out
def bands(g, tol):
    """(f) members that fail at the leader's strength are regrouped: sorted by their own best strength, a band holds the
    scenes whose size at the band's lowest strength is within tol of their own. Returns (number of bands, size loss share)."""
    s0 = g['Share0']; own = sorted((own_best(g, i) for i in range(len(g['Members'])) if own_best(g, i) < s0 - 1e-6), reverse=True)
    n = 0; i = 0; tot = alone = 0.0
    while i < len(own):
        top = own[i]; j = i
        while j + 1 < len(own) and size_at(g, own[j + 1]) / size_at(g, top) <= 1 + tol: j += 1
        low = own[j]; n += 1
        for k in range(i, j + 1): tot += size_at(g, low); alone += size_at(g, own[k])
        i = j + 1
    return n, tot, alone
res = {}
nm = sum(len(g['Members']) - 1 for g in groups)
for g in groups:
    for name, s in options(g).items():
        ej, tot, al = evaluate(g, s)
        r = res.setdefault(name, [0, 0.0, 0.0]); r[0] += ej; r[1] += tot; r[2] += al
print(f"{len(groups)} groups, {nm} members measured (groups with a denoiser; strengths in shares of noise removed)")
print(f"{'option':46} {'ejected':>8} {'groups':>7} {'size loss':>9} {'film groups':>12} {'sweeps h':>9}")
for name, (ej, tot, al) in res.items():
    rate = ej / nm; fg = film_groups + rate * film_members
    print(f"{name:46} {ej:3d}/{nm:<4d} {len(groups) + ej:7d} {100 * (tot / al - 1):8.1f}% {fg:12.0f} {fg * 2.5 / 60:9.1f}")
for tol in (0.03, 0.05, 0.08, 0.12, 0.2):
    ex = sum(len(g['Members']) for g in groups) - len(groups)
    nb = tot = alone = 0
    for g in groups:
        n, t, a = bands(g, tol); nb += n; tot += t; alone += a
    base = sum(sum(1 for i in range(len(g['Members'])) if own_best(g, i) < g['Share0'] - 1e-6) for g in groups)
    rate = nb / nm; fg = film_groups + rate * film_members
    print(f"{'(f) failed members regrouped in bands <= %d%% size' % int(tol * 100):46} {'bands':>3}{nb:<5d} {len(groups) + nb:7d} {100 * (tot / max(alone, 1e-9) - 1):8.1f}% {fg:12.0f} {fg * 2.5 / 60:9.1f}")
for tol in (0.92, 0.90):  # numbers only: members at the leader's strength with a looser criterion
    ej = sum(1 for g in groups for i in range(1, len(g['Members']))
             if not (at(g, i, 'Kept', g['Share0']) >= tol and at(g, i, 'Ghost', g['Share0']) <= GHOST))
    rate = ej / nm; fg = film_groups + rate * film_members
    print(f"{'(a/b) members >= %d%% (not adopted)' % int(tol * 100):46} {ej:3d}/{nm:<4d} {len(groups) + ej:7d} {'n/a':>9} {fg:12.0f} {fg * 2.5 / 60:9.1f}")
