import { expect, test } from '@playwright/test';
import type { Route, TestInfo } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// Captures the opening line while the first session read is held. Runs only when FACTORY_SESSION_SHOTS_DIR is set.
const outDir = process.env.FACTORY_SESSION_SHOTS_DIR;
const sessionURL = '**/ui/session';

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

for (const scheme of ['light', 'dark'] as const) {
  for (const [width, height] of [[1280, 800], [390, 844]] as const) {
    test(`opening line at ${width}px ${scheme}`, async ({ page }, testInfo) => {
      test.skip(!outDir, 'Screenshot capture is opt-in');
      await page.setViewportSize({ width, height });
      await page.emulateMedia({ colorScheme: scheme });
      const fixture = await runtime(testInfo);
      await page.goto(fixture.url);
      await page.getByLabel('Access token').fill(fixture.token);
      await page.getByRole('button', { name: 'Sign in' }).click();
      await expect(page.getByRole('heading', { name: 'Your requests', exact: true })).toBeVisible();

      let release!: () => void;
      const gate = new Promise<void>((resolve) => { release = resolve; });
      const held = new Promise<void>((resolve) => {
        page.route(sessionURL, async (route: Route) => { resolve(); await gate; await route.continue(); }, { times: 1 });
      });
      await page.reload();
      await held;
      await expect(page.getByText('Opening Factory…')).toBeVisible();
      await mkdir(outDir!, { recursive: true });
      await page.screenshot({ path: join(outDir!, `session-loading-${width}-${scheme}.png`) });
      release();
      await expect(page.getByRole('heading', { name: 'Your requests', exact: true })).toBeVisible();
    });
  }
}
