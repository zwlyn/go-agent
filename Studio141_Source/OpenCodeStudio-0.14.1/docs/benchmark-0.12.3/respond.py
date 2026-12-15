import sys,json,pathlib,os,time
base=pathlib.Path('/tmp/bench123')/sys.argv[1]; n=int(sys.argv[2]); p=base/f'{n:03d}.request.json'
for _ in range(200):
 if p.exists():break
 time.sleep(.05)
q=json.loads(p.read_text()); cmds=json.loads(sys.argv[3]); m={'role':'assistant','content':cmds if isinstance(cmds,str) else '', 'tool_calls':[] if isinstance(cmds,str) else [{'type':'function','id':f'r{n}c{i}','function':{'name':v[0],'arguments':json.dumps(v[1],ensure_ascii=False)}} for i,v in enumerate(cmds)]}
if not isinstance(cmds,str):
 names={t['function']['name'] for t in q['tools']}; assert all(c[0] in names for c in cmds),names
out=base/f'{n:03d}.response.json'; tmp=out.with_suffix('.tmp');tmp.write_text(json.dumps(m,ensure_ascii=False));os.replace(tmp,out)
