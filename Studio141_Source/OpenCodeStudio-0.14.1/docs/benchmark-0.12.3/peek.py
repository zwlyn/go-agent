import sys,json,pathlib,re,time
b=pathlib.Path('/tmp/bench123')/sys.argv[1]; n=int(sys.argv[2]); p=b/f'{n:03d}.request.json'
for _ in range(200):
 if p.exists(): break
 if (b/'report.json').exists():print((b/'report.json').read_text());sys.exit()
 time.sleep(.05)
if not p.exists():print('pending',p);sys.exit()
q=json.loads(p.read_text()); print('ROUND',n,'tools',len(q.get('tools',[])), 'checkpoint', 'Conversation checkpoint' in q['messages'][0]['content']);
if not q.get('tools'): print(q['messages'][-1]['content'][:4500]);sys.exit()
for m in q['messages'][-5:]:
 c=m.get('content') or ''; print(m['role'],m.get('tool_call_id',''),str(m.get('tool_calls',''))[:450]);
 if len(c)>2500:print(c[:180], '\nMATCH',re.findall(r'ACTIVE_ID=[^\s"\\]+',c), '\nTAIL',c[-650:]);
 else: print(c)
