// 职责: 业务验收 UX-01～UX-04：修改密码、重复创建员工、多行与 Unicode 对话、响应式布局。
// 关联文件:
//   frontend/tests/business/helpers.ts
//   frontend/src/features/settings/security/security-form.tsx
//   frontend/src/features/users/components/users-action-dialog.tsx
//   frontend/src/features/playground/index.tsx
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   UX-04 只能自动检查重叠、溢出和可点击性；"文字是否清晰易读"以截图交给人工确认。
import { test, expect, type Page } from '@playwright/test'
import {
  MODEL_A,
  OWNER,
  PASSWORD,
  assistantMessages,
  chatInput,
  createEmployee,
  dbValue,
  openPlayground,
  sendAndWait,
  signInPage,
  signInToken,
} from './helpers'

test('UX-01 修改密码成功', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ux01' })
  const newPassword = 'NewPwd-2026!x'
  await signInPage(page, a.email)
  await page.goto('/settings/profile')
  await page.getByText(/^(Security|安全)$/).first().click()
  await page.locator('input[name="oldPassword"]').fill(PASSWORD)
  await page.locator('input[name="newPassword"]').fill(newPassword)
  await page.locator('input[name="confirmPassword"]').fill(newPassword)
  await page.getByRole('button', { name: /^Change Password$|修改密码/ }).click()
  await expect(page.getByText(/Password changed successfully|密码.*成功/).first()).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('password-changed.png'), fullPage: true })

  expect((await signInToken(request, a.email, PASSWORD)).token, '旧密码失效').toBe('')
  expect((await signInToken(request, a.email, newPassword)).token, '新密码可用').not.toBe('')
})

test('UX-02 重复创建员工', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ux02' })
  const before = dbValue(`select id || ':' || status || ':' || updated_at from users where email='${a.email}'`)
  await signInPage(page, OWNER.email, OWNER.password)
  await page.goto('/users')
  await page.getByRole('button', { name: /^Add User|添加用户/ }).first().click()
  const dialog = page.getByRole('dialog')
  await dialog.locator('input[name="firstName"]').fill('Dup')
  await dialog.locator('input[name="lastName"]').fill('User')
  await dialog.locator('input[name="email"]').fill(a.email)
  await dialog.locator('input[name="password"]').fill(PASSWORD)
  await dialog.locator('input[name="confirmPassword"]').fill(PASSWORD)
  await dialog.getByRole('button', { name: /Save|Create|保存|创建|确定/ }).last().click()
  const toast = page.locator('[data-sonner-toast]').first()
  await toast.waitFor({ state: 'visible', timeout: 10000 }).catch(() => undefined)
  const message = ((await toast.textContent().catch(() => '')) ?? '') + ((await dialog.textContent().catch(() => '')) ?? '')
  await page.screenshot({ path: test.info().outputPath('duplicate.png'), fullPage: true })
  test.info().annotations.push({ type: '重复创建提示', description: message.slice(0, 300) })

  expect(dbValue(`select count(*) from users where email='${a.email}'`), '只有一个账号').toBe('1')
  expect(dbValue(`select id || ':' || status || ':' || updated_at from users where email='${a.email}'`), '原员工未被改动').toBe(before)
  // 预期：明确指出是字段重复，而不是笼统的失败或数据库报错。
  expect.soft(message, '提示说明邮箱已存在').toMatch(/already exists|duplicate|已存在|重复/i)
  expect.soft(message, '不暴露数据库错误').not.toMatch(/ent:|constraint|pq:|sql|violates/i)
  await page.reload()
  await page.waitForLoadState('networkidle')
})

test('UX-03 多行和 Unicode 对话', async ({ page, request }) => {
  const a = await createEmployee(request, { prefix: 'e2e-ux03' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  const lines = ['第一行：中文测试', 'سطر دوم: متن فارسی', 'Third line 🍊🚀', 'Repeat the three lines above exactly.']
  const input = chatInput(page)
  await input.click()
  for (let i = 0; i < lines.length; i++) {
    await input.pressSequentially(lines[i])
    if (i < lines.length - 1) await input.press('Shift+Enter')
  }
  expect(await input.inputValue(), 'Shift+Enter 换行，不发送').toBe(lines.join('\n'))
  const res = page.waitForResponse((r) => r.url().includes('/admin/playground/chat'))
  await input.press('Enter')
  const req = (await res).request()
  const sent = JSON.stringify(req.postDataJSON())
  for (const l of lines) expect(sent, `请求中保留：${l}`).toContain(JSON.stringify(l).slice(1, -1))
  await expect(page.getByRole('button', { name: /Generating|生成中/ })).toHaveCount(0, { timeout: 90000 })

  const userBubble = page.locator('.is-user').last()
  for (const l of lines) await expect(userBubble).toContainText(l)
  await expect(assistantMessages(page).last()).toContainText('🍊')
  const persian = page.getByText('متن فارسی').first()
  const dir = await persian.evaluate((el) => getComputedStyle(el).direction)
  test.info().annotations.push({ type: '波斯语文本方向', description: dir })
  await userBubble.screenshot({ path: test.info().outputPath('user-bubble.png') })
  await assistantMessages(page).last().screenshot({ path: test.info().outputPath('assistant-bubble.png') })

  // 重新打开对话：Playground 不保存历史。
  await page.reload()
  await expect(chatInput(page)).toBeVisible()
  await expect.soft(page.locator('.is-user'), '重新打开后对话仍在').toHaveCount(1, { timeout: 5000 })
})

async function layoutIssues(page: Page) {
  return page.evaluate(() => {
    const issues: string[] = []
    const vw = document.documentElement.clientWidth
    if (document.documentElement.scrollWidth > vw + 1) issues.push(`页面横向溢出 ${document.documentElement.scrollWidth}>${vw}`)
    const controls = Array.from(document.querySelectorAll('button, a[href], input, textarea, [role="tab"]')) as HTMLElement[]
    for (const el of controls) {
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0) continue
      const style = getComputedStyle(el)
      if (style.visibility === 'hidden') continue
      // 只检查自身不在可滚动容器内、却伸出视口的控件。
      let p: HTMLElement | null = el.parentElement
      let scrollable = false
      while (p) {
        const s = getComputedStyle(p)
        if (/(auto|scroll)/.test(s.overflowX + s.overflow) && p.scrollWidth > p.clientWidth) {
          scrollable = true
          break
        }
        p = p.parentElement
      }
      if (!scrollable && (r.right > vw + 1 || r.left < -1)) {
        issues.push(`控件超出视口: ${el.tagName} "${(el.textContent || el.getAttribute('aria-label') || '').trim().slice(0, 30)}"`)
      }
    }
    return issues
  })
}

for (const vp of [
  { name: 'desktop', width: 1440, height: 900, zoom: 1 },
  { name: 'mobile-390', width: 390, height: 844, zoom: 1 },
  { name: 'zoom-200', width: 720, height: 450, zoom: 2 },
]) {
  test(`UX-04 响应式布局 ${vp.name}`, async ({ browser, request }) => {
    const a = await createEmployee(request, { prefix: 'e2e-ux04' })
    // 200% 缩放 = 1440 宽窗口下 CSS 视口减半、deviceScaleFactor 2。
    const ctx = await browser.newContext({ viewport: { width: vp.width, height: vp.height }, deviceScaleFactor: vp.zoom })
    const page = await ctx.newPage()
    await page.goto('/sign-in')
    await page.waitForLoadState('networkidle')
    await page.screenshot({ path: test.info().outputPath(`${vp.name}-sign-in.png`), fullPage: true })
    const issues: Record<string, string[]> = { 'sign-in': await layoutIssues(page) }

    await signInPage(page, a.email)
    await page.goto('/project/playground')
    await expect(chatInput(page)).toBeVisible()
    // 小屏下输入区在设置区下方，允许滚动到达，但滚动后必须完整可见。
    const submit = page.getByRole('button', { name: 'Submit' })
    await submit.scrollIntoViewIfNeeded()
    await expect(submit, '发送按钮滚动后可见').toBeInViewport({ ratio: 1 })
    await chatInput(page).scrollIntoViewIfNeeded()
    await expect(chatInput(page), '输入框滚动后可见').toBeInViewport()
    issues.playground = await layoutIssues(page)
    await page.screenshot({ path: test.info().outputPath(`${vp.name}-playground.png`), fullPage: true })

    await page.goto('/project/usage-stats')
    await page.waitForLoadState('networkidle')
    issues['usage-stats'] = await layoutIssues(page)
    await page.screenshot({ path: test.info().outputPath(`${vp.name}-usage.png`), fullPage: true })
    await ctx.close()

    const octx = await browser.newContext({ viewport: { width: vp.width, height: vp.height }, deviceScaleFactor: vp.zoom })
    const op = await octx.newPage()
    await signInPage(op, OWNER.email, OWNER.password)
    await op.goto('/project/users')
    await op.waitForLoadState('networkidle')
    issues['project-users'] = await layoutIssues(op)
    await op.screenshot({ path: test.info().outputPath(`${vp.name}-users.png`), fullPage: true })
    const invite = op.getByRole('button', { name: /Invite User|邀请用户/ })
    await expect(invite, '邀请按钮可见可点').toBeVisible()
    await invite.click()
    const dialog = op.getByRole('dialog')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByRole('button', { name: /Create link|创建链接/ })).toBeInViewport()
    issues['invite-dialog'] = await layoutIssues(op)
    await op.screenshot({ path: test.info().outputPath(`${vp.name}-invite-dialog.png`) })
    await op.keyboard.press('Escape')
    if (vp.width < 768) {
      const menu = op.getByRole('button', { name: /Toggle Sidebar|菜单/ }).first()
      await menu.click()
      await op.screenshot({ path: test.info().outputPath(`${vp.name}-menu.png`) })
    }
    await octx.close()

    const flat = Object.entries(issues).flatMap(([k, v]) => v.map((i) => `${k}: ${i}`))
    test.info().annotations.push({ type: '布局问题', description: flat.join('\n') || '(无)' })
    expect.soft(flat, '没有控件被挤出视口或页面横向溢出').toEqual([])
  })
}
