// 职责: 轮次诊断页的纯展示格式化：时长、Token 数、百分比、占比和短 ID。
// 关联文件:
//   frontend/src/features/round-insights/data/format.test.mjs
//   frontend/src/features/round-insights/components/summary-cards.tsx
//   frontend/src/features/round-insights/components/rounds-table.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   纯函数且不得 import 任何模块，测试直接转译并执行本文件。
//   null/undefined/非有限数表示“未知”，一律输出 '-'，绝不当成 0。

function isKnown(value: number | null | undefined): value is number {
  return typeof value === 'number' && Number.isFinite(value);
}

function trimTrailingZero(text: string): string {
  return text.replace(/\.0$/, '');
}

// 14m 32s / 48s / 1.2s / 350ms / 1h 5m。负数和未知返回 '-'。
export function formatDurationMs(ms: number | null | undefined): string {
  if (!isKnown(ms) || ms < 0) return '-';
  const rounded = Math.round(ms);
  if (rounded === 0) return '0s';
  if (rounded < 1000) return `${rounded}ms`;

  const tenths = Math.round(rounded / 100);
  if (tenths < 100) return `${trimTrailingZero((tenths / 10).toFixed(1))}s`;

  const totalSeconds = Math.round(rounded / 1000);
  if (totalSeconds < 60) return `${totalSeconds}s`;

  const totalMinutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (totalMinutes < 60) return seconds > 0 ? `${totalMinutes}m ${seconds}s` : `${totalMinutes}m`;

  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;
  return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`;
}

function compactScaled(value: number, divisor: number, suffix: string): string {
  const scaled = value / divisor;
  return scaled < 10 ? `${trimTrailingZero(scaled.toFixed(1))}${suffix}` : `${Math.round(scaled)}${suffix}`;
}

// 3.8M / 301k / 9.5k / 812。未知返回 '-'。
export function formatTokenCount(value: number | null | undefined): string {
  if (!isKnown(value) || value < 0) return '-';
  const rounded = Math.round(value);
  if (rounded < 1000) return String(rounded);
  if (rounded < 999_500) return compactScaled(rounded, 1000, 'k');
  if (rounded < 999_500_000) return compactScaled(rounded, 1_000_000, 'M');
  return compactScaled(rounded, 1_000_000_000, 'B');
}

// ratio 为 0..1。未知或非有限返回 '-'。
export function formatPercent(ratio: number | null | undefined, digits = 0): string {
  if (!isKnown(ratio)) return '-';
  return `${(ratio * 100).toFixed(digits)}%`;
}

// part/total；任一未知或 total<=0 时返回 null（未知），不返回 0。
export function ratioOf(part: number | null | undefined, total: number | null | undefined): number | null {
  if (!isKnown(part) || !isKnown(total) || total <= 0) return null;
  return part / total;
}

function pad2(value: number): string {
  return value < 10 ? `0${value}` : String(value);
}

// 本地时区的 HH:mm:ss；无法解析返回 '-'。
export function formatClockTime(iso: string | null | undefined): string {
  const ms = iso ? Date.parse(iso) : Number.NaN;
  if (Number.isNaN(ms)) return '-';
  const date = new Date(ms);
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}`;
}

// 本地时区的 YYYY-MM-DD HH:mm:ss；无法解析返回 '-'。
export function formatDateTime(iso: string | null | undefined): string {
  const ms = iso ? Date.parse(iso) : Number.NaN;
  if (Number.isNaN(ms)) return '-';
  const date = new Date(ms);
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${formatClockTime(iso)}`;
}

// 把形如 gid://axonhub/User/5 的 ID 或长 trace ID 缩成便于扫读的短形式。
export function shortId(id: string | null | undefined, max = 12): string {
  if (!id) return '-';
  const tail = id.slice(id.lastIndexOf('/') + 1);
  if (tail.length <= max) return tail;
  return `${tail.slice(0, max - 1)}…`;
}
