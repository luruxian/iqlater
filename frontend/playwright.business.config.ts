// 职责: 业务验收 E2E（tests/business）的 Playwright 配置：本机 Chrome、真实模型、独立后端 8099 与测试库。
// 关联文件:
//   frontend/playwright.config.ts
//   frontend/tests/business/helpers.ts
//   frontend/tests/business/seed-env.sh
// 遵循的 Rules:
//   .agents/rules/e2e.md
// 注意事项:
//   运行前先启动连 iqlater_chat_test 的后端（端口 8099）并执行 seed-env.sh。
//   用例调用真实模型，超时按分钟级设置；并发保持较低，避免上游限流。
import { defineConfig } from '@playwright/test'

declare const process: { env: Record<string, string | undefined> }

process.env.AXONHUB_API_URL = process.env.AXONHUB_API_URL || 'http://localhost:8099'

export default defineConfig({
  testDir: './tests/business',
  testMatch: ['**/*.spec.ts'],
  fullyParallel: true,
  workers: 3,
  retries: 0,
  timeout: 180 * 1000,
  expect: { timeout: 15 * 1000 },
  outputDir: './test-results/business',
  reporter: [
    ['list'],
    ['json', { outputFile: './playwright-report/business-results.json' }],
    ['html', { outputFolder: './playwright-report/business', open: 'never' }],
  ],
  use: {
    baseURL: 'http://localhost:9527',
    channel: 'chrome',
    headless: true,
    viewport: { width: 1440, height: 900 },
    locale: 'en-US',
    trace: 'retain-on-failure',
    screenshot: 'on',
  },
  webServer: {
    command: 'pnpm dev',
    port: 9527,
    reuseExistingServer: true,
    timeout: 120 * 1000,
    env: {
      VITE_PORT: '9527',
      VITE_API_URL: process.env.AXONHUB_API_URL,
    },
  },
})
