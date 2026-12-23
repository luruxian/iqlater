// 职责: 测试上下文七类映射、图片尺寸估算及按实测值校准的边界。
// 关联文件:
//   frontend/src/features/round-insights/data/attribution.ts
import assert from 'node:assert/strict';
import test from 'node:test';
import { anchorTokens, contextGroup, contextGroups, estimateBlocks, estimateImageTokens, rawTokens } from './attribution.ts';

test('seven categories preserve the distinct role of tool calls, results, client context and skills', () => {
  const groups = {
    system: ['system'],
    tool_definition: ['tool_definition', 'mcp_definition'],
    user: ['user', 'image', 'audio', 'file', 'video'],
    inject: ['inject', 'summary'],
    skill: ['skill', 'skill_catalog'],
    assistant: ['assistant', 'tool_call', 'mcp_call'],
    tool_result: ['tool_result', 'mcp_result'],
  };
  assert.deepEqual(Object.keys(groups), contextGroups);
  for (const [group, kinds] of Object.entries(groups)) for (const kind of kinds) assert.equal(contextGroup({ kind }), group);
  for (const role of ['tool', 'inject', 'assistant', 'skill', 'system']) {
    assert.equal(contextGroup({ kind: 'image', action: `${role}_attachment` }), role === 'tool' ? 'tool_result' : role);
  }
  for (const kind of ['other', 'opaque', 'future']) assert.equal(contextGroup({ kind }), null);
});

test('DSH image grid: small, padded, downscaled and very narrow images; block overhead once', () => {
  for (const [width, height, expected] of [
    [1, 1, 184],
    [128, 256, 211],
    [1536, 960, 876],
    [960, 1536, 890],
    [4032, 3024, 1001],
    [1, 999999, 1024],
    [999999, 1, 1024],
  ]) {
    assert.equal(estimateImageTokens(width, height), expected);
    for (const bytes of [0, 3000000]) assert.equal(rawTokens({ kind: 'image', width, height, textEstimate: 0, bytes }), expected + 4);
  }
  for (const width of [0, -1, NaN, Infinity, undefined]) assert.equal(estimateImageTokens(width, 128), null);
  for (const kind of ['image', 'file', 'video', 'audio', 'other', 'opaque']) {
    assert.equal(rawTokens({ kind, bytes: 3000000, textEstimate: 400 }), null);
  }
  assert.equal(rawTokens({ kind: 'user', bytes: 1000 }), null);
  assert.equal(rawTokens({ kind: 'user', bytes: 1000, textEstimate: 0 }), 0);
});

test('calibration preserves raw estimates, exact totals and distinct missing vs zero usage', () => {
  const raw = [3, null, 3, 3];
  for (const target of [0, 1, 7, 9, 30000]) {
    const parts = anchorTokens(raw, target);
    assert.equal(parts[1], null);
    assert.equal(
      parts.reduce((s, n) => s + (n ?? 0), 0),
      target
    );
  }
  assert.deepEqual(anchorTokens(raw, null), [3, null, 3, 3]);
  assert.deepEqual(anchorTokens([null, null], 300), [null, null]);
  const items = [
    { kind: 'skill', textEstimate: 550 },
    { kind: 'image', bytes: 123456 },
  ];
  assert.deepEqual(estimateBlocks(null, items), [null, null]);
  assert.deepEqual(estimateBlocks(0, items), [0, null]);
  assert.deepEqual(estimateBlocks(30, items), [30, null]);
});

test('interleaved calls and results cannot bias a category by accumulating block rounding', () => {
  const blocks = Array.from({ length: 2000 }, (_, i) => ({ kind: i % 2 ? 'tool_result' : 'tool_call', textEstimate: 1 }));
  const scaled = estimateBlocks(3000, blocks);
  assert.equal(scaled.filter((_, i) => i % 2 === 0).reduce((a, n) => a + n, 0), 1500);
  assert.equal(scaled.filter((_, i) => i % 2 === 1).reduce((a, n) => a + n, 0), 1500);
});
