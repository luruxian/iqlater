// 职责: 调用时间线右侧的详情面板：概览、尝试明细（含失败原因）、工具与结果。
// 关联文件:
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/data/failures.ts
//   frontend/src/features/round-insights/components/tool-outcome-badge.tsx
//   frontend/src/features/round-insights/hooks/use-format-cost.ts
//   frontend/src/locales/en/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   所有可空数字为 null 时显示 '-'（未知），Token 全部未知时给出“没有用量记录”说明，不显示 0。
//   失败消息由后端脱敏并截断，这里只作为纯文本展示；不展示任何消息正文。
//   工具 wallTimeMs 只有客户端上报时才有值，否则 '-'。

import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { failureClassLabelKey, toolOutcomeTone } from '../data/failures';
import { formatClockTime, formatDurationMs, formatTokenCount } from '../data/format';
import type { RoundAttempt, RoundCall, RoundFailure } from '../data/schema';
import { useFormatCost } from '../hooks/use-format-cost';
import { ToolOutcomeBadge } from './tool-outcome-badge';

const KNOWN_STATUSES = ['completed', 'failed', 'canceled', 'processing', 'pending'];

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className='flex items-baseline justify-between gap-3 border-b py-1.5 text-sm last:border-b-0'>
      <span className='text-muted-foreground shrink-0'>{label}</span>
      <span className='min-w-0 text-right font-mono text-xs break-words'>{children}</span>
    </div>
  );
}

function useStatusLabel() {
  const { t } = useTranslation();
  return (status: string) => (KNOWN_STATUSES.includes(status) ? t(`roundInsights.status.${status}`) : status);
}

function FailureText({ failure }: { failure: RoundFailure }) {
  const { t } = useTranslation();

  return (
    <div className='space-y-0.5 text-right'>
      <div>
        {t(failureClassLabelKey(failure.layer, failure.class))}
        {failure.statusCode != null && ` · ${failure.statusCode}`}
      </div>
      {failure.message && <div className='text-muted-foreground font-sans text-xs break-words'>{failure.message}</div>}
    </div>
  );
}

function OverviewTab({ call }: { call: RoundCall }) {
  const { t } = useTranslation();
  const formatCost = useFormatCost();
  const statusLabel = useStatusLabel();
  const usageUnknown = call.inputTokens == null && call.cachedTokens == null && call.outputTokens == null && call.reasoningTokens == null;

  return (
    <div>
      <Field label={t('roundInsights.panel.model')}>{call.modelID}</Field>
      <Field label={t('roundInsights.panel.status')}>{statusLabel(call.status)}</Field>
      <Field label={t('roundInsights.panel.stream')}>{call.stream ? t('roundInsights.yes') : t('roundInsights.no')}</Field>
      <Field label={t('roundInsights.panel.startEnd')}>
        {formatClockTime(call.startedAt)} → {formatClockTime(call.endedAt)}
      </Field>
      <Field label={t('roundInsights.panel.firstToken')}>{formatDurationMs(call.firstTokenMs)}</Field>
      <Field label={t('roundInsights.panel.duration')}>{formatDurationMs(call.durationMs)}</Field>
      <Field label={t('roundInsights.panel.inputTokens')}>{formatTokenCount(call.inputTokens)}</Field>
      <Field label={t('roundInsights.panel.cachedTokens')}>{formatTokenCount(call.cachedTokens)}</Field>
      <Field label={t('roundInsights.panel.outputTokens')}>{formatTokenCount(call.outputTokens)}</Field>
      <Field label={t('roundInsights.panel.reasoningTokens')}>{formatTokenCount(call.reasoningTokens)}</Field>
      <Field label={t('roundInsights.panel.cost')}>{formatCost(call.cost)}</Field>
      <Field label={t('roundInsights.panel.gapBefore')}>{formatDurationMs(call.gapBeforeMs)}</Field>
      {call.failure && (
        <Field label={t('roundInsights.panel.failure')}>
          <FailureText failure={call.failure} />
        </Field>
      )}
      {usageUnknown && <p className='text-muted-foreground mt-2 text-xs'>{t('roundInsights.panel.usageUnknown')}</p>}
    </div>
  );
}

function AttemptsTab({ attempts }: { attempts: RoundAttempt[] }) {
  const { t } = useTranslation();
  const statusLabel = useStatusLabel();

  if (attempts.length === 0) {
    return <p className='text-muted-foreground py-4 text-center text-sm'>{t('roundInsights.attempts.empty')}</p>;
  }

  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t('roundInsights.attempts.number')}</TableHead>
          <TableHead>{t('roundInsights.attempts.status')}</TableHead>
          <TableHead>{t('roundInsights.attempts.statusCode')}</TableHead>
          <TableHead className='text-right'>{t('roundInsights.attempts.duration')}</TableHead>
          <TableHead>{t('roundInsights.attempts.failure')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {attempts.map((attempt) => {
          const failedAttempt = attempt.status !== 'completed';
          return (
            <TableRow key={attempt.number}>
              <TableCell>{attempt.number}</TableCell>
              <TableCell className={failedAttempt ? 'font-medium text-red-600 dark:text-red-400' : undefined}>{statusLabel(attempt.status)}</TableCell>
              <TableCell className='font-mono text-xs'>{attempt.statusCode ?? '-'}</TableCell>
              <TableCell className='text-right font-mono text-xs'>{formatDurationMs(attempt.durationMs)}</TableCell>
              <TableCell className='max-w-[12rem] whitespace-normal'>
                {attempt.failure ? <FailureText failure={attempt.failure} /> : <span className='text-muted-foreground'>-</span>}
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}

function ToolsTab({ tools }: { tools: RoundCall['tools'] }) {
  const { t } = useTranslation();

  if (tools.length === 0) {
    return <p className='text-muted-foreground py-4 text-center text-sm'>{t('roundInsights.tools.empty')}</p>;
  }

  const confidenceLabel = (confidence: string) =>
    confidence === 'certain' || confidence === 'inferred' ? t(`roundInsights.tools.confidence.${confidence}`) : t('roundInsights.tools.confidence.none');

  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t('roundInsights.tools.name')}</TableHead>
          <TableHead>{t('roundInsights.tools.outcomeColumn')}</TableHead>
          <TableHead>{t('roundInsights.tools.confidenceColumn')}</TableHead>
          <TableHead>{t('roundInsights.tools.exitCode')}</TableHead>
          <TableHead className='text-right'>{t('roundInsights.tools.wallTime')}</TableHead>
          <TableHead className='text-right'>{t('roundInsights.tools.resultSize')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {tools.map((tool, index) => (
          <TableRow key={`${tool.name}-${index}`}>
            <TableCell className='font-mono text-xs'>{tool.name}</TableCell>
            <TableCell>
              <ToolOutcomeBadge tone={toolOutcomeTone(tool.outcome, tool.confidence)} />
            </TableCell>
            <TableCell>{confidenceLabel(tool.confidence)}</TableCell>
            <TableCell className='font-mono text-xs'>{tool.exitCode ?? '-'}</TableCell>
            <TableCell className='text-right font-mono text-xs'>{formatDurationMs(tool.wallTimeMs)}</TableCell>
            <TableCell className='text-right text-xs'>{t('roundInsights.tools.resultChars', { count: tool.resultChars })}</TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

export function CallDetailPanel({ call }: { call: RoundCall | null }) {
  const { t } = useTranslation();

  if (!call) {
    return (
      <Card>
        <CardContent>
          <p className='text-muted-foreground py-8 text-center text-sm'>{t('roundInsights.panel.empty')}</p>
        </CardContent>
      </Card>
    );
  }

  return (
    // 切换调用时重置页签，避免停留在上一次调用的页签上。
    <Card key={call.requestID}>
      <CardHeader>
        <CardTitle className='text-base'>{t('roundInsights.panel.title', { seq: call.seq })}</CardTitle>
      </CardHeader>
      <CardContent>
        <Tabs defaultValue='overview'>
          <TabsList>
            <TabsTrigger value='overview'>{t('roundInsights.panel.tabOverview')}</TabsTrigger>
            <TabsTrigger value='attempts'>{t('roundInsights.panel.tabAttempts', { count: call.attempts.length })}</TabsTrigger>
            <TabsTrigger value='tools'>{t('roundInsights.panel.tabTools', { count: call.tools.length })}</TabsTrigger>
          </TabsList>
          <TabsContent value='overview'>
            <OverviewTab call={call} />
          </TabsContent>
          <TabsContent value='attempts'>
            <div className='overflow-x-auto'>
              <AttemptsTab attempts={call.attempts} />
            </div>
          </TabsContent>
          <TabsContent value='tools'>
            <div className='overflow-x-auto'>
              <ToolsTab tools={call.tools} />
            </div>
          </TabsContent>
        </Tabs>
      </CardContent>
    </Card>
  );
}
