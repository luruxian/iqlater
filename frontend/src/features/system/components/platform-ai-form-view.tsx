// 职责: 平台 AI 分析设置的表单、测试结果和今日用量展示；不含网络请求，由 platform-ai-settings.tsx 提供数据和动作。
// 关联文件:
//   frontend/src/features/system/components/platform-ai-settings.tsx
//   frontend/src/features/system/data/platform-ai-form.ts
//   frontend/src/features/system/data/platform-ai.ts
//   frontend/src/locales/en/system.json
//   frontend/src/locales/zh-CN/system.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   清空已保存建议不可撤销：必须先弹确认，确认后才调用；保存、测试和清空互相禁用，成功提示条数，失败只提示通用错误。
//   API 密钥只写，界面只显示“已配置（不可查看）”；密钥输入框用密码框，保存后立即清空本地状态。
//   keyStorageReady 为 false 时警告并禁用密钥输入。测试连接使用服务端已保存的设置，提交前校验错误显示在字段旁。
'use client';

import React, { useCallback, useEffect, useState } from 'react';
import { IconAlertTriangle } from '@tabler/icons-react';
import { Loader2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { Alert, AlertDescription } from '@/components/ui/alert';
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
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Separator } from '@/components/ui/separator';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import {
  buildInput,
  type UpdateInput,
  formatLatency,
  normalizePurgeCount,
  NUMBER_FIELDS,
  NUMBER_RANGES,
  PROMPT_SUFFIX_MAX,
  toFormValues,
  validateForm,
  type FormErrors,
  type FormValues,
  type NumberField,
} from '../data/platform-ai-form';
import type { PlatformAISettings as SettingsData, PlatformAITestResult } from '../data/platform-ai';

const UNITS: Record<NumberField, string> = {
  contextWindow: 'tokens',
  maxOutputTokens: 'tokens',
  inputBudgetPercent: 'percent',
  timeoutSeconds: 'seconds',
  concurrency: 'calls',
  dailyCallLimit: 'calls',
  dailyTokenLimit: 'tokens',
  minRequests: 'requests',
  minInputTokens: 'tokens',
  regenerateMinutes: 'minutes',
};

const fmt = (n: number) => n.toLocaleString('en-US');

function FieldError({ id, error, field }: { id: string; error?: string; field: string }) {
  const { t } = useTranslation();
  if (!error) return null;
  const range = field in NUMBER_RANGES ? NUMBER_RANGES[field as NumberField] : undefined;
  return (
    <div id={`${id}-error`} role='alert' className='text-destructive text-sm' data-field-error={field}>
      {t(`system.platformAI.errors.${error}`, { min: range ? fmt(range.min) : '', max: range ? fmt(range.max) : '' })}
    </div>
  );
}

function Usage({ usage }: { usage: SettingsData['usage'] }) {
  const { t } = useTranslation();
  const rows: [string, string][] = [
    ['calls', fmt(usage.callsToday)],
    ['cacheHits', fmt(usage.cacheHitsToday)],
    ['failures', fmt(usage.failuresToday)],
    ['tokens', t('system.platformAI.usage.tokensValue', { prompt: fmt(usage.promptTokens), completion: fmt(usage.completionTokens) })],
    ['latency', usage.callsToday > 0 ? formatLatency(usage.avgLatencyMs) : '—'],
  ];
  return (
    <section className='space-y-3' data-testid='platform-ai-usage'>
      <div>
        <h3 className='text-base font-semibold'>{t('system.platformAI.usage.title')}</h3>
        <p className='text-muted-foreground text-sm'>{t('system.platformAI.usage.description')}</p>
      </div>
      <dl className='grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5'>
        {rows.map(([key, value]) => (
          <div key={key} className='bg-muted/40 rounded-lg px-3 py-2'>
            <dt className='text-muted-foreground text-xs'>{t(`system.platformAI.usage.${key}`)}</dt>
            <dd className='text-lg font-semibold tabular-nums'>{value}</dd>
          </div>
        ))}
      </dl>
      <div className='text-sm'>
        <span className='text-muted-foreground'>{t('system.platformAI.usage.lastError')}</span>{' '}
        <span className='[overflow-wrap:anywhere]' data-testid='platform-ai-last-error'>
          {usage.lastError || t('system.platformAI.usage.none')}
        </span>
      </div>
    </section>
  );
}

function TestResult({ result }: { result: PlatformAITestResult }) {
  const { t } = useTranslation();
  const ok = result.success && result.outputValid;
  return (
    <div className='bg-muted/40 space-y-2 rounded-lg border p-3 text-sm' data-testid='platform-ai-test-result' data-ok={ok}>
      <div className='flex flex-wrap items-center gap-2'>
        <Badge variant={result.success ? 'secondary' : 'destructive'}>
          {t(`system.platformAI.test.${result.success ? 'success' : 'failure'}`)}
        </Badge>
        <Badge variant={result.outputValid ? 'secondary' : 'outline'}>
          {t(`system.platformAI.test.${result.outputValid ? 'outputValid' : 'outputInvalid'}`)}
        </Badge>
      </div>
      <dl className='grid grid-cols-3 gap-3'>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('system.platformAI.test.latency')}</dt>
          <dd className='tabular-nums'>{formatLatency(result.latencyMs)}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('system.platformAI.test.promptTokens')}</dt>
          <dd className='tabular-nums'>{fmt(result.promptTokens)}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('system.platformAI.test.completionTokens')}</dt>
          <dd className='tabular-nums'>{fmt(result.completionTokens)}</dd>
        </div>
      </dl>
      {result.message && <p className='text-muted-foreground [overflow-wrap:anywhere]'>{result.message}</p>}
    </div>
  );
}

type ViewProps = {
  settings: SettingsData;
  saving: boolean;
  testing: boolean;
  testResult?: PlatformAITestResult;
  onSave: (input: UpdateInput) => Promise<unknown>;
  onTest: () => void;
  /** Deletes every saved advice entry and resolves to the number deleted. */
  onPurge: () => Promise<number>;
};

type FormProps = Omit<ViewProps, 'onPurge'> & { locked: boolean };

function Form({ settings, saving, testing, testResult, onSave, onTest, locked }: FormProps) {
  const { t } = useTranslation();
  const [values, setValues] = useState<FormValues>(() => toFormValues(settings));
  const [errors, setErrors] = useState<FormErrors>({});
  const [submitted, setSubmitted] = useState(false);

  // Reload after every save or refetch; this also drops any key typed into the form.
  useEffect(() => {
    setValues(toFormValues(settings));
    setErrors({});
    setSubmitted(false);
  }, [settings]);

  const change = useCallback(
    <K extends keyof FormValues>(name: K, value: FormValues[K]) => {
      setValues((prev) => {
        const next = { ...prev, [name]: value };
        if (submitted) setErrors(validateForm(next, settings));
        return next;
      });
    },
    [submitted, settings]
  );

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const found = validateForm(values, settings);
    setErrors(found);
    setSubmitted(true);
    if (Object.keys(found).length) return;
    try {
      await onSave(buildInput(values, settings));
    } catch {
      // The mutation's onError already shows the message.
    }
  };

  const keyInputVisible = !settings.hasAPIKey || values.keyMode === 'replace';
  const err = (name: keyof FormValues) => errors[name];

  return (
    <form onSubmit={submit} noValidate className='space-y-6' data-testid='platform-ai-form'>
      {!settings.keyStorageReady && (
        <Alert variant='destructive' data-testid='platform-ai-key-warning'>
          <IconAlertTriangle />
          <AlertDescription>{t('system.platformAI.keyStorage.warning')}</AlertDescription>
        </Alert>
      )}

      <div className='flex items-center justify-between gap-4'>
        <div className='space-y-0.5'>
          <Label htmlFor='platform-ai-enabled' className='text-base'>
            {t('system.platformAI.enabled.label')}
          </Label>
          <div className='text-muted-foreground text-sm'>{t('system.platformAI.enabled.description')}</div>
        </div>
        <Switch id='platform-ai-enabled' checked={values.enabled} onCheckedChange={(v) => change('enabled', v)} />
      </div>

      <Separator />

      <div className='grid gap-x-8 gap-y-6 sm:grid-cols-2'>
        <div className='space-y-2 sm:col-span-2'>
          <Label htmlFor='platform-ai-baseURL'>{t('system.platformAI.baseURL.label')}</Label>
          <Input
            id='platform-ai-baseURL'
            value={values.baseURL}
            placeholder='https://'
            autoComplete='off'
            aria-invalid={!!err('baseURL')}
            aria-describedby={err('baseURL') ? 'platform-ai-baseURL-error' : undefined}
            onChange={(e) => change('baseURL', e.target.value)}
          />
          <div className='text-muted-foreground text-xs'>{t('system.platformAI.baseURL.description')}</div>
          <FieldError id='platform-ai-baseURL' field='baseURL' error={err('baseURL')} />
        </div>

        <div className='space-y-2'>
          <Label htmlFor='platform-ai-model'>{t('system.platformAI.model.label')}</Label>
          <Input
            id='platform-ai-model'
            value={values.model}
            autoComplete='off'
            aria-invalid={!!err('model')}
            aria-describedby={err('model') ? 'platform-ai-model-error' : undefined}
            onChange={(e) => change('model', e.target.value)}
          />
          <div className='text-muted-foreground text-xs'>{t('system.platformAI.model.description')}</div>
          <FieldError id='platform-ai-model' field='model' error={err('model')} />
        </div>

        <div className='space-y-2'>
          <Label htmlFor='platform-ai-apiKey'>{t('system.platformAI.apiKey.label')}</Label>
          {!keyInputVisible && (
            <div className='flex flex-wrap items-center gap-2' data-testid='platform-ai-key-state'>
              <Badge variant='secondary'>
                {t(values.keyMode === 'clear' ? 'system.platformAI.apiKey.willClear' : 'system.platformAI.apiKey.configured')}
              </Badge>
              {values.keyMode === 'keep' ? (
                <>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={!settings.keyStorageReady}
                    data-key-action='replace'
                    onClick={() => change('keyMode', 'replace')}
                  >
                    {t('system.platformAI.apiKey.replace')}
                  </Button>
                  <Button type='button' size='sm' variant='outline' data-key-action='clear' onClick={() => change('keyMode', 'clear')}>
                    {t('system.platformAI.apiKey.clear')}
                  </Button>
                </>
              ) : (
                <Button type='button' size='sm' variant='ghost' data-key-action='undo' onClick={() => change('keyMode', 'keep')}>
                  {t('system.platformAI.apiKey.undo')}
                </Button>
              )}
            </div>
          )}
          {keyInputVisible && (
            <div className='flex items-center gap-2'>
              <Input
                id='platform-ai-apiKey'
                type='password'
                autoComplete='new-password'
                spellCheck={false}
                value={values.apiKey}
                disabled={!settings.keyStorageReady}
                aria-invalid={!!err('apiKey')}
                aria-describedby={err('apiKey') ? 'platform-ai-apiKey-error' : undefined}
                onChange={(e) => change('apiKey', e.target.value)}
              />
              {settings.hasAPIKey && (
                <Button type='button' size='sm' variant='ghost' data-key-action='undo' onClick={() => change('keyMode', 'keep')}>
                  {t('system.platformAI.apiKey.undo')}
                </Button>
              )}
            </div>
          )}
          <div className='text-muted-foreground text-xs'>{t('system.platformAI.apiKey.description')}</div>
          <FieldError id='platform-ai-apiKey' field='apiKey' error={err('apiKey')} />
        </div>
      </div>

      <Separator />

      <div className='grid gap-x-8 gap-y-6 sm:grid-cols-2'>
        {NUMBER_FIELDS.map((name) => {
          const id = `platform-ai-${name}`;
          return (
            <div key={name} className='space-y-2'>
              <Label htmlFor={id}>{t(`system.platformAI.${name}.label`)}</Label>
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
                <span className='text-muted-foreground text-sm'>{t(`system.platformAI.units.${UNITS[name]}`)}</span>
              </div>
              <div className='text-muted-foreground text-xs'>{t(`system.platformAI.${name}.description`)}</div>
              <FieldError id={id} field={name} error={err(name)} />
            </div>
          );
        })}
      </div>

      <Separator />

      <div className='flex items-center justify-between gap-4'>
        <div className='space-y-0.5'>
          <Label htmlFor='platform-ai-sendNames' className='text-base'>
            {t('system.platformAI.sendNames.label')}
          </Label>
          <div className='text-muted-foreground text-sm'>{t('system.platformAI.sendNames.description')}</div>
        </div>
        <Switch id='platform-ai-sendNames' checked={values.sendNames} onCheckedChange={(v) => change('sendNames', v)} />
      </div>

      <div className='space-y-2'>
        <Label htmlFor='platform-ai-promptSuffix'>{t('system.platformAI.promptSuffix.label')}</Label>
        <Textarea
          id='platform-ai-promptSuffix'
          rows={4}
          value={values.promptSuffix}
          aria-invalid={!!err('promptSuffix')}
          aria-describedby={err('promptSuffix') ? 'platform-ai-promptSuffix-error' : undefined}
          onChange={(e) => change('promptSuffix', e.target.value)}
        />
        <div className='text-muted-foreground text-xs'>
          {t('system.platformAI.promptSuffix.description', { max: fmt(PROMPT_SUFFIX_MAX) })} ({[...values.promptSuffix.trim()].length} / {fmt(PROMPT_SUFFIX_MAX)})
        </div>
        <FieldError id='platform-ai-promptSuffix' field='promptSuffix' error={err('promptSuffix')} />
      </div>

      <Separator />

      <div className='space-y-3'>
        <div className='flex flex-wrap items-center justify-end gap-2'>
          <span className='text-muted-foreground mr-auto text-xs'>{t('system.platformAI.test.hint')}</span>
          <Button type='button' variant='outline' disabled={testing || saving || locked} onClick={onTest} data-testid='platform-ai-test'>
            {testing && <Loader2 className='h-4 w-4 animate-spin' />}
            {t('system.platformAI.test.button')}
          </Button>
          <Button type='submit' disabled={saving || testing || locked} className='min-w-24' data-testid='platform-ai-save'>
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
      toast.success(t('system.platformAI.purge.done', { count }));
    } catch {
      toast.error(t('common.errors.systemUpdateFailed'));
    } finally {
      setBusy(false);
      onBusy(false);
      setOpen(false);
    }
  };
  return (
    <section className='border-destructive/40 space-y-3 rounded-lg border p-4' data-testid='platform-ai-danger'>
      <div>
        <h3 className='text-destructive text-base font-semibold'>{t('system.platformAI.purge.zoneTitle')}</h3>
        <p className='text-muted-foreground text-sm'>{t('system.platformAI.retention.note')}</p>
      </div>
      <AlertDialog open={open} onOpenChange={(next) => !busy && setOpen(next)}>
        <AlertDialogTrigger asChild>
          <Button type='button' variant='destructive' disabled={disabled || busy} data-testid='platform-ai-purge'>
            {busy && <Loader2 className='h-4 w-4 animate-spin' />}
            {t('system.platformAI.purge.button')}
          </Button>
        </AlertDialogTrigger>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('system.platformAI.purge.title')}</AlertDialogTitle>
            <AlertDialogDescription>{t('system.platformAI.purge.description')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={busy}>{t('common.buttons.cancel')}</AlertDialogCancel>
            <AlertDialogAction disabled={busy} onClick={confirm} data-testid='platform-ai-purge-confirm'>
              {t('system.platformAI.purge.confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}

export function PlatformAIView({ onPurge, ...props }: ViewProps) {
  const { t } = useTranslation();
  const [purging, setPurging] = useState(false);
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('system.platformAI.title')}</CardTitle>
        <CardDescription>{t('system.platformAI.description')}</CardDescription>
      </CardHeader>
      <CardContent className='space-y-8'>
        <Form {...props} locked={purging} />
        <Separator />
        <Usage usage={props.settings.usage} />
        <DangerZone disabled={props.saving || props.testing} onPurge={onPurge} onBusy={setPurging} />
      </CardContent>
    </Card>
  );
}
