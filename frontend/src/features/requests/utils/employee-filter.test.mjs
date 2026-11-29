import assert from 'node:assert/strict';
import test from 'node:test';
import { buildEmployeeWhereClause } from './employee-filter.ts';

test('matches requests attributed directly or through the API key creator', () => {
  assert.deepEqual(buildEmployeeWhereClause(['gid://axonhub/user/3', 'gid://axonhub/user/12']), {
    or: [
      { userIDIn: [3, 12] },
      { hasAPIKeyWith: [{ userIDIn: ['gid://axonhub/user/3', 'gid://axonhub/user/12'] }] },
    ],
  });
});

test('returns no condition when nothing usable is selected', () => {
  assert.equal(buildEmployeeWhereClause([]), undefined);
  assert.equal(buildEmployeeWhereClause(['gid://axonhub/user/abc', 'gid://axonhub/user/', 'gid://axonhub/user/-1']), undefined);
});

test('drops malformed IDs from both branches', () => {
  assert.deepEqual(buildEmployeeWhereClause(['gid://axonhub/user/x', 'gid://axonhub/user/5']), {
    or: [{ userIDIn: [5] }, { hasAPIKeyWith: [{ userIDIn: ['gid://axonhub/user/5'] }] }],
  });
});
