// 职责: 校验 Token 诊断设置表单的渠道与模型联动、前端校验、提交内容和费用展示判断。
// 关联文件:
//   frontend/src/features/token-diagnosis-settings/data/ai-advisor-form.ts
import assert from 'node:assert/strict';
import test from 'node:test';
import { buildInput, costLabel, formatLatency, normalizePurgeCount, selectChannel, selectModel, toFormValues, validateForm } from './ai-advisor-form.ts';

const settings = {
  enabled: true,
  channelID: 'gid://axonhub/Channel/1',
  model: 'm-1',
  problem: '',
  contextWindow: 128000,
  maxOutputTokens: 4096,
  inputBudgetPercent: 70,
  timeoutSeconds: 60,
  concurrency: 2,
  minRequests: 5,
  minInputTokens: 20000,
  regenerateMinutes: 30,
  sendNames: false,
  promptSuffix: '',
};

test('loaded settings validate, and a company without settings has no channel', () => {
  assert.deepEqual(validateForm(toFormValues(settings)), {});
  assert.equal(toFormValues({ ...settings, channelID: null }).channelID, '');
});

test('choosing another channel clears the model and its context window', () => {
  const next = selectChannel(toFormValues(settings), 'gid://axonhub/Channel/2');
  assert.deepEqual([next.channelID, next.model, next.contextWindow], ['gid://axonhub/Channel/2', '', '']);
  assert.equal(next.maxOutputTokens, '4096');
});

test('choosing the same channel again keeps the model', () => {
  const form = toFormValues(settings);
  assert.deepEqual(selectChannel(form, settings.channelID), form);
});

test('choosing a model fills the known context window and clears an unknown one', () => {
  const form = toFormValues(settings);
  const known = selectModel(form, { model: 'm-2', priced: true, contextLength: 200000 });
  assert.deepEqual([known.model, known.contextWindow], ['m-2', '200000']);
  const unknown = selectModel(form, { model: 'm-3', priced: false, contextLength: 0 });
  assert.deepEqual([unknown.model, unknown.contextWindow], ['m-3', '']);
});

test('costs read as unpriced only when every call has no price', () => {
  assert.equal(costLabel({ cost: 0, calls: 3, unpricedCalls: 3 }), 'unpriced');
  assert.equal(costLabel({ cost: 0.5, calls: 3, unpricedCalls: 2 }), 'amount');
  assert.equal(costLabel({ cost: 0, calls: 0, unpricedCalls: 0 }), 'amount');
});

test('enabling needs a channel, a model and a context window', () => {
  const form = toFormValues(settings);
  assert.deepEqual(validateForm({ ...form, channelID: '' }), { channelID: 'required' });
  assert.deepEqual(validateForm({ ...form, model: '' }), { model: 'required' });
  assert.deepEqual(validateForm({ ...form, contextWindow: '' }), { contextWindow: 'range' });
  assert.deepEqual(validateForm({ ...form, contextWindow: '0' }), { contextWindow: 'range' });
});

test('a disabled advisor may stay unconfigured, but a chosen channel needs a model', () => {
  const empty = { ...toFormValues(settings), enabled: false, channelID: '', model: '', contextWindow: '' };
  assert.deepEqual(validateForm(empty), {});
  assert.deepEqual(validateForm({ ...empty, contextWindow: '0' }), {});
  assert.deepEqual(validateForm({ ...empty, channelID: settings.channelID }), { model: 'required' });
  assert.equal(validateForm({ ...empty, contextWindow: '8191' }).contextWindow, 'range');
});

test('numbers must be whole and inside their range', () => {
  const form = toFormValues(settings);
  const invalid = { contextWindow: '12.5', maxOutputTokens: '16001', timeoutSeconds: '301', concurrency: '', minRequests: '-1', minInputTokens: 'x', regenerateMinutes: '1441', inputBudgetPercent: '19' };
  assert.deepEqual(validateForm({ ...form, ...invalid }), Object.fromEntries(Object.keys(invalid).map((k) => [k, 'range'])));
});

test('the output limit must be less than half the context window', () => {
  const form = toFormValues(settings);
  assert.equal(validateForm({ ...form, contextWindow: '8193' }).maxOutputTokens, 'outputTooLarge');
  assert.deepEqual(validateForm({ ...form, contextWindow: '8192', maxOutputTokens: '4095' }), {});
});

test('the extra prompt is limited in code points and control characters', () => {
  const form = toFormValues(settings);
  assert.deepEqual(validateForm({ ...form, promptSuffix: '🌱'.repeat(1500) }), {});
  assert.equal(validateForm({ ...form, promptSuffix: '🌱'.repeat(1501) }).promptSuffix, 'tooLong');
  assert.equal(validateForm({ ...form, promptSuffix: 'a\tb' }).promptSuffix, 'control');
});

test('the input carries the channel and never an address, a key or a daily limit', () => {
  const input = buildInput({ ...toFormValues(settings), promptSuffix: ' brief ' });
  assert.deepEqual([input.channelID, input.model, input.contextWindow, input.promptSuffix], [settings.channelID, 'm-1', 128000, 'brief']);
  for (const field of ['baseURL', 'apiKey', 'clearAPIKey', 'dailyCallLimit', 'dailyTokenLimit', 'problem']) assert.equal(field in input, false, field);
});

test('an unconfigured input leaves the channel out', () => {
  const input = buildInput({ ...toFormValues(settings), enabled: false, channelID: '', model: '', contextWindow: '' });
  assert.equal('channelID' in input, false);
  assert.equal(input.contextWindow, 0);
});

test('the purge count shown to the admin is a non-negative whole number', () => {
  assert.equal(normalizePurgeCount(7), 7);
  assert.equal(normalizePurgeCount(7.9), 7);
  for (const bad of [0, -3, '7', null, Number.NaN]) assert.equal(normalizePurgeCount(bad), 0);
});

test('latency reads in milliseconds or seconds', () => {
  assert.equal(formatLatency(420), '420 ms');
  assert.equal(formatLatency(2500), '2.5 s');
});
