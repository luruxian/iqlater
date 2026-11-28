import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';
import ts from 'typescript';

const source = ts.transpileModule(readFileSync(new URL('./delete-permission.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2023 },
}).outputText;
const exports = {};
vm.runInNewContext(source, { exports });
const { canDeleteApiKey } = exports;

const me = 'gid://axonhub/User/2';
const member = { canWrite: true, isSystemOwner: false, isProjectOwner: false, currentUserId: me };

test('member can delete own personal key even when the list query omits the user edge', () => {
  // Members without read_users get userID but no user { id } in the list query.
  assert.equal(canDeleteApiKey({ type: 'personal', userID: me, user: null }, member), true);
});

test('member cannot delete other personal keys or project-level keys', () => {
  assert.equal(canDeleteApiKey({ type: 'personal', userID: 'gid://axonhub/User/3' }, member), false);
  assert.equal(canDeleteApiKey({ type: 'user', userID: me }, member), false);
  assert.equal(canDeleteApiKey({ type: 'personal', userID: me }, { ...member, canWrite: false }), false);
});

test('owners delete any key except noauth', () => {
  const owner = { ...member, isProjectOwner: true };
  assert.equal(canDeleteApiKey({ type: 'service_account', userID: 'gid://axonhub/User/9' }, owner), true);
  assert.equal(canDeleteApiKey({ type: 'noauth', userID: me }, { ...member, isSystemOwner: true }), false);
});
