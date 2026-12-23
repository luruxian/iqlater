// 职责: 合并同一轮次的上下文分片，消除跨页边界重复并拒绝错位数据。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
import type { ContextData, ContextBlock } from './context';

export function mergeContextPage(old: ContextData, page: ContextData, start: number): ContextData {
  if (
    page.canInspect !== old.canInspect ||
    page.steps.length !== old.steps.length ||
    page.steps.some((s, i) => s.requestID !== old.steps[i].requestID)
  )
    throw new Error('Context changed');
  const steps = old.steps.map((s, i) => {
    const next = page.steps[i];
    if (i < start - 1 || i >= start + 8) return s;
    if (next.state === 'deferred') {
      if (i >= start) throw new Error('Page unavailable');
      return s;
    }
    if (i === start - 1 && s.available) return s;
    if (i === start - 1) return { ...next, event: s.event || next.event };
    return next;
  });
  const lookup = new Map([...old.blocks, ...page.blocks].map((b) => [b.id, b]));
  const blocks = new Map<string, ContextBlock>();
  for (const [i, s] of steps.entries())
    for (const id of s.blockIDs) {
      const b = lookup.get(id);
      if (!b) throw new Error('Missing block');
      const prev = blocks.get(id);
      if (prev) prev.steps.push(i);
      else blocks.set(id, { ...b, steps: [i] });
    }
  return { steps, blocks: [...blocks.values()], canInspect: old.canInspect, truncated: steps.some((s) => s.state === 'oversize') };
}
