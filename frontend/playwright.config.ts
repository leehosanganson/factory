import { defineConfig, devices } from '@playwright/test';
import { resolve } from 'node:path';
import { mkdtempSync } from 'node:fs';
import { availableParallelism, tmpdir } from 'node:os';

const frontendDir = resolve(import.meta.dirname);
const fixture = resolve(frontendDir, 'e2e/fixture.py');
const binary = resolve(frontendDir, '../bin/factory');

// Each worker gets its own fixture server, so tests that change server state never meet another worker's
// changes. Set FACTORY_E2E_WORKERS rather than --workers: the server count is fixed when the config loads.
const workers = Number(process.env.FACTORY_E2E_WORKERS) || (process.env.CI ? 4 : Math.max(1, Math.floor(availableParallelism() / 2)));

// Playwright loads this file again in every worker process. Only the runner starts servers and reads the
// metadata below, so a worker skips the temporary directory instead of leaving an empty one behind.
const runner = process.env.TEST_WORKER_INDEX === undefined;
const runtimeDir = runner ? mkdtempSync(resolve(tmpdir(), 'factory-dashboard-playwright-')) : '';
// The ports sit below the ephemeral ranges of Linux (32768-60999), macOS and Windows (49152-65535). The
// fixture's own servers and outgoing connections take ephemeral ports, so a port drawn from those ranges
// was sometimes already in use when the fixture started.
const firstPort = 20000 + Math.floor(Math.random() * (12000 - workers));
const servers = Array.from({ length: workers }, (_, index) => ({ port: firstPort + index, runtimeFile: resolve(runtimeDir, `dashboard-runtime-${index}.json`) }));

export default defineConfig({
  testDir: './e2e',
  // The *.test.mjs files there test scripts, and run with Node in `make check`.
  testMatch: '**/*.spec.ts',
  // Also the tests of one file run side by side, each worker on its own server. A file whose tests build on each other says so.
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 1 : 0,
  // A test that fails and then passes on retry fails the run, so a flaky test is reported rather than hidden.
  failOnFlakyTests: Boolean(process.env.CI),
  workers,
  reporter: process.env.CI ? [['list'], ['github']] : 'list',
  outputDir: 'test-results',
  metadata: { dashboardRuntimeFiles: servers.map((server) => server.runtimeFile) },
  globalTeardown: './e2e/global-teardown.ts',
  use: {
    ...devices['Desktop Chrome'],
    // The browser accepts the fixture's certificate as a whole. When only the page accepts it (ignoreHTTPSErrors), each new
    // connection fails first and is tried again, a page load up to 23 times, and past its limit the browser gives up with
    // net::ERR_TOO_MANY_RETRIES.
    launchOptions: { args: ['--ignore-certificate-errors'], ...(process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE } : {}) },
    ignoreHTTPSErrors: true,
    // Layers and rows stand still at once, so a test never measures one on its way or meets the copy of a closing one.
    // motion.spec.ts is about the movement and turns it on.
    contextOptions: { reducedMotion: 'reduce' },
    // With that flag the app's service worker would run in every test. Only the specs about it allow it.
    serviceWorkers: 'block',
    trace: 'off',
    screenshot: 'only-on-failure',
    video: 'off',
  },
  webServer: servers.map(({ port, runtimeFile }) => ({
    command: `exec python3 "${fixture}" --binary "${binary}" --port ${port} --runtime-file "${runtimeFile}"`,
    url: `https://127.0.0.1:${port}/ui/session`,
    ignoreHTTPSErrors: true,
    reuseExistingServer: false,
    timeout: 60_000,
    stdout: 'pipe' as const,
    stderr: 'pipe' as const,
  })),
});
