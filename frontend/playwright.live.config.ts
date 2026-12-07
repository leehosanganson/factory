import { defineConfig, devices } from '@playwright/test';

export default defineConfig({
  testDir: './live',
  workers: 1,
  retries: 0,
  forbidOnly: true,
  timeout: 60_000,
  globalTimeout: 90_000,
  reporter: 'list',
  outputDir: process.env.FACTORY_TEST_EVIDENCE || '/tmp/factory-live-results',
  use: {
    ...devices['Desktop Chrome'],
    baseURL: 'https://localhost',
    ignoreHTTPSErrors: true,
    launchOptions: { chromiumSandbox: true },
    actionTimeout: 10_000,
    navigationTimeout: 10_000,
    trace: 'off',
    screenshot: 'off',
    video: 'off',
  },
});
