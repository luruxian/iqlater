// 职责: 展示本步与整轮附件的体积、像素尺寸和首次携带位置，按需打开检查器。
// 关联文件:
//   frontend/src/features/round-insights/components/context-window.tsx
//   frontend/src/features/round-insights/components/context-window-chart.tsx
//   frontend/src/features/round-insights/components/context-window-layout.ts
//   frontend/src/features/round-insights/data/attribution.ts
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { rawTokens } from '../data/attribution';
import type { ContextBlock } from '../data/context';
import { Switch, byteSize, dot, kindName, num } from './context-window-chart';
import { detailKind } from './context-window-layout';

const field = 'bg-background border-input h-8 min-w-0 max-w-full rounded-md border px-2 text-xs';

export function AttachmentCard({
  media,
  step,
  count,
  available,
  onSelect,
  inspect,
}: {
  media: ContextBlock[];
  step: number;
  count: number;
  available: boolean;
  onSelect: (i: number) => void;
  inspect: (b: ContextBlock, i: number) => void;
}) {
  const { t } = useTranslation();
  const [which, setWhich] = useState('local');
  const numbers = new Map(media.map((b, i) => [b.id, i + 1]));
  const local = media.filter((b) => b.steps.includes(step));
  const list = which === 'local' ? local : media;
  const mediaBytes = list.reduce((s, b) => s + b.bytes, 0);
  const transmitted = list.reduce((s, b) => s + b.bytes * (which === 'local' ? 1 : b.steps.length), 0);
  return (
    <Card className='min-w-0 gap-3 p-5'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <b>{t('roundInsights.attachment.title', { stepCount: available ? count : '—', total: media.length })}</b>
        <Switch
          value={which}
          set={setWhich}
          options={[
            ['local', t('roundInsights.attachment.local')],
            ['all', t('roundInsights.attachment.all')],
          ]}
        />
      </div>
      <div className='text-muted-foreground flex flex-wrap gap-x-5 gap-y-1 text-xs'>
        {['image', 'file', 'audio', 'video'].map((k) => {
          const n = list.filter((b) => b.kind === k).length;
          return n ? (
            <span key={k} className='inline-flex items-center gap-1'>
              {dot(k)}
              {t(`roundInsights.context.kind.${k}`)} {n}
            </span>
          ) : null;
        })}
        {!!list.length && (
          <span>
            {t('roundInsights.attachment.size')} {byteSize(mediaBytes)}
            {which === 'all' ? ` · ${t('roundInsights.attachment.totalSize')} ${byteSize(transmitted)}` : ''}
          </span>
        )}
      </div>
      <div className='max-h-72 divide-y overflow-auto text-xs'>
        {list.map((b) => (
          <div key={b.id} className='flex flex-wrap items-center gap-x-4 gap-y-2 py-2'>
            <div className='min-w-40 flex-1'>
              <span className='inline-flex items-center gap-1 font-medium break-all'>
                {dot(detailKind(b))}
                {kindName(t, detailKind(b))} #{numbers.get(b.id)} {b.file || b.name}
              </span>
              <div className='text-muted-foreground mt-1'>
                {b.mediaType || t('roundInsights.attachment.unknown')}
                {b.width && b.height ? ` · ${b.width} × ${b.height} px` : ''}
                {b.kind === 'image' && ` · ${t('roundInsights.context.rawColumn')} ${num(rawTokens(b))} Token`}
              </div>
            </div>
            <div className='min-w-32' title={`${num(b.bytes)} B`}>
              {t('roundInsights.attachment.payload')} {byteSize(b.bytes)}
              <div className='text-muted-foreground mt-1'>
                {t('roundInsights.attachment.decoded')} {b.decodedBytes != null && b.decodedBytes > 0 ? byteSize(b.decodedBytes) : '—'}
              </div>
            </div>
            <div className='min-w-28'>
              {t('roundInsights.attachment.first', { first: b.steps[0] + 1, total: b.steps.length })}
              <div className='text-muted-foreground mt-1'>
                {t('roundInsights.attachment.repeats', { repeats: Math.max(0, b.steps.length - 1) })}
              </div>
            </div>
            <div className='flex flex-wrap items-center gap-1'>
              <select
                aria-label={t('roundInsights.attachment.steps')}
                className={field}
                value={b.steps.includes(step) ? step : ''}
                onChange={(e) => {
                  if (e.target.value !== '') onSelect(Number(e.target.value));
                }}
              >
                <option value='' disabled>
                  {t('roundInsights.attachment.select')}
                </option>
                {b.steps.map((i) => (
                  <option value={i} key={i}>
                    #{i + 1}
                  </option>
                ))}
              </select>
              <Button size='sm' variant='outline' onClick={() => onSelect(b.steps[0])}>
                {t('roundInsights.attachment.locate')}
              </Button>
              <Button size='sm' variant='ghost' onClick={() => inspect(b, b.steps.includes(step) ? step : b.steps[0])}>
                {t('roundInsights.attachment.view')} ›
              </Button>
            </div>
          </div>
        ))}
        {!list.length && (
          <p className='text-muted-foreground py-2'>
            {t(available ? 'roundInsights.attachment.empty' : 'roundInsights.attachment.pending')}
          </p>
        )}
      </div>
      <p className='text-muted-foreground text-xs'>{t('roundInsights.attachment.hint')}</p>
    </Card>
  );
}
