import { expect, test } from './fixture.js';
import { chooseOption, chooseProject } from './controls.js';
import type { Locator, Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { checkScreen, cropScreen } from './notebook-screens.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Before sending, the request form says where the result will come back for the chosen project. After a website
// change, the result offers Preview first and the zip second. The session, the operator's GitHub, link and notebook
// reads, and the threads are mocked; the sign-in is the real runtime.
// RESULT_PATH_SHOTS, when set, saves screenshots at 1280 and 390 wide, in light and dark, to .local/result-path-shots.
const shotDir = process.env.RESULT_PATH_SHOTS ? resolve(import.meta.dirname, '../../.local/result-path-shots') : '';
const created = '2026-01-01T12:00:00Z';
const threadID = 'result-path-thread';
const jobID = 'result-path-job';
const repositories = ['local', 'shop', 'site', 'blog', 'notes'];
const projectLabel = (name: string) => name === 'local' ? 'Practice project (empty)' : name;
const pullRequestLine = 'Factory will open a pull request for you to review.';
const folderLine = 'The result is saved in your projects folder. Choose Approve to copy the change into the project.';
const downloadLine = "No pull request: you'll download the changed files from the result.";

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// mockProjects gives the session five projects: the practice project, a GitHub repository (shop), a projects-folder
// project (site), a public link (blog) and a notebook (notes), which also sits in the projects folder.
async function mockProjects(page: Page, github: 'connected' | 'not_connected' = 'connected', projects = repositories) {
  const withProjects = async (route: Route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, repositories: projects, folder_projects: ['site', 'notes'] } });
  };
  await page.route('**/ui/session', withProjects);
  await page.route('**/ui/login', withProjects);
  await page.route('**/ui/api/v1/goals**', (route) => route.fulfill({ json: { goals: [] } }));
  await page.route('**/ui/api/v1/github', (route) => route.fulfill({ json: { available: true, connected: github === 'connected', projects: [{ alias: 'shop', repository: 'example/shop', base_branch: 'main' }] } }));
  await page.route('**/ui/api/v1/git/projects', (route) => route.fulfill({ json: { available: true, projects: [{ alias: 'blog', url: 'https://example.com/blog.git', added_at: created }] } }));
  await page.route('**/ui/api/v1/folder/notebooks', (route) => route.fulfill({ json: { notebooks: [{ name: 'notes', title: 'Notes' }] } }));
}

async function signIn(page: Page, token: string) {
  const runtime = await fixture();
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
}

const draftForm = (page: Page) => page.getByRole('dialog', { name: 'New request' });
const destination = (form: Locator) => form.locator('.result-destination');

test('search finds a project by its name and remembers the last choice', async ({ page }) => {
  await mockProjects(page, 'connected', [...repositories, 'team-site', 'team_site', 'office']);
  await signIn(page, (await fixture()).token);
  await page.getByRole('button', { name: 'New request' }).click();
  const form = draftForm(page);
  const project = form.getByLabel('Project', { exact: true });
  await project.click();
  const search = page.getByRole('searchbox', { name: 'Find a project' });
  await expect(search).toBeFocused();
  await search.fill('Team-');
  await expect(page.getByRole('option')).toHaveText(['team-site']);
  await search.fill('team');
  await expect(page.getByRole('option')).toHaveText(['team-site', 'team_site']);
  await search.press('ArrowDown');
  await page.keyboard.press('ArrowUp');
  await expect(search).toBeFocused();
  await search.fill('zebra');
  await expect(page.getByRole('status').filter({ hasText: 'No projects found.' })).toBeVisible();
  await search.press('Enter');
  await search.fill('');
  await search.press('Enter');
  await expect(form.locator('select[name="repository"]')).toHaveValue('');
  await search.fill('team');
  await search.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(form.locator('select[name="repository"]')).toHaveValue('team_site');
  await project.click();
  await expect(page.getByRole('option').first()).toHaveText('team_site');
});

test('Project supports keyboard selection and submits the chosen alias', async ({ page }) => {
  await mockProjects(page);
  await signIn(page, (await fixture()).token);
  await page.getByRole('button', { name: 'New request' }).click();
  const form = draftForm(page);
  const project = form.getByLabel('Project', { exact: true });
  await project.press('ArrowDown');
  await page.keyboard.press('End');
  await expect(page.getByRole('option', { name: /notes/ })).toBeFocused();
  await page.keyboard.press('Home');
  await expect(page.getByRole('option', { name: /Practice project/ })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('option', { name: 'shop' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(project).toBeFocused();
  await project.press('Enter');
  await page.keyboard.type('si');
  await expect(page.getByRole('option', { name: /site/ })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(project).toHaveText('site');
  await form.getByLabel('Task', { exact: true }).fill('Review contact details');
  await form.getByRole('button', { name: 'Save as draft' }).click();
  await page.locator('.drafts-tray summary').click();
  await expect(page.locator('.drafts-tray')).toContainText('site');
});

test('Saving without a Project opens the project list instead of saving', async ({ page }) => {
  await mockProjects(page);
  await signIn(page, (await fixture()).token);
  await page.getByRole('button', { name: 'New request' }).click();
  const form = draftForm(page);
  const project = form.getByRole('button', { name: 'Project', exact: true });
  await expect(project).toHaveText('Choose a project');
  await form.getByLabel('Task', { exact: true }).fill('Review contact details');
  await form.getByRole('button', { name: 'Save as draft' }).click();
  await expect(project).toHaveAttribute('aria-expanded', 'true');
  await expect(page.getByRole('listbox', { name: 'Project' })).toBeVisible();
  await expect(form).toBeVisible();
});

test('the new request dialog says where each kind of project sends its result', async ({ page }) => {
  await mockProjects(page);
  await signIn(page, (await fixture()).token);
  await page.getByRole('button', { name: 'New request' }).click();
  const form = draftForm(page);
  await expect(destination(form)).toBeHidden();
  const cases: [string, string][] = [['shop', pullRequestLine], ['site', folderLine], ['blog', downloadLine]];
  for (const [project, line] of cases) {
    await chooseProject(page, projectLabel(project));
    await expect(destination(form)).toHaveText(line);
    await expect(destination(form)).toBeVisible();
  }
  for (const project of ['notes', 'local']) {
    await chooseProject(page, projectLabel(project));
    await expect(destination(form)).toBeHidden();
  }
});

test('a GitHub repository gets no line while GitHub is not connected', async ({ page }) => {
  await mockProjects(page, 'not_connected');
  await signIn(page, (await fixture()).token);
  await page.getByRole('button', { name: 'New request' }).click();
  const form = draftForm(page);
  await chooseProject(page, 'shop');
  await expect(destination(form)).toBeHidden();
  await chooseProject(page, 'blog');
  await expect(destination(form)).toHaveText(downloadLine);
});

test('the request form on Tasks and schedules shows the same line', async ({ page }) => {
  await mockProjects(page);
  await signIn(page, (await fixture()).token);
  await page.locator('a[href="#operations"]').first().click();
  const form = page.getByRole('region', { name: 'Send a request' }).locator('form');
  await chooseOption(form.getByLabel('Project', { exact: true }), 'site');
  await expect(form.locator('.result-destination')).toHaveText(folderLine);
});

test('a submitter reads that a folder result waits for approval, and sees no line for other projects', async ({ page }) => {
  await mockProjects(page);
  await signIn(page, (await fixture()).submitterToken);
  await page.getByRole('button', { name: 'New request' }).click();
  const form = draftForm(page);
  for (const project of ['shop', 'blog']) {
    await chooseProject(page, projectLabel(project));
    await expect(destination(form)).toBeHidden();
  }
  await chooseProject(page, 'site');
  await expect(destination(form)).toHaveText('The result waits for your approval before anything in this project changes.');
});

test('screenshots of the form line for a GitHub and a projects-folder project', async ({ page }) => {
  test.skip(!shotDir, 'RESULT_PATH_SHOTS is not set');
  await mockProjects(page);
  await signIn(page, (await fixture()).token);
  await page.getByRole('button', { name: 'New request' }).click();
  const form = draftForm(page);
  await chooseProject(page, 'shop');
  await checkScreen(page, 'form-github', { dir: shotDir, dark: true, tap: false, scope: '.page-frame' });
  await cropScreen(page, form, 'form-github', { dir: shotDir, dark: true });
  await chooseProject(page, 'site');
  await checkScreen(page, 'form-folder', { dir: shotDir, dark: true, tap: false, scope: '.page-frame' });
  await cropScreen(page, form, 'form-folder', { dir: shotDir, dark: true });
});

const pageChanges = [{ path: 'notes.txt', added: 1, deleted: 0 }, { path: 'index.html', added: 2, deleted: 0 }, { path: 'about.html', added: 1, deleted: 1 }];

// openResult opens one finished request that came back as a zip, with the given changed files.
async function openResult(page: Page, changes: Record<string, unknown>[]) {
  const thread = { id: threadID, title: 'Update the opening hours', status: 'done', created_at: created, updated_at: created, mine: true };
  const job = { id: jobID, status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'blog', task: 'Update the opening hours' }, download: true, changes, verification: { checks: [{ name: 'website', outcome: 'passed' }] } };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await mockProjects(page);
  await signIn(page, (await fixture()).submitterToken);
  await page.locator(`[data-thread-id="${threadID}"]`).click();
  const changesSection = page.locator('.current-attempt');
  await expect(changesSection.getByRole('heading', { name: 'What changed', exact: true })).toBeVisible();
  return changesSection;
}

// actionNames lists the result's Preview buttons and the download link in page order, each with whether it is the primary action.
const actionNames = (section: Locator) => section.evaluate((root) => Array.from(root.querySelectorAll('.html-preview-row > button, a.download-link')).map((element) => `${element.textContent}${element.classList.contains('secondary') ? '' : ' (primary)'}`));

test('a website change offers the download first and keeps Preview by each file', async ({ page }) => {
  const section = await openResult(page, pageChanges);
  expect(await actionNames(section)).toEqual(['Download the changed files (.zip) (primary)', 'Preview', 'Preview']);
  const preview = section.locator('.changed-files > li').filter({ hasText: 'index.html' }).getByRole('button', { name: 'Preview', exact: true });
  const download = section.getByRole('link', { name: 'Download the changed files (.zip)', exact: true });
  const background = (target: Locator) => target.evaluate((element) => getComputedStyle(element).backgroundColor);
  expect(await background(preview)).not.toBe(await background(download));
  await expect(download).not.toHaveClass(/secondary/);
  if (shotDir) {
    await section.scrollIntoViewIfNeeded();
    await checkScreen(page, 'result-preview-first', { dir: shotDir, dark: true, tap: false, scope: '.page-frame' });
    await cropScreen(page, section, 'result-preview-first', { dir: shotDir, dark: true });
  }
});

test('a change with no web page keeps the download as the primary action', async ({ page }) => {
  const section = await openResult(page, [{ path: 'notes.txt', added: 1, deleted: 0 }]);
  expect(await actionNames(section)).toEqual(['Download the changed files (.zip) (primary)']);
  if (shotDir) {
    await checkScreen(page, 'result-download-only', { dir: shotDir, dark: true, tap: false, scope: '.page-frame' });
    await cropScreen(page, section, 'result-download-only', { dir: shotDir, dark: true });
  }
});
