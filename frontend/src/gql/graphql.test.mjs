import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';
import ts from 'typescript';

const sourcePath = join(import.meta.dirname, 'graphql.ts');
const source = readFileSync(sourcePath, 'utf8');
const transpiled = ts
  .transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.ESNext,
      target: ts.ScriptTarget.ES2023,
    },
  })
  .outputText.replaceAll("import { toast } from 'sonner';", 'const toast = { error() {} };')
  .replaceAll("import { ensureFreshAccessToken } from '@/lib/auth-session';", 'const ensureFreshAccessToken = async () => globalThis.__token ?? "";')
  .replaceAll(
    "import { getTokenFromStorage, removeTokenFromStorage, useAuthStore } from '@/stores/authStore';",
    `const getTokenFromStorage = () => globalThis.__token ?? ""; const removeTokenFromStorage = () => { globalThis.__token = ""; };
     const useAuthStore = { getState: () => ({ auth: { reset: () => { globalThis.__token = ""; globalThis.__resets = (globalThis.__resets ?? 0) + 1; } } }) };`
  )
  .replace("'@/lib/api-error-code'", JSON.stringify(new URL('../lib/api-error-code.ts', import.meta.url).href))
  .replace("'@/lib/app-path'", JSON.stringify(new URL('../lib/app-path.ts', import.meta.url).href))
  .replace("'@/lib/auth-redirect'", JSON.stringify(new URL('../lib/auth-redirect.ts', import.meta.url).href))
  .replaceAll("import i18n from '@/lib/i18n';", 'const i18n = { t: (key) => key };')
  .replaceAll(
    "import { getCompanyRequestHeaders, useCompanyStore } from '@/stores/companyStore';",
    `const getCompanyRequestHeaders = () => globalThis.__companyHeaders ?? {};
     const useCompanyStore = { getState: () => ({ setSelectedCompanyId: (id) => { globalThis.__selectedCompanyId = id; } }) };`
  );

const moduleUrl = `data:text/javascript;base64,${Buffer.from(transpiled).toString('base64')}`;
const { graphqlRequest, isUnauthorizedGraphQLError } = await import(moduleUrl);

test('sends GraphQL requests to the current deployment', async (t) => {
  const previousDocument = globalThis.document;
  const previousFetch = globalThis.fetch;
  globalThis.document = { querySelector: () => ({ content: '/apps/axonhub' }) };
  globalThis.fetch = async (url) => {
    assert.equal(url, '/apps/axonhub/admin/graphql');
    return Response.json({ data: { version: 'test' } });
  };
  t.after(() => {
    globalThis.document = previousDocument;
    globalThis.fetch = previousFetch;
  });

  const { graphqlRequest: request } = await import(`${moduleUrl}#prefixed`);
  assert.deepEqual(await request('query Version { version }'), { version: 'test' });
});

test('sends X-Company-ID while a platform admin views another company', async (t) => {
  const previousFetch = globalThis.fetch;
  const sent = [];
  globalThis.fetch = async (_url, init) => {
    sent.push(init.headers);
    return Response.json({ data: { ok: true } });
  };
  t.after(() => {
    globalThis.fetch = previousFetch;
    delete globalThis.__companyHeaders;
  });

  await graphqlRequest('query A { ok }');
  assert.equal(sent[0]['X-Company-ID'], undefined);

  globalThis.__companyHeaders = { 'X-Company-ID': 'gid://axonhub/Company/3' };
  await graphqlRequest('query A { ok }', undefined, { 'X-Project-ID': 'gid://axonhub/Project/9' });
  assert.equal(sent[1]['X-Company-ID'], 'gid://axonhub/Company/3');
  assert.equal(sent[1]['X-Project-ID'], 'gid://axonhub/Project/9');
});

test('does not classify upstream unauthorized provider failures as login expiration', () => {
  const error = {
    message: 'model fetch returned error: failed to fetch models: GET - https://provider.example/v1/models with status 401 Unauthorized',
    path: ['syncChannelModels'],
  };

  assert.equal(isUnauthorizedGraphQLError(error), false);
});

test('classifies explicit GraphQL authentication codes as login expiration', () => {
  assert.equal(isUnauthorizedGraphQLError({ extensions: { code: 'UNAUTHENTICATED' } }), true);
});

test('a 401 without a session does not leave the OIDC callback', async (t) => {
  const redirects = [];
  const previousWindow = globalThis.window;
  const previousFetch = globalThis.fetch;
  globalThis.window = {
    location: {
      pathname: '/oauth/oidc/idp-callback',
      search: '?code=abc',
      hash: '',
      set href(value) {
        redirects.push(value);
      },
    },
  };
  globalThis.fetch = async () =>
    new Response(JSON.stringify({ error: { type: 'Unauthorized', message: 'API key is required' } }), {
      status: 401,
      headers: { 'content-type': 'application/json' },
    });
  t.after(() => {
    globalThis.window = previousWindow;
    globalThis.fetch = previousFetch;
  });

  await assert.rejects(
    () => graphqlRequest('query PluginUIEntries { pluginUIEntries { pages { key } } }'),
    (error) => {
      assert.equal(error instanceof Error && error.message, 'Unauthorized');
      return true;
    }
  );
  assert.deepEqual(redirects, []);
});

function stubBrowser(t, status, body) {
  const redirects = [];
  const previousWindow = globalThis.window;
  const previousFetch = globalThis.fetch;
  globalThis.window = {
    location: {
      pathname: '/project/playground',
      search: '',
      hash: '',
      origin: 'http://localhost',
      set href(value) {
        redirects.push(value);
      },
    },
  };
  globalThis.fetch = async () =>
    new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });
  globalThis.__token = 'session-token';
  globalThis.__selectedCompanyId = 'gid://axonhub/Company/3';
  globalThis.__resets = 0;
  t.after(() => {
    globalThis.window = previousWindow;
    globalThis.fetch = previousFetch;
    delete globalThis.__token;
    delete globalThis.__selectedCompanyId;
    delete globalThis.__resets;
  });

  return redirects;
}

test('a company_suspended 403 signs out and clears the company selection', async (t) => {
  const redirects = stubBrowser(t, 403, { error: { type: 'Forbidden', message: 'Company is suspended', code: 'company_suspended' } });

  await assert.rejects(
    () => graphqlRequest('query Me { me { id } }'),
    (error) => {
      assert.equal(error.message, 'common.errors.companySuspended');
      assert.equal(error.isAuthError, true);
      return true;
    }
  );
  assert.equal(globalThis.__token, '');
  assert.equal(globalThis.__resets, 1);
  assert.equal(globalThis.__selectedCompanyId, null);
  assert.equal(redirects.length, 1);
  assert.match(redirects[0], /\/sign-in/);
});

test('a plain 403 keeps the session', async (t) => {
  const redirects = stubBrowser(t, 403, { error: { type: 'Forbidden', message: 'permission denied' } });

  await assert.rejects(
    () => graphqlRequest('query Me { me { id } }'),
    (error) => {
      assert.equal(error.message, 'Forbidden');
      assert.equal(error.isAuthError, false);
      return true;
    }
  );
  assert.equal(globalThis.__token, 'session-token');
  assert.equal(globalThis.__selectedCompanyId, 'gid://axonhub/Company/3');
  assert.deepEqual(redirects, []);
});
