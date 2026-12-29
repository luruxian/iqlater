// 职责: 控制会话按需分析和轮次归因的加载、进度、重试、统计范围切换及证据跳转。
// 关联文件:
//   frontend/src/features/round-insights/data/token-attribution.ts
//   frontend/src/features/round-insights/data/attribution-scope.ts
//   frontend/src/features/round-insights/components/token-attribution.tsx
//   frontend/src/features/round-insights/components/context-workbench.tsx
//   frontend/src/features/round-insights/components/session-analysis.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 注意事项:
//   会话分析默认展开并立即开始分析；默认范围是页面顶部的时间筛选，整个会话需用户主动切换。
//   头部始终写明整个会话的规模；两种范围轮数不同时，说明上方汇总只含所选时间范围。
import { useState } from 'react';
import { ChartNoAxesCombined, ChevronDown, RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { scopeNote, scopeRange, type AttributionRange, type AttributionScope } from '../data/attribution-scope';
import { useTokenAttribution, type TokenAttribution, type TokenAttributionRow } from '../data/token-attribution';
import { num } from './context-window-chart';
import { TokenAttributionPanel } from './token-attribution';

type Props = {
  roundID: string;
  onLocate: (row: TokenAttributionRow) => void;
  /** The page's time filter. Without it only the whole session can be analyzed. */
  range?: AttributionRange;
  /** Rounds and calls of this session inside the page's filter, as shown by the summary cards above. */
  windowStats?: { rounds: number; calls: number };
};

function ScopeHeader({
  data,
  ready,
  scope,
  windowStats,
}: {
  data: TokenAttribution;
  ready: boolean;
  scope: AttributionScope;
  windowStats?: Props['windowStats'];
}) {
  const { t } = useTranslation();
  const known = ready && scope === 'session';
  const note = scopeNote(windowStats, data);
  return (
    <div className='space-y-1 text-sm' data-testid='attribution-scope-header'>
      <p className='font-medium' data-attribution-whole=''>
        {t(`roundInsights.attribution.whole${known ? '' : 'Short'}`, {
          rounds: num(data.sessionRounds),
          requests: num(data.sessionTotal),
          input: num(data.measured ? data.input : null),
        })}
      </p>
      {ready && scope === 'filter' && (
        <p className='text-muted-foreground' data-attribution-window=''>
          {t('roundInsights.attribution.windowFigures', {
            rounds: num(data.rounds),
            requests: num(data.total),
            input: num(data.measured ? data.input : null),
          })}
        </p>
      )}
      {note && (
        <p role='note' className='text-muted-foreground' data-attribution-scope-note=''>
          {t('roundInsights.attribution.scopeNote', {
            windowRounds: num(note.windowRounds),
            windowCalls: num(note.windowCalls),
            sessionRounds: num(note.sessionRounds),
            sessionCalls: num(note.sessionCalls),
          })}
        </p>
      )}
    </div>
  );
}

export function AttributionView({
  roundID,
  mode,
  onLocate,
  scope = 'session',
  range,
  windowStats,
}: Props & { mode: 'session' | 'tokens' | 'resources' | 'overview'; scope?: AttributionScope }) {
  const { t } = useTranslation();
  const bounds = mode === 'session' ? scopeRange(scope, range) : undefined;
  const query = useTokenAttribution(roundID, mode === 'session', bounds);
  const { data } = query;
  if (query.isError)
    return (
      <div role='alert' className='flex flex-wrap items-center gap-2 rounded-lg border p-3 text-sm'>
        {t('roundInsights.attribution.failed')}
        <Button size='sm' variant='outline' onClick={() => void query.refetch()}>
          {t('roundInsights.attribution.retry')}
        </Button>
      </div>
    );
  const ready = !!data && data.processed === data.total;
  const adviceScope =
    mode === 'session'
      ? { roundID, session: true, since: bounds?.since, until: bounds?.until }
      : mode === 'overview'
        ? { roundID, session: false }
        : undefined;
  return (
    <div className='min-w-0 space-y-2' data-testid='attribution-view'>
      {mode === 'session' && data && <ScopeHeader data={data} ready={ready} scope={scope} windowStats={windowStats} />}
      {!ready && (
        <div role='status' className='bg-muted/40 space-y-1 rounded-lg p-3 text-sm'>
          <div className='flex flex-wrap items-center gap-3'>
            <progress className='h-2 w-28' max={data?.total || 1} value={data?.processed} />
            {t('roundInsights.attribution.loading', { done: data?.processed ?? 0, total: data?.total ?? '…' })}
          </div>
          {mode === 'session' && (
            <p className='text-muted-foreground text-xs' data-attribution-cold=''>
              {t('roundInsights.attribution.coldStart', { scope: t(`roundInsights.attribution.coldScope.${bounds ? 'filter' : 'session'}`) })}
            </p>
          )}
        </div>
      )}
      {data && <TokenAttributionPanel key={mode} data={data} mode={mode} onLocate={onLocate} advice={adviceScope} />}
      {ready && mode !== 'overview' && (
        <div className='flex justify-end'>
          <Button size='sm' variant='ghost' disabled={query.isFetching} onClick={query.restart}>
            <RefreshCw className={query.isFetching ? 'animate-spin' : ''} /> {t('roundInsights.attribution.refresh')}
          </Button>
        </div>
      )}
    </div>
  );
}

export function SessionAttribution({ roundID, onLocate, range, windowStats }: Props) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(true);
  const [scope, setScope] = useState<AttributionScope>(range ? 'filter' : 'session');
  const active = range ? scope : 'session';
  return (
    <Collapsible open={open} onOpenChange={setOpen} data-testid='session-attribution'>
      <Card className='min-w-0 gap-3 p-4'>
        <CollapsibleTrigger asChild>
          <Button variant='ghost' className='h-auto w-full flex-wrap justify-start px-1 text-left whitespace-normal'>
            <ChartNoAxesCombined /> {t('roundInsights.attribution.sessionTitle')}
            <ChevronDown className={`ml-auto ${open ? 'rotate-180' : ''}`} />
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent className='min-w-0 space-y-3'>
          {range && (
            <div className='flex flex-wrap items-center gap-2'>
              <Tabs value={active} onValueChange={(value) => setScope(value as AttributionScope)} data-testid='attribution-scope'>
                <TabsList aria-label={t('roundInsights.attribution.scopeLabel')}>
                  {(['filter', 'session'] as const).map((id) => (
                    <TabsTrigger key={id} value={id} data-scope={id}>
                      {t(`roundInsights.attribution.scopeOption.${id}`)}
                    </TabsTrigger>
                  ))}
                </TabsList>
              </Tabs>
            </div>
          )}
          <p className='text-muted-foreground text-xs'>{t(`roundInsights.attribution.scope${active === 'filter' ? 'Filter' : ''}`)}</p>
          {open && <AttributionView key={active} roundID={roundID} onLocate={onLocate} range={range} windowStats={windowStats} scope={active} mode='session' />}
        </CollapsibleContent>
      </Card>
    </Collapsible>
  );
}
