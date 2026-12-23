// 职责: 共用轮次状态、最终失败率及异常事件口径说明。
// 关联文件:
//   frontend/src/features/round-insights/data/outcomes.ts
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { combineOutcomes, statuses } from '../data/outcomes';
import type { RoundInsight, RoundInsightSummary } from '../data/schema';

const tones = {
  completed: 'text-emerald-700 dark:text-emerald-400',
  running: 'text-sky-700 dark:text-sky-400',
  recovered: 'text-amber-700 dark:text-amber-400',
  partial: 'text-orange-700 dark:text-orange-400',
  failed: 'text-red-700 dark:text-red-400',
  canceled: 'text-muted-foreground',
};

export function RoundStatus({ round }: { round: RoundInsight }) {
  const { t } = useTranslation();
  return (
    <div className='flex flex-wrap items-center gap-1.5'>
      <Badge variant='outline' className={tones[round.status]}>
        {t(`roundInsights.outcome.${round.status}`)}
      </Badge>
      {round.canceledCalls > 0 && (
        <span className='text-muted-foreground text-xs'>{t('roundInsights.outcome.canceledCalls', { total: round.canceledCalls })}</span>
      )}
    </div>
  );
}

export function OutcomeSummary({ summaries }: { summaries: RoundInsightSummary[] }) {
  const { t, i18n } = useTranslation();
  const counts = combineOutcomes(summaries);
  const rate =
    counts.rate === null
      ? '—'
      : counts.rate > 0 && counts.rate < 0.0001
        ? '<0.01%'
        : counts.rate.toLocaleString(i18n.language, { style: 'percent', maximumFractionDigits: 2 });
  return (
    <section className='bg-card space-y-3 rounded-xl border px-4 py-3' aria-label={t('roundInsights.outcome.title')}>
      <div className='flex flex-wrap items-center justify-between gap-x-5 gap-y-2 text-sm tabular-nums'>
        <div className='flex flex-wrap gap-x-5 gap-y-2'>
          {statuses.map((status) => (
            <span key={status} className='inline-flex items-center gap-1.5'>
              <span className={`size-2 rounded-full bg-current ${tones[status]}`} />
              {t(`roundInsights.outcome.${status}`)} <strong>{counts[`${status}Rounds`]}</strong>
            </span>
          ))}
        </div>
        <span>
          {t('roundInsights.outcome.rate')} <strong className={counts.failedRounds ? tones.failed : ''}>{rate}</strong>{' '}
          <span className='text-muted-foreground text-xs'>
            ({counts.failedRounds} / {counts.eligible})
          </span>
        </span>
      </div>
      <div className='text-muted-foreground flex flex-wrap justify-between gap-x-4 gap-y-1 text-xs'>
        <span>
          {t('roundInsights.outcome.events', { events: counts.anomalyEventCount, rounds: counts.anomalyRoundCount })} ·{' '}
          {t('roundInsights.outcome.canceledCalls', { total: counts.canceledCalls })}
        </span>
        <span>{t('roundInsights.outcome.rateHint')}</span>
      </div>
    </section>
  );
}
