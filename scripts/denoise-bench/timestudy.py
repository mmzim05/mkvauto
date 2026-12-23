import sys, os, json, subprocess, time
H=os.path.join(os.path.dirname(os.path.realpath(__file__)),'../../dev'); AI=H+'/bench/ai-denoise'; PY=H+'/venv/bin/python'
env=dict(os.environ, PATH=H+'/bin/ffmpeg:'+os.environ['PATH'])
scenes=[int(x) for x in sys.argv[1:]] or [192,142]
out=AI+'/time'; os.makedirs(out,exist_ok=True)
VK="format=yuva444p,hwupload,{f},hwdownload,format=yuva444p,format=yuv420p"
variants={
 'hqdn3d 4':('ff','hqdn3d=4:3:6:6'),
 'fftdnoiz 4':('ff','fftdnoiz=sigma=4'),
 'nlmeans p5r7 s2':('ff','nlmeans=s=2:p=5:r=7'),
 'nlmeans default s2':('ff','nlmeans=s=2'),
 'nlmeans_vulkan p5r7 s2':('vk','nlmeans_vulkan=s=2:p=5:r=7'),
 'nlmeans_vulkan default s2':('vk','nlmeans_vulkan=s=2'),
 'drunet sigma6':('ai',('drunet','6')),
 'fastdvdnet sigma6':('ai',('fastdvdnet','6')),
}
rows=[]
for sc in scenes:
    clip=f'{H}/runs/ha2/balanced/ha2/clips/scene-{sc:04d}.mkv'
    d=float(subprocess.check_output(['ffprobe','-v','error','-show_entries','format=duration','-of','csv=p=0',clip],env=env))
    ex=f'{out}/ex{sc}.mkv'
    subprocess.run(['ffmpeg','-nostdin','-v','error','-y','-ss',str((d-1.5)/2),'-i',clip,'-map','0:v:0','-an','-frames:v','36','-c','copy',ex],check=True,env=env)
    t=time.time()
    p=subprocess.Popen([PY,'-I',AI+'/denoise_measure.py','--serve',ex],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True,env=env)
    ref=p.stdout.readline().split('\t'); rn,rd=float(ref[1]),float(ref[2]); t_ref=time.time()-t
    for name,(kind,arg) in variants.items():
        o=f'{out}/v{sc}.mkv'; t=time.time()
        if kind=='ff':
            cmd=['ffmpeg','-nostdin','-v','error','-y','-i',ex,'-map','0:v:0','-an','-vf',arg,'-c:v','ffv1','-level','3',o]
        elif kind=='vk':
            cmd=['ffmpeg','-nostdin','-v','error','-y','-init_hw_device','vulkan=vk','-filter_hw_device','vk','-i',ex,'-map','0:v:0','-an','-vf',VK.format(f=arg),'-c:v','ffv1','-level','3',o]
        else:
            cmd=[PY,AI+'/ai_denoise.py',arg[0],arg[1],ex,o]
        r=subprocess.run(cmd,capture_output=True,text=True,env=env)
        t_den=time.time()-t
        if r.returncode: rows.append(dict(scene=sc,name=name,err=r.stderr[-120:])); print(name,'ERR',r.stderr[-120:]); continue
        t=time.time(); p.stdin.write(o+'\n'); p.stdin.flush(); l=p.stdout.readline().split('\t'); t_meas=time.time()-t
        row=dict(scene=sc,name=name,denoise_s=round(t_den,1),measure_s=round(t_meas,1),removed=round((1-float(l[1])/rn)*100,1),kept=round(float(l[2])/rd*100,1))
        rows.append(row); print(row,flush=True)
    p.stdin.close(); p.wait(); print('ref flow+stats',round(t_ref,1),'s for scene',sc)
    rows.append(dict(scene=sc,ref_measure_s=round(t_ref,1)))
json.dump(rows,open(out+'/time.json','w'),indent=1)
