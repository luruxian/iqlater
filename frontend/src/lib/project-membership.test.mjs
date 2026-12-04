import assert from 'node:assert/strict';
import test from 'node:test';
import { canSelectUnjoinedProjects, isProjectSelectionValid } from './project-membership.ts';

test('returns false before user data resolves', () => {
  assert.equal(isProjectSelectionValid(undefined, 'proj-1'), false);
  assert.equal(isProjectSelectionValid(null, 'proj-1'), false);
});

test('returns true when no project is selected', () => {
  assert.equal(isProjectSelectionValid({ projects: [] }, null), true);
  assert.equal(isProjectSelectionValid({ projects: [] }, undefined), true);
});

test('returns false when the selected project is not in memberships', () => {
  assert.equal(
    isProjectSelectionValid({ projects: [{ projectID: 'proj-a' }] }, 'proj-b'),
    false,
  );
});

test('accepts an unjoined project listed in accessible projects', () => {
  const me = { projects: [{ projectID: 'proj-a' }], isOwner: true };
  assert.equal(isProjectSelectionValid(me, 'proj-b', ['proj-a', 'proj-b']), true);
  assert.equal(isProjectSelectionValid(me, 'proj-c', ['proj-a', 'proj-b']), false);
  // Accessible list still loading.
  assert.equal(isProjectSelectionValid(me, 'proj-b', undefined), false);
});

test('only company admins or foreign-company viewers may select unjoined projects', () => {
  assert.equal(canSelectUnjoinedProjects({ isOwner: true }, null), true);
  assert.equal(canSelectUnjoinedProjects({ isOwner: false }, 'company-2'), true);
  assert.equal(canSelectUnjoinedProjects({ isOwner: false }, null), false);
  assert.equal(canSelectUnjoinedProjects(undefined, 'company-2'), false);
});

test('returns true when the selected project is in memberships', () => {
  assert.equal(
    isProjectSelectionValid({ projects: [{ projectID: 'proj-a' }] }, 'proj-a'),
    true,
  );
});