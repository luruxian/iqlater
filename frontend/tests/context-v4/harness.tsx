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
import zhCurrency from '@/locales/zh-CN/currencies.json';
import enCurrency from '@/locales/en/currencies.json';
import zh from '@/locales/zh-CN/roundInsights.json';
import en from '@/locales/en/roundInsights.json';
import '@/index.css';
import { fixture } from './fixture';

const params = new URLSearchParams(location.search);
document.documentElement.classList.toggle('dark',params.has('dark'));
const scenario = params.get('scenario') || 'standard';
const props = fixture(scenario);
if(scenario==='long-replay')Object.assign(props,(window as any).__replayData);
const sessionView=scenario==='session'||scenario==='tail-missing';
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
i18n.use(initReactI18next).init({lng:params.get('lang')||'zh-CN',fallbackLng:'en',keySeparator:false,interpolation:{escapeValue:false},resources:{'zh-CN':{translation:{...zh,...zhCurrency,...merge('zh-CN')}},en:{translation:{...en,...enCurrency,...merge('en')}}}}).then(()=>{
  createRoot(document.getElementById('root')!).render(<QueryClientProvider client={client}><TooltipProvider>
    {scenario==='attribution-session' ? (
      <SessionAttribution roundID='sample-1' onLocate={(r)=>{document.body.dataset.evidence=`${r.roundID}:${r.step}`}}/>
    ) : sessionView ? <SessionSnapshots anchor='sample-1' openDetail={()=>null}/> : (
      <ContextWorkbench {...props} onTechnical={()=>{document.body.dataset.technical='opened'}}><Technical/></ContextWorkbench>
    )}
  </TooltipProvider></QueryClientProvider>);
});
