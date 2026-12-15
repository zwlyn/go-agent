# Replays only recorded main-turn responses. For varying summary boundaries,
# generates an explicitly extractive summary from the received request itself.
import pathlib, json, time, os,re
base=pathlib.Path('/tmp/bench123'); src=base/'long'; dst=base/'long-after'
responses=[]
for f in sorted(src.glob('*.request.json')):
 q=json.loads(f.read_text());
 if q.get('tools'): responses.append(json.loads(f.with_name(f.name.replace('request','response')).read_text()))
i=0
for n in range(1,49):
 p=dst/f'{n:03d}.request.json';out=dst/f'{n:03d}.response.json'
 for _ in range(400):
  if p.exists() or (dst/'report.json').exists():break
  time.sleep(.05)
 if not p.exists():break
 q=json.loads(p.read_text())
 if q.get('tools'):
  m=responses[i]; i+=1
 else:
  text=q['messages'][-1]['content']
  exact={}
  for a,b in re.findall(r'Record([1-6]): ([A-Za-z0-9-]+)',text):exact[a]=b
  summary='Replay extract (not live inference): preserve exact active IDs, ignore decoys, six rows in order, write result.txt and run unittest. Use current checklist and recover exact omitted source; no assumptions about work completion. Observed checklist excerpts: '+', '.join('Record'+a+': '+b for a,b in sorted(exact.items()))
  m={'role':'assistant','content':summary,'tool_calls':[]}
 tmp=out.with_suffix('.tmp');tmp.write_text(json.dumps(m));os.replace(tmp,out)
 if i==len(responses):break
print('main responses replayed',i)
