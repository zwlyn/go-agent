"""Real browser + local Go API; native picker is tested manually on Windows.
Run: STUDIO_TEST_BINARY=/path/to/linux-build python tests/browser_directory.py
"""
import os, subprocess, tempfile, signal, json, urllib.request
from pathlib import Path
from playwright.sync_api import sync_playwright, expect
with tempfile.TemporaryDirectory() as root:
    env=os.environ.copy();env['XDG_CONFIG_HOME']=root;env['XDG_CACHE_HOME']=root
    proc=subprocess.Popen([os.environ.get('STUDIO_TEST_BINARY','/tmp/studio091-linux'),'-headless'],stdout=subprocess.PIPE,text=True,env=env)
    try:
        address=proc.stdout.readline().strip();base,token=address.split('#');base=base.rstrip('/')
        def api(path,data=None):
            r=urllib.request.Request(base+path,data=json.dumps(data).encode() if data is not None else None,headers={'Content-Type':'application/json','X-Studio-Token':token});return json.load(urllib.request.urlopen(r))['data']
        first=Path(root,'Project One');first.mkdir();second=Path(root,'中文项目');second.mkdir()
        api('/api/projects',{'directory':str(first)})
        with sync_playwright() as pw:
            browser=pw.chromium.launch(executable_path='/usr/bin/chromium',headless=True,args=['--no-sandbox'])
            page=browser.new_page(viewport={'width':1440,'height':900});errors=[];page.on('pageerror',lambda e:errors.append(str(e)))
            page.goto(address,timeout=12000)
            expect(page.locator('.project-button')).to_contain_text('Project One',timeout=10000)
            page.locator('#new').click();expect(page.locator('#browseTask')).to_be_visible();expect(page.locator('#recentProject')).to_be_visible()
            page.locator('#projectPath').fill(str(first/'missing'));page.locator('#create').click();expect(page.locator('#newError')).to_contain_text('文件夹不存在');assert not api('/api/session')
            page.locator('#projectPath').fill(str(second));page.locator('#taskTitle').fill('New task');page.locator('#create').click();expect(page.locator('#newDialog')).not_to_be_visible();expect(page.locator('#directory')).to_have_text(str(second));assert api('/api/session')[0]['location']['directory']==str(second)
            page.locator('#new').click();expect(page.locator('#projectPath')).to_have_value(str(second));page.locator('#useDefaultWorkspace').click();expect(page.locator('#projectPath')).not_to_have_value(str(second));page.locator('#newDialog header button').click()
            page.locator('#addProject').click();expect(page.locator('#browseProject')).to_be_visible();page.locator('#manageInput').fill(str(first));page.locator('#manageSave').click();expect(page.locator('#manageDialog')).not_to_be_visible();assert len(api('/api/projects'))==2
            print('Real UI: validation, new task, recent selection, default directory, add-project dedupe passed');assert not errors,errors
            browser.close()
    finally:
        proc.send_signal(signal.SIGINT);proc.wait(timeout=10)
