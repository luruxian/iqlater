// 职责: 计算按步分摊、内容块变化及有界文本分页，保持缺失数据为未知。
// 关联文件:
//   frontend/src/features/round-insights/components/context-inspector.tsx
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/data/attribution.ts
import { estimateBlocks, rawTokens } from '../data/attribution';
import type { ContextData } from '../data/context';

export function buildAllocations(data: ContextData, calls: ReadonlyArray<{ inputTokens: number | null }>) {
  const byId = new Map(data.blocks.map((block) => [block.id, block]));
  const byStep = data.steps.map((s, i) => {
    const blocks = s.blockIDs.flatMap((id) => byId.get(id) ?? []);
    const input = calls[i]?.inputTokens ?? null;
    const comparable = s.available && blocks.length === s.blockIDs.length && blocks.length > 0;
    const estimates = estimateBlocks(comparable ? input : null, blocks);
    const byKind = new Map<string, number>();
    const knownByKind = new Map<string, number>();
    const values = new Map<string, number>();
    let raw: number | null = null;
    for (const [j, block] of blocks.entries()) {
      const weight = rawTokens(block);
      if (comparable && weight != null) raw = (raw ?? 0) + weight;
      byKind.set(block.kind, (byKind.get(block.kind) ?? 0) + block.bytes);
      const tokens = estimates[j];
      if (tokens == null) continue;
      values.set(block.id, (values.get(block.id) ?? 0) + tokens);
      knownByKind.set(block.kind, (knownByKind.get(block.kind) ?? 0) + tokens);
    }
    return { blocks, byKind, values, comparable, raw, input, knownByKind };
  });
  return { byId, byStep };
}

export type Allocations = ReturnType<typeof buildAllocations>;

export function contribution(metrics: Allocations, id: string) {
  const steps = [...new Set(metrics.byId.get(id)?.steps)].filter((i) => metrics.byStep[i]);
  const values = steps.flatMap((i) => metrics.byStep[i].values.get(id) ?? []);
  return { steps, known: values.length, total: values.length ? values.reduce((a, b) => a + b, 0) : null };
}

export function compareContents(metrics: Allocations, base: number, current: number) {
  const a = metrics.byStep[base],
    b = metrics.byStep[current];
  if (!a?.comparable || !b?.comparable) return null;
  const left = new Set(a.blocks.map((x) => x.id)),
    right = new Set(b.blocks.map((x) => x.id));
  const kinds = [...new Set([...a.byKind.keys(), ...b.byKind.keys()])].map((kind) => ({
    kind,
    before: a.input == null ? null : (a.knownByKind.get(kind) ?? (a.byKind.has(kind) ? null : 0)),
    after: b.input == null ? null : (b.knownByKind.get(kind) ?? (b.byKind.has(kind) ? null : 0)),
    bytes: (b.byKind.get(kind) ?? 0) - (a.byKind.get(kind) ?? 0),
  }));
  return {
    kinds,
    added: b.blocks.filter((x) => !left.has(x.id)),
    removed: a.blocks.filter((x) => !right.has(x.id)),
    kept: b.blocks.filter((x) => left.has(x.id)),
  };
}

// Split very long single-line JSON / command results as well as multi-line text.
export function displayPages(text: string, filter: string, maxRows = 60, maxChars = 12000) {
  if (maxChars < 2 || maxRows < 1) throw new RangeError('Invalid text page size');
  const pages: string[] = [];
  const q = filter.trim().toLowerCase();
  let page = '',
    rows = 0;
  function flush() {
    if (page) pages.push(page);
    rows = 0;
    page = '';
  }
  for (const line of text.match(/[^\n]*\n|[^\n]+$/g) ?? []) {
    if (q && !line.toLowerCase().includes(q)) continue;
    if (rows === maxRows || page.length + line.length > maxChars) flush();
    let offset = 0;
    while (line.length - offset > maxChars) {
      let end = offset + maxChars;
      if (/[\uD800-\uDBFF]/.test(line[end - 1])) end--;
      pages.push(line.slice(offset, end));
      offset = end;
    }
    page += line.slice(offset);
    rows++;
  }
  flush();
  return pages;
}

export function prettyJson(text: string) {
  if (text.length > 524288 || !/^\s*[\[{]/.test(text)) return null;
  // Avoid excessive expansion from nested objects; source mode always preserves the original text.
  let depth = 0,
    quoted = false,
    escaped = false,
    expansion = 0;
  for (const ch of text) {
    if (escaped) {
      escaped = false;
      continue;
    }
    if (quoted && ch === '\\') {
      escaped = true;
      continue;
    }
    if (ch === '"') {
      quoted = !quoted;
      continue;
    }
    if (quoted) continue;
    if (ch === '[' || ch === '{') depth++;
    if (ch === ']' || ch === '}') depth--;
    if ('[]{},'.includes(ch)) expansion += depth * 2 + 1;
    if (depth > 48 || depth < 0 || expansion > 2000000) return null;
  }
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return null;
  }
}

const text = (v: unknown) => (typeof v === 'string' && v ? v : '');
const base64Pattern = /^[A-Za-z0-9+/_-]+={0,2}$/;

// 从各家提供商的图片块原文中取出可预览的 src；找不到时返回 null。
export function imagePreviewSrc(raw: string, mediaType: string): string | null {
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return null;
  }
  let found = '';
  if (typeof value === 'string') {
    found = value.trim();
  } else if (value && typeof value === 'object') {
    const o = value as Record<string, any>;
    found =
      text(o.source?.data) ||
      text(o.source?.url) ||
      text(o.image_url?.url) ||
      text(o.image_url) ||
      text(o.inline_data?.data) ||
      text(o.inlineData?.data) ||
      text(o.data) ||
      text(o.b64_json) ||
      text(o.image_base64) ||
      text(o.result) ||
      text(o.url);
  }
  if (!found) return null;
  if (found.startsWith('data:image/') || found.startsWith('http://') || found.startsWith('https://')) return found;
  const data = found.replace(/[\r\n]+/g, '');
  if (!base64Pattern.test(data)) return null;
  return `data:${mediaType || 'image/png'};base64,${data}`;
}
