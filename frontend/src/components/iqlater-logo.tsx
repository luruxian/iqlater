// 职责: 渲染 IQLater 品牌标识（四宫格图形与 "IQLater." 文字标）。
// 关联文件:
//   frontend/src/features/auth/auth-layout.tsx
//   frontend/src/features/auth/components/two-column-auth.tsx
// 注意事项:
//   图形按 https://iqlater.com/ 的 .brand-icon 还原：2x2 方块、右上与左下为大圆角、整体旋转 -7°。
//   颜色变量用 --iqlater-accent 而非 --logo-accent：后者在 index.css 中被全局设为 AxonHub 金色。
//   IQLaterMark 是纯 SVG，可直接嵌入其他 <svg> 中（使用 x/y/width/height 定位）。

import type { HTMLAttributes, SVGProps } from 'react';
import { cn } from '@/lib/utils';

const CELL = 13;
const GAP = 3;

// 每个格子的圆角顺序: 左上、右上、右下、左下。
const CELLS: Array<{ x: number; y: number; r: [number, number, number, number] }> = [
  { x: 0, y: 0, r: [2, 2, 2, 2] },
  { x: CELL + GAP, y: 0, r: [2, 8, 2, 2] },
  { x: 0, y: CELL + GAP, r: [2, 2, 2, 8] },
  { x: CELL + GAP, y: CELL + GAP, r: [2, 2, 2, 2] },
];

function roundedRectPath(x: number, y: number, w: number, h: number, [tl, tr, br, bl]: [number, number, number, number]) {
  return [
    `M${x + tl} ${y}`,
    `H${x + w - tr}`,
    `Q${x + w} ${y} ${x + w} ${y + tr}`,
    `V${y + h - br}`,
    `Q${x + w} ${y + h} ${x + w - br} ${y + h}`,
    `H${x + bl}`,
    `Q${x} ${y + h} ${x} ${y + h - bl}`,
    `V${y + tl}`,
    `Q${x} ${y} ${x + tl} ${y}`,
    'Z',
  ].join('');
}

const SIZE = CELL * 2 + GAP;

export function IQLaterMark({ className, ...props }: SVGProps<SVGSVGElement>) {
  return (
    <svg viewBox={`-2 -2 ${SIZE + 4} ${SIZE + 4}`} aria-label='IQLater' role='img' className={cn('size-8', className)} {...props}>
      <g transform={`rotate(-7 ${SIZE / 2} ${SIZE / 2})`} fill='var(--iqlater-accent, #bf4826)'>
        {CELLS.map(({ x, y, r }) => (
          <path key={`${x}-${y}`} d={roundedRectPath(x, y, CELL, CELL, r)} />
        ))}
      </g>
    </svg>
  );
}

export function IQLaterWordmark({ className, ...props }: HTMLAttributes<HTMLSpanElement>) {
  return (
    <span className={cn('inline-flex items-center gap-2.5 leading-none font-bold tracking-[-0.04em]', className)} {...props}>
      <IQLaterMark aria-hidden='true' className='size-[1.05em] shrink-0' />
      <span>
        IQLater<span style={{ color: 'var(--iqlater-accent, #bf4826)' }}>.</span>
      </span>
    </span>
  );
}
