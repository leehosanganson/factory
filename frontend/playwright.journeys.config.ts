import { defineConfig, devices } from '@playwright/test';
import { defineBddConfig } from 'playwright-bdd';

// The user journeys: plain-language .feature files, run in a real browser against a real server, Worker and database.
const testDir = defineBddConfig({ features: 'journeys/*.feature', steps: 'journeys/steps.ts', outputDir: 'journeys/.generated' });
const executablePath = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE;

export default defineConfig({
  testDir,
  outputDir: 'test-results/journeys',
  workers: 1,
  timeout: 90_000,
  expect: { timeout: 15_000 },
  forbidOnly: !!process.env.CI,
  // Playwright itself sometimes loses a response it traced ("was not bound in the connection"), so a journey gets a second try in CI.
  // Unlike the other browser tests, a pass on the second try passes the run. The GitHub reporter still notes the first failure on it.
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [['list'], ['github']] : 'list',
  // The server is reached over HTTPS with a certificate made for the run.
  use: { ignoreHTTPSErrors: true, actionTimeout: 15_000, trace: 'retain-on-failure', screenshot: 'only-on-failure', launchOptions: executablePath ? { executablePath } : {} },
  projects: [
    { name: 'computer', use: devices['Desktop Chrome'] },
    { name: 'phone', grep: /@phone/, use: devices['Pixel 7'] },
  ],
});
