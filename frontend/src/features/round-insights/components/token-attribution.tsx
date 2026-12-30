// 职责: 按会话或单轮展示可归因输入、首次与重复贡献、费用分摊、资源排行、逐轮排行及可定位建议（规则发现与 AI 分析）。
// 关联文件:
//   frontend/src/features/round-insights/data/token-attribution.ts
//   frontend/src/features/round-insights/components/token-attribution-model.ts
//   frontend/src/features/round-insights/components/ai-advice.tsx
//   frontend/src/features/round-insights/components/round-ranking.tsx
//   frontend/src/features/round-insights/hooks/use-format-cost.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 注意事项:
//   仅渲染受权限限制的汇总；定位由父页面按轮次和 1 起始的步骤操作，不请求正文。
//   只有旧接口未返回事实才按行汇总；服务端明确给出的空发现不触发回退。
import { useMemo, useState } from 'react';
import type { TFunction } from 'i18next';
import { ArrowUpRight, ChartNoAxesColumn, ChevronDown, ChevronLeft, ChevronRight, Info, Lightbulb, Search } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Input } from '@/components/ui/input';
import type { AdviceScope } from '../data/ai-advice';
import { coverageNotes, unsuccessfulScope } from '../data/attribution-scope';
import type { TokenAttribution, TokenAttributionRow } from '../data/token-attribution';
import { useFormatCost } from '../hooks/use-format-cost';
import { AIAnalysis, RuleFindings } from './ai-advice';
import { color, kindName, num, percent } from './context-window-chart';
import { RoundRanking } from './round-ranking';
import {
  attributionFindings,
  dimensions,
  inputComposition,
  mcpStatus,
  metricBase,
  metrics,
  metricValue,
  rankSources,
  toolSource,
  type Dimension,
  type Finding,
  type Metric,
} from './token-attribution-model';

type Props = {
  data: TokenAttribution;
  mode: 'session' | 'tokens' | 'resources' | 'overview';
  onLocate: (row: TokenAttributionRow) => void;
  /** Where the AI analysis comes from. Without it the AI card is not shown. */
  advice?: AdviceScope;
};

type Locate = Props['onLocate'];
type Cost = ReturnType<typeof useFormatCost>;
const prefix = 'roundInsights.attribution';
const pageSize = 7;
const isResource = (group: Dimension) => group !== 'category' && group !== 'detail';
const estimate = (n: number | null) => (n == null ? '—' : `≈ ${num(n)}`);
const amount = (metric: Metric, value: number | null, cost: Cost) =>
  value == null ? '—' : metric === 'cost' ? `≈ ${cost(value)}` : estimate(value);

function sourceName(t: TFunction, row: TokenAttributionRow) {
  if (row.dimension === 'category' || row.dimension === 'detail') return kindName(t, row.kind);
  if (row.dimension === 'mcp' && !row.name) return t(`${prefix}.unknownMcp`);
  return row.name || t(`${prefix}.${row.dimension === 'skill' ? 'unknownSkill' : 'unknown'}`);
}

function MCPStatus({ data, onTools }: { data: TokenAttribution; onTools: () => void }) {
  const { t } = useTranslation();
  const info = mcpStatus(data);
  return (
    <div
      data-mcp-state={info.state}
      className='bg-muted/40 flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2.5'
    >
      <div className='min-w-0 flex-[1_1_22rem]'>
        <p className='font-medium'>{t(`${prefix}.mcp.${info.state}`, { services: num(info.services), calls: num(info.calls) })}</p>
        <p className='text-muted-foreground mt-1 text-xs leading-relaxed'>
          {t(`${prefix}.mcp.scope`, { processed: num(data.processed), tools: num(info.tools), used: num(info.used) })}{' '}
          {info.state === 'none' && t(`${prefix}.mcp.note`)}
        </p>
      </div>
      <Button type='button' variant='outline' size='sm' onClick={onTools} data-mcp-tools=''>
        {t(`${prefix}.mcp.viewTools`)} <ArrowUpRight />
      </Button>
    </div>
  );
}

function LocateButton({ row, onLocate }: { row: TokenAttributionRow; onLocate: Locate }) {
  const { t } = useTranslation();
  if (!row.roundID || !(row.step > 0)) return null;
  return (
    <Button
      type='button'
      size='sm'
      variant='link'
      data-attribution-locate=''
      className='h-auto max-w-full px-0 py-1 text-xs whitespace-normal'
      onClick={() => onLocate(row)}
    >
      {t(`${prefix}.locate`, { step: row.step })}
      <ArrowUpRight className='size-3.5' />
    </Button>
  );
}

function InputComposition({ data, onLocate }: Pick<Props, 'data' | 'onLocate'>) {
  const { t } = useTranslation();
  const parts = useMemo(() => inputComposition(data), [data]);
  if (!parts.length) return null;
  const main = parts[0].row;
  const palette = parts.map(({ row }) => (row ? color(row.kind) : '#94a3b8'));
  return (
    <section className='bg-muted/30 space-y-2 rounded-lg border p-3' data-testid='input-composition' data-attribution-summary=''>
      <div className='flex flex-wrap items-center justify-between gap-x-3 gap-y-1'>
        <h4 className='font-medium'>{t(`${prefix}.composition.title`, { total: num(data.coveredInput) })}</h4>
        {main && (
          <span className='text-muted-foreground flex flex-wrap items-center gap-1 text-xs'>
            {sourceName(t, main)} · <LocateButton row={main} onLocate={onLocate} />
          </span>
        )}
      </div>
      <div aria-hidden='true' className='flex h-3 overflow-hidden rounded-full' data-composition-bar=''>
        {parts.map(({ tokens }, i) => (
          <span key={i} style={{ background: palette[i], width: `${(tokens / data.coveredInput) * 100}%` }} />
        ))}
      </div>
      <ul className='flex flex-wrap gap-x-5 gap-y-1.5 text-xs'>
        {parts.map(({ row, tokens, basisPoints }, i) => (
          <li key={i} className='flex flex-wrap items-center gap-1.5' data-composition-part={row?.kind ?? 'remainder'}>
            <span aria-hidden='true' className='size-2.5 rounded-sm' style={{ background: palette[i] }} />
            <span>{row ? sourceName(t, row) : t(`${prefix}.composition.other`)}</span>
            <span className='text-muted-foreground'>{num(tokens)}</span>
            <span className='font-medium' data-composition-percent=''>
              {(basisPoints / 100).toFixed(2)}%
            </span>
          </li>
        ))}
      </ul>
      <p className='text-muted-foreground text-xs'>{t(`${prefix}.composition.note`)}</p>
    </section>
  );
}

function Findings({
  findings,
  data,
  onLocate,
  mode,
  advice,
}: Pick<Props, 'data' | 'onLocate' | 'mode' | 'advice'> & { findings: Finding[] }) {
  const { t } = useTranslation();
  const overview = mode === 'overview';
  const facts = data.facts?.findings;
  const ai = advice && (overview || mode === 'session') ? <AIAnalysis scope={advice} enabled={data.processed === data.total} onLocate={onLocate} /> : null;
  const list = facts ? (
    <RuleFindings findings={facts} onLocate={onLocate} />
  ) : (
    <ul className='divide-y text-sm leading-relaxed' data-attribution-findings='' aria-label={t('roundInsights.advice.rules.title')}>
      {findings.map(({ type, row, value, items }) => (
        <li key={type} className='flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-2' data-finding={type}>
          <span className='min-w-0 flex-[1_1_22rem] [overflow-wrap:anywhere]'>
            {t(`${prefix}.tip.${type === 'unused' ? 'definitions' : type}`, {
              name: sourceName(t, row),
              items,
              group: t(`${prefix}.group.${row.dimension}`),
              value: num(value),
              requests: num(row.occurrences),
            })}
          </span>
          <LocateButton row={row} onLocate={onLocate} />
        </li>
      ))}
    </ul>
  );
  if (overview)
    return (
      <div className='space-y-3' data-testid='advice-section'>
        {ai}
        {facts || findings.length ? list : <p className='text-sm'>{t(`${prefix}.tip.none`)}</p>}
      </div>
    );
  if (mode === 'session')
    return (
      <div className='space-y-3' data-testid='advice-section'>
        {ai}
        {(facts || findings.length > 0) && list}
      </div>
    );
  if (!facts?.length && !findings.length) return null;
  return (
    <Collapsible className='border-t pt-2'>
      <CollapsibleTrigger asChild>
        <Button type='button' variant='ghost' size='sm' data-attribution-suggestions='' className='group w-full justify-start px-1'>
          <Lightbulb className='text-amber-600 dark:text-amber-400' />
          {t(`${prefix}.more`)}
          <ChevronDown className='ml-auto size-4 group-data-[state=open]:rotate-180' />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent>{list}</CollapsibleContent>
    </Collapsible>
  );
}

function Figures({ values }: { values: [string, string][] }) {
  const { t } = useTranslation();
  return (
    <dl className='grid grid-cols-[repeat(auto-fit,minmax(min(8.75rem,100%),1fr))] gap-x-3 gap-y-2 tabular-nums'>
      {values.map(([key, value]) => (
        <div key={key} className='min-w-0'>
          <dt className='text-muted-foreground text-xs'>{t(`${prefix}.${key}`)}</dt>
          <dd className='text-foreground mt-0.5 text-sm font-medium [overflow-wrap:anywhere]'>{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Basis({ data, cost }: { data: TokenAttribution; cost: Cost }) {
  const { t } = useTranslation();
  return (
    <Collapsible>
      <CollapsibleTrigger asChild>
        <Button
          type='button'
          size='sm'
          variant='ghost'
          className='text-muted-foreground group h-auto px-1 py-1 text-xs'
          data-attribution-basis=''
        >
          <Info className='size-3.5' />
          {t(`${prefix}.basis`)}
          <ChevronDown className='size-3 group-data-[state=open]:rotate-180' />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent className='text-muted-foreground bg-muted/40 mt-2 space-y-2 rounded-lg p-3 text-xs leading-relaxed'>
        <Figures
          values={[
            ['actual', num(data.measured ? data.input : null)],
            ['cached', num(data.measured ? data.cached : null)],
            ['output', num(data.measured ? data.output : null)],
            ['totalCost', data.costed && data.totalCost != null ? cost(data.totalCost) : '—'],
            ['raw', estimate(data.covered ? data.raw : null)],
            ['calibrated', estimate(metricBase(data, 'total'))],
          ]}
        />
        <p>
          {t(`${prefix}.sample`, { rounds: num(data.rounds), processed: num(data.processed), total: num(data.total) })} ·{' '}
          {t(`${prefix}.records`, { measured: num(data.measured), costed: num(data.costed), total: num(data.total) })}
        </p>
        <p>
          {t(`${prefix}.basisText`)} {t(`${prefix}.overlap`)}
        </p>
        <p>{t(`${prefix}.firstNote`)}</p>
        <p>
          {t(`${prefix}.costNote`)} {t(`${prefix}.gaps`)}
        </p>
        <p>
          {t('roundInsights.context.mapping')} {t(`${prefix}.unusedHint`)}
        </p>
      </CollapsibleContent>
    </Collapsible>
  );
}

function RowEvidence({ row, unused, cost, onLocate }: { row: TokenAttributionRow; unused: boolean; cost: Cost; onLocate: Locate }) {
  const { t } = useTranslation();
  const known = metricValue(row, 'total') != null;
  const fields: [string, string][] = [
    ['raw', estimate(known ? row.raw : null)],
    ['calibrated', estimate(metricValue(row, 'total'))],
    ['metric.first', estimate(metricValue(row, 'first'))],
    ['metric.repeated', estimate(metricValue(row, 'repeated'))],
    ['metric.cost', amount('cost', row.cost, cost)],
    ['occurrences', num(row.occurrences)],
  ];
  if (isResource(row.dimension)) {
    if (row.dimension !== 'file') {
      if (row.dimension !== 'skill' && row.kind !== 'mcp_deferred') fields.push(['defCount', num(row.tools)]);
      const field = row.dimension === 'skill' ? 'catalog' : row.kind === 'mcp_deferred' ? 'deferred' : 'definition';
      fields.push([field, estimate(known ? row.definitions : null)]);
    }
    fields.push(
      [row.dimension === 'skill' ? 'skillLoads' : 'calls', num(row.calls)],
      ['arguments', estimate(known ? row.arguments : null)],
      [row.dimension === 'skill' ? 'skillContent' : 'results', estimate(known ? row.results : null)]
    );
  }
  return (
    <div className='bg-muted/40 space-y-2 rounded-lg px-3 py-3 text-xs' data-attribution-evidence=''>
      <Figures values={fields} />
      {!known && <p className='text-muted-foreground'>{t(`${prefix}.noRowUsage`)}</p>}
      {row.cost == null && <p className='text-muted-foreground'>{t(`${prefix}.noRowCost`)}</p>}
      {unused && (
        <p className='text-amber-800 dark:text-amber-300'>
          {t(`${prefix}.tip.unused`, { name: sourceName(t, row), value: num(row.definitions) })}
        </p>
      )}
      <LocateButton row={row} onLocate={onLocate} />
    </div>
  );
}

function Rankings({
  data,
  group,
  metric,
  onLocate,
  cost,
}: Pick<Props, 'data' | 'onLocate'> & {
  group: Dimension;
  metric: Metric;
  cost: Cost;
}) {
  const { t } = useTranslation();
  const [query, setQuery] = useState('');
  const [unusedOnly, setUnusedOnly] = useState(false);
  const [page, setPage] = useState(0);
  const rows = useMemo(() => rankSources(data, group, metric), [data, group, metric]);
  const resource = isResource(group);
  const denominator = metricBase(data, metric);
  const hasUnused = rows.some((item) => item.unused);
  const needle = query.toLowerCase().trim();
  const matches = rows.filter(
    ({ row, unused }) => (!unusedOnly || !hasUnused || unused) && (!needle || sourceName(t, row).toLowerCase().includes(needle))
  );
  const last = Math.max(0, Math.ceil(matches.length / pageSize) - 1);
  const current = Math.min(page, last);
  const start = current * pageSize;
  const empty = group === 'file' && !data.canInspect ? 'restricted' : denominator == null ? 'noCost' : 'noGroup';
  if (group === 'mcp' && !rows.length && denominator != null) return null;
  if (!rows.length)
    return (
      <p role='status' className='text-muted-foreground rounded-lg border border-dashed p-4 text-sm'>
        {t(`${prefix}.${empty}`)}
      </p>
    );
  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-center gap-2 text-xs'>
        <span className='text-muted-foreground mr-auto min-w-0 [overflow-wrap:anywhere]'>
          {t(`${prefix}.denominator`, {
            metric: t(`${prefix}.metric.${metric}`),
            value: metric === 'cost' ? cost(denominator) : t(`${prefix}.tokens`, { value: num(denominator) }),
          })}
        </span>
        {resource && (
          <div className='relative max-w-full'>
            <Search className='text-muted-foreground pointer-events-none absolute top-2 left-2 size-3.5' />
            <Input
              type='search'
              value={query}
              className='h-8 w-48 max-w-full pl-7 text-xs md:text-xs'
              data-attribution-search=''
              placeholder={t(`${prefix}.find`)}
              aria-label={t(`${prefix}.find`)}
              onChange={(e) => {
                setQuery(e.target.value);
                setPage(0);
              }}
            />
          </div>
        )}
        {hasUnused && (
          <Button
            type='button'
            variant={unusedOnly ? 'secondary' : 'outline'}
            size='sm'
            className='text-xs'
            aria-pressed={unusedOnly}
            data-attribution-unused=''
            onClick={() => {
              setUnusedOnly(!unusedOnly);
              setPage(0);
            }}
          >
            {t(`${prefix}.onlyUnused`)}
          </Button>
        )}
      </div>
      <div className='divide-y' data-attribution-ranking=''>
        {matches.slice(start, start + pageSize).map(({ row, value, share, unused }) => {
          const name = sourceName(t, row);
          const source = toolSource(row);
          const label = t(`${prefix}.metric.${metric}`);
          const hue = color(resource ? 'tool_result' : row.kind);
          return (
            <Collapsible key={JSON.stringify([row.kind, row.name])} className='py-1' data-attribution-row='' data-kind={row.kind}>
              <CollapsibleTrigger asChild>
                <Button
                  type='button'
                  variant='ghost'
                  data-attribution-expand=''
                  className='group grid h-auto w-full min-w-0 grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-1.5 px-1.5 py-2 text-left whitespace-normal @2xl:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)_minmax(10rem,0.85fr)_auto]'
                >
                  <span className='flex min-w-0 items-center gap-2'>
                    <span className='size-2 shrink-0 rounded-full' aria-hidden style={{ background: hue }} />
                    <span className='min-w-0 [overflow-wrap:anywhere]'>
                      {source?.tool || name}
                      {source && (
                        <Badge
                          variant='secondary'
                          className='ml-1.5 max-w-full [overflow-wrap:anywhere] whitespace-normal'
                          data-tool-source={source.label}
                        >
                          {t(`${prefix}.origin.${source.label}`)}
                          {source.server && ` · ${source.server}`}
                        </Badge>
                      )}
                      {unused && (
                        <Badge
                          variant='outline'
                          className='ml-1.5 max-w-full border-amber-500/50 text-xs whitespace-normal text-amber-800 dark:text-amber-300'
                        >
                          {t(`${prefix}.unused`)}
                        </Badge>
                      )}
                      <span className='text-muted-foreground mt-0.5 block text-xs font-normal'>
                        {t(`${prefix}.${group === 'skill' ? 'skillSummary' : resource ? 'callSummary' : 'observed'}`, {
                          calls: num(row.calls),
                          occurrences: num(row.occurrences),
                        })}
                      </span>
                    </span>
                  </span>
                  <span className='col-span-2 row-start-3 flex min-w-0 items-center gap-2 @2xl:col-span-1 @2xl:row-start-auto'>
                    <span className='bg-muted h-1.5 flex-1 overflow-hidden rounded-full' aria-hidden>
                      {share != null && (
                        <span className='block h-full rounded-full' style={{ width: `${Math.min(1, share) * 100}%`, background: hue }} />
                      )}
                    </span>
                    <span
                      className='text-muted-foreground min-w-[4.25rem] text-right text-xs'
                      title={t(`${prefix}.share`, { metric: label })}
                    >
                      {share == null ? '—' : percent(share)}
                    </span>
                  </span>
                  <span className='col-span-2 row-start-2 min-w-0 text-sm font-semibold [overflow-wrap:anywhere] @2xl:col-span-1 @2xl:row-start-auto @2xl:text-right'>
                    <span className='sr-only'>{label} </span>
                    {amount(metric, value, cost)}
                    {metric !== 'cost' && value != null && (
                      <span className='text-muted-foreground text-xs font-normal'> {t(`${prefix}.unit`)}</span>
                    )}
                  </span>
                  <ChevronDown className='text-muted-foreground col-start-2 row-start-1 size-4 transition-transform group-data-[state=open]:rotate-180 @2xl:col-auto @2xl:row-auto' />
                </Button>
              </CollapsibleTrigger>
              <CollapsibleContent>
                <RowEvidence row={row} unused={unused} cost={cost} onLocate={onLocate} />
              </CollapsibleContent>
            </Collapsible>
          );
        })}
        {!matches.length && (
          <div role='status' className='text-muted-foreground py-3 text-center text-sm'>
            {t(`${prefix}.noMatch`)}
          </div>
        )}
      </div>
      {last > 0 && (
        <div className='text-muted-foreground flex flex-wrap items-center justify-end gap-2 text-xs'>
          <span className='mr-auto'>{t(`${prefix}.matchCount`, { total: num(matches.length) })}</span>
          <Button
            type='button'
            variant='outline'
            size='icon-sm'
            aria-label={t('roundInsights.session.prev')}
            disabled={!current}
            onClick={() => setPage(current - 1)}
          >
            <ChevronLeft />
          </Button>
          <span aria-live='polite'>
            {current + 1} / {last + 1}
          </span>
          <Button
            type='button'
            variant='outline'
            size='icon-sm'
            aria-label={t('roundInsights.session.next')}
            disabled={current === last}
            onClick={() => setPage(current + 1)}
          >
            <ChevronRight />
          </Button>
        </div>
      )}
      <p className='text-muted-foreground text-xs leading-relaxed'>
        {t(`${prefix}.${metric === 'cost' ? 'costNote' : 'calibrationNote'}`)} {resource && t(`${prefix}.groupNote.${group}`)}{' '}
        {resource && t(`${prefix}.overlap`)}
      </p>
    </div>
  );
}

function CoverageNotes({ data }: { data: TokenAttribution }) {
  const { t } = useTranslation();
  const { missingUsage, missingPrice } = coverageNotes(data, data.processed === data.total);
  if (!missingUsage && !missingPrice) return null;
  return (
    <ul className='text-muted-foreground space-y-0.5 text-xs leading-relaxed' data-attribution-gaps=''>
      {missingUsage && (
        <li data-gap='usage'>
          {t(`${prefix}.gap.usage`, { measured: num(missingUsage.measured), total: num(missingUsage.total) })}
        </li>
      )}
      {missingPrice && <li data-gap='price'>{t(`${prefix}.gap.price`)}</li>}
    </ul>
  );
}

export function TokenAttributionPanel({ data, mode, onLocate, advice }: Props) {
  const { t } = useTranslation();
  const cost = useFormatCost();
  const [group, setGroup] = useState<Dimension>(mode === 'resources' ? 'tool' : 'detail');
  const [metric, setMetric] = useState<Metric>('total');
  const findings = useMemo(() => attributionFindings(data), [data]);
  const overview = mode === 'overview';
  const title = mode === 'resources' ? 'resources' : overview ? 'overview' : 'title';
  const partial = data.covered < data.processed;
  const pending = data.processed < data.total;
  const unsuccessful = unsuccessfulScope(data, mode);
  const showComposition = mode === 'session' || overview;
  const suggestions = (
    <Findings data={data} findings={findings.filter((f) => !showComposition || f.type !== 'main')} onLocate={onLocate} mode={mode} advice={advice} />
  );
  const content = (
    <section className='@container min-w-0 space-y-3 text-sm tabular-nums' data-testid='token-attribution' data-mode={mode}>
      <div className='flex flex-wrap items-center justify-between gap-x-4 gap-y-2'>
        <h3 className='flex items-center gap-2 font-semibold'>
          {overview ? (
            <Lightbulb className='size-4 text-amber-600 dark:text-amber-400' />
          ) : (
            <ChartNoAxesColumn className='text-primary size-4' />
          )}
          {t(`${prefix}.${title}`)}
        </h3>
        <div className='flex flex-wrap items-center gap-x-4 gap-y-1 text-xs'>
          {!overview && (
            <span>
              {t(`${prefix}.actual`)} <b>{num(data.measured ? data.input : null)}</b>
            </span>
          )}
          {!overview && (
            <span className='text-muted-foreground'>
              {t(`${prefix}.raw`)} {estimate(data.covered ? data.raw : null)}
            </span>
          )}
          <Badge variant='secondary' className='max-w-full whitespace-normal'>
            {t(`${prefix}.coverage`, { covered: num(data.covered), total: num(data.total) })}
          </Badge>
        </div>
      </div>
      {(partial || pending || data.truncated || (!data.canInspect && group !== 'file')) && (
        <p className='text-muted-foreground text-xs leading-relaxed' role='status'>
          {pending && t(`${prefix}.pending`)} {data.truncated && t(`${prefix}.truncated`)}{' '}
          {partial && data.covered > 0 && t(`${prefix}.partial`)} {!data.canInspect && group !== 'file' && t(`${prefix}.restricted`)}
        </p>
      )}
      <CoverageNotes data={data} />
      {showComposition && <InputComposition data={data} onLocate={onLocate} />}
      {!data.covered ? (
        !pending && (
          <p role='status' className='text-muted-foreground rounded-lg border border-dashed p-4 text-sm'>
            {unsuccessful
              ? t(`${prefix}.unsuccessful.${unsuccessful}`, {
                  total: num(data.total),
                  failed: num(data.failed),
                  canceled: num(data.canceled),
                })
              : t(`${prefix}.noCoverage`)}
          </p>
        )
      ) : (
        <>
          {(mode === 'session' || overview) && suggestions}
          {!overview && (
            <>
              <div className='grid grid-cols-2 gap-2 @2xl:grid-cols-4' role='group' aria-label={t(`${prefix}.measure`)}>
                {metrics.map((id) => {
                  const value = metricBase(data, id);
                  return (
                    <Button
                      type='button'
                      key={id}
                      data-attribution-metric={id}
                      aria-pressed={metric === id}
                      variant='ghost'
                      className='bg-muted/30 aria-pressed:border-primary/60 aria-pressed:bg-primary/5 h-auto min-w-0 flex-col items-start justify-between gap-1 border border-transparent px-3 py-2.5 text-left whitespace-normal'
                      onClick={() => setMetric(id)}
                    >
                      <span className='text-muted-foreground text-xs'>{t(`${prefix}.metric.${id}`)}</span>
                      <span className='w-full text-base font-semibold [overflow-wrap:anywhere] @3xl:text-lg'>
                        {id === 'cost' ? (value == null ? '—' : cost(value)) : id === 'total' ? num(value) : estimate(value)}
                      </span>
                    </Button>
                  );
                })}
              </div>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div role='group' aria-label={t(`${prefix}.groupBy`)} className='bg-muted flex max-w-full flex-wrap gap-1 rounded-lg p-1'>
                  {dimensions.map((id) => (
                    <Button
                      type='button'
                      size='sm'
                      variant='ghost'
                      key={id}
                      data-attribution-group={id}
                      aria-pressed={group === id}
                      className='text-muted-foreground aria-pressed:bg-background aria-pressed:text-foreground h-7 px-2.5 text-xs aria-pressed:shadow-sm'
                      onClick={() => setGroup(id)}
                    >
                      {t(`${prefix}.group.${id}`)}
                    </Button>
                  ))}
                </div>
                <span className='text-muted-foreground text-xs'>
                  {t(`${prefix}.priced`, { priced: num(data.priced), total: num(data.total) })}
                </span>
              </div>
              {group === 'mcp' && <MCPStatus data={data} onTools={() => setGroup('tool')} />}
              <Rankings key={`${group}:${metric}`} data={data} group={group} metric={metric} cost={cost} onLocate={onLocate} />
            </>
          )}
          {mode === 'session' && <RoundRanking facts={data.facts} onLocate={onLocate} />}
          {mode !== 'session' && !overview && suggestions}
          {overview && <p className='text-muted-foreground text-xs'>{t(`${prefix}.rule`)}</p>}
        </>
      )}
      <Basis data={data} cost={cost} />
    </section>
  );
  return mode === 'session' ? content : <Card className='min-w-0 p-4 sm:p-5'>{content}</Card>;
}
