import pathlib, zipfile, shutil, os, subprocess, sys, stat, json
from pathlib import Path
root=Path('/mnt/data/tb41_session_run_0140'); candidate=Path((root/'workspace.txt').read_text()); base=Path('/tmp/tb41_session_verifier_0140'); base.mkdir(mode=0o755,exist_ok=False)
# Prepare only trusted verifier inputs after the agent has exited.
tests=base/'tests'; tests.mkdir(mode=0o700); logs=base/'logs';logs.mkdir(mode=0o700); pkg=base/'candidate'/'app';pkg.mkdir(parents=True)
z=zipfile.ZipFile('/mnt/data/terminal-bench-4.1.0.zip'); prefix='terminal-bench-4.1.0/tasks/session-window-debug/tests/'
for n in z.namelist():
 if n.startswith(prefix) and not n.endswith('/'):
  rel=n[len(prefix):];p=tests/rel;p.parent.mkdir(parents=True,exist_ok=True);p.write_bytes(z.read(n))
# Preserve official staging conditions, original baseline, and file limits.
for f in ['events.py','sessions.py','emitter.py','merger.py','gc.py']:
 src=candidate/'app'/f; info=src.lstat();assert stat.S_ISREG(info.st_mode) and info.st_nlink==1 and info.st_size<=1_000_000
 with os.fdopen(os.open(src,os.O_RDONLY|os.O_NOFOLLOW),'rb') as inp,open(pkg/f,'xb') as out:shutil.copyfileobj(inp,out)
for f in ['types.py','__init__.py','DESIGN.md']:shutil.copyfile(tests/'baseline'/f,pkg/f)
for f in pkg.iterdir():f.chmod(0o444)
pkg.chmod(0o555);pkg.parent.chmod(0o555)
for rel in ['pytest.ini','conftest.py','setup.cfg','pyproject.toml','sitecustomize.py','app/conftest.py','app/sitecustomize.py']:assert not (candidate/rel).is_file(),rel
# Use unchanged stdlib Worker from supplied Harbor RewardKit 0.2.4.
# Avoid importing unrelated LLM judging dependencies, not the Worker isolation checks.
h=zipfile.ZipFile('/mnt/data/harbor-main.zip'); p=base/'lib'/'rewardkit';p.mkdir(parents=True)
for n in ['sandbox.py','_worker_bootstrap.py','_worker_cleanup.py']:(p/n).write_bytes(h.read('harbor-main/packages/rewardkit/src/rewardkit/'+n))
(p/'__init__.py').write_text('from .sandbox import Worker, WorkerError, WorkerSetupError, WorkerResult\n')
# Only adapt path literals and Worker private_paths to our verifier directories. Assertions unchanged.
f=tests/'test_outputs.py';s=f.read_text();s=s.replace('/tests/',str(tests)+'/').replace('/run/session-candidate/app',str(pkg)).replace('Worker(max_output_bytes=1_000_000)',f'Worker(max_output_bytes=1_000_000, private_paths=(Path({str(tests)!r}), Path({str(logs)!r})))');f.write_text(s)
runner=base/'run.py';runner.write_text(f'import sys\nsys.path.insert(0, {str(base/"lib")!r})\nimport pytest\nraise SystemExit(pytest.main(["-q", "-rA", {str(f)!r}, "--junitxml", {str(logs/"junit.xml")!r}]))\n')
with open(root/'verifier.log','w') as out:
 proc=subprocess.run([sys.executable,'-I','-B',str(runner)],cwd=tests,stdout=out,stderr=subprocess.STDOUT,timeout=180)
(root/'verifier.exit').write_text(str(proc.returncode))
if (logs/'junit.xml').exists():shutil.copyfile(logs/'junit.xml',root/'verifier.junit.xml')
print('exit',proc.returncode)
