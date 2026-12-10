import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

// A teammate on the same project sees the project's other requests read-only, with no owner controls.
// The thread responses are the only mocked parts; the sign-in is the real runtime.
const ownThreadID = 'teammate-own-thread';
const otherThreadID = 'teammate-other-thread';
const created = '2026-01-01T12:00:00Z';
const ownThread = { id: ownThreadID, title: 'Add a greeting to hello.txt', status: 'done', created_at: created, updated_at: created, mine: true, project: 'fixture' };
const otherThread = { id: otherThreadID, title: 'Rename the sample heading', status: 'done', created_at: created, updated_at: created, mine: false, project: 'fixture' };
const changes = [{ path: 'hello.txt', added: 3, deleted: 0, preview: '@@ -0,0 +1,3 @@\n+hello\n+from\n+Factory\n' }];
const otherDetail = {
  thread: otherThread,
  read_only: true,
  jobs: [{
    id: 'teammate-other-job', status: 'succeeded', created_at: created, updated_at: created,
    pull_request: { url: 'https://github.com/example/fixture/pull/12', number: 12 },
    changes, verification: { checks: [{ name: 'tests', outcome: 'passed' }] },
  }],
};

async function signIn(page: Page, fixtureURL: string, token: string) {
  await page.goto(fixtureURL);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
}

async function mockBoard(page: Page) {
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [ownThread] } }));
  await page.route('**/ui/api/v1/threads?scope=project', (route) => route.fulfill({
    json: { threads: [ownThread, otherThread], has_more: false },
  }));
  await page.route(`**/ui/api/v1/threads/${otherThreadID}`, (route) => route.fulfill({ json: otherDetail }));
}

async function runtimeFixture(testInfo: { config: { metadata: Record<string, unknown> } }): Promise<Runtime> {
  const runtimeFile = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

for (const [name, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`teammate view on ${name}`, () => {
    test.use({ viewport });

    test('the project listing marks a teammate request read-only and keeps the owner board', async ({ page }, testInfo) => {
      const fixture = await runtimeFixture(testInfo);
      await mockBoard(page);
      await signIn(page, fixture.url, fixture.submitterToken);
      await page.reload();
      const mine = page.getByRole('region', { name: 'Your requests' });
      await expect(mine.locator(`[data-thread-id="${ownThreadID}"]`)).toBeVisible();
      await expect(mine.locator(`[data-thread-id="${otherThreadID}"]`)).toHaveCount(0);

      await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
      await expect(page.getByRole('button', { name: 'Everyone on this project', exact: true })).toHaveAttribute('aria-pressed', 'true');
      const other = mine.locator(`[data-thread-id="${otherThreadID}"]`);
      await expect(other).toBeVisible();
      await expect(mine.getByText('Requested by a teammate · Project: fixture', { exact: true })).toBeVisible();
      await expect(mine.getByRole('button', { name: 'Stop', exact: true })).toHaveCount(0);
      await page.screenshot({ path: testInfo.outputPath(`teammate-board-${name}.png`), fullPage: true });
    });

    test('a teammate request opens read-only with its pull request and changes but no owner controls', async ({ page }, testInfo) => {
      const fixture = await runtimeFixture(testInfo);
      await mockBoard(page);
      await signIn(page, fixture.url, fixture.submitterToken);
      await page.reload();
      await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
      await page.locator(`[data-thread-id="${otherThreadID}"]`).click();
      const review = page.getByRole('region', { name: 'Request review', exact: true });
      await expect(review.getByRole('heading', { level: 2 })).toBeVisible();
      await expect(review.getByText('Read only. A teammate made this request', { exact: false })).toBeVisible();
      await expect(review.getByRole('link', { name: 'Open pull request #12', exact: true })).toHaveAttribute('href', 'https://github.com/example/fixture/pull/12');
      await expect(review.getByRole('heading', { name: 'What changed', exact: true })).toBeVisible();
      await expect(review.getByRole('group', { name: 'Change to hello.txt' })).toBeVisible();
      for (const control of ['Stop', 'Ask Factory to check this work']) {
        await expect(review.getByRole('button', { name: control, exact: true })).toHaveCount(0);
      }
      await expect(review.getByLabel('Follow-up task', { exact: true })).toHaveCount(0);
      await expect(review.getByRole('link', { name: 'Download the changed files (.zip)', exact: true })).toHaveCount(0);
      await page.screenshot({ path: testInfo.outputPath(`teammate-request-${name}.png`), fullPage: true });
    });
  });
}
