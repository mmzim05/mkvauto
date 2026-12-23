"""Calibrate the ghost check on a small set: ghost value + the hottest crop (raw | denoised) per case."""
import sys, os, json, random, subprocess, cv2, numpy as np
sys.path.insert(0,os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../internal/profile'))
import dn_bench as B, denoise_measure as M
OUT=B.H+'/pairs/ha2/ghost-calibration'; os.makedirs(OUT,exist_ok=True)
G=json.load(open(B.H+'/runs/ha2/balanced/ha2/groups.json')); scene={x['id']:x['scenes'][0] for x in G}
known=[('atadenoise',121),('atadenoise',57),('nlmeans_vulkan',112),('nlmeans_vulkan',62),('hqdn3d',78),('hqdn3d',105),('hqdn3d_temporal',75),('hqdn3d_temporal',66),('fastdvdnet',118),('fastdvdnet',10)]
random.seed(7); rnd=random.sample([g for g in scene if g not in (121,57,112,62,78,105,75,66,118,10)],12)
cases=known+[(a,g) for g in rnd for a in ('atadenoise','hqdn3d_temporal','hqdn3d','nlmeans_vulkan','fastdvdnet')]
rows=[]
def hot(ref,test,fm):
    acc=np.zeros(ref[0].shape,np.float32); t=len(fm)//2
    f,ok,_=fm[t]; r=M.lp(ref[t]); res=M.lp(test[t])-r; n=M.lp(ref[t+1]); wn=M.warp(n,f)
    sel=ok&(np.abs(n-r)>M.GHOST_MOVE)&(np.abs(wn-r)<M.GHOST_ALIGNED)
    acc=np.where(sel,res*(n-r),0).astype(np.float32)
    s=cv2.boxFilter(acc,-1,(160,160),normalize=False)
    y,x=np.unravel_index(np.argmax(s),s.shape); return y,x,t
for algo,g in cases:
    sc=scene[g]; rec=json.load(open(f'{B.AI}/bench/group-{g}.json'))['algos'].get(algo)
    if not rec or rec.get('setting') is None: continue
    clip=f'{B.H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'; w=OUT+'/w'; os.makedirs(w,exist_ok=True)
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=B.env))
    ex=w+'/ex.mkv'; subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=B.env)
    o=w+'/dn.mkv'; k,a=B.ALGOS[algo][0](rec['setting']); B.make(k,a,ex,o)
    ref=M.frames(ex); t=M.frames(o)[:len(ref)]; fm=M.masks(ref)
    gh=M.ghost(ref,t,fm); y,x,fi=hot(ref,t,fm)
    y0=int(min(max(y-180,0),ref[0].shape[0]-360)); x0=int(min(max(x-160,0),ref[0].shape[1]-320))
    fn=f'{OUT}/{algo}_g{g:03d}_ghost{gh:.3f}.png'
    pr=lambda p:cv2.imdecode(np.frombuffer(subprocess.run([B.H+'/bin/ffmpeg/ffmpeg','-nostdin','-v','error','-i',p,'-vf',f'select=eq(n\\,{fi})','-frames:v','1','-f','image2pipe','-vcodec','png','-'],capture_output=True,env=B.env).stdout,np.uint8),1)
    cv2.imwrite(fn,np.hstack([pr(ex)[y0:y0+360,x0:x0+320],pr(o)[y0:y0+360,x0:x0+320]]))
    rows.append(dict(algo=algo,group=g,setting=rec['setting'],removed=rec['removed'],ghost=round(gh,4),file=os.path.basename(fn))); print(rows[-1],flush=True)
json.dump(rows,open(OUT+'/cal.json','w'),indent=1)
