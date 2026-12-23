// 职责: 控制会话按需分析和轮次归因的加载、进度、重试及证据跳转。
// 关联文件:
//   frontend/src/features/round-insights/data/token-attribution.ts
//   frontend/src/features/round-insights/components/token-attribution.tsx
//   frontend/src/features/round-insights/components/context-workbench.tsx
//   frontend/src/features/round-insights/components/session-analysis.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import { useState } from 'react';
import { ChartNoAxesCombined, ChevronDown, RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { useTokenAttribution, type TokenAttributionRow } from '../data/token-attribution';
import { TokenAttributionPanel } from './token-attribution';

type Props = { roundID: string; onLocate: (row: TokenAttributionRow) => void };

export function AttributionView({ roundID, mode, onLocate }: Props & { mode: 'session' | 'tokens' | 'resources' | 'overview' }) {
  const { t } = useTranslation();
  const query = useTokenAttribution(roundID, mode === 'session');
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
  const ready = data && data.processed === data.total;
  return (
    <div className='min-w-0 space-y-2' data-testid='attribution-view'>
      {!ready && (
        <div role='status' className='bg-muted/40 flex flex-wrap items-center gap-3 rounded-lg p-3 text-sm'>
          <progress className='h-2 w-28' max={data?.total || 1} value={data?.processed} />
          {t('roundInsights.attribution.loading', { done: data?.processed ?? 0, total: data?.total ?? '…' })}
        </div>
      )}
      {data && <TokenAttributionPanel key={mode} data={data} mode={mode} onLocate={onLocate} />}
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

export function SessionAttribution(props: Props) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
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
          <p className='text-muted-foreground text-xs'>{t('roundInsights.attribution.scope')}</p>
          {open && <AttributionView {...props} mode='session' />}
        </CollapsibleContent>
      </Card>
    </Collapsible>
  );
}
