import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const { outputText } = ts.transpileModule(readFileSync(new URL('./context-inspector-utils.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const deps = ts.transpileModule(readFileSync(new URL('../data/attribution.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { buildAllocations, contribution, compareContents, displayPages, prettyJson, imagePreviewSrc } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText.replace('../data/attribution', `data:text/javascript;base64,${Buffer.from(deps.outputText).toString('base64')}`)).toString('base64')}`
);
const blocks = [
  { id: 'a', kind: 'system', bytes: 12, textEstimate: 10, steps: [0, 1, 2] },
  { id: 'b', kind: 'tool_result', bytes: 360, textEstimate: 90, steps: [0] },
  { id: 'c', kind: 'summary', bytes: 10, textEstimate: 10, steps: [1, 2] },
];
const data = {
  blocks,
  steps: [['a', 'b'], ['a', 'c'], ['a', 'c'], [], ['a', 'absent']].map((blockIDs) => ({ blockIDs, available: blockIDs.length > 0 })),
};
const metrics = buildAllocations(
  data,
  [1000, 100, null, 0, 500].map((inputTokens) => ({ inputTokens }))
);
test('contributions use each step estimate denominator, not byte count, and retain unknown coverage', () => {
  assert.deepEqual(contribution(metrics, 'a'), { steps: [0, 1, 2], known: 2, total: 150 });
  assert.deepEqual(contribution(metrics, 'c'), { steps: [1, 2], known: 1, total: 50 });
  assert.equal(metrics.byStep[2].values.get('a'), undefined);
  assert.equal(metrics.byStep[4].values.get('a'), undefined);
});
test('diff separates additions, removals and retained blocks; absent history is not deletion', () => {
  const d = compareContents(metrics, 0, 1);
  assert.deepEqual(d.added, [blocks[2]]);
  assert.deepEqual(d.removed, [blocks[1]]);
  assert.deepEqual(d.kept, [blocks[0]]);
  assert.deepEqual(d.kinds[0], { kind: 'system', before: 100, after: 50, bytes: 0 });
  assert.equal(compareContents(metrics, 1, 2).kinds[0].after, null);
  assert.equal(compareContents(metrics, 0, 3), null);
  assert.equal(compareContents(metrics, 0, 4), null);
});
test('raw pages preserve long Unicode output, newlines, and search treats metacharacters literally', () => {
  const raw = 'a'.repeat(11999) + '🎉' + '中'.repeat(13000) + '\r\nHELLO [world]\nend';
  const p = displayPages(raw, '');
  assert.equal(p.join(''), raw);
  assert.ok(p.every((x) => x.length <= 12000 && x.isWellFormed()));
  assert.deepEqual(displayPages(raw, 'hello ['), ['HELLO [world]\n']);
  assert.deepEqual(displayPages(raw, 'missing'), []);
  assert.deepEqual(displayPages('a\nb\nc', '', 2), ['a\nb\n', 'c']);
});
test('media in diff remains unknown; repeated bytes have no invented token contribution', () => {
  const m = buildAllocations(
    {
      blocks: [
        { id: 'pic', kind: 'image', bytes: 3000000, steps: [0, 1] },
        { id: 'msg', kind: 'user', bytes: 100, textEstimate: 25, steps: [0, 1] },
      ],
      steps: [0, 1].map(() => ({ blockIDs: ['pic', 'msg'], available: true })),
    },
    [{ inputTokens: 300 }, { inputTokens: 400 }]
  );
  assert.deepEqual(contribution(m, 'pic'), { steps: [0, 1], known: 0, total: null });
  assert.deepEqual(compareContents(m, 0, 1).kinds[0], { kind: 'image', before: null, after: null, bytes: 0 });
  assert.equal(m.byStep[1].raw, 25);
  assert.equal(m.byStep[0].raw, 25);
  assert.equal(m.byStep[0].values.get('msg'), 300);
});
test('JSON formatting handles ordinary arrays and refuses malformed or excessive payloads', () => {
  assert.equal(prettyJson('{bad'), null);
  assert.equal(prettyJson('['.repeat(100) + ']'.repeat(100)), null);
  assert.equal(prettyJson('[]'), '[]');
  assert.equal(prettyJson('{"a":1}'), '{\n  "a": 1\n}');
});

test('imagePreviewSrc extracts provider image payloads', () => {
  assert.equal(imagePreviewSrc('{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"QUJD"}}', 'image/jpeg'), 'data:image/jpeg;base64,QUJD');
  assert.equal(imagePreviewSrc('{"type":"image_url","image_url":{"url":"data:image/png;base64,QUJD"}}', ''), 'data:image/png;base64,QUJD');
  assert.equal(imagePreviewSrc('{"type":"input_image","image_url":"https://x.test/a.png"}', ''), 'https://x.test/a.png');
  assert.equal(imagePreviewSrc('{"inline_data":{"mime_type":"image/webp","data":"QUJD"}}', 'image/webp'), 'data:image/webp;base64,QUJD');
  assert.equal(imagePreviewSrc('{"data":"QUJD"}', ''), 'data:image/png;base64,QUJD');
  assert.equal(imagePreviewSrc('not json', 'image/png'), null);
  assert.equal(imagePreviewSrc('{"type":"image"}', 'image/png'), null);
});
test('imagePreviewSrc covers url sources, generated images, bare strings and empty fallthrough', () => {
  assert.equal(imagePreviewSrc('{"type":"image","source":{"type":"url","url":"https://x.test/b.png"}}', ''), 'https://x.test/b.png');
  assert.equal(imagePreviewSrc('{"type":"image_generation_call","result":"QUJD"}', 'image/webp'), 'data:image/webp;base64,QUJD');
  assert.equal(imagePreviewSrc('"data:image/gif;base64,QUJD"', ''), 'data:image/gif;base64,QUJD');
  assert.equal(imagePreviewSrc('"QUJD"', 'image/jpeg'), 'data:image/jpeg;base64,QUJD');
  assert.equal(imagePreviewSrc('"not an image"', 'image/png'), null);
  assert.equal(imagePreviewSrc('{"inlineData":{"mimeType":"image/png","data":"QUJD"}}', 'image/png'), 'data:image/png;base64,QUJD');
  assert.equal(imagePreviewSrc('{"b64_json":"QUJD"}', ''), 'data:image/png;base64,QUJD');
  assert.equal(imagePreviewSrc('{"image_base64":"QUJD"}', ''), 'data:image/png;base64,QUJD');
  assert.equal(imagePreviewSrc('{"url":"https://x.test/c.png"}', ''), 'https://x.test/c.png');
  assert.equal(imagePreviewSrc('{"source":{"data":""},"image_url":{"url":""},"data":"QUJD"}', ''), 'data:image/png;base64,QUJD');
});
