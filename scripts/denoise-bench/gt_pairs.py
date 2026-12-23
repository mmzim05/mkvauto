import sys,os,json,subprocess,cv2,numpy as np
sys.path.insert(0,os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../internal/profile'))
import group_test as T, dn_bench as B
c=json.load(open(T.CACHE))
for i in T.ids: T.NOISE[i]=max(c[str(i)]['ref'][0],1e-6)
gs=T.cluster_fp(0.2); rows=[]
for g in gs:
    a,s=T.shared(g[0])
    for m in g[1:]:
        e=c[str(m)].get(f'{a}|{s}')
        if e: rows.append((m,g[0],a,s,e,T.own(m)))
fail=sorted([r for r in rows if r[4]['kept']<95 or r[4]['ghost']>0.05],key=lambda r:r[4]['kept'])
ok=sorted([r for r in rows if r not in fail],key=lambda r:r[4]['size']-r[5][0])
pick=[('worst-detail',fail[0]),('failing-2',fail[len(fail)//2]),('worst-size-loss-passing',ok[-1]),('typical-pass-1',ok[len(ok)//2]),('typical-pass-2',ok[len(ok)//3])]
OUT=B.H+'/pairs/ha2/grouping-test'; os.makedirs(OUT,exist_ok=True); meta=[]
for label,(m,l,a,s,e,own) in pick:
    sc=T.scene[m]; clip=f'{B.H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'; w=OUT+'/w'; os.makedirs(w,exist_ok=True)
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=B.env))
    ex=w+'/ex.mkv'; subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=B.env)
    o=w+'/dn.mkv'; k,arg=B.ALGOS[a][0](s); B.make(k,arg,ex,o)
    fr=lambda p:cv2.imdecode(np.frombuffer(subprocess.run([B.H+'/bin/ffmpeg/ffmpeg','-nostdin','-v','error','-i',p,'-vf','select=eq(n\\,18)','-frames:v','1','-f','image2pipe','-vcodec','png','-'],capture_output=True,env=B.env).stdout,np.uint8),1)
    ra,rb=fr(ex),fr(o); gr=cv2.cvtColor(ra,cv2.COLOR_BGR2GRAY).astype(np.float32); H,W=gr.shape
    hp=gr-cv2.GaussianBlur(gr,(0,0),1.0); bs=64
    hb=hp[:H//bs*bs,:W//bs*bs].reshape(H//bs,bs,W//bs,bs).std(axis=(1,3)); mb=gr[:H//bs*bs,:W//bs*bs].reshape(H//bs,bs,W//bs,bs).mean(axis=(1,3))
    ok_=mb>15; t=np.percentile(hb[ok_] if ok_.any() else hb,75); idx=np.argwhere(ok_&(np.abs(hb-t)==np.abs(hb[ok_]-t).min()))[0] if ok_.any() else np.array([0,0])
    x0=int(min(max(idx[1]*bs+32-320,0),W-640)); y0=int(min(max(idx[0]*bs+32-360,0),H-720))
    fn=f'{OUT}/{label}_member{m}_leader{l}_{a}_s{s}_kept{e["kept"]}_ghost{e["ghost"]:.3f}_size{e["size"]:.2f}vs{own[0]:.2f}.png'
    cv2.imwrite(fn,np.hstack([ra[y0:y0+720,x0:x0+640],rb[y0:y0+720,x0:x0+640]])); print(os.path.basename(fn),flush=True)
