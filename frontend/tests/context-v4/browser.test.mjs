// Run in an isolated headless context. Vite writes no application artifacts; every request is intercepted.
import {build} from 'vite';
import react from '@vitejs/plugin-react-swc';
import tailwind from '@tailwindcss/vite';
import {resolve,join} from 'node:path';
import {mkdir,readFile} from 'node:fs/promises';
import {test,before,after} from 'node:test';
import assert from 'node:assert/strict';
import {chromium,expect} from '@playwright/test';
const root=import.meta.dirname, project=resolve(root,'../..');
const origin='https://context-fixture.invalid',shots=process.env.IQ_SHOTS_DIR||'E:/iqlater-deploy/tests/v5-shots';
let browser;
const assets=new Map();
before(async()=>{
  const result=await build({root:project,configFile:false,logLevel:'error',cacheDir:join(root,'.cache'),plugins:[react(),tailwind()],resolve:{alias:{'@/features/system/data/system':join(root,'isolation.ts'),'@/stores/projectStore':join(root,'isolation.ts'),'@/gql/graphql':join(root,'isolation.ts'),'@':join(project,'src')}},build:{rolldownOptions:{input:join(root,'index.html')},write:false,minify:false,assetsInlineLimit:2048}});
  for(const bundle of [result].flat()) for(const f of bundle.output) assets.set(f.fileName.endsWith('index.html')?'/index.html':'/'+f.fileName,f.code??f.source);
  assert(assets.has('/index.html'));
  await mkdir(shots,{recursive:true});
  browser=await chromium.launch({headless:true});
});
after(async()=>{await browser?.close()});
const shot=async(page,name)=>{
  await page.screenshot({path:join(shots,name+'.png'),fullPage:!await page.getByRole('dialog').count(),animations:'disabled'});
};
const btn=(scope,name)=>scope.getByRole('button',{name,exact:typeof name==='string'});
const click=async(scope,name)=>btn(scope,name).click();
function attributionSample(session,partial,restricted) {
  const total=session?20:7, processed=partial?16:total;
  const row=(dimension,kind,name,first,repeated,extra={})=>({
    dimension,kind,name,first,repeated,raw:first+repeated,definitions:0,arguments:0,results:0,calls:0,
    occurrences:3,tools:0,cost:restricted?null:(first+repeated)/10000,unused:false,roundID:session?'sample-2':'synthetic-round',step:2,position:2,...extra,
  });
  const categories=[['tool_result',1000,4500],['assistant',300,1200],['tool_definition',200,800],['skill',200,300],['user',100,400],['system',100,400],['inject',100,400]];
  return {total,processed,rounds:session?3:1,measured:processed,covered:processed,priced:restricted?0:processed,costed:restricted?0:processed,
    input:10000,cached:8700,output:247,coveredInput:10000,raw:10000,first:2000,repeated:8000,inputCost:restricted?null:1,totalCost:restricted?null:1.5,truncated:false,canInspect:!restricted,
    rows:[...categories.map(([kind,a,b])=>row('category',kind,'',a,b)),
      ...categories.slice(3).map(([kind,a,b])=>row('detail',kind,'',a,b)),
      row('detail','mcp_result','',1000,4500),row('detail','mcp_call','',300,1200),row('detail','mcp_definition','',200,800),
      row('tool','tool','mcp__inventory__read',1400,6100,{tools:1,calls:2,definitions:500,arguments:1500,results:5500}),
      row('tool','tool','mcp__files__find',100,400,{tools:1,definitions:500,unused:!partial}),
      row('mcp','mcp','inventory',1400,6100,{tools:1,calls:2,definitions:500,arguments:1500,results:5500}),
      row('mcp','mcp','files',100,400,{tools:1,definitions:500,unused:!partial}),
      row('skill','skill','inventory-review',200,300,{results:500}),
      ...restricted?[]:[row('file','file','stock.csv',1300,5700,{calls:2,arguments:1500,results:5500})],
    ]};
}
function fixture(name,scenario,run,viewport={width:1536,height:980}){
  test(name,async()=>{
    const context=await browser.newContext({viewport,acceptDownloads:true,locale:'zh-CN',timezoneId:'Asia/Shanghai',serviceWorkers:'block',reducedMotion:'reduce'});
    const page=await context.newPage(), errors=[],requests=[],unexpected=[];
    page.setDefaultTimeout(scenario.startsWith('long-')?14000:4500);
    if(scenario==='long-replay'){
      const raw=(await readFile(process.env.IQ_REPLAY_METADATA,'utf8')).replace(/^\uFEFF/,'');
      const snapshot=JSON.parse(raw);
      assert.equal(snapshot.data.canInspect,false);
      assert.equal(snapshot.data.steps.length,103);
      assert.equal(snapshot.detail.calls.length,103);
      assert(snapshot.data.blocks.every(b=>/^b\d+$/.test(b.id)&&!b.file&&!b.text&&!b.arguments));
      await page.addInitScript(value=>{window.__replayData=value},snapshot);
    }
    if(scenario==='session' && process.env.IQ_PAIR_METADATA){
      const samples=JSON.parse(await readFile(process.env.IQ_PAIR_METADATA,'utf8'));
      assert.deepEqual(samples.map(x=>x.detail.calls[0].inputTokens),[580961,620433]);
      assert(samples.every(x=>!x.data.canInspect && x.data.blocks.every(b=>/^b\d+$/.test(b.id)&&!b.file&&!b.text&&!b.arguments)));
      await page.addInitScript(value=>{window.__pair=value},samples);
    }
    let release;
    const hold = new Promise(res=>{release=res});
    const batches=[];
    let retried=false;
    page.on('pageerror',err=>errors.push(err.message));
    await page.addInitScript(()=>{Object.defineProperty(navigator,'clipboard',{value:{writeText:async text=>window.__testCopy=text}})});
    await context.route('**/*',async route=>{
      const req=route.request(),url=new URL(req.url());
      if(url.origin===origin && assets.has(url.pathname))return route.fulfill({body:assets.get(url.pathname),contentType:({'js':'application/javascript','css':'text/css','html':'text/html','woff2':'font/woff2'})[url.pathname.split('.').at(-1)]||'application/octet-stream'});
      if(url.origin===origin && url.pathname==='/admin/graphql' && req.method()==='POST'){
        const {query,variables:v}=req.postDataJSON();
        if(query.includes('roundTokenAttribution(')){
          const session=scenario==='attribution-session';
          assert.equal(req.headers()['x-project-id'],'demo-project');assert.equal(req.headers()['cache-control'],'no-store');
          assert.equal(v.session,session);assert.equal(v.roundID,session?'sample-1':'synthetic-round');
          assert.doesNotMatch(query,/roundContextContent|firstUserQuery|requestBody|arguments\s*\{/);
          if(scenario.startsWith('attribution-'))requests.push(v);
          if(scenario==='attribution-error' && requests.length===1)return route.fulfill({status:503});
          if(session && requests.length===2)await hold;
          if(page.isClosed())return;
          const sample=attributionSample(session,session&&requests.length===1,scenario.startsWith('attribution-restricted'));
          if(scenario==='mcp-none')sample.rows=[
            { ...sample.rows.find(r=>r.dimension==='tool'),kind:'harness_tool',name:'read' },
            { ...sample.rows.find(r=>r.dimension==='tool'),kind:'tool',name:'list_mcp_resources',calls:0 },
          ];
          if(scenario==='mcp-loaded')sample.rows=sample.rows.filter(r=>r.dimension!=='mcp'||r.calls===0);
          if(scenario==='mcp-unknown')sample.rows=sample.rows.map(r=>r.dimension==='mcp'&&r.calls?{...r,name:''}:r);
          return route.fulfill({json:{data:{roundTokenAttribution:sample}}});
        }
        if(scenario==='session'||scenario==='tail-missing'){
          assert.equal(req.headers()['x-project-id'],'demo-project');
          const op=query.includes('roundSessionSnapshots(')?'roundSessionSnapshots':query.includes('roundInsight(')?'roundInsight':'roundContext';
          const id=v.traceID??v.roundID;
          assert.match(id,/^sample-[12]$/); requests.push({op,id});
          const value=await page.evaluate(({op,id})=>{
            const samples=window.__samples;
            if(op==='roundSessionSnapshots')return {truncated:false,rounds:samples.map((s,i)=>({roundID:`sample-${i+1}`,requestID:s.detail.calls.at(-1).requestID,startedAt:s.detail.calls.at(-1).startedAt,stepCount:s.detail.calls.length}))};
            const s=samples[id==='sample-1'?0:1];
            return op==='roundInsight'?{...s.detail,round:{...s.detail.round,id}}:s.data;
          },{op,id});
          return route.fulfill({json:{data:{[op]:value}}});
        }
        if(query.includes('roundContext(')&&scenario.startsWith('long-')){
          if(req.headers()['x-project-id']!=='demo-project'||req.headers()['cache-control']!=='no-store'||!Number.isInteger(v.start)||v.start<0||v.start>102)unexpected.push('invalid page query');
          batches.push(v.start);
          if(scenario==='long-paged')await hold;
          if(scenario==='long-recover' && v.start<=89 && v.start+8>89 && !retried){retried=true;return route.fulfill({status:503})}
          if(page.isClosed())return;
          const response=await page.evaluate(start=>window.__contextPage(start),v.start);
          return route.fulfill({json:{data:{roundContext:response}}});
        }
        if(!/roundContextContent|roundToolDiagnostic/.test(query)||req.headers()['x-project-id']!=='demo-project'||req.headers()['cache-control']!=='no-store')unexpected.push('bad content request');
        requests.push(v);
        if(query.includes('roundToolDiagnostic'))return route.fulfill({json:{data:{roundToolDiagnostic:{description:'核对测试结果',command:'go test ./...',errorExcerpt:'Error: Not equal\nexpected: "failed"\nactual: "canceled"',output:'Exit code: 1',truncated:true}}}});
        if(scenario==='error' && requests.length===1)return route.fulfill({status:503});
        const pixel='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=';
        const text=v.view!=='block'?JSON.stringify({sampleView:v.view,requestID:v.requestID}):v.blockID.startsWith('img-')?JSON.stringify({type:'input_image',image_url:'data:image/png;base64,'+pixel}):v.blockID==='skill'?'# 库存分析\n\n**只读**\n\n![no](https://never.invalid/pixel)\n\n<script>window.__unsafe=true</script>\n'+Array.from({length:95},(_,i)=>`sample-line-${i}`).join('\n'):JSON.stringify({fixture:v.blockID,rows:['SKU-0021','SKU-0030']});
        return route.fulfill({json:{data:{roundContextContent:{text,arguments:v.view==='block'?JSON.stringify({source:'test-only'}):'',truncated:false}}}});
      }
      unexpected.push(url.pathname);return route.abort();
    });
    try{
      await page.goto(origin+'/index.html?scenario='+scenario);
      await page.locator('#root > *').first().waitFor();
      await run(page,requests,{release,batches});
      assert.deepEqual(errors,[]);assert.deepEqual(unexpected,[]);
    }catch(err){
      console.log(name,errors,unexpected,requests.slice(-1));
      await shot(page,'fail-'+name).catch(()=>{});throw err;
    }finally{release();await context.close()}
  });
}
fixture('session','session',async(p,requests)=>{
  await expect(btn(p,'会话上下文')).toHaveAttribute('aria-expanded','false');assert.equal(requests.length,0);
  await click(p,'会话上下文');
  const position=p.getByTestId('snapshot-position');
  await expect(position).toContainText('最新请求');
  assert.equal(requests.filter(x=>x.op==='roundContext'&&x.id==='sample-1').length,0);
  if(process.env.IQ_PAIR_METADATA){
    await expect(p.locator('body')).toContainText('620,433');
    await click(p,'计量依据'); await shot(p,'39-pair-2643');
  }else{
    await expect(position).toContainText('第 7 / 7 步');
    await p.getByLabel('切换请求',{exact:true}).first().selectOption('1');
    await expect(position).toContainText('历史快照'); await click(p,'最新请求'); await expect(position).toContainText('第 7 / 7 步');
  }
  await p.getByRole('combobox',{name:'选择快照轮次'}).click();
  await p.getByRole('option',{name:/第 1 轮/}).click(); await expect(position).toContainText('历史快照');
  await expect(position).toContainText('第 1 / 1 步');
  if(process.env.IQ_PAIR_METADATA){
    await expect(p.locator('body')).toContainText('580,961');
    await click(p,'计量依据');await shot(p,'38-pair-2583');
    await click(p,'详细模式');await expect(p.locator('[data-context-legend] [data-kind="tool_attachment:image"]')).toBeVisible();
    await shot(p,'40-pair-detail');
  }
  await click(p,'最新请求');await expect(position).toContainText('最新请求');
  await click(p,'会话上下文');await expect(position).toHaveCount(0);
});
fixture('seven','seven',async p=>{
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('2');
  const keys=['system','tool_definition','user','inject','skill','assistant','tool_result'];
  await expect(p.locator('[data-context-legend] button')).toHaveCount(7);
  assert.deepEqual(await p.locator('[data-context-legend] button').evaluateAll(nodes=>nodes.map(n=>n.dataset.kind)),keys);
  await shot(p,'41-seven');
  await p.locator('[data-context-chart] [data-kind=inject]').press('Enter');
  await expect(p.getByLabel('来源',{exact:true})).toHaveValue('group:inject');
  await expect(p.locator('tbody tr')).toHaveCount(1);await expect(p.locator('tbody')).toContainText('环境快照');
  await p.locator('[data-context-legend] [data-kind=user]').click();
  await expect(p.locator('tbody')).not.toContainText('环境快照');
  await click(p,'矩形分区'); await shot(p,'42-rect');
});
fixture('tail-missing','tail-missing',async p=>{
  await click(p,'会话上下文');await expect(p.getByTestId('snapshot-position')).toContainText('第 7 / 7 步');
  await expect(p.getByLabel('切换请求',{exact:true}).first()).toHaveValue('6');
  await expect(p.getByRole('status')).toContainText('未保留完整内容块');
  await expect(p.locator('[data-context-chart]')).toHaveCount(0);
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('5');
  await expect(p.locator('[data-context-chart=bar]')).toBeVisible();
});
fixture('window','standard',async(p,requests)=>{
  await expect(p.getByText('上下文窗口',{exact:true}).first()).toBeVisible();
  const step=p.getByLabel('切换请求',{exact:true}).first();
  await step.selectOption('2');
  await expect(step).toHaveValue('2');
  for (const i of [0,1]) {
    await btn(p,'上一步').nth(i).click();await expect(step).toHaveValue('1');
    await btn(p,'下一步').nth(i).click();await expect(step).toHaveValue('2');
  }
  const bar=p.locator('[data-context-chart="bar"]');
  await expect(bar).toBeVisible();
  const width=await bar.locator('button[data-kind]').evaluateAll(nodes=>nodes.reduce((s,b)=>s+parseFloat(b.style.width),0));
  assert(Math.abs(width-118000/128000*100)<0.001);
  await expect(p.locator('[data-context-legend] [data-kind="tool_result"]')).toContainText('30,025');
  await expect(p.locator('[data-context-legend] [data-kind="tool_result"]')).toContainText('66.78%');
  await expect(btn(p,'计量依据')).toHaveAttribute('aria-expanded','false');
  await click(p,'计量依据');await expect(p.locator('[data-context-basis]')).toContainText('44,960');
  await expect(p.locator('[data-context-basis]')).toContainText('+73,040');
  await shot(p,'01-window');
  for(const label of ['方格','按顺序','放大已用','整个窗口','按来源','矩形分区']){
    await click(p,label);await expect(btn(p,label)).toHaveAttribute('aria-pressed','true');
    if(label==='方格'){await expect(p.getByText(/400 格/)).toBeVisible();await shot(p,'02-grid')}
  }
  await click(p,'增量');await click(p,'全量');
  await click(p,'#4');await expect(step).toHaveValue('3');
  await click(p,'#1');await expect(btn(p,'上一步').first()).toBeDisabled();
  await click(p,'整轮');
  for(const o of ['total','bytes','time','count','seq'])await p.getByLabel('排序',{exact:true}).selectOption(o);
  const search=p.getByPlaceholder('查找名称或路径');
  await search.fill('xxx-missing');await expect(p.getByText('无匹配内容')).toBeVisible();await search.fill('');
  await p.getByLabel('来源',{exact:true}).selectOption('mcp_result');
  await expect(p.locator('button[title="inventory.query · 查询结果"]')).toHaveCount(1);
  await p.getByLabel('来源',{exact:true}).selectOption('');await click(p,'本步');
  assert.equal(requests.length,0);
});
fixture('tiny','tiny',async p=>{
  await expect(p.locator('body')).toContainText('999,442');await expect(p.locator('body')).toContainText('1,000,000');
  await expect(btn(p,'对比上一步')).toBeDisabled();await shot(p,'03-tiny');
  await click(p,'方格');await click(p,'放大已用');await expect(btn(p,'放大已用')).toHaveAttribute('aria-pressed','true');
});
fixture('unknown','unknown',async p=>{
  await expect(p.locator('body')).toContainText('未知');await expect(btn(p,'放大已用')).toHaveCount(0);await shot(p,'04-unknown');
});
fixture('missing','missing',async p=>{
  await expect(p.getByRole('status').filter({hasText:/未保留完整内容块/})).toBeVisible();
  await expect(p.locator('p').filter({hasText:/未保留完整内容块/})).toBeVisible();
  await expect(p.getByRole('button',{name:'重新解析'})).toHaveCount(0);
});
fixture('restricted','restricted',async(p,requests)=>{
  await expect(p.locator('body')).toContainText('当前仅可看目录');await click(p,'请求快照');
  const d=p.getByRole('dialog');await expect(d).toBeVisible();for(const label of ['请求','响应']){if(await btn(d,label).isEnabled())await click(d,label)}
  await shot(p,'05-restricted');assert.equal(requests.length,0);
});
fixture('snapshot','standard',async(p,requests)=>{
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('0');await click(p,'请求快照');const d=p.getByRole('dialog');
  await expect(d).toBeVisible();assert.equal(requests.length,0);
  await d.getByLabel('搜索目录').fill('missing-test');await expect(d.getByText('无可显示的条目')).toBeVisible();
  await d.getByLabel('搜索目录').fill('');
  await click(d,'请求');await expect(d.locator('pre')).toContainText('request');
  await click(d,'响应');await expect(d.locator('pre')).toContainText('response');
  await shot(p,'06-response');await click(d,'结构化');await d.getByLabel('切换请求').selectOption('2');await click(d,'定位此步');
  await expect(d).toHaveCount(0);await expect(p.getByLabel('切换请求',{exact:true}).first()).toHaveValue('2');
  assert.deepEqual(requests.map(v=>v.view),['request','response']);
});
fixture('skill','standard',async(p,requests)=>{
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('0');await p.locator('button[title="inventory-review"]').click();
  const d=p.getByRole('dialog');await expect(d.getByRole('heading',{name:'库存分析'})).toBeVisible();
  await shot(p,'07-skill');await click(d,'原文');await expect(d.locator('pre:visible')).toContainText('# 库存分析');
  await click(d,'下页');await expect(d.locator('pre:visible')).toContainText('sample-line-94');await click(d,'上页');
  await d.locator('input[type=search]:visible').fill('sample-line-84');await click(d,'复制本页');
  assert.equal((await p.evaluate(()=>window.__testCopy)).trim(),'sample-line-84');
  assert.equal(await p.evaluate(()=>window.__unsafe),undefined);
  await d.locator('input[type=search]:visible').fill('');await click(d,'Markdown');
  await d.getByText('调用参数',{exact:true}).click();await expect(d.locator('pre:visible')).toContainText('test-only');
  await d.locator('summary').filter({hasText:'关联请求'}).click();await click(d,/^#2 ·/);
  await expect.poll(()=>requests.at(-1)?.requestID).toBe('synthetic-request-2');
  await p.keyboard.press('Escape');await expect(d).toHaveCount(0);
});
fixture('mcp','standard',async p=>{
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('0');await p.locator('button[title="inventory.query · 查询结果"]').click();
  const d=p.getByRole('dialog');await expect(d.locator('pre:visible')).toContainText('SKU-0021');await click(d,'原文');await click(d,'JSON');
  await shot(p,'08-mcp');await d.getByText('调用参数',{exact:true}).click();await expect(d.locator('pre:visible')).toHaveCount(2);
});
fixture('compression','standard',async p=>{
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('3');await click(p,'对比上一步');const d=p.getByRole('dialog');
  await expect(d).toContainText('86,000');await expect(d).toContainText('确认压缩');await shot(p,'09-diff');
  await d.locator('summary').filter({hasText:'保留'}).click();await p.keyboard.press('Escape');await expect(d).toHaveCount(0);
  const events=p.getByLabel('事件类型');for(const key of ['compact','suspected','model','inject','all'])await events.selectOption(key);
  await events.selectOption('suspected');await click(p,/疑似压缩/);await expect(d).toContainText('疑似压缩');await p.keyboard.press('Escape');await expect(d).toHaveCount(0);
  await p.locator('button').filter({has:p.locator('span[title="reports/stock.md"]')}).click();await expect(d).toContainText('reports/stock.md');await shot(p,'10-file');
});
fixture('retry','error',async(p,requests)=>{
  await click(p,'请求快照');const d=p.getByRole('dialog');await click(d,'请求');await click(d,'重试');await expect(d.locator('pre')).toContainText('request');assert.equal(requests.length,2);
});
fixture('mobile','standard',async p=>{
  await click(p,'方格');await shot(p,'11-mobile');assert.ok(await p.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1));
},{width:390,height:844});

async function tab(p, id) {
  const control = p.locator(`[data-tab="${id}"]`);
  await control.click(); await expect(control).toHaveAttribute('aria-pressed','true');
}
fixture('attribution-session','attribution-session',async(p,requests,{release})=>{
  const section=p.getByTestId('session-attribution');assert.equal(requests.length,0);
  await section.locator('button[aria-expanded]').click();
  await expect(section.locator('progress')).toHaveAttribute('value','16');
  await section.locator('[data-attribution-group=mcp]').click();
  await expect(section.locator('[data-attribution-unused]')).toHaveCount(0);
  release();await expect(section.locator('progress')).toHaveCount(0);
  await expect(section.locator('[data-mcp-state=active]')).toContainText('2 个去重调用块');
  await expect(section.locator('[data-attribution-unused]')).toBeVisible();
  await section.locator('[data-attribution-expand]').first().click();
  const detail=section.locator('[data-attribution-evidence]').first();
  await expect(detail).toContainText('5,500');await expect(detail).toContainText('1,500');
  await detail.locator('[data-attribution-locate]').click();await expect(p.locator('body')).toHaveAttribute('data-evidence','sample-2:2');
  await shot(p,'44-attribution-session');
  await section.locator('[data-attribution-unused]').click();await expect(section.locator('[data-attribution-row]')).toHaveCount(1);
  await expect(section.locator('[data-attribution-ranking]')).toContainText('files');
  await section.locator('[data-attribution-search]').fill('absent');await expect(section.getByText('没有匹配的来源。')).toBeVisible();
  await click(section,'重新分析');await expect.poll(()=>requests.length).toBe(3);assert.deepEqual(requests.map(r=>r.refresh),[false,false,true]);
  await section.locator('button[aria-expanded]').first().click();await expect(p.getByTestId('token-attribution')).toHaveCount(0);
});
for(const [state,label] of [['none','未检测到 MCP 服务'],['loaded','未观察到调用'],['unknown','无法确定服务名称']]){
  fixture('mcp-state-'+state,'mcp-'+state,async p=>{
    await tab(p,'tokens');const panel=p.getByTestId('token-attribution');
    await panel.locator('[data-attribution-group=mcp]').click();
    await expect(panel.locator(`[data-mcp-state=${state}]`)).toContainText(label);
    if(state==='none'){
      await expect(panel).toContainText('2 种具名工具，其中 1 种有调用记录');
      await expect(panel.locator('[data-attribution-row]')).toHaveCount(0);
    }
    if(state==='unknown')await expect(panel.locator('[data-attribution-ranking]')).toContainText('未识别的 MCP 服务');
    await panel.screenshot({path:join(shots,`mcp-${state}.png`),animations:'disabled'});
    await panel.locator('[data-mcp-tools]').click();
    await expect(panel.locator('[data-attribution-group=tool]')).toHaveAttribute('aria-pressed','true');
    if(state==='none'){
      await expect(panel.locator('[data-tool-source=harness_tool]')).toBeVisible();
      await expect(panel.locator('[data-tool-source=tool]')).toBeVisible();
    }else{
      await expect(panel.locator('[data-tool-source=mcp]').first()).toContainText('MCP · inventory');
      await panel.locator('[data-attribution-search]').fill('inventory');
      await expect(panel.locator('[data-attribution-row]')).toHaveCount(1);
    }
  },{width:900,height:800});
}
fixture('attribution-round','attribution-round',async(p,requests)=>{
  await tab(p,'overview');const panel=p.getByTestId('token-attribution');
  await expect(panel.locator('[data-finding=unused]')).toContainText('500');await shot(p,'45-attribution-overview');
  await tab(p,'tokens');await expect(panel).toHaveAttribute('data-mode','tokens');
  for(const dimension of ['category','detail','mcp','skill','file','tool']){
    await panel.locator(`[data-attribution-group=${dimension}]`).click();await expect(panel.locator('[data-attribution-row]').first()).toBeVisible();
  }
  for(const metric of ['cost','first','repeated','total']){
    const control=panel.locator(`[data-attribution-metric=${metric}]`);await control.click();await expect(control).toHaveAttribute('aria-pressed','true');
    if(metric==='cost')await expect(panel).not.toContainText('currencies.format');
    if(metric==='repeated')await expect(panel.locator('[data-attribution-ranking]')).toContainText('76.25%');
  }
  await panel.locator('[data-attribution-basis]').click();await expect(panel).toContainText('8,700');
  await tab(p,'resources');await expect(panel.locator('[data-attribution-group=tool]')).toHaveAttribute('aria-pressed','true');
  await panel.locator('[data-attribution-expand]').first().click();await panel.locator('[data-attribution-evidence] [data-attribution-locate]').click();
  await expect(p.getByLabel('切换请求',{exact:true}).first()).toHaveValue('1');assert(requests.every(r=>r.session===false));
  await expect(p.locator('[data-attribution-target=true]')).toHaveCount(1);
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('0');await expect(p.locator('[data-attribution-target=true]')).toHaveCount(0);
});
fixture('attribution-retry','attribution-error',async(p,requests)=>{
  await tab(p,'tokens');await click(p.getByRole('alert'),'重试');await expect(p.getByTestId('token-attribution')).toBeVisible();assert.equal(requests.length,2);
});
fixture('attribution-mobile','attribution-restricted&lang=en&dark',async p=>{
  await tab(p,'tokens');const panel=p.getByTestId('token-attribution');
  await panel.locator('[data-attribution-group=file]').click();await expect(panel.locator('[data-attribution-row]')).toHaveCount(0);
  await panel.locator('[data-attribution-group=tool]').click();await panel.locator('[data-attribution-metric=cost]').click();
  await expect(panel.locator('[data-attribution-row]')).toHaveCount(0);
  await panel.locator('[data-attribution-metric=total]').click();await panel.locator('[data-attribution-expand]').first().click();
  await expect(panel).not.toContainText('roundInsights.');assert(await panel.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
  await shot(p,'46-attribution-mobile');
},{width:390,height:844});
fixture('tabs','standard',async p=>{
  await expect(p.locator('[data-tab]')).toHaveCount(8);
  for (const [i,id] of ['overview','time','tokens','resources','events','requests','context','technical'].entries()) {
    await tab(p,id);
    if (id!=='technical') {
      await shot(p,`${12+i}-${id}`);
      assert.ok(await p.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),id);
    }else await expect(p.locator('body')).toHaveAttribute('data-technical','opened');
  }
});
fixture('export','standard',async p=>{
  for (const view of ['events','requests']) {
    await tab(p,view);
    const field=p.getByLabel('筛选记录');
    for(const label of ['类型','排序']){
      const control=p.getByLabel(label,{exact:true});
      for (const value of await control.locator('option').evaluateAll(opts=>opts.map(o=>o.value))) {
        await control.selectOption(value);await expect(control).toHaveValue(value);
      }
    }
    await click(p,'重置');await field.fill('unmatched');await expect(btn(p,'导出筛选结果')).toBeDisabled();
    await field.fill('synthetic-request-3');await expect(p.locator('tbody tr')).toHaveCount(1);
    const [file]=await Promise.all([p.waitForEvent('download'),btn(p,'导出筛选结果').click()]);
    assert.equal(file.suggestedFilename(),'round-requests.csv');
    const chunks=[]; for await(const chunk of await file.createReadStream())chunks.push(chunk);
    const csv=Buffer.concat(chunks).toString('utf8'); assert.equal(csv.trim().split('\n').length,2);
    assert.match(csv,/synthetic-request-3/);assert.doesNotMatch(csv,/sample-line-|SKU-0021|synthetic-request-4/);
    await click(p,'重置');await expect(field).toHaveValue('');
  }
});
fixture('drill','standard',async p=>{
  const d=p.getByRole('dialog');
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('2');
  await p.locator('button[aria-label^="技能注入 ·"]').first().click();
  await expect(p.getByLabel('来源',{exact:true})).toHaveValue('group:skill');
  await click(p,'按顺序');await p.locator('button[aria-label*=" · inventory-review ·"]').first().click();
  await expect(d).toBeVisible();await p.keyboard.press('Escape');await expect(d).toHaveCount(0);
  await click(p,'方格');const cells=p.locator('button[tabindex="-1"][aria-label][title]');
  await expect(cells).toHaveCount(400);await cells.first().click();await expect(d).toBeVisible();
  await d.getByRole('button',{name:/Close|关闭/}).click();await expect(d).toHaveCount(0);
  await tab(p,'tokens');
  for(const label of ['非缓存','输出','输入'])await click(p,label);
  await btn(p,/^#2 ·/).click();const range=p.getByLabel('请求序号');await expect(range).toHaveValue('1');
  await click(p,'‹');await expect(range).toHaveValue('0');await click(p,'›');await range.press('ArrowRight');await expect(range).toHaveValue('2');
  await click(p,/查看本步上下文/);await expect(p.getByLabel('切换请求',{exact:true}).first()).toHaveValue('2');
  await tab(p,'time');await p.locator('button[aria-label^="#1 "]').first().click();await expect(d).toBeVisible();
});
fixture('dark-en','tiny&dark&lang=en',async p=>{
  await expect(p.getByText('Context window',{exact:true})).toBeVisible();await click(p,'Grid');await shot(p,'19-dark-en');
});
fixture('truncated','truncated',async p=>{await expect(p.getByText(/部分步骤超出分析上限/)).toBeVisible()});
fixture('file-count','standard',async(p,requests)=>{
  // Both call and result have path/action, but each pair is a single operation.
  await expect(p.getByText(/文件活动 · 2 个文件 \/ 3 条记录/)).toBeVisible();
  await expect(p.locator('button span[title="data/stock.csv"]')).toHaveCount(2);
  await expect(p.locator('button span[title="reports/stock.md"]')).toHaveCount(1);
  await click(p,'整轮');await p.locator('button[title="write · 回传"]').click();
  const d=p.getByRole('dialog');await expect(d).toContainText('reports/stock.md');
  await d.locator('summary').filter({hasText:'调用参数'}).click();await expect(d).toContainText('test-only');
  assert.equal(requests.at(-1).blockID,'report-result');await shot(p,'20-file-result');
});
fixture('tooltips','standard',async p=>{
  await p.getByLabel('切换请求',{exact:true}).first().selectOption('2');
  for(const mode of ['矩形分区','方格']){
    const icon=btn(p,mode);await expect(icon.locator('svg')).toHaveCount(1);await icon.click();
    for(const group of ['按来源','按顺序']){
      await click(p,group);
      const tiles=p.locator('[data-context-chart] button[title][aria-label]');
      const info=await tiles.evaluateAll(nodes=>nodes.map(n=>[n.title,n.getAttribute('aria-label')]));
      const valid=info.filter(([title])=>title.includes('占估算合计')||title.includes('剩余空间'));
      assert.equal(valid.length,mode==='方格'?400:group==='按来源'?7:14);
      assert(valid.every(([title,label])=>title===label&&title.includes('Token')));
      await p.locator('button[title*="占估算合计"]').first().hover();
      await p.locator('button[title*="剩余空间"]').last().hover();
    }
  }
  await expect(btn(p,'#3')).toHaveAttribute('title',/#3 · 118,000 Token/);
  await btn(p,'#3').hover();await expect(p.locator('span[title="demo/standard"]')).toBeVisible();
});
fixture('directory-pages','large',async p=>{
  await expect(p.locator('tbody tr')).toHaveCount(30);await click(p,'›');
  await expect(p.locator('button[title="额外记录 47"]')).toBeVisible();await click(p,'‹');
  await expect(p.locator('button[title="额外记录 47"]')).toHaveCount(0);
  await p.getByLabel('事件类型').selectOption('model');await click(p,/切换模型/);
  const d=p.getByRole('dialog');await expect(d).toContainText('模型切换');await d.getByLabel(/对比基准/).selectOption('0');
  await expect(d).toContainText('16,000 → 70,400');await shot(p,'21-custom-baseline');
});
fixture('technical-tools','technical',async(p,requests)=>{
  await tab(p,'technical');await expect(p.getByText('工具统计',{exact:true})).toBeVisible();
  await expect(p.getByText('工具状态',{exact:true})).toBeVisible();
  const timeline=p.locator('table').first().locator('tbody tr');await expect(timeline).toHaveCount(7);
  const row=timeline.nth(5);await row.click();
  await expect(p.getByRole('tab',{name:'工具 1'})).toHaveAttribute('aria-selected','true');
  await expect(p.getByText('测试失败',{exact:true})).toBeVisible();assert.equal(requests.length,0);
  await click(p,'查看诊断');await expect(p.getByText('核对测试结果')).toBeVisible();
  assert.deepEqual(requests,[{traceID:'synthetic-round',requestID:'synthetic-request-6',toolIndex:0}]);
  await p.getByText('命令',{exact:true}).click();await p.getByText('输出',{exact:true}).click();
  await expect(p.getByText('go test ./...',{exact:true})).toBeVisible();await expect(p.getByText('Exit code: 1',{exact:true})).toBeVisible();
  await shot(p,'22-technical-tools');await click(p,'收起诊断');await expect(p.getByText('核对测试结果')).toHaveCount(0);
  await p.getByRole('tab',{name:'概览'}).click();await p.getByRole('tab',{name:'尝试 1'}).click();
  await expect(p.getByRole('tabpanel')).toContainText('200');await shot(p,'23-attempt');
  await p.getByRole('tab',{name:'工具 1'}).click();await click(p,'查看诊断');await expect(p.getByText('核对测试结果')).toBeVisible();
  await timeline.first().click();await expect(p.getByText('核对测试结果')).toHaveCount(0);assert.equal(requests.length,2);
  await row.locator('div.absolute.flex').hover();await expect(p.locator('[role="tooltip"]:not([data-state="closed"])')).toContainText('#6 demo/standard');
  await row.locator('div[data-slot="tooltip-trigger"]:not(.flex)').hover();await expect(p.locator('[role="tooltip"]:not([data-state="closed"])')).toContainText('本次调用前的间隔');
  await shot(p,'24-timeline-tooltip');
});

const switchStep = (page, oneBased) => page.getByLabel('切换请求',{exact:true}).first().selectOption(String(oneBased-1));
const byNumber = (page, n) => page.locator(`button[aria-label="#${n}"]`);
async function checkPeak(page) {
  await expect(page.getByText(/本轮输入峰值 436,853 Token/)).toBeVisible();
  await expect(page.locator('button[aria-label^="#"]')).toHaveCount(103);
  for(const [i,usage] of [[88,'427,141'],[89,'427,636'],[90,'429,728'],[103,'436,853']]) {
    const col=byNumber(page,i);
    assert.ok((await col.getAttribute('title')).startsWith(`#${i} · ${usage} Token`));
    const occupied=await col.evaluate(el=>Array.from(el.children,n=>parseFloat(n.style.height)).reduce((a,b)=>a+b,0));
    const expected=100*Number(usage.replaceAll(',',''))/436853;
    assert(Math.abs(occupied-expected)<0.01,`step ${i} expected ${expected}% of peak; got ${occupied}`);
  }
}
fixture('long-states','long-states',async p=>{
  await checkPeak(p);
  for(const [n, message] of [[90,'未保留完整内容块'],[91,'本步解析失败'],[92,'超出单步分析上限'],[93,'暂不支持']]){
    await switchStep(p,n); await expect(p.locator('body')).toContainText(message);
    if(n===92)await shot(p,'25-oversize');
  }
});
fixture('long-paged','long-paged',async(p,requests,{release,batches})=>{
  await checkPeak(p);
  const loading=p.locator('[data-context-loading=running]');
  await expect(loading).toContainText(/正在解析上下文内容 · \d+ \/ 103 个请求（\d+%）/);
  await expect(loading).toContainText('每批 8 个请求');
  await expect(loading).toContainText('不会调用模型');
  await expect(loading).toContainText('费用和耗时来自已有记录');
  await switchStep(p,90);
  await expect(p.locator('body')).toContainText(/正在解析本步内容|本步内容待加载/);
  await expect(p.locator('body')).not.toContainText('未保留完整内容块');
  await expect(p.locator('body')).toContainText('429,728');
  await shot(p,'26-deferred');release();
  await expect(byNumber(p,90)).not.toHaveAttribute('title',/待加载|正在解析|失败/,{timeout:13000});
  await expect(p.locator('body')).toContainText(/11 个本步附件/);
  await shot(p,'27-loaded');await checkPeak(p);
  await switchStep(p,103);
  await expect(p.locator('body')).toContainText(/11 个本步附件/,{timeout:13000});
  await expect.poll(async()=>p.locator('button[aria-label^="#"][title*="待加载"],button[aria-label^="#"][title*="正在解析"]').count(),{timeout:13000}).toBe(0);
  assert.ok(batches.some(i=>i<=89&&i+8>89),'step 90 must be fetched');
  assert.ok(batches.some(i=>i<=102&&i+8>102),'step 103 must be fetched');
  assert.equal(requests.length,0);await shot(p,'28-end');
  await expect(p.locator('[data-context-loading=done]')).toContainText('共 103 个请求');
});
fixture('long-recover','long-recover',async(p,requests,{batches})=>{
  await switchStep(p,90);await expect(p.locator('body')).toContainText('本步解析失败',{timeout:13000});
  await checkPeak(p);await shot(p,'29-retry');await click(p,'重新解析');
  await expect(p.locator('body')).toContainText(/11 个本步附件/,{timeout:13000});
  assert.ok(batches.filter(i=>i<=89&&i+8>89).length>=2); assert.equal(requests.length,0);
  await expect(p.locator('[data-context-loading=failed]')).toHaveCount(0);
});
fixture('media-input','media-images',async(p,requests)=>{
  await expect(p.locator('body')).toContainText('416,909');await expect(p.locator('body')).toContainText(/11 个本步附件/);
  await expect(p.locator('body')).toContainText('2.87 MiB');
  await expect(p.locator('body')).toContainText('1536 × 960 px');
  await expect(p.locator('button[title^="图片 ·"]')).toHaveCount(0);
  await expect(p.locator('button[title^="未分配 ·"]')).toHaveCount(0);
  await expect(p.locator('button[title^="工具结果 ·"]')).toHaveAttribute('title',/191,704 Token/);
  await shot(p,'30-image-token');
  await click(p,'详细模式');await expect(p.locator('[data-context-legend] [data-kind="image"]')).toContainText('Token');
  await click(p,'内容体积');
  await expect(btn(p,'内容体积')).toHaveAttribute('aria-pressed','true');
  await expect(p.locator('button[title^="图片 ·"]')).toHaveAttribute('title',/2.87 MiB/);
  await shot(p,'31-image-bytes');await click(p,'按顺序');
  const tiny=p.locator('button[title*="微小目录"]:not([title="微小目录"])');
  await expect(tiny).toHaveCount(1);await expect(tiny).toHaveText('');
  await click(p,'方格');await expect(p.locator('button[tabindex="-1"][title][aria-label]')).toHaveCount(400);
  await click(p,'矩形分区');await click(p,'Token 占用');
  await p.getByLabel('附件携带步骤').first().selectOption('2');await expect(p.getByLabel('切换请求',{exact:true}).first()).toHaveValue('2');
  await btn(p,'定位首次').first().click();await expect(p.getByLabel('切换请求',{exact:true}).first()).toHaveValue('0');
  await expect(p.locator('body')).toContainText('1 个本步附件');
  await click(p,'整轮附件'); await expect(p.getByLabel('附件携带步骤')).toHaveCount(11);await expect(p.locator('body')).toContainText('累计携带体积');
  await btn(p,/查看附件/).first().click();const d=p.getByRole('dialog');await expect(d).toContainText('image/png');
  await expect(d).toContainText(/不能用 Base64/);await expect(d).toContainText('205,280 B');await expect(d.locator('img')).toHaveCount(1);
  await expect(d.locator('img')).toHaveAttribute('src',/^data:image\/png;base64,/);await expect(d.locator('img')).toHaveAttribute('referrerpolicy','no-referrer');
  assert.equal(requests.length,1);assert.match(requests[0].blockID,/^img-/);await shot(p,'32-image-detail');
  await p.keyboard.press('Escape');await click(p,'本步附件');await expect(p.getByLabel('附件携带步骤')).toHaveCount(1);assert.equal(requests.length,1);
});
fixture('media-excess','media-excess',async p=>{
  await expect(p.locator('button[title^="未分配 ·"]')).toHaveCount(0);
  await click(p,'计量依据');await expect(p.locator('[data-context-basis]')).toContainText(/-\d/);
  await expect(p.locator('button[title^="图片 ·"]')).toHaveCount(0);
  await click(p,'内容体积');await expect(p.locator('button[title^="图片 ·"]')).toHaveAttribute('title',/2.87 MiB/);
});
fixture('media-others','media-others',async(p,requests)=>{
  await click(p,'内容体积');
  for(const [kind,label] of [['file','文件附件'],['audio','音频'],['video','视频'],['opaque','不透明内容'],['other','未识别内容']]){
    await expect(p.locator(`button[title^="${label} ·"]`)).toHaveAttribute('title',/1.0 KiB/);
    await p.getByLabel('来源',{exact:true}).selectOption(kind);await p.locator(`button[title="测试 ${kind}"]`).click();
    const d=p.getByRole('dialog');await expect(d).toContainText(/Base64|不透明|未识别/);await expect(d).toContainText(`"fixture": "${kind}"`);await p.keyboard.press('Escape');await expect(d).toHaveCount(0);
  }
  assert.deepEqual(requests.map(x=>x.blockID),['file','audio','video','opaque','other']);await shot(p,'33-others');
});
if(process.env.IQ_REPLAY_METADATA)fixture('long-replay','long-replay',async(p,requests)=>{
  await checkPeak(p);await switchStep(p,90);
  await expect(p.locator('body')).toContainText(/13 个本步附件/,{timeout:13000});
  const expected=await p.evaluate(()=>window.__replayData.data.steps.map(s=>s.blockIDs.length));
  assert(expected[89]>=1374 && expected[102]>=1406);
  await expect(p.getByText(`内容目录 · ${expected[89]}`,{exact:true})).toBeVisible();
  await expect(p.locator('body')).toContainText('429,728');await shot(p,'34-replay-90');
  await switchStep(p,103);await expect(p.locator('body')).toContainText('436,853');
  await expect(p.getByText(`内容目录 · ${expected[102]}`,{exact:true})).toBeVisible();
  await expect.poll(async()=>p.locator('button[aria-label^="#"][title*="待加载"],button[aria-label^="#"][title*="正在解析"]').count(),{timeout:30000}).toBe(0);
  const titles=await p.locator('button[aria-label^="#"]').evaluateAll(nodes=>nodes.map(n=>n.title));
  assert.equal(titles.length,103);
  assert.equal(titles.filter(t=>/待加载|正在解析|未保留|失败|超出单步|暂不支持/.test(t)).length,0);await shot(p,'35-replay-103');
  for(let i=0;i<expected.length;i++){
    assert(expected[i]>0);
    await switchStep(p,i+1);
    await expect(p.getByText(`内容目录 · ${expected[i]}`,{exact:true})).toBeVisible();
    await expect(byNumber(p,i+1)).toHaveAttribute('aria-pressed','true');
  }
  await switchStep(p,74);await expect(p.locator('body')).toContainText(/12 个本步附件/);
  await expect(byNumber(p,74)).toHaveAttribute('title',/^#74 · 416,909 Token/);
  await expect(p.locator('button[title^="未分配 ·"]')).toHaveCount(0);
  await click(p,'计量依据');await expect(p.locator('[data-context-basis]')).toContainText('416,909');
  await expect(p.locator('button[title^="图片 ·"]')).toHaveCount(0);await shot(p,'37-replay-token');
  await click(p,'内容体积');await expect(p.locator('button[title^="图片 ·"]')).toHaveCount(1);await shot(p,'36-replay-volume');assert.equal(requests.length,0);
});
