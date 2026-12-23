"""Group-count minimisation on saved data (#124/#125).
Units = the film's 123 groups, each represented by its leader's clip and its bench result (hqdn3d + nlmeans_vulkan, the shipping pair).
A clustering merges units; the merged group takes the leader's pick (algorithm, setting); every absorbed unit is evaluated at that
pick on its own clip: detail kept, ghosting, size of a quick encode vs the unit's own best. Results are cached."""
import sys, os, json, math, subprocess, itertools, multiprocessing as mp
sys.path.insert(0,os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../internal/profile'))
import dn_bench as B
BACK=float(os.environ.get('BACKOFF','1.0')); D=B.AI+'/bench3'; CACHE=B.AI+'/grouptest-cache.json'; SHIP=['hqdn3d','nlmeans_vulkan']
G=json.load(open(B.H+'/runs/ha2/balanced/ha2/groups.json')); ids=[g['id'] for g in G]; scene={g['id']:g['scenes'][0] for g in G}
FP={g['id']:g['fingerprint'] for g in G}
def dist(a,b): return 0.5*sum(abs(x-y) for x,y in zip(a['hist'],b['hist']))+0.5*sum(abs(x-y) for x,y in zip(a['vec'],b['vec']))/7
R={i:json.load(open(f'{D}/group-{i}.json')) for i in ids}
ratio=lambda a:a['size_ratio'] if a.get('setting') is not None else 1.0
def shared(i):  # the pick a merged group hands its members: the leader's, backed off
    r,a,s=own(i); return a,(None if s is None else round(max(B.ALGOS[a][1],s*BACK),3))
def own(i):  # (ratio, algo, setting) of the unit's own best among the shipping pair
    c=[(ratio(R[i]['algos'][n]),n,R[i]['algos'][n].get('setting')) for n in SHIP]; return min(c,key=lambda x:x[0])
NOISE={}
def evaluate(args):
    member,tests=args
    sc=scene[member]; clip=f'{B.H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'; w=f'{B.AI}/gt{member}'; os.makedirs(w,exist_ok=True)
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=B.env))
    ex=w+'/ex.mkv'; subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=B.env)
    p=subprocess.Popen([B.PY,'-I',B.AI+'/denoise_measure.py','--serve',ex],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True,env=B.env)
    ref=p.stdout.readline().split('\t'); rn,rd=float(ref[1]),float(ref[2]); out={'ref':[rn,rd]}
    raw=B.size_of(ex,w+'/s.mkv')
    for algo,s in tests:
        o=w+'/v.mkv'; k,a=B.ALGOS[algo][0](s); B.make(k,a,ex,o)
        p.stdin.write(o+'\n'); p.stdin.flush(); l=p.stdout.readline().split('\t')
        out[f'{algo}|{s}']=dict(removed=round((1-float(l[1])/rn)*100,1),kept=round(float(l[2])/rd*100,1),ghost=float(l[4]),size=B.size_of(o,w+'/s.mkv')/raw)
    p.stdin.close(); p.wait()
    import shutil; shutil.rmtree(w,ignore_errors=True); return member,out
def cluster_fp(T,noise_tol=None):
    groups=[]  # list of [leader, members...]
    for i in ids:
        for g in groups:
            if dist(FP[g[0]],FP[i])<T and (noise_tol is None or abs(math.log(NOISE[i]/NOISE[g[0]]))<noise_tol): g.append(i); break
        else: groups.append([i])
    return groups
def cluster_result(x):
    groups=[]
    for i in ids:
        a,s=own(i)[1:]
        for g in groups:
            b,t=own(g[0])[1:]
            if a==b and s is not None and t is not None and abs(math.log(s/t))<x: g.append(i); break
        else: groups.append([i])
    return groups
if __name__=='__main__':
    cache=json.load(open(CACHE)) if os.path.exists(CACHE) else {}
    # noise level of every unit (reference measure), needed for the noise-aware clustering
    need=[i for i in ids if str(i) not in cache or 'ref' not in cache[str(i)]]
    if need:
        with mp.Pool(6) as pool:
            for m,o in pool.imap_unordered(evaluate,[(i,[]) for i in need]): cache.setdefault(str(m),{}).update(o)
        json.dump(cache,open(CACHE,'w'))
    for i in ids: NOISE[i]=max(cache[str(i)]['ref'][0],1e-6)
    sets={}
    for T in (0.15,0.2,0.25,0.3,0.4,0.5): sets[f'fp<{T}']=cluster_fp(T)
    for T in (0.25,0.3,0.4):
        for y in (0.15,0.3): sets[f'fp<{T}+noise<{y}']=cluster_fp(T,y)
    for x in (0.1,0.2): sets[f'result(same algo, setting within {x})']=cluster_result(x)
    todo={}
    for name,gs in sets.items():
        for g in gs:
            a,s=shared(g[0])
            for m in g[1:]:
                if s is not None and f'{a}|{s}' not in cache.get(str(m),{}): todo.setdefault(m,set()).add((a,s))
    print('evaluations needed:',sum(len(v) for v in todo.values()),flush=True)
    with mp.Pool(6) as pool:
        for m,o in pool.imap_unordered(evaluate,[(m,sorted(t)) for m,t in todo.items()]):
            cache.setdefault(str(m),{}).update(o); json.dump(cache,open(CACHE,'w')); print('member',m,len(o),flush=True)
    rows=[]
    for name,gs in sets.items():
        fail=0; loss=[]; nm=0; fl=[]
        for g in gs:
            a,s=shared(g[0])
            for m in g[1:]:
                nm+=1; own_r=own(m)[0]
                if s is None: fl.append(m); fail+=1; continue   # leader's best is "no denoise": members would be left raw
                e=cache[str(m)].get(f'{a}|{s}')
                if e is None: continue
                if e['kept']<95 or e['ghost']>0.05: fail+=1; fl.append(m)
                else: loss.append(e['size']-own_r)
        rows.append(dict(clustering=name,groups=len(gs),members=nm,failing=fail,mean_size_loss=round(sum(loss)/max(len(loss),1),4),worst_loss=round(max(loss,default=0),3),failing_units=fl))
    json.dump(rows,open(B.AI+'/grouptest-result%s.json'%(os.environ.get('BACKOFF','')) ,'w'),indent=1)
    base=sum(own(i)[0] for i in ids)/len(ids)
    print('own-best mean size over units',round(base,4))
    for r in rows: print(f"{r['clustering']:42} groups {r['groups']:4}  failing {r['failing']:3}/{r['members']:3}  mean loss (passing) {r['mean_size_loss']:.4f}  worst {r['worst_loss']}")
