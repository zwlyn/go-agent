import os,subprocess,tempfile,signal, json, threading, urllib.request, time
# Linux: go build -o /tmp/studio08-linux . ; python tests/browser_workflow.py
# Uses a temporary configuration directory and a local model test double.
from http.server import ThreadingHTTPServer,BaseHTTPRequestHandler
from pathlib import Path
from playwright.sync_api import sync_playwright,expect
class Model(BaseHTTPRequestHandler):
 def log_message(self,*args): pass
 def do_POST(self):
  req=json.loads(self.rfile.read(int(self.headers['Content-Length'])))
  msg=req['messages'][-1]; content=msg.get('content',''); tools=req.get('tools',[])
  if msg['role']=='user' and content=='create plan':
   response={'role':'assistant','content':'','tool_calls':[{'id':'plan_todo','type':'function','function':{'name':'todowrite','arguments':json.dumps({'todos':[{'content':'检查项目','status':'in_progress'}]})}}]}
  elif msg['role']=='user' and content.startswith('write '):
   name=content.split(' ',1)[1]; response={'role':'assistant','content':'','tool_calls':[{'id':'call_'+name,'type':'function','function':{'name':'write_file','arguments':json.dumps({'path':name,'content':'UI verified'})}}]}
  else: response={'role':'assistant','content':'任务完成'}
  data=json.dumps({'choices':[{'message':response,'finish_reason':'stop'}]}).encode();self.send_response(200);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(data)));self.end_headers();self.wfile.write(data)
server=ThreadingHTTPServer(('127.0.0.1',0),Model);threading.Thread(target=server.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as root:
 env=os.environ.copy();env['XDG_CONFIG_HOME']=root;env['XDG_CACHE_HOME']=root
 proc=subprocess.Popen([os.environ.get('STUDIO_TEST_BINARY','/tmp/studio08-linux'),'-headless'],stdout=subprocess.PIPE,text=True,env=env)
 try:
  addr=proc.stdout.readline().strip();print('app service started',flush=True);base,token=addr.split('#');
  def api(path,data=None):
   r=urllib.request.Request(base.rstrip('/')+path,data=json.dumps(data).encode() if data is not None else None,headers={'Content-Type':'application/json','X-Studio-Token':token});return json.load(urllib.request.urlopen(r))['data']
  m=api('/api/config/models',{'name':'UI test provider','baseURL':f'http://127.0.0.1:{server.server_port}/v1','model':'test','context':8192,'stream':False});s=api('/api/session',{'title':'UI test task'});api('/api/session/'+s['id']+'/model',{'model':{'id':m['id'],'providerID':'go'}})
  Path(s['location']['directory'],'AGENTS.md').write_text('PROJECT_UI_RULE',encoding='utf-8')
  with sync_playwright() as p:
   browser=p.chromium.launch(executable_path='/usr/bin/chromium',headless=True,args=['--no-sandbox']);page=browser.new_page(viewport={'width':1440,'height':900}); errors=[];page.on('pageerror',lambda e:errors.append(str(e)));page.goto(addr,timeout=15000);expect(page.locator('#permissionMode')).to_be_enabled(timeout=10000);expect(page.locator('#permissionMode')).to_have_value('ask');print('UI loaded, mode enabled',flush=True)
   page.locator('#prompt').fill('write approved.txt');page.locator('#send').click();expect(page.get_by_text('需要你的批准')).to_be_visible(timeout=10000);expect(page.locator('#permissionMode')).to_be_disabled();expect(page.locator('#taskStatus')).to_have_text('等待审批',timeout=10000);assert not Path(s['location']['directory'],'approved.txt').exists();page.screenshot(path='studio-07-approval.png');print('Approval card and status visible, no file before approval',flush=True)
   page.locator('#prompt').fill('queued followup');page.locator('#send').click();expect(page.get_by_text('queued followup',exact=True)).to_be_visible(timeout=10000);page.get_by_role('button',name='允许一次').click();expect(page.locator('#inbox')).to_be_hidden(timeout=15000);expect(page.locator('#taskStatus')).to_have_text('已完成',timeout=15000);assert Path(s['location']['directory'],'approved.txt').read_text()=='UI verified';expect(page.locator('#inbox')).to_be_hidden();print('Approved file and queued message executed',flush=True)
   page.locator('#permissionMode').select_option('read_only');expect(page.locator('#permissionHint')).to_have_text('仅允许读取和搜索项目文件');page.locator('#prompt').fill('write blocked.txt');page.locator('#send').click();expect(page.locator('#conversation').get_by_text('write blocked.txt',exact=True)).to_be_visible(timeout=10000);expect(page.locator('#taskStatus')).to_have_text('已完成',timeout=15000);assert not Path(s['location']['directory'],'blocked.txt').exists();print('Read-only blocks forced write tool',flush=True)
   page.locator('#permissionMode').select_option('workspace_edit');expect(page.locator('#permissionHint')).to_have_text('自动修改项目文件；命令仍需审批');page.locator('#prompt').fill('write auto.txt');page.locator('#send').click();expect(page.locator('#conversation').get_by_text('write auto.txt',exact=True)).to_be_visible(timeout=10000);expect(page.locator('#taskStatus')).to_have_text('已完成',timeout=15000);assert Path(s['location']['directory'],'auto.txt').exists();print('Automatic edit works',flush=True)
   page.on('dialog',lambda d:d.dismiss());page.locator('#permissionMode').select_option('full_access');expect(page.locator('#permissionMode')).to_have_value('workspace_edit');print('Full access confirmation cancellation works',flush=True)
   page.locator('#projectContext').click();expect(page.get_by_text('PROJECT_UI_RULE',exact=True)).to_be_visible();page.locator('#projectDialog').get_by_role('button',name='关闭',exact=True).last.click()
   page.locator('#permissionMode').select_option('plan');expect(page.locator('#permissionHint')).to_contain_text('计划模式');page.locator('#prompt').fill('create plan');page.locator('#send').click();expect(page.locator('#todoList')).to_contain_text('检查项目',timeout=15000);expect(page.locator('#todoPanel')).to_be_visible();print('Project rules and plan checklist visible',flush=True)
   assert not errors,errors
   browser.close()
 finally:
  proc.send_signal(signal.SIGINT);proc.wait(timeout=10);server.shutdown()
