import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A finished request with changes and no pull request shows where the change is, and the operator alone gets a GitHub
// link in its menu where GitHub could give a pull request. The threads and the operator's GitHub and link reads are
// mocked; the sign-in is the real runtime.
const created = '2026-01-01T12:00:00Z';
const threadID = 'no-pr-note-thread';
const changes = [{ path: 'footer.html', added: 1, deleted: 1 }];
const screenshotDir = process.env.NO_GITHUB_SHOT_DIR;
const githubConnection = (page: Page) => page.locator('#github-connection');
const more = (page: Page) => page.locator('.decision-block').getByRole('button', { name: 'More actions', exact: true });
const download = (page: Page) => page.locator('.decision-block .download-link');

// githubOffers opens the result's menu and returns its GitHub links.
async function githubOffers(page: Page) {
  await more(page).click();
  await expect(page.getByRole('button', { name: 'Save for reuse', exact: true })).toBeVisible();
  return page.locator('.close-options-menu a[href="#github"]');
}

type Job = Record<string, unknown>;
type Source = { link?: string; github?: 'connected' | 'not_connected' | 'unavailable' };

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// mockProjectSource answers the operator's GitHub and link reads. Only the operator's page asks for them.
async function mockProjectSource(page: Page, source: Source) {
  const github = source.github ?? 'not_connected';
  if (github === 'unavailable') {
    await page.route('**/ui/api/v1/github', (route) => route.fulfill({ status: 503, json: { error: { code: 'github_unavailable', message: 'GitHub is not set up.' } } }));
  } else {
    await page.route('**/ui/api/v1/github', (route) => route.fulfill({ json: { available: true, connected: github === 'connected', projects: [] } }));
  }
  const projects = source.link ? [{ alias: 'site', url: source.link, added_at: created }] : [];
  await page.route('**/ui/api/v1/git/projects', (route) => route.fulfill({ json: { available: true, projects } }));
}

// openThread mocks one finished request with the given jobs and opens it from the board.
async function openThread(page: Page, jobs: Job[], mine = true) {
  const thread = { id: threadID, title: 'Fix the footer', status: 'done', created_at: created, updated_at: created, mine, project: 'site' };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route('**/ui/api/v1/threads?scope=project', (route) => route.fulfill({ json: { threads: [thread], has_more: false } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, read_only: !mine, jobs } }));
  // A teammate's request is on the project listing, so the board switches to Everyone first.
  if (!mine) await page.getByRole('button', { name: 'Everyone on this project', exact: true }).click();
  await page.locator(`[data-thread-id="${threadID}"]`).click();
}

const finished = (id: string, extra: Record<string, unknown>): Job => ({
  id, status: 'succeeded', created_at: created, updated_at: created, changes, specification: { repository: 'site', task: 'Fix the footer' }, ...extra,
});

async function signInAs(page: Page, fixture: Runtime, token: string) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

// shot captures the What changed block at phone and desktop widths, in light and dark colors.
async function shot(page: Page, name: string) {
  if (!screenshotDir) return;
  await mkdir(screenshotDir, { recursive: true });
  // Two crops: the What changed block alone, and the whole request result, which carries the delivery line and any Apply control.
  const crops = [
    ['', page.locator('.job-changes').first()],
    ['result-', page.locator('.thread-result')],
  ] as const;
  for (const [label, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
    await page.setViewportSize(viewport);
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      for (const [prefix, block] of crops) {
        await block.screenshot({ path: join(screenshotDir, `${name}-${prefix}${label}-${scheme}.png`) });
      }
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.setViewportSize({ width: 1280, height: 900 });
}

test('operator: a public github.com link offers Connect GitHub, which opens the connection card', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { link: 'https://github.com/example/site', github: 'not_connected' });
  await signInAs(page, fixture, fixture.token);
  await openThread(page, [finished('link-github', { download: true })]);
  await expect(download(page)).toBeVisible();
  await expect(page.locator('.thread-result')).not.toContainText('No pull request');
  await shot(page, 'operator-github-link');
  const offers = await githubOffers(page);
  await expect(offers).toHaveText(['Connect GitHub']);
  await offers.click();
  await expect(page.getByRole('heading', { level: 1, name: 'GitHub', exact: true })).toBeVisible();
  await expect(githubConnection(page)).toBeInViewport();
});

for (const [name, source, offer] of [
  ['a github.com link with GitHub connected offers to add the repository', { link: 'https://github.com/example/site', github: 'connected' }, ['Add this repository in GitHub']],
  ['a public link to another host gives no GitHub link', { link: 'https://gitlab.example.org/team/site', github: 'not_connected' }, []],
  ['a project without GitHub, with GitHub not connected, offers Connect GitHub', { github: 'not_connected' }, ['Connect GitHub']],
  ['a project where GitHub is not set up gives no GitHub link', { github: 'unavailable' }, []],
] satisfies [string, Source, string[]][]) {
  test(`operator: ${name}`, { tag: '@core' }, async ({ page }) => {
    const fixture = await runtime();
    await mockProjectSource(page, source);
    await signInAs(page, fixture, fixture.token);
    await openThread(page, [finished('offer', { download: true })]);
    await expect(download(page)).toBeVisible();
    await expect(await githubOffers(page)).toHaveText(offer);
  });
}

test('operator: a projects-folder change shows the folder Approve sends it to, not GitHub', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { github: 'not_connected' });
  await signInAs(page, fixture, fixture.token);
  const folderResult = { project: 'site', branch: 'factory/folder1', can_approve: true, applied: false, undone: false };
  await openThread(page, [finished('folder', { folder_result: folderResult, download: true })]);
  const decision = page.locator('.decision-block');
  const place = decision.getByRole('img', { name: 'The changes are kept apart from “site” until someone approves them.', exact: true });
  await expect(place).toHaveText('site');
  await expect(decision.getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
  // Both edges are read together, because the ticket may still be sliding in.
  expect(await decision.evaluate((block) => {
    const approve = [...block.querySelectorAll('button')].find((button) => button.textContent?.trim() === 'Approve')!;
    return block.querySelector('[role="img"][aria-label*="kept apart"]')!.getBoundingClientRect().left - approve.getBoundingClientRect().right;
  })).toBeGreaterThan(0);
  await expect(await githubOffers(page)).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(more(page)).toBeFocused();
  await shot(page, 'operator-folder');
});

test('owner: the change is a download, with no GitHub offer', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await signInAs(page, fixture, fixture.submitterToken);
  await openThread(page, [finished('owner', { download: true })]);
  await expect(download(page)).toBeVisible();
  await expect(page.locator('.thread-result')).not.toContainText('GitHub');
  await expect(await githubOffers(page)).toHaveCount(0);
  await shot(page, 'owner-download');
});

test('teammate: a teammate request has no link or offer', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await signInAs(page, fixture, fixture.submitterToken);
  await openThread(page, [finished('teammate', {})], false);
  await expect(page.getByPlaceholder('Add a comment')).toBeVisible();
  await expect(page.locator('.thread-job').first().locator('.changed-files')).toContainText('footer.html');
  await expect(page.locator('.thread-job').first().getByRole('link')).toHaveCount(0);
  await expect(more(page)).toHaveCount(0);
});
