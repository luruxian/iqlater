import test from 'node:test';
import assert from 'node:assert/strict';
import ts from 'typescript';
import {readFileSync} from 'node:fs';
const source=ts.transpileModule(readFileSync(new URL('./context-pages.ts',import.meta.url),'utf8'),{compilerOptions:{target:ts.ScriptTarget.ES2023,module:ts.ModuleKind.ESNext}}).outputText;
const {mergeContextPage}=await import('data:text/javascript;base64,'+Buffer.from(source).toString('base64'));
const page=start=>({canInspect:false,steps:Array.from({length:103},(_,i)=>{const active=i>=start-1&&i<start+8;return {requestID:'r'+i,state:active?'ready':'deferred',available:active,blockIDs:active?['shared','b'+i]:[],event:active&&i===start?'model':''}}),blocks:[{id:'shared'},...Array.from({length:103},(_,i)=>({id:'b'+i}))]});
test('103 steps: first, latest and priority pages merge without duplicate blocks or step references',()=>{let a=page(95);for(const i of [88,0,8,40,8,48,32,16,24,56,64,72,80,88,96])a=mergeContextPage(a,page(i),i);assert.equal(a.blocks.length,104);assert.equal(a.steps.filter(s=>s.available).length,103);assert.deepEqual(a.blocks.find(b=>b.id==='shared').steps,Array.from({length:103},(_,i)=>i));assert.equal(a.steps[88].event,'model')});
test('mismatched request, permissions and missing block cannot be mixed into a page',()=>{const a=page(95);let b=page(0);b.steps[2].requestID='foreign';assert.throws(()=>mergeContextPage(a,b,0));assert.throws(()=>mergeContextPage(a,{...page(0),canInspect:true},0));assert.throws(()=>mergeContextPage({...a,blocks:[]},{...page(0),blocks:[]},0))});
