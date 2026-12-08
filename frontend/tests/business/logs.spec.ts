// 职责: 业务验收 LOG-01、LOG-02：从对话追溯到请求日志，日志按员工、模型、状态、日期筛选与分页。
// 关联文件:
//   frontend/tests/business/helpers.ts
//   frontend/src/features/requests/index.tsx
//   frontend/src/features/requests/components/request-detail-page.tsx
//   frontend/src/features/requests/utils/employee-filter.ts
//   frontend/src/components/server-side-pagination.tsx
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   请求列表的筛选条件存在 URL 里，数组值按 TanStack Router 默认规则 JSON 编码。
import { test, expect, type Page } from '@playwright/test'
import {
  MODEL_A,
  MODEL_B,
  OWNER,
  createEmployee,
  db,
  openPlayground,
  requestsOf,
  sendAndWait,
  signInPage,
  uid,
} from './helpers'

const requestDetailPath = (id: number) => `/project/requests/${encodeURIComponent(`gid://axonhub/Request/${id}`)}`
const q = (params: Record<string, unknown>) =>
  '?' +
  Object.entries(params)
    .map(([k, v]) => `${k}=${encodeURIComponent(typeof v === 'string' ? v : JSON.stringify(v))}`)
    .join('&')

test('LOG-01 从对话追溯到日志', async ({ page, browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-log01' })
  const marker = uid('TRACE-ME')
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  const sentAt = new Date()
  await sendAndWait(page, `Reply with OK. ${marker}`)
  const req = requestsOf(a.id)[0]
  expect(req).toBeTruthy()

  // 员工在自己有权查看的日志页找到这次调用。
  await page.goto('/project/requests')
  await page.waitForLoadState('networkidle')
  const row = page.getByRole('row').filter({ hasText: MODEL_A.model }).first()
  await expect(row).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('member-requests.png'), fullPage: true })

  // 管理员打开详情：请求 ID、员工、模型、时间、状态、耗时、用量、提示词。
  const ctx = await browser.newContext()
  const po = await ctx.newPage()
  await signInPage(po, OWNER.email, OWNER.password)
  await po.goto(requestDetailPath(req.id))
  await expect(po.getByText(`#${req.id}`).first()).toBeVisible({ timeout: 20000 })
  await po.waitForLoadState('networkidle')
  await po.screenshot({ path: test.info().outputPath('owner-request-detail.png'), fullPage: true })
  const detail = (await po.locator('body').textContent()) ?? ''
  await po.getByText(/^(Executions|执行)/).first().click()
  await po.waitForTimeout(1000)
  await po.screenshot({ path: test.info().outputPath('owner-request-executions.png'), fullPage: true })
  const executions = (await po.locator('body').textContent()) ?? ''
  // 管理员列表行（含调用人、耗时列）。
  await po.goto('/project/requests' + q({ employee: [`gid://axonhub/User/${a.id}`] }))
  await po.waitForLoadState('networkidle')
  const listRow = po.locator('tbody tr').filter({ hasText: MODEL_A.model }).first()
  await expect(listRow).toBeVisible()
  await po.screenshot({ path: test.info().outputPath('owner-requests-list.png'), fullPage: true })
  const list = (await listRow.textContent()) ?? ''
  test.info().annotations.push({ type: '详情页是否显示员工', description: detail.includes(a.email.split('@')[0]) ? '是' : '否（只在列表的调用人列）' })
  const body = [detail, executions, list].join('\n')
  const checks: Record<string, boolean> = {
    请求ID: body.includes(`#${req.id}`),
    模型: body.includes(MODEL_A.model),
    状态: /completed|已完成|成功/i.test(body),
    // 单元格文本相邻拼接（如 "Total 1.2sPlayground"），不能用 \b。
    耗时: /\d+(\.\d+)?\s?(ms|s|毫秒|秒)(?=[^a-z]|$)/.test(body),
    员工: body.includes(a.email) || body.includes(a.email.split('@')[0]),
    时间: body.includes(String(sentAt.getFullYear())) || /\d{1,2}:\d{2}/.test(body),
    用量: /token/i.test(body),
    提示词可见: body.includes(marker),
  }
  test.info().annotations.push({
    type: '详情页字段',
    description: Object.entries(checks)
      .map(([k, v]) => `${k}:${v ? '有' : '无'}`)
      .join(' '),
  })
  for (const [k, v] of Object.entries(checks)) expect.soft(v, `详情页显示${k}`).toBe(true)
  await ctx.close()
})

async function dataRows(page: Page) {
  await page.waitForLoadState('networkidle')
  await page.waitForTimeout(800)
  return page.locator('tbody tr').filter({ hasText: /gpt|claude/i })
}

test('LOG-02 日志筛选与分页', async ({ browser, request }) => {
  const x = await createEmployee(request, { prefix: 'e2e-log02x' })
  const y = await createEmployee(request, { prefix: 'e2e-log02y' })
  for (const [emp, plan] of [
    [x, [MODEL_A, MODEL_A, MODEL_B]],
    [y, [MODEL_A]],
  ] as const) {
    const ctx = await browser.newContext()
    const p = await ctx.newPage()
    await signInPage(p, emp.email)
    for (const m of plan) {
      await openPlayground(p, m)
      await sendAndWait(p, 'Reply with OK')
      await p.getByRole('button', { name: /Clear Chat|清空/ }).click()
    }
    await ctx.close()
  }
  expect(requestsOf(x.id)).toHaveLength(3)
  expect(requestsOf(y.id)).toHaveLength(1)

  const ctx = await browser.newContext()
  const page = await ctx.newPage()
  await signInPage(page, OWNER.email, OWNER.password)
  const xGid = `gid://axonhub/User/${x.id}`
  const today = new Date().toISOString().slice(0, 10)

  // 按员工。
  await page.goto('/project/requests' + q({ employee: [xGid] }))
  expect(await (await dataRows(page)).count(), '员工筛选').toBe(3)
  // 员工 + 模型。
  await page.goto('/project/requests' + q({ employee: [xGid], modelID: MODEL_B.model }))
  expect(await (await dataRows(page)).count(), '员工 + 模型筛选').toBe(1)
  // 员工 + 状态。
  await page.goto('/project/requests' + q({ employee: [xGid], status: ['completed'] }))
  expect(await (await dataRows(page)).count(), '员工 + 状态筛选').toBe(3)
  await page.goto('/project/requests' + q({ employee: [xGid], status: ['failed'] }))
  expect(await (await dataRows(page)).count(), '状态=failed 无结果').toBe(0)
  // 员工 + 日期。
  await page.goto('/project/requests' + q({ employee: [xGid], createdAtFrom: today, createdAtTo: today }))
  expect(await (await dataRows(page)).count(), '员工 + 今天').toBe(3)
  await page.goto('/project/requests' + q({ employee: [xGid], createdAtFrom: '2020-01-01', createdAtTo: '2020-01-02' }))
  expect(await (await dataRows(page)).count(), '员工 + 过去日期无结果').toBe(0)
  await page.screenshot({ path: test.info().outputPath('filters.png'), fullPage: true })

  // 分页：每页 1 条，翻完 3 页，不重复不遗漏。
  await page.goto('/project/requests' + q({ employee: [xGid], pageSize: '1' }))
  const seen: string[] = []
  for (let i = 0; i < 3; i++) {
    const rows = await dataRows(page)
    expect(await rows.count(), `第 ${i + 1} 页 1 条`).toBe(1)
    seen.push(((await rows.first().textContent()) ?? '').trim())
    const next = page.getByRole('button', { name: /next page|下一页/i })
    if (i < 2) {
      await expect(next).toBeEnabled()
      await next.click()
    } else {
      await expect(next, '最后一页不能再翻').toBeDisabled()
    }
  }
  expect(new Set(seen).size, '三页内容互不重复').toBe(3)
  const ids = db(`select id from requests where user_id=${x.id}`).map((r) => r[0])
  expect(ids).toHaveLength(3)

  // 清除筛选后恢复全部结果。
  await page.goto('/project/requests' + q({ employee: [xGid], modelID: MODEL_B.model }))
  await page.getByRole('button', { name: /^Reset|重置/ }).first().click()
  await expect(page).not.toHaveURL(/employee=/)
  expect(await (await dataRows(page)).count(), '清除筛选后结果变多').toBeGreaterThan(1)
  await ctx.close()
})
