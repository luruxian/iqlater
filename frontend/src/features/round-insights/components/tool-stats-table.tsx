// 职责: 展示一轮内按工具名汇总的统计表（调用次数、确定/推测失败、未知、运行中、上报的真实耗时）。
// 关联文件:
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/data/format.ts
//   frontend/src/features/round-insights/components/round-detail-page.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   wallTimeMs 为 null 表示客户端没有上报真实耗时，显示 '-'，不显示 0；推测失败单独成列，不并入确定失败。

import { useTranslation } from 'react-i18next';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { formatDurationMs } from '../data/format';
import type { RoundToolStat } from '../data/schema';

export function ToolStatsTable({ stats }: { stats: RoundToolStat[] }) {
  const { t } = useTranslation();

  return (
    <Card>
      <CardHeader>
        <CardTitle className='text-base'>{t('roundInsights.toolStats.title')}</CardTitle>
        <CardDescription>{t('roundInsights.toolStats.subtitle')}</CardDescription>
      </CardHeader>
      <CardContent>
        {stats.length === 0 ? (
          <p className='text-muted-foreground py-4 text-center text-sm'>{t('roundInsights.toolStats.empty')}</p>
        ) : (
          <div className='overflow-x-auto'>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('roundInsights.toolStats.name')}</TableHead>
                  <TableHead className='text-right'>{t('roundInsights.toolStats.calls')}</TableHead>
                  <TableHead className='text-right'>{t('roundInsights.toolStats.certainFailures')}</TableHead>
                  <TableHead className='text-right'>{t('roundInsights.toolStats.inferredFailures')}</TableHead>
                  <TableHead className='text-right'>{t('roundInsights.toolStats.unknown')}</TableHead>
                  <TableHead className='text-right'>{t('roundInsights.toolStats.running')}</TableHead>
                  <TableHead className='text-right'>{t('roundInsights.toolStats.wallTime')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {stats.map((stat) => (
                  <TableRow key={stat.name}>
                    <TableCell className='font-mono text-xs'>{stat.name}</TableCell>
                    <TableCell className='text-right'>{stat.calls}</TableCell>
                    <TableCell className='text-right'>{stat.certainFailures}</TableCell>
                    <TableCell className='text-right'>{stat.inferredFailures}</TableCell>
                    <TableCell className='text-right'>{stat.unknown}</TableCell>
                    <TableCell className='text-right'>{stat.running}</TableCell>
                    <TableCell className='text-right font-mono text-xs'>{formatDurationMs(stat.wallTimeMs)}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
