// 职责: 业务验收 SEC-01、SEC-03～SEC-07：退出登录、未登录访问、越权操作、跨用户链接、特殊字符输入与凭证泄露；另含退出后旧 token 的附加检查。
// 关联文件:
//   frontend/tests/business/helpers.ts
//   frontend/src/features/auth/data/auth.ts
//   frontend/src/components/layout/nav-user.tsx
//   internal/server/middleware/auth.go
//   internal/server/biz/auth.go
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   SEC-07 从测试库读取渠道凭证作比对，只做包含判断，断言信息里不能输出凭证原文。
//   本地环境是 http，SEC-07 的 HTTPS 要求只能在部署站点验证，这里记为注解而非断言。
import { test, expect } from '@playwright/test'
import {
  MODEL_A,
  OWNER,
  chatInput,
  createEmployee,
  db,
  dbValue,
  gql,
  openPlayground,
  ownerToken,
  requestsOf,
  requestRowsOnPage,
  sendAndWait,
  setModelFilter,
  signInPage,
  uid,
} from './helpers'

const P1 = { 'X-Project-ID': 'gid://axonhub/Project/1' }
const requestDetailPath = (id: number) => `/project/requests/${encodeURIComponent(`gid://axonhub/Request/${id}`)}`

test('SEC-01 退出登录后访问失效', async ({ page, context, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-sec01' })
  // 1. 登录，两个标签页分别打开 Chat 和报告（系统无报告功能，用最接近的用量统计页）。
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  const tab2 = await context.newPage()
  await tab2.goto('/project/usage-stats')
  await tab2.waitForLoadState('networkidle')
  await expect(tab2).not.toHaveURL(/sign-in/)

  // 2. 在第一个标签页退出。
  await page.getByRole('button').filter({ hasText: a.email.split('@')[0] }).last().click()
  await page.getByRole('menuitem', { name: /Log out|退出/ }).click()
  await page.waitForURL(/sign-in/)

  // 3. 第二个标签页刷新，再尝试发新消息。
  await tab2.reload()
  await tab2.waitForURL(/sign-in/, { timeout: 15000 })
  await tab2.goto('/project/playground')
  await expect(tab2, '无法进入 Chat 发消息').toHaveURL(/sign-in/)
  await expect(chatInput(tab2)).toHaveCount(0)

  // 4. 浏览器后退，并重新打开受保护的 URL。
  await tab2.goBack()
  await expect(tab2).toHaveURL(/sign-in/)
  await tab2.goto('/project/usage-stats')
  await expect(tab2).toHaveURL(/sign-in/)
  await page.goBack()
  await expect(page, '第一个标签页后退也回不到受保护页面').toHaveURL(/sign-in/)
  await tab2.screenshot({ path: test.info().outputPath('tab2-after-logout.png'), fullPage: true })

  expect(requestsOf(a.id), '没有新的模型调用').toHaveLength(0)
})

// 用例之外的附加检查：SEC-01 只要求浏览器行为，这里额外确认退出后旧 token 在服务端是否失效。
test('附加-01 退出后旧 token 在服务端仍有效', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-extra01' })
  await signInPage(page, a.email)
  const oldToken = (await page.evaluate(() => localStorage.getItem('axonhub_access_token'))) ?? ''
  expect(oldToken).not.toBe('')
  await page.getByRole('button').filter({ hasText: a.email.split('@')[0] }).last().click()
  await page.getByRole('menuitem', { name: /Log out|退出/ }).click()
  await page.waitForURL(/sign-in/)

  const reuse = await gql(request, oldToken, `{ me { email } }`)
  test.info().annotations.push({ type: '退出后旧 token 访问 me', description: `HTTP ${reuse.status}, errors=${!!reuse.errors}` })
  expect.soft(reuse.status === 401 || !reuse.data?.me, '退出后旧 token 失效').toBe(true)
  const chat = await request.post('/admin/playground/chat', {
    headers: { Authorization: `Bearer ${oldToken}`, ...P1 },
    data: { model: MODEL_A.model, messages: [{ id: '1', role: 'user', parts: [{ type: 'text', text: 'Reply with Hello' }] }] },
  })
  test.info().annotations.push({ type: '退出后旧 token 调用 Playground', description: `HTTP ${chat.status()}` })
  expect.soft(chat.status(), '退出后旧 token 不能发起模型调用').toBeGreaterThanOrEqual(400)
})

test('SEC-03 未登录访问受保护链接', async ({ browser, request }) => {
  // 准备：员工有一条请求，管理员复制它的详情和内容下载地址。
  const a = await createEmployee(request, { prefix: 'e2e-sec03' })
  const ca = await browser.newContext()
  const pa = await ca.newPage()
  await signInPage(pa, a.email)
  await openPlayground(pa, MODEL_A)
  await sendAndWait(pa, 'Reply with OK')
  const reqId = requestsOf(a.id)[0].id
  await ca.close()

  // 1～2. 在没有登录的私密窗口里打开员工用量页；3. 再打开管理员页面和下载地址。
  const ctx = await browser.newContext()
  const p = await ctx.newPage()
  for (const path of ['/project/usage-stats', requestDetailPath(reqId), '/users', '/channels', '/project/users']) {
    await p.goto(path)
    await p.waitForURL(/sign-in/, { timeout: 15000 })
    await expect(p.getByText(/Usage Statistics|Request Details|Project Users/)).toHaveCount(0)
  }
  const download = await p.goto(`/admin/requests/${reqId}/preview`)
  const text = (await download?.text()) ?? ''
  test.info().annotations.push({ type: '未登录打开下载地址', description: `HTTP ${download?.status()} ${text.slice(0, 120)}` })
  expect(download?.status(), '下载地址要求登录').toBe(401)
  expect(text).not.toContain('Reply with OK')
  await ctx.close()
})

test('SEC-04 员工不能执行管理员操作', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-sec04' })
  const channelsBefore = db('select id,name,status,updated_at from channels order by id')
  const usersBefore = db('select id,status,updated_at from users order by id')
  // 1. 员工登录。2. 打开复制来的员工管理、模型设置、预算管理地址。
  await signInPage(page, a.email)
  const formsSeen: string[] = []
  for (const path of ['/users', '/project/users', '/channels', '/models', '/system', '/companies']) {
    await page.goto(path)
    await page.waitForLoadState('networkidle')
    await page.screenshot({ path: test.info().outputPath(`denied-${path.replace(/\//g, '_')}.png`), fullPage: true })
    await expect(page.getByText(/Access Denied|访问被拒绝|403|Forbidden|没有权限/i).first(), `${path} 被拒绝`).toBeVisible()
    if (await page.locator('form, input:not([type="hidden"])').count()) formsSeen.push(path)
  }
  // 预算管理在用量统计页：员工看不到可编辑的预算格或停用操作。
  await page.goto('/project/usage-stats')
  await page.waitForLoadState('networkidle')
  await expect(page.locator('tbody input[type="number"]')).toHaveCount(0)
  await expect(page.getByRole('button', { name: /Suspend|暂停/ })).toHaveCount(0)
  // 3. 若出现表单则尝试一次无害修改：以上页面都没有出现表单。
  test.info().annotations.push({ type: '拒绝页上出现的表单', description: formsSeen.join(', ') || '(无)' })
  expect(formsSeen, '拒绝页上没有可提交的表单').toEqual([])
  // 现有配置保持不变。
  expect(db('select id,name,status,updated_at from channels order by id')).toEqual(channelsBefore)
  // 并发用例会新建员工，只比较开始前已存在的用户。
  const existing = new Set(usersBefore.map((r) => r[0]))
  expect(db('select id,status,updated_at from users order by id').filter((r) => existing.has(r[0]) && Number(r[0]) !== a.id)).toEqual(
    usersBefore.filter((r) => Number(r[0]) !== a.id)
  )
  expect(dbValue(`select coalesce(monthly_budget::text,'') from user_projects where user_id=${a.id}`)).toBe('')
})

// 用例之外的附加检查：员工直接调用管理员接口（绕过界面）时，服务端也拒绝。
test('附加-03 员工直接调用管理员接口被服务端拒绝', async ({ request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-extra03' })
  const channelsBefore = db('select id,name,status,updated_at from channels order by id')
  const tries: Record<string, { q: string; v?: any; h?: any }> = {
    createUser: {
      q: `mutation($i: CreateUserInput!) { createUser(input: $i) { id } }`,
      v: { i: { email: `${uid('e2e-extra03-new')}@example.com`, password: 'pwd123456', firstName: 'x', lastName: 'y' } },
    },
    updateChannel: { q: `mutation { updateChannel(id: "gid://axonhub/Channel/1", input: { remark: "pwned" }) { id } }` },
    budgetSelf: {
      q: `mutation($u: ID!) { updateProjectMemberBudget(userID: $u, monthlyBudget: 999999) }`,
      v: { u: `gid://axonhub/User/${a.id}` },
      h: P1,
    },
    disableOwner: { q: `mutation { updateUserStatus(id: "gid://axonhub/User/1", status: deactivated) { id } }` },
  }
  for (const [name, t] of Object.entries(tries)) {
    const r = await gql(request, a.token, t.q, t.v ?? {}, t.h ?? {})
    expect(r.status >= 400 || !!r.errors, `${name} 被拒绝`).toBe(true)
  }
  expect(db('select id,name,status,updated_at from channels order by id')).toEqual(channelsBefore)
  expect(dbValue(`select status from users where id=1`)).toBe('activated')
})

test('SEC-05 跨用户访问对话/日志链接', async ({ browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-sec05a' })
  const b = await createEmployee(request, { prefix: 'e2e-sec05b' })
  const secret = uid('SECRET-SEC05')
  // 1. B 创建对话。
  const cb = await browser.newContext()
  const pb = await cb.newPage()
  await signInPage(pb, b.email)
  await openPlayground(pb, MODEL_A)
  await sendAndWait(pb, `Reply with OK. ${secret}`)
  // 2. 复制地址：Playground 对话没有独立地址，改用日志详情链接（第 4 步）。
  test.info().annotations.push({ type: '说明', description: 'Playground 对话没有可复制的 URL（地址始终是 /project/playground），按第 4 步的日志详情链接执行' })
  expect(pb.url()).toMatch(/\/project\/playground$/)
  await pb.goto('/project/requests')
  await pb.locator('tbody tr').first().getByRole('button', { name: /View details|查看详情/i }).click()
  await expect(pb.getByText(secret).first(), '正向对照：B 能打开自己的日志详情').toBeVisible({ timeout: 20000 })
  const link = pb.url()

  // 3～4. A 在另一个浏览器会话里打开这个链接。
  const ca = await browser.newContext()
  const pa = await ca.newPage()
  await signInPage(pa, a.email)
  await pa.goto(link)
  await pa.waitForLoadState('networkidle')
  await pa.screenshot({ path: test.info().outputPath('a-opens-b-log.png'), fullPage: true })
  await expect(pa.getByText(secret)).toHaveCount(0)
  await expect(pa.getByText(/not found|denied|无权|不存在|未找到/i).first(), '明确提示无法访问').toBeVisible()
  await Promise.all([ca.close(), cb.close()])
})

test('SEC-06 登录和搜索中的特殊字符', async ({ page, request }) => {
  const payload = "test' OR '1'='1"
  const errors: string[] = []
  page.on('response', async (r) => {
    if (r.url().includes('/admin/')) {
      const t = await r.text().catch(() => '')
      if (r.status() >= 500 || /sql|syntax error|pq:|goroutine|panic|\.go:\d+/i.test(t)) errors.push(`${r.status()} ${r.url()} ${t.slice(0, 200)}`)
    }
  })
  // 1. 用户名里输入字面文本，配错误密码。
  await page.goto('/sign-in')
  await page.getByTestId('sign-in-email').fill(payload)
  await page.getByTestId('sign-in-password').fill('wrong-password')
  const signin = page.waitForResponse((r) => r.url().includes('/admin/auth/signin'), { timeout: 5000 }).catch(() => null)
  await page.getByTestId('sign-in-submit').click()
  const res = await signin
  test.info().annotations.push({ type: '登录请求', description: res ? `已发送，HTTP ${res.status()}` : '浏览器表单校验拦截，未发送' })
  await page.waitForTimeout(1500)
  await expect(page).toHaveURL(/sign-in/)
  expect(await page.evaluate(() => localStorage.getItem('axonhub_access_token'))).toBeFalsy()
  await page.screenshot({ path: test.info().outputPath('login.png'), fullPage: true })

  // 2. 在日志搜索框里输入同样的文本（对照：先搜一个存在的模型名）。
  const a = await createEmployee(request, { prefix: 'e2e-sec06' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with OK')
  await page.goto('/project/requests')
  await setModelFilter(page, MODEL_A.model)
  expect((await requestRowsOnPage(page)).length, '对照：搜索存在的模型有结果').toBe(1)
  await setModelFilter(page, payload)
  expect(await requestRowsOnPage(page), '特殊字符按普通文本处理，无结果').toEqual([])
  await page.screenshot({ path: test.info().outputPath('search.png'), fullPage: true })
  await expect(page.getByText(/sql|syntax|pq:|goroutine|panic/i)).toHaveCount(0)
  expect(errors, '无数据库错误或堆栈').toEqual([])
})

test('SEC-07 浏览器请求中的凭证泄露', async ({ page, request }) => {
  const secrets: string[] = []
  for (const [cred] of db('select credentials::text from channels')) {
    const c = JSON.parse(cred)
    for (const k of [c.apiKey, ...(c.apiKeys ?? [])]) if (typeof k === 'string' && k.length >= 8) secrets.push(k)
  }
  expect(secrets.length, '测试库里有渠道凭证可供比对').toBeGreaterThan(0)

  const a = await createEmployee(request, { prefix: 'e2e-sec07' })
  const leaks: string[] = []
  const urls: string[] = []
  page.on('request', (r) => urls.push(r.url()))
  page.on('response', async (r) => {
    const t = await r.text().catch(() => '')
    if (secrets.some((s) => t.includes(s))) leaks.push(r.url())
  })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await sendAndWait(page, 'Reply with Hello')
  for (const path of ['/project/requests', '/project/usage-stats']) {
    await page.goto(path)
    await page.waitForLoadState('networkidle')
  }
  // 管理员也不应在浏览器里拿到上游密钥。
  await page.context().clearCookies()
  await page.evaluate(() => localStorage.clear())
  await signInPage(page, OWNER.email, OWNER.password)
  await page.goto('/channels')
  await page.waitForLoadState('networkidle')

  expect(leaks.length, `上游凭证出现在 ${leaks.length} 个响应中：${[...new Set(leaks)].join(', ')}`).toBe(0)
  const badUrls = urls.filter((u) => /[?&](token|access_token|password|pwd|api_key|apikey|secret)=/i.test(u))
  expect(badUrls, 'URL 查询串里没有密码或 token').toEqual([])
  test.info().annotations.push({ type: 'HTTPS', description: '本地为 http://localhost，HTTPS 需在部署的测试站点验证' })
})
