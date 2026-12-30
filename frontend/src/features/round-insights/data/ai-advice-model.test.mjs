// 职责: 校验 AI 建议的规范化、展示状态机、轮询与自动重试节奏。
// 关联文件:
//   frontend/src/features/round-insights/data/ai-advice-model.ts
import assert from 'node:assert/strict';
import test from 'node:test';
import {
  POLL_LIMIT_MS,
  POLL_MS,
  RETRY_MS,
  NETWORK_RETRY_MS,
  adviceLanguage,
  adviceView,
  level,
  nextPollDelay,
  normalizeAdvice,
  parseAdviceItems,
} from './ai-advice-model.ts';

const item = (extra = {}) => ({
  id: 'i1',
  severity: 'high',
  title: '缓存断点',
  why: '提示词变化',
  action: '固定前缀',
  impactTokens: 1234,
  confidence: 0.8,
  evidence: [{ roundID: 'r1', step: 3, position: 2, label: 'tools' }],
  ...extra,
});
const raw = (extra = {}) => ({ status: 'ready', reason: '', summary: '摘要', items: [item()], generatedAt: '2026-12-28T00:00:00Z', stale: false, trimmed: false, ...extra });
const ctx = (extra = {}) => ({ loading: false, error: false, timedOut: false, failedAttempts: 0, ...extra });

test('items are validated, capped and normalized', () => {
  const [one] = parseAdviceItems([item(), { title: '' }, null, 'x']);
  assert.deepEqual([one.confidence, one.evidence.length], ['high', 1]);
  assert.equal(parseAdviceItems(JSON.stringify([item()])).length, 1);
  assert.deepEqual(parseAdviceItems('{bad'), []);
  assert.deepEqual(parseAdviceItems({}), []);
  assert.equal(parseAdviceItems(Array.from({ length: 30 }, (_, i) => item({ id: `i${i}` }))).length, 12);
  const bad = parseAdviceItems([item({ severity: 'weird', confidence: 'weird', impactTokens: -3, evidence: [{ roundID: '', step: 2 }, { roundID: 'r', step: 0 }] })])[0];
  assert.deepEqual([bad.confidence, bad.evidence], [null, []]);
});

test('overlapping legacy shares, impact estimates and severity are discarded without losing locations', () => {
  const items = parseAdviceItems([0.8343, 0.6047, 0.1828].map((share) => item({ share, impactKind: 'equivalent' })));
  assert.equal(items.length, 3);
  for (const entry of items) {
    for (const field of ['severity', 'impactKind', 'impactTokens', 'share']) assert.equal(field in entry, false);
    assert.equal(entry.evidence[0].kind, 'other');
    assert.equal(entry.evidence[0].step, 3);
  }
});

test('evidence keeps toStep only when it is after step', () => {
  const [one] = parseAdviceItems([
    item({
      evidence: [
        { roundID: 'r', step: 4, toStep: 6, position: 1, label: 'exec', kind: 'retry_loop', count: 5 },
        { roundID: 'r', step: 7, toStep: 7, position: 1, label: '' },
        { roundID: 'r', step: 9, position: 1, label: '', kind: 'context_size', peakTokens: 799111 },
        { roundID: 'r', step: 9, toStep: 'x', position: 1, label: '' },
      ],
    }),
  ]);
  assert.deepEqual(
    one.evidence.map((e) => e.toStep),
    [6, 0, 0, 0]
  );
  assert.deepEqual([one.evidence[0].kind, one.evidence[0].count, one.evidence[2].peakTokens], ['retry', 5, 799111]);
});

test('text is kept as plain text and control characters are removed', () => {
  const [one] = parseAdviceItems([item({ title: '<b>粗体</b> [链接](http://x) \u0000\u0007', why: '**md**' })]);
  assert.equal(one.title, '<b>粗体</b> [链接](http://x)');
  assert.equal(one.why, '**md**');
});

test('levels accept words and numbers', () => {
  assert.equal(level('Critical'), 'high');
  assert.equal(level('medium'), 'medium');
  assert.equal(level(0.2), 'low');
  assert.equal(level(0.5), 'medium');
  assert.equal(level(undefined), null);
});

test('an unknown status is treated as a failure and items only come with ready', () => {
  assert.equal(normalizeAdvice(raw({ status: 'boom' })).status, 'failed');
  assert.deepEqual(normalizeAdvice(raw({ status: 'pending' })).items, []);
  assert.equal(normalizeAdvice(null).status, 'disabled');
  assert.equal(normalizeAdvice(raw()).items.length, 1);
});

test('disabled is reported as such and an unanswered request shows progress', () => {
  assert.deepEqual(adviceView(normalizeAdvice(raw({ status: 'disabled' })), ctx()), { kind: 'disabled' });
  assert.deepEqual(adviceView(undefined, ctx({ loading: true })), { kind: 'pending' });
  assert.deepEqual(adviceView(undefined, ctx({ loading: true, timedOut: true })), { kind: 'failed' });
  assert.deepEqual(adviceView(undefined, ctx()), { kind: 'hidden' });
});

test('ineligible maps the reason to a fixed note', () => {
  const view = (reason) => adviceView(normalizeAdvice(raw({ status: 'ineligible', reason })), ctx());
  assert.deepEqual(view('too_small'), { kind: 'note', note: 'tooSmall' });
  assert.deepEqual(view('digest_too_large'), { kind: 'note', note: 'digestTooLarge' });
  assert.deepEqual(view('no_successful_requests'), { kind: 'note', note: 'unsuccessful' });
  assert.deepEqual(view('no_findings'), { kind: 'note', note: 'noFindings' });
  assert.deepEqual(view('something else'), { kind: 'failed' });
});

test('pending stays pending until the polling limit, then reads as failed', () => {
  const pending = normalizeAdvice(raw({ status: 'pending' }));
  assert.deepEqual(adviceView(pending, ctx()), { kind: 'pending' });
  assert.deepEqual(adviceView(pending, ctx({ timedOut: true })), { kind: 'failed' });
});

test('ready shows summary, items and the stale and trimmed flags', () => {
  const view = adviceView(normalizeAdvice(raw({ stale: true, trimmed: true })), ctx());
  assert.equal(view.kind, 'ready');
  assert.deepEqual([view.stale, view.trimmed, view.items.length, view.summary], [true, true, 1, '摘要']);
  const expired = adviceView(normalizeAdvice(raw({ stale: true })), ctx({ timedOut: true }));
  assert.deepEqual([expired.stale, expired.timedOut, expired.summary], [true, true, '摘要']);
  assert.deepEqual(adviceView(normalizeAdvice(raw({ summary: '', items: [] })), ctx()), { kind: 'failed' });
  assert.equal(adviceView(normalizeAdvice(raw({ items: [] })), ctx()).kind, 'ready');
});

test('a failure is retried once quietly and then shown', () => {
  const failed = normalizeAdvice(raw({ status: 'failed', reason: 'upstream_error 502 secret' }));
  assert.deepEqual(adviceView(failed, ctx({ failedAttempts: 1 })), { kind: 'pending' });
  assert.deepEqual(adviceView(failed, ctx({ failedAttempts: 2 })), { kind: 'failed' });
  assert.deepEqual(adviceView(undefined, ctx({ error: true })), { kind: 'failed' });
});

test('polling runs every 3 seconds for at most 3 minutes and retries a failure once', () => {
  const pending = normalizeAdvice(raw({ status: 'pending' }));
  const stale = normalizeAdvice(raw({ stale: true }));
  const ready = normalizeAdvice(raw());
  const failed = normalizeAdvice(raw({ status: 'failed' }));
  assert.equal(nextPollDelay(pending, 0, 0), POLL_MS);
  assert.equal(POLL_MS, 3000);
  assert.equal(nextPollDelay(pending, POLL_LIMIT_MS - 1, 0), POLL_MS);
  assert.equal(nextPollDelay(pending, POLL_LIMIT_MS, 0), false);
  assert.equal(POLL_LIMIT_MS, 180000);
  assert.equal(nextPollDelay(stale, 1000, 0), POLL_MS);
  assert.equal(nextPollDelay(ready, 1000, 0), false);
  assert.equal(nextPollDelay(failed, 1000, 1), RETRY_MS);
  assert.ok(RETRY_MS > 60_000);
  assert.equal(NETWORK_RETRY_MS, 5000);
  assert.equal(nextPollDelay(failed, POLL_LIMIT_MS - RETRY_MS, 1), false);
  assert.equal(nextPollDelay(failed, 1000, 2), false);
  assert.equal(nextPollDelay(normalizeAdvice(raw({ status: 'ineligible', reason: 'too_small' })), 0, 0), false);
  assert.equal(nextPollDelay(undefined, 0, 0), false);
});

test('the language follows the interface language', () => {
  assert.equal(adviceLanguage('zh-CN'), 'zh-CN');
  assert.equal(adviceLanguage('zh'), 'zh-CN');
  assert.equal(adviceLanguage('en-US'), 'en');
});
