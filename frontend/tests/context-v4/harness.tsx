// 职责: 使用项目组件和样式渲染隔离测试页，所有内容均为本地构造。
// 关联文件:
//   frontend/src/features/round-insights/components/context-workbench.tsx
//   frontend/tests/context-v4/fixture.ts
//   frontend/src/locales/zh-CN/roundInsights.json
//   frontend/src/locales/en/roundInsights.json
import { createRoot } from 'react-dom/client';
import { useState } from 'react';
import { CallTimeline } from '@/features/round-insights/components/call-timeline';
import { CallDetailPanel } from '@/features/round-insights/components/call-detail-panel';
import { ToolStatsTable } from '@/features/round-insights/components/tool-stats-table';
import { ToolSummary } from '@/features/round-insights/components/tool-cards';
import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { TooltipProvider } from '@/components/ui/tooltip';
import { ContextWorkbench } from '@/features/round-insights/components/context-workbench';
import { SessionSnapshots } from '@/features/round-insights/components/session-snapshots';
import { SessionAttribution } from '@/features/round-insights/components/attribution-view';
import { CompanyMonthCostsTable } from '@/features/projects/components/company-month-costs';
import { AIAdvisorView } from '@/features/token-diagnosis-settings/components/ai-advisor-form-view';
import { useAuthStore } from '@/stores/authStore';
import { RouterContextProvider, createMemoryHistory, createRootRoute, createRouter } from '@tanstack/react-router';
import { Toaster } from '@/components/ui/sonner';
import zhCurrency from '@/locales/zh-CN/currencies.json';
import enCurrency from '@/locales/en/currencies.json';
import zh from '@/locales/zh-CN/roundInsights.json';
import en from '@/locales/en/roundInsights.json';
import zhSystem from '@/locales/zh-CN/system.json';
import enSystem from '@/locales/en/system.json';
import zhBase from '@/locales/zh-CN/base.json';
import enBase from '@/locales/en/base.json';
import zhProjects from '@/locales/zh-CN/projects.json';
import enProjects from '@/locales/en/projects.json';
import '@/index.css';
import { fixture } from './fixture';

const params = new URLSearchParams(location.search);
document.documentElement.classList.toggle('dark',params.has('dark'));
const scenario = params.get('scenario') || 'standard';
const props = fixture(scenario);
if(scenario==='long-replay')Object.assign(props,(window as any).__replayData);
const sessionView=scenario==='session'||scenario==='tail-missing';
// Session analysis scenarios: the page's time filter becomes the default range and the summary above shows 22 rounds / 481 requests.
const sessionAnalysis=scenario==='attribution-session'||/^(scope|advice)-/.test(scenario)&&scenario!=='advice-round';
const range=scenario==='attribution-session'?undefined:{since:'2026-12-21T02:30:00.000Z',until:'2026-12-28T02:30:00.000Z'};
const windowStats=range?{rounds:22,calls:481}:undefined;
const advisorChannels=[
  {id:'gid://axonhub/Channel/1',name:'主渠道',models:[{model:'demo-model',priced:true,contextLength:128000},{model:'free-model',priced:false,contextLength:0}]},
  {id:'gid://axonhub/Channel/2',name:'备用渠道',models:[{model:'big-model',priced:true,contextLength:200000}]},
];
const noCost={cost:0,calls:0,unpricedCalls:0};
const advisorSettings={enabled:false,channelID:null as string|null,model:'',problem:'' as '' | 'channel_missing' | 'channel_disabled' | 'model_missing',contextWindow:0,maxOutputTokens:4096,inputBudgetPercent:70,timeoutSeconds:60,concurrency:2,minRequests:5,minInputTokens:20000,regenerateMinutes:30,sendNames:false,promptSuffix:'',usage:{callsToday:12,cacheHitsToday:30,failuresToday:1,promptTokens:48210,completionTokens:6120,avgLatencyMs:8400,lastError:'upstream timeout'},costToday:noCost,costLast30Days:noCost};
const advisorReady={...advisorSettings,enabled:true,channelID:'gid://axonhub/Channel/1',model:'demo-model',contextWindow:128000,costToday:{cost:0.35,calls:12,unpricedCalls:2},costLast30Days:{cost:0,calls:4,unpricedCalls:4}};
const advisorScenario=scenario==='ai-advisor-ready'||scenario==='ai-advisor-togglefail'?advisorReady:scenario==='ai-advisor-problem'?{...advisorReady,channelID:'gid://axonhub/Channel/9',problem:'channel_disabled' as const}:advisorSettings;
// The company admin sees the entry to the settings on the advice card.
if(params.has('admin'))useAuthStore.setState(state=>({auth:{...state.auth,user:{isOwner:true} as typeof state.auth.user}}));
const router=createRouter({routeTree:createRootRoute(),history:createMemoryHistory()});
function AIAdvisor() {
  const [saved,setSaved]=useState<unknown[]>([]);
  const [tested,setTested]=useState(false);
  (window as any).__saved=saved;
  const [settings,setSettings]=useState(advisorScenario);
  return <AIAdvisorView settings={settings} channels={scenario==='ai-advisor-nochannel'?[]:advisorChannels} saving={false} testing={false}
    testResult={tested?{success:true,latencyMs:1800,promptTokens:120,completionTokens:64,outputValid:true,message:'OK'}:undefined}
    onSave={async(input)=>{
      const w=window as any;w.__attempts=(w.__attempts||0)+1;
      if(scenario==='ai-advisor-togglefail')throw new Error('save failed');
      setSaved(prev=>[...prev,input]);
      // The page reloads the settings after every save.
      setSettings(prev=>({...prev,...input}));
    }} onTest={()=>{setTested(true);setSettings(prev=>({...prev,usage:{...prev.usage,callsToday:prev.usage.callsToday+1}}));}}
    onPurge={async()=>{
      const w=window as any;w.__purged=(w.__purged||0)+1;
      if(scenario==='ai-advisor-purgefail')throw new Error('purge failed with secret detail');
      // Hold the request so the test can check the locked state; the test releases it.
      await new Promise<void>(r=>{w.__finishPurge=r});
      return 7;
    }}/>;
}
if(sessionView) {
  (window as any).__samples=(window as any).__pair ?? [fixture('tiny'),props];
}
if(scenario==='long-paged'||scenario==='long-recover'||scenario==='long-replay'){
  const full=props.data;
  const page=(start:number)=>{
    const accepts=(i:number)=>i>=start-1&&i<start+8;
    return {...full,steps:full.steps.map((s,i)=>accepts(i)?s:{...s,state:'deferred',available:false,blockIDs:[],event:''}),blocks:full.blocks.map(b=>({...b,steps:b.steps.filter(accepts)})).filter(b=>b.steps.length)};
  };
  (window as any).__contextPage=page;
  props.data=page(scenario==='long-paged'?0:96) as typeof full;
}
function Technical() {
  const {round,calls,toolStats,toolsAvailable}=props.detail;
  const [id,select]=useState<string|null>(null);
  return <div className='space-y-4'>
    <ToolSummary available={toolsAvailable} stats={toolStats}/>
    <div className='grid grid-cols-1 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(26rem,32%)]'>
      <CallTimeline calls={calls} roundStartedAt={round.startedAt} roundDurationMs={round.durationMs} selectedRequestId={id} onSelect={select} />
      <CallDetailPanel roundId={round.id} call={calls.find(c=>c.requestID===id)??null}/>
    </div>
    <ToolStatsTable stats={toolStats}/>
  </div>;
}
const client = new QueryClient({ defaultOptions:{queries:{retry:false}} });
const translations = import.meta.glob('../../src/locales/{zh-CN,en}/*context*.json',{eager:true,import:'default'});
const merge = (lang:string) => Object.assign({},...Object.entries(translations).filter(([p])=>p.includes('/'+lang+'/')).map(([,v])=>v));
i18n.use(initReactI18next).init({lng:params.get('lang')||'zh-CN',fallbackLng:'en',keySeparator:false,interpolation:{escapeValue:false},resources:{'zh-CN':{translation:{...zhBase,...zhProjects,...zhSystem,...zh,...zhCurrency,...merge('zh-CN')}},en:{translation:{...enBase,...enProjects,...enSystem,...en,...enCurrency,...merge('en')}}}}).then(()=>{
  createRoot(document.getElementById('root')!).render(<RouterContextProvider router={router}><QueryClientProvider client={client}><TooltipProvider>
    {scenario==='company-costs' ? <CompanyMonthCostsTable formatCurrency={v=>'$'+v.toFixed(2)} data={{totalCost:43.5,unpricedCount:2,lines:[
      {kind:'departments',cost:30,unpricedCount:1},{kind:'archived_departments',cost:3,unpricedCount:0},{kind:'token_diagnosis',cost:10,unpricedCount:1},{kind:'channel_test',cost:0.5,unpricedCount:0}]}}/> :
    scenario.startsWith('ai-advisor') ? <><AIAdvisor/><Toaster/></> : sessionAnalysis ? (
      <SessionAttribution roundID='sample-1' range={range} windowStats={windowStats} onLocate={(r)=>{document.body.dataset.evidence=`${r.roundID}:${r.step}`}}/>
    ) : sessionView ? <SessionSnapshots anchor='sample-1' openDetail={()=>null}/> : (
      <ContextWorkbench {...props} onTechnical={()=>{document.body.dataset.technical='opened'}}><Technical/></ContextWorkbench>
    )}
  </TooltipProvider></QueryClientProvider></RouterContextProvider>);
});
