import assert from 'node:assert/strict';
import test from 'node:test';
import { isScopeEffective, resolveForeignCompanyId } from './company-access.ts';

const platformAdmin = { companyID: 'gid://axonhub/Company/1', isPlatformAdmin: true, companyIsPlatform: true };
const customerOwner = { companyID: 'gid://axonhub/Company/2', isPlatformAdmin: false, companyIsPlatform: false };

test('platform scopes only take effect for platform company users', () => {
  for (const scope of ['read_settings', 'write_settings', 'read_data_storages', 'write_data_storages', 'read_plugins', 'write_plugins']) {
    assert.equal(isScopeEffective(platformAdmin, scope), true, scope);
    assert.equal(isScopeEffective(customerOwner, scope), false, scope);
    assert.equal(isScopeEffective({}, scope), false, `${scope} fails closed without company info`);
  }
  assert.equal(isScopeEffective(customerOwner, 'read_channels'), true);
  assert.equal(isScopeEffective(null, 'read_requests'), true);
});

test('only a platform admin viewing another company is in a foreign view', () => {
  assert.equal(resolveForeignCompanyId(platformAdmin, 'gid://axonhub/Company/3'), 'gid://axonhub/Company/3');
  assert.equal(resolveForeignCompanyId(platformAdmin, platformAdmin.companyID), null);
  assert.equal(resolveForeignCompanyId(platformAdmin, null), null);
  assert.equal(resolveForeignCompanyId(customerOwner, 'gid://axonhub/Company/3'), null, 'stale selection of a non-admin is ignored');
  assert.equal(resolveForeignCompanyId(null, 'gid://axonhub/Company/3'), null);
});
