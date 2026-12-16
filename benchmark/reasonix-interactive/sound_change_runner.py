"""First-attempt local adapter for frozen sound-change-cascade 2.0.8."""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import subprocess
import tarfile
import threading
import time
from bridge import Mailbox, MODEL, atomic_json, validate_request, validate_reply
from local_runner import as_agent, digest, snapshot, UID, GID
from session_window_runner import outer

TASK = 'terminal-bench-4.1.0/terminal-bench-4.1.0/tasks/sound-change-cascade'


def run(a):
    root = a.root.resolve()
    if os.geteuid() != 0:
        raise RuntimeError('root operator required')
    root.mkdir(mode=0o711, parents=False, exist_ok=False)
    root.chmod(0o711)
    work, home = root/'workspace', root/'home'
    work.mkdir(mode=0o700)
    home.mkdir(mode=0o700)
    with tarfile.open(a.inputs) as t:
        names = [m.name for m in t.getmembers() if m.isfile()]
        if not names or any(not (n.startswith(TASK+'/environment/') or n in {TASK+'/instruction.md',TASK+'/task.toml'}) for n in names):
            raise ValueError('unexpected archive contents')
        prompt = t.extractfile(TASK+'/instruction.md').read().decode('utf-8')
        (root/'instruction.md').write_text(prompt, encoding='utf-8')
        (root/'instruction.md').chmod(0o600)
        for name in names:
            prefix = TASK+'/environment/'
            if not name.startswith(prefix):
                continue
            rel = PurePosixPath(name[len(prefix):])
            if rel.is_absolute() or '..' in rel.parts:
                raise ValueError('unsafe fixture path')
            if rel.parts[0] not in ('engine','data'):
                continue
            data = t.extractfile(name).read()
            original = a.rootfs/'app'/str(rel)
            if original.is_symlink() or original.read_bytes() != data:
                raise ValueError('original image differs from public archive')
    shutil.copytree(a.rootfs/'app', work, dirs_exist_ok=True, symlinks=True)
    for path in [work, home, *work.rglob('*')]:
        if path.is_symlink():
            raise ValueError('unexpected symlink in fixture')
        os.chown(path, UID, GID)
        path.chmod(0o700 if path.is_dir() else 0o600)
    before = snapshot(work)
    atomic_json(root/'before.json', before)
    for p in [a.rootfs/'usr/local/bin/reasonix', a.rootfs/'usr/bin/bwrap']:
        if not p.exists(): p.touch()
    (a.rootfs/'home/agent').mkdir(exist_ok=True)
    env={'PATH':'/usr/local/bin:/usr/bin:/bin','LANG':'C.UTF-8','HOME':'/home/agent','REASONIX_HOME':'/home/agent','REASONIX_RELEASE_CACHE_GUARD':'1','NO_PROXY':'127.0.0.1,localhost','PYTHONDONTWRITEBYTECODE':'1'}
    cmd=outer(a,work,home)
    probe=subprocess.run(cmd+['/bin/sh','-ec','python --version; bwrap --ro-bind / / --dev /dev --proc /proc -- true; bwrap --unshare-net --ro-bind / / --dev /dev --proc /proc -- true; test ! -e /mnt/data; test ! -e /tests; test ! -e /solution'],env=env,capture_output=True,timeout=20,check=True)
    atomic_json(root/'isolation.json',{'probe':probe.stdout.decode(),'outer_pid_namespace':False,'outer_rootfs_read_only':True,'inner_network_namespace_probe':True,'public_archive_sha256':digest(a.inputs),'original_instruction_sha256':hashlib.sha256(prompt.encode()).hexdigest()})
    server=Mailbox(root/'mailbox',timeout=300,max_rounds=48)
    server.directory.chmod(0o700)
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
    p=None
    start=time.monotonic()
    try:
        with (root/'stdout.log').open('wb') as out,(root/'stderr.log').open('wb') as err:
            p=subprocess.Popen(cmd+['reasonix','run','--permission-mode','auto','--model','bridge/'+MODEL,'--effort','high','--max-steps','40','--output-format','text',prompt],env=env,stdout=out,stderr=err)
            try: code=p.wait(timeout=28800)
            except subprocess.TimeoutExpired: p.kill();code=p.wait()
        after=snapshot(work)
        atomic_json(root/'after.json',after)
        shutil.copytree(work,root/'frozen',symlinks=True)
        (root/'frozen').chmod(0o700)
        atomic_json(root/'run.json',{'exit_code':code,'rounds':server.round,'wall_seconds':round(time.monotonic()-start,3),'binary_sha256':digest(a.binary),'task':'sound-change-cascade','version':'2.0.8','original_files_unchanged':all(v==after.get(k) for k,v in before.items()),'candidate_frozen':True,'official_harbor_run':False,'environment':'original image rootfs mounted via bwrap; low UID; no outer PID namespace; original shell sandbox enabled'})
    finally:
        if p is not None and p.poll() is None: p.kill();p.wait()
        server.shutdown();server.server_close()


def reply(a):
    stem=a.root.resolve()/'mailbox'/f'{a.round:03d}'
    q=json.loads(stem.with_suffix('.request.json').read_text())
    import sys
    r=json.load(sys.stdin);r['request_sha256']=q['request_sha256']
    _,calls=validate_reply(r,q['request_sha256'],validate_request(q['request']))
    for call in calls:
        name,args=call['name'],call['arguments']
        if name in {'read_file','edit_file','write_file'}:
            path=args.get('path','')
            rel=PurePosixPath(path.removeprefix('/app/'))
            if rel.is_absolute() or '..' in rel.parts or not rel.parts: raise ValueError('path outside fixture')
            if name!='read_file' and rel.parts[0] in {'engine','data'}: raise ValueError('protected input')
        elif name=='bash':
            if args.get('run_in_background') or args.get('preserve_background_processes'): raise ValueError('no background shell')
        else:
            raise ValueError('not in local harness tool boundary')
    target=stem.with_suffix('.response.json')
    if target.exists(): raise FileExistsError('first response immutable')
    atomic_json(target,r)


if __name__=='__main__':
    p=argparse.ArgumentParser(description=__doc__);s=p.add_subparsers(dest='action',required=True)
    r=s.add_parser('run')
    for key in ('root','rootfs','inputs','binary','bwrap'):r.add_argument('--'+key,type=Path,required=True)
    r=s.add_parser('reply');r.add_argument('--root',type=Path,required=True);r.add_argument('--round',type=int,required=True)
    a=p.parse_args();(run if a.action=='run' else reply)(a)
