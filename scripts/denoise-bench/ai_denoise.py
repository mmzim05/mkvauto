"""AI denoisers for the by-eye and measured comparison (#125): DRUNet (DPIR) and FastDVDnet.
usage: ai_denoise.py MODEL SIGMA IN OUT   (MODEL drunet|fastdvdnet; SIGMA on the 0-255 scale)
Reads IN with ffmpeg (RGB24), writes OUT as FFV1 yuv420p. Frames are padded to a multiple of 16."""
import sys, os, subprocess, time, numpy as np, torch
AI = os.path.join(os.path.dirname(os.path.realpath(__file__)), '../../dev/bench/ai-denoise')
model_name, sigma, src, dst = sys.argv[1], float(sys.argv[2]), sys.argv[3], sys.argv[4]
dev = 'cuda'
def size(p):
    o = subprocess.run(['ffprobe','-v','error','-select_streams','v:0','-show_entries','stream=width,height,r_frame_rate','-of','csv=p=0:s=x',p],capture_output=True,check=True).stdout.decode().strip()
    w,h,r = o.split('x'); n,d = r.split('/'); return int(w),int(h),n+'/'+d
w,h,fr = size(src)
raw = subprocess.run(['ffmpeg','-v','error','-i',src,'-an','-pix_fmt','rgb24','-f','rawvideo','-'],capture_output=True,check=True).stdout
frames = np.frombuffer(raw,np.uint8).reshape(-1,h,w,3)
ph, pw = (-h)%16, (-w)%16
def prep(f):
    t = torch.from_numpy(f).to(dev).permute(2,0,1).float()/255.
    return torch.nn.functional.pad(t[None],(0,pw,0,ph),mode='reflect')
t0 = time.time()
if model_name == 'drunet':
    sys.path.insert(0, AI+'/DPIR')
    from models.network_unet import UNetRes
    net = UNetRes(in_nc=4,out_nc=3,nc=[64,128,256,512],nb=4,act_mode='R',downsample_mode='strideconv',upsample_mode='convtranspose')
    net.load_state_dict(torch.load(AI+'/DPIR/model_zoo/drunet_color.pth',weights_only=False),strict=True); net.eval().to(dev).half()
    def run(i):
        x = prep(frames[i]); nm = torch.full((1,1,x.shape[2],x.shape[3]),sigma/255.,device=dev)
        with torch.no_grad(): y = net(torch.cat([x,nm],1).half())
        return y
else:
    sys.path.insert(0, AI+'/fastdvdnet')
    from models import FastDVDnet
    net = FastDVDnet(num_input_frames=5)
    sd = torch.load(AI+'/fastdvdnet/model.pth',weights_only=False)
    sd = {k.replace('module.',''):v for k,v in sd.items()}
    net.load_state_dict(sd); net.eval().to(dev).half()
    n = len(frames)
    def run(i):
        idx = [min(max(j,0),n-1) for j in range(i-2,i+3)]
        x = torch.cat([prep(frames[j]) for j in idx],1)
        nm = torch.full((1,1,x.shape[2],x.shape[3]),sigma/255.,device=dev)
        with torch.no_grad(): y = net(x.half(), nm.half())
        return y
enc = subprocess.Popen(['ffmpeg','-v','error','-y','-f','rawvideo','-pix_fmt','rgb24','-s',f'{w}x{h}','-r',fr,'-i','-','-pix_fmt','yuv420p','-c:v','ffv1','-level','3',dst],stdin=subprocess.PIPE)
for i in range(len(frames)):
    y = run(i)[:,:,:h,:w].float().clamp(0,1)[0].permute(1,2,0)
    enc.stdin.write((y*255+0.5).byte().cpu().numpy().tobytes())
enc.stdin.close(); enc.wait()
print(f'{model_name} sigma {sigma}: {len(frames)} frames in {time.time()-t0:.1f}s ({(time.time()-t0)/len(frames):.2f} s/frame)',flush=True)
