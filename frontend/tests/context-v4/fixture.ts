// 职责: 生成完全合成的上下文窗口和多次压缩样本，不含真实客户记录。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/data/schema.ts
import type { ContextBlock, ContextData } from '@/features/round-insights/data/context';
import { roundInsightDetailSchema } from '@/features/round-insights/data/schema';

export function fixture(scenario: string) {
  const tiny = scenario === 'tiny';
  const long = scenario.startsWith('long-');
  const inputs = long ? Array.from({length:103},(_,i)=> i<88 ? 355461+Math.round(71680*i/87) : [427636,429728,430470,430727,431236,431294,432280,432565,434014,434169,436314,436426,436525,436679,436853][i-88]) : tiny ? [558] : [16000, 62000, 118000, 32000, 104500, 38500, 70400];
  if (scenario.startsWith('media-')) for(let i=0;i<inputs.length;i++)inputs[i]=410909+i*1000;
  const calls = inputs.map((inputTokens, i) => {
    const start = Date.UTC(2026, 11, 20, 2, 15, i * 8);
    const t = ['skill', 'read', 'mcp__inventory__query', 'sleep', 'write', 'exec'][i];
    const tools = !tiny && t ? [{name:t,category:null,outcome:'success',confidence:'certain',exitCode:0,wallTimeMs:i===3?5000:640,resultChars:80,failureClass:null}] : [];
    return { requestID:`synthetic-request-${i+1}`,seq:i+1,startedAt:new Date(start).toISOString(),endedAt:new Date(start+3000).toISOString(),durationMs:3000,firstTokenMs:1250,gapBeforeMs:i?5000:null,status:'completed',modelID:i===6?'demo/large':'demo/standard',stream:true,inputTokens,cachedTokens:i?9000:0,outputTokens:224,reasoningTokens:20,cost:0.002,attempts:[],failure:null,tools };
  });
  const detail = roundInsightDetailSchema.parse({
    round:{ id:'synthetic-round',traceID:'sample',traceGUID:'synthetic-trace',threadID:null,userID:null,firstUserQuery:'演示：核对库存与补货建议',status:'completed',estimated:false,startedAt:calls[0].startedAt,endedAt:calls.at(-1)!.endedAt,durationMs:(calls.length-1)*8000+3000,callCount:calls.length,modelMs:calls.length*3000,firstTokenMs:calls.length*1250,gapMs:(calls.length-1)*5000,longGapMs:0,failedCalls:0,canceledCalls:0,retryCount:0,inputTokens:inputs.reduce((a,b)=>a+b),cachedTokens:(calls.length-1)*9000,outputTokens:calls.length*224,unknownUsageCalls:0,totalCost:calls.length*0.002,models:[...new Set(calls.map(c=>c.modelID))],failures:[],failedMs:0 },
    calls,toolStats:calls.flatMap(c=>c.tools.map(t=>({name:t.name,calls:1,certainFailures:0,inferredFailures:0,unknown:0,running:0,wallTimeMs:t.wallTimeMs}))),toolsAvailable:true,toolAttribution:true,
  });
  if(scenario==='technical'){
    const call=detail.calls[5];
    call.attempts=[{number:1,status:'completed',channelID:null,statusCode:200,durationMs:3000,firstTokenMs:1250,failure:null}];
    Object.assign(call.tools[0],{category:'test_failed',outcome:'failure',exitCode:1,failureClass:'exit_code'});
    detail.toolStats[5].certainFailures=1;
  }
  const blocks: ContextBlock[]=[];
  function add(id:string,kind:string,name:string,bytes:number,steps:number[],extra:Partial<ContextBlock>={}){
    blocks.push({id,kind,name,bytes,steps,textBytes:bytes,textEstimate:Math.ceil(bytes/4),mediaType:'',width:0,height:0,decodedBytes:0,format:'text',file:'',action:'',evidence:'fixture',wallMs:null,...extra});
  }
  const all = inputs.map((_,i)=>i);
  add('sys','system','Agent 提示词',tiny?310:4500,all);
  add('ask','user','第一轮 · 需求',tiny?248:2800,all);
  if(scenario==='seven') add('auto','inject','环境快照',2400,all);
  if(!tiny){
    add('reg','tool_definition','工具注册表',7400,all,{format:'json'});
    add('catalog','skill_catalog','技能目录',3100,all);
    add('mdef','mcp_definition','inventory 定义',3400,all,{format:'json'});
    add('skill','skill','inventory-review',16200,[0,1,2,3,4],{format:'markdown',wallMs:500});
    add('assistant','assistant','库存复核计划',6000,[0,1,2]);
    add('read','tool_call','read',1100,[0,1,2],{file:'data/stock.csv',action:'read',format:'json'});
    add('records','tool_result','stock.csv · 文件读取结果',35400,[0,1,2],{file:'data/stock.csv',action:'read',wallMs:640});
    add('mcp','mcp_call','inventory.query',4240,[0,1,2],{format:'json',wallMs:900});
    add('rows','mcp_result','inventory.query · 查询结果',51200,[0,1,2],{format:'json',wallMs:900});
    add('script','tool_call','exec',11000,[1,2],{format:'json'});
    add('result','tool_result','exec',33500,[2],{wallMs:900});
    add('compact','summary','第一轮摘要',6200,[3,4]);
    add('report','tool_call','write',16600,[4],{file:'reports/stock.md',action:'write'});
    add('summary','summary','第二轮摘要',5600,[5,6]);
    add('find','tool_call','grep',3050,[6],{file:'data/stock.csv',action:'search'});
    add('report-result','tool_result','write · 回传',100,[4],{file:'reports/stock.md',action:'write'});
    add('find-result','tool_result','grep · 回传',305,[6],{file:'data/stock.csv',action:'search'});
    if(scenario==='large')for(let k=0;k<48;k++)add('extra-'+k,'other','额外记录 '+k,80,[6]);
  }
  if(long||scenario.startsWith('media-')){
    blocks.length=0;
    add('dev','system','测试规则',23617,all);
    add('usr','user','用户输入',64739,all);
    add('tool','tool_result','测试返回',958519,all);
    add('fn','tool_call','测试调用',491167,all);
    add('reply','assistant','回答',192975,all);
    add('small','skill_catalog','微小目录',8,all);
    for(let j=0;j<11;j++){
      add('img-'+j,'image','截图 '+(j+1),j===10?273764:273760,all.slice(j?1:0),{textBytes:0,textEstimate:0,mediaType:'image/png',width:1536+j,height:960,decodedBytes:205280,format:'image',evidence:'input_image'});
    }
    if(scenario==='media-others') for(const [kind,mediaType] of [['file','application/pdf'],['audio','audio/wav'],['video','video/mp4'],['opaque',''],['other','']]) add(kind,kind,'测试 '+kind,1024,all,{mediaType,textBytes:0,textEstimate:0,decodedBytes:700});
    if(long)for(let i=0;i<103;i++)add('u-'+i,'user','追加消息 '+(i+1),100,all.slice(i));
    if(scenario!=='media-excess')for(const b of blocks)if(b.textBytes)b.textEstimate=Math.ceil(b.textBytes/5);
  }
  const data:ContextData={canInspect:scenario!=='restricted',truncated:scenario==='truncated',blocks,steps:calls.map((c,i)=>({requestID:c.requestID,model:c.modelID,source:scenario==='unknown'||long?'unknown':'upstream_card',contextLimit:scenario==='unknown'||long?0:tiny?1000000:scenario.startsWith('media-')?512000:i===6?200000:128000,outputLimit:8192,blockIDs:blocks.filter(b=>b.steps.includes(i)).map(b=>b.id),available:scenario!=='missing',state:scenario==='missing'?'missing':'ready',event:['','','','compact','','suspected','model'][i]??''}))};
  if(scenario==='tail-missing'){
    Object.assign(data.steps.at(-1)!,{available:false,state:'missing',blockIDs:[]});
    data.blocks.forEach(b=>{b.steps=b.steps.filter(i=>data.steps[i].available)});
  }
  if(scenario==='long-states'){
    for (const [i, state] of (['missing','error','oversize','unsupported'] as const).entries()){
      Object.assign(data.steps[89+i],{state,available:false,blockIDs:[]});
    }
    data.blocks.forEach(b=>{b.steps=b.steps.filter(i=>data.steps[i].available)});
  }
  return {detail,data};
}
