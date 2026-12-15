"""Browser regression: local workbook attachment, preview, direct send without confirm. Requires permitted localhost."""
import os, subprocess, tempfile, signal, json, urllib.request, threading
from pathlib import Path
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from playwright.sync_api import sync_playwright, expect
received=[]
class Model(BaseHTTPRequestHandler):
    def do_POST(self):
        received.append(self.rfile.read(int(self.headers['Content-Length'])).decode())
        body=json.dumps({'choices':[{'message':{'role':'assistant','content':'received'}}]}).encode()
        self.send_response(200);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(body)));self.end_headers();self.wfile.write(body)
model=ThreadingHTTPServer(('127.0.0.1',0),Model);threading.Thread(target=model.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as root:
    env=os.environ.copy();env['XDG_CONFIG_HOME']=root;env['XDG_CACHE_HOME']=root
    proc=subprocess.Popen([os.environ.get('STUDIO_TEST_BINARY','/tmp/studio095-linux'),'-headless'],stdout=subprocess.PIPE,text=True,env=env)
    try:
        address=proc.stdout.readline().strip();base,token=address.split('#');base=base.rstrip('/')
        def api(path,data=None):
            r=urllib.request.Request(base+path,data=json.dumps(data).encode() if data is not None else None,headers={'Content-Type':'application/json','X-Studio-Token':token});return json.load(urllib.request.urlopen(r))['data']
        project=Path(root,'Project');project.mkdir();(project/'src').mkdir();(project/'src'/'hello.txt').write_text('unselected\nreference-unique\nlast',encoding='utf-8')
        local=Path(root,'attachment.csv');local.write_text('id,name,amount\n001,测试,1.25\n002,第二行,2.75\n',encoding='utf-8')
        m=api('/api/config/models',{'baseURL':f'http://127.0.0.1:{model.server_port}/v1','model':'test','name':'Test'})
        s=api('/api/session',{'title':'Workspace test','location':{'directory':str(project)}});api('/api/session/'+s['id']+'/model',{'model':{'id':m['id'],'providerID':'go'}})
        with sync_playwright() as pw:
            browser=pw.chromium.launch(executable_path='/usr/bin/chromium',headless=True,args=['--no-sandbox'])
            page=browser.new_page(viewport={'width':1440,'height':900});errors=[];dialogs=[];page.on('pageerror',lambda e:errors.append(str(e)));page.on('dialog',lambda d:(dialogs.append(d.message),d.dismiss()))
            page.goto(address,timeout=12000)
            expect(page.locator('#prompt')).to_be_enabled();page.locator('#localFiles').set_input_files(str(local));expect(page.locator('#attachmentChips')).to_contain_text('attachment.csv');page.locator('.attachment-name').click();expect(page.locator('#tableDialog')).to_be_visible();expect(page.locator('#tableGrid')).to_contain_text('001');expect(page.locator('#tableGrid')).to_contain_text('测试');page.locator('#tableDialog button[value=cancel]').first.click();page.locator('#prompt').fill('分析表格');page.locator('#send').click();expect(page.locator('#conversation')).to_contain_text('received',timeout=15000);assert received and 'table_id' in received[0];assert not dialogs,dialogs;assert not errors,errors;browser.close();print('UI: workbook, preview, and direct send passed')
    finally:
        proc.send_signal(signal.SIGINT);proc.wait(timeout=10);model.shutdown()
