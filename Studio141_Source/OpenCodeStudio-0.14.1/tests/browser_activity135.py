"""Real Linux browser + Studio runtime, controlled local model; no external data."""
import json, os, signal, subprocess, tempfile, threading, urllib.request
from http.server import ThreadingHTTPServer, BaseHTTPRequestHandler
from pathlib import Path
from playwright.sync_api import sync_playwright, expect
calls=[]
class Model(BaseHTTPRequestHandler):
    def log_message(self,*args): pass
    def do_POST(self):
        req=json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        calls.append(req)
        i=len(calls)
        if i==1:
            msg={'role':'assistant','content':'我先检查输入文件，确认核对数据的格式。','tool_calls':[{'id':'read1','type':'function','function':{'name':'read_file','arguments':json.dumps({'path':'input.csv'})}}]}
        elif i==2:
            msg={'role':'assistant','content':'已读取输入文件。接下来验证执行环境。','tool_calls':[{'id':'cmd1','type':'function','function':{'name':'run_command','arguments':json.dumps({'program':'/bin/false','args':[]})}}]}
        else:
            msg={'role':'assistant','content':'验证命令返回非零退出码，未完成验收。'}
        data=json.dumps({'choices':[{'message':msg,'finish_reason':'tool_calls' if 'tool_calls' in msg else 'stop'}]}).encode();self.send_response(200);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(data)));self.end_headers();self.wfile.write(data)
server=ThreadingHTTPServer(('127.0.0.1',0),Model);threading.Thread(target=server.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as root:
    env=os.environ.copy();env.update(XDG_CONFIG_HOME=root,XDG_CACHE_HOME=root)
    proc=subprocess.Popen([os.environ['STUDIO_TEST_BINARY'],'-headless'],stdout=subprocess.PIPE,text=True,env=env)
    try:
        addr=proc.stdout.readline().strip();base,token=addr.split('#')
        def api(path,data=None):
            r=urllib.request.Request(base.rstrip('/')+path,data=json.dumps(data).encode() if data is not None else None,headers={'Content-Type':'application/json','X-Studio-Token':token});return json.load(urllib.request.urlopen(r,timeout=5))['data']
        m=api('/api/config/models',{'name':'本地模型（测试替身）','baseURL':f'http://127.0.0.1:{server.server_port}/v1','model':'test','context':16384,'stream':False});s=api('/api/session',{'title':'执行进展 · 独立测试'});api('/api/session/'+s['id']+'/model',{'model':{'id':m['id'],'providerID':'go'}})
        Path(s['location']['directory'],'input.csv').write_text('hospital,amount\nA,100\n',encoding='utf-8')
        with sync_playwright() as p:
            browser=p.chromium.launch(executable_path='/usr/bin/chromium',headless=True,args=['--no-sandbox']);page=browser.new_page(viewport={'width':1440,'height':900});errors=[];page.on('pageerror',lambda e:errors.append(str(e)));page.goto(addr,timeout=15000)
            expect(page.locator('#send')).to_be_enabled(timeout=10000)
            page.locator('#prompt').fill('检查数据并验证执行环境');page.locator('#send').click()
            expect(page.locator('#history .tool-target').filter(has_text='input.csv')).to_be_visible(timeout=12000)
            expect(page.locator('#history .tool-target').filter(has_text='/bin/false')).to_be_visible(timeout=12000)
            expect(page.locator('#activityProgress')).to_contain_text('2 次调用',timeout=10000)
            expect(page.locator('#activityPhase')).to_have_text('等待你的确认',timeout=10000)
            expect(page.get_by_text('已读取输入文件。接下来验证执行环境。',exact=True)).to_be_visible()
            page.get_by_role('button',name='允许一次').click()
            expect(page.locator('#history details[data-status="failed"] summary')).to_contain_text('退出码 1',timeout=12000)
            expect(page.locator('#activityProgress')).to_contain_text('失败 1',timeout=10000)
            expect(page.get_by_text('验证命令返回非零退出码，未完成验收。',exact=True)).to_be_visible(timeout=10000)
            detail=page.locator('#history details[data-status="failed"]');detail.locator('summary').click();expect(detail.locator('pre')).to_contain_text('命令失败')
            detail.locator('summary').click()
            assert len(calls)==3,len(calls)
            assert not errors,errors
            if os.environ.get('STUDIO_ACTIVITY_SCREENSHOT'):page.screenshot(path=os.environ['STUDIO_ACTIVITY_SCREENSHOT'])
            page.set_viewport_size({'width':800,'height':650});expect(page.locator('#activityProgress')).to_be_visible();expect(page.locator('#prompt')).to_be_visible()
            browser.close();print('PASS: live runtime tool target, ordinary status text, approval, failed exit code, counts, preserved details, narrow layout; 3 model requests')
    finally:
        proc.send_signal(signal.SIGINT);proc.wait(timeout=10);server.shutdown()
