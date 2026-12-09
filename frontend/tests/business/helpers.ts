// 职责: 业务验收 E2E 的公共工具：管理员 GraphQL、邀请注册员工、Playground 选模型与发消息、测试库只读查询。
// 关联文件:
//   frontend/tests/auth.utils.ts
//   frontend/tests/business/seed-env.sh
//   frontend/src/features/playground/index.tsx
//   frontend/src/components/auto-complete-select.tsx
//   internal/server/api/invitation.go
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   用例连真实模型，依赖 seed-env.sh 从开发库复制的渠道；不要在这里改成 mock。
//   db() 直接读 E2E_DB（默认 iqlater_chat_test），只用于断言，不写数据。
import { execFileSync } from 'node:child_process'
import { expect, type APIRequestContext, type Page } from '@playwright/test'
import { signInAsAdmin } from '../auth.utils'

declare const process: { env: Record<string, string | undefined> }

export const OWNER = {
  email: process.env.AXONHUB_ADMIN_EMAIL || 'my@example.com',
  password: process.env.AXONHUB_ADMIN_PASSWORD || 'pwd123456',
}

export const E2E_DB = process.env.E2E_DB || 'postgres://localhost:5432/iqlater_chat_test?sslmode=disable'
export const PASSWORD = 'pwd123456'

/** 模型 A、B：开发库里最便宜且有价格的两个模型，分属两个渠道。model 是 Playground 里显示的请求模型名（渠道去掉了 sub2api-* 前缀）。 */
export const MODEL_A = { channel: 'magpie-openai', model: 'gpt-6-luna' }
export const MODEL_B = { channel: 'magpie-anthropic', model: 'claude-haiku-5-5' }

/** 默认部门（项目 1）与其 Developer 角色。 */
export const DEFAULT_PROJECT_GID = 'gid://axonhub/Project/1'

export type Employee = { id: number; email: string; password: string; token: string }

export function uid(prefix: string) {
  return `${prefix}-${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`
}

/** 在测试库执行只读 SQL，返回按行、按 | 分列的结果。 */
export function db(sql: string): string[][] {
  const out = execFileSync('psql', [E2E_DB, '-At', '-c', sql], { encoding: 'utf8' }).trim()
  return out ? out.split('\n').map((line) => line.split('|')) : []
}

export function dbValue(sql: string): string {
  return db(sql)[0]?.[0] ?? ''
}

export async function signInToken(request: APIRequestContext, email: string, password: string) {
  const res = await request.post('/admin/auth/signin', { data: { email, password } })
  return { status: res.status(), token: res.ok() ? ((await res.json()).token as string) : '' }
}

export async function ownerToken(request: APIRequestContext) {
  const { token } = await signInToken(request, OWNER.email, OWNER.password)
  expect(token, 'owner sign-in').toBeTruthy()
  return token
}

export async function gql<T = any>(
  request: APIRequestContext,
  token: string,
  query: string,
  variables: Record<string, unknown> = {},
  headers: Record<string, string> = {}
): Promise<{ data?: T; errors?: any[]; status: number }> {
  const res = await request.post('/admin/graphql', {
    headers: { Authorization: `Bearer ${token}`, ...headers },
    data: { query, variables },
  })
  const status = res.status()
  const body = await res.json().catch(() => ({}))
  return { data: body.data, errors: body.errors, status }
}

/** 通过部门邀请链接注册员工（系统唯一的员工开通方式），默认加入项目 1 的 Developer 角色。 */
export async function createEmployee(
  request: APIRequestContext,
  opts: { prefix?: string; adminToken?: string; projectGid?: string; roleId?: number } = {}
): Promise<Employee> {
  const adminToken = opts.adminToken ?? (await ownerToken(request))
  const projectGid = opts.projectGid ?? DEFAULT_PROJECT_GID
  const projectId = Number(projectGid.split('/').pop())
  const roleId =
    opts.roleId ?? Number(dbValue(`select id from roles where project_id=${projectId} and name='Developer' and deleted_at=0`))
  const inv = await request.post('/admin/invitations', {
    headers: { Authorization: `Bearer ${adminToken}`, 'X-Project-ID': projectGid },
    data: { roleID: roleId, maxUses: 1, expiresInHours: 24 },
  })
  expect(inv.ok(), `create invitation: ${await inv.text()}`).toBeTruthy()
  const token = (await inv.json()).token as string
  const email = `${uid(opts.prefix ?? 'e2e-emp')}@example.com`
  const reg = await request.post(`/auth/invitations/${encodeURIComponent(token)}/register`, {
    data: { email, password: PASSWORD, firstName: 'E2E', lastName: email.split('@')[0] },
  })
  expect(reg.ok(), `register: ${await reg.text()}`).toBeTruthy()
  const body = await reg.json()
  const id = Number(dbValue(`select id from users where email='${email}'`))
  return { id, email, password: PASSWORD, token: body.token }
}

export async function signInPage(page: Page, email: string, password = PASSWORD) {
  // 管理员首次进入页面时会弹出 System Onboarding，挡住后续点击；出现即跳过。
  await page.addLocatorHandler(page.getByRole('button', { name: /Skip Tour|跳过/ }), async (btn) => {
    await btn.click()
  })
  await page.goto('/sign-in')
  await signInAsAdmin(page, { email, password })
}

async function pickOption(page: Page, placeholder: RegExp, text: string) {
  const input = page.getByPlaceholder(placeholder).first()
  await input.click()
  await input.fill(text)
  const option = page.getByRole('option', { name: new RegExp(text.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&')) }).first()
  await option.waitFor({ state: 'visible', timeout: 15000 })
  await option.click()
}

/** 打开 Playground 并通过界面选择渠道与模型。 */
export async function openPlayground(page: Page, target: { channel: string; model: string }) {
  await page.goto('/project/playground')
  await expect(page.getByPlaceholder(/Type a message|输入消息/)).toBeVisible({ timeout: 20000 })
  await pickOption(page, /Select a channel|选择渠道/, target.channel)
  await pickOption(page, /Select a model|选择模型/, target.model)
}

export function chatInput(page: Page) {
  return page.getByPlaceholder(/Type a message|输入消息/)
}

/** 发送一条消息并等待流式响应结束，返回 HTTP 状态。 */
export async function sendAndWait(page: Page, text: string, timeout = 90000) {
  const response = page.waitForResponse((r) => r.url().includes('/admin/playground/chat'), { timeout })
  await chatInput(page).fill(text)
  await chatInput(page).press('Enter')
  const res = await response
  await res.finished().catch(() => undefined)
  // 发送按钮的 aria-label 始终是 Submit；用侧栏重试按钮的 Generating... 判断流是否结束。
  await expect(page.getByRole('button', { name: /Generating|生成中/ })).toHaveCount(0, { timeout })
  return res.status()
}

export function assistantMessages(page: Page) {
  return page.locator('.is-assistant')
}

export type RequestRow = { id: number; userId: number; model: string; status: string; source: string }

export function requestsOf(userId: number): RequestRow[] {
  return db(`select id,user_id,model_id,status,source from requests where user_id=${userId} order by id`).map((r) => ({
    id: Number(r[0]),
    userId: Number(r[1]),
    model: r[2],
    status: r[3],
    source: r[4],
  }))
}

export function usageOf(userId: number) {
  return db(
    `select request_id,model_id,prompt_tokens,completion_tokens,coalesce(total_cost::text,'') from usage_logs where user_id=${userId} order by id`
  ).map((r) => ({ requestId: Number(r[0]), model: r[1], prompt: Number(r[2]), completion: Number(r[3]), cost: r[4] }))
}

/** 管理员在"部门成员"页通过行菜单停用或重新启用员工账号（含确认框）。 */
export async function setAccountStatusViaUI(adminPage: Page, email: string, action: 'deactivate' | 'reactivate') {
  await adminPage.goto('/project/users')
  const row = adminPage.getByRole('row').filter({ hasText: email }).first()
  await expect(row).toBeVisible({ timeout: 20000 })
  await row.getByRole('button', { name: /Open menu|打开菜单/ }).click()
  const label = action === 'deactivate' ? /Deactivate account|停用账号/ : /Reactivate account|重新启用账号/
  await adminPage.getByRole('menuitem', { name: label }).click()
  const dialog = adminPage.getByRole('alertdialog').or(adminPage.getByRole('dialog')).first()
  await dialog.getByRole('button', { name: label }).click()
  await expect(dialog).toBeHidden()
}

// ---- 请求日志页（/project/requests）的界面操作 ----

/** 打开 faceted 筛选器（Status / Employee 等），勾选或取消一个选项后关闭。 */
export async function toggleFacetedFilter(page: Page, title: RegExp, option: string | RegExp) {
  await page.getByRole('button', { name: title }).first().click()
  const popover = page.locator('[data-radix-popper-content-wrapper]').last()
  if (typeof option === 'string') await popover.getByPlaceholder(title).fill(option).catch(() => undefined)
  await popover.getByRole('option', { name: option }).first().click()
  await page.keyboard.press('Escape')
  await page.waitForLoadState('networkidle')
}

export async function setModelFilter(page: Page, text: string) {
  await page.getByPlaceholder(/Filter by Mod|按模型/).fill(text)
  await page.waitForTimeout(800) // 输入有防抖
  await page.waitForLoadState('networkidle')
}

/** 在日期选择器里点选起止日（YYYY-MM-DD），再点 Confirm。 */
export async function pickDateRange(page: Page, from: string, to: string) {
  await page.getByRole('button', { name: /Pick date range|选择日期|\d{4}/ }).first().click()
  const pop = page.locator('[data-radix-popper-content-wrapper]').last()
  // 范围模式下同一天点两次会取消选择，所以单日只点一次。
  for (const d of from === to ? [from] : [from, to]) {
    const day = pop.locator(`[data-day="${d}"]:not([data-outside]) button, button[data-day="${d}"]`).first()
    await day.click()
  }
  await pop.getByRole('button', { name: /^(Confirm|确认)$/ }).click()
  await page.waitForLoadState('networkidle')
}

export async function setRowsPerPage(page: Page, n: number) {
  await page.getByRole('combobox').filter({ hasText: /^\d+$/ }).last().click()
  await page.getByRole('option', { name: String(n), exact: true }).click()
  await page.waitForLoadState('networkidle')
}

/** 当前页请求行：返回每行的请求编号与文本。 */
export async function requestRowsOnPage(page: Page) {
  await page.waitForLoadState('networkidle')
  await page.waitForTimeout(600)
  const rows = page.locator('tbody tr').filter({ hasText: /#\d+/ })
  const n = await rows.count()
  const out: { id: number; text: string }[] = []
  for (let i = 0; i < n; i++) {
    const text = ((await rows.nth(i).textContent()) ?? '').replace(/\s+/g, ' ')
    const m = text.match(/#(\d+)/)
    if (m) out.push({ id: Number(m[1]), text })
  }
  return out
}

export function localDay(offsetDays = 0) {
  const d = new Date(Date.now() + offsetDays * 86400000)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}
