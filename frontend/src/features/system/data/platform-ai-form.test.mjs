// 职责: 校验平台 AI 设置表单的前端校验和提交内容（密钥只写、范围、必填）。
// 关联文件:
//   frontend/src/features/system/data/platform-ai-form.ts
import assert from 'node:assert/strict';
import test from 'node:test';
import { buildInput, formatLatency, isHttpURL, normalizePurgeCount, toFormValues, validateForm } from './platform-ai-form.ts';

const settings = {
  enabled: true,
  baseURL: 'https://api.example.com/v1',
  model: 'm-1',
  hasAPIKey: true,
  keyStorageReady: true,
  contextWindow: 128000,
  maxOutputTokens: 4096,
  inputBudgetPercent: 70,
  timeoutSeconds: 60,
  concurrency: 2,
  dailyCallLimit: 500,
  dailyTokenLimit: 5000000,
  minRequests: 5,
  minInputTokens: 20000,
  regenerateMinutes: 30,
  sendNames: false,
  promptSuffix: '',
};

test('loaded settings validate and never put a key into the form', () => {
  const values = toFormValues(settings);
  assert.equal(values.apiKey, '');
  assert.equal(values.keyMode, 'keep');
  assert.deepEqual(validateForm(values, settings), {});
});

test('numbers must be whole and inside their range', () => {
  const values = { ...toFormValues(settings), contextWindow: '12.5', timeoutSeconds: '0', concurrency: '', minRequests: '-1', inputBudgetPercent: '99' };
  assert.deepEqual(Object.keys(validateForm(values, settings)).sort(), ['concurrency', 'contextWindow', 'inputBudgetPercent', 'minRequests', 'timeoutSeconds']);
});

test('the output limit must be smaller than the context window', () => {
  const values = { ...toFormValues(settings), contextWindow: '8000', maxOutputTokens: '8000' };
  assert.equal(validateForm(values, settings).maxOutputTokens, 'outputTooLarge');
});

test('enabling needs an address, a model and a key', () => {
  const empty = { ...settings, baseURL: '', model: '', hasAPIKey: false };
  const errors = validateForm({ ...toFormValues(empty), enabled: true }, empty);
  assert.deepEqual([errors.baseURL, errors.model, errors.apiKey], ['required', 'required', 'required']);
  assert.deepEqual(validateForm({ ...toFormValues(empty), enabled: false }, empty), {});
});

test('addresses must be plain HTTPS URLs', () => {
  assert.equal(isHttpURL('https://a.example/v1'), true);
  for (const url of ['http://a.example', 'https://@a.example', 'https://a.example/?q=x', 'https://a.example/#x', 'https://a.example/a b', 'https:a.example', 'https://a.example/' + 'x'.repeat(300)]) {
    assert.equal(isHttpURL(url), false, url);
  }
  assert.equal(isHttpURL('ftp://a.example'), false);
  assert.equal(isHttpURL('https://user:pw@a.example'), false);
  assert.equal(isHttpURL('not a url'), false);
  assert.equal(validateForm({ ...toFormValues(settings), baseURL: 'javascript:alert(1)' }, settings).baseURL, 'url');
});

test('a changed endpoint cannot silently inherit a saved key', () => {
  const changed = { ...toFormValues(settings), baseURL: 'https://other.example/v1' };
  assert.equal(validateForm(changed, settings).apiKey, 'endpointChanged');
  assert.equal(validateForm({ ...changed, enabled: false }, settings).apiKey, 'endpointChanged');
  assert.deepEqual(validateForm({ ...changed, baseURL: settings.baseURL + '///' }, settings), {});
  assert.equal(validateForm({ ...changed, keyMode: 'replace', enabled: false }, settings).apiKey, 'required');
  assert.deepEqual(validateForm({ ...changed, keyMode: 'replace', apiKey: 'test-new' }, settings), {});
  assert.deepEqual(validateForm({ ...changed, keyMode: 'clear', enabled: false }, settings), {});
});

test('the default unconfigured window is valid only while disabled', () => {
  const values = { ...toFormValues(settings), enabled: false, contextWindow: '0', concurrency: '3' };
  assert.deepEqual(validateForm(values, settings), {});
  assert.equal(validateForm({ ...values, enabled: true }, settings).contextWindow, 'range');
  assert.equal(validateForm({ ...values, contextWindow: '8193' }, settings).maxOutputTokens, 'outputTooLarge');
  assert.deepEqual(validateForm({ ...values, contextWindow: '8192', maxOutputTokens: '4095' }, settings), {});
});

test('service limits apply to numbers, model, key and prompt code points', () => {
  const values = toFormValues(settings);
  const invalid = { contextWindow: '8191', maxOutputTokens: '16001', timeoutSeconds: '301', concurrency: '9', dailyCallLimit: '0', dailyTokenLimit: '99999', minRequests: '1001', regenerateMinutes: '1441', inputBudgetPercent: '19' };
  for (const field of Object.keys(invalid)) assert.equal(validateForm({ ...values, ...invalid }, settings)[field], 'range');
  assert.equal(validateForm({ ...values, model: 'two words' }, settings).model, 'model');
  assert.equal(validateForm({ ...values, keyMode: 'replace', apiKey: 'short' }, settings).apiKey, 'keyFormat');
  assert.deepEqual(validateForm({ ...values, promptSuffix: '🌱'.repeat(1500) }, settings), {});
  assert.equal(validateForm({ ...values, promptSuffix: '🌱'.repeat(1501) }, settings).promptSuffix, 'tooLong');
  assert.equal(validateForm({ ...values, promptSuffix: 'a\tb' }, settings).promptSuffix, 'control');
});

test('the key is only submitted when replaced or first set, and cleared by flag', () => {
  const keep = buildInput({ ...toFormValues(settings), apiKey: 'leftover' }, settings);
  assert.equal('apiKey' in keep, false);
  assert.equal('clearAPIKey' in keep, false);
  const replace = buildInput({ ...toFormValues(settings), keyMode: 'replace', apiKey: ' sk-new ' }, settings);
  assert.equal(replace.apiKey, 'sk-new');
  const clear = buildInput({ ...toFormValues(settings), keyMode: 'clear', enabled: false }, settings);
  assert.equal(clear.clearAPIKey, true);
  assert.equal('apiKey' in clear, false);
  const first = { ...settings, hasAPIKey: false };
  assert.equal(buildInput({ ...toFormValues(first), apiKey: 'sk-first' }, first).apiKey, 'sk-first');
});

test('key input is rejected when the server cannot store it, or contains whitespace', () => {
  const noStore = { ...settings, hasAPIKey: false, keyStorageReady: false };
  assert.equal(validateForm({ ...toFormValues(noStore), enabled: false, apiKey: 'sk-1' }, noStore).apiKey, 'storage');
  const values = { ...toFormValues(settings), keyMode: 'replace', apiKey: 'sk 1' };
  assert.equal(validateForm(values, settings).apiKey, 'whitespace');
  assert.equal(validateForm({ ...values, apiKey: '' }, settings).apiKey, 'required');
  assert.equal(validateForm({ ...toFormValues(settings), keyMode: 'clear' }, settings).apiKey, 'clearEnabled');
  assert.equal(validateForm({ ...toFormValues(settings), keyMode: 'clear', enabled: false }, settings).apiKey, undefined);
});

test('the purge count shown to the admin is a non-negative whole number', () => {
  assert.equal(normalizePurgeCount(7), 7);
  assert.equal(normalizePurgeCount(0), 0);
  assert.equal(normalizePurgeCount(7.9), 7);
  assert.equal(normalizePurgeCount(-3), 0);
  assert.equal(normalizePurgeCount('7'), 0);
  assert.equal(normalizePurgeCount(null), 0);
  assert.equal(normalizePurgeCount(Number.NaN), 0);
});

test('latency reads in milliseconds or seconds', () => {
  assert.equal(formatLatency(420), '420 ms');
  assert.equal(formatLatency(2500), '2.5 s');
});
