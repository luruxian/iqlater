// 职责: 业务验收 UI-01～UI-12、UI-18、UI-19、UI-26：登录、开通员工、Playground 对话、用量归属、停用与启用。
// 关联文件:
//   frontend/tests/business/helpers.ts
//   frontend/src/features/playground/index.tsx
//   frontend/src/features/proejct-users/components/users-invite-dialog.tsx
//   internal/server/biz/auth.go
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   Playground 不保存会话、不创建 thread；涉及"会话"的断言用 expect.soft，失败即记为功能缺口，不中断后续检查。
import { test, expect } from '@playwright/test'
import {
  MODEL_A,
  MODEL_B,
  OWNER,
  PASSWORD,
  assistantMessages,
  chatInput,
  createEmployee,
  db,
  dbValue,
  gql,
  openPlayground,
  ownerToken,
  requestRowsOnPage,
  requestsOf,
  sendAndWait,
  setAccountStatusViaUI,
  signInPage,
  signInToken,
  uid,
  usageOf,
} from './helpers'

test('UI-01 员工登录成功', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui01' })
  await signInPage(page, a.email)
  await expect(page).not.toHaveURL(/sign-in/)
  const company = db(`select c.name, c.is_platform from users u join companies c on c.id=u.company_id where u.id=${a.id}`)[0]
  expect(company[1]).toBe('t')
  await page.goto('/project/playground')
  await expect(chatInput(page)).toBeVisible()
})

test('UI-02 登录凭证错误', async ({ page }) => {
  const a = { email: 'my@example.com', password: 'wrong-password-123' }
  await page.goto('/sign-in')
  await page.getByTestId('sign-in-email').fill(a.email)
  await page.getByTestId('sign-in-password').fill(a.password)
  const res = page.waitForResponse((r) => r.url().includes('/admin/auth/signin'))
  await page.getByTestId('sign-in-submit').click()
  expect((await res).status()).toBeGreaterThanOrEqual(400)
  await expect(page.locator('[data-sonner-toast], [role="alert"]').first()).toBeVisible()
  await expect(page).toHaveURL(/sign-in/)
  expect(await page.evaluate(() => localStorage.getItem('axonhub_access_token'))).toBeFalsy()
})

test('UI-03 管理员通过界面邀请创建员工', async ({ page, browser }) => {
  await signInPage(page, OWNER.email, OWNER.password)
  await page.goto('/project/users')
  await page.getByRole('button', { name: /Invite User|邀请用户/ }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('button', { name: /Create link|创建链接/ }).click()
  const link = await dialog.locator('#invitation-link').inputValue()
  expect(link).toContain('/sign-up?invite=')

  const ctx = await browser.newContext()
  const b = await ctx.newPage()
  const email = `${uid('e2e-ui03')}@example.com`
  await b.goto(new URL(link).pathname + new URL(link).search)
  await expect(b.getByTestId('invitation-target')).toBeVisible()
  await b.locator('input[name="email"]').fill(email)
  await b.locator('input[name="firstName"]').fill('E2E')
  await b.locator('input[name="lastName"]').fill('B')
  await b.locator('input[name="password"]').fill(PASSWORD)
  await b.locator('input[name="confirmPassword"]').fill(PASSWORD)
  await b.getByRole('button', { name: /Complete registration|完成注册|Register|注册/i }).click()
  await b.waitForURL((u) => !u.toString().includes('/sign-up'), { timeout: 20000 })

  const row = db(
    `select u.id, c.is_platform, up.project_id from users u join companies c on c.id=u.company_id join user_projects up on up.user_id=u.id where u.email='${email}'`
  )[0]
  expect(row, 'B 已加入部门').toBeTruthy()
  expect(row[1]).toBe('t')
  expect(requestsOf(Number(row[0]))).toHaveLength(0)
  await ctx.close()
})

test('UI-04 首次用模型 A 对话', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui04' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  expect(await sendAndWait(page, 'Reply with Hello')).toBe(200)
  await expect(assistantMessages(page).last()).toContainText(/hello/i)

  const reqs = requestsOf(a.id)
  expect(reqs).toHaveLength(1)
  expect(reqs[0]).toMatchObject({ status: 'completed', source: 'playground' })
  expect(reqs[0].model).toContain(MODEL_A.model)
  const usage = usageOf(a.id)
  expect(usage).toHaveLength(1)
  expect(usage[0].prompt).toBeGreaterThan(0)

  // 4. 打开 A 的用量页：显示上报的 token 数。
  await page.goto('/project/usage-stats')
  const row = page.getByRole('row').filter({ hasText: a.email.split('@')[0] }).first()
  await expect(row).toBeVisible()
  const cells = (await row.locator('td').allTextContents()).map((t) => t.trim())
  const total = usage[0].prompt + usage[0].completion
  test.info().annotations.push({ type: '用量页', description: `调用 ${cells[2]}，token ${cells[3]}（本次 ${total}）` })
  expect(cells[2], '调用次数').toBe('1')
  expect(cells[3], '显示上报的 token 数').toBe(String(total))
  await page.screenshot({ path: test.info().outputPath('usage-stats.png'), fullPage: true })
})

// 用例之外的附加检查：普通员工打开用量统计页时，预算数据应正常加载。
test('附加-02 普通员工用量统计页的预算数据加载', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-extra02' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')
  await page.goto('/project/usage-stats')
  await expect(page.getByRole('row').filter({ hasText: a.email.split('@')[0] }).first()).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('member-usage-stats.png'), fullPage: true })
  await expect(page.getByText(/Failed to load budget data|预算数据加载失败/), '没有预算加载错误').toHaveCount(0)
})

test('UI-05 首次用模型 B 对话，与模型 A 分开统计', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui05' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  expect(await sendAndWait(page, 'Reply with Hello')).toBe(200)
  await page.getByRole('button', { name: /Clear Chat|清空/ }).click()
  await openPlayground(page, MODEL_B)
  expect(await sendAndWait(page, 'Reply with Hello')).toBe(200)
  await expect(assistantMessages(page).last()).toContainText(/hello/i)

  const usage = usageOf(a.id)
  expect(usage).toHaveLength(2)
  expect(usage.some((u) => u.model.includes(MODEL_A.model))).toBe(true)
  expect(usage.some((u) => u.model.includes(MODEL_B.model))).toBe(true)
  // 4. 查看用量：日志里模型 A、B 各一条，分开记录。
  await page.goto('/project/requests')
  const rows = await requestRowsOnPage(page)
  expect(rows).toHaveLength(2)
  expect(rows.filter((r) => r.text.includes(MODEL_A.model)), '模型 A 一条').toHaveLength(1)
  expect(rows.filter((r) => r.text.includes(MODEL_B.model)), '模型 B 一条').toHaveLength(1)
  await page.screenshot({ path: test.info().outputPath('requests.png'), fullPage: true })
  expect(new Set(usage.map((u) => u.requestId)).size).toBe(2)
})

test('UI-06 多轮对话', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui06' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Remember this test word: ORANGE')
  await sendAndWait(page, 'What was the test word?')
  await expect(assistantMessages(page).last()).toContainText(/ORANGE/i)

  const rows = db(`select id, coalesce(trace_id::text,'') from requests where user_id=${a.id} order by id`)
  expect(rows).toHaveLength(2)
  // 预期：两次调用属于同一会话。Playground 不创建 trace/thread 时此处失败 = 功能缺口。
  expect.soft(rows[0][1], '第一次调用有会话标识').not.toBe('')
  expect.soft(rows[1][1], '两次调用属于同一会话').toBe(rows[0][1])
})

test('UI-07 多个对话相互独立', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui07' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Chat one: reply with ONE')
  await page.getByRole('button', { name: /Clear Chat|清空/ }).click()
  await sendAndWait(page, 'Chat two: reply with TWO')

  const rows = db(`select id, coalesce(trace_id::text,'') from requests where user_id=${a.id} order by id`)
  expect(rows).toHaveLength(2)
  expect.soft(rows[0][1], '对话 1 有会话标识').not.toBe('')
  expect.soft(rows[1][1], '对话 2 有会话标识').not.toBe('')
  expect.soft(rows[0][1] !== rows[1][1], '两个对话的会话标识不同').toBe(true)
  // 预期：可以分别打开每个会话。Playground 没有会话列表。
  await page.goto('/project/threads')
  await expect.soft(page.getByRole('row').filter({ hasText: /ONE|TWO/ }), '会话列表能看到两个对话').toHaveCount(2)
})

test('UI-08 流式响应', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui08' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  const done = page.waitForResponse((r) => r.url().includes('/admin/playground/chat'), { timeout: 120000 })
  await chatInput(page).fill('Write a detailed numbered list of 20 items about fruits, one sentence each.')
  await chatInput(page).press('Enter')

  const lengths: number[] = []
  const started = Date.now()
  while (Date.now() - started < 90000) {
    const generating = await page.getByRole('button', { name: /Generating|生成中/ }).count()
    const text = (await assistantMessages(page).last().textContent().catch(() => '')) ?? ''
    lengths.push(text.length)
    if (!generating && text.length > 0) break
    await page.waitForTimeout(150)
  }
  await done
  const distinct = new Set(lengths.filter((n) => n > 0))
  expect(distinct.size, '文本逐步出现（采样到多个不同长度）').toBeGreaterThan(2)
  await expect(page.getByRole('button', { name: /Generating|生成中/ })).toHaveCount(0)

  const reqs = requestsOf(a.id)
  expect(reqs).toHaveLength(1)
  expect(reqs[0].status).toBe('completed')
  expect(usageOf(a.id)[0].completion).toBeGreaterThan(50)
})

test('UI-09 空消息', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui09' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  const submit = page.getByRole('button', { name: 'Submit' })
  await chatInput(page).fill('')
  await expect(submit).toBeDisabled()
  await chatInput(page).press('Enter')
  await chatInput(page).fill('    ')
  await expect(submit).toBeDisabled()
  await chatInput(page).press('Enter')
  await page.waitForTimeout(2000)
  expect(requestsOf(a.id)).toHaveLength(0)
})

test('UI-10 重复点击发送', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui10' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await chatInput(page).fill('Reply with Hello')
  await page.getByRole('button', { name: 'Submit' }).dblclick()
  await page.waitForTimeout(15000)

  await expect(page.locator('.is-user'), '界面上只有一条用户消息').toHaveCount(1)
  const reqs = requestsOf(a.id)
  expect(reqs.length, '没有重复的调用记录').toBeLessThanOrEqual(1)
  // 一次有意的提交应当完成，而不是被第二次点击取消。
  await expect.soft(assistantMessages(page), '这次提交得到了回复').toHaveCount(1)
  expect.soft(reqs.map((r) => r.status), '调用已完成').toEqual(['completed'])
})

test('UI-11 两名员工同时使用', async ({ browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui11a' })
  const b = await createEmployee(request, { prefix: 'e2e-ui11b' })
  const [ca, cb] = [await browser.newContext(), await browser.newContext()]
  const [pa, pb] = [await ca.newPage(), await cb.newPage()]
  await signInPage(pa, a.email)
  await signInPage(pb, b.email)
  await Promise.all([openPlayground(pa, MODEL_A), openPlayground(pb, MODEL_A)])
  await Promise.all([sendAndWait(pa, 'Reply with Hello A'), sendAndWait(pb, 'Reply with Hello B')])

  expect(requestsOf(a.id)).toHaveLength(1)
  expect(requestsOf(b.id)).toHaveLength(1)

  // 3. 管理员在用量统计页分别按 A、B 筛选，再看全公司。
  const owner = await browser.newContext()
  const po = await owner.newPage()
  await signInPage(po, OWNER.email, OWNER.password)
  await po.goto('/project/usage-stats')
  const search = po.getByPlaceholder(/Search|搜索/).first()
  const rowOf = (e: { email: string }) => po.getByRole('row').filter({ hasText: e.email.split('@')[0] })
  await search.fill(a.email.split('@')[0])
  await expect(rowOf(a).first(), '按 A 筛选看到 A').toBeVisible()
  await expect(rowOf(b), '按 A 筛选看不到 B').toHaveCount(0)
  await search.fill(b.email.split('@')[0])
  await expect(rowOf(b).first(), '按 B 筛选看到 B').toBeVisible()
  await expect(rowOf(a), '按 B 筛选看不到 A').toHaveCount(0)
  await search.fill('')
  for (const e of [a, b]) await expect(rowOf(e).first(), '全公司视图包含 A 和 B').toBeVisible()
  await po.screenshot({ path: test.info().outputPath('owner-usage-stats.png'), fullPage: true })
  await Promise.all([ca.close(), cb.close(), owner.close()])
})

test('UI-12 同一员工多会话并发', async ({ browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui12' })
  const [c1, c2] = [await browser.newContext(), await browser.newContext()]
  const [p1, p2] = [await c1.newPage(), await c2.newPage()]
  await signInPage(p1, a.email)
  await signInPage(p2, a.email)
  await Promise.all([openPlayground(p1, MODEL_A), openPlayground(p2, MODEL_A)])
  await Promise.all([sendAndWait(p1, 'Reply with APPLE'), sendAndWait(p2, 'Reply with BANANA')])
  await expect(assistantMessages(p1).last()).toContainText(/APPLE/i)
  await expect(assistantMessages(p2).last()).toContainText(/BANANA/i)

  const reqs = requestsOf(a.id)
  expect(reqs).toHaveLength(2)
  expect(reqs.every((r) => r.status === 'completed')).toBe(true)
  expect(new Set(usageOf(a.id).map((u) => u.requestId)).size).toBe(2)
  await Promise.all([c1.close(), c2.close()])
})

async function ownerPage(browser: any) {
  const ctx = await browser.newContext()
  const p = await ctx.newPage()
  await signInPage(p, OWNER.email, OWNER.password)
  return p
}

test('UI-18 手动停用员工', async ({ page, browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui18' })
  // 1. A 保持登录。
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')
  const before = requestsOf(a.id).length

  // 2. 管理员在界面上停用 A。
  const admin = await ownerPage(browser)
  await setAccountStatusViaUI(admin, a.email, 'deactivate')
  expect(dbValue(`select status from users where id=${a.id}`)).toBe('deactivated')

  // 3. A 尝试发起新的对话。
  await chatInput(page).fill('Reply with Hello again')
  await chatInput(page).press('Enter')
  // 预期：界面说明访问已停用（toast 或跳转登录页）。toast 只停留几秒，所以在 10 秒内任一时刻出现即算。
  const toast = page.locator('[data-sonner-toast]').first()
  const explanation = await Promise.race([
    toast.waitFor({ state: 'visible', timeout: 10000 }).then(async () => {
      await page.screenshot({ path: test.info().outputPath('disable-toast.png') })
      return `toast: ${(await toast.textContent()) ?? ''}`
    }),
    page.waitForURL(/sign-in/, { timeout: 10000 }).then(() => 'redirect: /sign-in'),
  ]).catch(() => '')
  test.info().annotations.push({ type: '停用后界面提示', description: explanation || '(无)' })
  await page.screenshot({ path: test.info().outputPath('after-disable.png'), fullPage: true })
  expect(requestsOf(a.id).length, '停用后没有新调用').toBe(before)
  expect.soft(explanation, '提示说明了账号已停用').toMatch(/disabled|deactivat|停用|禁用|sign-in/i)

  // 4. A 尝试重新登录。
  await page.evaluate(() => localStorage.clear())
  await page.goto('/sign-in')
  await page.getByTestId('sign-in-email').fill(a.email)
  await page.getByTestId('sign-in-password').fill(a.password)
  await page.getByTestId('sign-in-submit').click()
  await page.waitForTimeout(2000)
  await expect(page, '停用后无法登录').toHaveURL(/sign-in/)

  // 有权限的管理员仍能在用量统计页看到 A 的已有用量。
  await admin.goto('/project/usage-stats')
  await expect(admin.getByRole('row').filter({ hasText: a.email.split('@')[0] }).first(), '管理员仍能看到 A 的用量').toBeVisible()
  expect(usageOf(a.id).length).toBe(before)
  await admin.context().close()
})

test('UI-19 重新启用员工', async ({ page, browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui19' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')
  const admin = await ownerPage(browser)
  await setAccountStatusViaUI(admin, a.email, 'deactivate')
  const before = requestsOf(a.id).length

  // 1. 管理员在界面上重新启用 A。
  await setAccountStatusViaUI(admin, a.email, 'reactivate')
  expect(dbValue(`select status from users where id=${a.id}`)).toBe('activated')
  await admin.context().close()

  // 2. A 重新登录。3. 发消息并查看用量。
  await page.evaluate(() => localStorage.clear())
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  expect(await sendAndWait(page, 'Reply with Hello')).toBe(200)
  const reqs = requestsOf(a.id)
  expect(reqs.length, '历史调用保留且新增一次').toBe(before + 1)
  expect(reqs[reqs.length - 1].userId).toBe(a.id)
  await page.goto('/project/usage-stats')
  await expect(page.getByRole('row').filter({ hasText: a.email.split('@')[0] }).first()).toBeVisible()
})

test('UI-26 回复完成后刷新', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui26' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with KIWI')
  const before = requestsOf(a.id).length
  const usageBefore = usageOf(a.id).length

  await page.reload()
  await expect(chatInput(page)).toBeVisible()
  await page.waitForTimeout(3000)
  expect(requestsOf(a.id).length, '刷新不产生新调用').toBe(before)
  expect(usageOf(a.id).length, '刷新不增加用量').toBe(usageBefore)
  // 预期：已完成的对话仍然可见。
  await expect.soft(assistantMessages(page), '刷新后对话仍在').toHaveCount(1)
  await page.screenshot({ path: test.info().outputPath('after-reload.png'), fullPage: true })
  expect(dbValue(`select count(*) from usage_logs where user_id=${a.id}`)).toBe(String(usageBefore))
})
