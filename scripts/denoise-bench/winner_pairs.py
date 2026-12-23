"""By-eye pairs of the size winners (#125): raw | denoised crops at 1:1 for the groups each algorithm wins."""
import sys, os, json, glob, subprocess, cv2, numpy as np
sys.path.insert(0,os.path.dirname(os.path.abspath(__file__)))
import dn_bench as B
H=B.H; OUT=H+'/pairs/ha2/size-winners'; os.makedirs(OUT,exist_ok=True)
recs=[json.load(open(f)) for f in sorted(glob.glob(B.OUT+'/group-*.json'))]
act=['atadenoise','fastdvdnet','hqdn3d','hqdn3d_temporal','nlmeans_opencl','nlmeans_p5r7','nlmeans_vulkan']
def ratio(a): return a['size_ratio'] if a.get('setting') is not None else 1.0
wins={n:[] for n in act}
for r in recs:
    if not all(n in r['algos'] and 'error' not in r['algos'][n] for n in act): continue
    c=[(ratio(r['algos'][n]),r['algos'][n]['seconds'],n) for n in act if r['algos'][n].get('setting') is not None]
    if not c: continue
    m=min(x[0] for x in c); w=min((x for x in c if x[0]<=m*1.01),key=lambda x:x[1])[2]
    others=min(ratio(r['algos'][n]) for n in act if n!=w)
    wins[w].append((others-ratio(r['algos'][w]),r['group'],r['scene']))
def frame(p,k):
    o=subprocess.run([B.H+'/bin/ffmpeg/ffmpeg','-nostdin','-v','error','-i',p,'-vf',f'select=eq(n\\,{k})','-frames:v','1','-f','image2pipe','-vcodec','png','-'],capture_output=True,env=B.env).stdout
    return cv2.imdecode(np.frombuffer(o,np.uint8),1)
meta=[]
for n in act:
    ws=sorted(wins[n],reverse=True)
    pick=ws[:1]+ws[len(ws)//2:len(ws)//2+1] if len(ws)>1 else ws
    for gap,g,sc in pick:
        r=[x for x in recs if x['group']==g][0]; a=r['algos'][n]
        clip=f'{B.H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'; w=f'{OUT}/w'; os.makedirs(w,exist_ok=True)
        d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=B.env))
        ex=f'{w}/ex.mkv'
        subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=B.env)
        o=f'{w}/dn.mkv'; kind,arg=B.ALGOS[n][0](a['setting']); B.make(kind,arg,ex,o)
        ra,rb=frame(ex,18),frame(o,18)
        gr=cv2.cvtColor(ra,cv2.COLOR_BGR2GRAY).astype(np.float32); Hh,W=gr.shape
        hp=gr-cv2.GaussianBlur(gr,(0,0),1.0); bs=64
        hb=hp[:Hh//bs*bs,:W//bs*bs].reshape(Hh//bs,bs,W//bs,bs).std(axis=(1,3)); mb=gr[:Hh//bs*bs,:W//bs*bs].reshape(Hh//bs,bs,W//bs,bs).mean(axis=(1,3))
        ok=mb>15; t=np.percentile(hb[ok] if ok.any() else hb,75)
        idx=np.argwhere(ok&(np.abs(hb-t)==np.abs(hb[ok]-t).min()))[0] if ok.any() else np.array([0,0])
        x0=int(min(max(idx[1]*bs+32-320,0),W-640)); y0=int(min(max(idx[0]*bs+32-360,0),Hh-720))
        fn=f'{OUT}/{n}_g{g:03d}_scene{sc}_s{a["setting"]:.2f}_size{a["size_ratio"]}_removes{a["removed"]}.png'
        cv2.imwrite(fn,np.hstack([ra[y0:y0+720,x0:x0+640],rb[y0:y0+720,x0:x0+640]]))
        meta.append(dict(algo=n,group=g,scene=sc,setting=a['setting'],size_ratio=a['size_ratio'],removed=a['removed'],kept=a['kept'],margin=round(gap,3),file=os.path.basename(fn)))
        print(fn,flush=True)
json.dump(meta,open(OUT+'/pairs.json','w'),indent=1)
