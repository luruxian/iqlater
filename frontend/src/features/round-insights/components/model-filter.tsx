// 职责: 按实际调用过的模型搜索、多选并确认轮次筛选条件。
// 关联文件:
//   frontend/src/features/round-insights/index.tsx
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import { useState } from 'react';
import { ChevronDown } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import type { RoundInsightsResult } from '../data/schema';

interface ModelFilterProps {
  options: RoundInsightsResult['modelOptions'];
  selected: string[];
  onChange: (ids: string[]) => void;
  loading: boolean;
}

export function ModelFilter({ options, selected, onChange, loading }: ModelFilterProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState('');
  const [draft, setDraft] = useState<string[]>([]);
  const needle = search.trim().toLowerCase();
  const visible = options.filter(({ modelID }) => modelID.toLowerCase().includes(needle));
  const label =
    selected.length === 0
      ? t('roundInsights.filters.allModels')
      : selected.length === 1
        ? selected[0]
        : t('roundInsights.filters.selectedModels', { total: selected.length });

  function apply(ids: string[]) {
    onChange([...ids].sort());
    setOpen(false);
  }

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        if (next) {
          setDraft(selected);
          setSearch('');
        }
        setOpen(next);
      }}
    >
      <PopoverTrigger asChild>
        <Button variant='outline' className='w-[180px] justify-between font-normal' title={selected.join(', ') || label}>
          <span className='truncate'>{label}</span>
          <ChevronDown className='size-4 shrink-0 opacity-50' />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align='end'
        className='flex max-h-[var(--radix-popover-content-available-height)] w-96 max-w-[calc(100vw-2rem)] flex-col gap-2 p-3'
        aria-label={t('roundInsights.filters.allModels')}
      >
        <Input
          type='search'
          value={search}
          onChange={(event) => setSearch(event.target.value)}
          aria-label={t('roundInsights.filters.searchModels')}
          placeholder={t('roundInsights.filters.searchModels')}
        />
        <p className='text-muted-foreground text-xs'>{t('roundInsights.filters.modelHint')}</p>
        <div className='max-h-64 overflow-y-auto'>
          {visible.length === 0 && (
            <p className='text-muted-foreground p-3 text-center text-sm'>
              {loading ? t('common.loading') : t('roundInsights.filters.noModels')}
            </p>
          )}
          {visible.map(({ modelID, callCount }) => (
            <label key={modelID} className='hover:bg-accent flex cursor-pointer items-center gap-2 rounded-sm px-2 py-2 text-sm'>
              <Checkbox
                checked={draft.includes(modelID)}
                onCheckedChange={(checked) => setDraft((prev) => (checked ? [...prev, modelID] : prev.filter((id) => id !== modelID)))}
              />
              <span className='min-w-0 flex-1 break-all'>{modelID}</span>
              <span className='text-muted-foreground shrink-0 text-xs tabular-nums'>
                {t('roundInsights.filters.modelCalls', { total: callCount })}
              </span>
            </label>
          ))}
        </div>
        <div className='flex items-center justify-between gap-2 border-t pt-2'>
          <Button variant='ghost' size='sm' disabled={!draft.length && !selected.length} onClick={() => apply([])}>
            {t('roundInsights.filters.clearModels')}
          </Button>
          <Button size='sm' onClick={() => apply(draft)}>
            {t('roundInsights.filters.applyModels', { total: draft.length })}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
