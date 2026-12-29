// 职责: Token 诊断设置表单的字段定义、渠道与模型联动、前端校验和提交内容构造（纯函数）。
// 关联文件:
//   internal/server/gql/ai_advisor.graphql
//   frontend/src/features/token-diagnosis-settings/data/ai-advisor.ts
//   frontend/src/features/token-diagnosis-settings/components/ai-advisor-form-view.tsx
// 注意事项:
//   换渠道必须清空模型和上下文窗口，否则会把旧渠道的模型提交给新渠道。
//   渠道是否可用、是否仍提供该模型由服务端最终校验。

export const NUMBER_FIELDS = [
  'contextWindow',
  'maxOutputTokens',
  'inputBudgetPercent',
  'timeoutSeconds',
  'concurrency',
  'minRequests',
  'minInputTokens',
  'regenerateMinutes',
] as const;
export type NumberField = (typeof NUMBER_FIELDS)[number];

export const NUMBER_RANGES: Record<NumberField, { min: number; max: number }> = {
  contextWindow: { min: 8192, max: 2_000_000 },
  maxOutputTokens: { min: 256, max: 16_000 },
  inputBudgetPercent: { min: 20, max: 80 },
  timeoutSeconds: { min: 10, max: 300 },
  concurrency: { min: 1, max: 8 },
  minRequests: { min: 1, max: 1000 },
  minInputTokens: { min: 0, max: 1_000_000_000 },
  regenerateMinutes: { min: 1, max: 1440 },
};

export const PROMPT_SUFFIX_MAX = 1500;

export type SettingsProblem = '' | 'channel_missing' | 'channel_disabled' | 'model_missing';
export type AIAdvisorSettingsData = { [K in NumberField]: number } & {
  enabled: boolean;
  channelID: string | null;
  model: string;
  problem: SettingsProblem;
  sendNames: boolean;
  promptSuffix: string;
};
export type ModelOption = { model: string; priced: boolean; contextLength: number };
export type ChannelOption = { id: string; name: string; models: ModelOption[] };
export type Cost = { cost: number; calls: number; unpricedCalls: number };
export type FormValues = { [K in NumberField]: string } & {
  enabled: boolean;
  channelID: string;
  model: string;
  sendNames: boolean;
  promptSuffix: string;
};
export type FormErrors = Partial<Record<keyof FormValues, string>>;

export function toFormValues(s: AIAdvisorSettingsData): FormValues {
  const numbers = Object.fromEntries(NUMBER_FIELDS.map((f) => [f, String(s[f])])) as { [K in NumberField]: string };
  return {
    ...numbers,
    // 0 means the window was never set.
    contextWindow: s.contextWindow > 0 ? String(s.contextWindow) : '',
    enabled: s.enabled,
    channelID: s.channelID ?? '',
    model: s.model,
    sendNames: s.sendNames,
    promptSuffix: s.promptSuffix,
  };
}

export function selectChannel(form: FormValues, channelID: string): FormValues {
  return channelID === form.channelID ? form : { ...form, channelID, model: '', contextWindow: '' };
}

export function selectModel(form: FormValues, option: ModelOption): FormValues {
  return { ...form, model: option.model, contextWindow: option.contextLength > 0 ? String(option.contextLength) : '' };
}

/** 'unpriced' means no call has a price, so an amount of 0 would be misleading. */
export function costLabel(cost: Cost): 'unpriced' | 'amount' {
  return cost.calls > 0 && cost.unpricedCalls >= cost.calls ? 'unpriced' : 'amount';
}

export function parseInteger(raw: string): number | null {
  const text = raw.trim();
  if (!/^\d+$/.test(text)) return null;
  const value = Number(text);
  return Number.isSafeInteger(value) ? value : null;
}

/** Returns an error code per invalid field. The code is the last segment of the `errors.*` locale key. */
export function validateForm(values: FormValues): FormErrors {
  const errors: FormErrors = {};
  for (const field of NUMBER_FIELDS) {
    const { min, max } = NUMBER_RANGES[field];
    const value = parseInteger(values[field]);
    if (field === 'contextWindow' && !values.enabled && (value === 0 || !values.contextWindow.trim())) continue;
    if (value == null || value < min || value > max) errors[field] = 'range';
  }
  const context = parseInteger(values.contextWindow);
  const output = parseInteger(values.maxOutputTokens);
  if (!errors.contextWindow && !errors.maxOutputTokens && context != null && context > 0 && output != null && output >= Math.floor(context / 2)) {
    errors.maxOutputTokens = 'outputTooLarge';
  }

  if (values.enabled && !values.channelID) errors.channelID = 'required';
  else if (values.channelID && !values.model) errors.model = 'required';

  const suffix = values.promptSuffix.trim();
  if ([...suffix].length > PROMPT_SUFFIX_MAX) errors.promptSuffix = 'tooLong';
  else if (/[\p{Cc}\p{Cf}\u2028\u2029]/u.test(suffix.replaceAll('\n', ''))) errors.promptSuffix = 'control';
  return errors;
}

export type UpdateInput = { [K in NumberField]: number } & {
  enabled: boolean;
  channelID?: string;
  model: string;
  sendNames: boolean;
  promptSuffix: string;
};

/** The caller must have validated the values. */
export function buildInput(values: FormValues): UpdateInput {
  const numbers = Object.fromEntries(NUMBER_FIELDS.map((f) => [f, parseInteger(values[f]) ?? 0])) as { [K in NumberField]: number };
  return {
    ...numbers,
    enabled: values.enabled,
    ...(values.channelID ? { channelID: values.channelID } : {}),
    model: values.model,
    sendNames: values.sendNames,
    promptSuffix: values.promptSuffix.trim(),
  };
}

/** The number of deleted advice entries the server reports; anything unusable counts as 0. */
export function normalizePurgeCount(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? Math.floor(value) : 0;
}

export function formatLatency(ms: number): string {
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)} s` : `${ms} ms`;
}
