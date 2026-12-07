// 职责: 会话列表的列显示菜单，让默认隐藏的每轮费用、每轮 token 可以打开后排序。
// 关联文件:
//   frontend/src/features/threads/components/data-table-toolbar.tsx
//   frontend/src/features/threads/components/threads-columns.tsx
//   frontend/src/locales/en/threads.json
//   frontend/src/locales/zh-CN/threads.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md

import { MixerHorizontalIcon } from '@radix-ui/react-icons';
import { Table } from '@tanstack/react-table';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';

interface DataTableViewOptionsProps<TData> {
  table: Table<TData>;
}

const COLUMN_LABEL_KEYS: Record<string, string> = {
  threadID: 'threads.columns.threadId',
  firstUserQuery: 'threads.columns.firstUserQuery',
  traceCount: 'threads.columns.traceCount',
  userTurnCount: 'threads.consumption.columns.turnsNoDays',
  totalTokens: 'threads.consumption.columns.tokensNoDays',
  totalCost: 'threads.consumption.columns.costNoDays',
  costPerTurn: 'threads.consumption.columns.costPerTurn',
  tokensPerTurn: 'threads.consumption.columns.tokensPerTurn',
  highConsumption: 'threads.consumption.columns.flag',
  createdAt: 'common.columns.createdAt',
  details: 'threads.columns.details',
};

export function DataTableViewOptions<TData>({ table }: DataTableViewOptionsProps<TData>) {
  const { t } = useTranslation();

  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button variant='outline' size='sm' className='ml-auto hidden h-8 lg:flex'>
          <MixerHorizontalIcon className='mr-2 h-4 w-4' />
          {t('common.view')}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align='end' className='w-[180px]'>
        <DropdownMenuLabel>{t('common.toggleColumns')}</DropdownMenuLabel>
        <DropdownMenuSeparator />
        {table
          .getAllColumns()
          .filter((column) => column.getCanHide())
          .map((column) => (
            <DropdownMenuCheckboxItem
              key={column.id}
              checked={column.getIsVisible()}
              onCheckedChange={(value) => column.toggleVisibility(!!value)}
            >
              {COLUMN_LABEL_KEYS[column.id] ? t(COLUMN_LABEL_KEYS[column.id]) : column.id}
            </DropdownMenuCheckboxItem>
          ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
