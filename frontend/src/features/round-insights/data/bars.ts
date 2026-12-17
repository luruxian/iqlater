// 职责: 计算轮次堆叠条和调用时间线（甘特图）各段的百分比位置，保证非负且不越界。
// 关联文件:
//   frontend/src/features/round-insights/data/bars.test.mjs
//   frontend/src/features/round-insights/components/duration-bar.tsx
//   frontend/src/features/round-insights/components/call-timeline.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   纯函数且不得 import 任何模块，测试直接转译并执行本文件。
//   模型时间可能因并行调用超过轮次时长，所以各段之和 >100% 时按比例压缩，而不是溢出。
//   未知(null)的段按 0 画，不会被补成估算值；首字等待未知时整条按“生成”画并标记 firstTokenKnown=false。

function positive(value: number | null | undefined): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0;
}

function floorTo(value: number, decimals = 4): number {
  const factor = 10 ** decimals;
  return Math.floor(value * factor) / factor;
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max);
}

export interface RoundBarInput {
  durationMs: number | null | undefined;
  firstTokenMs: number | null | undefined;
  modelMs: number | null | undefined;
  failedMs: number | null | undefined;
  gapMs: number | null | undefined;
}

export interface RoundBarSegments {
  firstTokenPct: number;
  generationPct: number;
  failedPct: number;
  gapPct: number;
  // 四段之和，始终 <= 100。
  totalPct: number;
  // 原始各段之和超过轮次时长，已按比例压缩。
  compressed: boolean;
}

const EMPTY_BAR: RoundBarSegments = {
  firstTokenPct: 0,
  generationPct: 0,
  failedPct: 0,
  gapPct: 0,
  totalPct: 0,
  compressed: false,
};

// 首字等待、生成、失败重试、调用间隔四段，相对该行自己的 durationMs。
export function computeRoundBar(input: RoundBarInput): RoundBarSegments {
  const duration = positive(input.durationMs);
  if (duration <= 0) return { ...EMPTY_BAR };

  const firstTokenMs = positive(input.firstTokenMs);
  const failedMs = positive(input.failedMs);
  const gapMs = positive(input.gapMs);
  const generationMs = Math.max(positive(input.modelMs) - firstTokenMs - failedMs, 0);

  const raw = [firstTokenMs, generationMs, failedMs, gapMs].map((value) => (value / duration) * 100);
  const rawTotal = raw.reduce((sum, value) => sum + value, 0);
  const compressed = rawTotal > 100;
  const factor = compressed ? 100 / rawTotal : 1;
  const [firstTokenPct, generationPct, failedPct, gapPct] = raw.map((value) => floorTo(value * factor));

  return {
    firstTokenPct,
    generationPct,
    failedPct,
    gapPct,
    totalPct: firstTokenPct + generationPct + failedPct + gapPct,
    compressed,
  };
}

export interface CallSegmentInput {
  startedAt: string;
  endedAt: string;
  firstTokenMs: number | null | undefined;
}

export interface CallSegments {
  leftPct: number;
  widthPct: number;
  // 首字等待段宽度（占整条时间轴的百分比），已限制在 widthPct 内。
  firstTokenPct: number;
  generationPct: number;
  firstTokenKnown: boolean;
  // 上一次调用结束到本次开始的间隔线；没有间隔时 gapWidthPct 为 0。
  gapLeftPct: number;
  gapWidthPct: number;
}

// 过短的调用至少画出这个宽度，否则看不见。
export const MIN_CALL_BAR_PCT = 0.5;

// 时间轴 x = 距 roundStartedAt 的时间 / roundDurationMs。时间无法解析或轮次时长<=0 时返回 null。
export function computeCallSegments(
  call: CallSegmentInput,
  prevEndedAt: string | null | undefined,
  roundStartedAt: string,
  roundDurationMs: number | null | undefined
): CallSegments | null {
  const duration = positive(roundDurationMs);
  const roundStart = Date.parse(roundStartedAt);
  const start = Date.parse(call.startedAt);
  const end = Date.parse(call.endedAt);
  if (duration <= 0 || Number.isNaN(roundStart) || Number.isNaN(start) || Number.isNaN(end)) return null;

  const toPct = (ms: number) => clamp(((ms - roundStart) / duration) * 100, 0, 100);

  const leftPct = toPct(start);
  const rawWidth = Math.max(toPct(Math.max(end, start)) - leftPct, 0);
  const widthPct = Math.min(Math.max(rawWidth, MIN_CALL_BAR_PCT), 100 - leftPct);

  const callMs = Math.max(end - start, 0);
  const firstTokenKnown = typeof call.firstTokenMs === 'number' && Number.isFinite(call.firstTokenMs) && call.firstTokenMs >= 0;
  const firstTokenMs = firstTokenKnown ? Math.min(call.firstTokenMs as number, callMs) : 0;
  const firstTokenPct = Math.min((firstTokenMs / duration) * 100, widthPct);

  let gapLeftPct = leftPct;
  let gapWidthPct = 0;
  if (prevEndedAt) {
    const prevEnd = Date.parse(prevEndedAt);
    if (!Number.isNaN(prevEnd) && prevEnd < start) {
      gapLeftPct = toPct(prevEnd);
      gapWidthPct = Math.max(leftPct - gapLeftPct, 0);
    }
  }

  return {
    leftPct,
    widthPct,
    firstTokenPct,
    generationPct: Math.max(widthPct - firstTokenPct, 0),
    firstTokenKnown,
    gapLeftPct,
    gapWidthPct,
  };
}

export interface AxisTick {
  ms: number;
  leftPct: number;
}

const TICK_STEPS_MS = [
  1000, 2000, 5000, 10_000, 15_000, 30_000, 60_000, 120_000, 300_000, 600_000, 900_000, 1_800_000, 3_600_000, 7_200_000,
  14_400_000, 43_200_000, 86_400_000,
];

// 在 0..durationMs 内选“整”的刻度间隔，刻度数不超过 maxTicks。时长未知或<=0 时返回空数组。
export function computeAxisTicks(durationMs: number | null | undefined, maxTicks = 8): AxisTick[] {
  const duration = positive(durationMs);
  if (duration <= 0) return [];

  const step = TICK_STEPS_MS.find((candidate) => duration / candidate <= maxTicks) ?? TICK_STEPS_MS[TICK_STEPS_MS.length - 1];
  const ticks: AxisTick[] = [];
  for (let ms = 0; ms <= duration && ticks.length < 100; ms += step) {
    ticks.push({ ms, leftPct: (ms / duration) * 100 });
  }
  return ticks;
}
