"""Replay the recorded main decisions with the SAME extractive summary algorithm on each version. This is not fresh model inference."""
import json, os, pathlib, re, subprocess, sys, time

exe, src, dst = sys.argv[1:4]
src, dst = pathlib.Path(src), pathlib.Path(dst)
responses = []
for f in sorted(src.glob('*.request.json')):
    q = json.loads(f.read_text())
    if q.get('tools'):
        responses.append(json.loads(f.with_name(f.name.replace('request', 'response')).read_text()))
with open(str(dst)+'.log', 'w') as log:
    p = subprocess.Popen([exe,'-benchmark-dir',str(dst),'-benchmark-scenario','long_context','-benchmark-policy','both'],stdout=log,stderr=subprocess.STDOUT)
    i = 0
    try:
        for n in range(1, 60):
            req=dst/f'{n:03d}.request.json'; out=dst/f'{n:03d}.response.json'
            deadline=time.monotonic()+20
            while not req.exists() and p.poll() is None and time.monotonic()<deadline:
                time.sleep(.02)
            if not req.exists(): break
            q=json.loads(req.read_text())
            if q.get('tools'):
                if i >= len(responses): raise RuntimeError('unexpected main request')
                m=responses[i]; i+=1
            else:
                text=q['messages'][-1]['content']
                exact={a:b for a,b in re.findall(r'Record([1-6]): ([A-Za-z0-9-]+)',text)}
                summary='Replay extract (not live inference): preserve exact active IDs, ignore decoys, six rows in order, write result.txt and run unittest. Use current checklist and recover exact omitted source; no assumptions about work completion. Observed checklist excerpts: '+', '.join('Record'+a+': '+b for a,b in sorted(exact.items()))
                m={'role':'assistant','content':summary,'tool_calls':[]}
            tmp=out.with_suffix('.tmp');tmp.write_text(json.dumps(m));os.replace(tmp,out)
            if i==len(responses):break
        rc=p.wait(timeout=25)
    finally:
        if p.poll() is None:p.kill();p.wait()
    report=json.loads((dst/'report.json').read_text())
    print(json.dumps({'main':i,'summary':sum(not x['tools'] for x in report['requests']),'total_tokens_est':sum(x['estimated_input_tokens'] for x in report['requests']),'success':report['success'],'protected':report['protected_files_unchanged'],'checkpoint':report['checkpoint_through'],'exit':rc}))
    if rc or not report['success'] or i!=len(responses):sys.exit(1)
