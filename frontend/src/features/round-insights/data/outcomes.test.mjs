import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const { outputText } = ts.transpileModule(readFileSync(new URL('./outcomes.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { combineOutcomes, failedExecution, statuses } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);
const base = {
  roundCount: 0,
  anomalyEventCount: 0,
  anomalyRoundCount: 0,
  canceledCalls: 0,
  ...Object.fromEntries(statuses.map((s) => [s + 'Rounds', 0])),
};

test('merge visible sessions by eligible rounds, not by averaging rates', () => {
  const result = combineOutcomes([
    {
      ...base,
      roundCount: 5,
      runningRounds: 1,
      canceledRounds: 1,
      canceledCalls: 2,
      recoveredRounds: 1,
      partialRounds: 1,
      completedRounds: 1,
      anomalyEventCount: 4,
      anomalyRoundCount: 2,
    },
    { ...base, roundCount: 1, failedRounds: 1, anomalyEventCount: 1, anomalyRoundCount: 1 },
  ]);
  assert.equal(result.rate, 0.25);
  assert.equal(result.eligible, 4);
  assert.equal(result.anomalyEventCount, 5);
  assert.equal(result.anomalyRoundCount, 3);
  assert.equal(result.canceledCalls, 2);
  assert.equal(statuses.length, 6);
  for (const s of statuses) assert.equal(result[s + 'Rounds'], 1);
});
test('no denominator differs from a genuine zero final failure rate', () => {
  assert.equal(combineOutcomes([]).rate, null);
  assert.equal(combineOutcomes([{ ...base, roundCount: 3, canceledRounds: 1, runningRounds: 2 }]).rate, null);
  assert.equal(combineOutcomes([{ ...base, roundCount: 1, recoveredRounds: 1, anomalyEventCount: 3, anomalyRoundCount: 1 }]).rate, 0);
});
test('only failed executions are styled as failures', () => {
  for (const status of ['processing', 'pending', 'completed', 'canceled']) assert.equal(failedExecution({ status, failure: null }), false);
  assert.equal(failedExecution({ status: 'failed', failure: { class: 'canceled' } }), false);
  assert.equal(failedExecution({ status: 'failed', failure: { class: 'timeout' } }), true);
});
