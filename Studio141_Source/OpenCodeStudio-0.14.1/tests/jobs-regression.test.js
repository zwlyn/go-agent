'use strict';
const assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm');
const nodes=new Map(),pending=[];
const $=id=>{if(!nodes.has(id))nodes.set(id,{textContent:'',children:[],scrollTop:0,querySelectorAll:()=>[],replaceChildren(){this.children=[]},append(...a){this.children.push(...a)}});return nodes.get(id)};
const ctx=vm.createContext({$,sessionAPI:id=>id,api:()=>new Promise((resolve,reject)=>pending.push({resolve,reject})),el:(tag,cls,text)=>({tag,text}),setInterval(){}});
vm.runInContext(fs.readFileSync('web/extensions.js','utf8'),ctx);
const run=s=>vm.runInContext(s,ctx);
(async()=>{
 run("jobViewID='a'");const a=run('loadJobs()'),b=run('loadJobs()');
 pending[1].resolve({data:[]});await b;const latest=$('jobsList')._studioSignature;
 pending[0].resolve({data:[{id:"obsolete",kind:"shell",status:"running"}]});await a;assert.equal($('jobsList')._studioSignature,latest);
 const old=run('loadJobs()'),fresh=run('loadJobs()');pending[3].resolve({data:[]});await fresh;pending[2].reject(Error('obsolete'));await old;assert.equal($('jobsError').textContent,'');
 const bad=run('loadJobs()');pending[4].reject(Error('real error'));await bad;assert.equal($('jobsError').textContent,'real error');const retry=run('loadJobs()');pending[5].resolve({data:[]});await retry;assert.equal($('jobsError').textContent,'');
 const other=run('loadJobs()');run("jobViewID='b'");pending[6].reject(Error('other chat'));await other;assert.equal($('jobsError').textContent,'');
 console.log('PASS: obsolete and cross-chat job responses ignored');
})().catch(e=>{console.error(e);process.exitCode=1});
