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
import { test, expect, type APIRequestContext, type Page } from '@playwright/test'
import {
  MODEL_A,
  OWNER,
  PASSWORD,
  assistantMessages,
  createEmployee,
  db,
  dbValue,
  gql,
  localDay,
  openPlayground,
  pickDateRange,
  requestRowsOnPage,
  setRowsPerPage,
  toggleFacetedFilter,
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

  // 组织 A 员工打开组织 B 的请求链接。
  await pa.goto(requestDetailPath(reqB.id))
  await pa.waitForLoadState('networkidle')
  await expect(pa.getByText(secretB)).toHaveCount(0)
  await Promise.all([ca.close(), cb.close(), cba.close()])
})

/** 解析用量统计页的缩写数字（1.2K / 3.4M），返回数值和缩写带来的最大舍入误差。 */
function parseAbbrev(text: string) {
  const m = text.trim().match(/^([\d,.]+)\s*([KMB])?$/)
  if (!m) return { value: 0, tolerance: 0 }
  const scale = { K: 1e3, M: 1e6, B: 1e9 }[m[2] as 'K' | 'M' | 'B'] ?? 1
  // 一位小数缩写：误差不超过半个末位。
  return { value: Number(m[1].replace(/,/g, '')) * scale, tolerance: scale === 1 ? 0 : scale * 0.05 }
}

/** 用量统计页里某员工一行的"调用次数、token 数"。 */
async function usageRow(page: Page, email: string) {
  const row = page.getByRole('row').filter({ hasText: email.split('@')[0] }).first()
  await expect(row).toBeVisible()
  const cells = (await row.locator('td').allTextContents()).map((t) => t.trim())
  // 列顺序：#、员工、调用次数、token 数、费用 ...
  return { requests: parseAbbrev(cells[2]).value, tokens: parseAbbrev(cells[3]), cost: cells[4] }
}

/** 请求日志当前筛选下的全部行：编号与 Total token。自动翻页。 */
async function allRequestRows(page: Page) {
  const out: { id: number; tokens: number }[] = []
  for (;;) {
    for (const r of await requestRowsOnPage(page)) {
      const m = r.text.match(/Total:\s*([\d,]+)/)
      out.push({ id: r.id, tokens: m ? Number(m[1].replace(/,/g, '')) : 0 })
    }
    const next = page.getByRole('button', { name: /next page|下一页/i })
    if (!(await next.isEnabled())) break
    await next.click()
  }
  return out
}

test('UI-15 公司合计对账', async ({ browser, request }) => {
  test.setTimeout(300000)
  // 1. 两名员工各完成几次调用。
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
  const ctx = await browser.newContext()
  const page = await ctx.newPage()
  await signInPage(page, OWNER.email, OWNER.password)
  const today = localDay(0)

  // 2. 选定同一个日期范围（今天）。3. 对比员工合计、公司合计和可见的调用明细。
  for (const e of emps) {
    await page.goto('/project/usage-stats')
    await pickDateRange(page, today, today)
    const u = await usageRow(page, e.email)
    await page.goto('/project/requests')
    await toggleFacetedFilter(page, /^Employee|员工/, new RegExp(e.email.split('@')[0]))
    // 同一口径：用量只来自已完成的调用，日志也只看"完成"。
    await toggleFacetedFilter(page, /^Status|状态/, /^Completed|已完成/)
    await pickDateRange(page, today, today)
    await setRowsPerPage(page, 100)
    const calls = await allRequestRows(page)
    const logTokens = calls.reduce((s, c) => s + c.tokens, 0)
    test.info().annotations.push({
      type: `员工 ${e.email.split('@')[0]}`,
      description: `用量页 调用 ${u.requests} / token ${u.tokens.value}；日志明细 调用 ${calls.length} / token ${logTokens}`,
    })
    expect(u.requests, '员工调用次数 = 日志明细条数').toBe(calls.length)
    expect(Math.abs(u.tokens.value - logTokens), '员工 token 合计 = 日志明细 token 之和').toBeLessThanOrEqual(u.tokens.tolerance)
  }

  // 公司合计：用量页所有员工行之和 = 日志里同一天全部调用。其他用例同时在产生调用，读数不一致时重读。
  await expect(async () => {
    await page.goto('/project/usage-stats')
    await pickDateRange(page, today, today)
    const rows = page.locator('tbody tr')
    const n = await rows.count()
    let reqSum = 0
    let tokSum = 0
    let tolerance = 0
    for (let i = 0; i < n; i++) {
      const cells = await rows.nth(i).locator('td').allTextContents()
      if (cells.length < 4) continue
      reqSum += parseAbbrev(cells[2]).value
      const t = parseAbbrev(cells[3])
      tokSum += t.value
      tolerance += t.tolerance
    }
    await page.goto('/project/requests')
    await toggleFacetedFilter(page, /^Status|状态/, /^Completed|已完成/)
    await pickDateRange(page, today, today)
    await setRowsPerPage(page, 100)
    const calls = await allRequestRows(page)
    const logTokens = calls.reduce((s, c) => s + c.tokens, 0)
    test.info().annotations.push({
      type: '公司合计',
      description: `用量页 调用 ${reqSum} / token ≈${tokSum}（缩写误差 ±${tolerance}）；日志明细（完成）调用 ${calls.length} / token ${logTokens}`,
    })
    expect(reqSum).toBe(calls.length)
    expect(Math.abs(tokSum - logTokens)).toBeLessThanOrEqual(tolerance)
  }).toPass({ timeout: 120000, intervals: [5000] })
  await page.screenshot({ path: test.info().outputPath('usage-stats.png'), fullPage: true })
  await ctx.close()
})

test('UI-16 费用显示', async ({ page, request }) => {
  // 1. 测试环境的约定价格表（模型 A：输入 0.714、输出 3.57 美元 / 百万 token）。
  const price = JSON.parse(dbValue(`select price from channel_model_prices where model_id='sub2api-openai/${MODEL_A.model}' and deleted_at=0 limit 1`))
  const unit = (code: string) => Number(price.items.find((i: any) => i.itemCode === code).pricing.usagePerUnit)
  const a = await createEmployee(request, { prefix: 'e2e-ui16' })
  // 2. 完成一次对话。
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')

  // 3. 在用量明细（请求详情）里读取输入、输出 token 和显示的费用。
  await page.goto('/project/requests')
  await page.locator('tbody tr').first().getByRole('button', { name: /View details|查看详情/i }).click()
  await expect(page.getByText(/Request Details/).first()).toBeVisible()
  await page.waitForLoadState('networkidle')
  await page.screenshot({ path: test.info().outputPath('request-detail-usage.png'), fullPage: true })
  const card = async (label: RegExp) => ((await page.getByText(label).first().locator('xpath=..').textContent()) ?? '').replace(/\s+/g, ' ')
  const inputText = await card(/^Input:?$/)
  const outputText = await card(/^Output:?$/)
  const totalText = await card(/^Total Tokens$/)
  const firstInt = (t: string) => Number((t.match(/:\s*([\d,]+)/) ?? t.match(/([\d,]+)/))![1].replace(/,/g, ''))
  const money = (t: string) => Number((t.match(/\$([\d.]+)/) ?? ['', 'NaN'])[1])
  const inTok = firstInt(inputText)
  const outTok = firstInt(outputText)
  const shownTotal = money(totalText)

  // 4. 用 token × 约定单价核算，与显示的费用对比。
  const expected = (inTok * unit('prompt_tokens') + outTok * unit('completion_tokens')) / 1_000_000
  test.info().annotations.push({
    type: '费用核算',
    description: `输入 ${inTok} × ${unit('prompt_tokens')} + 输出 ${outTok} × ${unit('completion_tokens')} = $${expected.toFixed(6)}；页面显示 $${shownTotal}`,
  })
  expect(Math.abs(shownTotal - expected), '显示费用与核算一致（6 位小数）').toBeLessThanOrEqual(0.0000011)
  expect(totalText, '显示精度足以核对小额费用').toMatch(/\$0\.\d{6}/)
  // 预期：费用标注为"预估"。
  await expect.soft(page.getByText(/estimat|预估/i).first(), '费用标注为预估').toBeVisible({ timeout: 3000 })
})

test('UI-17 个人预算超额（自动拦截）', async ({ page, browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui17' })
  // 1. 管理员在用量统计页把 A 的预算设得低于一次小额测试调用的预估费用（约 $0.00003）。
  const ctx = await browser.newContext()
  const po = await ctx.newPage()
  await signInPage(po, 'my@example.com', 'pwd123456')
  await po.goto('/project/usage-stats')
  await po.getByPlaceholder(/Search|搜索/).first().fill(a.email.split('@')[0])
  const row = po.getByRole('row').filter({ hasText: a.email.split('@')[0] }).first()
  await expect(row, '没有用量的员工也出现在用量统计页，可设置预算').toBeVisible()
  await row.getByRole('button', { name: /Not set|未设置|\$/ }).first().click()
  const input = row.locator('input[type="number"]')
  await input.fill('0.00001')
  await input.press('Enter')
  await expect.poll(() => Number(dbValue(`select coalesce(monthly_budget,-1) from user_projects where user_id=${a.id} and project_id=1`))).toBeCloseTo(0.00001, 9)

  // 2. A 发起这次调用：花费 0 时未超额，允许。
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  expect(await sendAndWait(page, 'Reply with Hello'), '首次调用时花费 0 未超额，允许').toBe(200)
  expect(requestsOf(a.id)).toHaveLength(1)

  // 用量记录后已超额：下一次调用应被自动拦截并给出提示。
  const toast = page.locator('[data-sonner-toast]').first()
  const status = sendAndWait(page, 'Reply with Hello again')
  const toastText = await toast.waitFor({ state: 'visible', timeout: 15000 }).then(() => toast.textContent()).catch(() => '')
  test.info().annotations.push({ type: '拦截提示', description: toastText || '(无)' })
  expect(await status, '超额后调用被拦截').toBe(403)
  await page.screenshot({ path: test.info().outputPath('blocked.png'), fullPage: true })
  expect(requestsOf(a.id).filter((r) => r.status === 'completed')).toHaveLength(1)
  await expect(assistantMessages(page)).toHaveCount(1)

  // 3. 管理员在用量统计页看到超额告警。
  await po.reload()
  await po.getByPlaceholder(/Search|搜索/).first().fill(a.email.split('@')[0])
  await expect(row).toBeVisible()
  await po.screenshot({ path: test.info().outputPath('owner-budget.png'), fullPage: true })
  await expect(row.getByText(/over|超/i).first(), '显示超额告警').toBeVisible()
  await ctx.close()
  void db
  void gql
  void signInToken
  void PASSWORD
})
