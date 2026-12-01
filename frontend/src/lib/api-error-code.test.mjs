import assert from 'node:assert/strict';
import test from 'node:test';
import { isCompanySuspendedResponse, readErrorCode } from './api-error-code.ts';

test('reads the error code from REST and OIDC error bodies', () => {
  assert.equal(readErrorCode({ error: { type: 'Forbidden', message: 'Company is suspended', code: 'company_suspended' } }), 'company_suspended');
  assert.equal(readErrorCode({ error: 'Company is suspended', code: 'company_suspended' }), 'company_suspended');
  assert.equal(readErrorCode({ error: { message: 'permission denied' } }), undefined);
  assert.equal(readErrorCode(null), undefined);
  assert.equal(readErrorCode('company_suspended'), undefined);
});

test('only a 403 with the company_suspended code is a suspended company', () => {
  const body = { error: { message: 'Company is suspended', code: 'company_suspended' } };
  assert.equal(isCompanySuspendedResponse(403, body), true);
  assert.equal(isCompanySuspendedResponse(401, body), false);
  assert.equal(isCompanySuspendedResponse(403, { error: { message: 'Company is suspended' } }), false, 'message alone is not enough');
  assert.equal(isCompanySuspendedResponse(403, { error: { message: 'permission denied' } }), false);
});
