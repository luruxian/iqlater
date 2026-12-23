// 职责: 在轮次详情中联动网关上下文、资源分析、请求快照与原始技术诊断。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/components/round-detail-page.tsx
//   frontend/src/features/round-insights/components/session-snapshots.tsx
//   frontend/src/features/round-insights/components/attribution-view.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import { useState, useEffect, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useSelectedProjectId } from '@/stores/projectStore';
import { fetchContext } from '../data/context';
import type { ContextData, InspectTarget, AnalysisProps } from '../data/context';
import { mergeContextPage } from '../data/context-pages';
import { formatPercent } from '../data/format';
import type { RoundInsightDetail } from '../data/schema';
import { AttributionView } from './attribution-view';
import { ConsumptionAnalysis } from './consumption-analysis';
import { ContextInspector } from './context-inspector';
import { ContextWindow } from './context-window';

const tabs = [
  ['overview', '诊断概览', 'Overview'],
  ['time', '时间分析', 'Time'],
  ['tokens', 'Token 分析', 'Tokens'],
  ['context', '上下文洞察', 'Context'],
  ['resources', '工具与资源', 'Resources'],
  ['events', '执行过程', 'Events'],
  ['requests', '请求明细', 'Requests'],
  ['technical', '调用时间线', 'Call timeline'],
] as const;
export function ContextWorkbench({
  detail,
  data: initial,
  onTechnical,
  evidenceStep,
  evidencePosition,
  snapshotHeader,
  children,
}: {
  detail: RoundInsightDetail;
  data: ContextData;
  onTechnical: () => void;
  evidenceStep?: number;
  evidencePosition?: number;
  snapshotHeader?: (step: number) => ReactNode;
  children?: ReactNode;
}) {
  const { t, i18n } = useTranslation();
  const cn = i18n.language.startsWith('zh');
  const project = useSelectedProjectId();
  const [data, setData] = useState(initial);
  const [tab, setTab] = useState<string>('context');
  // A session snapshot must not silently substitute an older available step.
  const [step, setStep] = useState(() =>
    evidenceStep && data.steps[evidenceStep - 1]
      ? evidenceStep - 1
      : Math.max(0, snapshotHeader ? data.steps.length - 1 : data.steps.findLastIndex((s) => s.available))
  );
  const top = useRef<HTMLDivElement>(null);
  const [position, setPosition] = useState(evidenceStep === step + 1 ? evidencePosition : undefined);
  const [target, setTarget] = useState<InspectTarget | null>(null);
  const priority = useRef(step);
  const [retry, setRetry] = useState<number | null>(null);
  const [paused, setPaused] = useState(false);
  const [busy, setBusy] = useState(-1);
  const pending = data.steps.filter((s) => s.state === 'deferred').length;
  const total = data.steps.length;
  const parsed = data.steps.filter((s) => s.available).length;
  // Keep a short confirmation so the bar does not just vanish unexplained.
  const [finished, setFinished] = useState(false);
  const hadPending = useRef(false);
  useEffect(() => {
    if (pending > 0) {
      hadPending.current = true;
      setFinished(false);
      return;
    }
    if (!hadPending.current || paused) return;
    hadPending.current = false;
    setFinished(true);
    const timer = setTimeout(() => setFinished(false), 6000);
    return () => clearTimeout(timer);
  }, [pending, paused]);
  useEffect(() => {
    setData(initial);
    setTarget(null);
    setRetry(null);
    setPaused(false);
    setBusy(-1);
  }, [initial]);
  useEffect(() => {
    const i = target?.step ?? step;
    const base = target?.baseline ?? i - 1;
    priority.current = target?.view === 'diff' && data.steps[i]?.available && data.steps[base]?.state === 'deferred' ? base : i;
  }, [step, target, data]);
  useEffect(() => {
    if (!project || (!pending && retry === null)) return;
    const active = priority.current;
    const requested =
      retry ?? (data.steps[active]?.state === 'deferred' ? active : paused ? -1 : data.steps.findLastIndex((s) => s.state === 'deferred'));
    if (requested < 0) return;
    const start = Math.floor(requested / 8) * 8;
    const controller = new AbortController();
    const timer = setTimeout(
      async () => {
        setBusy(start);
        try {
          const result = await fetchContext(project, detail.round.id, controller.signal, start);
          if (controller.signal.aborted) return;
          if (!result) throw new Error('Unavailable');
          setData(mergeContextPage(data, result, start));
        } catch {
          if (controller.signal.aborted) return;
          setPaused(true);
          setData({
            ...data,
            steps: data.steps.map((s, i) => (i >= start && i < start + 8 && !s.available ? { ...s, state: 'error' } : s)),
          });
        } finally {
          if (!controller.signal.aborted) {
            setBusy(-1);
            setRetry(null);
          }
        }
      },
      retry !== null ? 0 : 80
    );
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [data, detail.round.id, project, retry, paused, pending]);
  const requestStep = (i: number) => {
    priority.current = i;
    setPosition(undefined);
    setStep(i);
    if (data.steps[i]?.state === 'deferred' && paused) setRetry(i);
  };
  const retryStep = (i: number) => {
    setPaused(false);
    setRetry(i);
  };
  const onTab = (id: string) => {
    if (!tabs.some((t) => t[0] === id)) return;
    if (id !== 'context') setPosition(undefined);
    setTarget(null);
    setTab(id);
    if (id === 'technical') onTechnical();
  };
  const props = { data, detail, step, onStep: requestStep, onInspect: setTarget, onTab, onRetryStep: retryStep };
  return (
    <div ref={top} className='min-w-0 space-y-4' data-testid='context-workbench'>
      {snapshotHeader?.(step)}
      <nav className='bg-background flex flex-wrap gap-x-5 gap-y-1 border-b' aria-label={cn ? '轮次分析' : 'Analysis'}>
        {tabs
          .filter(([id]) => !snapshotHeader || id === 'context' || id === 'requests')
          .map(([id, zh, en]) => (
            <button
              type='button'
              key={id}
              data-tab={id}
              aria-pressed={tab === id}
              onClick={() => onTab(id)}
              className={
                'cursor-pointer border-b-2 px-1 py-2 text-sm font-medium ' +
                (tab === id ? 'border-primary text-foreground' : 'text-muted-foreground hover:text-foreground border-transparent')
              }
            >
              {cn ? zh : en}
            </button>
          ))}
      </nav>
      {(pending > 0 || paused || busy >= 0) && (
        <div
          className='bg-muted/50 space-y-1.5 rounded-lg px-3 py-2.5 text-xs'
          role='status'
          data-context-loading={paused ? 'failed' : 'running'}
        >
          <div className='flex flex-wrap items-center gap-3'>
            <progress className='h-1.5 w-24 shrink-0' max={total} value={parsed} />
            <span className='font-medium'>
              {paused
                ? t('roundInsights.context.loading.failed')
                : t('roundInsights.context.loading.title', {
                    done: parsed,
                    total,
                    percent: formatPercent(total ? parsed / total : 0),
                  })}
            </span>
            {paused && (
              <button
                className='underline'
                onClick={() =>
                  retryStep(
                    Math.max(
                      0,
                      data.steps.findIndex((s) => s.state === 'error')
                    )
                  )
                }
              >
                {t('roundInsights.context.loading.retry')}
              </button>
            )}
          </div>
          {!paused && (
            <div className='text-muted-foreground space-y-0.5 leading-relaxed'>
              <p>{t('roundInsights.context.loading.detail')}</p>
              <p>{t('roundInsights.context.loading.safe')}</p>
              <p>{t('roundInsights.context.loading.pending')}</p>
            </div>
          )}
        </div>
      )}
      {finished && pending === 0 && !paused && busy < 0 && (
        <p role='status' className='text-muted-foreground bg-muted/30 rounded-lg px-3 py-2 text-xs' data-context-loading='done'>
          {t('roundInsights.context.loading.done', { total })}
        </p>
      )}
      {data.truncated && (
        <p role='status' className='text-sm text-amber-600'>
          {cn
            ? '部分步骤超出分析上限。保留调用和已记录用量，缺失步骤不参与内容估算。'
            : 'Some steps exceeded the analysis limit. Their usage is retained without content estimates.'}
        </p>
      )}
      {!snapshotHeader && (tab === 'overview' || tab === 'resources' || tab === 'tokens') && (
        <AttributionView
          roundID={detail.round.id}
          mode={tab}
          onLocate={(row) => {
            if (row.roundID !== detail.round.id || !data.steps[row.step - 1]) return;
            requestStep(row.step - 1);
            setPosition(row.position);
            onTab('context');
            top.current?.scrollIntoView({ block: 'start' });
          }}
        />
      )}
      {tab === 'technical' ? (
        children
      ) : tab === 'context' ? (
        <ContextWindow {...props} evidencePosition={position} />
      ) : (
        <ConsumptionAnalysis {...props} tab={tab as AnalysisProps['tab']} />
      )}
      {target && <ContextInspector {...props} target={target} onClose={() => setTarget(null)} />}
    </div>
  );
}
