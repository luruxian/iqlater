// 职责: 用横条、矩形或 400 格显示请求输入，按分类或顺序下钻，并解释计量依据。
// 关联文件:
//   frontend/src/features/round-insights/components/context-window.tsx
//   frontend/src/features/round-insights/components/context-window-layout.ts
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 注意事项: 图形面积使用校准贡献，图例和悬浮占比使用原始估算；窗口上限未知时不绘制剩余空间。
import { useEffect, useRef, useState, type ReactNode } from 'react';
import type { TFunction } from 'i18next';
import { ChartNoAxesGantt, ChevronDown, Grid3x3, PanelsTopLeft } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import type { ContextBlock } from '../data/context';
import { formatPercent, ratioOf } from '../data/format';
import {
  cells,
  cellCount,
  detailFilter,
  rects,
  showTileLabel,
  windowParts,
  type WindowRow,
  type WindowUnit,
} from './context-window-layout';

const colors: Record<string, string> = {
  system: '#6366f1',
  tool_definition: '#d89515',
  user: '#16a34a',
  inject: '#a855f7',
  skill: '#ea6219',
  assistant: '#3b82f6',
  tool_result: '#0dafa1',
  tool_call: '#0891b2',
  skill_catalog: '#f59e0b',
  mcp_definition: '#a16207',
  mcp_call: '#c14a87',
  mcp_result: '#0d9488',
  summary: '#e15671',
  image: '#0284c7',
  file: '#ca8a04',
  audio: '#d946ef',
  video: '#7c3aed',
  opaque: '#8495a5',
  other: '#596472',
  pending: '#99a6b6',
  tool_attachment: '#0e9584',
  inject_attachment: '#9333ea',
  assistant_attachment: '#2563eb',
  system_attachment: '#4f46e5',
  skill_attachment: '#c2410c',
};
export const color = (kind: string) => colors[kind.split(':', 1)[0]] ?? colors.other;
export function kindName(t: TFunction, key: string) {
  const [source, attachment] = key.split(':');
  const kind = t(`roundInsights.context.kind.${attachment ?? source}`, { defaultValue: t('roundInsights.context.kind.other') });
  return attachment ? t(`roundInsights.context.${source}`, { kind, defaultValue: kind }) : kind;
}
export const num = (v?: number | null) => (v == null || !Number.isFinite(v) ? '—' : Math.round(v).toLocaleString('en-US'));
export const byteSize = (v?: number | null) =>
  v == null ? '—' : v >= 1048576 ? `${(v / 1048576).toFixed(2)} MiB` : v >= 1024 ? `${(v / 1024).toFixed(1)} KiB` : `${num(v)} B`;
export const percent = (r: number | null) => (r !== null && r > 0 && r < 0.0001 ? '<0.01%' : formatPercent(r, 2));
export const dot = (kind: string) => <span className='inline-block size-2 shrink-0 rounded-[2px]' style={{ background: color(kind) }} />;
const hatch = 'repeating-linear-gradient(135deg,transparent 0,transparent 5px,var(--border) 5px,var(--border) 6px),var(--muted)';

export function Switch({ options, value, set }: { options: [string, string][]; value: string; set: (k: string) => void }) {
  return (
    <div className='bg-muted flex max-w-full flex-wrap gap-0.5 rounded-lg p-0.5'>
      {options.map(([v, label]) => (
        <Button
          type='button'
          variant='ghost'
          key={v}
          aria-pressed={v === value}
          className='text-muted-foreground aria-pressed:bg-background aria-pressed:text-foreground h-7 px-2 text-xs aria-pressed:shadow-sm'
          onClick={() => set(v)}
        >
          {label}
        </Button>
      ))}
    </div>
  );
}

function Basis({ row }: { row: WindowRow }) {
  const { t } = useTranslation();
  const { input, rawTotal, step } = row;
  const delta = input != null && rawTotal != null ? input - rawTotal : null;
  const factor = ratioOf(input, rawTotal);
  const metrics = [
    ['actual', num(input)],
    ['raw', num(rawTotal)],
    ['difference', `${delta != null && delta > 0 ? '+' : ''}${num(delta)}`],
    ['scale', factor == null ? '—' : `×${Number(factor.toPrecision(5))}`],
  ];
  return (
    <Collapsible className='text-muted-foreground text-xs'>
      <CollapsibleTrigger asChild>
        <Button variant='ghost' size='sm' className='group h-7 px-1 text-xs'>
          {t('roundInsights.context.basis')}
          <ChevronDown className='size-3 group-data-[state=open]:rotate-180' />
        </Button>
      </CollapsibleTrigger>
      <CollapsibleContent data-context-basis='' className='bg-muted/40 mt-1 space-y-2 rounded-md p-3 leading-relaxed'>
        <dl className='grid gap-2 sm:grid-cols-2 xl:grid-cols-4'>
          {metrics.map(([key, value]) => (
            <div key={key}>
              <dt>{t(`roundInsights.context.${key}`)}</dt>
              <dd className='text-foreground font-semibold'>
                {value}
                {key !== 'scale' && value !== '—' && ' Token'}
              </dd>
            </div>
          ))}
        </dl>
        <p>
          {t('roundInsights.context.calibration')}{' '}
          {step.outputLimit > 0 && t('roundInsights.context.outputLimit', { limit: num(step.outputLimit) })}
        </p>
        <p>{t('roundInsights.context.method')}</p>
        <p>{t('roundInsights.context.mapping')}</p>
      </CollapsibleContent>
    </Collapsible>
  );
}

interface Props {
  row: WindowRow;
  ratio: number | null;
  remaining: number | null;
  bytes: boolean;
  detailed: boolean;
  filter: string;
  setBytes: (v: boolean) => void;
  toggleDetails: () => void;
  focus: (key: string) => void;
  inspect: (b: ContextBlock) => void;
  children: ReactNode;
}

export function ContextWindowChart({
  row,
  ratio,
  remaining,
  bytes,
  detailed,
  filter,
  setBytes,
  toggleDetails,
  focus,
  inspect,
  children,
}: Props) {
  const { t } = useTranslation();
  const [mode, setMode] = useState('bar');
  const [zoom, setZoom] = useState(false);
  const [ordered, setOrdered] = useState(false);
  const surface = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ width: 0, height: 0 });
  const fraction = bytes || ratio == null || (zoom && ratio > 0) ? 1 : Math.min(1, ratio);
  const { units, legend } = windowParts(row, bytes, detailed, ordered);
  const total = bytes ? row.total : row.rawTotal;
  const drawable = !!total && (bytes || row.input !== 0);
  const estimated = !bytes && row.input == null;
  useEffect(() => {
    const el = surface.current;
    if (!el || mode !== 'rect') return;
    const observer = new ResizeObserver(([e]) => setSize({ width: e.contentRect.width, height: e.contentRect.height }));
    observer.observe(el);
    return () => observer.disconnect();
  }, [mode, drawable]);

  const name = (kind: string) => kindName(t, kind);
  const label = (u: WindowUnit) => (u.block ? `${(u.pos ?? 0) + 1} · ${u.block.name || name(u.kind)}` : name(u.kind));
  const amount = (n: number | null) => (n == null ? '—' : bytes ? byteSize(n) : `≈${num(n)} Token`);
  const share = (n: number | null) => percent(ratioOf(n, total));
  const free = t('roundInsights.context.remaining');
  const hint = (u: WindowUnit | null) =>
    u
      ? `${label(u)} · ${amount(u.raw)} · ${share(u.raw)} ${t(bytes ? 'roundInsights.context.byteShare' : 'roundInsights.context.tokenShare')}`
      : `${free} · ${estimated ? '≈' : ''}${num(remaining)} Token`;
  const keyOf = (u: WindowUnit) => (detailed ? detailFilter(u.kind) : `group:${u.kind}`);
  const click = (u: WindowUnit) => (u.block ? inspect(u.block) : focus(filter === keyOf(u) ? '' : keyOf(u)));
  const bar = mode === 'bar';
  return (
    <>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <Switch
            options={[
              ['tokens', t('roundInsights.context.tokens')],
              ['bytes', t('roundInsights.context.bytes')],
            ]}
            value={bytes ? 'bytes' : 'tokens'}
            set={(v) => setBytes(v === 'bytes')}
          />
          <div className='flex flex-wrap gap-0.5'>
            {(
              [
                ['bar', ChartNoAxesGantt],
                ['rect', PanelsTopLeft],
                ['grid', Grid3x3],
              ] as const
            ).map(([id, Icon]) => (
              <Button
                key={id}
                size='sm'
                variant={mode === id ? 'secondary' : 'ghost'}
                aria-pressed={mode === id}
                onClick={() => setMode(id)}
              >
                <Icon />
                {t(`roundInsights.context.${id}`)}
              </Button>
            ))}
          </div>
          <Switch
            value={ordered ? 'seq' : 'kind'}
            options={[
              ['kind', t('roundInsights.context.bySource')],
              ['seq', t('roundInsights.context.byOrder')],
            ]}
            set={(v) => setOrdered(v === 'seq')}
          />
          {!bytes && (
            <Button variant={detailed ? 'secondary' : 'outline'} size='sm' aria-pressed={detailed} onClick={toggleDetails}>
              {t('roundInsights.context.detailed')}
            </Button>
          )}
        </div>
        {!bytes && ratio != null && ratio > 0 && drawable && (
          <Switch
            value={zoom ? 'used' : 'all'}
            options={[
              ['all', t('roundInsights.context.window')],
              ['used', t('roundInsights.context.zoom')],
            ]}
            set={(v) => setZoom(v === 'used')}
          />
        )}
      </div>
      {!row.complete ? (
        children
      ) : !drawable ? (
        <p className='text-muted-foreground rounded-md border border-dashed p-3 text-xs'>
          {bytes ? byteSize(total) : t(row.input === 0 ? 'roundInsights.context.zero' : 'roundInsights.context.noSplit')}
        </p>
      ) : mode === 'grid' ? (
        <div
          data-context-chart='grid'
          className='grid grid-cols-[repeat(20,minmax(0,1fr))] gap-0.5 sm:grid-cols-[repeat(40,minmax(0,1fr))] sm:gap-1'
        >
          {cells(units, fraction).map((parts, i) => {
            const item = parts.find((p) => p.item)?.item;
            const tooltip = parts.map((p) => hint(p.item)).join('\n');
            const stops = parts.map((p) => `${p.item ? color(p.item.kind) : 'var(--border)'} ${p.from * 100}% ${p.to * 100}%`).join(',');
            return (
              <Button
                type='button'
                variant='ghost'
                key={i}
                title={tooltip}
                aria-label={tooltip}
                tabIndex={-1}
                data-kind={item?.kind}
                className='hover:ring-foreground h-3 min-w-0 rounded-xs p-0 hover:ring-1 sm:h-5'
                style={{ background: `linear-gradient(to right, ${stops})` }}
                onClick={() => item && click(item)}
              />
            );
          })}
        </div>
      ) : (
        <div ref={surface} data-context-chart={mode} className={`relative overflow-hidden rounded-lg ${bar ? 'h-8' : 'h-56'}`}>
          {rects(units, fraction, ordered || bar).map(({ item, x, y, width: w, height: h }, i) => {
            const c = item ? color(item.kind) : 'var(--border)';
            const tooltip = hint(item);
            return (
              <Button
                type='button'
                variant='ghost'
                key={i}
                title={tooltip}
                aria-label={tooltip}
                data-kind={item?.kind}
                tabIndex={item ? 0 : -1}
                onClick={() => item && click(item)}
                style={{
                  top: `${100 * y}%`,
                  left: `${100 * x}%`,
                  width: `${100 * w}%`,
                  height: `${100 * h}%`,
                  background: item ? (bar ? c : `color-mix(in srgb,${c} 14%,var(--card))`) : hatch,
                  boxShadow: !bar && w > 0.005 ? `inset 0 0 0 1px color-mix(in srgb,${c} 50%,transparent)` : undefined,
                }}
                className={`hover:ring-foreground absolute flex-col justify-start gap-0 overflow-hidden p-0 text-left text-xs hover:z-10 hover:ring-1 hover:ring-inset ${bar ? 'rounded-none' : 'rounded-md'}`}
              >
                {!bar && showTileLabel(w * size.width, h * size.height) && (
                  <>
                    <span className='mt-2 w-full truncate px-2 font-medium'>{item ? label(item) : free}</span>
                    <span className='text-muted-foreground w-full truncate px-2'>
                      {item ? amount(item.raw) : `${estimated ? '≈' : ''}${num(remaining)}`}
                    </span>
                  </>
                )}
              </Button>
            );
          })}
        </div>
      )}
      {row.complete && (
        <div className='min-w-0 space-y-2'>
          <div data-context-legend='' className='grid grid-cols-[repeat(auto-fill,minmax(min(100%,16rem),1fr))] gap-x-4 gap-y-1'>
            {legend.map((u) => (
              <Button
                key={u.kind}
                data-kind={u.kind}
                variant='ghost'
                aria-pressed={filter === keyOf(u)}
                className='aria-pressed:bg-muted h-auto min-w-0 justify-start gap-1.5 px-1 py-1.5 text-xs'
                onClick={() => click(u)}
              >
                {dot(u.kind)}
                <span className='text-left whitespace-normal'>{name(u.kind)}</span>
                <span className='ml-auto'>{amount(u.raw)}</span>
                <span className='text-muted-foreground min-w-14 text-right'>{share(u.raw)}</span>
              </Button>
            ))}
          </div>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {mode === 'grid' && drawable && t('roundInsights.context.gridHint', { cells: cellCount })}{' '}
            {bytes ? t('roundInsights.context.byteHint', { size: num(row.total) }) : t('roundInsights.context.legendHint')}{' '}
            {!bytes && row.unknown > 0 && t('roundInsights.context.partial', { total: row.unknown })}
          </p>
          {!bytes && <Basis row={row} />}
        </div>
      )}
    </>
  );
}
