import { defineConfig, devices } from '@playwright/test';
import { defineBddConfig } from 'playwright-bdd';

// The user journeys: plain-language .feature files, run in a real browser against a real server, Worker and database.
const testDir = defineBddConfig({ features: 'journeys/*.feature', steps: ['journeys/shared.ts', 'journeys/steps.ts', 'journeys/*.steps.ts'], outputDir: 'journeys/.generated' });
const executablePath = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE;

export default defineConfig({
  testDir,
  outputDir: 'test-results/journeys',
  // Every scenario has a Factory of its own, so some can run side by side.
  fullyParallel: true,
  workers: process.env.CI ? 4 : 2,
  timeout: process.env.JOURNEY_OUT ? 300_000 : 90_000,
  expect: { timeout: 15_000 },
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['list'], ['github']] : 'list',
  // The server is reached over HTTPS with a certificate made for the run. The browser accepts it as a whole: when only the page
  // accepts it (ignoreHTTPSErrors), Playwright's Chromium 1208 crashes with SIGTRAP in about one invitation journey in ten.
  use: { ignoreHTTPSErrors: true, actionTimeout: 15_000, trace: 'retain-on-failure', screenshot: 'only-on-failure', launchOptions: { ...(process.env.JOURNEY_OUT ? { slowMo: 350 } : {}), args: ['--ignore-certificate-errors', '--host-resolver-rules=MAP factory.test 127.0.0.1'], ...(executablePath ? { executablePath } : {}) } },
  projects: [
    { name: 'computer', use: devices['Desktop Chrome'] },
    { name: 'phone', grep: /@phone/, use: devices['Pixel 7'] },
  ],
});
