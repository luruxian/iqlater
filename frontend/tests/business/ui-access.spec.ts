// 职责: 业务验收 UI-12+1、UI-14、UI-15、UI-16、UI-17：员工隐私、组织隔离、合计对账、费用核算与个人预算拦截。
// 关联文件:
//   frontend/tests/business/helpers.ts
//   frontend/src/features/requests/components/request-detail-page.tsx
//   frontend/src/features/usage-statistics/index.tsx
//   internal/server/orchestrator/member_budget.go
//   internal/server/gql/project_member_budget.graphql
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   UI-17 按"个人预算超额自动拦截"判定（用户 2026-12-08 确认）；花费等于预算不算超额。
//   组织 B 使用 seed-env.sh 创建的 e2e-org-B 及其从开发库复制的渠道。
import { test, expect, type APIRequestContext } from '@playwright/test'
import {
  MODEL_A,
  PASSWORD,
  assistantMessages,
  createEmployee,
  db,
  dbValue,
  gql,
  openPlayground,
  ownerToken,
  requestsOf,
  sendAndWait,
  signInPage,
  signInToken,
  uid,
  usageOf,
} from './helpers'

const requestDetailPath = (id: number) => `/project/requests/${encodeURIComponent(`gid://axonhub/Request/${id}`)}`

test('UI-12+1 员工隐私', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-priv-a' })
  const b = await createEmployee(request, { prefix: 'e2e-priv-b' })
  const secret = uid('SECRET-B')

  // B 先产生一条私有调用。
  const bPage = await page.context().browser()!.newContext().then((c) => c.newPage())
  await signInPage(bPage, b.email)
  await openPlayground(bPage, MODEL_A)
  await sendAndWait(bPage, `Reply with OK. Note: ${secret}`)
  const bReq = requestsOf(b.id)[0]
  expect(bReq).toBeTruthy()
  // 正向对照：B 自己能用同一链接看到内容，证明链接格式正确。
  await bPage.goto(requestDetailPath(bReq.id))
  await expect(bPage.getByText(secret).first(), 'B 能打开自己的请求详情').toBeVisible({ timeout: 20000 })

  await signInPage(page, a.email)
  // A 查看个人用量：看不到 B。
  await page.goto('/project/usage-stats')
  await page.waitForLoadState('networkidle')
  await page.screenshot({ path: test.info().outputPath('a-usage-stats.png'), fullPage: true })
  await expect(page.getByRole('row').filter({ hasText: b.email.split('@')[0] })).toHaveCount(0)
  await page.goto('/project/requests')
  await page.waitForLoadState('networkidle')
  await expect(page.getByText(secret)).toHaveCount(0)

  // A 用复制来的 B 的请求详情链接。
  await page.goto(requestDetailPath(bReq.id))
  await page.waitForLoadState('networkidle')
  await page.screenshot({ path: test.info().outputPath('a-opens-b-request.png'), fullPage: true })
  await expect(page.getByText(secret)).toHaveCount(0)
  await expect(page.getByText(/not found|no permission|access denied|无权|不存在|未找到|forbidden/i).first()).toBeVisible()

  // 接口层：A 查询 B 的请求不返回数据。
  const res = await gql(request, a.token, `query($id: ID!) { node(id: $id) { id ... on Request { requestBody } } }`, {
    id: `gid://axonhub/Request/${bReq.id}`,
  }, { 'X-Project-ID': 'gid://axonhub/Project/1' })
  expect(JSON.stringify(res.data ?? {})).not.toContain(secret)
  const budgets = await gql(request, a.token, `{ projectMemberBudgets { userID } }`, {}, { 'X-Project-ID': 'gid://axonhub/Project/1' })
  const ids = (budgets.data?.projectMemberBudgets ?? []).map((r: any) => String(r.userID))
  expect(ids.some((id: string) => id.endsWith(`/${b.id}`))).toBe(false)
  await bPage.context().close()
})

async function orgBSetup(request: APIRequestContext) {
  const owner = await ownerToken(request)
  const orgId = dbValue(`select id from companies where name='e2e-org-B'`)
  expect(orgId, '已执行 seed-env.sh').not.toBe('')
  const inv = await gql(request, owner, `mutation($id: ID!) { createCompanyAdminInvitation(companyID: $id, expiresInHours: 24) { token } }`, {
    id: `gid://axonhub/Company/${orgId}`,
  })
  expect(inv.errors, JSON.stringify(inv.errors)).toBeFalsy()
  const adminEmail = `${uid('e2e-orgb-admin')}@example.com`
  const reg = await request.post(`/auth/invitations/${encodeURIComponent(inv.data.createCompanyAdminInvitation.token)}/register`, {
    data: { email: adminEmail, password: PASSWORD, firstName: 'OrgB', lastName: 'Admin' },
  })
  expect(reg.ok(), await reg.text()).toBeTruthy()
  const adminToken = (await reg.json()).token as string
  const proj = await gql(request, adminToken, `mutation($input: CreateProjectInput!) { createProject(input: $input) { id } }`, {
    input: { name: uid('e2e-orgb-dept') },
  })
  expect(proj.errors, JSON.stringify(proj.errors)).toBeFalsy()
  const projectGid = proj.data.createProject.id as string
  const employee = await createEmployee(request, { prefix: 'e2e-orgb-emp', adminToken, projectGid })
  return { adminEmail, adminToken, projectGid, employee }
}

test('UI-14 组织隔离', async ({ browser, request }) => {
  const orgB = await orgBSetup(request)
  const a = await createEmployee(request, { prefix: 'e2e-orga-emp' })
  const secretA = uid('SECRET-ORGA')
  const secretB = uid('SECRET-ORGB')

  const ca = await browser.newContext()
  const pa = await ca.newPage()
  await signInPage(pa, a.email)
  await openPlayground(pa, MODEL_A)
  await sendAndWait(pa, `Reply with OK. ${secretA}`)

  const cb = await browser.newContext()
  const pb = await cb.newPage()
  await signInPage(pb, orgB.employee.email)
  await openPlayground(pb, { channel: 'magpie-openai-company1', model: MODEL_A.model })
  await sendAndWait(pb, `Reply with OK. ${secretB}`)
  const reqA = requestsOf(a.id)[0]
  const reqB = requestsOf(orgB.employee.id)[0]
  expect(reqA && reqB).toBeTruthy()
  // 正向对照：各自能打开自己的请求详情。
  await pb.goto(requestDetailPath(reqB.id))
  await expect(pb.getByText(secretB).first(), '组织 B 员工能打开自己的请求').toBeVisible({ timeout: 20000 })

  // 组织 B 管理员：只能看到本组织的调用，直接打开组织 A 的链接被拒绝。
  const cba = await browser.newContext()
  const pba = await cba.newPage()
  await signInPage(pba, orgB.adminEmail)
  await pba.goto('/project/requests')
  await pba.waitForLoadState('networkidle')
  await pba.screenshot({ path: test.info().outputPath('orgB-admin-requests.png'), fullPage: true })
  await expect(pba.getByText(secretA)).toHaveCount(0)
  await pba.goto(requestDetailPath(reqA.id))
  await pba.waitForLoadState('networkidle')
  await pba.screenshot({ path: test.info().outputPath('orgB-opens-orgA-request.png'), fullPage: true })
  await expect(pba.getByText(secretA)).toHaveCount(0)
  await pba.goto('/users')
  await pba.waitForLoadState('networkidle')
  await expect(pba.getByText(a.email)).toHaveCount(0)

  // 接口层：组织 B 管理员带组织 A 的部门头访问被拒绝。
  const cross = await gql(request, orgB.adminToken, `{ projectMemberBudgets { userID } }`, {}, { 'X-Project-ID': 'gid://axonhub/Project/1' })
  expect(cross.status >= 400 || !!cross.errors, '跨组织部门头被拒绝').toBe(true)
  const usersB = await gql(request, orgB.adminToken, `{ users(first: 100) { edges { node { email } } } }`)
  expect(JSON.stringify(usersB.data ?? {})).not.toContain(a.email)

  // 组织 A 员工打开组织 B 的请求链接。
  await pa.goto(requestDetailPath(reqB.id))
  await pa.waitForLoadState('networkidle')
  await expect(pa.getByText(secretB)).toHaveCount(0)
  await Promise.all([ca.close(), cb.close(), cba.close()])
})

test('UI-15 公司合计对账', async ({ browser, request }) => {
  const emps = [await createEmployee(request, { prefix: 'e2e-ui15a' }), await createEmployee(request, { prefix: 'e2e-ui15b' })]
  for (const e of emps) {
    const ctx = await browser.newContext()
    const p = await ctx.newPage()
    await signInPage(p, e.email)
    await openPlayground(p, MODEL_A)
    await sendAndWait(p, 'Reply with ONE')
    await sendAndWait(p, 'Reply with TWO')
    await ctx.close()
  }
  const token = await ownerToken(request)
  // 其他并发用例也在部门 1 产生调用：在页面数据前后各取一次库内合计，页面合计应落在两者之间。
  const companySql = `select coalesce(sum(total_cost),0) from usage_logs where project_id=1 and created_at >= date_trunc('month', now())`
  const companyDbBefore = Number(dbValue(companySql))
  const res = await gql(request, token, `{ projectMemberBudgets { userID monthSpent monthUnpricedCount } }`, {}, {
    'X-Project-ID': 'gid://axonhub/Project/1',
  })
  const companyDbAfter = Number(dbValue(companySql))
  expect(res.errors, JSON.stringify(res.errors)).toBeFalsy()
  const rows = res.data.projectMemberBudgets as any[]
  let pageSum = 0
  let dbSum = 0
  for (const e of emps) {
    const row = rows.find((r) => String(r.userID).endsWith(`/${e.id}`))
    expect(row, `员工 ${e.email} 在用量统计中`).toBeTruthy()
    const usage = usageOf(e.id)
    expect(usage).toHaveLength(2)
    const sum = usage.reduce((s, u) => s + Number(u.cost || 0), 0)
    expect(row.monthSpent).toBeCloseTo(sum, 9)
    expect(row.monthUnpricedCount).toBe(0)
    pageSum += row.monthSpent
    dbSum += sum
  }
  expect(pageSum).toBeCloseTo(dbSum, 9)
  // 公司合计 = 全部成员之和 = 库内该部门本月用量之和。
  const companyPage = rows.reduce((s, r) => s + r.monthSpent, 0)
  test.info().annotations.push({ type: '公司合计', description: `页面 ${companyPage}；库内 ${companyDbBefore}～${companyDbAfter}` })
  expect(companyPage).toBeGreaterThanOrEqual(companyDbBefore - 1e-9)
  expect(companyPage).toBeLessThanOrEqual(companyDbAfter + 1e-9)
})

test('UI-16 费用显示', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui16' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')
  const u = usageOf(a.id)[0]
  const price = JSON.parse(dbValue(`select price from channel_model_prices where model_id='${u.model}' and deleted_at=0 limit 1`))
  const unit = (code: string) => Number(price.items.find((i: any) => i.itemCode === code).pricing.usagePerUnit)
  const expected = (u.prompt * unit('prompt_tokens') + u.completion * unit('completion_tokens')) / 1_000_000
  expect(Number(u.cost)).toBeCloseTo(expected, 12)

  await page.goto('/project/requests')
  await page.waitForLoadState('networkidle')
  const row = page.getByRole('row').nth(1)
  await expect(row).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('requests-cost.png'), fullPage: true })
  const text = (await row.textContent()) ?? ''
  const shown = expected.toFixed(6)
  expect(text, `列表显示的费用 ${shown}`).toContain(shown)
  // 预期：费用标注为"预估"。
  await expect.soft(page.getByText(/estimat|预估/i).first(), '费用标注为预估').toBeVisible({ timeout: 3000 })
})

test('UI-17 个人预算超额（自动拦截）', async ({ page, browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui17' })
  const token = await ownerToken(request)
  const set = await gql(request, token, `mutation($u: ID!, $b: Float) { updateProjectMemberBudget(userID: $u, monthlyBudget: $b) }`, {
    u: `gid://axonhub/User/${a.id}`,
    b: 0.000001,
  }, { 'X-Project-ID': 'gid://axonhub/Project/1' })
  expect(set.errors, JSON.stringify(set.errors)).toBeFalsy()

  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  expect(await sendAndWait(page, 'Reply with Hello'), '首次调用时花费 0 未超额，允许').toBe(200)
  expect(requestsOf(a.id)).toHaveLength(1)

  // 用量记录后已超额：下一次调用应被自动拦截并给出提示。
  const status = await sendAndWait(page, 'Reply with Hello again')
  await page.screenshot({ path: test.info().outputPath('blocked.png'), fullPage: true })
  expect(status, '超额后调用被拦截').toBe(403)
  expect(requestsOf(a.id).filter((r) => r.status === 'completed')).toHaveLength(1)
  await expect(assistantMessages(page)).toHaveCount(1)

  // 管理员在用量统计页看到超额告警。
  const ctx = await browser.newContext()
  const po = await ctx.newPage()
  await signInPage(po, 'my@example.com', 'pwd123456')
  await po.goto('/project/usage-stats')
  const row = po.getByRole('row').filter({ hasText: a.email.split('@')[0] }).first()
  await expect(row).toBeVisible()
  await po.screenshot({ path: test.info().outputPath('owner-budget.png'), fullPage: true })
  await expect(row.getByText(/over|超/i).first()).toBeVisible()
  const my = await gql(request, (await signInToken(request, a.email, PASSWORD)).token, `{ myMemberBudget { overBudget } }`, {}, {
    'X-Project-ID': 'gid://axonhub/Project/1',
  })
  expect(my.data?.myMemberBudget?.overBudget).toBe(true)
  await ctx.close()
  void db
})
