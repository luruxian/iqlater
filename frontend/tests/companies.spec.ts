// 职责: 端到端验证公司管理页、公司切换器和只读提示条，以及非平台用户看不到公司管理和平台级菜单。
// 关联文件:
//   frontend/src/features/companies/index.tsx
//   frontend/src/components/layout/company-switcher.tsx
//   frontend/src/config/route-permission.ts
//   frontend/tests/auth.utils.ts
// 遵循的 Rules:
//   .agents/rules/e2e.md
import { test, expect, type APIRequestContext, type Page } from '@playwright/test'
import { gotoAndEnsureAuth, signInAsAdmin } from './auth.utils'

// Type declaration for process
declare const process: {
  env: Record<string, string | undefined>
}

const OWNER = {
  email: process.env.AXONHUB_ADMIN_EMAIL || 'my@example.com',
  password: process.env.AXONHUB_ADMIN_PASSWORD || 'pwd123456',
}

async function ownerGraphQL<T>(request: APIRequestContext, query: string, variables: Record<string, unknown> = {}): Promise<T> {
  const signin = await request.post('/admin/auth/signin', { data: OWNER })
  expect(signin.ok()).toBeTruthy()
  const token = (await signin.json()).token as string
  const response = await request.post('/admin/graphql', {
    headers: { Authorization: `Bearer ${token}` },
    data: { query, variables },
  })
  const body = await response.json()
  if (body.errors) throw new Error(JSON.stringify(body.errors))
  return body.data as T
}

function companyRow(page: Page, name: string) {
  return page.getByTestId('companies-table').locator('tbody tr').filter({ hasText: name })
}

async function switchCompany(page: Page, name: string) {
  await page.getByTestId('company-switcher').click()
  await page.getByRole('menuitem', { name: new RegExp(name) }).click()
}

test.describe('Company management (platform admin)', () => {
  test.describe.configure({ mode: 'serial' })

  test('creates a company, invites its admin, views it read-only and suspends it', async ({ page }) => {
    test.setTimeout(90000)
    const name = `pw-test-Acme ${Date.now().toString().slice(-6)}`

    await gotoAndEnsureAuth(page, '/companies')
    await expect(page.getByTestId('companies-table')).toBeVisible()

    // Create the company.
    await page.getByTestId('create-company-button').click()
    const createDialog = page.getByRole('dialog')
    await expect(createDialog).toBeVisible()
    await createDialog.getByTestId('company-name-input').fill(name)
    await createDialog.getByTestId('create-company-submit').click()
    await expect(createDialog).not.toBeVisible()

    const row = companyRow(page, name)
    await expect(row).toBeVisible()
    await expect(row).toContainText(/Active|正常/)

    // Generate the company admin invitation link.
    await row.getByTestId('company-invite-admin-button').click()
    const inviteDialog = page.getByRole('dialog')
    await expect(inviteDialog).toBeVisible()
    await inviteDialog.getByTestId('company-invite-generate').click()
    await expect(inviteDialog.getByTestId('company-invite-link')).toHaveValue(/\/sign-up\?invite=/)
    await page.keyboard.press('Escape')
    await expect(inviteDialog).not.toBeVisible()

    // Switch into the new company: the read-only banner appears and it has no departments.
    await switchCompany(page, name)
    await expect(page.getByTestId('company-readonly-banner')).toContainText(name)

    await page.goto('/projects')
    await expect(page.getByTestId('company-readonly-banner')).toContainText(name)
    const projectsTable = page.locator('table[data-testid="projects-table"]')
    await expect(projectsTable).toBeVisible()
    await expect(projectsTable.locator('tbody tr')).toHaveCount(1)
    await expect(projectsTable.locator('tbody tr td')).toHaveCount(1)

    // Company management still works while viewing the company: suspend it.
    await page.goto('/companies')
    await expect(row).toBeVisible()
    await row.getByTestId('company-status-button').click()
    const confirm = page.getByRole('alertdialog')
    await expect(confirm).toBeVisible()
    await confirm.getByRole('button', { name: /^(Suspend|停用)$/ }).click()
    await expect(row).toContainText(/Suspended|已停用/)

    // Return to the own company; the banner disappears.
    await page.getByTestId('company-switcher').click()
    await page.getByTestId('company-switcher-own').click()
    await expect(page.getByTestId('company-readonly-banner')).toHaveCount(0)
  })
})

test.describe('Company management (non platform admin)', () => {
  test('platform-company user without platform admin cannot see or open company management', async ({ page, request }) => {
    test.setTimeout(60000)
    const email = `pw-test-company-user-${Date.now()}@example.com`
    await ownerGraphQL(request, `mutation ($input: CreateUserInput!) { createUser(input: $input) { id } }`, {
      input: { email, password: 'pwd123456', firstName: 'Company', lastName: 'Viewer', scopes: ['read_channels'] },
    })

    await page.goto('/sign-in')
    await signInAsAdmin(page, { email, password: 'pwd123456' })

    await page.goto('/channels')
    await expect(page.locator('a[href$="/companies"]')).toHaveCount(0)
    await expect(page.getByTestId('company-switcher')).toHaveCount(0)

    await page.goto('/companies')
    await expect(page.getByText(/Access Denied|访问被拒绝/)).toBeVisible()
    await expect(page.getByTestId('companies-table')).toHaveCount(0)
  })

  test('customer company admin registers via invitation and sees no platform-level pages', async ({ page, request }) => {
    test.setTimeout(90000)
    const suffix = Date.now().toString().slice(-6)
    const companyName = `pw-test-Customer ${suffix}`
    const created = await ownerGraphQL<{ createCompany: { id: string } }>(
      request,
      `mutation ($name: String!) { createCompany(name: $name) { id } }`,
      { name: companyName }
    )
    const invitation = await ownerGraphQL<{ createCompanyAdminInvitation: { token: string } }>(
      request,
      `mutation ($id: ID!) { createCompanyAdminInvitation(companyID: $id, expiresInHours: 24) { token } }`,
      { id: created.createCompany.id }
    )

    await page.goto(`/sign-up?invite=${encodeURIComponent(invitation.createCompanyAdminInvitation.token)}`)
    await expect(page.getByTestId('invitation-target')).toContainText(companyName)

    const fill = async (email: string) => {
      await page.locator('input[name="email"]').fill(email)
      await page.locator('input[name="firstName"]').fill('Customer')
      await page.locator('input[name="lastName"]').fill('Admin')
      await page.locator('input[name="password"]').fill('pwd123456')
      await page.locator('input[name="confirmPassword"]').fill('pwd123456')
      await page.getByRole('button', { name: /Complete registration|完成注册|Register|注册/i }).click()
    }

    // The platform owner's email belongs to the platform company.
    await fill(OWNER.email)
    await expect(page.getByText(/already belongs to another company|已属于其他公司/)).toBeVisible()

    await fill(`pw-test-customer-admin-${suffix}@example.com`)
    await page.waitForURL((url) => !url.toString().includes('/sign-up'), { timeout: 15000 })

    await page.goto('/channels')
    await expect(page.locator('a[href$="/channels"]').first()).toBeVisible()
    for (const path of ['/companies', '/system', '/data-storages', '/plugins']) {
      await expect(page.locator(`a[href$="${path}"]`)).toHaveCount(0)
    }
    await expect(page.getByTestId('company-switcher')).toHaveCount(0)

    await page.goto('/system')
    await expect(page.getByText(/Access Denied|访问被拒绝/)).toBeVisible()
  })
})
