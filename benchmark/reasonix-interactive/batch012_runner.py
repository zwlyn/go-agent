"""Local rootfs adapter for three frozen TB41 tasks, one invocation per task."""
import hashlib,json,os,shutil,subprocess,sys,tarfile,threading,time
from pathlib import Path
from bridge import Mailbox,MODEL,atomic_json,validate_request,validate_reply
B=Path(sys.argv[2]).resolve(); T=sys.argv[3]; R=B/(T+'-first'); I=B/T/'rootfs'
TASK='terminal-bench-4.1.0/terminal-bench-4.1.0/tasks/'+T
VERSION={'ks-solver-cpp':'2.2.1','batched-eval-parity':'3.1.1','data-anonymization':'2.1.1'}[T]
def sha(p):return hashlib.sha256(p.read_bytes()).hexdigest()
def snapshot(p):return {str(f.relative_to(p)):sha(f) for f in sorted(p.rglob('*')) if f.is_file() and not f.is_symlink()}
def run():
    assert os.geteuid()==0
    R.mkdir(mode=0o711,exist_ok=False); R.chmod(0o711)
    W=R/'workspace'; H=R/'home'; H.mkdir(mode=0o700); os.chown(H,65534,65534)
    shutil.copytree(I/'app',W,symlinks=True)
    for f in [W,*W.rglob('*')]:os.chown(f,65534,65534,follow_symlinks=False)
    with tarfile.open(B/T/'public-inputs.tar') as t:
        names=[m.name for m in t.getmembers() if m.isfile()]
        assert all(n.startswith(TASK+'/environment/') or n in (TASK+'/instruction.md',TASK+'/task.toml') for n in names)
        prompt=t.extractfile(TASK+'/instruction.md').read().decode()
    before=snapshot(W);atomic_json(R/'before.json',before)
    env={'PATH':'/usr/local/bin:/usr/bin:/bin','LANG':'C.UTF-8','HOME':'/home/agent','REASONIX_HOME':'/home/agent','REASONIX_RELEASE_CACHE_GUARD':'1','NO_PROXY':'127.0.0.1,localhost','PYTHONDONTWRITEBYTECODE':'1','OMP_NUM_THREADS':'1','OPENBLAS_NUM_THREADS':'1','PYTHONHASHSEED':'0'}
    inner=B/('inner' if T=='batched-eval-parity' else 'outer')/'bwrap'
    cmd=['setpriv','--reuid=65534','--regid=65534','--clear-groups','--no-new-privs',str(B/'outer/bwrap'),'--unshare-ipc','--unshare-uts','--die-with-parent','--ro-bind',str(I),'/','--dev','/dev','--proc','/proc','--tmpfs','/tmp','--bind',str(W),'/app','--bind',str(H),'/home/agent','--ro-bind',str(B/'cli/reasonix'),'/usr/local/bin/reasonix','--ro-bind',str(inner),'/usr/bin/bwrap','--chdir','/app','--']
    probe=subprocess.run(cmd+['/bin/sh','-ec','python3 --version; bwrap --ro-bind / / --dev /dev --proc /proc -- true; bwrap --unshare-net --ro-bind / / --dev /dev --proc /proc -- true; test ! -e /mnt/data; test ! -e /tests; test ! -e /solution; test -w /app; echo isolated'],env=env,capture_output=True,timeout=20,check=True)
    atomic_json(R/'isolation.json',{'probe':probe.stdout.decode(),'outer_pid_namespace':False,'public_archive_sha256':sha(B/T/'public-inputs.tar'),'binary_sha256':sha(B/'cli/reasonix'),'inner_bwrap_sha256':sha(inner),'instruction_sha256':hashlib.sha256(prompt.encode()).hexdigest()})
    server=Mailbox(R/'mailbox',timeout=300,max_rounds=48);threading.Thread(target=server.serve_forever,daemon=True).start()
    cfg=f'''default_model = "bridge/{MODEL}"
[[providers]]
name = "bridge"
kind = "responses"
base_url = "http://127.0.0.1:{server.server_port}/v1"
model = "{MODEL}"
api_key_env = "BENCHMARK_BRIDGE_KEY"
responses_mode = "stateless"
supported_efforts = ["high"]
context_window = 65536
max_output_tokens = 8192
idle_timeout_seconds = 120
web_search = false
'''
    for n,v in [('.env','BENCHMARK_BRIDGE_KEY='+server.key+'\n'),('config.toml',cfg)]:
        f=H/n;f.write_text(v);os.chown(f,65534,65534);f.chmod(0o600)
    start=time.monotonic();p=None
    try:
        with (R/'stdout.log').open('wb') as out,(R/'stderr.log').open('wb') as err:
            p=subprocess.Popen(cmd+['reasonix','run','--permission-mode','auto','--model','bridge/'+MODEL,'--effort','high','--max-steps','40','--output-format','text',prompt],env=env,stdout=out,stderr=err)
            try:code=p.wait(timeout=28800)
            except subprocess.TimeoutExpired:p.kill();code=p.wait()
        after=snapshot(W);atomic_json(R/'after.json',after)
        F=R/'frozen';shutil.copytree(W,F,symlinks=True);F.chmod(0o700)
        atomic_json(R/'run.json',{'task':T,'version':VERSION,'exit_code':code,'rounds':server.round,'wall_seconds':round(time.monotonic()-start,3),'binary_sha256':sha(B/'cli/reasonix'),'candidate_frozen':True,'official_harbor_run':False,'deleted_files':sorted(set(before)-set(after))})
    finally:
        if p is not None and p.poll() is None:p.kill();p.wait()
        server.shutdown();server.server_close()
def reply():
    stem=R/'mailbox'/f'{int(sys.argv[4]):03d}';q=json.loads(stem.with_suffix('.request.json').read_text());r=json.load(sys.stdin);r['request_sha256']=q['request_sha256'];_,calls=validate_reply(r,q['request_sha256'],validate_request(q['request']))
    for c in calls:
        n,a=c['name'],c['arguments']
        if n in {'read_file','edit_file','write_file'}:
            path=Path(a['path'].removeprefix('/app/'))
            if path.is_absolute() or '..' in path.parts:raise ValueError('outside task')
            if n!='read_file' and path.parts and ((T=='data-anonymization' and path.parts[0] in ('input','policy.yaml')) or (T=='batched-eval-parity' and path.parts[0] in ('model','data'))):raise ValueError('protected data')
        elif n=='bash':
            if a.get('run_in_background') or a.get('preserve_background_processes'):raise ValueError('no background shell')
        else:raise ValueError('unsupported tool '+n)
    target=stem.with_suffix('.response.json')
    if target.exists():raise FileExistsError('immutable first response')
    atomic_json(target,r)
if __name__=='__main__':{'run':run,'reply':reply}[sys.argv[1]]()
