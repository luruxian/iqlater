// 职责: 业务验收 LOG-01、LOG-02：在浏览器里从对话追溯到请求日志，并用页面上的筛选器与分页控件检查日志。
// 关联文件:
//   frontend/tests/business/helpers.ts
//   frontend/src/features/requests/index.tsx
//   frontend/src/features/requests/components/data-table-toolbar.tsx
//   frontend/src/features/requests/components/request-detail-page.tsx
//   frontend/src/components/server-side-pagination.tsx
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   所有步骤都通过页面控件完成；数据库只用于核对页面结果。
import { test, expect } from '@playwright/test'
import {
  MODEL_A,
  MODEL_B,
  OWNER,
  createEmployee,
  db,
  localDay,
  openPlayground,
  pickDateRange,
  requestRowsOnPage,
  requestsOf,
  sendAndWait,
  setModelFilter,
  setRowsPerPage,
  signInPage,
  toggleFacetedFilter,
  uid,
} from './helpers'

const employeeLabel = (email: string) => new RegExp(email.split('@')[0])

test('LOG-01 从对话追溯到日志', async ({ page, browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-log01' })
  const marker = uid('TRACE-ME')
  // 1. A 在新对话里发一条容易辨认的消息，记下时间和模型。
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  const sentAt = new Date()
  await sendAndWait(page, `Reply with OK. ${marker}`)
  const req = requestsOf(a.id)[0]
  expect(req).toBeTruthy()

  // 员工在自己的日志页能看到这次调用。
  await page.goto('/project/requests')
  const mine = await requestRowsOnPage(page)
  expect(mine.map((r) => r.id), '员工日志页有这次调用').toContain(req.id)

  // 2. 管理员打开日志页，用员工筛选器定位。3. 打开详情。
  const ctx = await browser.newContext()
  const po = await ctx.newPage()
  await signInPage(po, OWNER.email, OWNER.password)
  await po.goto('/project/requests')
  await toggleFacetedFilter(po, /^Employee|员工/, employeeLabel(a.email))
  const rows = await requestRowsOnPage(po)
  const row = rows.find((r) => r.id === req.id)
  expect(row, '管理员按员工筛选后找到这次调用').toBeTruthy()
  await po.screenshot({ path: test.info().outputPath('owner-requests-list.png'), fullPage: true })
  await po.locator('tbody tr').filter({ hasText: `#${req.id}` }).getByRole('button', { name: /View details|查看详情/i }).click()
  await expect(po.getByText(`Request Details #${req.id}`).first()).toBeVisible({ timeout: 20000 })
  await po.waitForLoadState('networkidle')
  await po.screenshot({ path: test.info().outputPath('owner-request-detail.png'), fullPage: true })
  const detail = (await po.locator('body').textContent()) ?? ''
  await po.getByText(/^(Executions|执行)/).first().click()
  await po.waitForTimeout(1000)
  const executions = (await po.locator('body').textContent()) ?? ''
  const body = [detail, executions, row!.text].join('\n')

  const checks: Record<string, boolean> = {
    请求ID: body.includes(`#${req.id}`),
    模型: body.includes(MODEL_A.model),
    状态: /completed|已完成|成功/i.test(body),
    // 单元格文本相邻拼接（如 "Total 1.2sPlayground"），不能用 \b。
    耗时: /\d+(\.\d+)?\s?(ms|s|毫秒|秒)(?=[^a-z]|$)/.test(body),
    员工: body.includes(a.email.split('@')[0]),
    时间: body.includes(String(sentAt.getFullYear())),
    用量: /token|Input:/i.test(body),
    提示词可见: body.includes(marker),
  }
  test.info().annotations.push({
    type: '详情页字段',
    description: Object.entries(checks)
      .map(([k, v]) => `${k}:${v ? '有' : '无'}`)
      .join(' '),
  })
  test.info().annotations.push({ type: '详情页是否显示员工', description: detail.includes(a.email.split('@')[0]) ? '是' : '否（只在列表的调用人列）' })
  for (const [k, v] of Object.entries(checks)) expect.soft(v, `可以查到${k}`).toBe(true)
  await ctx.close()
})

test('LOG-02 日志筛选与分页', async ({ browser, request }) => {
  test.setTimeout(300000)
  // 1. 两名员工、两个模型产生调用。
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
  const xIds = requestsOf(x.id).map((r) => r.id).sort()
  expect(xIds).toHaveLength(3)

  const ctx = await browser.newContext()
  const page = await ctx.newPage()
  await signInPage(page, OWNER.email, OWNER.password)
  await page.goto('/project/requests')
  const ids = async () => (await requestRowsOnPage(page)).map((r) => r.id).sort()

  // 2. 按员工、模型、状态、日期筛选。
  await toggleFacetedFilter(page, /^Employee|员工/, employeeLabel(x.email))
  expect(await ids(), '按员工 X').toEqual(xIds)

  await setModelFilter(page, MODEL_B.model)
  const xB = requestsOf(x.id).filter((r) => r.model.includes(MODEL_B.model)).map((r) => r.id)
  expect(await ids(), '员工 X + 模型 B').toEqual(xB)
  await setModelFilter(page, '')

  await toggleFacetedFilter(page, /^Status|状态/, /^Failed|失败/)
  expect(await ids(), '员工 X + 状态=失败').toEqual([])
  await toggleFacetedFilter(page, /^Status|状态/, /^Failed|失败/)
  await toggleFacetedFilter(page, /^Status|状态/, /^Completed|已完成/)
  expect(await ids(), '员工 X + 状态=完成').toEqual(xIds)
  await toggleFacetedFilter(page, /^Status|状态/, /^Completed|已完成/)

  await pickDateRange(page, localDay(-1), localDay(-1))
  expect(await ids(), '员工 X + 昨天').toEqual([])
  await page.screenshot({ path: test.info().outputPath('filter-yesterday.png'), fullPage: true })
  await pickDateRange(page, localDay(0), localDay(0))
  expect(await ids(), '员工 X + 今天').toEqual(xIds)
  await page.screenshot({ path: test.info().outputPath('filters.png'), fullPage: true })

  // 4. 清除筛选，恢复全部结果。
  await page.getByRole('button', { name: /^Reset|重置/ }).first().click()
  await page.waitForLoadState('networkidle')
  expect((await ids()).length, '清除筛选后结果变多').toBeGreaterThan(3)

  // 3. 分页：状态=完成，每页 10 条翻两页，再改成每页 20 条对照，不重复不遗漏。
  // 其他用例同时在产生调用，列表按时间倒序会被新记录推移；翻页期间总数变化就重来一遍。
  const completedCount = () => Number(db(`select count(*) from requests where project_id=1 and status='completed'`)[0][0])
  await toggleFacetedFilter(page, /^Status|状态/, /^Completed|已完成/)
  await expect(async () => {
    const before = completedCount()
    await setRowsPerPage(page, 10)
    const p1 = await requestRowsOnPage(page)
    expect(p1).toHaveLength(10)
    await page.getByRole('button', { name: /next page|下一页/i }).click()
    const p2 = await requestRowsOnPage(page)
    expect(p2).toHaveLength(10)
    for (const r of [...p1, ...p2]) expect(r.text, `#${r.id} 符合状态筛选`).toMatch(/Completed|已完成/)
    const both = [...p1, ...p2].map((r) => r.id)
    expect(new Set(both).size, '两页不重复').toBe(20)
    await page.getByRole('button', { name: /previous page|上一页/i }).click()
    await setRowsPerPage(page, 20)
    const p20 = (await requestRowsOnPage(page)).map((r) => r.id)
    expect(completedCount(), '检查期间没有新调用插入').toBe(before)
    expect(p20, '每页 20 条正好等于前两页之和（无遗漏）').toEqual(both)
  }).toPass({ timeout: 120000, intervals: [3000] })
  await page.screenshot({ path: test.info().outputPath('pagination.png'), fullPage: true })
  void db
  await ctx.close()
})
