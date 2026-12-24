// 职责: 按需查看当前步骤的内容、参数、请求快照和跨步骤差异。
// 关联文件:
//   frontend/src/features/round-insights/components/context-inspector-utils.ts
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/data/attribution.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 注意事项: 正文只保存在已打开的查看器中，不缓存到查询或 URL。禁止 Markdown 加载外链和 HTML。图片预览只通过 <img referrerPolicy=no-referrer> 加载，可能请求原文中的远程 URL。
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import Markdown from 'react-markdown';
import { useSelectedProjectId } from '@/stores/projectStore';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@/components/ui/sheet';
import { fetchContextContent, type ContextBlock, type ContextContent, type InspectorProps, type InspectTarget } from '../data/context';
import { formatDateTime, formatDurationMs, formatPercent, ratioOf } from '../data/format';
import { buildAllocations, compareContents, contribution, displayPages, imagePreviewSrc, prettyJson, type Allocations } from './context-inspector-utils';

function useLabel() {
  const { i18n } = useTranslation();
  const chinese = (i18n.resolvedLanguage || i18n.language).startsWith('zh');
  return (zh: string, en: string) => (chinese ? zh : en);
}
const kindTitles: Record<string, [string, string]> = {
  system: ['系统提示词', 'System prompt'],
  inject: ['注入内容', 'Injected content'],
  user: ['用户消息', 'User'],
  assistant: ['助手消息', 'Assistant messages'],
  tool_definition: ['工具定义', 'Tool definitions'],
  tool_call: ['工具调用', 'Tool call'],
  tool_result: ['工具结果', 'Tool output'],
  skill_catalog: ['技能目录', 'Skill catalog'],
  skill: ['技能注入', 'Skill'],
  mcp_definition: ['MCP 定义', 'MCP definitions'],
  mcp_call: ['MCP 调用', 'MCP call'],
  mcp_result: ['MCP 返回', 'MCP result'],
  summary: ['摘要', 'Summary'],
  image: ['图片附件', 'Image'],
  file: ['文件附件', 'File'],
  audio: ['音频附件', 'Audio'],
  video: ['视频附件', 'Video'],
  opaque: ['不透明内容', 'Opaque content'],
  other: ['未识别内容', 'Unrecognized content'],
};
function stepMessage(state: string | undefined, t: ReturnType<typeof useLabel>) {
  switch (state) {
    case 'loading':
      return t('正在加载本步的上下文目录。', 'Loading context for this step.');
    case 'deferred':
      return t('本步尚未加载。请定位此步后查看目录。', 'Not loaded yet. Locate this step to load the directory.');
    case 'oversize':
      return t('请求体超过单步分析上限，保留已知用量。', 'Step exceeds the analysis limit. Recorded usage is retained.');
    case 'error':
      return t('解析失败，请稍后重试。', 'Context parsing failed. Please retry.');
    case 'missing':
      return t('本步请求内容未保留。', 'No stored request body.');
    case 'unsupported':
      return t('暂不支持此请求结构。', 'Unsupported request format.');
    default:
      return t('暂无可用的上下文目录。', 'Context directory unavailable.');
  }
}
function kindLabel(kind: string, t: ReturnType<typeof useLabel>) {
  return Object.hasOwn(kindTitles, kind) ? t(...kindTitles[kind]) : kind;
}
const number = (n?: number | null) => (n == null ? '—' : Math.round(n).toLocaleString());
const estimate = (n?: number | null) => (n == null ? '—' : `≈ ${number(n)}`);
const signed = (n: number) => `${Math.round(n) > 0 ? '+' : ''}${number(n)}`;
const panel = 'bg-muted/30 rounded-lg border p-3 text-sm';
const metadataOnly = (b: ContextBlock) => ['image', 'file', 'audio', 'video', 'opaque', 'other'].includes(b.kind);
const selector = 'bg-background min-w-0 max-w-full rounded-md border px-2 py-1.5 text-sm';

function Stats({ items }: { items: [string, string][] }) {
  return (
    <dl className='grid grid-cols-2 gap-2 sm:grid-cols-3'>
      {items.map(([name, value]) => (
        <div key={name} className='bg-muted/40 min-w-0 rounded-lg p-3'>
          <dt className='text-muted-foreground text-xs'>{name}</dt>
          <dd className='mt-1 text-sm font-semibold break-words tabular-nums'>{value}</dd>
        </div>
      ))}
    </dl>
  );
}
function Lines({ text, format, title }: { text: string; format: string; title: string }) {
  const t = useLabel();
  const pretty = useMemo(() => prettyJson(text), [text]);
  const [mode, setMode] = useState(pretty ? 'JSON' : /markdown|^md$/i.test(format) ? 'Markdown' : 'raw');
  const [filter, setFilter] = useState('');
  const [page, setPage] = useState(0);
  const [copied, setCopied] = useState('');
  const source = mode === 'JSON' && pretty ? pretty : text;
  const pages = useMemo(() => displayPages(source, filter), [source, filter]);
  const body = pages[page] ?? '';
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(body);
      setCopied(t('已复制', 'Copied'));
    } catch {
      setCopied(t('请手动复制', 'Select text to copy'));
    }
  };
  return (
    <section className='min-w-0 space-y-2'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h4 className='text-sm font-medium'>{title}</h4>
        <div className='flex flex-wrap gap-1'>
          {['raw', ...(pretty ? ['JSON'] : []), 'Markdown'].map((m) => (
            <Button
              key={m}
              size='sm'
              variant={mode === m ? 'secondary' : 'ghost'}
              aria-pressed={mode === m}
              onClick={() => {
                setMode(m);
                setPage(0);
                setCopied('');
              }}
            >
              {m === 'raw' ? t('原文', 'Text') : m}
            </Button>
          ))}
        </div>
      </div>
      <Input
        type='search'
        autoComplete='off'
        spellCheck={false}
        aria-label={t('筛选内容行', 'Filter lines')}
        placeholder={t('在已返回的内容中按行搜索…', 'Find lines in returned text…')}
        value={filter}
        onChange={(e) => {
          setFilter(e.target.value);
          setPage(0);
          setCopied('');
        }}
      />
      {pages.length > 0 ? (
        <>
          <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-1 text-xs'>
            <span>
              {page + 1} / {pages.length} {t('页', 'pages')}
            </span>
            <div className='flex items-center gap-1'>
              <Button
                size='sm'
                variant='ghost'
                disabled={!page}
                onClick={() => {
                  setPage(page - 1);
                  setCopied('');
                }}
              >
                {t('上页', 'Previous')}
              </Button>
              <Button
                size='sm'
                variant='ghost'
                disabled={page >= pages.length - 1}
                onClick={() => {
                  setPage(page + 1);
                  setCopied('');
                }}
              >
                {t('下页', 'Next')}
              </Button>
              <Button size='sm' variant='outline' onClick={copy}>
                {copied || t('复制本页', 'Copy page')}
              </Button>
            </div>
          </div>
          <div key={mode + page} className='bg-muted/40 max-h-[50vh] overflow-auto rounded-lg border p-3 text-sm [overflow-wrap:anywhere]'>
            {mode === 'Markdown' ? (
              <div className='space-y-2 [&_blockquote]:border-l-2 [&_blockquote]:pl-2 [&_code]:font-mono [&_h1]:text-xl [&_h2]:text-lg [&_h3]:font-semibold [&_ol]:list-decimal [&_ol]:pl-5 [&_pre]:whitespace-pre-wrap [&_ul]:list-disc [&_ul]:pl-5'>
                <Markdown
                  skipHtml
                  allowedElements={[
                    'p',
                    'h1',
                    'h2',
                    'h3',
                    'h4',
                    'h5',
                    'h6',
                    'em',
                    'strong',
                    'code',
                    'pre',
                    'ul',
                    'ol',
                    'li',
                    'br',
                    'hr',
                    'blockquote',
                  ]}
                  unwrapDisallowed
                >
                  {body}
                </Markdown>
              </div>
            ) : (
              <pre className='font-mono text-xs leading-relaxed whitespace-pre-wrap'>{body}</pre>
            )}
          </div>
          {mode === 'Markdown' && (
            <p className='text-muted-foreground text-xs'>
              {t('只预览当前页，链接、外部媒体与 HTML 已禁用。', 'Current page only. Links, embedded media and HTML are disabled.')}
            </p>
          )}
        </>
      ) : (
        <p role='status'>{t('没有匹配行', 'No matching lines')}</p>
      )}
    </section>
  );
}

function Content({
  project,
  round,
  request,
  view,
  block,
}: {
  project: string;
  round: string;
  request: string;
  view: string;
  block?: ContextBlock;
}) {
  const t = useLabel();
  const [result, setResult] = useState<ContextContent | null>();
  const [retry, setRetry] = useState(0);
  const [error, setError] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    fetchContextContent(project, round, request, view, view === 'block' ? (block?.id ?? '') : '', controller.signal).then(
      (data) => {
        if (!controller.signal.aborted) setResult(data);
      },
      () => {
        if (!controller.signal.aborted) setError(true);
      }
    );
    return () => controller.abort();
  }, [project, round, request, view, block?.id, retry]);
  const kind = block?.kind,
    mediaType = block?.mediaType ?? '';
  const preview = useMemo(
    () => (kind === 'image' && result && !result.truncated ? imagePreviewSrc(result.text, mediaType) : null),
    [kind, mediaType, result]
  );
  if (error)
    return (
      <div role='alert' className={panel}>
        {t('未能读取内容。请检查权限或稍后重试。', 'Could not load content. Check permissions or try again.')}
        <Button
          className='ml-2'
          size='sm'
          variant='outline'
          onClick={() => {
            setError(false);
            setRetry(retry + 1);
          }}
        >
          {t('重试', 'Retry')}
        </Button>
      </div>
    );
  if (result === undefined)
    return (
      <p role='status' className={panel}>
        {t('正在读取授权内容…', 'Loading permitted content…')}
      </p>
    );
  if (!result || (!result.arguments && !result.text))
    return (
      <p role='status' className={panel}>
        {t('内容未保留或无权查看。', 'Content was not retained or is unavailable to you.')}
      </p>
    );
  return (
    <div className='space-y-4'>
      {result.truncated && (
        <p className='rounded-lg border border-amber-400/40 bg-amber-500/5 p-2 text-xs' role='status'>
          {t('仅展示服务器返回的片段；搜索、复制仅在该片段内生效。', 'Only a server excerpt is available. Search and copy apply to that excerpt.')}
        </p>
      )}
      {result.arguments && (
        <details className={panel}>
          <summary className='cursor-pointer'>{t('调用参数', 'Call arguments')}</summary>
          <Lines text={result.arguments} format='json' title={t('参数', 'Parameters')} />
        </details>
      )}
      {result.text && (
        <Lines
          text={result.text}
          format={block && metadataOnly(block) ? 'json' : (block?.format ?? 'json')}
          title={
            view === 'request'
              ? t('请求快照', 'Request snapshot')
              : view === 'response'
                ? t('响应快照', 'Response snapshot')
                : t('内容', 'Content')
          }
        />
      )}
      {preview && <img src={preview} alt={t('图片预览', 'Image preview')} referrerPolicy='no-referrer' className='max-h-[480px] max-w-full object-contain' />}
    </div>
  );
}

type OpenProps = InspectorProps & { target: InspectTarget; metrics: Allocations };
function Directory({
  blocks,
  index,
  open,
  metrics,
}: {
  blocks: ContextBlock[];
  index: number;
  open: InspectorProps['onInspect'];
  metrics: Allocations;
}) {
  const t = useLabel();
  const [q, setQ] = useState('');
  const filtered = blocks.filter((b) =>
    [b.name, b.file, b.kind, kindLabel(b.kind, t)].some((v) => v?.toLowerCase().includes(q.toLowerCase().trim()))
  );
  return (
    <div className='space-y-2'>
      {blocks.length > 8 && (
        <Input
          type='search'
          autoComplete='off'
          aria-label={t('搜索目录', 'Search directory')}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          placeholder={t('搜索名称、类型或文件路径…', 'Search names, types or file paths…')}
        />
      )}
      <div className='max-h-[49vh] divide-y overflow-auto'>
        {filtered.map((b, n) => (
          <button
            type='button'
            key={b.id + n}
            className='hover:bg-muted flex w-full items-center gap-3 rounded-md px-2 py-2 text-left text-sm'
            onClick={() => open({ view: 'block', step: index, blockID: b.id })}
          >
            <span className='min-w-0 flex-1'>
              <span className='block break-all'>{b.name || kindLabel(b.kind, t)}</span>
              <span className='text-muted-foreground text-xs break-all'>
                {kindLabel(b.kind, t)} {b.file && ` · ${b.file}`}
              </span>
            </span>
            <span className='text-right text-xs tabular-nums'>
              {estimate(metrics.byStep[index].values.get(b.id))}
              <br />
              <span className='text-muted-foreground'>{number(b.bytes)} B</span>
            </span>
            <span>›</span>
          </button>
        ))}
        {!filtered.length && <p className='text-muted-foreground py-3 text-sm'>{t('无可显示的条目', 'No entries to show')}</p>}
      </div>
    </div>
  );
}
function Diff({ data, detail, target, metrics, onInspect }: OpenProps) {
  const t = useLabel(),
    current = target.step;
  const base =
    target.baseline != null && target.baseline !== current && data.steps[target.baseline] ? target.baseline : current > 0 ? current - 1 : 1;
  const a = data.steps[base],
    b = data.steps[current],
    l = detail.calls[base],
    r = detail.calls[current];
  if (!a || !l || !r) return <p className={panel}>{t('没有第二个步骤可供对比。', 'No second step available.')}</p>;
  const diff = compareContents(metrics, base, current);
  const delta = l.inputTokens == null || r.inputTokens == null ? null : r.inputTokens - l.inputTokens;
  const event = base + 1 === current ? b.event : '';
  return (
    <div className='space-y-4'>
      <label className='flex flex-wrap items-center gap-2 text-sm'>
        {t('对比基准', 'Baseline')}
        <select className={selector} value={base} onChange={(e) => onInspect({ ...target, baseline: Number(e.target.value) })}>
          {data.steps.map(
            (s, i) =>
              i !== current && (
                <option key={s.requestID} value={i}>
                  #{i + 1} · {number(detail.calls[i]?.inputTokens)} Token
                </option>
              )
          )}
        </select>
        → #{current + 1}
      </label>
      <p className='text-muted-foreground text-xs break-all'>
        {a.model} → {b.model}
      </p>
      <Stats
        items={[
          [t('输入 Token', 'Input tokens'), `${number(l.inputTokens)} → ${number(r.inputTokens)}`],
          [t('净变化', 'Net change'), delta == null ? '—' : signed(delta)],
          [
            t('原始估算合计', 'Raw estimate'),
            `${number(metrics.byStep[base].raw)} → ${number(metrics.byStep[current].raw)}`,
          ],
          [
            t('缓存命中率', 'Cache hit'),
            `${formatPercent(ratioOf(l.cachedTokens, l.inputTokens), 1)} → ${formatPercent(ratioOf(r.cachedTokens, r.inputTokens), 1)}`,
          ],
        ]}
      />
      {event && (
        <p className={panel}>
          {event === 'compact'
            ? t('确认压缩', 'Confirmed compaction')
            : event === 'suspected'
              ? t('疑似压缩', 'Possible compaction')
              : event === 'model'
                ? t('模型切换', 'Model changed')
                : t('内容移出', 'Content removed')}
        </p>
      )}
      {diff ? (
        <>
          <div className='overflow-x-auto'>
            <table className='w-full text-right text-xs whitespace-nowrap tabular-nums'>
              <thead>
                <tr className='text-muted-foreground'>
                  <th className='text-left'>{t('来源 · 估算 Token', 'Source · est. tokens')}</th>
                  <th>#{base + 1}</th>
                  <th>#{current + 1}</th>
                  <th>Δ Token</th>
                  <th>Δ B</th>
                </tr>
              </thead>
              <tbody>
                {diff.kinds.map((k) => (
                  <tr className='border-t' key={k.kind}>
                    <td className='py-2 text-left'>{kindLabel(k.kind, t)}</td>
                    <td>{number(k.before)}</td>
                    <td>{number(k.after)}</td>
                    <td>{k.before == null || k.after == null ? '—' : signed(k.after - k.before)}</td>
                    <td>{signed(k.bytes)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {(
            [
              ['added', t('新增', 'Added'), current],
              ['removed', t('不再携带', 'No longer sent'), base],
              ['kept', t('保留', 'Retained'), current],
            ] as const
          ).map(([k, label, i]) => (
            <details className={panel} key={k + base + current} open={k !== 'kept' && diff[k].length > 0}>
              <summary className='cursor-pointer'>
                {label} · {diff[k].length}
              </summary>
              <Directory blocks={diff[k]} index={i} open={onInspect} metrics={metrics} />
            </details>
          ))}
          <p className='text-muted-foreground text-xs'>
            {t(
              '仅对比可见条目；不再携带不等于遗忘。各项按本步输入校准；图片按尺寸估算，附件与不透明内容不按字节换算。',
              'Only visible blocks are compared. Absence does not imply forgetting. Contributions are scaled per input. Images use dimensions, never transport bytes.'
            )}
          </p>
        </>
      ) : (
        <p className={panel}>
          {t('目录不完整，不能推断新增或移出。', 'Incomplete directories; changes cannot be inferred.')}
          {!a.available && (
            <span className='block'>
              #{base + 1} · {stepMessage(a.state, t)}
            </span>
          )}
          {!b.available && (
            <span className='block'>
              #{current + 1} · {stepMessage(b.state, t)}
            </span>
          )}
        </p>
      )}
    </div>
  );
}
function InspectorBody(props: OpenProps) {
  const { data, detail, target, onInspect, metrics, onStep, onClose } = props;
  const t = useLabel(),
    project = useSelectedProjectId();
  const { step, view, blockID } = target,
    s = data.steps[step],
    call = detail.calls[step];
  if (!s || !call || call.requestID !== s.requestID) return <p className={panel}>{t('当前步骤不可用。', 'Step unavailable.')}</p>;
  const activeBlock = blockID && s.blockIDs.includes(blockID) ? metrics.byId.get(blockID) : undefined;
  const block = view === 'block' ? activeBlock : undefined;
  const stat = block ? contribution(metrics, block.id) : null;
  const tabs: [InspectTarget['view'], string][] = [
    ['structured', t('结构化', 'Structure')],
    ['request', t('请求', 'Request')],
    ['response', t('响应', 'Response')],
    ['diff', t('前后对比', 'Compare')],
  ];
  if (activeBlock) tabs.unshift(['block', t('内容块', 'Block')]);
  const key = JSON.stringify([project, detail.round.id, s.requestID, view, block?.id]);
  return (
    <>
      <div className='space-y-2 border-b px-5 pb-3'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <select
            className={selector}
            aria-label={t('切换请求', 'Change request')}
            value={step}
            onChange={(e) => onInspect({ view: view === 'block' ? 'structured' : view, step: Number(e.target.value) })}
          >
            {data.steps.map((v, i) => (
              <option key={v.requestID} value={i}>
                #{i + 1} · {formatDateTime(detail.calls[i]?.startedAt)} · {v.model}
              </option>
            ))}
          </select>
          <Button
            size='sm'
            variant='outline'
            onClick={() => {
              onStep(step);
              onClose();
            }}
          >
            {t('定位此步', 'Locate step')}
          </Button>
        </div>
        <div className='flex flex-wrap gap-1'>
          {tabs.map(([k, label]) => (
            <Button
              key={k}
              size='sm'
              variant={view === k ? 'secondary' : 'ghost'}
              disabled={k === 'diff' && data.steps.length < 2}
              aria-pressed={view === k}
              onClick={() => onInspect({ ...target, view: k })}
            >
              {label}
            </Button>
          ))}
        </div>
      </div>
      <div key={key} className='min-h-0 flex-1 space-y-4 overflow-y-auto px-5 pb-8 [overflow-wrap:anywhere]'>
        {data.truncated && (
          <p className='text-xs text-amber-700 dark:text-amber-300'>
            {t('数据已截断，以下仅统计已载入部分。', 'Partial data. Statistics cover loaded entries only.')}
          </p>
        )}
        {view === 'diff' ? (
          <Diff {...props} />
        ) : view === 'structured' ? (
          <>
            <Stats
              items={[
                [t('输入', 'Input'), number(call.inputTokens)],
                [t('原始估算合计', 'Raw estimate'), number(metrics.byStep[step].raw)],
                [t('输出', 'Output'), number(call.outputTokens)],
                [t('其中缓存', 'Cached input'), number(call.cachedTokens)],
                [t('窗口上限', 'Context limit'), number(s.contextLimit || null)],
                [t('最大输出', 'Output limit'), number(s.outputLimit || null)],
                [t('模型耗时', 'Latency'), formatDurationMs(call.durationMs)],
              ]}
            />
            <p className='text-muted-foreground text-xs break-all'>
              {s.model} · {s.source || '—'}
              <br />
              ID: {s.requestID}
            </p>
            <h4 className='text-sm font-semibold'>
              {t('按请求顺序', 'Request order')} · {s.blockIDs.length}
            </h4>
            {s.available ? (
              <Directory blocks={metrics.byStep[step].blocks} metrics={metrics} index={step} open={onInspect} />
            ) : (
              <p className={panel}>{stepMessage(s.state, t)}</p>
            )}
          </>
        ) : view === 'block' && !block ? (
          <p>{t('该内容块不属于此步。', 'This block is not part of this step.')}</p>
        ) : (
          <>
            {block && stat && (
              <>
                <h3 className='font-semibold'>{block.name || kindLabel(block.kind, t)}</h3>
                <p className='text-muted-foreground text-xs'>
                  {[kindLabel(block.kind, t), block.action === 'withheld' ? t('无法计量', 'Not measurable') : block.action, block.file, block.evidence]
                    .filter(Boolean)
                    .join(' · ')}
                </p>
                <Stats
                  items={[
                    [t('本步 Token', 'Step tokens'), estimate(metrics.byStep[step].values.get(block.id))],
                    [t('累计贡献', 'Total contribution'), estimate(stat.total)],
                    [t('传输体积', 'Transport size'), `${number(block.bytes)} B`],
                    [t('首次出现', 'First seen'), stat.steps.length ? `#${stat.steps[0] + 1}` : '—'],
                    [t('携带次数', 'Occurrences'), number(stat.steps.length)],
                    ...(metadataOnly(block)
                      ? ([
                          [t('媒体类型', 'Media type'), block.mediaType || '—'],
                          [
                            t('分辨率', 'Resolution'),
                            block.width && block.height ? `${number(block.width)} × ${number(block.height)}` : '—',
                          ],
                          [
                            t('解码后大小', 'Decoded size'),
                            block.decodedBytes != null && block.decodedBytes > 0 ? `${number(block.decodedBytes)} B` : '—',
                          ],
                          [t('累计传输体积', 'Total transport size'), `${number(block.bytes * stat.steps.length)} B`],
                        ] as [string, string][])
                      : ([[t('工具自报耗时', 'Reported tool time'), formatDurationMs(block.wallMs)]] as [string, string][])),
                  ]}
                />
                <p className='text-muted-foreground text-xs'>
                  {t('贡献按每步实测输入校准，不代表计费。可估算步骤数', 'Contributions are scaled to each input, not billed amounts. Steps with estimates')}{' '}
                  {stat.known}/{stat.steps.length}
                </p>
                <details className={panel}>
                  <summary className='cursor-pointer'>
                    {t('关联请求 · 点击查看当步贡献', 'Related requests · select to inspect contribution')}
                  </summary>
                  <div className='mt-2 flex max-h-40 flex-wrap gap-1 overflow-y-auto'>
                    {stat.steps.map((i) => (
                      <Button
                        key={i}
                        size='sm'
                        variant={step === i ? 'secondary' : 'outline'}
                        onClick={() => onInspect({ ...target, step: i })}
                      >
                        #{i + 1} · {estimate(metrics.byStep[i].values.get(block.id))}
                      </Button>
                    ))}
                  </div>
                </details>
              </>
            )}
            {block && metadataOnly(block) && (
              <p className='text-muted-foreground text-xs'>
                {block.kind === 'other'
                  ? t('未识别内容结构，下面显示原始 JSON。', 'Unrecognized content structure. Raw JSON below.')
                  : block.kind === 'opaque'
                    ? t(
                        '不透明或受保护的数据，无法可靠计量 Token，下面显示原文。',
                        'Opaque or protected data. Tokens cannot be reliably measured; raw content below.'
                      )
                    : t(
                        '上游未单独报告附件 Token，不能用 Base64 字节推算。下面显示原始数据。',
                        'No separate attachment usage reported. Base64 bytes do not measure tokens. Raw data below.'
                      )}
              </p>
            )}
            {data.canInspect && project ? (
              <Content key={key} project={project} round={detail.round.id} request={s.requestID} view={view} block={block} />
            ) : (
              <p className={panel}>{t('仅可查看目录和统计，无正文访问权限。', 'Metadata only. Content access is not granted.')}</p>
            )}
          </>
        )}
      </div>
    </>
  );
}

export function ContextInspector(props: InspectorProps) {
  const t = useLabel(),
    { data, detail, target, onClose } = props;
  const visible = !!target;
  const metrics = useMemo(() => (visible ? buildAllocations(data, detail.calls) : null), [data, detail.calls, visible]);
  return (
    <Sheet
      open={!!target}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <SheetContent side='right' className='w-full gap-3 sm:max-w-[46rem]'>
        <SheetHeader className='px-5 pt-5 pr-12 pb-0'>
          <SheetTitle>
            {t('请求快照', 'Request snapshot')} #{(target?.step ?? 0) + 1}
          </SheetTitle>
          <SheetDescription>
            {t('查看网关可见的请求、响应及上下文变化。', 'Inspect request, response and context changes visible to the gateway.')}
          </SheetDescription>
        </SheetHeader>
        {target && metrics && <InspectorBody {...props} target={target} metrics={metrics} />}
      </SheetContent>
    </Sheet>
  );
}
