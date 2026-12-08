// 职责: 成员月预算单元格，可编辑时点击进入行内编辑，回车或失焦保存，Esc 取消，清空即取消预算；不可编辑时只读展示金额。
// 关联文件:
//   frontend/src/features/usage-statistics/data/member-budgets.ts
//   frontend/src/locales/en/base.json
//   frontend/src/locales/zh-CN/base.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   Esc 取消后输入框随即卸载并触发失焦，必须用 ref 标记跳过这次保存。

import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { Input } from '@/components/ui/input';
import { useUpdateProjectMemberBudget } from '../data/member-budgets';

interface BudgetCellProps {
  userId: string;
  monthlyBudget: number | null;
  editable: boolean;
  formatCurrency: (val: number) => string;
}

export function BudgetCell({ userId, monthlyBudget, editable, formatCurrency }: BudgetCellProps) {
  const { t } = useTranslation();
  const update = useUpdateProjectMemberBudget();
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');
  const skipCommit = useRef(false);
  const inputRef = useRef<HTMLInputElement>(null);

  if (!editable) {
    // Read-only: members see their own budget; rows without budget data show a dash.
    return monthlyBudget === null ? (
      <span className='text-muted-foreground'>—</span>
    ) : (
      <span className='px-2 py-1 font-mono text-sm'>{formatCurrency(monthlyBudget)}</span>
    );
  }

  const startEdit = () => {
    skipCommit.current = false;
    setDraft(monthlyBudget === null ? '' : String(monthlyBudget));
    setEditing(true);
  };

  const commit = () => {
    if (skipCommit.current) return;
    // type=number reports unparseable input (e.g. "1e", "-") as an empty value.
    if (inputRef.current?.validity.badInput) {
      toast.error(t('usageStats.budget.invalid'));
      return;
    }
    skipCommit.current = true;
    const text = draft.trim();
    let next: number | null = null;
    if (text !== '') {
      next = Number(text);
      if (!Number.isFinite(next) || next < 0) {
        toast.error(t('usageStats.budget.invalid'));
        skipCommit.current = false;
        return;
      }
    }
    setEditing(false);
    if (next !== monthlyBudget) {
      update.mutate({ userID: userId, monthlyBudget: next });
    }
  };

  if (editing) {
    return (
      <Input
        ref={inputRef}
        autoFocus
        type='number'
        min={0}
        step={0.01}
        value={draft}
        disabled={update.isPending}
        className='ml-auto h-8 w-28 text-right font-mono'
        onChange={(e) => setDraft(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            commit();
          } else if (e.key === 'Escape') {
            skipCommit.current = true;
            setEditing(false);
          }
        }}
      />
    );
  }

  return (
    <button
      type='button'
      className='hover:bg-accent rounded px-2 py-1 font-mono text-sm'
      onClick={startEdit}
    >
      {monthlyBudget === null ? t('usageStats.budget.unset') : formatCurrency(monthlyBudget)}
    </button>
  );
}
