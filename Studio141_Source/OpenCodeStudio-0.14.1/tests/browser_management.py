# Browser integration through a route-backed transport: real Go API and HTML/JS,
# no browser network request to loopback. SSE disabled for this test; polling remains real.
import json, os, subprocess, tempfile, urllib.request, urllib.error, signal
from pathlib import Path
from playwright.sync_api import sync_playwright, expect
with tempfile.TemporaryDirectory() as root:
 env=os.environ.copy();env['XDG_CONFIG_HOME']=root;env['XDG_CACHE_HOME']=root
 proc=subprocess.Popen([os.getenv('STUDIO_TEST_BINARY','/tmp/studio09-linux'),'-headless'],stdout=subprocess.PIPE,text=True,env=env)
 try:
  addr=proc.stdout.readline().strip();base,token=addr.split('#');base=base.rstrip('/')
  def api(path,data=None,method=None):
   r=urllib.request.Request(base+path,data=json.dumps(data).encode() if data is not None else None,method=method,headers={'Content-Type':'application/json','X-Studio-Token':token});return json.load(urllib.request.urlopen(r))['data']
  p=Path(root,'my-project');p.mkdir();(p/'hello.txt').write_text('first\nSearchNeedle_123 is here\n',encoding='utf-8')
  project=api('/api/projects',{'directory':str(p)});s=api('/api/session',{'title':'Test chat','location':{'directory':str(p)}});api('/api/config/models',{'name':'Test','baseURL':'http://127.0.0.1:12345/v1','model':'test','stream':False});
  with sync_playwright() as pw:
   browser=pw.chromium.launch(executable_path='/usr/bin/chromium',headless=True,args=['--no-sandbox']);page=browser.new_page(viewport={'width':1440,'height':900});errors=[];page.on('pageerror',lambda e:errors.append(str(e)))
   # use browser route fulfillment, not mocked responses for app or actions
   def proxy(route):
    req=route.request;path=req.url.split('https://studio-ui.test',1)[1]
    if path.startswith('/api/event'):route.fulfill(status=503,body='event stream not part of UI test');return
    headers={'X-Studio-Token':token,'Content-Type':req.headers.get('content-type','application/json')};body=req.post_data_buffer
    try:
     with urllib.request.urlopen(urllib.request.Request(base+path,data=body,method=req.method,headers=headers),timeout=10) as r:route.fulfill(status=r.status,headers=dict(r.headers),body=r.read())
    except urllib.error.HTTPError as e:route.fulfill(status=e.code,headers=dict(e.headers),body=e.read())
   page.route('https://studio-ui.test/**',proxy);page.goto('https://studio-ui.test/#'+token,timeout=12000)
   expect(page.locator('.project-button')).to_contain_text('my-project',timeout=10000);print('Project and real API loaded',flush=True)
   page.locator('.project-button').click(button='right');expect(page.get_by_role('menuitem',name='在资源管理器中打开')).to_be_visible();page.get_by_role('menuitem',name='编辑').click();page.locator('#manageInput').fill('Renamed project');page.locator('#manageSave').click();expect(page.locator('.project-button')).to_contain_text('Renamed project');assert api('/api/projects')[0]['name']=='Renamed project'
   page.locator('.task').first.click(button='right');page.get_by_role('menuitem',name='置顶').click();expect(page.locator('.task .pin-mark')).to_be_visible();assert api('/api/session/'+s['id'])['pinned'];print('Context menu project rename and chat pin persisted',flush=True)
   page.locator('#search').click();page.locator('#fileSearchTab').click();page.locator('#fullQuery').fill('SearchNeedle_123');page.locator('#runSearch').click();expect(page.locator('.search-hit')).to_contain_text('hello.txt:2:1',timeout=10000);page.locator('.search-hit').click();expect(page.locator('.matched-line')).to_contain_text('SearchNeedle_123');page.screenshot(path='/tmp/studio09-file-search.png');page.locator('#fileDialog header button').click();page.locator('#searchDialog header button').click();print('Real file search + line preview passed',flush=True)
   page.locator('#settings').click();page.locator('[data-settings="appearance"]').click();page.locator('#prefTheme').select_option('dark');page.locator('#savePreferences').click();expect(page.locator('html')).to_have_attribute('data-theme','dark');assert api('/api/preferences')['theme']=='dark';print('Theme saved and applied',flush=True);assert not errors,errors
   browser.close()
 finally:
  proc.send_signal(signal.SIGINT);proc.wait(timeout=10)
