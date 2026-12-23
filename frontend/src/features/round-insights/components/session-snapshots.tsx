// 职责: 在会话页按需查看整个会话最新请求或历史轮次内任一步的输入快照。
// 关联文件:
//   frontend/src/features/round-insights/components/session-analysis.tsx
//   frontend/src/features/round-insights/components/context-workbench.tsx
//   frontend/src/features/round-insights/data/round-insights.ts
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 注意事项: 切换轮次必须销毁旧检查器和分页请求。快照索引、调用及目录不一致时不可展示旧数据。
import { useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ChevronDown, History, RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useSelectedProjectId } from '@/stores/projectStore';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Skeleton } from '@/components/ui/skeleton';
import { fetchContext } from '../data/context';
import { formatDateTime } from '../data/format';
import { useRoundInsight, useSessionSnapshots } from '../data/round-insights';
import { ContextWorkbench } from './context-workbench';

type Props = { anchor: string; openDetail: (roundID: string) => ReactNode };

export function SessionSnapshots(props: Props) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const project = useSelectedProjectId();
  return (
    <Card className='min-w-0 gap-3 p-4' data-testid='session-snapshots'>
      <Button variant='ghost' className='w-full justify-start px-1' aria-expanded={open} onClick={() => setOpen(!open)}>
        <History /> {t('roundInsights.snapshot.title')}
        <ChevronDown className={`ml-auto ${open ? 'rotate-180' : ''}`} />
      </Button>
      {open && project && <SnapshotBrowser key={`${project}:${props.anchor}`} {...props} project={project} />}
    </Card>
  );
}

function SnapshotBrowser({ anchor, openDetail, project }: Props & { project: string }) {
  const { t } = useTranslation();
  const [selected, select] = useState<string>();
  const [revision, reset] = useState(0);
  const index = useSessionSnapshots(anchor);
  const rounds = index.data?.rounds ?? [];
  const latest = rounds.at(-1);
  const current = selected ? rounds.find((r) => r.roundID === selected) : latest;
  const id = current?.roundID ?? '';
  const detail = useRoundInsight(id, current?.requestID);
  const page = useQuery({
    queryKey: ['round-context', project, id, current?.requestID, current?.stepCount],
    queryFn: ({ signal }) => fetchContext(project, id, signal),
    enabled: !!id,
    gcTime: 60_000,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const data = page.data;
  const calls = detail.data?.calls;
  const busy = index.isFetching || detail.isFetching || page.isFetching;
  const aligned =
    current &&
    calls &&
    data &&
    detail.data?.round.id === id &&
    calls.length === current.stepCount &&
    calls.at(-1)?.requestID === current.requestID &&
    data.steps.length === calls.length &&
    data.steps.every((s, i) => s.requestID === calls[i].requestID);
  const goLatest = () => {
    select(undefined);
    reset((v) => v + 1);
    void index.refetch();
  };
  return (
    <>
      <p className='text-muted-foreground text-xs'>{t('roundInsights.snapshot.note')}</p>
      {index.data?.truncated && (
        <p role='status' className='text-sm text-amber-600'>
          {t('roundInsights.snapshot.limited')}
        </p>
      )}
      <div className='flex flex-wrap items-center gap-2'>
        <Button size='sm' variant='outline' disabled={!latest || index.isFetching} onClick={goLatest}>
          {t('roundInsights.snapshot.latest')}
        </Button>
        {latest && (
          <Select value={id} onValueChange={(v) => (v === latest.roundID ? goLatest() : select(v))}>
            <SelectTrigger className='max-w-full' aria-label={t('roundInsights.snapshot.choose')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {rounds
                .map((r, i) => (
                  <SelectItem key={r.roundID} value={r.roundID}>
                    {t('roundInsights.snapshot.round', { n: i + 1 })} · {formatDateTime(r.startedAt)}
                  </SelectItem>
                ))
                .reverse()}
            </SelectContent>
          </Select>
        )}
        <Button
          variant='outline'
          size='icon'
          disabled={busy}
          aria-label={t('roundInsights.detail.refresh')}
          onClick={async () => {
            const refreshed = await index.refetch();
            const next = selected ? refreshed.data?.rounds.find((r) => r.roundID === selected) : refreshed.data?.rounds.at(-1);
            if (next && next.roundID === id) {
              await Promise.all([detail.refetch(), ...(next.requestID === current?.requestID ? [page.refetch()] : [])]);
            }
          }}
        >
          <RefreshCw className={busy ? 'animate-spin' : ''} />
        </Button>
        {id && openDetail(id)}
      </div>
      {busy ? (
        <Skeleton className='h-40' />
      ) : !aligned || !detail.data || !data || !calls || index.error || detail.error || page.error ? (
        <p role='status'>{t('roundInsights.snapshot.changed')}</p>
      ) : (
        <ContextWorkbench
          key={`${id}:${current.requestID}:${revision}`}
          detail={detail.data}
          data={data}
          onTechnical={() => {}}
          snapshotHeader={(i) => (
            <div className='flex flex-wrap items-center gap-2 text-sm tabular-nums' data-testid='snapshot-position'>
              <Badge variant='secondary'>
                {t(current === latest && i === calls.length - 1 ? 'roundInsights.snapshot.latest' : 'roundInsights.snapshot.history')}
              </Badge>
              {t('roundInsights.snapshot.step', { i: i + 1, total: calls.length })} · {formatDateTime(calls[i]?.startedAt)}
            </div>
          )}
        />
      )}
    </>
  );
}
