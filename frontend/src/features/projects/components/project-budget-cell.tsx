// 职责: 部门列表中的预算单元格，点击后在 Popover 内编辑月预算与预警比例，可清空。
// 关联文件:
//   frontend/src/features/projects/data/project-budgets.ts
//   frontend/src/features/projects/components/projects-columns.tsx
//   frontend/src/locales/en/projects.json
//   frontend/src/locales/zh-CN/projects.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   后端把 null 的 monthlyBudget / warnPercent 视为"清空"，所以保存时两个值必须同时发送：
//   用户改过的用编辑值，没改的用该行当前值。

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { useUpdateProjectBudget, type ProjectBudget } from '../data/project-budgets';

interface ProjectBudgetCellProps {
  budget: ProjectBudget;
  formatCurrency: (val: number) => string;
}

export function ProjectBudgetCell({ budget, formatCurrency }: ProjectBudgetCellProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [amount, setAmount] = useState('');
  const [warn, setWarn] = useState('');
  const update = useUpdateProjectBudget();

  const handleOpenChange = (next: boolean) => {
    if (next) {
      setAmount(budget.monthlyBudget === null ? '' : String(budget.monthlyBudget));
      setWarn(String(budget.warnPercent));
    }
    setOpen(next);
  };

  const parsedAmount = amount.trim() === '' ? null : Number(amount);
  const parsedWarn = warn.trim() === '' ? null : Number(warn);
  const amountValid = parsedAmount === null || (Number.isFinite(parsedAmount) && parsedAmount >= 0);
  const warnValid = parsedWarn === null || (Number.isInteger(parsedWarn) && parsedWarn >= 1 && parsedWarn <= 100);

  const handleSave = () => {
    update.mutate(
      {
        projectID: budget.projectID,
        monthlyBudget: parsedAmount,
        // 空白 -> null -> 后端恢复默认 80
        warnPercent: parsedWarn,
      },
      { onSuccess: () => setOpen(false) }
    );
  };

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <Button variant='ghost' size='sm' className='-mr-2 h-8 px-2 font-normal'>
          {budget.monthlyBudget === null ? (
            <span className='text-muted-foreground'>{t('projects.budget.unset')}</span>
          ) : (
            formatCurrency(budget.monthlyBudget)
          )}
        </Button>
      </PopoverTrigger>
      <PopoverContent align='end' className='w-64 space-y-3'>
        <div className='space-y-1'>
          <Label>{t('projects.budget.budget')}</Label>
          <Input
            type='number'
            min={0}
            step='0.01'
            value={amount}
            placeholder={t('projects.budget.amountPlaceholder')}
            onChange={(e) => setAmount(e.target.value)}
          />
        </div>
        <div className='space-y-1'>
          <Label>{t('projects.budget.warnPercent')}</Label>
          <Input
            type='number'
            min={1}
            max={100}
            step={1}
            value={warn}
            placeholder={t('projects.budget.warnPlaceholder')}
            onChange={(e) => setWarn(e.target.value)}
          />
        </div>
        <div className='flex justify-end gap-2'>
          <Button variant='outline' size='sm' onClick={() => setOpen(false)}>
            {t('common.buttons.cancel')}
          </Button>
          <Button size='sm' disabled={!amountValid || !warnValid || update.isPending} onClick={handleSave}>
            {t('common.buttons.save')}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
