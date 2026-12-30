// 职责: Token 诊断设置的表单、测试结果、今日用量和费用展示；不含设置的读写请求，由 ai-advisor-settings.tsx 提供数据和动作。
// 关联文件:
//   frontend/src/features/token-diagnosis-settings/components/ai-advisor-settings.tsx
//   frontend/src/features/token-diagnosis-settings/data/ai-advisor-form.ts
//   frontend/src/features/token-diagnosis-settings/data/ai-advisor.ts
//   frontend/src/locales/en/system.json
//   frontend/src/locales/zh-CN/system.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   清空已保存建议不可撤销：必须先弹确认，确认后才调用；保存、测试和清空互相禁用，成功提示条数，失败只提示通用错误。
//   测试连接会刷新今日用量；只有设置本身变化时才重置表单，否则会丢掉尚未保存的修改。
//   已保存的渠道可能已停用或删除，不在可选列表里，此时必须显示原因，不能显示成“未选择”。
'use client';

import React, { useEffect, useMemo, useRef, useState } from 'react';
import { ChevronRight, Loader2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from '@/components/ui/alert-dialog';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader } from '@/components/ui/card';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Separator } from '@/components/ui/separator';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { useGeneralSettings } from '@/features/system/data/system';
import {
  buildInput,
  costLabel,
  type ChannelOption,
  type Cost,
  type UpdateInput,
  formatLatency,
  normalizePurgeCount,
  NUMBER_FIELDS,
  NUMBER_RANGES,
  PROMPT_SUFFIX_MAX,
  selectChannel,
  selectModel,
  toFormValues,
  validateForm,
  type FormErrors,
  type FormValues,
  type NumberField,
} from '../data/ai-advisor-form';
import type { AIAdvisorSettings as SettingsData, AIAdvisorTestResult } from '../data/ai-advisor';

const UNITS: Record<NumberField, string> = {
  contextWindow: 'tokens',
  maxOutputTokens: 'tokens',
  inputBudgetPercent: 'percent',
  timeoutSeconds: 'seconds',
  concurrency: 'calls',
  minRequests: 'requests',
  minInputTokens: 'tokens',
  regenerateMinutes: 'minutes',
};

const ADVANCED_NUMBERS = NUMBER_FIELDS.filter((name) => name !== 'contextWindow');

const PROBLEMS = ['channel_missing', 'channel_disabled', 'model_missing'];

const fmt = (n: number) => n.toLocaleString('en-US');

function FieldError({ id, error, field }: { id: string; error?: string; field: string }) {
  const { t } = useTranslation();
  if (!error) return null;
  const range = field in NUMBER_RANGES ? NUMBER_RANGES[field as NumberField] : undefined;
  return (
    <div id={`${id}-error`} role='alert' className='text-destructive text-sm' data-field-error={field}>
      {t(`system.aiAdvisor.errors.${error}`, { min: range ? fmt(range.min) : '', max: range ? fmt(range.max) : '' })}
    </div>
  );
}

function CostTile({ name, cost }: { name: 'today' | 'last30Days'; cost: Cost }) {
  const { t, i18n } = useTranslation();
  const { data: general } = useGeneralSettings();
  const unpriced = costLabel(cost) === 'unpriced';
  return (
    <div className='bg-muted/40 rounded-lg px-3 py-2' data-cost={name}>
      <dt className='text-muted-foreground text-xs'>{t(`system.aiAdvisor.cost.${name}`)}</dt>
      <dd className='text-lg font-semibold tabular-nums'>
        {unpriced
          ? t('system.aiAdvisor.cost.unpriced')
          : t('currencies.format', {
              val: cost.cost,
              currency: general?.currencyCode || 'USD',
              locale: i18n.language.startsWith('zh') ? 'zh-CN' : 'en-US',
              minimumFractionDigits: 2,
              maximumFractionDigits: 4,
            })}
      </dd>
      {!unpriced && cost.unpricedCalls > 0 && (
        <dd className='text-muted-foreground text-xs'>{t('system.aiAdvisor.cost.unpricedCalls', { count: cost.unpricedCalls })}</dd>
      )}
    </div>
  );
}

function Usage({ settings }: { settings: SettingsData }) {
  const { t } = useTranslation();
  const { usage } = settings;
  const rows: [string, string][] = [
    ['calls', fmt(usage.callsToday)],
    ['cacheHits', fmt(usage.cacheHitsToday)],
    ['failures', fmt(usage.failuresToday)],
    ['tokens', t('system.aiAdvisor.usage.tokensValue', { prompt: fmt(usage.promptTokens), completion: fmt(usage.completionTokens) })],
    ['latency', usage.callsToday > 0 ? formatLatency(usage.avgLatencyMs) : '—'],
  ];
  return (
    <section className='space-y-3' data-testid='ai-advisor-usage'>
      <div>
        <h3 className='text-base font-semibold'>{t('system.aiAdvisor.usage.title')}</h3>
        <p className='text-muted-foreground text-sm'>{t('system.aiAdvisor.usage.description')}</p>
      </div>
      <dl className='grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4'>
        {rows.map(([key, value]) => (
          <div key={key} className='bg-muted/40 rounded-lg px-3 py-2'>
            <dt className='text-muted-foreground text-xs'>{t(`system.aiAdvisor.usage.${key}`)}</dt>
            <dd className='text-lg font-semibold tabular-nums'>{value}</dd>
          </div>
        ))}
        <CostTile name='today' cost={settings.costToday} />
        <CostTile name='last30Days' cost={settings.costLast30Days} />
      </dl>
      <div className='text-sm'>
        <span className='text-muted-foreground'>{t('system.aiAdvisor.usage.lastError')}</span>{' '}
        <span className='[overflow-wrap:anywhere]' data-testid='ai-advisor-last-error'>
          {usage.lastError || t('system.aiAdvisor.usage.none')}
        </span>
      </div>
    </section>
  );
}

function TestResult({ result }: { result: AIAdvisorTestResult }) {
  const { t } = useTranslation();
  const ok = result.success && result.outputValid;
  return (
    <div className='bg-muted/40 space-y-2 rounded-lg border p-3 text-sm' data-testid='ai-advisor-test-result' data-ok={ok}>
      <div className='flex flex-wrap items-center gap-2'>
        <Badge variant={result.success ? 'secondary' : 'destructive'}>
          {t(`system.aiAdvisor.test.${result.success ? 'success' : 'failure'}`)}
        </Badge>
        <Badge variant={result.outputValid ? 'secondary' : 'outline'}>
          {t(`system.aiAdvisor.test.${result.outputValid ? 'outputValid' : 'outputInvalid'}`)}
        </Badge>
      </div>
      <dl className='grid grid-cols-3 gap-3'>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('system.aiAdvisor.test.latency')}</dt>
          <dd className='tabular-nums'>{formatLatency(result.latencyMs)}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('system.aiAdvisor.test.promptTokens')}</dt>
          <dd className='tabular-nums'>{fmt(result.promptTokens)}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('system.aiAdvisor.test.completionTokens')}</dt>
          <dd className='tabular-nums'>{fmt(result.completionTokens)}</dd>
        </div>
      </dl>
      {result.message && (
        <p className='text-muted-foreground [overflow-wrap:anywhere]'>
          {PROBLEMS.includes(result.message) ? t(`system.aiAdvisor.problem.${result.message}`) : result.message}
        </p>
      )}
    </div>
  );
}

type ViewProps = {
  settings: SettingsData;
  channels: ChannelOption[];
  saving: boolean;
  testing: boolean;
  testResult?: AIAdvisorTestResult;
  onSave: (input: Partial<UpdateInput>) => Promise<unknown>;
  onTest: () => void;
  /** Deletes every saved advice entry and resolves to the number deleted. */
  onPurge: () => Promise<number>;
};

type FormProps = Omit<ViewProps, 'onPurge'> & { locked: boolean };

function Form({ settings, channels, saving, testing, testResult, onSave, onTest, locked }: FormProps) {
  const { t } = useTranslation();
  const [values, setValues] = useState<FormValues>(() => toFormValues(settings));
  const [errors, setErrors] = useState<FormErrors>({});
  const [submitted, setSubmitted] = useState(false);
  const [advanced, setAdvanced] = useState(false);

  // Usage changes after every test; reset the form only when the saved settings themselves changed.
  const saved = useMemo(() => JSON.stringify(toFormValues(settings)), [settings]);
  const lastSaved = useRef(saved);
  useEffect(() => {
    const next: FormValues = JSON.parse(saved);
    const before: FormValues = JSON.parse(lastSaved.current);
    lastSaved.current = saved;
    // The switch saves itself, so it must not drop the other unsaved edits.
    if (before.enabled !== next.enabled && JSON.stringify({ ...before, enabled: next.enabled }) === saved) {
      setValues((current) => ({ ...current, enabled: next.enabled }));
      return;
    }
    setValues(next);
    setErrors({});
    setSubmitted(false);
  }, [saved]);

  const apply = (next: FormValues) => {
    setValues(next);
    if (submitted) setErrors(validateForm(next));
  };
  const change = <K extends keyof FormValues>(name: K, value: FormValues[K]) => apply({ ...values, [name]: value });

  const check = (next: FormValues) => {
    const found = validateForm(next);
    setErrors(found);
    setSubmitted(true);
    // An error inside the collapsed section would otherwise be invisible.
    if (ADVANCED_NUMBERS.some((name) => found[name]) || found.promptSuffix) setAdvanced(true);
    return Object.keys(found).length === 0;
  };

  // Switching on saves the whole form, so that the choices on the page are the ones that get enabled. Switching off
  // saves nothing else and needs no valid form.
  const toggle = async (enabled: boolean) => {
    const next = { ...values, enabled };
    if (enabled && !check(next)) return;
    setValues(next);
    try {
      await onSave(enabled ? buildInput(next) : { enabled });
    } catch {
      // The mutation's onError already shows the message.
      setValues((current) => ({ ...current, enabled: !enabled }));
    }
  };

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!check(values)) return;
    try {
      await onSave(buildInput(values));
    } catch {
      // The mutation's onError already shows the message.
    }
  };

  const channel = channels.find((c) => c.id === values.channelID);
  const model = channel?.models.find((m) => m.model === values.model);
  // The problem describes the saved choice, so it disappears once another one is picked.
  const problem = values.channelID === (settings.channelID ?? '') && values.model === settings.model ? settings.problem : '';
  const err = (name: keyof FormValues) => errors[name];

  const numberInput = (name: NumberField) => {
    const id = `ai-advisor-${name}`;
    return (
      <div className='space-y-2'>
        <Label htmlFor={id}>{t(`system.aiAdvisor.${name}.label`)}</Label>
        <div className='flex items-center gap-2'>
          <Input
            id={id}
            type='number'
            inputMode='numeric'
            step='1'
            className='w-44'
            value={values[name]}
            aria-invalid={!!err(name)}
            aria-describedby={err(name) ? `${id}-error` : undefined}
            onChange={(e) => change(name, e.target.value)}
          />
          <span className='text-muted-foreground text-sm'>{t(`system.aiAdvisor.units.${UNITS[name]}`)}</span>
        </div>
        <div className='text-muted-foreground text-xs'>{t(`system.aiAdvisor.${name}.description`)}</div>
        <FieldError id={id} field={name} error={err(name)} />
      </div>
    );
  };

  return (
    <form onSubmit={submit} noValidate className='space-y-6' data-testid='ai-advisor-form'>
      <div className='flex items-center justify-between gap-4'>
        <div className='space-y-0.5'>
          <Label htmlFor='ai-advisor-enabled' className='text-base'>
            {t('system.aiAdvisor.enabled.label')}
          </Label>
          <div className='text-muted-foreground text-sm'>{t('system.aiAdvisor.enabled.description')}</div>
        </div>
        <Switch
          id='ai-advisor-enabled'
          checked={values.enabled}
          disabled={saving || testing || locked}
          onCheckedChange={(v) => void toggle(v)}
        />
      </div>

      <Separator />

      <div className='grid gap-x-8 gap-y-6 sm:grid-cols-2'>
        <div className='space-y-2'>
          <Label htmlFor='ai-advisor-channelID'>{t('system.aiAdvisor.channel.label')}</Label>
          <Select value={channel ? values.channelID : ''} onValueChange={(id) => id && apply(selectChannel(values, id))}>
            <SelectTrigger
              id='ai-advisor-channelID'
              className='w-full'
              aria-invalid={!!err('channelID') || !!problem}
              aria-describedby={err('channelID') ? 'ai-advisor-channelID-error' : undefined}
            >
              <SelectValue placeholder={t(`system.aiAdvisor.channel.${values.channelID ? 'unavailable' : 'placeholder'}`)} />
            </SelectTrigger>
            <SelectContent>
              {channels.map((c) => (
                <SelectItem key={c.id} value={c.id}>
                  {c.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <div className='text-muted-foreground text-xs'>{t(`system.aiAdvisor.channel.${channels.length ? 'description' : 'empty'}`)}</div>
          {problem && (
            <div role='alert' className='text-destructive text-sm' data-testid='ai-advisor-problem'>
              {t(`system.aiAdvisor.problem.${problem}`)}
            </div>
          )}
          <FieldError id='ai-advisor-channelID' field='channelID' error={err('channelID')} />
        </div>

        <div className='space-y-2'>
          <Label htmlFor='ai-advisor-model'>{t('system.aiAdvisor.model.label')}</Label>
          <Select
            value={model ? values.model : ''}
            disabled={!channel}
            onValueChange={(name) => {
              const option = channel?.models.find((m) => m.model === name);
              if (option) apply(selectModel(values, option));
            }}
          >
            <SelectTrigger
              id='ai-advisor-model'
              className='w-full'
              aria-invalid={!!err('model')}
              aria-describedby={err('model') ? 'ai-advisor-model-error' : undefined}
            >
              <SelectValue placeholder={values.model || t('system.aiAdvisor.model.placeholder')} />
            </SelectTrigger>
            <SelectContent>
              {channel?.models.map((m) => (
                <SelectItem key={m.model} value={m.model}>
                  {m.model}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {model && (
            <div className={model.priced ? 'text-muted-foreground text-xs' : 'text-destructive text-xs'} data-testid='ai-advisor-price'>
              {t(`system.aiAdvisor.model.${model.priced ? 'priced' : 'unpriced'}`)}
            </div>
          )}
          <FieldError id='ai-advisor-model' field='model' error={err('model')} />
        </div>

        {numberInput('contextWindow')}
      </div>

      <Collapsible open={advanced} onOpenChange={setAdvanced}>
        <CollapsibleTrigger asChild>
          <Button type='button' variant='ghost' size='sm' className='-ml-3' data-testid='ai-advisor-advanced'>
            <ChevronRight className={advanced ? 'size-4 rotate-90 transition-transform' : 'size-4 transition-transform'} />
            {t('system.aiAdvisor.advanced')}
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent className='space-y-6 pt-4'>
          <div className='grid gap-x-8 gap-y-6 sm:grid-cols-2'>
            {ADVANCED_NUMBERS.map((name) => (
              <React.Fragment key={name}>{numberInput(name)}</React.Fragment>
            ))}
          </div>

          <Separator />

          <div className='flex items-center justify-between gap-4'>
            <div className='space-y-0.5'>
              <Label htmlFor='ai-advisor-sendNames' className='text-base'>
                {t('system.aiAdvisor.sendNames.label')}
              </Label>
              <div className='text-muted-foreground text-sm'>{t('system.aiAdvisor.sendNames.description')}</div>
            </div>
            <Switch id='ai-advisor-sendNames' checked={values.sendNames} onCheckedChange={(v) => change('sendNames', v)} />
          </div>

          <div className='space-y-2'>
            <Label htmlFor='ai-advisor-promptSuffix'>{t('system.aiAdvisor.promptSuffix.label')}</Label>
            <Textarea
              id='ai-advisor-promptSuffix'
              rows={4}
              value={values.promptSuffix}
              aria-invalid={!!err('promptSuffix')}
              aria-describedby={err('promptSuffix') ? 'ai-advisor-promptSuffix-error' : undefined}
              onChange={(e) => change('promptSuffix', e.target.value)}
            />
            <div className='text-muted-foreground text-xs'>
              {t('system.aiAdvisor.promptSuffix.description', { max: fmt(PROMPT_SUFFIX_MAX) })} ({[...values.promptSuffix.trim()].length} / {fmt(PROMPT_SUFFIX_MAX)})
            </div>
            <FieldError id='ai-advisor-promptSuffix' field='promptSuffix' error={err('promptSuffix')} />
          </div>
        </CollapsibleContent>
      </Collapsible>

      <Separator />

      <div className='space-y-3'>
        <div className='flex flex-wrap items-center justify-end gap-2'>
          <span className='text-muted-foreground mr-auto text-xs'>{t('system.aiAdvisor.test.hint')}</span>
          <Button type='button' variant='outline' disabled={testing || saving || locked} onClick={onTest} data-testid='ai-advisor-test'>
            {testing && <Loader2 className='h-4 w-4 animate-spin' />}
            {t('system.aiAdvisor.test.button')}
          </Button>
          <Button type='submit' disabled={saving || testing || locked} className='min-w-24' data-testid='ai-advisor-save'>
            {saving ? <Loader2 className='h-4 w-4 animate-spin' /> : t('common.buttons.save')}
          </Button>
        </div>
        {testResult && <TestResult result={testResult} />}
      </div>
    </form>
  );
}

function DangerZone({ disabled, onPurge, onBusy }: { disabled: boolean; onPurge: () => Promise<number>; onBusy: (busy: boolean) => void }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const confirm = async (event: React.MouseEvent) => {
    // Keep the dialog open while the request runs; it closes below.
    event.preventDefault();
    setBusy(true);
    onBusy(true);
    try {
      const count = normalizePurgeCount(await onPurge());
      toast.success(t('system.aiAdvisor.purge.done', { count }));
    } catch {
      toast.error(t('common.errors.systemUpdateFailed'));
    } finally {
      setBusy(false);
      onBusy(false);
      setOpen(false);
    }
  };
  return (
    <section className='border-destructive/40 space-y-3 rounded-lg border p-4' data-testid='ai-advisor-danger'>
      <div>
        <h3 className='text-destructive text-base font-semibold'>{t('system.aiAdvisor.purge.zoneTitle')}</h3>
        <p className='text-muted-foreground text-sm'>{t('system.aiAdvisor.retention.note')}</p>
      </div>
      <AlertDialog open={open} onOpenChange={(next) => !busy && setOpen(next)}>
        <AlertDialogTrigger asChild>
          <Button type='button' variant='destructive' disabled={disabled || busy} data-testid='ai-advisor-purge'>
            {busy && <Loader2 className='h-4 w-4 animate-spin' />}
            {t('system.aiAdvisor.purge.button')}
          </Button>
        </AlertDialogTrigger>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('system.aiAdvisor.purge.title')}</AlertDialogTitle>
            <AlertDialogDescription>{t('system.aiAdvisor.purge.description')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>{t('common.buttons.cancel')}</AlertDialogCancel>
            <AlertDialogAction disabled={busy} onClick={confirm} data-testid='ai-advisor-purge-confirm'>
              {t('system.aiAdvisor.purge.confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}

export function AIAdvisorView({ onPurge, ...props }: ViewProps) {
  const { t } = useTranslation();
  const [purging, setPurging] = useState(false);
  return (
    <Card>
      <CardHeader>
        <CardDescription>{t('system.aiAdvisor.description')}</CardDescription>
      </CardHeader>
      <CardContent className='space-y-8'>
        <Form {...props} locked={purging} />
        <Separator />
        <Usage settings={props.settings} />
        <DangerZone disabled={props.saving || props.testing} onPurge={onPurge} onBusy={setPurging} />
      </CardContent>
    </Card>
  );
}
