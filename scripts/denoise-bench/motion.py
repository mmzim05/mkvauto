import sys,os,json,subprocess,multiprocessing as mp
sys.path.insert(0,os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../internal/profile'))
import dn_bench as B, denoise_measure as M, numpy as np
G=json.load(open(B.H+'/runs/ha2/balanced/ha2/groups.json'))
def one(g):
    sc=g['scenes'][0]; clip=f'{B.H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'; w=f'{B.AI}/mot{g["id"]}'; os.makedirs(w,exist_ok=True)
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=B.env))
    ex=w+'/ex.mkv'; subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=B.env)
    ref=M.frames(ex); fm=M.masks(ref); tot=0; mv=0
    for t,(f,ok,_) in enumerate(fm):
        r=M.lp(ref[t]); n=M.lp(ref[t+1]); wn=M.warp(n,f)
        sel=ok&(np.abs(n-r)>M.GHOST_MOVE)&(np.abs(wn-r)<M.GHOST_ALIGNED); mv+=sel.sum(); tot+=sel.size
    import shutil; shutil.rmtree(w)
    return g['id'], mv/tot
if __name__=='__main__':
    with mp.Pool(8) as p: res=dict(p.map(one,G))
    json.dump(res,open(B.AI+'/motion.json','w'))
    print({k:round(v,4) for k,v in res.items() if k in (121,57,114)})
