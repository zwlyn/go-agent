"""Replay the recorded decisions through the real runtime, not a new model run.
Use a trusted executable and isolated test machine; Go tests execute code.
python replay.py /absolute/path/to/StudioBenchmark_0121.exe /path/to/new-output-parent
"""
import argparse, json, os, pathlib, subprocess, time, shutil
p=argparse.ArgumentParser(description=__doc__);p.add_argument('executable');p.add_argument('output');a=p.parse_args()
origin=pathlib.Path(__file__).resolve().parent; out=pathlib.Path(a.output).resolve();out.mkdir(parents=True,exist_ok=False)
for label in ['off','on']:
 d=out/label
 with (out/(label+'.log')).open('w',encoding='utf-8') as log:
  process=subprocess.Popen([str(pathlib.Path(a.executable).resolve()),'-benchmark-dir',str(d),'-benchmark-optimized='+('true' if label=='on' else 'false')],stdout=log,stderr=log)
  try:
   for n in range(1,7):
    req=d/f'{n:03}.request.json';deadline=time.monotonic()+100
    while not req.exists():
     if process.poll() is not None or time.monotonic()>deadline:raise RuntimeError('missing '+str(req))
     time.sleep(.1)
    q=json.loads(req.read_text(encoding='utf-8'));last=q['messages'][-1]['content']
    landmark={1:'Fix pricing.go',2:'package pricing',3:'exit status 1',4:'文件已写入',5:'退出码 0',6:'3/3 completed'}[n]
    if landmark not in last:raise RuntimeError('unexpected runtime evidence at round '+str(n))
    dst=d/f'{n:03}.response.json';tmp=dst.with_suffix('.tmp');shutil.copyfile(origin/dst.name,tmp);os.replace(tmp,dst)
   if process.wait(timeout=100)!=0:raise RuntimeError('benchmark failed')
   r=json.loads((d/'report.json').read_text(encoding='utf-8'));print(label,r['success'],r['request_attempts'],r['tool_calls'],sum(x['estimated_input_tokens'] for x in r['requests']),sum(x['request_bytes'] for x in r['requests']))
  finally:
   if process.poll() is None:process.terminate();process.wait(timeout=10)
