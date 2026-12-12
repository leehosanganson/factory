import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// Captures the check choice offered when a link project is added, where Automatic
// says it checks the pages and links of a website with no tests. Runs only when
// FACTORY_WEBSITE_CHECK_SHOTS_DIR is set; the git link and check calls are mocked.
const outDir = process.env.FACTORY_WEBSITE_CHECK_SHOTS_DIR;

async function runtime(testInfo: { config: { metadata: Record<string, unknown> } }): Promise<Runtime> {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

async function mockProjects(page: Page) {
  const projects: { alias: string; url: string }[] = [];
  await page.route('**/ui/api/v1/git/projects', async (route: Route) => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON() as { url: string };
      const added = { alias: 'notes', url: body.url };
      projects.push(added);
      return route.fulfill({ status: 201, json: added });
    }
    return route.fulfill({ json: { available: true, projects } });
  });
  await page.route('**/ui/api/v1/projects/*/checks', async (route: Route) => {
    const project = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[5]);
    await route.fulfill({ json: { project, preset: 'automatic' } });
  });
}

for (const scheme of ['light', 'dark'] as const) {
  for (const [width, height] of [[1280, 800], [390, 844]] as const) {
    test(`website check choice at ${width}px ${scheme}`, async ({ page }, testInfo) => {
      test.skip(!outDir, 'FACTORY_WEBSITE_CHECK_SHOTS_DIR is not set');
      await page.setViewportSize({ width, height });
      await page.emulateMedia({ colorScheme: scheme });
      await mockProjects(page);
      const fixture = await runtime(testInfo);
      await page.goto(fixture.url);
      await page.getByLabel('Access token').fill(fixture.token);
      await page.getByRole('button', { name: 'Sign in' }).click();
      await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
      await page.getByRole('button', { name: 'Settings', exact: true }).or(page.getByRole('link', { name: 'Settings', exact: true })).first().click();
      await expect(page.getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
      await page.getByLabel('Public link').fill('https://example.com/notes.git');
      await page.getByRole('button', { name: 'Add link', exact: true }).click();
      const setup = page.locator('.project-setup-checks');
      await expect(setup.getByRole('radio', { name: /Automatic/ })).toBeChecked();
      await mkdir(outDir as string, { recursive: true });
      await setup.screenshot({ path: `${outDir}/website-check-choice-${width}-${scheme}.png` });
    });
  }
}
