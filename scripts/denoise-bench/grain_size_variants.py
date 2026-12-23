# HA2 scene 269 (#123): grain size and strength variants for watching in motion. Work files go to scratch/grain-size-s269, clips to pairs/ha2/grain-size-s269.
# Fit the grain's texture (AR lag 3) to raw power minus what the encode keeps, set strengths, make variants of one scene.
import subprocess,numpy as np,cv2,os,sys,json
from scipy import signal
H0=os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../dev/'); RAW=H0+'films/ha2-subset.mkv'; CH=H0+'runs/ha2/balanced-shire/ha2-subset/final/chunk-0269.ivf'
O=H0+'pairs/ha2/grain-size-s269'; S=os.path.dirname(os.path.abspath(__file__)); os.makedirs(O,exist_ok=True)
os.makedirs(S:=H0+'scratch/grain-size-s269',exist_ok=True)
T0,OFF,DUR=4679.625,322*1001/24000,483*1001/24000; STEP=7
FF=H0+'bin/ffmpeg/ffmpeg'
def planes(p,t,off=False):
    a=[FF,'-nostdin','-v','error']+(['-export_side_data','film_grain'] if off else [])+['-ss',f'{t:.4f}','-i',p,'-map','0:v:0','-t',f'{DUR:.4f}','-vf',f'select=not(mod(n\\,{STEP})),format=yuv420p10le','-fps_mode','passthrough','-f','rawvideo','-']
    b=np.frombuffer(subprocess.run(a,capture_output=True,check=True).stdout,np.uint16).reshape(-1,1920*1080*3//2).astype(np.float32); n=len(b); k=1920*1080
    return b[:,:k].reshape(n,1080,1920),b[:,k:k*5//4].reshape(n,540,960),b[:,k*5//4:].reshape(n,540,960)
N=32
yy,xx=np.mgrid[0:N,0:N]; A=np.stack([np.ones(N*N),yy.ravel(),xx.ravel(),(yy**2).ravel(),(xx**2).ravel(),(yy*xx).ravel()],1).astype(float); Q,_=np.linalg.qr(A)
win=np.outer(np.hanning(N+2)[1:-1],np.hanning(N+2)[1:-1]); fr=np.hypot(np.fft.fftfreq(N)[:,None],np.fft.fftfreq(N)[None])
def blocks(F):
    out=[]
    for f in F:
        lo=cv2.GaussianBlur(f,(0,0),4); m=0 if f.shape[0]<1080 else 150
        for y in range(m,f.shape[0]-m-N+1,N):
            for x in range(0,f.shape[1]-N+1,N): out.append(lo[y:y+N,x:x+N].std()<5 and lo[y:y+N,x:x+N].mean()>70)
    return np.array(out)
def cut(F):
    out=[]
    for f in F:
        m=0 if f.shape[0]<1080 else 150
        for y in range(m,f.shape[0]-m-N+1,N):
            for x in range(0,f.shape[1]-N+1,N): out.append(f[y:y+N,x:x+N])
    return np.stack(out)
def det(B): V=B.reshape(len(B),-1).astype(float); return (V-(V@Q)@Q.T).reshape(-1,N,N)
def psd(B): return (np.abs(np.fft.fft2(det(B)*win))**2).mean(0)/(win**2).sum()
bands=[(.03,.08),(.08,.15),(.15,.25),(.25,.35),(.35,.71)]
def bnd(P): return np.array([P[(fr>=a)&(fr<b)].sum()/(N*N) for a,b in bands])
print('decoding'); R=planes(RAW,T0+OFF); E=planes(CH,OFF,True); n=min(len(R[0]),len(E[0]))
mask=[blocks(R[i][:n]) for i in range(3)]; Pr=[psd(cut(R[i][:n])[mask[i]]) for i in range(3)]; Pe=[psd(cut(E[i][:n])[mask[i]]) for i in range(3)]
print('frames',n,'flat blocks',[int(m.sum()) for m in mask])
wac=np.real(np.fft.ifft2(np.abs(np.fft.fft2(win,(2*N,2*N)))**2)); wac/=wac[0,0]
def ar(P): # lag-3 causal AR whose spectrum is P (Yule-Walker)
    P=np.maximum(P,P.max()*1e-3); ac=np.real(np.fft.ifft2(P)); r=lambda dy,dx: ac[dy%N,dx%N]/wac[dy%(2*N),dx%(2*N)]
    L=[(dy,dx) for dy in range(-3,1) for dx in range(-3,4) if dy<0 or dx<0]
    G=np.array([[r(a[0]-b[0],a[1]-b[1]) for b in L] for a in L]); g=np.array([r(*a) for a in L])
    return np.clip(np.round(np.linalg.solve(G+np.eye(24)*G[0,0]*1e-3,g)*128),-128,127).astype(int)
def show(l,P,i): b=bnd(P); r=bnd(Pr[i]); print(f'{l:22s} {"Y Cb Cr".split()[i]:2s} total {100*np.sqrt(b.sum()/r.sum()):4.0f}%  by size (large to fine) '+' '.join(f'{100*np.sqrt(u/v):4.0f}' for u,v in zip(b,r)),flush=True)
OLDY=[4,1,3,1,4,2,3,0,2,-1,-17,-8,0,1,2,1,-21,65,20,1,3,5,-19,58]
OLD=[OLDY,[0,1,4,-6,2,1,2,0,3,-3,-1,-6,0,0,2,-1,-44,79,11,3,5,0,-6,80,-2],[1,1,-3,1,0,-1,0,3,0,-3,4,-5,-1,2,-3,-6,-38,74,13,4,2,1,5,75,2]]
PT=[[(0,47),(13,47),(27,54),(54,58),(81,60),(94,60),(255,74)],[(0,18),(13,18),(40,24),(94,27),(255,27)],[(0,11),(13,11),(27,15),(54,17),(107,18),(255,18)]]
def table(co,g):
    s='filmgrn1\nE 0 9223372036854775807 1 7391 1\n\tp 3 7 0 11 0 1 128 192 256 128 192 256\n'
    for nme,pts,k in zip(('sY','sCb','sCr'),PT,g): s+=f'\t{nme} {len(pts)} '+' '.join(f'{x} {min(255,max(0,round(y*k)))}' for x,y in pts)+'\n'
    for nme,c in zip(('cY','cCb','cCr'),co): s+=f'\t{nme} '+' '.join(map(str,c))+'\n'
    return s
def render(name,tb):
    p=f'{S}/{name}.ivf'; open(f'{S}/{name}.tbl','w').write(tb)
    subprocess.run(['grav1synth','apply',CH,'-o',p,'-g',f'{S}/{name}.tbl','--replace','-y'],check=True,capture_output=True); return p
def meas(p): V=planes(p,OFF); return [psd(cut(V[i][:n])[mask[i]]) for i in range(3)]
new=[list(ar(np.maximum(Pr[i]-Pe[i],0)))+([0] if i else []) for i in range(3)]
print('new cY',new[0]); print('new cCb',new[1]); print('new cCr',new[2])
for i in range(3): show('encode, no grain',Pe[i],i)
def solve(name,co,want): # gains so each plane's total power is want^2 of the raw's
    g=[1.,1.,1.]
    for _ in range(3):
        P=meas(render(name,table(co,g)))
        for i in range(3):
            e,r,p=bnd(Pe[i]).sum(),bnd(Pr[i]).sum(),bnd(P[i]).sum(); w=want[i]
            g[i]*=np.sqrt(max(w*w*r-e,.0025*r)/max(p-e,1e-6)); g[i]=min(g[i],6)
    P=meas(render(name,table(co,g)))
    print(name,'gains',np.round(g,2)); [show(name,P[i],i) for i in range(3)]; return P
V=meas_v15=[psd(cut(x[:n])[mask[i]]) for i,x in enumerate(planes(H0+'runs/ha2/balanced-shire/ha2-subset/final.mkv',T0+OFF))]
for i in range(3): show('v15',V[i],i)
co=[new[0],OLD[1],OLD[2]]
v15tb=table(OLD,[1,1,1]); lines=[l for l in v15tb.split(chr(10))]
def exact():
    t='filmgrn1\nE 0 9223372036854775807 1 7391 1\n'; on=False
    for l in open(H0+'runs/ha2/balanced-shire/ha2-subset/final/film-grain.tbl'):
        if l.startswith('E '): a=l.split(); on=int(a[1])<=47e9<int(a[2]); continue
        if on: t+=l
    return t
names={'0-raw':None,'1-v15-old-size-too-strong':render('v15',exact())}
P=meas(names['1-v15-old-size-too-strong']); [show('v15 clip',P[i],i) for i in range(3)]
solve('old100',OLD,(1,1,1)); names['2-old-size-strength-100']=f'{S}/old100.ivf'
for k,w in enumerate((100,85,70)): solve(f'new{w}',co,(w/100,)*3); names[f'{k+3}-new-size-strength-{w}']=f'{S}/new{w}.ivf'
for nme,p in names.items():
    out=f'{O}/{nme}.mkv'
    if p is None: a=[FF,'-nostdin','-v','error','-y','-ss',f'{T0+OFF-.01:.4f}','-i',RAW,'-map','0:v:0','-frames:v','483','-c:v','libx264','-qp','0','-preset','veryfast','-pix_fmt','yuv420p','-colorspace','bt709','-color_primaries','bt709','-color_trc','bt709','-color_range','tv',out]
    else: a=[FF,'-nostdin','-v','error','-y','-ss',f'{OFF-.01:.4f}','-i',p,'-map','0:v:0','-frames:v','483','-c','copy','-bsf:v','av1_metadata=color_primaries=1:transfer_characteristics=1:matrix_coefficients=1:color_range=tv',out]
    subprocess.run(a,check=True)
