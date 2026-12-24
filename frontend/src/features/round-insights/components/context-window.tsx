// 职责: 按请求切换窗口分布、上下文目录、增量趋势与事件，正文只交给受控查看器。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/data/attribution.ts
//   frontend/src/features/round-insights/components/context-window-chart.tsx
//   frontend/src/features/round-insights/components/context-window-attachments.tsx
//   frontend/src/features/round-insights/components/context-window-layout.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import { useEffect, useMemo, useRef, useState } from 'react';
import { ChevronLeft, ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { contextGroup, contextGroups, rawTokens } from '../data/attribution';
import type { ContextProps, ContextBlock } from '../data/context';
import { formatDateTime, formatDurationMs, ratioOf } from '../data/format';
import { AttachmentCard } from './context-window-attachments';
import { ContextWindowChart, Switch, byteSize, color, dot, kindName, num, percent } from './context-window-chart';
import { detailFilter, detailKind, isAttachment, matchesSource, windowAnalysis, windowRatio, windowTrend } from './context-window-layout';

const field = 'bg-background border-input h-8 min-w-0 max-w-full rounded-md border px-2 text-xs';

export function ContextWindow({
  detail,
  data,
  step,
  onStep,
  onInspect,
  onTab,
  onRetryStep,
  evidencePosition,
}: ContextProps & { evidencePosition?: number }) {
  const { i18n, t } = useTranslation();
  const zh = i18n.language.startsWith('zh');
  const text = (cn: string, en: string) => (zh ? cn : en);
  const name = (k: string) => kindName(t, k);
  const [bytes, setBytes] = useState(false),
    [showDetails, setShowDetails] = useState(false),
    [delta, setDelta] = useState('all'),
    [order, setOrder] = useState('seq'),
    [filter, setFilter] = useState(''),
    [query, setQuery] = useState(''),
    [event, setEvent] = useState('all'),
    [page, setPage] = useState(evidencePosition ? Math.floor((evidencePosition - 1) / 30) : 0),
    [scope, setScope] = useState('step');
  const { rows, totals, observed, blocks, peak: inputPeak } = useMemo(() => windowAnalysis(data, detail.calls), [data, detail.calls]);
  const detailed = bytes || showDetails;
  const trend = useMemo(() => windowTrend(rows, bytes, delta === 'add', detailed), [rows, bytes, delta, detailed]);
  const chartRef = useRef<HTMLDivElement>(null);
  const evidence = useRef<HTMLTableRowElement>(null);
  const ready = data.steps[step]?.available;
  useEffect(() => {
    if (ready && evidencePosition) evidence.current?.scrollIntoView({ block: 'center' });
  }, [ready, evidencePosition]);
  useEffect(() => {
    const el = chartRef.current,
      button = el?.querySelector<HTMLButtonElement>('[aria-pressed=true]');
    if (el && button) {
      const a = el.getBoundingClientRect(),
        b = button.getBoundingClientRect();
      if (b.left < a.left || b.right > a.right) el.scrollLeft += b.left - a.left - el.clientWidth / 2;
    }
  }, [step, rows.length]);
  if (!rows.length) return <Card className='p-5 text-sm'>{text('无上下文数据', 'No context available')}</Card>;
  const ix = Math.min(Math.max(step, 0), rows.length - 1),
    r = rows[ix],
    s = r.step,
    used = r.input,
    occupancy = used ?? r.rawTotal,
    estimated = used == null && occupancy != null,
    cap = ['unknown', 'ambiguous', 'inconsistent'].includes(s.source) || !(s.contextLimit > 0) ? 0 : s.contextLimit,
    cache = r.call?.cachedTokens,
    ratio = windowRatio(occupancy, cap),
    remaining = ratio == null || occupancy == null ? null : Math.max(0, cap - occupancy);
  const sources: Record<string, string> = {
    magpie_catalog: text('Magpie 当前路由规格，非历史快照', 'Current Magpie route specification, not a historical snapshot'),
    operator: text('管理员参考配置', 'Operator reference'),
    upstream_card: text('上游模型卡片', 'Upstream model card'),
    channel_card: text('渠道模型卡片', 'Channel model card'),
    alias_card: text('别名模型卡片', 'Alias model card'),
    request_card: text('请求模型卡片', 'Requested model card'),
    catalog: text('模型目录', 'Model catalog'),
  };
  const peak = trend.reduce<number | null>((m, j) => (j.sum == null ? m : Math.max(m ?? 0, j.sum)), null);
  const stateText = (state?: string) =>
    (
      ({
        loading: text('正在解析本步内容…', 'Analyzing this step…'),
        deferred: text('本步内容待加载。', 'Content pending for this step.'),
        error: text('本步解析失败。', 'Step analysis failed.'),
        oversize: text('本步内容超出单步分析上限。', 'This step exceeds the analysis size limit.'),
        unsupported: text('暂不支持此请求的内容格式。', 'Unsupported request format.'),
        missing: text('未保留完整内容块，无法绘制本次分布。', 'No complete content retained.'),
      }) as Record<string, string>
    )[state ?? 'missing'] ?? text('本步尚无完整的内容分布。', 'Distribution unavailable.');
  const select = (i: number) => {
    setPage(0);
    setScope('step');
    setFilter('');
    setQuery('');
    onStep(i);
  };
  const inspect = (b: ContextBlock, i = ix) =>
    onInspect({ step: b.steps.includes(i) ? i : (b.steps[0] ?? i), blockID: b.id, view: 'block' });
  const focus = (k: string) => {
    setFilter(k);
    setScope('step');
    setQuery('');
    setPage(0);
  };
  const global = scope === 'round';
  const shares = new Map(r.entries.map(({ b, share }) => [b.id, share]));
  const result = global
    ? data.blocks.map((b, pos) => ({
        b,
        pos,
        group: contextGroup(b),
        raw: rawTokens(b),
        share: shares.get(b.id) ?? null,
      }))
    : r.entries;
  const choices = [...new Set(result.flatMap(({ b }) => [b.kind, detailFilter(detailKind(b))]))];
  const categories = new Set(result.map((x) => x.group));
  const search = query.trim().toLowerCase();
  const shown = result
    .filter(
      ({ b, group }) =>
        matchesSource(b, filter) &&
        (!search || [b.name, name(detailKind(b)), group && name(group), b.file, b.action].join(' ').toLowerCase().includes(search))
    )
    .sort((a, b) => {
      switch (order) {
        case 'total':
          return (totals.get(b.b.id) ?? -1) - (totals.get(a.b.id) ?? -1);
        case 'time':
          return (b.b.wallMs ?? -1) - (a.b.wallMs ?? -1);
        case 'bytes':
          return b.b.bytes - a.b.bytes;
        case 'count':
          return b.b.steps.length - a.b.steps.length;
        default:
          return a.pos - b.pos;
      }
    });
  const maxPage = Math.max(0, Math.ceil(shown.length / 30) - 1),
    current = Math.min(page, maxPage);
  const eventNames: Record<string, string> = {
    compact: text('确认压缩', 'Compaction'),
    suspected: text('疑似压缩', 'Possible compaction'),
    removed: text('移出', 'Removed'),
    model: text('切换模型', 'Model switch'),
    inject: text('加入', 'Added'),
  };
  const events = rows.flatMap((row, i) => {
    const a = [] as { kind: string; i: number; label: string; block?: ContextBlock }[];
    const change = row.step.event;
    if (change)
      a.push({
        kind: change,
        i,
        label:
          change === 'model'
            ? `${rows[i - 1]?.step.model ?? '—'} → ${row.step.model}`
            : text(`加入 ${row.added.size} 块 · 移出 ${row.removed.length} 块`, `Added ${row.added.size} · Removed ${row.removed.length}`),
      });
    if (change !== 'model' && i > 0 && row.step.model !== rows[i - 1].step.model)
      a.push({ kind: 'model', i, label: `${rows[i - 1].step.model} → ${row.step.model}` });
    if (!change && row.removed.length) a.push({ kind: 'removed', i, label: `${row.removed.length} ${text('块', 'blocks')}` });
    for (const id of row.added) {
      const b = blocks.get(id);
      if (
        b &&
        ['system', 'inject', 'summary', 'skill', 'skill_catalog', 'tool_definition', 'mcp_definition', 'mcp_result'].includes(b.kind)
      )
        a.push({ kind: 'inject', i, label: b.name || name(b.kind), block: b });
    }
    return a;
  });
  const visibleEvents = events.filter((e) => event === 'all' || event === e.kind);
  const media = data.blocks.filter(isAttachment);
  const localMedia = r.entries.filter(({ b }) => isAttachment(b));
  const unknown = r.entries.filter(({ b }) => b.kind === 'opaque' || b.kind === 'other');
  // A tool call and its result share the file name; count the operation only once.
  const files = data.blocks
    .filter((b) => b.file && (b.kind === 'tool_call' || b.kind === 'mcp_call'))
    .sort((a, b) => (a.steps[0] ?? 0) - (b.steps[0] ?? 0));
  const before = ix > 0 ? rows[ix - 1].input : null;
  const nav = (
    <div className='flex min-w-0 flex-wrap items-center gap-1'>
      <Button
        size='icon'
        variant='outline'
        className='size-8'
        aria-label={text('上一步', 'Previous')}
        disabled={ix === 0}
        onClick={() => select(ix - 1)}
      >
        <ChevronLeft />
      </Button>
      <select aria-label={text('切换请求', 'Select step')} className={field} value={ix} onChange={(e) => select(+e.target.value)}>
        {rows.map((row, i) => (
          <option key={row.step.requestID} value={i}>
            #{i + 1} / {rows.length} · {formatDateTime(row.call?.startedAt)}
          </option>
        ))}
      </select>
      <Button
        size='icon'
        variant='outline'
        className='size-8'
        aria-label={text('下一步', 'Next')}
        disabled={ix + 1 === rows.length}
        onClick={() => select(ix + 1)}
      >
        <ChevronRight />
      </Button>
    </div>
  );
  return (
    <div className='min-w-0 space-y-4 text-sm tabular-nums'>
      {data.truncated && (
        <p role='status' className='rounded-lg border border-amber-500/40 p-3'>
          {text('数据已截断，累计贡献和事件仅覆盖已解析部分。', 'Partial data. Contributions and events only cover parsed content.')}
        </p>
      )}
      <Card className='min-w-0 gap-4 p-4 sm:p-5'>
        <div className='flex flex-wrap items-center justify-between gap-3'>
          <div>
            <h2 className='font-semibold'>{text('上下文窗口', 'Context window')}</h2>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t('roundInsights.context.snapshot', { time: formatDateTime(r.call?.startedAt) })}
            </p>
          </div>
          <div className='flex flex-wrap items-center gap-2'>
            <span className='text-muted-foreground max-w-72 truncate text-xs' title={s.model}>
              {s.model}
            </span>
            {nav}
            <Button size='sm' variant='outline' onClick={() => onInspect({ step: ix, view: 'structured' })}>
              {text('请求快照', 'Snapshot')}
            </Button>
            <Button size='sm' variant='outline' disabled={!ix} onClick={() => onInspect({ step: ix, view: 'diff', baseline: ix - 1 })}>
              {text('对比上一步', 'Compare previous')}
            </Button>
          </div>
        </div>
        <div className='grid gap-4 md:grid-cols-2 md:gap-12'>
          <div>
            <p className='text-muted-foreground text-xs'>{text('已用上下文 · 本次输入', 'Context used · current input')}</p>
            <strong className='text-3xl'>
              {estimated && '≈'}
              {num(occupancy)}
            </strong>{' '}
            <span className='text-muted-foreground'>
              {cap > 0 ? `/ ${num(cap)} Token` : `Token · ${text('窗口上限未知', 'unknown limit')}`}
            </span>
            {estimated && <p className='mt-1 text-xs'>{t('roundInsights.context.noUsage')}</p>}
            {cap <= 0 && (
              <p className='mt-1 text-xs'>
                {text('本轮已观测输入峰值', 'Observed peak input')} {num(inputPeak)} Token
              </p>
            )}
            <p className='text-muted-foreground mt-1 text-xs'>
              {s.source === 'inconsistent'
                ? text(
                    '实际输入已超过参考上限，仅展示输入构成。请在模型管理核对上限。',
                    'Input exceeds the reference limit. Showing composition only. Check Models.'
                  )
                : s.source === 'ambiguous'
                  ? text(
                      '匹配到多个模型上限，仅展示输入构成。请核对渠道映射。',
                      'Ambiguous limits. Showing composition only. Check channel mappings.'
                    )
                  : ratio == null
                    ? cap <= 0
                      ? text(
                          '未提供窗口上限，仅展示已用构成。可在模型管理中补充上限。',
                          'No context limit. Showing input composition only. Configure the limit in Models.'
                        )
                      : text('输入用量未知，可查看内容体积。', 'Input usage unknown. View content size instead.')
                    : `${estimated ? '≈' : ''}${percent(ratio)} · ${t('roundInsights.context.remaining')} ${estimated ? '≈' : ''}${num(remaining)} Token`}
              {ratio != null && ratio > 1 && text(' · 超过参考上限，请核对模型配置', ' · Above reference limit, check configuration')}
              {s.source === 'magpie_catalog'
                ? ` · ${sources[s.source]}`
                : sources[s.source] &&
                  ` · ${sources[s.source]}${text('（当前参考值，非历史快照）', ' (current reference, not a historical snapshot)')}`}
            </p>
          </div>
          <div>
            <p className='text-muted-foreground text-xs'>{text('提示词缓存', 'Prompt cache')}</p>
            <strong className='text-3xl'>{percent(ratioOf(cache, used))}</strong>{' '}
            <span className='text-muted-foreground'>{text('命中', 'hit')}</span>
            <div className='bg-muted my-1.5 h-1.5 overflow-hidden rounded-full'>
              <div className='h-full rounded-full bg-violet-500' style={{ width: `${Math.min(1, ratioOf(cache, used) ?? 0) * 100}%` }} />
            </div>
            <p className='text-muted-foreground text-xs'>
              {text('已缓存', 'Cached')} {num(cache)} · {text('非缓存', 'Uncached')}{' '}
              {num(cache != null && used != null && used >= cache ? used - cache : null)} · {text('输出', 'Output')}{' '}
              {num(r.call?.outputTokens)}
            </p>
          </div>
        </div>
        <ContextWindowChart
          row={r}
          ratio={ratio}
          remaining={remaining}
          bytes={bytes}
          detailed={detailed}
          filter={filter}
          setBytes={setBytes}
          toggleDetails={() => setShowDetails(!showDetails)}
          focus={focus}
          inspect={inspect}
        >
          <div role='status' className='text-muted-foreground flex flex-wrap items-center gap-3 rounded-xl border border-dashed p-6'>
            {stateText(s.state)}
            {onRetryStep && ['error', 'deferred'].includes(s.state ?? '') && (
              <Button size='sm' variant='outline' onClick={() => onRetryStep(ix)}>
                {s.state === 'error' ? text('重新解析', 'Retry') : text('加载本步', 'Load step')}
              </Button>
            )}
          </div>
        </ContextWindowChart>
        {r.complete && unknown.length > 0 && (
          <div className='text-muted-foreground rounded-lg border px-3 py-2 text-xs'>
            {text(
              '不透明内容（如加密或思考块）和尚无可靠解析规则的未识别结构无法估算 Token，不推测独立用量；点开可查看原始内容。',
              'Opaque blocks (such as encrypted or thinking content) and unrecognized structures cannot be token-estimated, so their individual use is unknown. Open a block to view its raw content.'
            )}
            <div className='mt-1 flex flex-wrap gap-2'>
              {['opaque', 'other'].map((k) => {
                const found = unknown.filter((x) => x.b.kind === k);
                return found.length ? (
                  <button key={k} className='text-primary cursor-pointer underline' onClick={() => focus(k)}>
                    {name(k)} · {found.length} · {byteSize(r.groups.get(k))}
                  </button>
                ) : null;
              })}
            </div>
          </div>
        )}
        <div className='flex flex-wrap items-center justify-between gap-2 border-t pt-3'>
          <b>
            {text('内容目录', 'Contents')} · {shown.length}
          </b>
          <Switch
            value={scope}
            set={(v) => {
              setScope(v);
              setPage(0);
              setFilter('');
            }}
            options={[
              ['step', text('本步', 'Step')],
              ['round', text('整轮', 'Round')],
            ]}
          />
          <Input
            className='h-8 w-48 text-xs'
            value={query}
            placeholder={text('查找名称或路径', 'Search name or path')}
            onChange={(e) => {
              setQuery(e.target.value);
              setPage(0);
            }}
          />
          <select
            className={field}
            aria-label={text('来源', 'Source')}
            value={filter}
            onChange={(e) => {
              setFilter(e.target.value);
              setPage(0);
            }}
          >
            <option value=''>{text('全部来源', 'All sources')}</option>
            {contextGroups
              .filter((k) => categories.has(k))
              .map((k) => (
                <option key={`group:${k}`} value={`group:${k}`}>
                  {t('roundInsights.context.groupFilter', { name: name(k) })}
                </option>
              ))}
            {choices.map((k) => (
              <option key={k} value={k}>
                {name(k.replace(/^detail:/, 'user_attachment:'))}
              </option>
            ))}
          </select>
          <select
            className={field}
            aria-label={text('排序', 'Sort')}
            value={order}
            onChange={(e) => {
              setOrder(e.target.value);
              setPage(0);
            }}
          >
            {[
              ['seq', text('原顺序', 'Original order')],
              ['total', text('累计贡献 ↓', 'Contribution ↓')],
              ['time', text('工具耗时 ↓', 'Wall time ↓')],
              ['bytes', text('体积 ↓', 'Bytes ↓')],
              ['count', text('携带次数 ↓', 'Occurrences ↓')],
            ].map(([v, t]) => (
              <option key={v} value={v}>
                {t}
              </option>
            ))}
          </select>
        </div>
        <div className='max-h-72 overflow-auto text-xs'>
          <table className='w-full text-right whitespace-nowrap'>
            <thead className='bg-card text-muted-foreground sticky top-0'>
              <tr>
                {[
                  text('名称 / 来源', 'Name / Source'),
                  t('roundInsights.context.rawColumn'),
                  t('roundInsights.context.contribution'),
                  text('累计贡献', 'Total est.'),
                  text('用量覆盖 / 携带', 'Measured / Seen'),
                  text('字节', 'Bytes'),
                  text('耗时', 'Duration'),
                ].map((n, i) => (
                  <th className={'px-2 py-2 font-normal ' + (!i ? 'text-left' : '')} key={n}>
                    {n}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {shown.slice(current * 30, current * 30 + 30).map(({ b, share, raw, group, pos }) => (
                <tr
                  key={pos}
                  onClick={() => inspect(b)}
                  ref={!global && pos + 1 === evidencePosition ? evidence : undefined}
                  data-attribution-target={!global && pos + 1 === evidencePosition ? 'true' : undefined}
                  className='hover:bg-muted data-[attribution-target=true]:bg-primary/10 data-[attribution-target=true]:ring-primary cursor-pointer border-t data-[attribution-target=true]:ring-1 data-[attribution-target=true]:ring-inset'
                >
                  <td className='px-2 text-left'>
                    <Button variant='ghost' className='max-w-80 justify-start gap-2 px-0 text-xs' title={b.name || b.file}>
                      {dot(detailed ? detailKind(b) : (group ?? b.kind))}
                      <span className='truncate'>{b.name || b.file || name(detailKind(b))}</span>
                      {(b.name || b.file) && (b.name || b.file) !== name(detailKind(b)) && (
                        <span className='text-muted-foreground'>{name(detailKind(b))}</span>
                      )}
                      <span className='text-muted-foreground'>›</span>
                    </Button>
                  </td>
                  <td className='px-2'>{num(raw)}</td>
                  <td className='px-2'>{num(share)}</td>
                  <td className='px-2'>{num(totals.get(b.id))}</td>
                  <td className='px-2'>
                    {observed.get(b.id) ?? 0} / {b.steps.length}
                  </td>
                  <td className='px-2'>{num(b.bytes)}</td>
                  <td className='px-2'>{formatDurationMs(b.wallMs)}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {!shown.length && (
            <p className='p-4 text-center'>{!global && !r.complete ? stateText(s.state) : text('无匹配内容', 'No matching content')}</p>
          )}
        </div>
        <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-2 text-xs'>
          <span>
            {text(
              '累计仅统计有用量且内容可解析的步骤，不重复累加缓存。',
              'Cumulative estimates include measured, parsed steps only. Cache is not added twice.'
            )}
            {!data.canInspect && text(' 当前仅可看目录。', ' Metadata only.')}
          </span>
          {maxPage > 0 && (
            <div>
              <Button variant='ghost' size='sm' disabled={!current} onClick={() => setPage(current - 1)}>
                ‹
              </Button>
              {current + 1} / {maxPage + 1}
              <Button variant='ghost' size='sm' disabled={current === maxPage} onClick={() => setPage(current + 1)}>
                ›
              </Button>
            </div>
          )}
        </div>
      </Card>
      {media.length > 0 && (
        <AttachmentCard media={media} step={ix} count={localMedia.length} available={r.complete} onSelect={select} inspect={inspect} />
      )}
      <Card className='gap-3 p-5'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <b>{text('上下文时间线', 'Context timeline')}</b>
          <Switch
            value={delta}
            set={setDelta}
            options={[
              ['all', text('全量', 'Full')],
              ['add', text('增量', 'Added')],
            ]}
          />
        </div>
        <small className='text-muted-foreground'>
          {text('本轮输入峰值', 'Peak input')} {num(inputPeak)} Token ·{' '}
          {(bytes || delta === 'add' || inputPeak !== peak) &&
            `${text('图中峰值', 'Chart peak')} ${bytes ? byteSize(peak) : (peak == null ? '—' : '≈' + num(peak)) + ' Token'} · `}
          {t('roundInsights.context.trendHint')}
        </small>
        <div ref={chartRef} className='overflow-x-auto'>
          <div className='flex h-40 items-stretch gap-0.5 border-b' style={{ minWidth: trend.length * 6 }}>
            {trend.map(({ bands, sum, partial, estimated: inferred }, i) => (
              <Button
                type='button'
                variant='ghost'
                key={i}
                aria-pressed={i === ix}
                onClick={() => select(i)}
                title={`#${i + 1} · ${bytes ? byteSize(sum) : (inferred && sum != null ? '≈' : '') + num(sum) + ' Token'}${!rows[i].complete ? ' · ' + stateText(rows[i].step.state) : partial ? ' · ' + t('roundInsights.context.trendPartial') : ''}`}
                aria-label={`#${i + 1}`}
                className='aria-pressed:ring-primary hover:bg-muted h-full min-w-1 flex-1 flex-col-reverse items-stretch justify-start gap-0 rounded-none p-0 aria-pressed:ring-1 aria-pressed:ring-inset'
              >
                {sum == null && <span className='bg-muted-foreground h-1 w-full' />}
                {sum != null &&
                  peak != null &&
                  peak > 0 &&
                  [...bands].map(([k, v]) => (
                    <span key={k} data-kind={k} style={{ height: `${(100 * v) / peak}%`, background: color(k) }} />
                  ))}
              </Button>
            ))}
          </div>
        </div>
        <div className='flex flex-wrap items-center justify-between gap-3'>
          {nav}
          <span>
            {text('输入', 'Input')} {num(used)} {before != null && used != null && `(${used >= before ? '+' : ''}${num(used - before)})`} ·{' '}
            {text('耗时', 'Duration')} {formatDurationMs(r.call?.durationMs)}
          </span>
          <Button size='sm' variant='ghost' onClick={() => onTab('requests')}>
            {text('请求明细', 'Requests')} →
          </Button>
        </div>
      </Card>
      <div className='grid gap-4 xl:grid-cols-2'>
        <Card className='min-w-0 gap-3 p-5'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <b>{text('上下文事件', 'Context events')}</b>
            <select className={field} aria-label={text('事件类型', 'Event type')} value={event} onChange={(e) => setEvent(e.target.value)}>
              <option value='all'>
                {text('全部', 'All')} ({events.length})
              </option>
              {Object.entries(eventNames).map(([k, v]) => (
                <option value={k} key={k}>
                  {v} ({events.filter((e) => e.kind === k).length})
                </option>
              ))}
            </select>
          </div>
          <div className='max-h-72 divide-y overflow-auto'>
            {visibleEvents.map(({ i, kind, label, block }, j) => (
              <button
                className='hover:bg-muted flex w-full cursor-pointer items-center gap-2 py-2 text-left text-xs'
                key={j}
                onClick={() => {
                  select(i);
                  if (block) inspect(block, i);
                  else if (i) onInspect({ step: i, view: 'diff', baseline: i - 1 });
                }}
              >
                <span className='text-muted-foreground'>#{i + 1}</span>
                <b className='shrink-0'>{eventNames[kind] ?? kind}</b>
                <span className='flex-1 truncate' title={label}>
                  {label}
                </span>
                <span>›</span>
              </button>
            ))}
            {!visibleEvents.length && (
              <p className='text-muted-foreground text-xs'>{text('未观察到匹配事件', 'No matching events observed')}</p>
            )}
          </div>
          <small className='text-muted-foreground'>
            {text(
              '移出不等于压缩或遗忘。点击变化事件对照前后请求。',
              'Removal does not prove compression or forgetting. Compare adjacent requests to investigate.'
            )}
          </small>
        </Card>
        <Card className='min-w-0 gap-3 p-5'>
          <b>
            {text('文件活动', 'File activity')} · {new Set(files.map((f) => f.file)).size} {text('个文件', 'files')} / {files.length}{' '}
            {text('条记录', 'records')}
          </b>
          <div className='max-h-72 divide-y overflow-auto'>
            {files.map((b) => (
              <button
                className='hover:bg-muted flex w-full cursor-pointer items-center gap-2 py-2 text-left text-xs'
                key={b.id}
                onClick={() => inspect(b, b.steps[0])}
              >
                <span>#{(b.steps[0] ?? 0) + 1}</span>
                <b>{b.action || b.name}</b>
                <span className='flex-1 truncate' title={b.file}>
                  {b.file}
                </span>
                <span>›</span>
              </button>
            ))}
            {!files.length && (
              <p className='text-muted-foreground text-xs'>{text('没有可核实的文件活动', 'No verifiable file activity')}</p>
            )}
          </div>
        </Card>
      </div>
    </div>
  );
}
