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
  sendAndWait,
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
  const a = await createEmployee(request, { prefix: 'e2e-sec03' })
  const ctx = await browser.newContext()
  const p = await ctx.newPage()
  for (const path of ['/project/usage-stats', '/users', '/channels', '/project/requests']) {
    await p.goto(path)
    await p.waitForURL(/sign-in/, { timeout: 15000 })
  }
  // 直接请求后端：GraphQL、报告类下载（请求内容预览）都要求登录。
  const g = await request.post('/admin/graphql', { data: { query: '{ me { email } }' } })
  expect(g.status()).toBe(401)
  const anyReq = dbValue('select id from requests order by id limit 1') || '1'
  const preview = await request.get(`/admin/requests/${anyReq}/preview`)
  expect(preview.status()).toBe(401)
  const stats = await request.post('/admin/graphql', { data: { query: '{ projectMemberBudgets { userID monthSpent } }' }, headers: P1 })
  expect(stats.status()).toBe(401)
  void a
  await ctx.close()
})

test('SEC-04 员工不能执行管理员操作', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-sec04' })
  const channelsBefore = db('select id,name,status,updated_at from channels order by id')
  await signInPage(page, a.email)
  for (const path of ['/users', '/channels', '/models', '/system', '/project/users']) {
    await page.goto(path)
    await page.waitForLoadState('networkidle')
    await expect(page.getByText(/Access Denied|访问被拒绝|403|Forbidden|没有权限/i).first(), `${path} 被拒绝`).toBeVisible()
  }
  // 服务端：越权操作被拒绝。
  const tries: Record<string, { q: string; v?: any; h?: any }> = {
    createUser: {
      q: `mutation($i: CreateUserInput!) { createUser(input: $i) { id } }`,
      v: { i: { email: `${uid('e2e-sec04-new')}@example.com`, password: 'pwd123456', firstName: 'x', lastName: 'y' } },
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
  expect(dbValue(`select coalesce(monthly_budget::text,'') from user_projects where user_id=${a.id}`)).toBe('')
  expect(dbValue(`select status from users where id=1`)).toBe('activated')
})

test('SEC-05 跨用户访问对话/日志链接', async ({ browser, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-sec05a' })
  const b = await createEmployee(request, { prefix: 'e2e-sec05b' })
  const secret = uid('SECRET-SEC05')
  const cb = await browser.newContext()
  const pb = await cb.newPage()
  await signInPage(pb, b.email)
  await openPlayground(pb, MODEL_A)
  await sendAndWait(pb, `Reply with OK. ${secret}`)
  // Playground 对话没有独立 URL；用可复制的请求详情（日志详情）链接测试。
  test.info().annotations.push({ type: '说明', description: 'Playground 对话没有可复制的 URL，按日志详情链接执行' })
  expect(pb.url()).not.toMatch(/thread|conversation|chat\//)
  const bReq = requestsOf(b.id)[0]
  await pb.goto(requestDetailPath(bReq.id))
  await expect(pb.getByText(secret).first(), '正向对照：B 能打开').toBeVisible({ timeout: 20000 })

  const ca = await browser.newContext()
  const pa = await ca.newPage()
  await signInPage(pa, a.email)
  await pa.goto(requestDetailPath(bReq.id))
  await pa.waitForLoadState('networkidle')
  await pa.screenshot({ path: test.info().outputPath('a-opens-b-log.png'), fullPage: true })
  await expect(pa.getByText(secret)).toHaveCount(0)
  await expect(pa.getByText(/not found|denied|无权|不存在|未找到/i).first()).toBeVisible()
  const preview = await request.get(`/admin/requests/${bReq.id}/preview`, { headers: { Authorization: `Bearer ${a.token}`, ...P1 } })
  expect(preview.status(), 'A 下载 B 的请求内容被拒绝').toBeGreaterThanOrEqual(400)
  await Promise.all([ca.close(), cb.close()])
})

test('SEC-06 登录和搜索中的特殊字符', async ({ page, request }) => {
  const payload = "test' OR '1'='1"
  // 界面登录。
  await page.goto('/sign-in')
  await page.getByTestId('sign-in-email').fill(payload)
  await page.getByTestId('sign-in-password').fill('wrong-password')
  await page.getByTestId('sign-in-submit').click()
  await page.waitForTimeout(1500)
  await expect(page).toHaveURL(/sign-in/)
  expect(await page.evaluate(() => localStorage.getItem('axonhub_access_token'))).toBeFalsy()
  // 接口登录。
  const api = await request.post('/admin/auth/signin', { data: { email: payload, password: 'wrong-password' } })
  expect(api.status()).toBeGreaterThanOrEqual(400)
  expect(api.status()).toBeLessThan(500)
  const body = await api.text()
  expect(body).not.toMatch(/sql|syntax|postgres|pq:|goroutine|panic|\.go:\d+/i)

  // 搜索：请求列表的模型、员工搜索。
  const a = await createEmployee(request, { prefix: 'e2e-sec06' })
  await signInPage(page, a.email)
  const errors: string[] = []
  page.on('response', async (r) => {
    if (r.url().includes('/admin/graphql')) {
      const t = await r.text().catch(() => '')
      if (r.status() >= 500 || /sql|syntax error|pq:|goroutine|panic/i.test(t)) errors.push(`${r.status()} ${t.slice(0, 200)}`)
    }
  })
  await page.goto(`/project/requests?modelId=${encodeURIComponent(payload)}`)
  await page.waitForLoadState('networkidle')
  const search = page.getByPlaceholder(/model|模型|search|搜索/i).first()
  if (await search.isVisible().catch(() => false)) {
    await search.fill(payload)
    await page.waitForTimeout(1500)
    await page.waitForLoadState('networkidle')
  }
  const owner = await ownerToken(request)
  const r = await gql(request, owner, `query($m: String!) { requests(first: 10, where: { modelIDContains: $m }) { totalCount } }`, { m: payload }, P1)
  expect(r.status).toBeLessThan(500)
  expect(r.errors, '查询正常执行，输入按普通文本处理').toBeFalsy()
  expect(r.data.requests.totalCount).toBe(0)
  expect(errors, '无数据库错误或堆栈').toEqual([])
  await page.screenshot({ path: test.info().outputPath('search.png'), fullPage: true })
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
