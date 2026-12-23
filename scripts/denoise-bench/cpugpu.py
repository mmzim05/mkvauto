"""CPU path (hqdn3d + CPU nlmeans) vs GPU path (hqdn3d + nlmeans_vulkan) on the subset groups: pick, encode at the same CRF, metrics vs the raw excerpt."""
import sys,os,json,subprocess,re,time,cv2,numpy as np
sys.path.insert(0,os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../internal/profile'))
import dn_bench as B
D=B.AI+'/bench3'; OUT=B.H+'/pairs/ha2/cpu-vs-gpu-nlmeans'; os.makedirs(OUT,exist_ok=True)
sub=json.load(open(B.H+'/runs/ha2/balanced/ha2/subset.json'))['groups']; G={x['id']:x['scenes'][0] for x in json.load(open(B.H+'/runs/ha2/balanced/ha2/groups.json'))}
ratio=lambda a:a['size_ratio'] if a.get('setting') is not None else 1.0
FF=B.H+'/bin/ffmpeg/ffmpeg'
def enc(src,out,crf=30):
    t=time.time(); subprocess.run([FF,'-nostdin','-v','error','-y','-i',src,'-an','-pix_fmt','yuv420p10le','-c:v','libsvtav1','-crf',str(crf),'-preset','8',out],check=True,capture_output=True,env=B.env); return time.time()-t
def metrics(ref,test):
    m={}
    r=subprocess.run([FF,'-nostdin','-hide_banner','-i',test,'-i',ref,'-lavfi','[0:v]format=yuv420p10le[t];[1:v]format=yuv420p10le[r];[t][r]libvmaf=feature=name=cambi:n_threads=8','-f','null','-'],capture_output=True,text=True,env=B.env).stderr
    x=re.search(r'VMAF score: ([\d.]+)',r); m['vmaf']=float(x[1]) if x else None
    r=subprocess.run([FF,'-nostdin','-hide_banner','-i',test,'-i',ref,'-lavfi','[0:v]format=yuv420p10le[t];[1:v]format=yuv420p10le[r];[t][r]xpsnr','-f','null','-'],capture_output=True,text=True,env=B.env).stderr
    x=re.search(r'XPSNR y: ([\d.]+)\s+XPSNR u: ([\d.]+)\s+XPSNR v: ([\d.]+)',r); m['xpsnr_y']=float(x[1]) if x else None
    return m
rows=[]
for g in sub:
    a=json.load(open(f'{D}/group-{g}.json'))['algos']; sc=G[g]
    clip=f'{B.H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'; w=OUT+'/w'; os.makedirs(w,exist_ok=True)
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=B.env))
    ex=w+'/ex.mkv'; subprocess.run([FF,'-nostdin','-v','error','-y','-ss',str(max(0,(d-1.5)/2)),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=B.env)
    rawenc=w+'/raw.ivf'; enc(ex,rawenc); rawsize=os.path.getsize(rawenc); base=metrics(ex,rawenc)
    row=dict(group=g,raw_size=rawsize,raw_vmaf=base['vmaf'],raw_xpsnr=base['xpsnr_y'])
    for path,pair in (('cpu',['hqdn3d','nlmeans_p5r7']),('gpu',['hqdn3d','nlmeans_vulkan'])):
        c=[(ratio(a[n]),a[n]['seconds'],n) for n in pair if a[n].get('setting') is not None]
        if not c: row[path]=dict(algo=None); continue
        r,sec,n=min(c); s=a[n]['setting']
        o=w+'/dn.mkv'; t=time.time(); k,arg=B.ALGOS[n][0](s); B.make(k,arg,ex,o); td=time.time()-t
        e=w+f'/{path}.ivf'; te=enc(o,e); mt=metrics(ex,e)
        row[path]=dict(algo=n,setting=s,removed=a[n]['removed'],kept=a[n]['kept'],size_ratio=round(os.path.getsize(e)/rawsize,3),vmaf=mt['vmaf'],xpsnr_y=mt['xpsnr_y'],search_s=a[n]['seconds'],denoise_s=round(td,1),encode_s=round(te,1))
        fr=lambda p:cv2.imdecode(np.frombuffer(subprocess.run([FF,'-nostdin','-v','error','-i',p,'-vf','select=eq(n\\,18)','-frames:v','1','-f','image2pipe','-vcodec','png','-'],capture_output=True,env=B.env).stdout,np.uint8),1)
        row[path]['_img']=fr(o)
    ra=fr(ex)
    if row['cpu'].get('algo') and row['gpu'].get('algo'):
        gr=cv2.cvtColor(ra,cv2.COLOR_BGR2GRAY).astype(np.float32); H,W=gr.shape
        hp=gr-cv2.GaussianBlur(gr,(0,0),1.0); bs=64
        hb=hp[:H//bs*bs,:W//bs*bs].reshape(H//bs,bs,W//bs,bs).std(axis=(1,3)); mb=gr[:H//bs*bs,:W//bs*bs].reshape(H//bs,bs,W//bs,bs).mean(axis=(1,3))
        ok=mb>15; t=np.percentile(hb[ok] if ok.any() else hb,75); idx=np.argwhere(ok&(np.abs(hb-t)==np.abs(hb[ok]-t).min()))[0] if ok.any() else np.array([0,0])
        x0=int(min(max(idx[1]*bs+32-213,0),W-427)); y0=int(min(max(idx[0]*bs+32-360,0),H-720))
        cv2.imwrite(f'{OUT}/g{g:03d}_raw_cpu-{row["cpu"]["algo"]}_gpu-{row["gpu"]["algo"]}.png',np.hstack([ra[y0:y0+720,x0:x0+427],row['cpu']['_img'][y0:y0+720,x0:x0+427],row['gpu']['_img'][y0:y0+720,x0:x0+427]]))
    for p in ('cpu','gpu'): row[p].pop('_img',None)
    rows.append(row); print(json.dumps(row),flush=True)
json.dump(rows,open(OUT+'/result.json','w'),indent=1)
