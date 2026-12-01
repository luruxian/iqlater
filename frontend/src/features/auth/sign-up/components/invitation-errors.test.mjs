import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const source = readFileSync(new URL('./invitation-errors.ts', import.meta.url), 'utf8');
const code = ts
  .transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 } })
  .outputText.replace("'@/lib/api-error-code'", JSON.stringify(new URL('../../../../lib/api-error-code.ts', import.meta.url).href));
const { invitationErrorMessage } = await import(`data:text/javascript,${encodeURIComponent(code)}`);

const t = (key) => `t:${key}`;
const apiError = (message, response) => Object.assign(new Error(message), { response });

test('matches the email-belongs-to-other-company error by its code', () => {
  const err = apiError('some reworded message', { error: { message: 'some reworded message', code: 'email_belongs_to_other_company' } });
  assert.equal(invitationErrorMessage(err, t), 't:invitation.errors.emailBelongsToOtherCompany');
});

test('falls back to the English text without a code', () => {
  assert.equal(
    invitationErrorMessage(new Error('This email already belongs to another company'), t),
    't:invitation.errors.emailBelongsToOtherCompany'
  );
  assert.equal(invitationErrorMessage(new Error('invitation expired'), t), 'invitation expired');
  assert.equal(invitationErrorMessage('x', t), 't:common.errors.internalServerError');
});
