// 职责: 业务验收 UI-22（流式输出时断网），以及本轮不执行用例的登记：UI-20/21/23、UI-27/28、SEC-02、ATT-01/02/05。
// 关联文件:
//   frontend/tests/business/helpers.ts
//   frontend/src/features/playground/index.tsx
//   internal/server/biz/auth.go
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   本轮只用真实模型（用户 2026-12-08 决定），无法人为制造上游故障或超时，UI-20/21/23 登记为跳过。
//   会话有效期写死为空闲 30 天、最长 90 天，SEC-02 无法在测试中等待过期。
import { test, expect } from '@playwright/test'
import { MODEL_A, assistantMessages, chatInput, createEmployee, db, openPlayground, requestsOf, signInPage, usageOf } from './helpers'

test('UI-22 流式输出时断网', async ({ page, context, request }) => {
  test.setTimeout(300000)
  const a = await createEmployee(request, { prefix: 'e2e-ui22' })
  await signInPage(page, a.email)
  await openPlayground(page, MODEL_A)
  await chatInput(page).fill('Write a long numbered list of 40 fruits, each with a two-sentence description.')
  await chatInput(page).press('Enter')
  // 等到开始输出后断网。
  await expect(assistantMessages(page).last()).toContainText(/\w{3,}/, { timeout: 60000 })
  await context.setOffline(true)
  const partial = ((await assistantMessages(page).last().textContent()) ?? '').length
  await page.waitForTimeout(5000)
  await page.screenshot({ path: test.info().outputPath('offline.png'), fullPage: true })
  const toast = await page.locator('[data-sonner-toast]').first().textContent({ timeout: 2000 }).catch(() => '')
  const stillGenerating = await page.getByRole('button', { name: /Generating|生成中/ }).count()
  test.info().annotations.push({ type: '断网时界面', description: `toast=${toast || '(无)'}; 仍显示生成中=${stillGenerating > 0}; 已显示字符=${partial}` })

  await context.setOffline(false)
  await page.waitForTimeout(5000)
  await page.screenshot({ path: test.info().outputPath('reconnected.png'), fullPage: true })
  // 服务端最终结果被保留（完成或取消都算有最终状态），且只有一次调用。断开后服务端要等上游结束才落最终状态，最多等 120 秒。
  const started = Date.now()
  await expect
    .poll(() => requestsOf(a.id)[0]?.status, { timeout: 120000, intervals: [3000] })
    .toMatch(/^(completed|canceled|failed)$/)
  const reqs = requestsOf(a.id)
  expect(reqs, '只有一次模型调用').toHaveLength(1)
  test.info().annotations.push({
    type: '服务端最终状态',
    description: `${reqs[0].status}（恢复网络后约 ${Math.round((Date.now() - started) / 1000) + 5} 秒落定）；用量记录 ${usageOf(a.id).length} 条`,
  })

  // 重新打开历史、日志、用量，不再产生新调用。
  await page.reload()
  await expect(chatInput(page)).toBeVisible()
  await page.goto('/project/requests')
  await page.waitForLoadState('networkidle')
  await expect(page.locator('tbody tr').filter({ hasText: MODEL_A.model }).first()).toBeVisible()
  await page.goto('/project/usage-stats')
  await page.waitForLoadState('networkidle')
  expect(requestsOf(a.id), '重新打开页面不产生新调用').toHaveLength(1)
  test.info().annotations.push({ type: '用量记录', description: JSON.stringify(usageOf(a.id)) })
  // 预期：界面提示中断。
  expect.soft(!!toast || stillGenerating === 0, '断网时界面有中断提示或结束生成状态').toBe(true)
  void db
})

const notRun: Array<[string, string]> = [
  ['UI-20 模型服务商故障', '本轮只用真实模型，无法让上游返回受控错误'],
  ['UI-21 回复超时', '本轮只用真实模型，无法制造超过超时时长的慢响应'],
  ['UI-23 失败后手动重试', '依赖受控的上游故障；重试按钮本身在 UI-10/UI-26 的界面中存在'],
  ['UI-27 生成个人报告', '功能缺口：系统没有个人报告生成或导出功能'],
  ['UI-28 生成管理报告', '功能缺口：系统没有公司/管理报告生成或导出功能（/analytics 只有看板，无导出）'],
  ['SEC-02 会话过期', '会话有效期写死为空闲 30 天、最长 90 天（internal/server/biz/auth.go），无法配置短有效期'],
  ['ATT-01 PDF 附件与基于附件的回答', '用户决定本轮不测附件；Playground 只支持图片附件'],
  ['ATT-02 文本附件', '用户决定本轮不测附件；Playground 只支持图片附件'],
  ['ATT-05 附件大小边界', '用户决定本轮不测附件'],
]
for (const [title, reason] of notRun) {
  test(title, async () => {
    test.info().annotations.push({ type: '未执行原因', description: reason })
    test.skip(true, reason)
  })
}
