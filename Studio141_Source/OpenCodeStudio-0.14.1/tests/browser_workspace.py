"""Real Chromium + Go API. Requires permitted localhost and Playwright. No mock DOM."""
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
    proc=subprocess.Popen([os.environ.get('STUDIO_TEST_BINARY','/tmp/studio092-linux'),'-headless'],stdout=subprocess.PIPE,text=True,env=env)
    try:
        address=proc.stdout.readline().strip();base,token=address.split('#');base=base.rstrip('/')
        def api(path,data=None):
            r=urllib.request.Request(base+path,data=json.dumps(data).encode() if data is not None else None,headers={'Content-Type':'application/json','X-Studio-Token':token});return json.load(urllib.request.urlopen(r))['data']
        project=Path(root,'Project');project.mkdir();(project/'src').mkdir();(project/'src'/'hello.txt').write_text('unselected\nreference-unique\nlast',encoding='utf-8')
        local=Path(root,'attachment.txt');local.write_text('external-unique',encoding='utf-8')
        m=api('/api/config/models',{'baseURL':f'http://127.0.0.1:{model.server_port}/v1','model':'test','name':'Test'})
        s=api('/api/session',{'title':'Workspace test','location':{'directory':str(project)}});api('/api/session/'+s['id']+'/model',{'model':{'id':m['id'],'providerID':'go'}})
        with sync_playwright() as pw:
            browser=pw.chromium.launch(executable_path='/usr/bin/chromium',headless=True,args=['--no-sandbox'])
            page=browser.new_page(viewport={'width':1440,'height':900});errors=[];page.on('pageerror',lambda e:errors.append(str(e)));page.on('dialog',lambda d:d.accept())
            page.goto(address,timeout=12000)
            expect(page.locator('#fileTree')).to_contain_text('src');page.locator('.tree-entry').filter(has_text='src').click();expect(page.locator('#fileTree')).to_contain_text('hello.txt')
            page.locator('#prompt').fill('inspect @hello');expect(page.locator('#mentionResults')).to_contain_text('src/hello.txt');page.locator('#prompt').press('Enter');expect(page.locator('#referenceDialog')).to_be_visible();page.locator('#referenceStart').fill('2');page.locator('#referenceEnd').fill('2');page.locator('#applyRange').click();expect(page.locator('#referencePreview')).to_have_text('reference-unique');page.locator('#referenceAdd').click();expect(page.locator('#attachmentChips')).to_contain_text('hello.txt:2-2')
            page.locator('#localFiles').set_input_files(str(local));expect(page.locator('#attachmentChips')).to_contain_text('attachment.txt')
            page.locator('#send').click();expect(page.locator('#conversation')).to_contain_text('received',timeout=15000);assert received and 'reference-unique' in received[0] and 'external-unique' in received[0] and 'unselected' not in received[0]
            expect(page.locator('#attachmentChips')).not_to_contain_text('hello.txt');assert not errors,errors;browser.close();print('UI: tree, @ reference, selected range, local attachment and actual provider request passed')
    finally:
        proc.send_signal(signal.SIGINT);proc.wait(timeout=10);model.shutdown()
