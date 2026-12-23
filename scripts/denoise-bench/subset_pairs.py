"""Pairs for the subset groups: the winner among the shortlist at its settings (raw | denoised, 1:1 crop at the most textured block)."""
import sys,os,json,subprocess,cv2,numpy as np
sys.path.insert(0,os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../internal/profile'))
import dn_bench as B
SL=['hqdn3d','nlmeans_vulkan','fastdvdnet']; D=B.AI+'/bench3'; OUT=B.H+'/pairs/ha2/shortlist-subset'; os.makedirs(OUT,exist_ok=True)
sub=json.load(open(B.H+'/runs/ha2/balanced/ha2/subset.json'))['groups']; G={x['id']:x['scenes'][0] for x in json.load(open(B.H+'/runs/ha2/balanced/ha2/groups.json'))}
ratio=lambda a:a['size_ratio'] if a.get('setting') is not None else 1.0
meta=[]
for g in sub:
    a=json.load(open(f'{D}/group-{g}.json'))['algos']; c=[(ratio(a[n]),n) for n in SL if a[n].get('setting') is not None]
    if not c: print(g,'no shortlist pass'); continue
    r,n=min(c); sc=G[g]; clip=f'{B.H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'; w=OUT+'/w'; os.makedirs(w,exist_ok=True)
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=B.env))
    ex=w+'/ex.mkv'; subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=B.env)
    o=w+'/dn.mkv'; k,arg=B.ALGOS[n][0](a[n]['setting']); B.make(k,arg,ex,o)
    fr=lambda p:cv2.imdecode(np.frombuffer(subprocess.run([B.H+'/bin/ffmpeg/ffmpeg','-nostdin','-v','error','-i',p,'-vf','select=eq(n\\,18)','-frames:v','1','-f','image2pipe','-vcodec','png','-'],capture_output=True,env=B.env).stdout,np.uint8),1)
    ra,rb=fr(ex),fr(o); gr=cv2.cvtColor(ra,cv2.COLOR_BGR2GRAY).astype(np.float32); H,W=gr.shape
    hp=gr-cv2.GaussianBlur(gr,(0,0),1.0); bs=64
    hb=hp[:H//bs*bs,:W//bs*bs].reshape(H//bs,bs,W//bs,bs).std(axis=(1,3)); mb=gr[:H//bs*bs,:W//bs*bs].reshape(H//bs,bs,W//bs,bs).mean(axis=(1,3))
    ok=mb>15; t=np.percentile(hb[ok] if ok.any() else hb,75); idx=np.argwhere(ok&(np.abs(hb-t)==np.abs(hb[ok]-t).min()))[0] if ok.any() else np.array([0,0])
    x0=int(min(max(idx[1]*bs+32-320,0),W-640)); y0=int(min(max(idx[0]*bs+32-360,0),H-720))
    fn=f'{OUT}/g{g:03d}_{n}_s{a[n]["setting"]:.2f}_size{a[n]["size_ratio"]}_removes{a[n]["removed"]}.png'; cv2.imwrite(fn,np.hstack([ra[y0:y0+720,x0:x0+640],rb[y0:y0+720,x0:x0+640]]))
    meta.append(dict(group=g,algo=n,setting=a[n]['setting'],size=a[n]['size_ratio'],removed=a[n]['removed'],file=os.path.basename(fn))); print(meta[-1],flush=True)
json.dump(meta,open(OUT+'/pairs.json','w'),indent=1)
