import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const { outputText } = ts.transpileModule(readFileSync(new URL('./sessions.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { describeSession, findSessions, linkedTasks, oversizedCount, pendingTitleIDs, sessionCoverage, sessionGroups } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);
const session = {
  key: 'session-12',
  client: 'harness',
  auxiliary: false,
  startedAt: '2026-12-18T18:59:57Z',
  endedAt: '2026-12-19T08:00:00Z',
  durationMs: 4000,
  firstUserQuery: 'Hello 世界',
  userID: '7',
  rounds: [
    { durationMs: 3000, endedAt: '2026-12-18T19:00:00Z', userID: '7', firstUserQuery: ' ' },
    { durationMs: 1000, endedAt: '2026-12-19T08:00:00Z', userID: '7', firstUserQuery: 'Hello 世界' },
  ],
  summary: { roundCount: 2, inputTokens: 330, outputTokens: 2, cachedTokens: 200, anomalyRoundCount: 0, coverage: { callsWithUsage: 1 } },
};
const row = describeSession(session, new Map([['7', 'Mary']]));

test('session totals omit idle time and do not add cached tokens twice', () => {
  assert.equal(row.duration, 4000);
  assert.equal(row.tokens, 332);
  assert.equal(row.latest, session.rounds[1].endedAt);
  assert.equal(row.title, 'Hello 世界');
});
test('auxiliary prompts are not session titles; no member data without permission', () => {
  const auxiliary = describeSession({ ...session, auxiliary: true }, null);
  assert.equal(auxiliary.title, '');
  assert.equal(auxiliary.member, undefined);
  assert.equal(findSessions([auxiliary], 'Hello', 'recent').length, 0);
});
test('search by question, member and id without modifying the source order', () => {
  const rows = [row, { ...row, recent: row.recent + 1, duration: 500 }];
  assert.equal(findSessions(rows, 'heLLo', 'recent')[0], rows[1]);
  assert.equal(findSessions(rows, 'mary', 'duration')[0], row);
  assert.equal(findSessions(rows, 'SESSION-12', 'rounds').length, 2);
  assert.equal(rows[0], row);
});
test('unknown usage is distinct from an observed zero', () => {
  const unknown = describeSession({ ...session, summary: { ...session.summary, coverage: { callsWithUsage: 0 } } }, null);
  assert.ok(unknown.tokens < 0);
  assert.equal(findSessions([unknown, { ...row, tokens: 0 }], '', 'tokens')[0].tokens, 0);
});

test('English questions remain searchable as written regardless of wording', () => {
  assert.deepEqual(sessionGroups, ['user', 'agent']);
  for (const firstUserQuery of [
    'Please review my code.',
    'Connectivity test. Do not use tools. Reply with exactly RELAY_OK and nothing else.',
    'Read the file probe.txt in the current directory with your file reading tool and reply with only its first word.',
  ]) {
    const user = describeSession({ ...session, firstUserQuery, rounds: [] }, null);
    assert.equal(user.group, 'user');
    assert.equal(user.title, firstUserQuery);
    assert.deepEqual(findSessions([user], firstUserQuery, 'recent'), [user]);
  }
});

test('only auxiliary sessions use the task name', () => {
  const agent = describeSession({ ...session, auxiliary: true, taskName: 'Review logs' }, null);
  assert.equal(agent.group, 'agent');
  assert.equal(agent.title, 'Review logs');
});

test('only explicit parent and round IDs attach subtasks; concurrent tasks do not change main totals', () => {
  const main = { ...session, durationMs: 3000, rounds: [{ ...session.rounds[0], id: 'r1' }] };
  const child = (key, parentKey, parentRoundID) => describeSession({ ...session, key, auxiliary: true, parentKey, parentRoundID }, null);
  const children = [
    child('a', main.key, 'r1'),
    child('b', main.key, 'r1'),
    child('c', null, null),
    child('d', 'other', 'r1'),
    child('e', main.key, 'missing'),
  ];
  const tasks = linkedTasks(children, main);
  assert.deepEqual(tasks.byRound.get('r1'), children.slice(0, 2));
  assert.deepEqual(tasks.unplaced, [children[4]]);
  assert.equal(describeSession(main, null).duration, 3000);
  assert.equal(describeSession(main, null).tokens, 332);
});

test('coverage only includes visible sessions', () => {
  const visible = {
    ...session,
    summary: { ...session.summary, coverage: { callCount: 4, callsWithUsage: 3, callsWithLatency: 2, truncated: false } },
  };
  const rows = [describeSession(visible, null), describeSession({ ...visible, auxiliary: true }, null)];
  assert.deepEqual(sessionCoverage(rows.filter((r) => r.group === 'user')), visible.summary.coverage);
  assert.equal(sessionCoverage([]).callCount, 0);
});

test('summary rows never read nested rounds, even for title, member and time sort', () => {
  const summaryOnly = { ...session, get rounds() { throw Error('unexpected round traversal'); } };
  const item = describeSession(summaryOnly, new Map([['7', 'Mary']]));
  assert.equal(item.title, 'Hello 世界');
  assert.equal(item.member, 'Mary');
  assert.equal(item.duration, 4000);
  assert.equal(item.rounds, 2);
  assert.equal(item.latest, session.endedAt);
  assert.equal(findSessions([item], 'mary', 'recent')[0], item);
});

test('list GraphQL selections omit rounds until drill-down and keep global ranking separate', async () => {
  const src = readFileSync(new URL('./round-insights.ts', import.meta.url), 'utf8');
  const querySrc = src.slice(src.indexOf('const FAILURE_COUNT_FIELDS'), src.indexOf('const ROUND_INSIGHT_QUERY ='));
  const { outputText } = ts.transpileModule(querySrc + '\nexport { listQuery };', { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 } });
  const { listQuery } = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);
  const list = listQuery(true, false);
  assert.doesNotMatch(list, /\brounds\s*\{/);
  assert.match(list, /startedAt endedAt durationMs userID firstUserQuery threadID title titlePending/);
  assert.match(listQuery(true, true), /sessions\s*\{[\s\S]*\brounds\s*\{/);
  assert.doesNotMatch(listQuery(false, false), /\bsessions\s*\{/);
  assert.match(listQuery(false, false), /\brounds\s*\{/);
  // The schema defaults a missing field to 0, which would silently hide the notice.
  assert.match(list, /\boversizedTraces\b/);
  assert.match(listQuery(false, false), /\boversizedTraces\b/);
});

test('title replaces the opening question and both are searchable', () => {
  const titled = describeSession({ ...session, title: '端口改为 3430', threadID: 't1', titlePending: false }, null);
  assert.equal(titled.title, '端口改为 3430');
  assert.equal(titled.question, 'Hello 世界');
  assert.equal(findSessions([titled], '3430', 'recent').length, 1);
  assert.equal(findSessions([titled], 'hello', 'recent').length, 1);
  assert.equal(describeSession({ ...session, title: null }, null).title, 'Hello 世界');
});

test('only pending user sessions on the page are refreshed', () => {
  const make = (extra) => describeSession({ ...session, title: null, titlePending: true, ...extra }, null);
  assert.deepEqual(
    pendingTitleIDs([
      make({ threadID: 't1' }),
      make({ threadID: 't1' }),
      make({ threadID: null }),
      make({ threadID: 't2', titlePending: false }),
      make({ threadID: 't3', auxiliary: true }),
    ]),
    ['t1']
  );
});

test('the oversized notice needs at least one skipped session', () => {
  assert.equal(oversizedCount(undefined), 0);
  assert.equal(oversizedCount({ oversizedTraces: 0 }), 0);
  assert.equal(oversizedCount({ oversizedTraces: 2 }), 2);
});
