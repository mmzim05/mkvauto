"""Every denoise candidate on every HA2 group (#125): the strongest setting that keeps >= 95% of the
flow-aligned detail (rough steps up, then 3 bisections), its noise removed, time, and the size of a
quick fixed-CRF encode of the denoised excerpt. One json per group in dev/bench/ai-denoise/bench/.
usage: dn_bench.py WORKERS [group ids...]"""
import sys, os, json, subprocess, time, shutil, multiprocessing as mp
H=os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../dev'); AI=H+'/bench/ai-denoise'; PY=H+'/venv/bin/python'; OUT=AI+'/bench2'   # bench/ is the run without the ghosting check, kept
env=dict(os.environ, PATH=H+'/bin/ffmpeg:'+os.environ['PATH'])
KEPT=95.0; MAXGHOST=0.05
VKF='vulkan'; 
def f_hq(s): return ('ff',f'hqdn3d={s:g}:{0.75*s:g}:{1.5*s:g}:{1.5*s:g}')
def f_fft(s): return ('ff',f'fftdnoiz=sigma={s:g}')
def f_nl(s): return ('ff',f'nlmeans=s={s:g}:p=5:r=7')
def f_hqt(s): return ('ff',f'hqdn3d=0:0:{s:g}:{s:g}')
def f_ata(s): a=0.02*s; b=0.04*s; return ('ff',f'atadenoise=0a={a:g}:0b={b:g}:1a={a:g}:1b={b:g}:2a={a:g}:2b={b:g}:s=9')
def f_vag(s): return ('ff',f'vaguedenoiser=threshold={s:g}')
def f_bm(s): return ('ff',f'bm3d=sigma={s:g}:block=8:bstep=4:group=1')
def f_bm8(s): return ('ff',f'bm3d=sigma={s:g}:block=8:bstep=4:group=8')
def f_dct(s): return ('ff',f'dctdnoiz=s={s:g}')
def f_vk(s): return ('vk',f'format=yuv444p16le,hwupload,nlmeans_vulkan=s={s:g},hwdownload,format=yuv444p16le,format=yuv420p')
def f_ocl(s): return ('ocl',f'format=yuv420p,hwupload,nlmeans_opencl=s={s:g},hwdownload,format=yuv420p')
def f_dr(s): return ('ai',('drunet',s))
def f_fd(s): return ('ai',('fastdvdnet',s))
ALGOS={ # name: (builder, lo, hi, device)
 'hqdn3d':(f_hq,0.5,16,'cpu'),'fftdnoiz':(f_fft,0.05,16,'cpu'),'nlmeans_p5r7':(f_nl,1,8,'cpu'),
 'hqdn3d_temporal':(f_hqt,0.5,16,'cpu'),'atadenoise':(f_ata,0.5,8,'cpu'),'vaguedenoiser':(f_vag,0.5,20,'cpu'),
 'bm3d':(f_bm,0.5,16,'cpu'),'bm3d_group8':(f_bm8,0.5,16,'cpu'),'dctdnoiz':(f_dct,1,16,'cpu'),
 'nlmeans_vulkan':(f_vk,1,8,'gpu'),'nlmeans_opencl':(f_ocl,1,8,'gpu'),'drunet':(f_dr,1,30,'gpu'),'fastdvdnet':(f_fd,1,30,'gpu')}
def make(kind,arg,ex,o):
    if kind=='ff': cmd=['ffmpeg','-nostdin','-v','error','-y','-i',ex,'-map','0:v:0','-an','-vf',arg,'-c:v','ffv1','-level','3',o]
    elif kind=='vk': cmd=['ffmpeg','-nostdin','-v','error','-y','-init_hw_device','vulkan=vk','-filter_hw_device','vk','-i',ex,'-map','0:v:0','-an','-vf',arg,'-c:v','ffv1','-level','3',o]
    elif kind=='ocl': cmd=['ffmpeg','-nostdin','-v','error','-y','-init_hw_device','opencl=ocl','-filter_hw_device','ocl','-i',ex,'-map','0:v:0','-an','-vf',arg,'-c:v','ffv1','-level','3',o]
    else: cmd=[PY,AI+'/ai_denoise.py',arg[0],f'{arg[1]:g}',ex,o]
    r=subprocess.run(cmd,capture_output=True,text=True,env=env)
    if r.returncode: raise RuntimeError(r.stderr[-200:])
def size_of(path,tmp):
    subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-i',path,'-an','-pix_fmt','yuv420p10le','-c:v','libsvtav1','-crf','30','-preset','10',tmp],check=True,env=env,capture_output=True)
    return os.path.getsize(tmp)
def group(args):
    g,sc,names=args
    res_path=f'{OUT}/group-{g}.json'
    done=json.load(open(res_path)) if os.path.exists(res_path) else {}
    todo=[n for n in names if n not in done.get('algos',{})]
    if not todo: return g
    w=f'{OUT}/w{g}'; os.makedirs(w,exist_ok=True)
    clip=f'{H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=env))
    ex=f'{w}/ex.mkv'
    subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=env)
    p=subprocess.Popen([PY,'-I',AI+'/denoise_measure.py','--serve',ex],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True,env=env)
    ref=p.stdout.readline().split('\t'); rn,rd=float(ref[1]),float(ref[2])
    rec=done or dict(group=g,scene=sc,algos={})
    if 'raw_size' not in rec: rec['raw_size']=size_of(ex,w+'/s.mkv')
    def variant(name,s):
        builder=ALGOS[name][0]; kind,arg=builder(s); o=f'{w}/v.mkv'; t=time.time()
        make(kind,arg,ex,o); td=time.time()-t
        p.stdin.write(o+'\n'); p.stdin.flush(); l=p.stdout.readline().split('\t')
        return round((1-float(l[1])/rn)*100,1), round(float(l[2])/rd*100,1), td, float(l[4])
    for name in todo:
        builder,lo,hi,dev=ALGOS[name]; t0=time.time(); pts=[]
        try:
            # rough: five geometric steps up, stop at the first that fails; then three bisections
            import math
            grid=[lo*(hi/lo)**(i/4) for i in range(5)]
            ok=None; fail=None
            for s in grid:
                r,k,td,gh=variant(name,s); pts.append((s,r,k,td))
                if k>=KEPT and gh<=MAXGHOST: ok=(s,r,k)
                else: fail=s; break
            if ok and fail:
                a,b=ok[0],fail
                for _ in range(3):
                    m=(a+b)/2; r,k,td,gh=variant(name,m); pts.append((m,r,k,td))
                    if k>=KEPT and gh<=MAXGHOST: a=m; ok=(m,r,k)
                    else: b=m
            total=time.time()-t0
            if ok:
                kind,arg=builder(ok[0]); o=f'{w}/final.mkv'; make(kind,arg,ex,o)
                sz=size_of(o,w+'/s.mkv')
                rec['algos'][name]=dict(setting=round(ok[0],3),removed=ok[1],kept=ok[2],seconds=round(total,1),variants=len(pts),per_variant=round(sum(x[3] for x in pts)/len(pts),2),size=sz,size_ratio=round(sz/rec['raw_size'],3))
            else:
                rec['algos'][name]=dict(setting=None,removed=0,kept=100,seconds=round(total,1),variants=len(pts),note='fails the criterion at the weakest setting')
        except Exception as e:
            rec['algos'][name]=dict(error=str(e)[:200])
        json.dump(rec,open(res_path,'w'),indent=1)
        print(g,name,rec['algos'][name],flush=True)
    p.stdin.close(); p.wait(); shutil.rmtree(w,ignore_errors=True)
    return g
if __name__=='__main__':
    workers=int(sys.argv[1]); only=[int(x) for x in sys.argv[2:]]
    os.makedirs(OUT,exist_ok=True)
    G=json.load(open(H+'/runs/ha2/balanced/ha2/groups.json'))
    # cut on the owner's order after the size-winner table showed no wins; their saved results stay
    REMOVED={'bm3d','bm3d_group8','drunet','fftdnoiz','vaguedenoiser','dctdnoiz'}
    names=[n for n in ALGOS if n not in REMOVED]
    jobs=[(x['id'],x['scenes'][0],names) for x in G if not only or x['id'] in only]
    with mp.Pool(workers) as pool:
        for g in pool.imap_unordered(group,jobs): print('group done',g,flush=True)
