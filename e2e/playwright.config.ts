import { defineConfig } from '@playwright/test';

// The specs are one user's story, in file order, against a real stack that
// `make e2e` starts. They share the account and the Threads they create.
export default defineConfig({
  testDir: '.',
  testMatch: /\d\d-.*\.spec\.ts/,
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 90_000,
  expect: { timeout: 15_000 },
  reporter: [['list'], ['html', { open: 'never', outputFolder: 'report' }]],
  use: {
    baseURL: process.env.E2E_BASE_URL ?? 'https://localhost:18444',
    ignoreHTTPSErrors: true,
    // A non-UTC zone, so time labels are checked the way most people see them.
    timezoneId: 'America/New_York',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    // The app's service worker stays out of these specs; see 01-first-run.spec.ts.
    serviceWorkers: 'block',
  },
  outputDir: 'results',
});
