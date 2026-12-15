import pathlib,subprocess,json,time,os,concurrent.futures,sys
import argparse
p=argparse.ArgumentParser(); p.add_argument('executable'); p.add_argument('output'); a=p.parse_args()
orig=pathlib.Path(__file__).resolve().parent/'live'; parent=pathlib.Path(a.output).resolve(); parent.mkdir(exist_ok=False)
executable=str(pathlib.Path(a.executable).resolve())
def run(s,policy):
 d=parent/f'{s}-{policy}'; source=orig/s
 log=(parent/(d.name+'.log')).open('w'); p=subprocess.Popen([executable,'-benchmark-dir',str(d),'-benchmark-scenario',s,'-benchmark-policy',policy],stdout=log,stderr=log)
 try:
  for n in range(1,6 if s=='discovery' else 7):
   file=d/f'{n:03}.request.json';deadline=time.monotonic()+90
   while not file.exists():
    if p.poll() is not None or time.monotonic()>deadline: raise RuntimeError(f'{s}/{policy} missing {n}')
    time.sleep(.05)
   q=json.loads(file.read_text()); txt=q['messages'][-1]['content']; msg=json.loads((source/f'{n:03}.response.json').read_text()); names={x['function']['name'] for x in q['tools']}
   assert all(x['function']['name'] in names for x in msg.get('tool_calls',[])), (s,policy,n,names)
   if s!='discovery':
    if n==1: assert 'checklist' in txt
    if n==2: assert '[EOF;' in txt
    if n==3: assert 'exit status 1' in txt
    if n==4: assert '文件已写入' in txt
    if n==5: assert '退出码 0' in txt
    if n==6: assert '3/3 completed' in txt
   else:
    if n==2: assert 'Eligible tools will be advertised' in txt
    if n==3: assert 'branch refs/heads/main' in txt and 'branch refs/heads/feature/ledger' in txt
    if n==4: assert '文件已写入' in txt
    if n==5: assert '3/3 completed' in txt
   dst=d/f'{n:03}.response.json';tmp=dst.with_suffix('.tmp');tmp.write_text(json.dumps(msg,ensure_ascii=False));os.replace(tmp,dst)
  code=p.wait(timeout=90);r=json.loads((d/'report.json').read_text());assert code==0 and r['success'],r
  return (d.name,'PASS')
 finally:
  if p.poll() is None:p.terminate();p.wait(timeout=10)
  log.close()
failed=False
with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
 jobs=[pool.submit(run,s,p) for s in ['ledger','sql'] for p in ['off','adaptive','cache','both']]+[pool.submit(run,'discovery','both')]
 for j in concurrent.futures.as_completed(jobs):
  try:print(j.result(),flush=True)
  except Exception as e:
   failed=True;print('FAIL',repr(e),flush=True)
if failed:sys.exit(1)
