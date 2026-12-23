// 职责: 分开呈现工具结果及模型状态，点击后才按调用读取脱敏诊断。
// 关联文件:
//   frontend/src/features/round-insights/data/round-insights.ts
//   frontend/src/features/round-insights/data/tool-diagnostics.ts
//   frontend/src/features/round-insights/components/call-detail-panel.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 注意事项: 诊断只渲染为文本。折叠、切换项目或调用时卸载并取消未完成请求。
import { useEffect, useState } from 'react';
import { ChevronDown } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useSelectedProjectId } from '@/stores/projectStore';
import { Button } from '@/components/ui/button';
import { failureClassLabelKey, toolOutcomeTone } from '../data/failures';
import { formatDurationMs } from '../data/format';
import { fetchToolDiagnostic } from '../data/round-insights';
import type { RoundCall, RoundToolDiagnostic, RoundToolStat } from '../data/schema';
import { categoryKey, toolTotals } from '../data/tool-diagnostics';
import { ToolOutcomeBadge } from './tool-outcome-badge';

export function ToolSummary({ stats, available }: { stats: RoundToolStat[]; available: boolean }) {
  const { t } = useTranslation();
  const totals = toolTotals(stats);
  return (
    <section className='bg-card flex flex-wrap items-center gap-x-4 gap-y-2 rounded-xl border px-4 py-3 text-sm tabular-nums'>
      <strong>{t('roundInsights.diagnostic.tools')}</strong>
      {!available ? (
        <span>{t('roundInsights.unknown')}</span>
      ) : (
        <>
          <span>
            {t('roundInsights.toolStats.calls')} {totals.calls}
          </span>
          <span>
            {t('roundInsights.tools.outcome.success')} {totals.success}
          </span>
          <span className={totals.certain ? 'font-semibold text-amber-700 dark:text-amber-300' : undefined}>
            {t('roundInsights.toolStats.certainFailures')} {totals.certain}
          </span>
          <span className={totals.inferred ? 'text-amber-700 dark:text-amber-300' : undefined}>
            {t('roundInsights.toolStats.inferredFailures')} {totals.inferred}
          </span>
          <span>
            {t('roundInsights.toolStats.running')} {totals.running}
          </span>
          <span>
            {t('roundInsights.toolStats.unknown')} {totals.unknown}
          </span>
          <span className='text-muted-foreground text-xs'>{t('roundInsights.diagnostic.separate')}</span>
        </>
      )}
    </section>
  );
}

interface DiagnosticProps {
  projectId: string;
  roundId: string;
  requestId: string;
  index: number;
}

function Diagnostic({ projectId, roundId, requestId, index }: DiagnosticProps) {
  const { t } = useTranslation();
  const [detail, setDetail] = useState<RoundToolDiagnostic | null>();
  useEffect(() => {
    const controller = new AbortController();
    fetchToolDiagnostic(projectId, roundId, requestId, index, controller.signal).then(
      (result) => {
        if (!controller.signal.aborted) setDetail(result);
      },
      () => {
        if (!controller.signal.aborted) setDetail(null);
      }
    );
    return () => controller.abort();
  }, [projectId, roundId, requestId, index]);
  if (detail === undefined) return <p role='status'>{t('common.loading')}</p>;
  if (!detail || !(detail.description || detail.command || detail.errorExcerpt || detail.output)) {
    return (
      <p role='status' className='text-muted-foreground'>
        {t('roundInsights.diagnostic.unavailable')}
      </p>
    );
  }
  return (
    <div className='space-y-3 leading-relaxed'>
      <p className='text-muted-foreground'>{t('roundInsights.diagnostic.redacted')}</p>
      {detail.truncated && <p className='text-amber-700 dark:text-amber-300'>{t('roundInsights.diagnostic.truncated')}</p>}
      {detail.description && (
        <div>
          <strong>{t('roundInsights.diagnostic.task')}</strong>
          <p>{detail.description}</p>
        </div>
      )}
      {detail.errorExcerpt && (
        <div>
          <strong>{t('roundInsights.diagnostic.excerpt')}</strong>
          <pre className='mt-1 max-h-56 overflow-y-auto rounded-md bg-amber-500/10 p-2 whitespace-pre-wrap'>{detail.errorExcerpt}</pre>
        </div>
      )}
      {(['command', 'output'] as const).map(
        (field) =>
          detail[field] && (
            <details key={field} className='border-t pt-2'>
              <summary className='cursor-pointer font-medium'>{t(`roundInsights.diagnostic.${field}`)}</summary>
              <pre className='bg-muted mt-2 max-h-72 overflow-y-auto rounded-md p-2 whitespace-pre-wrap'>{detail[field]}</pre>
            </details>
          )
      )}
    </div>
  );
}

function Disclosure(props: DiagnosticProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  return (
    <div className='space-y-2 border-t pt-2'>
      <Button variant='ghost' size='sm' className='w-full justify-between px-1 text-xs' aria-expanded={open} onClick={() => setOpen(!open)}>
        {t(open ? 'roundInsights.diagnostic.close' : 'roundInsights.diagnostic.open')}
        <ChevronDown className={open ? 'rotate-180' : ''} />
      </Button>
      {open && <Diagnostic {...props} />}
    </div>
  );
}

export function ToolCards({ roundId, call }: { roundId: string; call: RoundCall }) {
  const { t } = useTranslation();
  const projectId = useSelectedProjectId();
  if (!call.tools.length) return <p className='text-muted-foreground py-4 text-center text-sm'>{t('roundInsights.tools.empty')}</p>;
  return (
    <div className='mt-2 min-w-0 space-y-3 text-xs [overflow-wrap:anywhere]'>
      {call.tools.map((tool, index) => (
        <article key={`${projectId}:${roundId}:${call.requestID}:${index}:${tool.name}`} className='space-y-3 rounded-lg border p-3'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <strong className='font-mono text-sm'>
              #{index + 1} {tool.name}
            </strong>
            <ToolOutcomeBadge tone={toolOutcomeTone(tool.outcome, tool.confidence)} />
          </div>
          {tool.outcome === 'failure' && (
            <div className='space-y-1 rounded-md bg-amber-500/10 p-2'>
              <p className='font-medium'>{t(categoryKey(tool.category))}</p>
              <p>
                {t('roundInsights.diagnostic.basis')}: {t(failureClassLabelKey('tool', tool.failureClass))}
              </p>
            </div>
          )}
          <dl className='grid grid-cols-3 gap-2 tabular-nums'>
            <div>
              <dt className='text-muted-foreground'>{t('roundInsights.tools.exitCode')}</dt>
              <dd>{tool.exitCode ?? '—'}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('roundInsights.tools.wallTime')}</dt>
              <dd>{tool.wallTimeMs == null ? t('roundInsights.unknown') : formatDurationMs(tool.wallTimeMs)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('roundInsights.tools.resultSize')}</dt>
              <dd>
                {tool.resultChars || tool.outcome !== 'unknown' ? t('roundInsights.tools.resultChars', { count: tool.resultChars }) : '—'}
              </dd>
            </div>
          </dl>
          {projectId && <Disclosure projectId={projectId} roundId={roundId} requestId={call.requestID} index={index} />}
        </article>
      ))}
    </div>
  );
}
