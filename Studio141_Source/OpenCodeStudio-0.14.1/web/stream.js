'use strict';
// Incremental SSE parser; UTF-8 bytes are decoded by TextDecoder in app.js.
class StudioSSE {
  constructor(onEvent){this.onEvent=onEvent;this.buffer='';this.data=[];}
  push(chunk){this.buffer+=chunk;if(this.buffer.length>4*1024*1024)throw Error('SSE frame too large');let i;while((i=this.buffer.indexOf('\n'))>=0){let line=this.buffer.slice(0,i).replace(/\r$/,'');this.buffer=this.buffer.slice(i+1);if(!line){if(this.data.length){const raw=this.data.join('\n');this.data=[];try{this.onEvent(JSON.parse(raw))}catch(e){if(!(e instanceof SyntaxError))throw e}}}else if(line.startsWith('data:')){this.data.push(line.slice(5).replace(/^ /,''));if(this.data.length>10000)throw Error('SSE frame too large')}}}
}
if(typeof module!=='undefined')module.exports=StudioSSE;
