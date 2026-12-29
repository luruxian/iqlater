// 职责: 展示会话内输入最多的前 10 轮，并支持点击进入该轮详情。
// 关联文件:
//   frontend/src/features/round-insights/data/attribution-facts.ts
//   frontend/src/features/round-insights/components/token-attribution.tsx
//   frontend/src/features/round-insights/components/session-analysis.tsx
//   frontend/src/locales/zh-CN/roundInsights.json
//   frontend/src/locales/en/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项: 轮次排行不带步骤和位置（step、position 为 0），父页面应只进入轮次，不要高亮某个块。
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { roundRow, topRounds, type AttributionFacts } from '../data/attribution-facts';
import type { TokenAttributionRow } from '../data/token-attribution';
import { num, percent } from './context-window-chart';

const columns = 'grid-cols-[3.5rem_3rem_minmax(0,1fr)_auto] @2xl:grid-cols-[4rem_4rem_6rem_6rem_minmax(8rem,1fr)_auto]';

export function RoundRanking({ facts, onLocate }: { facts: AttributionFacts | null; onLocate: (row: TokenAttributionRow) => void }) {
  const { t } = useTranslation();
  const { rows, total } = topRounds(facts);
  if (!rows.length) return null;
  const peak = Math.max(...rows.map((r) => r.share), 0.0001);
  return (
    <section className='space-y-2' data-testid='round-ranking'>
      <div>
        <h4 className='text-sm font-medium'>{t('roundInsights.rounds.title', { count: rows.length })}</h4>
        <p className='text-muted-foreground text-xs'>
          {t('roundInsights.rounds.note')} {total > rows.length && t('roundInsights.rounds.more', { total: num(total), count: rows.length })}
        </p>
      </div>
      <div className='divide-y text-sm'>
        <div className={`text-muted-foreground grid items-center gap-x-3 px-1.5 pb-1 text-xs ${columns}`} aria-hidden>
          <span>{t('roundInsights.rounds.round')}</span>
          <span className='text-right'>{t('roundInsights.rounds.steps')}</span>
          <span className='text-right'>{t('roundInsights.rounds.input')}</span>
          <span className='hidden text-right @2xl:block'>{t('roundInsights.rounds.uncached')}</span>
          <span className='hidden @2xl:block'>{t('roundInsights.rounds.share')}</span>
          <span className='w-4' />
        </div>
        {rows.map((round) => (
          <Button
            key={round.roundID}
            type='button'
            variant='ghost'
            data-round-row={round.roundID}
            data-round-index={round.index}
            aria-label={t('roundInsights.rounds.open', { index: round.index })}
            className={`grid h-auto w-full items-center gap-x-3 px-1.5 py-2 text-left font-normal tabular-nums ${columns}`}
            onClick={() => onLocate(roundRow(round))}
          >
            <span className='font-medium'>#{round.index}</span>
            <span className='text-right'>{num(round.steps)}</span>
            <span className='text-right'>{num(round.input)}</span>
            <span className='hidden text-right @2xl:block'>{num(round.uncached)}</span>
            <span className='hidden items-center gap-2 @2xl:flex'>
              <span className='bg-muted h-1.5 flex-1 overflow-hidden rounded-full' aria-hidden>
                <span className='bg-primary/80 block h-full rounded-full' style={{ width: `${(100 * round.share) / peak}%` }} />
              </span>
              <span className='text-muted-foreground min-w-[3.5rem] text-right text-xs'>{percent(round.share)}</span>
            </span>
            <ChevronRight className='size-4' />
          </Button>
        ))}
      </div>
    </section>
  );
}
