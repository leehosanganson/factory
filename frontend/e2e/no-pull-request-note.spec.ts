import { expect, test } from '@playwright/test';
import type { Locator, Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// A finished request with changes and no pull request says where the change went, and the operator alone gets
// a Settings link where GitHub could give a pull request. The threads and the operator's GitHub and link reads are
// mocked; the sign-in is the real runtime.
const created = '2026-01-01T12:00:00Z';
const threadID = 'no-pr-note-thread';
const changes = [{ path: 'footer.html', added: 1, deleted: 1 }];
const screenshotDir = process.env.NO_GITHUB_SHOT_DIR;
const githubConnection = (page: Page) => page.locator('#github-connection');
const note = (job: Locator) => job.locator('.delivery-note');

type Job = Record<string, unknown>;
type Source = { link?: string; github?: 'connected' | 'not_connected' | 'unavailable' };

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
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

test('operator: a public github.com link says so and offers Connect GitHub, which opens the connection card', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { link: 'https://github.com/example/site', github: 'not_connected' });
  await signInAs(page, fixture, fixture.token);
  await openThread(page, [finished('link-github', { download: true })]);
  const job = page.locator('.thread-job').first();
  await expect(note(job)).toContainText('No pull request was opened, because this project is a public link, not a GitHub project.');
  await expect(note(job)).toContainText('Download the changed files to copy them into your project');
  await expect(page.locator('.delivery-line').first()).toHaveText('Ready to download as a zip. This project is a public link, not a GitHub project.');
  const connect = note(job).getByRole('link', { name: 'Connect GitHub to get pull requests next time' });
  await expect(connect).toHaveAttribute('href', '#github');
  await shot(page, 'operator-github-link');
  await connect.click();
  await expect(githubConnection(page).getByRole('heading', { name: 'GitHub connection', exact: true })).toBeVisible();
  await expect(githubConnection(page)).toBeInViewport();
});

test('operator: a github.com link with GitHub connected offers to add the repository instead', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { link: 'https://github.com/example/site', github: 'connected' });
  await signInAs(page, fixture, fixture.token);
  await openThread(page, [finished('link-connected', { download: true })]);
  const job = page.locator('.thread-job').first();
  await expect(note(job).getByRole('link', { name: 'Add this repository in GitHub to get pull requests next time' })).toHaveAttribute('href', '#github');
  await expect(note(job)).not.toContainText('Connect GitHub');
});

test('operator: a public link to another host gives no GitHub link', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { link: 'https://gitlab.example.org/team/site', github: 'not_connected' });
  await signInAs(page, fixture, fixture.token);
  await openThread(page, [finished('link-other', { download: true })]);
  const job = page.locator('.thread-job').first();
  await expect(note(job)).toContainText('No pull request was opened, because this project is a public link, not a GitHub project.');
  await expect(note(job).getByRole('link')).toHaveCount(0);
  await expect(note(job)).not.toContainText('GitHub is not connected');
  await shot(page, 'operator-other-host');
});

test('operator: a project without GitHub, with GitHub not connected, offers Connect GitHub', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { github: 'not_connected' });
  await signInAs(page, fixture, fixture.token);
  await openThread(page, [finished('no-github', { download: true })]);
  const job = page.locator('.thread-job').first();
  await expect(note(job)).toContainText('No pull request was opened, because GitHub is not connected to Factory.');
  await expect(note(job).getByRole('link', { name: 'Connect GitHub to get pull requests next time' })).toHaveAttribute('href', '#github');
  await expect(page.locator('.delivery-line').first()).toHaveText('Ready to download as a zip. GitHub is not connected to Factory.');
  await shot(page, 'operator-not-connected');
});

test('operator: a project where GitHub is not set up says no pull request was opened, with no link', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { github: 'unavailable' });
  await signInAs(page, fixture, fixture.token);
  await openThread(page, [finished('unavailable', {})]);
  const job = page.locator('.thread-job').first();
  await expect(note(job)).toHaveText('No pull request was opened for this project. Follow-ups you send in this request build on this change.');
  await expect(note(job).getByRole('link')).toHaveCount(0);
});

test('operator: a projects-folder change points to Apply to project, not to GitHub', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await mockProjectSource(page, { github: 'not_connected' });
  await signInAs(page, fixture, fixture.token);
  const folderResult = { project: 'site', branch: 'factory/folder1', applied: false, undone: false };
  await openThread(page, [finished('folder', { folder_result: folderResult, download: true })]);
  const job = page.locator('.thread-job').first();
  await expect(note(job)).toContainText('No pull request was opened, because this project is in your projects folder. Use Apply to project above to copy the change into the project.');
  await expect(note(job).getByRole('link')).toHaveCount(0);
  // The Apply control is shown above the note, so the note's "above" is true on the page.
  const apply = job.getByRole('button', { name: 'Apply to project' });
  await expect(apply).toBeVisible();
  const applyBox = await apply.boundingBox();
  const noteBox = await note(job).boundingBox();
  expect(applyBox && noteBox && applyBox.y < noteBox.y).toBe(true);
  await expect(page.locator('.delivery-line').first()).toHaveText('Saved in your projects folder. Use Apply to project to copy it into the project.');
  await shot(page, 'operator-folder');
});

test('owner: a public github.com link says the change came back as a download, with no GitHub offer', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await signInAs(page, fixture, fixture.submitterToken);
  await openThread(page, [finished('owner', { download: true })]);
  const job = page.locator('.thread-job').first();
  await expect(note(job)).toContainText('No pull request was opened for this project.');
  await expect(note(job)).toContainText('Download the changed files to copy them into your project');
  await expect(note(job).getByRole('link')).toHaveCount(0);
  await expect(note(job)).not.toContainText('GitHub');
  await expect(page.locator('.delivery-line').first()).toHaveText('Ready to download as a zip.');
  await shot(page, 'owner-download');
});

test('teammate: a teammate request says only that no pull request was opened', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await signInAs(page, fixture, fixture.submitterToken);
  await openThread(page, [finished('teammate', {})], false);
  const job = page.locator('.thread-job').first();
  await expect(job.locator('.delivery-note')).toHaveText('No pull request was opened for this project.');
  await expect(job.getByRole('link')).toHaveCount(0);
});
