// 职责: 展示单轮总览、独占时间、Token 来源、资源和可追溯的调用明细。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/data/consumption-model.ts
//   frontend/src/features/round-insights/data/format.ts
//   frontend/src/features/round-insights/data/attribution.ts
//   frontend/src/features/round-insights/components/context-window-chart.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 注意事项: 阶段为网关视角；不把主动等待视为异常，不把关联请求的输入当成单个工具成本。
import { useMemo, useState, type ReactNode } from 'react';
import { ArrowUpRight, Download } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { contextGroup } from '../data/attribution';
import { consumption, requestCsv, sortedRows, sumKnown, timeKeys, type Row, type SortKey } from '../data/consumption-model';
import type { AnalysisProps, ContextBlock } from '../data/context';
import { formatClockTime, formatDurationMs as duration, formatPercent, ratioOf, formatTokenCount as compact } from '../data/format';
import { color as contextColor } from './context-window-chart';

const shades = [
  'bg-sky-500',
  'bg-violet-500',
  'bg-indigo-400',
  'bg-amber-500',
  'bg-emerald-500',
  'bg-zinc-400',
  'bg-pink-400',
  'bg-cyan-600',
  'bg-orange-400',
  'bg-lime-600',
  'bg-teal-500',
  'bg-blue-500',
  'bg-slate-400',
];
const num = (n?: number | null) => (n == null ? '—' : Number(n.toFixed(8)).toLocaleString('en-US', { maximumFractionDigits: 8 }));
const percent = (n: number | null, d: number | null) => formatPercent(ratioOf(n, d), 2);
const selectStyle = 'border-input bg-background h-9 max-w-full rounded-md border px-2 text-sm';
function Panel({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <Card className='min-w-0 gap-4 p-5'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='font-semibold'>{title}</h3>
        {action}
      </div>
      {children}
    </Card>
  );
}
function Note({ children }: { children: ReactNode }) {
  return <div className='text-muted-foreground text-xs leading-relaxed'>{children}</div>;
}
function Jump({ children, onClick }: { children: ReactNode; onClick: () => void }) {
  return (
    <button
      type='button'
      className='text-primary inline-flex cursor-pointer items-center gap-1 text-xs font-medium hover:underline'
      onClick={onClick}
    >
      {children}
      <ArrowUpRight className='size-3.5 shrink-0' />
    </button>
  );
}
function Stat({ label, value, hint, onClick }: { label: string; value: string; hint: string; onClick: () => void }) {
  return (
    <button type='button' onClick={onClick} className='bg-card hover:bg-muted/60 min-w-0 cursor-pointer rounded-xl border p-4 text-left'>
      <span className='text-muted-foreground flex items-center justify-between gap-1 text-sm'>
        {label}
        <ArrowUpRight className='size-4' />
      </span>
      <strong title={value} className='my-2 block truncate text-xl tabular-nums'>
        {value}
      </strong>
      <Note>{hint}</Note>
    </button>
  );
}
function Segments({ items }: { items: { name: string; value: number; raw?: number; text: string; color?: string; background?: string; open: () => void }[] }) {
  const total = sumKnown(items, (x) => x.value) ?? 0;
  const denominator = sumKnown(items, (x) => x.raw ?? x.value) ?? 0;
  return (
    <div className='space-y-2'>
      <div className='bg-muted my-2 flex h-3 overflow-hidden rounded'>
        {items.map((x) => (
          <button
            type='button'
            key={x.name}
            title={`${x.name} · ${x.text}`}
            aria-label={x.name}
            onClick={x.open}
            className={cn(x.color, 'cursor-pointer hover:opacity-70')}
            style={{ width: `${(100 * x.value) / (total || 1)}%`, background: x.background }}
          />
        ))}
      </div>
      {items.map((x) => (
        <button
          type='button'
          key={x.name}
          className='hover:bg-muted/60 flex w-full cursor-pointer items-center gap-2 rounded-md py-1 text-left text-sm tabular-nums'
          onClick={x.open}
        >
          <span className={cn(x.color, 'size-2 shrink-0 rounded-sm')} style={{ background: x.background }} />
          <span className='flex-1'>{x.name}</span>
          <strong className='font-medium'>{x.text}</strong>
          <span className='text-muted-foreground w-16 text-right text-xs'>{percent(x.raw ?? x.value, denominator)}</span>
        </button>
      ))}
    </div>
  );
}
function Grid({ head, children }: { head: string[]; children: ReactNode }) {
  return (
    <div className='max-h-[36rem] overflow-auto'>
      <table className='w-full text-right text-xs whitespace-nowrap tabular-nums [&_td]:px-3 [&_td]:py-3 [&_td:first-child]:text-left [&_tr]:border-b'>
        <thead className='bg-card sticky top-0 z-10'>
          <tr>
            {head.map((h, i) => (
              <th key={i} className='text-muted-foreground px-3 py-2 text-right font-medium first:text-left'>
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}
export function ConsumptionAnalysis({ detail, data, step, onStep, onInspect, onTab, tab }: AnalysisProps) {
  const { i18n, t } = useTranslation();
  const zh = i18n.language.startsWith('zh');
  const l = (cn: string, en: string) => (zh ? cn : en);
  const a = useMemo(() => consumption(detail, data), [detail, data]);
  const { round, calls } = detail;
  const [filter, setFilter] = useState('all'),
    [search, setSearch] = useState(''),
    [sort, setSort] = useState<SortKey>('seq'),
    [mode, setMode] = useState<'inputTokens' | 'outputTokens' | 'uncached'>('inputTokens');
  const timeNames = [
    l('首字等待', 'First token'),
    l('首字后响应', 'After first token'),
    l('模型耗时（未拆分）', 'Model · unsplit'),
    l('主动等待 · sleep', 'Explicit wait · sleep'),
    l('工具执行', 'Tool execution'),
    l('其他与未归因', 'Other / unknown'),
  ];
  const kindLabel = (kind: string) => t(`roundInsights.context.kind.${kind}`, { defaultValue: kind });
  const title = (b: ContextBlock) => b.name || kindLabel(b.kind);
  const inspect = (i: number) => {
    onStep(i);
    onInspect({ step: i, view: 'structured' });
  };
  const inspectBlock = (b: ContextBlock, i: number) => {
    onStep(i);
    onInspect({ step: i, view: 'block', blockID: b.id });
  };
  function records(target: 'events' | 'requests', f = 'all', s: SortKey = 'seq') {
    setFilter(f);
    setSearch('');
    setSort(s);
    onTab(target);
  }
  const context = (i: number) => {
    onStep(i);
    onTab('context');
  };
  const open = l('明细', 'Details'),
    noData = l('未取得相应记录，不按零计算。', 'Records unavailable, not treated as zero.');
  const usage = `${l('用量覆盖', 'Usage coverage')} ${a.usageCount} / ${calls.length}`;
  const tokenHint = l(
    '图形按每次实测输入校准后累计；图例和占比按原始估算合计。仅含有用量及可估算内容的请求。',
    'Bars sum contributions scaled to each measured input. Legend and percentages use raw estimates. Only requests with usage and estimates are included.'
  );
  const timingHint = l(
    '按实际经过时间对账；并行请求先开始者优先。工具仅在首次回传时计入前一段空档，同步多条结果只取最长自报时长，且不超过空档；位置为示意。',
    'Wall-clock accounting: earlier calls own overlaps. Only the longest tool duration per first return is allocated, capped by the preceding gap. Positions are illustrative.'
  );
  const showTokens = () => (
    <Panel
      title={l('输入 Token 来源', 'Input composition')}
      action={<Jump onClick={() => context(step)}>{l('上下文洞察', 'Inspect context')}</Jump>}
    >
      <div className='grid grid-cols-2 gap-3'>
        <div>
          <Note>{l('累计输入', 'Total input')}</Note>
          <b className='text-xl'>{num(a.input)}</b>
        </div>
        <div>
          <Note>{l('单次输入峰值', 'Peak input')}</Note>
          <b className='text-xl'>{num(a.peak)}</b>
        </div>
      </div>
      {a.share.length ? (
        <Segments
          items={a.share.map((x) => ({
            name: kindLabel(x.kind),
            value: x.value,
            raw: x.raw,
            text: `≈ ${num(x.raw)}`,
            background: contextColor(x.kind),
            open: () => {
              const hit = a.ranking.find((r) => contextGroup(r.block) === x.kind);
              if (hit) inspectBlock(hit.block, hit.first);
            },
          }))}
        />
      ) : (
        <Note>{noData}</Note>
      )}
      <Note>
        {tokenHint} {l('含可估算内容的请求', 'Steps with estimates')} {a.mapped} / {calls.length} ·{' '}
        {l('点选来源查看贡献最大的内容块。', 'Choose a source for its top block.')}
      </Note>
    </Panel>
  );
  const showTime = () => (
    <Panel
      title={l('时间构成', 'Time breakdown')}
      action={<Jump onClick={() => onTab(tab === 'time' ? 'technical' : 'time')}>{l('调用时间线', 'Call timeline')}</Jump>}
    >
      <div className='grid grid-cols-2 gap-3'>
        <div>
          <Note>{l('总耗时', 'Elapsed')}</Note>
          <b className='text-xl'>{duration(a.total)}</b>
        </div>
        <div>
          <Note>{a.times.sleep ? l('扣除主动等待', 'Excluding explicit waits') : l('模型时间占比', 'Model share')}</Note>
          <b className='text-xl'>
            {a.times.sleep ? duration(a.total - a.times.sleep) : percent(a.times.first + a.times.generation + a.times.model, a.total)}
          </b>
        </div>
      </div>
      <Segments
        items={timeKeys.flatMap((key, i) =>
          a.times[key] > 0
            ? [
                {
                  name: timeNames[i],
                  value: a.times[key],
                  color: shades[i],
                  text: tab === 'time' ? `${num(a.times[key])} ms` : duration(a.times[key]),
                  open: () =>
                    records(
                      'events',
                      key === 'sleep' ? 'sleep' : key === 'execution' ? 'work' : 'all',
                      key === 'sleep' || key === 'execution'
                        ? 'wall'
                        : key === 'first'
                          ? 'firstTokenMs'
                          : key === 'unknown'
                            ? 'gap'
                            : 'durationMs'
                    ),
                },
              ]
            : []
        )}
      />
      <Note>{timingHint}</Note>
    </Panel>
  );
  const ranking = () => (
    <Panel
      title={l('累计输入贡献 TOP 5', 'Top 5 input contributors')}
      action={<Jump onClick={() => context(step)}>{l('上下文洞察', 'Inspect context')}</Jump>}
    >
      {a.ranking.length ? (
        <Grid
          head={[
            l('内容块', 'Block'),
            l('首次可计量', 'First measured'),
            l('携带次数', 'Occurrences'),
            l('单次峰值', 'Peak'),
            l('累计估算', 'Estimated total'),
            l('输入占比', 'Input share'),
            open,
          ]}
        >
          {a.ranking.slice(0, 5).map(({ block: b, tokens, first, peak }) => (
            <tr key={b.id}>
              <td>
                <span className='block max-w-80 truncate' title={title(b)}>
                  {title(b)}
                </span>
                <span className='text-muted-foreground'>{kindLabel(b.kind)}</span>
              </td>
              <td>#{first + 1}</td>
              <td>{b.steps.length}</td>
              <td>≈ {num(peak)}</td>
              <td>≈ {num(tokens)}</td>
              <td>{percent(tokens, a.input)}</td>
              <td>
                <Jump onClick={() => inspectBlock(b, first)}>{open}</Jump>
              </td>
            </tr>
          ))}
        </Grid>
      ) : (
        <Note>{noData}</Note>
      )}
      <Note>
        {tokenHint} {l('内容权限以当前项目为准。', 'Content access follows project permissions.')}
      </Note>
    </Panel>
  );
  const sortKeys: Record<SortKey, string> = {
    seq: l('时间顺序', 'Chronological'),
    gap: l('间隔最长', 'Longest gap'),
    wall: l('工具最久', 'Longest tool'),
    size: l('返回最大', 'Largest result'),
    durationMs: l('模型最慢', 'Slowest model'),
    firstTokenMs: l('首字最慢', 'Longest TTFT'),
    inputTokens: l('输入最多', 'Most input'),
    outputTokens: l('输出最多', 'Most output'),
    uncached: l('非缓存最多', 'Most uncached'),
    cost: l('费用最高', 'Highest cost'),
    growth: l('输入增长最大', 'Largest input increase'),
  };
  function table(rows: Row[], event: boolean) {
    return (
      <Grid
        head={[
          l('请求', 'Request'),
          l('请求开始', 'Start'),
          ...(event
            ? [
                l('前置工具', 'Prior tools'),
                l('调用间隔', 'Gap'),
                l('最长自报', 'Longest wall'),
                l('计入时间轴', 'Allocated'),
                l('返回字节', 'Result bytes'),
                l('模型耗时', 'Model'),
                l('输入', 'Input'),
              ]
            : [
                l('模型', 'Model'),
                l('状态', 'Status'),
                l('模型耗时', 'Model time'),
                l('首字', 'TTFT'),
                l('输入', 'Input'),
                l('缓存', 'Cached'),
                l('非缓存', 'Uncached'),
                l('输出', 'Output'),
                l('费用', 'Cost'),
              ]),
          open,
        ]}
      >
        {rows.map((r) => (
          <tr key={r.call.requestID} className='hover:bg-muted/40'>
            <td>
              <Jump onClick={() => inspect(r.i)}>#{r.i + 1}</Jump>
            </td>
            <td title={r.call.startedAt}>{formatClockTime(r.call.startedAt)}</td>
            {event ? (
              <>
                <td className='max-w-72 whitespace-normal'>
                  {r.results.length
                    ? r.results.map(({ block: b }) => (
                        <button
                          key={b.id}
                          className='text-primary mx-1 cursor-pointer break-all hover:underline'
                          onClick={() => inspectBlock(b, r.i)}
                        >
                          {title(b)}
                        </button>
                      ))
                    : '—'}
                </td>
                <td>{duration(r.gap)}</td>
                <td>{duration(r.wall)}</td>
                <td>{r.wall == null ? '—' : duration(r.used)}</td>
                <td>{num(r.size)}</td>
                <td>{duration(r.call.durationMs)}</td>
                <td>{num(r.call.inputTokens)}</td>
              </>
            ) : (
              <>
                <td>{r.call.modelID}</td>
                <td>{t(`roundInsights.status.${r.call.status}`, { defaultValue: r.call.status })}</td>
                <td>{duration(r.call.durationMs)}</td>
                <td>{duration(r.call.firstTokenMs)}</td>
                <td>{num(r.call.inputTokens)}</td>
                <td>{num(r.call.cachedTokens)}</td>
                <td>{num(r.uncached)}</td>
                <td>{num(r.call.outputTokens)}</td>
                <td>{num(r.call.cost)}</td>
              </>
            )}
            <td>
              <Jump onClick={() => context(r.i)}>{l('上下文', 'Context')}</Jump>
            </td>
          </tr>
        ))}
      </Grid>
    );
  }
  const resultInfo = l(
    '工具按结果首次回传的步骤归组；后续输入是关联请求的完整输入，不代表该工具的费用。同一次请求可能关联多种工具，请勿跨行累加。',
    'Tool results are grouped at first return. Linked input covers the entire request, not the cost of the tool. One request can appear in multiple rows; do not sum across tools.'
  );
  if (tab === 'events' || tab === 'requests') {
    const event = tab === 'events';
    const q = search.trim().replace(/^#/, '').toLowerCase();
    const list = sortedRows(
      a.rows.filter(
        (r) =>
          (filter === 'all' ||
            (filter === 'sleep' && r.waiting) ||
            (filter === 'work' && r.working) ||
            (filter === 'missing' && r.call.inputTokens == null) ||
            (filter === 'canceled' && r.call.status === 'canceled') ||
            (filter === 'failed' && r.call.status === 'failed') ||
            (filter.startsWith('tool:') && r.names.includes(filter.slice(5)))) &&
          (!q || String(r.i + 1) === q || [r.call.requestID, r.call.modelID, ...r.names].some((x) => x.toLowerCase().includes(q)))
      ),
      sort
    );
    function download() {
      const labels = l(
        '序号,请求ID,模型,开始,结束,状态,前置工具,间隔ms,最长工具ms,计入时间轴ms,返回字节,模型ms,首字ms,输入,缓存,非缓存,输出,推理,费用',
        'Sequence,Request ID,Model,Start,End,Status,Prior tools,Gap ms,Longest tool ms,Allocated ms,Result bytes,Model ms,TTFT ms,Input,Cached,Uncached,Output,Reasoning,Cost'
      ).split(',');
      const href = URL.createObjectURL(new Blob([requestCsv(list, labels)], { type: 'text/csv;charset=utf-8' }));
      const el = document.createElement('a');
      el.href = href;
      el.download = 'round-requests.csv';
      el.click();
      setTimeout(() => URL.revokeObjectURL(href), 1000);
    }
    return (
      <Panel
        title={event ? l('执行过程', 'Execution history') : l('请求明细', 'Request ledger')}
        action={
          <Button variant='outline' size='sm' disabled={!list.length} onClick={download}>
            <Download />
            {l('导出筛选结果', 'Export filtered CSV')}
          </Button>
        }
      >
        <div className='flex flex-wrap gap-2'>
          <Input
            className='w-72'
            placeholder={l('序号、请求 ID、模型或工具', 'Sequence, request ID, model or tool')}
            aria-label={l('筛选记录', 'Search records')}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          <select className={selectStyle} aria-label={l('类型', 'Type')} value={filter} onChange={(e) => setFilter(e.target.value)}>
            <option value='all'>{l('全部', 'All')}</option>
            <option value='sleep'>{l('主动等待', 'Explicit wait')}</option>
            <option value='work'>{l('其他工具', 'Other tools')}</option>
            <option value='failed'>{l('失败', 'Failed')}</option>
            <option value='missing'>{l('用量未知', 'Missing usage')}</option>
            <option value='canceled'>{l('已取消', 'Canceled')}</option>
            {a.groups.map((g) => (
              <option key={g.name} value={'tool:' + g.name}>
                {g.name} · {g.count}
              </option>
            ))}
          </select>
          <select className={selectStyle} aria-label={l('排序', 'Sort')} value={sort} onChange={(e) => setSort(e.target.value as SortKey)}>
            {Object.entries(sortKeys).map(([key, value]) => (
              <option key={key} value={key}>
                {value}
              </option>
            ))}
          </select>
          <Button variant='ghost' size='sm' onClick={() => records(tab)}>
            {l('重置', 'Reset')}
          </Button>
        </div>
        <Note>
          {list.length} / {a.rows.length} · {l('已知输入', 'Known input')} {num(sumKnown(list, (r) => r.call.inputTokens))} ·{' '}
          {l('已记录费用', 'Recorded cost')} {num(sumKnown(list, (r) => r.call.cost))} ·{' '}
          {l('导出仅含元数据，不含正文。', 'CSV contains metadata only.')}
        </Note>
        {list.length ? table(list, event) : <Note>{l('没有匹配记录。', 'No matches.')}</Note>}
        {event && <Note>{resultInfo}</Note>}
      </Panel>
    );
  }
  if (tab === 'resources')
    return (
      <div className='space-y-4'>
        <Panel
          title={l('工具与资源', 'Tools & resources')}
          action={<Jump onClick={() => records('events')}>{l('执行过程', 'Execution history')}</Jump>}
        >
          {a.groups.length ? (
            <Grid
              head={[
                l('工具 / 资源', 'Tool / resource'),
                l('结果次数', 'Results'),
                l('耗时覆盖', 'Timed'),
                l('自报累计', 'Reported'),
                l('计入时间轴', 'Allocated'),
                l('结果字节', 'Result bytes'),
                l('首次返回估算 Token', 'Est. on return'),
                l('关联输入', 'Linked input'),
                l('其中缓存', 'Cached'),
                open,
              ]}
            >
              {a.groups.map((g) => (
                <tr key={g.name}>
                  <td>
                    <Jump onClick={() => inspectBlock(g.first, g.steps[0])}>{g.name}</Jump>
                  </td>
                  <td>{g.count}</td>
                  <td>
                    {g.measured} / {g.count}
                  </td>
                  <td>{g.measured ? duration(g.reported) : '—'}</td>
                  <td>{g.measured ? duration(g.attributed) : '—'}</td>
                  <td>{num(g.size)}</td>
                  <td>{g.known ? '≈ ' + num(g.tokens) : '—'}</td>
                  <td>{num(g.input)}</td>
                  <td>{num(g.cached)}</td>
                  <td>
                    <Jump onClick={() => records('events', 'tool:' + g.name)}>{open}</Jump>
                  </td>
                </tr>
              ))}
            </Grid>
          ) : (
            <Note>{noData}</Note>
          )}
          <Note>
            {resultInfo}{' '}
            {l(
              '首步已有的历史结果不计入本轮执行。没有可核验标识的 MCP 和 Skill 不单独归类。',
              'Historical results in the first step are excluded. MCP and skills need explicit evidence.'
            )}
          </Note>
        </Panel>
        {a.opaque.length > 0 && (
          <Panel title={l('附件与未识别内容', 'Attachments & opaque blocks')}>
            <Grid
              head={[
                l('来源 / 名称', 'Source / name'),
                l('媒体类型', 'Media type'),
                l('分辨率', 'Resolution'),
                l('传输体积', 'Transport size'),
                l('解码后大小', 'Decoded size'),
                l('首次出现', 'First seen'),
                l('携带次数', 'Occurrences'),
                l('累计传输体积', 'Total transport size'),
              ]}
            >
              {a.opaque.map((b) => (
                <tr key={b.id}>
                  <td>
                    <Jump onClick={() => inspectBlock(b, b.steps[0] ?? 0)}>
                      {kindLabel(b.kind)}
                      {b.name ? ' · ' + b.name : ''}
                    </Jump>
                  </td>
                  <td>{b.mediaType || '—'}</td>
                  <td>{b.width && b.height ? `${num(b.width)} × ${num(b.height)}` : '—'}</td>
                  <td>{num(b.bytes)} B</td>
                  <td>{b.decodedBytes && b.decodedBytes > 0 ? `${num(b.decodedBytes)} B` : '—'}</td>
                  <td>#{(b.steps[0] ?? 0) + 1}</td>
                  <td>{num(b.steps.length)}</td>
                  <td>{num(b.bytes * b.steps.length)} B</td>
                </tr>
              ))}
            </Grid>
            <Note>
              {l(
                '传输体积不等于 Token；累计体积按已解析的关联请求统计。点击条目查看元数据和携带记录。',
                'Transport size is not token usage. Totals include parsed occurrences. Select a row for metadata and related requests.'
              )}
            </Note>
          </Panel>
        )}
        {a.groups.length > 0 && (
          <Panel
            title={l('返回内容最大的步骤', 'Largest returns')}
            action={<Jump onClick={() => records('events', 'all', 'size')}>{l('查看全部', 'View all')}</Jump>}
          >
            {table(
              sortedRows(
                a.rows.filter((r) => r.results.length),
                'size'
              ).slice(0, 5),
              true
            )}
          </Panel>
        )}
        {ranking()}
      </div>
    );
  if (tab === 'time')
    return (
      <div className='space-y-4'>
        <Panel
          title={l('经过时间轴', 'Elapsed timeline')}
          action={<Jump onClick={() => onTab('technical')}>{l('原始调用', 'Technical details')}</Jump>}
        >
          <div className='bg-muted flex h-10 overflow-hidden rounded-lg'>
            {a.timeline.map((x, i) => (
              <button
                type='button'
                className={cn(shades[timeKeys.indexOf(x.kind)], 'min-w-0 cursor-pointer hover:opacity-60')}
                key={i}
                style={{ width: `${(x.ms / (a.total || 1)) * 100}%` }}
                aria-label={`#${x.step + 1} ${timeNames[timeKeys.indexOf(x.kind)]}`}
                title={`#${x.step + 1} · ${timeNames[timeKeys.indexOf(x.kind)]} · ${num(x.ms)} ms`}
                onClick={() => inspect(x.step)}
              />
            ))}
          </div>
          <div className='flex justify-between text-xs tabular-nums'>
            {[0, 0.25, 0.5, 0.75, 1].map((n) => (
              <span key={n}>{duration(n * a.total)}</span>
            ))}
          </div>
          <Note>{timingHint}</Note>
        </Panel>
        <div className='grid gap-4 xl:grid-cols-2'>
          {showTime()}
          <Panel title={l('时间对账', 'Time reconciliation')}>
            {[
              [l('实际经过', 'Elapsed'), a.total],
              [l('模型调用累计（含并行）', 'Sum of calls incl. overlap'), round.modelMs],
              ...(a.overlapped ? [[l('重叠请求时长（已扣除）', 'Overlaps excluded'), a.overlapped]] : []),
              ...(a.times.sleep
                ? [
                    [l('主动等待', 'Explicit waits'), a.times.sleep],
                    [l('非主动等待耗时', 'Excluding explicit waits'), a.total - a.times.sleep],
                  ]
                : []),
            ].map(([n, v]) => (
              <div key={n} className='flex justify-between gap-2 text-sm'>
                <span>{n}</span>
                <b>{num(Number(v))} ms</b>
              </div>
            ))}
            <Note>
              {l(
                '扣除主动等待不等于有效工作时间。没有计时证据的空档保留为未归因。',
                'Excluding explicit waits is not productive time. Unreported gaps remain unattributed.'
              )}
            </Note>
          </Panel>
        </div>
        {a.rows.some((r) => r.gap > 0) && (
          <Panel title={l('最长调用间隔', 'Longest gaps')} action={<Jump onClick={() => records('events', 'all', 'gap')}>{open}</Jump>}>
            {table(
              sortedRows(
                a.rows.filter((r) => r.gap > 0),
                'gap'
              ).slice(0, 6),
              true
            )}
          </Panel>
        )}
      </div>
    );
  if (tab === 'tokens') {
    const chosen = a.rows[step] ?? a.rows[0];
    const value = (r: Row) => (mode === 'uncached' ? r.uncached : r.call[mode]);
    const max = a.rows.reduce((m, r) => Math.max(m, value(r) ?? 0), 1);
    return (
      <div className='space-y-4'>
        <div className='grid gap-4 xl:grid-cols-2'>
          {showTokens()}
          <Panel title={l('Token 对账', 'Token accounting')}>
            {[
              [l('累计输入', 'Total input'), a.input],
              [l('其中缓存', 'Cached input'), a.cached],
              [l('非缓存输入', 'Uncached input'), a.uncache],
              [l('输出（另计）', 'Output (separate)'), a.output],
              [l('其中推理', 'Reasoning subset'), sumKnown(calls, (c) => c.reasoningTokens)],
            ].map(([label, v]) => (
              <div key={label} className='flex justify-between gap-2 text-sm'>
                <span>{label}</span>
                <b>{num(v as number | null)}</b>
              </div>
            ))}
            <Note>
              {usage} · {l('缓存已含在输入中；非缓存不等于新增内容。', 'Cache is included in input. Uncached does not mean new.')}
            </Note>
          </Panel>
        </div>
        {chosen && (
          <Panel
            title={l('每次请求的变化', 'Per-request token counts')}
            action={
              <div className='flex gap-1'>
                {(['inputTokens', 'uncached', 'outputTokens'] as const).map((m, i) => (
                  <Button size='sm' variant={mode === m ? 'secondary' : 'ghost'} key={m} onClick={() => setMode(m)}>
                    {[l('输入', 'Input'), l('非缓存', 'Uncached'), l('输出', 'Output')][i]}
                  </Button>
                ))}
              </div>
            }
          >
            <div className='overflow-x-auto'>
              <div className='flex h-36 items-end gap-px border-b' style={{ minWidth: `${calls.length * 5}px` }}>
                {a.rows.map((r) => (
                  <button
                    type='button'
                    title={`#${r.i + 1} · ${num(value(r))}`}
                    aria-label={`#${r.i + 1} · ${num(value(r))}`}
                    key={r.i}
                    onClick={() => onStep(r.i)}
                    className='hover:bg-muted flex h-full max-w-16 flex-1 cursor-pointer items-end'
                  >
                    <span
                      className={cn(
                        'w-full rounded-t-sm',
                        value(r) == null ? 'bg-muted-foreground' : r.i === chosen.i ? 'bg-primary' : 'bg-sky-500/70'
                      )}
                      style={{ height: `${Math.max(2, ((value(r) ?? 0) * 100) / max)}%` }}
                    />
                  </button>
                ))}
              </div>
            </div>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <span>
                #{chosen.i + 1} · {num(value(chosen))} Token · {l('输入变化', 'Input delta')} {num(chosen.growth)}
              </span>
              <div className='flex items-center gap-2'>
                <Button variant='outline' size='sm' disabled={!chosen.i} onClick={() => onStep(chosen.i - 1)}>
                  ‹
                </Button>
                <input
                  type='range'
                  aria-label={l('请求序号', 'Request number')}
                  min={0}
                  max={calls.length - 1}
                  value={chosen.i}
                  onChange={(e) => onStep(Number(e.target.value))}
                />
                <Button variant='outline' size='sm' disabled={chosen.i === calls.length - 1} onClick={() => onStep(chosen.i + 1)}>
                  ›
                </Button>
              </div>
              <Jump onClick={() => context(chosen.i)}>{l('查看本步上下文', 'Inspect context')}</Jump>
            </div>
            <Note>
              {l(
                '灰色标记代表用量未知；下方为本步按实测输入校准后的前 5 项贡献。',
                'Gray indicates missing usage. The top five contributions below are scaled to this step’s measured input.'
              )}
            </Note>
            {[...chosen.allocations]
              .filter((x) => x.tokens != null)
              .sort((x, y) => (y.tokens ?? 0) - (x.tokens ?? 0))
              .slice(0, 5)
              .map(({ block: b, tokens }) => (
                <div className='flex flex-wrap justify-between gap-2' key={b.id}>
                  <Jump onClick={() => inspectBlock(b, chosen.i)}>{title(b)}</Jump>
                  <span className='text-sm'>
                    {num(b.bytes)} B · {tokens == null ? '—' : '≈ ' + num(tokens)} Token
                  </span>
                </div>
              ))}
          </Panel>
        )}
        {ranking()}
      </div>
    );
  }
  const recovered = round.retryCount,
    toolCount = sumKnown(detail.toolStats, (x) => x.calls) ?? 0;
  return (
    <div className='space-y-4'>
      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-5'>
        <Stat
          label={l('总耗时', 'Elapsed')}
          value={duration(a.total)}
          hint={a.times.sleep ? `${l('扣除主动等待', 'Excluding waits')} ${duration(a.total - a.times.sleep)}` : `${num(a.total)} ms`}
          onClick={() => onTab('time')}
        />
        <Stat
          label={l('模型请求', 'Model requests')}
          value={num(calls.length)}
          hint={`${l('重试', 'Retries')} ${recovered} · ${l('取消', 'Canceled')} ${round.canceledCalls}`}
          onClick={() => records('requests')}
        />
        <Stat
          label={l('工具调用', 'Tool calls')}
          value={detail.toolsAvailable ? num(toolCount) : '—'}
          hint={`${l('确定失败', 'Confirmed failures')} ${detail.toolsAvailable ? num(sumKnown(detail.toolStats, (x) => x.certainFailures) ?? 0) : '—'}`}
          onClick={() => onTab('resources')}
        />
        <Stat
          label={l('Token 总量', 'Total tokens')}
          value={compact(a.input == null || a.output == null ? null : a.input + a.output)}
          hint={usage}
          onClick={() => onTab('tokens')}
        />
        <Stat
          label={l('已记录费用', 'Recorded cost')}
          value={num(sumKnown(calls, (c) => c.cost))}
          hint={`${l('费用覆盖', 'Cost coverage')} ${a.costCount} / ${calls.length}`}
          onClick={() => records('requests', 'all', 'cost')}
        />
      </div>
      <div className='grid gap-4 xl:grid-cols-2'>
        {showTime()}
        {showTokens()}
      </div>
      {(a.waits.length > 0 || a.growthPeak || a.usageCount < calls.length || round.failedCalls > 0) && (
        <Panel title={l('执行特征与证据', 'Execution characteristics & evidence')}>
          {a.waits.length > 0 && (
            <div className='space-y-1'>
              <Jump onClick={() => records('events', 'sleep')}>
                {l('主动等待后的请求', 'Requests following waits')} · {a.waits.length}
              </Jump>
              <Note>
                {l('计入经过时间', 'Attributed')} {duration(a.times.sleep)} · {l('关联输入', 'Linked input')}{' '}
                {num(sumKnown(a.waits, (r) => r.call.inputTokens))} ·{' '}
                {l(
                  '主动等待可能属于任务安排。关联输入不代表可节省用量。',
                  'Waits may be intentional. Linked input is not potential savings.'
                )}
              </Note>
            </div>
          )}
          {a.growthPeak && (
            <div>
              <Jump
                onClick={() => {
                  const i = a.growthPeak!.i;
                  onStep(i);
                  onInspect({ step: i, view: 'diff', baseline: i - 1 });
                }}
              >
                {l('输入增长最大', 'Largest input increase')} · #{a.growthPeak.i + 1} · +{num(a.growthPeak.growth)} Token
              </Jump>
              <Note>
                {l(
                  '比较相邻请求，不能将增长全部归因于单个工具。',
                  'Compare neighboring requests. Growth cannot be attributed to one tool alone.'
                )}
              </Note>
            </div>
          )}
          {round.failedCalls > 0 && (
            <Jump onClick={() => records('requests', 'failed')}>
              {l('失败调用', 'Failed calls')} · {round.failedCalls}
            </Jump>
          )}
          {a.usageCount < calls.length && (
            <Jump onClick={() => records('requests', 'missing')}>
              {l('缺少用量的请求', 'Requests missing usage')} · {calls.length - a.usageCount}
            </Jump>
          )}
        </Panel>
      )}
      {ranking()}
    </div>
  );
}
