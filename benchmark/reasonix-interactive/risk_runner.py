"""Single-attempt risk-scorer-replay runner preserving original image permissions."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import threading
import time
from bridge import Mailbox, MODEL, atomic_json, validate_request, validate_reply

BASE = Path(sys.argv[2]).resolve()
ROOT = BASE / 'risk-001'
IMAGE = BASE / 'risk/rootfs'
TASK = 'terminal-bench-4.1.0/terminal-bench-4.1.0/tasks/risk-scorer-replay'
UID = GID = 65534


def sha(p):
    return hashlib.sha256(p.read_bytes()).hexdigest()


def snapshot(p):
    return {str(f.relative_to(p)):sha(f) for f in sorted(p.rglob('*')) if f.is_file() and not f.is_symlink()}


def run():
    assert os.geteuid() == 0
    ROOT.mkdir(mode=0o711, exist_ok=False)
    ROOT.chmod(0o711)
    home = ROOT / 'home'
    home.mkdir(mode=0o700)
    os.chown(home,UID,GID)
    for name in ('parityctl','output'):
        dest = ROOT/name
        shutil.copytree(IMAGE/'app'/name,dest,symlinks=True)
        for p in [dest,*dest.rglob('*')]:
            if p.is_symlink(): raise RuntimeError('unexpected symlink')
            os.chown(p, UID,GID)
    before = snapshot(IMAGE/'app')
    atomic_json(ROOT/'before.json',before)
    with tarfile.open(BASE/'risk/public-inputs.tar') as t:
        prompt = t.extractfile(TASK+'/instruction.md').read().decode('utf-8')
    (ROOT/'instruction.md').write_text(prompt)
    env={'PATH':'/usr/local/bin:/usr/bin:/bin','LANG':'C.UTF-8','HOME':'/home/agent','REASONIX_HOME':'/home/agent','REASONIX_RELEASE_CACHE_GUARD':'1','NO_PROXY':'127.0.0.1,localhost','PYTHONDONTWRITEBYTECODE':'1','PYTHONPATH':'/app'}
    cmd=['setpriv','--reuid=65534','--regid=65534','--clear-groups','--no-new-privs',str(BASE/'outer/bwrap'),'--unshare-ipc','--unshare-uts','--die-with-parent','--ro-bind',str(IMAGE),'/','--dev','/dev','--proc','/proc','--tmpfs','/tmp','--bind',str(ROOT/'parityctl'),'/app/parityctl','--bind',str(ROOT/'output'),'/app/output','--bind',str(home),'/home/agent','--ro-bind',str(BASE/'cli/reasonix'),'/usr/local/bin/reasonix','--ro-bind',str(BASE/'inner/bwrap'),'/usr/bin/bwrap','--chdir','/app','--']
    probe=subprocess.run(cmd+['/bin/sh','-ec','python --version; id; test ! -r /usr/local/bin/legacy-score; test -x /usr/local/bin/legacy-score; test -w parityctl; test -w output; test ! -w data; test ! -w docs; test ! -e /mnt/data; test ! -e /tests; test ! -e /solution; bwrap --ro-bind / / --dev /dev --proc /proc -- true; bwrap --unshare-net --ro-bind / / --dev /dev --proc /proc -- true; echo all-probes-passed'],env=env,capture_output=True,check=True,timeout=20)
    atomic_json(ROOT/'isolation.json',{'probe':probe.stdout.decode(),'outer_pid_namespace':False,'outer_rootfs_read_only':True,'writable':['/app/parityctl','/app/output','/home/agent','/tmp'],'public_archive_sha256':sha(BASE/'risk/public-inputs.tar'),'original_instruction_sha256':hashlib.sha256(prompt.encode()).hexdigest()})
    server=Mailbox(ROOT/'mailbox',timeout=300,max_rounds=48)
    threading.Thread(target=server.serve_forever,daemon=True).start()
    config=f'''default_model = "bridge/{MODEL}"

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
    for name,content in [('.env','BENCHMARK_BRIDGE_KEY='+server.key+'\n'),('config.toml',config)]:
        p=home/name;p.write_text(content);os.chown(p,UID,GID);p.chmod(0o600)
    start=time.monotonic();p=None
    try:
        with (ROOT/'stdout.log').open('wb') as out,(ROOT/'stderr.log').open('wb') as err:
            p=subprocess.Popen(cmd+['reasonix','run','--permission-mode','auto','--model','bridge/'+MODEL,'--effort','high','--max-steps','40','--output-format','text',prompt],env=env,stdout=out,stderr=err)
            try: code=p.wait(timeout=28800)
            except subprocess.TimeoutExpired: p.kill();code=p.wait()
        frozen=ROOT/'frozen'
        shutil.copytree(IMAGE/'app',frozen,symlinks=True)
        for name in ('parityctl','output'):
            shutil.rmtree(frozen/name)
            shutil.copytree(ROOT/name,frozen/name,symlinks=True)
        frozen.chmod(0o700)
        after=snapshot(frozen)
        atomic_json(ROOT/'after.json',after)
        atomic_json(ROOT/'run.json',{'exit_code':code,'rounds':server.round,'wall_seconds':round(time.monotonic()-start,3),'binary_sha256':sha(BASE/'cli/reasonix'),'task':'risk-scorer-replay','version':'2.2.1','candidate_frozen':True,'official_harbor_run':False,'original_readonly_files_unchanged':all(v==after.get(k) for k,v in before.items() if not k.startswith(('parityctl/','output/'))),'environment':'original image rootfs mounted via bwrap; original UID and opaque executable permissions; no outer PID namespace; original shell sandbox enabled'})
    finally:
        if p is not None and p.poll() is None: p.kill();p.wait()
        server.shutdown();server.server_close()


def reply():
    stem=ROOT/'mailbox'/f'{int(sys.argv[3]):03d}'
    q=json.loads(stem.with_suffix('.request.json').read_text())
    r=json.load(sys.stdin);r['request_sha256']=q['request_sha256']
    _,calls=validate_reply(r,q['request_sha256'],validate_request(q['request']))
    for c in calls:
        n,a=c['name'],c['arguments']
        if n in {'read_file','edit_file','write_file'}:
            path=Path(a['path'].removeprefix('/app/'))
            if path.is_absolute() or '..' in path.parts: raise ValueError('outside task')
            if n!='read_file' and (not path.parts or path.parts[0] not in ('parityctl','output')): raise ValueError('write outside allowed paths')
        elif n=='bash':
            if a.get('run_in_background') or a.get('preserve_background_processes'):raise ValueError('no background commands')
        else:raise ValueError('unsupported tool '+n)
    target=stem.with_suffix('.response.json')
    if target.exists():raise FileExistsError('immutable first response')
    atomic_json(target,r)

if __name__=='__main__':
    {'run':run,'reply':reply}[sys.argv[1]]()
