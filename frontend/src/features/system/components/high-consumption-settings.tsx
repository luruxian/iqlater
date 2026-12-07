// 职责: 系统设置“高消耗会话”标签页，编辑高消耗会话判定的开关、前 X%、统计窗口和最低线。
// 关联文件:
//   frontend/src/features/system/data/system.ts
//   frontend/src/features/system/pages.ts
//   frontend/src/locales/en/system.json
//   frontend/src/locales/zh-CN/system.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   范围校验需与后端 UpdateHighConsumptionSettings 一致；统计窗口超过使用日志保留天数由后端校验，错误文案原样展示。
//   保存后若用量保留天数被调小，后端会裁剪窗口（windowClipped），此时提示实际生效天数。
'use client';

import React, { useCallback, useEffect, useState } from 'react';
import { IconAlertTriangle } from '@tabler/icons-react';
import { Loader2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Separator } from '@/components/ui/separator';
import { Switch } from '@/components/ui/switch';
import {
  useGeneralSettings,
  useHighConsumptionSettings,
  useUpdateHighConsumptionSettings,
  type HighConsumptionSettings as HighConsumptionSettingsData,
} from '../data/system';

type NumericField = Exclude<keyof HighConsumptionSettingsData, 'enabled'>;
type FormValues = Record<NumericField, string>;

interface FieldDef {
  name: NumericField;
  unit: 'percent' | 'days' | 'turns' | 'sessions' | 'currency' | 'tokens';
  integer: boolean;
  step: string;
  min: number;
  max?: number;
  // true when 0 is not allowed (topPercent is exclusive of 0)
  exclusiveMin?: boolean;
  errorKey: string;
}

const FIELDS: FieldDef[] = [
  { name: 'topPercent', unit: 'percent', integer: false, step: 'any', min: 0, max: 50, exclusiveMin: true, errorKey: 'topPercent' },
  { name: 'windowDays', unit: 'days', integer: true, step: '1', min: 1, max: 365, errorKey: 'windowDays' },
  { name: 'minTurns', unit: 'turns', integer: true, step: '1', min: 1, max: 1000, errorKey: 'minTurns' },
  { name: 'minSampleSize', unit: 'sessions', integer: true, step: '1', min: 1, max: 10000, errorKey: 'minSampleSize' },
  { name: 'minCostPerTurn', unit: 'currency', integer: false, step: 'any', min: 0, errorKey: 'nonNegative' },
  { name: 'minTokensPerTurn', unit: 'tokens', integer: false, step: 'any', min: 0, errorKey: 'nonNegative' },
];

const EMPTY_VALUES: FormValues = {
  topPercent: '',
  windowDays: '',
  minTurns: '',
  minSampleSize: '',
  minCostPerTurn: '',
  minTokensPerTurn: '',
};

function isFieldValid(def: FieldDef, raw: string): boolean {
  if (raw.trim() === '') return false;
  const value = Number(raw);
  if (!Number.isFinite(value)) return false;
  if (def.integer && !Number.isInteger(value)) return false;
  if (def.exclusiveMin ? value <= def.min : value < def.min) return false;
  if (def.max !== undefined && value > def.max) return false;
  return true;
}

export function HighConsumptionSettings() {
  const { t } = useTranslation();
  const { data: settings, isLoading, isError } = useHighConsumptionSettings();
  const { data: generalSettings } = useGeneralSettings();
  const updateSettings = useUpdateHighConsumptionSettings();
  const currencyCode = generalSettings?.currencyCode || 'USD';

  const [enabled, setEnabled] = useState(true);
  const [values, setValues] = useState<FormValues>(EMPTY_VALUES);
  const [showErrors, setShowErrors] = useState(false);

  useEffect(() => {
    if (settings) {
      setEnabled(settings.enabled);
      setValues({
        topPercent: String(settings.topPercent),
        windowDays: String(settings.windowDays),
        minTurns: String(settings.minTurns),
        minSampleSize: String(settings.minSampleSize),
        minCostPerTurn: String(settings.minCostPerTurn),
        minTokensPerTurn: String(settings.minTokensPerTurn),
      });
      setShowErrors(false);
    }
  }, [settings]);

  const handleSubmit = useCallback(
    async (e: React.FormEvent) => {
      e.preventDefault();
      if (FIELDS.some((def) => !isFieldValid(def, values[def.name]))) {
        setShowErrors(true);
        return;
      }
      try {
        await updateSettings.mutateAsync({
          enabled,
          topPercent: Number(values.topPercent),
          windowDays: Number(values.windowDays),
          minTurns: Number(values.minTurns),
          minSampleSize: Number(values.minSampleSize),
          minCostPerTurn: Number(values.minCostPerTurn),
          minTokensPerTurn: Number(values.minTokensPerTurn),
        });
      } catch {
        // The mutation's onError already shows the backend message as a toast.
      }
    },
    [enabled, values, updateSettings]
  );

  if (isLoading) {
    return (
      <div className='flex items-center justify-center p-8'>
        <Loader2 className='h-8 w-8 animate-spin' />
      </div>
    );
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('system.highConsumption.title')}</CardTitle>
        <CardDescription>{t('system.highConsumption.description')}</CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={handleSubmit} noValidate className='space-y-6'>
          {settings?.windowClipped && (
            <Alert>
              <IconAlertTriangle />
              <AlertDescription>
                {t('system.highConsumption.windowClipped', { days: settings.effectiveWindowDays })}
              </AlertDescription>
            </Alert>
          )}

          <div className='flex items-center justify-between'>
            <div className='space-y-0.5'>
              <Label htmlFor='high-consumption-enabled' className='text-base'>
                {t('system.highConsumption.enabled.label')}
              </Label>
              <div className='text-muted-foreground text-sm'>{t('system.highConsumption.enabled.description')}</div>
            </div>
            <Switch id='high-consumption-enabled' checked={enabled} onCheckedChange={setEnabled} />
          </div>

          <Separator />

          <div className='grid gap-x-8 gap-y-6 sm:grid-cols-2'>
            {FIELDS.map((def) => {
              const inputId = `high-consumption-${def.name}`;
              const invalid = showErrors && !isFieldValid(def, values[def.name]);
              const unitLabel = def.unit === 'currency' ? currencyCode : t(`system.highConsumption.units.${def.unit}`);
              return (
                <div key={def.name} className='space-y-2'>
                  <Label htmlFor={inputId}>{t(`system.highConsumption.${def.name}.label`)}</Label>
                  <div className='flex items-center gap-2'>
                    <Input
                      id={inputId}
                      type='number'
                      inputMode={def.integer ? 'numeric' : 'decimal'}
                      step={def.step}
                      className='w-40'
                      value={values[def.name]}
                      aria-invalid={invalid}
                      onChange={(e) => setValues((prev) => ({ ...prev, [def.name]: e.target.value }))}
                    />
                    <span className='text-muted-foreground text-sm'>{unitLabel}</span>
                  </div>
                  <div className='text-muted-foreground text-xs'>{t(`system.highConsumption.${def.name}.description`)}</div>
                  {invalid && <div className='text-destructive text-sm'>{t(`system.highConsumption.errors.${def.errorKey}`)}</div>}
                </div>
              );
            })}
          </div>

          <Separator />

          <div className='flex justify-end'>
            <Button type='submit' disabled={updateSettings.isPending || isError || !settings} className='min-w-24'>
              {updateSettings.isPending ? <Loader2 className='h-4 w-4 animate-spin' /> : t('common.buttons.save')}
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
