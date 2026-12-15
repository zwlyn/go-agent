'use strict';
// Presentation state only. Execution, permissions and history remain owned by the Go API.
let timelineMessages=[], followTimeline=true, timelineFrame=0, phaseBySession=new Map();
const timeline=$('conversation');
function nearTimelineEnd(){return timeline.scrollHeight-timeline.scrollTop-timeline.clientHeight<=72}
function captureTimeline(){const rect=timeline.getBoundingClientRect();let anchor=null;for(const n of $('history').children){if(n.dataset.messageId&&n.getBoundingClientRect().bottom>rect.top){anchor={id:n.dataset.messageId,top:n.getBoundingClientRect().top-rect.top};break}}return {follow:followTimeline,top:timeline.scrollTop,anchor}}
function restoreTimeline(s){if(!s)return;if(s.follow){timeline.scrollTop=timeline.scrollHeight}else{const n=s.anchor&&[...$('history').children].find(n=>n.dataset.messageId===s.anchor.id);timeline.scrollTop=n?timeline.scrollTop+n.getBoundingClientRect().top-timeline.getBoundingClientRect().top-s.anchor.top:s.top;}updateLatestButton()}
function updateLatestButton(){$('jumpLatest').hidden=!current||followTimeline||nearTimelineEnd()}
function jumpToLatest(){followTimeline=true;timeline.scrollTop=timeline.scrollHeight;updateLatestButton()}
function resetTimeline(){timelineMessages=[];renderTaskProgress();followTimeline=true;timeline.scrollTop=0;updateLatestButton();$('jumpMessages').disabled=true}
function setTimelineMessages(items){timelineMessages=items;renderTaskProgress();$('jumpMessages').disabled=!items.length;if($('jumpDialog').open)renderJumpResults()}
// Scroll only when following; users can inspect old code while new text arrives.
timeline.addEventListener('scroll',()=>{if(timelineFrame)return;timelineFrame=requestAnimationFrame(()=>{timelineFrame=0;followTimeline=nearTimelineEnd();updateLatestButton()})},{passive:true});
$('jumpLatest').onclick=jumpToLatest;
function locateMessage(id){const n=[...$('history').children].find(x=>x.dataset.messageId===id);if(!n){toast('该消息不在当前已加载的聊天中');return false}followTimeline=false;n.scrollIntoView({block:'center',behavior:'auto'});n.classList.add('search-located');setTimeout(()=>n.classList.remove('search-located'),1800);updateLatestButton();return true}
function renderJumpResults(){const root=$('jumpResults'),q=$('jumpQuery').value.trim().toLocaleLowerCase();root.replaceChildren();let count=0;for(const m of [...timelineMessages].reverse()){const text=messagePlain(m);if(q&&!text.toLocaleLowerCase().includes(q))continue;const b=el('button','jump-row');b.type='button';b.append(el('span','jump-role',m.type==='user'?'你':'Agent'),el('span','jump-preview',text.replace(/\s+/g,' ').slice(0,180)||'工具执行记录'));b.onclick=()=>{$('jumpDialog').close();locateMessage(m.id)};root.append(b);count++}if(!count)root.append(el('p','empty-small muted','没有匹配消息'))}
$('jumpMessages').onclick=()=>{$('jumpQuery').value='';renderJumpResults();$('jumpDialog').showModal();$('jumpQuery').focus()};$('jumpQuery').oninput=renderJumpResults;
// Human-readable tool titles with actual status rather than a fabricated progress percentage.
const toolLabels={browser:"浏览器操作",terminal_exec:'启动 Agent PTY',write_stdin:'终端输入 / 查询',terminal_end:'结束 Agent PTY',read_file:'读取文件',list_files:'浏览目录',glob_files:'查找文件',grep_text:'搜索内容',edit_file:'修改文件',edit_ranges:'多区间修改',write_file:'写入文件',patch:'应用补丁',run_command:'执行命令',shell:'终端命令',websearch:'联网搜索',webfetch:'读取网页',get_weather:'查询天气',todowrite:'更新计划',question:'询问用户',subagent:'子 Agent',job_status:'查询后台任务',job_cancel:'取消后台任务',mcp_list:'发现 MCP 工具',mcp_call:'调用 MCP 工具',read_spreadsheet:'读取表格',query_spreadsheet:'查询表格',analyze_spreadsheet:'分析表格',export_spreadsheet_analysis:'导出表格',read_session_history:'找回历史原文',read_tool_output:'读取日志',repo_map:'代码检索',discover_tools:'发现工具',opencode_session_rename:'更新任务名称'};
const toolStates={pending:'待执行',running:'执行中',finished:'已完成',failed:'失败',denied:'已拒绝',interrupted:'已中断',skipped:'已跳过'};
// Compact summaries are derived from executor records, not inferred task completion.
function activityPreview(value,limit=120){
 if(typeof value!=='string')return '';
 // Do not surface likely credentials in the always-visible preview. Full details remain opt-in.
 if(/(?:api[-_ ]?key|access[-_ ]?token|\btoken\b|--(?:key|auth|credential)\b|authorization|bearer\s|password|passwd|secret|sk-[a-z0-9_-]{8,}|gh[pousr]_[a-z0-9]+|https?:\/\/[^\s/]+:[^\s/]+@)/i.test(value))return '（可能包含凭证，展开查看）';
 const text=value.replace(/[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069]/g,' ').replace(/\s+/g,' ').trim();
 const chars=Array.from(text);return chars.length>limit?chars.slice(0,limit).join('')+'…':text;
}
function activityArgs(c){try{const a=typeof c.state?.input==='string'?JSON.parse(c.state.input):c.state?.input;return a&&typeof a==='object'&&!Array.isArray(a)?a:{}}catch{return {}}}
function toolTarget(c){
 const a=activityArgs(c),v=(x)=>typeof x==='string'?x:'',path=v(a.path||a.file||a.file_path),table=[v(a.table_id),v(a.sheet)].filter(Boolean).join(' / ');let target='';
 switch(c.name){
 case 'shell': case 'terminal_exec': target=v(a.command)||v(a.program);break;
 case 'run_command': target=[v(a.program),...(Array.isArray(a.args)?a.args.filter(x=>typeof x==='string'):[])].join(' ');break;
 case 'read_file': target=path+(Number.isInteger(a.offset)&&a.offset>0?' · 第 '+a.offset+' 行起':'');break;
 case 'write_file': case 'edit_file': case 'edit_ranges': case 'list_files': target=path;break;
 case 'grep_text': case 'glob_files': case 'repo_map': target=[v(a.query||a.pattern),path,v(a.strategy)].filter(Boolean).join(' · ');break;
 case 'read_spreadsheet': target=table||'查看已附加工作簿';break;
 case 'query_spreadsheet': target=[v(a.operation),table].filter(Boolean).join(' · ');break;
 case 'analyze_spreadsheet': {const op=({headers:'检查表头',group:'分组汇总',join:'关联数据',reconcile:'核对金额'})[a.operation]||v(a.operation);target=[op,v(a.left?.sheet),v(a.right?.sheet)].filter(Boolean).join(' · ');break;}
 case 'export_spreadsheet_analysis': target=v(a.export_path||a.output_path||a.path)||table;break;
 case 'todowrite': {const todos=Array.isArray(a.todos)?a.todos:[];const active=todos.find(x=>x&&x.status==='in_progress');target=active?v(active.content):(todos.length?todos.filter(x=>x?.status==='completed').length+'/'+todos.length+' 项计划标记完成':'');break;}
 case 'read_tool_output': target=v(a.log_id)||'查看命令日志列表';break;
 case 'read_session_history': target='回查原始会话记录';break;
 case 'subagent': target=v(a.description||a.task||a.prompt);if(Array.isArray(a.investigations)&&a.investigations.length>=2&&a.investigations.length<=3)target+=' · '+a.investigations.length+'项调查（'+(a.parallelism===2?'双并发':'串行')+'）';break;
 case 'websearch': target=v(a.query||a.q);break;
 case 'webfetch': target=v(a.url);break;
 case 'mcp_call': target=[v(a.server),v(a.tool||a.name)].filter(Boolean).join(' / ');break;
 case 'job_status': case 'job_cancel': target=v(a.job_id||a.id);break;
 default: target=path;break;
 }
 return activityPreview(target);
}
function toolCaption(c){const target=toolTarget(c);return (toolLabels[c.name]||c.name||'工具')+(target?'：'+target:'')}
function toolSummary(c){
 const n=el('summary','tool-summary');if(c.type==='reasoning'){n.append(el('span','tool-title','推理过程'));return n}
 const status=c.state?.status||'',name=toolLabels[c.name]||c.name||'工具',target=toolTarget(c);
 n.append(el('span','tool-title',name));if(target)n.append(el('span','tool-target',target));n.append(el('span','tool-state',toolStates[status]||'执行详情'));n.title=c.name||'';
 if(c.state?.durationMs!==undefined&&Number.isFinite(Number(c.state.durationMs)))n.append(el('span','tool-duration',Number(c.state.durationMs)>=1000?(Number(c.state.durationMs)/1000).toFixed(1)+'s':c.state.durationMs+'ms'));
 if(status==='failed'){if(c.state?.exitCode!==undefined)n.append(el('span','tool-duration','退出码 '+c.state.exitCode));const output=c.state?.output;if(typeof output==='string'){const line=output.split(/\r?\n/,1)[0];if(/^(ERROR:|命令失败[:：]|执行失败[:：])/i.test(line))n.append(el('span','tool-failure-preview',activityPreview(line,100)));}}
 return n;
}
// Count only recorded calls in the loaded portion of the most recent user turn.
// A tool finishing is not proof that the user's task succeeded.
function taskProgress(items){let start=0;for(let i=items.length-1;i>=0;i--)if(items[i].type==='user'){start=i+1;break}
 const tools=items.slice(start).flatMap(m=>(m.content||[]).filter(c=>c.type==='tool'));
 const running=tools.filter(c=>c.state?.status==='running'),pending=tools.filter(c=>c.state?.status==='pending');
 return {total:tools.length,finished:tools.filter(c=>c.state?.status==='finished').length,failed:tools.filter(c=>c.state?.status==='failed').length,other:tools.filter(c=>['denied','interrupted','skipped'].includes(c.state?.status)).length,running,pending,last:tools[tools.length-1]};
}
function renderTaskProgress(){const n=$('activityProgress');if(!n)return;const p=taskProgress(timelineMessages);n.hidden=!current||!p.total;if(n.hidden){n.textContent='';return}
 const counts=['本轮已加载 '+p.total+' 次调用','完成 '+p.finished];if(p.failed)counts.push('失败 '+p.failed);if(p.other)counts.push('拒绝/中断/跳过 '+p.other);if(p.running.length)counts.push('执行中 '+p.running.length);if(p.pending.length)counts.push('待执行 '+p.pending.length);
 let action=p.running.length&&busy()?'正在：'+toolCaption(p.running[0])+(p.running.length>1?' 等 '+p.running.length+' 项':''):p.last?'最近：'+toolCaption(p.last)+' · '+(toolStates[p.last.state?.status]||'状态未知'):'';
 n.textContent=counts.join(' · ')+(action?'｜'+action:'');
}
function activityEvent(type,d){if(!d.sessionID)return;const labels={'session.execution.started':'正在处理任务','session.tool.updated':'正在处理工具调用','session.model.waiting':'等待模型生成下一步操作','session.text.started':'正在生成回复','session.text.delta':'正在生成回复','session.text.ended':'正在处理模型结果','session.retry.scheduled':'服务暂时不可用，等待重试','session.compaction.started':'正在压缩上下文','session.compaction.fallback':'模型摘要不可用，正在建立本地检查点','session.compaction.overflow':'上下文超限，正在恢复','session.compaction.retry':'压缩完成，重新请求模型','session.compaction.finished':'上下文整理完成','session.verification.started':'正在独立验收','session.verification.updated':'验收结果已返回','session.loop.detected':'检测到重复工具结果，调整策略','session.goal.continued':'完成条件未满足，继续执行','session.steering.delivered':'补充指令已生效'};const before=phaseBySession.get(d.sessionID);if(labels[type])phaseBySession.set(d.sessionID,labels[type]);if(/^session\.execution\.(succeeded|failed|interrupted)$/.test(type))phaseBySession.delete(d.sessionID);if(d.sessionID===current&&(type!=='session.text.delta'||before!==labels[type]))renderActivity()}
function renderActivity(){const st=taskStates[current]||{},n=$('activityPhase');const pending=Number(st.pending)||0,background=Number(st.background)||0;let label=!current?'选择或创建任务':pending?'等待你的确认':busy()?(phaseBySession.get(current)||'Agent 正在执行'):background?'后台任务仍在运行':st.queued?'队列已暂停':stateLabels[st.state]||'就绪';if(n.textContent!==label)n.textContent=label;$('activityBar').dataset.state=pending?'approval':busy()||background?'running':st.state||'idle';$('activityApprovals').hidden=!pending;$('activityApprovals').textContent='审批 '+pending;$('activityJobs').hidden=!background;$('activityJobs').textContent='后台 '+background;updateLatestButton();renderTaskProgress()}
$('activityApprovals').onclick=()=>{$('permissions').querySelector('button, input, textarea')?.focus({preventScroll:false});$('permissions').scrollTop=0};$('activityJobs').onclick=()=>$('openJobs').click();
function setContextMeter(value){const n=$('contextMeter');n.hidden=value===null;if(value===null)return;const v=Math.max(0,Math.min(100,value));n.setAttribute('aria-valuenow',String(Math.round(v)));n.title='最近一次请求上下文使用约 '+Math.round(value)+'%';n.dataset.level=v>=90?'high':v>=70?'medium':'normal';$('contextFill').style.width=v+'%'}
// Save layout to engine preferences, not localhost storage (the engine port changes on restart).
let layout={sidebarWidth:244,workspaceWidth:330,sidebarOpen:true,workspaceOpen:false},layoutTimer=0,layoutReady=false,layoutSaving=false,layoutDirty=false;
const shell=document.querySelector('.shell');
function boundedWidth(value,min,max){return Math.max(min,Math.min(max,Math.round(Number(value)||min)))}
function applyLayout(){layout.sidebarWidth=boundedWidth(layout.sidebarWidth,180,380);layout.workspaceWidth=boundedWidth(layout.workspaceWidth,240,600);shell.style.setProperty('--sidebar-width',layout.sidebarWidth+'px');shell.style.setProperty('--workspace-width',layout.workspaceWidth+'px');shell.classList.toggle('sidebar-closed',!layout.sidebarOpen);$('review').classList.toggle('hidden',!layout.workspaceOpen);$('sidebarGrip').hidden=!layout.sidebarOpen;$('workspaceGrip').hidden=!layout.workspaceOpen;$('toggleSidebar').setAttribute('aria-expanded',String(layout.sidebarOpen));$('toggle').setAttribute('aria-expanded',String(layout.workspaceOpen));$('toggle').classList.toggle('panel-active',layout.workspaceOpen);for(const [id,key,min,max] of [['sidebarGrip','sidebarWidth',180,380],['workspaceGrip','workspaceWidth',240,600]]){const grip=$(id);grip.setAttribute('aria-valuemin',min);grip.setAttribute('aria-valuemax',max);grip.setAttribute('aria-valuenow',layout[key])}if(typeof resizePrompt==='function'&&!$('prompt').disabled)resizePrompt()}
async function saveLayout(){if(!layoutReady)return;layoutDirty=true;if(layoutSaving)return;layoutSaving=true;try{while(layoutDirty){layoutDirty=false;await api('/api/preferences/layout',{...layout})}}catch(e){toast('界面布局保存失败：'+e.message)}finally{layoutSaving=false}}
function scheduleLayoutSave(){clearTimeout(layoutTimer);layoutTimer=setTimeout(saveLayout,250)}
async function loadWorkbenchPrefs(){try{const p=await api('/api/preferences');prefs=p.data;applyPrefs()}catch(e){toast('无法读取外观设置：'+e.message)}try{const p=await api('/api/preferences/layout');layout={...layout,...p.data};layoutReady=true;applyLayout()}catch(e){toast('无法读取界面布局：'+e.message)}}
function toggleWorkspace(){layout.workspaceOpen=!layout.workspaceOpen;applyLayout();scheduleLayoutSave()}
function toggleSidebar(){layout.sidebarOpen=!layout.sidebarOpen;applyLayout();scheduleLayoutSave()}
$('toggleSidebar').onclick=toggleSidebar;$('closeWorkspace').onclick=()=>{if(layout.workspaceOpen)toggleWorkspace()};
function initGrip(id,key,min,max,direction,def){const grip=$(id);let drag=null;grip.addEventListener('pointerdown',e=>{if(e.button!==0)return;e.preventDefault();drag={id:e.pointerId,x:e.clientX,width:layout[key]};grip.setPointerCapture(e.pointerId);shell.classList.add('resizing')});grip.addEventListener('pointermove',e=>{if(!drag||drag.id!==e.pointerId)return;layout[key]=boundedWidth(drag.width+(e.clientX-drag.x)*direction,min,max);applyLayout()});const end=e=>{if(!drag||drag.id!==e.pointerId)return;drag=null;shell.classList.remove('resizing');scheduleLayoutSave()};grip.addEventListener('pointerup',end);grip.addEventListener('pointercancel',end);grip.addEventListener('lostpointercapture',end);grip.addEventListener('dblclick',()=>{layout[key]=def;applyLayout();scheduleLayoutSave()});grip.addEventListener('keydown',e=>{let value=layout[key];if(e.key==='ArrowRight')value+=16*direction;else if(e.key==='ArrowLeft')value-=16*direction;else if(e.key==='Home')value=min;else if(e.key==='End')value=max;else return;e.preventDefault();layout[key]=boundedWidth(value,min,max);applyLayout();scheduleLayoutSave()})}
initGrip('sidebarGrip','sidebarWidth',180,380,1,244);initGrip('workspaceGrip','workspaceWidth',240,600,-1,330);
document.addEventListener('keydown',e=>{if(e.defaultPrevented||e.isComposing||e.keyCode===229||document.querySelector('dialog[open]')||!$('contextMenu').hidden)return;const target=e.target,typing=target?.matches?.('input,textarea,select,[contenteditable=true]');if(!typing&&e.ctrlKey&&!e.shiftKey&&!e.altKey&&e.key.toLowerCase()==='b'){e.preventDefault();toggleSidebar()}if(!typing&&e.ctrlKey&&e.shiftKey&&!e.altKey&&e.key.toLowerCase()==='j'){e.preventDefault();if(!$('jumpMessages').disabled)$('jumpMessages').click()}});
window.addEventListener('resize',()=>{if(typeof resizePrompt==='function')resizePrompt();if(followTimeline)jumpToLatest()});
applyLayout();renderActivity();
// The dock grows for approvals/todos; preserve follow behavior when viewport height changes.
if(typeof ResizeObserver==='function')new ResizeObserver(()=>{if(followTimeline)jumpToLatest();else updateLatestButton()}).observe(timeline);
