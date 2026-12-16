import csv, json, os, pathlib, random, subprocess, sys, threading, time, secrets
sys.path.insert(0, '/mnt/data/reasonix-bridge')
from bridge import Mailbox, MODEL, atomic_json
root=pathlib.Path(__file__).resolve().parent
work=root/'workspace'; work.mkdir(mode=0o700)
home=root/'home'; home.mkdir(mode=0o700)
r=random.SystemRandom()
with (work/'orders.csv').open('w', newline='') as f:
    w=csv.writer(f);w.writerow(['order_id','region','status','amount_cents'])
    for i in range(1,17): w.writerow([f'O{i:03d}',r.choice(['East','West','North']),r.choice(['paid','paid','void']),r.randrange(10,1500)])
server=Mailbox(root/'mailbox',timeout=300,max_rounds=12)
threading.Thread(target=server.serve_forever,daemon=True).start()
(home/'.env').write_text('BENCHMARK_BRIDGE_KEY='+server.key+'\n');os.chmod(home/'.env',0o600)
(home/'config.toml').write_text(f'''default_model = "bridge/{MODEL}"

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
''')
env={k:os.environ[k] for k in ('PATH','LANG','LC_ALL','SYSTEMROOT') if k in os.environ}
env.update(HOME=str(home),REASONIX_HOME=str(home),REASONIX_RELEASE_CACHE_GUARD='1',NO_PROXY='127.0.0.1,localhost')
prompt='Read orders.csv using the read_file tool. Compute the total amount_cents for paid orders only, the paid order count, and the paid amount_cents for each of East, West, North (include zero). Return one JSON object with exactly keys total_cents, paid_count, by_region (object with East, West, North). Do not modify files. Do not use other tools.'
(root/'task.txt').write_text(prompt)
start=time.monotonic()
with (root/'stdout.log').open('wb') as out,(root/'stderr.log').open('wb') as err:
    p=subprocess.Popen(['/mnt/data/reasonix-local-bin/reasonix','run','--permission-mode','read-only','--model','bridge/'+MODEL,'--effort','high','--max-steps','8','--output-format','text',prompt],cwd=work,env=env,stdout=out,stderr=err)
    try: code=p.wait(timeout=600)
    except subprocess.TimeoutExpired: p.kill();code=p.wait()
    atomic_json(root/'run.json',{'exit_code':code,'rounds':server.round,'wall_seconds':round(time.monotonic()-start,3),'kind':'current_session_interactive_smoke','not_official_benchmark':True})
server.shutdown();server.server_close()
