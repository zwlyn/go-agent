"""Optional real browser integration; no bypass of browser/network policy.
Run after a Linux build: STUDIO_TEST_BINARY=/tmp/studio105-linux python tests/browser_workbench.py
"""
import os, json, subprocess, tempfile, signal, urllib.request
from playwright.sync_api import sync_playwright, expect

with tempfile.TemporaryDirectory() as root:
 env=os.environ.copy();env['XDG_CONFIG_HOME']=root;env['XDG_CACHE_HOME']=root
 proc=subprocess.Popen([os.environ.get('STUDIO_TEST_BINARY','/tmp/studio105-linux'),'-headless'],stdout=subprocess.PIPE,text=True,env=env)
 try:
  addr=proc.stdout.readline().strip();base,token=addr.split('#')
  def api(path,data=None):
   request=urllib.request.Request(base.rstrip('/')+path,data=json.dumps(data).encode() if data is not None else None,headers={'Content-Type':'application/json','X-Studio-Token':token});return json.load(urllib.request.urlopen(request))['data']
  api('/api/preferences',{'theme':'dark','fontSize':16,'defaultMode':'ask','includeIgnored':False})
  api('/api/config/models',{'name':'UI test provider','baseURL':'http://127.0.0.1:12345/v1','model':'test','context':8192,'stream':False})
  api('/api/session',{'title':'Workbench interaction test'})
  with sync_playwright() as p:
   browser=p.chromium.launch(executable_path='/usr/bin/chromium',headless=True,args=['--no-sandbox']);page=browser.new_page(viewport={'width':1440,'height':900});errors=[];page.on('pageerror',lambda e:errors.append(str(e)));page.goto(addr,timeout=15000)
   expect(page.locator('#title')).to_have_text('Workbench interaction test',timeout=10000)
   expect(page.locator('html')).to_have_attribute('data-theme','dark')
   expect(page.locator('#review')).to_be_hidden();page.locator('#toggle').click();expect(page.locator('#review')).to_be_visible();expect(page.locator('#toggle')).to_have_attribute('aria-expanded','true')
   grip=page.locator('#sidebarGrip');grip.focus();grip.press('ArrowRight');expect(grip).to_have_attribute('aria-valuenow','260');page.wait_for_timeout(800);assert api('/api/preferences/layout')['sidebarWidth']==260
   page.locator('#toggleSidebar').click();expect(page.locator('.sidebar')).to_be_hidden();page.locator('#toggleSidebar').click();expect(page.locator('.sidebar')).to_be_visible()
   page.locator('#closeWorkspace').click();expect(page.locator('#review')).to_be_hidden();page.locator('#prompt').fill('wrapped input\n' * 12);assert page.locator('#prompt').evaluate('(e)=>e.clientHeight')>60
   # Live output belongs to the same timeline; deterministic fixture avoids any real model call.
   assert page.locator('#conversation #history').count()==1 and page.locator('#conversation #live').count()==1
   page.set_viewport_size({'width':800,'height':650});page.locator('#toggle').click();expect(page.locator('#closeWorkspace')).to_be_visible();page.locator('#closeWorkspace').click();expect(page.locator('#prompt')).to_be_visible()
   assert not errors,errors;browser.close();print('PASS: real workbench navigation, saved layout, theme and narrow-window controls')
 finally:
  proc.send_signal(signal.SIGINT);proc.wait(timeout=10)
