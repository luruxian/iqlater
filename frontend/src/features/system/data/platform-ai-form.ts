// 职责: 平台 AI 分析设置表单的字段定义、前端校验和提交内容构造（纯函数）。
// 关联文件:
//   internal/server/gql/platform_ai.graphql
//   frontend/src/features/system/data/platform-ai.ts
//   frontend/src/features/system/components/platform-ai-settings.tsx
// 注意事项:
//   API 密钥只写：已配置时默认保持不变，只有选择更换才提交新密钥，选择清除才提交清除标志。
//   服务端不可保存密钥（keyStorageReady 为 false）时不得提交密钥。
//   更换地址时不得沿用已存密钥；DNS、私网地址与实际提示词预算由服务端最终校验。

export const NUMBER_FIELDS = [
  'contextWindow',
  'maxOutputTokens',
  'inputBudgetPercent',
  'timeoutSeconds',
  'concurrency',
  'dailyCallLimit',
  'dailyTokenLimit',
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
  dailyCallLimit: { min: 1, max: 100_000 },
  dailyTokenLimit: { min: 100_000, max: 1_000_000_000 },
  minRequests: { min: 1, max: 1000 },
  minInputTokens: { min: 0, max: 1_000_000_000 },
  regenerateMinutes: { min: 1, max: 1440 },
};

export const PROMPT_SUFFIX_MAX = 1500;

export type KeyMode = 'keep' | 'replace' | 'clear';
export type PlatformAISettingsData = { [K in NumberField]: number } & {
  enabled: boolean;
  baseURL: string;
  model: string;
  hasAPIKey: boolean;
  keyStorageReady: boolean;
  sendNames: boolean;
  promptSuffix: string;
};
export type FormValues = { [K in NumberField]: string } & {
  enabled: boolean;
  baseURL: string;
  model: string;
  keyMode: KeyMode;
  apiKey: string;
  sendNames: boolean;
  promptSuffix: string;
};
export type FormErrors = Partial<Record<keyof FormValues, string>>;

export function toFormValues(s: PlatformAISettingsData): FormValues {
  const numbers = Object.fromEntries(NUMBER_FIELDS.map((f) => [f, String(s[f])])) as { [K in NumberField]: string };
  return {
    ...numbers,
    enabled: s.enabled,
    baseURL: s.baseURL,
    model: s.model,
    keyMode: 'keep',
    apiKey: '',
    sendNames: s.sendNames,
    promptSuffix: s.promptSuffix,
  };
}

export function parseInteger(raw: string): number | null {
  const text = raw.trim();
  if (!/^\d+$/.test(text)) return null;
  const value = Number(text);
  return Number.isSafeInteger(value) ? value : null;
}

export function isHttpURL(raw: string): boolean {
  try {
    const value = raw.trim();
    if (!/^https:\/\/[^/]/i.test(value) || /[\s\\?#\p{Cc}]/u.test(value) || new TextEncoder().encode(value).length > 300) return false;
    if (value.slice(8).split('/')[0].includes('@') || /%(?![0-9a-f]{2})/i.test(value)) return false;
    const url = new URL(value);
    return url.hostname !== '' && !url.username && !url.password;
  } catch {
    return false;
  }
}

/** Returns an error code per invalid field. The code is the last segment of the `errors.*` locale key. */
export function validateForm(values: FormValues, settings: Pick<PlatformAISettingsData, 'hasAPIKey' | 'keyStorageReady' | 'baseURL'>): FormErrors {
  const errors: FormErrors = {};
  for (const field of NUMBER_FIELDS) {
    const { min, max } = NUMBER_RANGES[field];
    const value = parseInteger(values[field]);
    if (field === 'contextWindow' && !values.enabled && value === 0) continue;
    if (value == null || value < min || value > max) errors[field] = 'range';
  }
  const context = parseInteger(values.contextWindow);
  const output = parseInteger(values.maxOutputTokens);
  if (!errors.maxOutputTokens && context != null && context > 0 && output != null && output >= Math.floor(context / 2)) errors.maxOutputTokens = 'outputTooLarge';

  const url = values.baseURL.trim();
  if (url && !isHttpURL(url)) errors.baseURL = 'url';
  if (values.enabled && !url) errors.baseURL = 'required';
  const model = values.model.trim();
  if (values.enabled && !model) errors.model = 'required';
  if ([...model].length > 100 || /[ \p{Cc}\p{Cf}\u2028\u2029]/u.test(model)) errors.model = 'model';
  const suffix = values.promptSuffix.trim();
  if ([...suffix].length > PROMPT_SUFFIX_MAX) errors.promptSuffix = 'tooLong';
  else if (/[\p{Cc}\p{Cf}\u2028\u2029]/u.test(suffix.replaceAll('\n', ''))) errors.promptSuffix = 'control';

  const key = values.apiKey.trim();
  if (settings.hasAPIKey && values.keyMode === 'keep' && url.replace(/\/+$/, '') !== settings.baseURL.trim().replace(/\/+$/, '')) {
    errors.apiKey = 'endpointChanged';
  }
  if (values.keyMode === 'replace' || !settings.hasAPIKey) {
    if (key && !settings.keyStorageReady) errors.apiKey = 'storage';
    else if (/\s/.test(key)) errors.apiKey = 'whitespace';
    else if (key && !/^[!-~]{8,512}$/.test(key)) errors.apiKey = 'keyFormat';
    else if (!key && (values.enabled || values.keyMode === 'replace')) errors.apiKey = 'required';
  }
  if (values.keyMode === 'clear' && values.enabled) errors.apiKey = 'clearEnabled';
  return errors;
}

export type UpdateInput = {
  [K in NumberField]: number;
} & {
  enabled: boolean;
  baseURL: string;
  model: string;
  sendNames: boolean;
  promptSuffix: string;
  apiKey?: string;
  clearAPIKey?: boolean;
};

/** The caller must have validated the values. The key is only included when it is being replaced or cleared. */
export function buildInput(values: FormValues, settings: Pick<PlatformAISettingsData, 'hasAPIKey'>): UpdateInput {
  const numbers = Object.fromEntries(NUMBER_FIELDS.map((f) => [f, parseInteger(values[f]) ?? 0])) as { [K in NumberField]: number };
  const input: UpdateInput = {
    ...numbers,
    enabled: values.enabled,
    baseURL: values.baseURL.trim(),
    model: values.model.trim(),
    sendNames: values.sendNames,
    promptSuffix: values.promptSuffix.trim(),
  };
  const key = values.apiKey.trim();
  if (values.keyMode === 'clear' && settings.hasAPIKey) input.clearAPIKey = true;
  else if (key && (values.keyMode === 'replace' || !settings.hasAPIKey)) input.apiKey = key;
  return input;
}

/** The number of deleted advice entries the server reports; anything unusable counts as 0. */
export function normalizePurgeCount(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? Math.floor(value) : 0;
}

export function formatLatency(ms: number): string {
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)} s` : `${ms} ms`;
}
