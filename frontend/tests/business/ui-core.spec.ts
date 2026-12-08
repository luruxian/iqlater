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
  requestsOf,
  sendAndWait,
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

  await page.goto('/project/usage-stats')
  await expect(page.getByRole('row').filter({ hasText: a.email.split('@')[0] }).first()).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('usage-stats.png'), fullPage: true })
  await expect.soft(page.getByText(/Failed to load budget data|预算数据加载失败/), '员工用量页预算数据正常加载').toHaveCount(0)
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

  // 管理员按员工、按公司查看用量。
  const token = await ownerToken(request)
  const res = await gql(request, token, `{ projectMemberBudgets { userID monthSpent } }`, {}, { 'X-Project-ID': 'gid://axonhub/Project/1' })
  expect(res.errors, JSON.stringify(res.errors)).toBeFalsy()
  const ids = (res.data?.projectMemberBudgets ?? []).map((r: any) => String(r.userID))
  expect(ids.some((id: string) => id.endsWith(`/${a.id}`))).toBe(true)
  expect(ids.some((id: string) => id.endsWith(`/${b.id}`))).toBe(true)

  const owner = await browser.newContext()
  const po = await owner.newPage()
  await signInPage(po, OWNER.email, OWNER.password)
  await po.goto('/project/usage-stats')
  for (const e of [a, b]) {
    await expect(po.getByRole('row').filter({ hasText: e.email.split('@')[0] }).first()).toBeVisible()
  }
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

async function setUserStatus(request: any, userId: number, status: 'activated' | 'deactivated') {
  const token = await ownerToken(request)
  const res = await gql(request, token, `mutation($id: ID!) { updateUserStatus(id: $id, status: ${status}) { id status } }`, {
    id: `gid://axonhub/User/${userId}`,
  })
  expect(res.errors, JSON.stringify(res.errors)).toBeFalsy()
  return token
}

test('UI-18 手动停用员工', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui18' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')
  const before = requestsOf(a.id).length

  const token = await setUserStatus(request, a.id, 'deactivated')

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
  const explained = explanation !== ''
  expect.soft(explanation, '提示说明了账号已停用').toMatch(/disabled|deactivat|停用|禁用|sign-in/i)
  await page.screenshot({ path: test.info().outputPath('after-disable.png'), fullPage: true })
  expect(requestsOf(a.id).length, '停用后没有新调用').toBe(before)
  expect.soft(explained, '界面有提示或回到登录页').toBe(true)

  const again = await signInToken(request, a.email, a.password)
  expect(again.token, '停用后无法登录').toBe('')

  // 管理员仍能看到 A 的已有用量。
  const usage = await gql(request, token, `{ projectMemberBudgets { userID monthSpent } }`, {}, { 'X-Project-ID': 'gid://axonhub/Project/1' })
  const row = (usage.data?.projectMemberBudgets ?? []).find((r: any) => String(r.userID).endsWith(`/${a.id}`))
  expect.soft(row, '管理员仍能看到 A 的用量').toBeTruthy()
  expect(usageOf(a.id).length).toBe(before)
})

test('UI-19 重新启用员工', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ui19' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')
  await setUserStatus(request, a.id, 'deactivated')
  expect((await signInToken(request, a.email, a.password)).token).toBe('')
  const before = requestsOf(a.id).length

  await setUserStatus(request, a.id, 'activated')
  await page.context().clearCookies()
  await page.evaluate(() => localStorage.clear())
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  expect(await sendAndWait(page, 'Reply with Hello')).toBe(200)
  const reqs = requestsOf(a.id)
  expect(reqs.length, '历史调用保留且新增一次').toBe(before + 1)
  expect(reqs[reqs.length - 1].userId).toBe(a.id)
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
