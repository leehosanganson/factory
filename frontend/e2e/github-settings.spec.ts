import { visitSettings } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const openSettings = (page: Page) => visitSettings(page, 'code/github');
const githubPath = /\/ui\/api\/v1\/github(\/.*)?$/;
const secret = 'github_pat_TEST_ONLY_SECRET_0001';
// The exact link the card should produce; the page must match it, parameter by parameter.
const expectedTokenLink = 'https://github.com/settings/personal-access-tokens/new?name=Factory&description=Lets+Factory+read+issues+and+open+pull+requests+in+the+repositories+you+choose.&expires_in=90&contents=write&issues=write&pull_requests=write';
const screenshotDir = process.env.GITHUB_UI_SHOT_DIR;
const githubRegion = (page: Page) => page.getByRole('region', { name: 'GitHub connection', exact: true });
const aiRegion = (page: Page) => page.getByRole('region', { name: 'AI model settings', exact: true });

type Repository = { alias: string; repository: string; base_branch: string };
type Status = { available: boolean; connected: boolean; login?: string; token_last_four?: string; projects: Repository[] };
type Reply = { status: number; body: unknown };
type Sent = { method: string; path: string; body: string; csrf: string };

async function runtime(): Promise<Runtime> {
  const runtimeFile = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

const connected: Status = { available: true, connected: true, login: 'octo-user', token_last_four: '1234', projects: [{ alias: 'widgets', repository: 'octo/widgets', base_branch: 'main' }] };
const notConnected: Status = { available: true, connected: false, projects: [] };
const added: Repository = { alias: 'site', repository: 'octo/site', base_branch: 'main' };

// stubGitHub answers the operator's GitHub calls from a mutable script and records each request, including its CSRF header.
async function stubGitHub(page: Page, initial: Status | Reply) {
  const sent: Sent[] = [];
  let answer: Status | Reply = initial;
  const respond = (route: Route, value: Status | Reply) => {
    if ('status' in value && 'body' in value) return route.fulfill({ status: value.status, json: value.body });
    return route.fulfill({ json: value });
  };
  await page.route(githubPath, (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace('/ui/api/v1/github', '');
    sent.push({ method: request.method(), path, body: request.postData() || '', csrf: request.headers()['x-csrf-token'] ?? '' });
    return respond(route, answer);
  });
  return { sent, answer: (next: Status | Reply) => { answer = next; } };
}

// sessionCsrf reads the signed-in session's CSRF token, the value the page sends in X-CSRF-Token.
async function sessionCsrf(page: Page): Promise<string> {
  const response = await page.request.get(new URL('/ui/session', page.url()).href);
  const value = (await response.json()) as { csrf?: string };
  return value.csrf ?? '';
}

async function signInAsOperator(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await openSettings(page);
  await expect(githubRegion(page).getByRole('heading', { name: 'GitHub connection', exact: true })).toBeVisible();
  // The first status is read by now, so an answer a test sets next cannot reach that read.
  await expect(page.getByText('Loading GitHub settings...')).toHaveCount(0);
}

test('the operator sees the GitHub section on Settings', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'ai-model');
  await expect(aiRegion(page).getByRole('heading', { name: 'AI model settings', exact: true })).toBeVisible();
});

test('a submitter does not see the GitHub section', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await expect(page.locator('a[href="#settings"]')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'GitHub connection', exact: true })).toHaveCount(0);
});

test('not connected: numbered token steps, a password field hidden from autofill, and a cleared field after connecting', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, notConnected);
  await signInAsOperator(page, fixture);
  const csrf = await sessionCsrf(page);
  await expect(page.getByText('Connect GitHub so finished work opens a pull request — a proposed change someone can review and merge — in your repository.', { exact: true })).toBeVisible();
  await page.getByText('Set permissions by hand').click();
  await expect(page.getByRole('link', { name: "GitHub's token page" })).toHaveAttribute('href', 'https://github.com/settings/personal-access-tokens/new');
  const steps = page.locator('.github-settings ol li');
  await expect(steps).toHaveCount(3);
  await expect(steps.nth(0)).toContainText('GitHub opens in a new tab');
  await expect(steps.nth(1)).toContainText('Choose the repositories Factory may use.');
  await expect(steps.nth(2)).toContainText('Select "Generate token" and copy it right away');
  await expect(steps.nth(2)).toContainText('GitHub shows it only once');
  await expect(page.getByRole('button', { name: 'Connect GitHub', exact: true })).toBeDisabled();
  await expect(page.getByText('To do it by hand, open', { exact: false })).toContainText('Contents: Read and write, Issues: Read and write, and Pull requests: Read and write');
  // The main action is a link that opens GitHub's token form in a new tab, pre-filled with Factory's name, expiry and permissions.
  const tokenLink = page.getByRole('link', { name: 'Create a GitHub token', exact: true });
  await expect(tokenLink).toHaveAttribute('target', '_blank');
  await expect(tokenLink).toHaveAttribute('rel', 'noopener noreferrer');
  const href = await tokenLink.getAttribute('href');
  expect(href).toBe(expectedTokenLink);
  const params = new URL(href ?? '').searchParams;
  expect(params.get('name')).toBe('Factory');
  expect(params.get('description')).toContain('pull requests');
  expect(params.get('expires_in')).toBe('90');
  expect(params.get('contents')).toBe('write');
  expect(params.get('issues')).toBe('write');
  expect(params.get('pull_requests')).toBe('write');
  await expect(page.locator('body')).not.toContainText('fine-grained');
  const field = page.getByLabel('GitHub token', { exact: true });
  await expect(field).toHaveAttribute('type', 'password');
  await expect(field).toHaveAttribute('autocomplete', 'off');
  const connect = page.getByRole('button', { name: 'Connect GitHub', exact: true });
  await expect(connect).toBeDisabled();
  await expect(page.getByText('Factory stores the token encrypted and never shows it again.', { exact: false })).toBeVisible();
  github.answer(connected);
  await field.fill(secret);
  await expect(connect).toBeEnabled();
  await connect.click();
  await expect(page.getByText('Connected as octo-user. Factory uses the GitHub token ending in 1234.', { exact: true })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Connected to GitHub as octo-user' })).toBeVisible();
  const post = github.sent.find((item) => item.method === 'POST' && item.path === '/token');
  expect(post?.body).toContain(secret);
  expect(post?.csrf).not.toBe('');
  expect(post?.csrf).toBe(csrf);
  // The token was sent once and must not remain in the page.
  await expect(page.locator('body')).not.toContainText(secret);
  expect(await page.content()).not.toContain(secret);
});

test('a rejected token is explained under the token field, and the field is cleared', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, notConnected);
  await signInAsOperator(page, fixture);
  github.answer({ status: 400, body: { error: { code: 'invalid_request', message: 'GitHub did not accept this token. Create a new token and paste it again.' } } });
  const field = page.getByLabel('GitHub token', { exact: true });
  await field.fill(secret);
  await page.getByRole('button', { name: 'Connect GitHub', exact: true }).click();
  const alert = page.locator('[data-message="error"]').filter({ hasText: 'GitHub did not accept this token.' });
  await expect(alert).toBeVisible();
  // The message sits in the token form, beside the field it is about.
  await expect(page.locator('form.github-form').filter({ has: alert })).toHaveCount(1);
  await expect(field).toHaveValue('');
  await expect(page.locator('body')).not.toContainText(secret);
});

test('connected: repositories can be added, and removal and disconnect ask first', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, connected);
  await signInAsOperator(page, fixture);
  const csrf = await sessionCsrf(page);
  await expect(page.getByText('Connected as octo-user. Factory uses the GitHub token ending in 1234.', { exact: true })).toBeVisible();
  await expect(page.getByText('octo/widgets', { exact: true })).toBeVisible();
  await expect(page.getByText('Branch: main', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Add a repository')).toHaveAccessibleDescription(/owner\/repo/);
  const remove = page.getByRole('button', { name: 'Remove octo/widgets', exact: true });
  const disconnect = page.getByRole('button', { name: 'Disconnect', exact: true });
  // Plain buttons with at least a 44px tap height, and clear space below the back link.
  expect((await disconnect.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  await page.setViewportSize({ width: 390, height: 844 });
  expect((await remove.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  await page.setViewportSize({ width: 1280, height: 844 });
  await expect(aiRegion(page)).toHaveCount(0);
  const backBox = await page.getByRole('link', { name: 'Back to Code' }).boundingBox();
  const githubBox = await githubRegion(page).boundingBox();
  expect((githubBox?.y ?? 0) - ((backBox?.y ?? 0) + (backBox?.height ?? 0))).toBeGreaterThanOrEqual(16);

  // Disconnect asks first, and keeping the connection sends no request.
  await disconnect.click();
  await expect(page.getByText(/Queued requests for these projects will be cancelled/)).toBeVisible();
  await page.getByRole('button', { name: 'Keep it connected' }).click();
  expect(github.sent.filter((item) => item.method === 'DELETE')).toHaveLength(0);

  // Add a repository: the success message says where it appears and that the first request copies it.
  github.answer({ status: 201, body: added });
  await page.getByLabel('Add a repository', { exact: true }).fill('https://github.com/octo/site');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'octo/site was added. It now appears in the Project list when you ask for work.' })).toBeVisible();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'The first request copies the project, so it can take a little longer.' })).toBeVisible();
  const add = github.sent.find((item) => item.method === 'POST' && item.path === '/projects');
  expect(add?.body).toContain('https://github.com/octo/site');
  await expect(page.getByLabel('Add a repository', { exact: true })).toHaveValue('');

  // Remove asks first, and confirming removes the repository from the list.
  github.answer({ ...connected, projects: [added] });
  await remove.click();
  await expect(page.getByText('Remove octo/widgets? Queued requests for this project will be cancelled.')).toBeVisible();
  await page.getByRole('button', { name: 'Yes, remove octo/widgets' }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'octo/widgets was removed.' })).toBeVisible();
  await expect(page.getByText('octo/widgets', { exact: true })).toHaveCount(0);
  expect(github.sent.find((item) => item.method === 'DELETE' && item.path === '/projects/widgets')).toBeTruthy();

  // Every write carries the signed-in session's CSRF token.
  const writes = github.sent.filter((item) => item.method !== 'GET');
  expect(writes.length).toBeGreaterThanOrEqual(2);
  expect(csrf).not.toBe('');
  for (const write of writes) expect(write.csrf, `${write.method} ${write.path}`).toBe(csrf);
});

test('a rejected repository is explained under the add field, and the typed name is kept', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, connected);
  await signInAsOperator(page, fixture);
  github.answer({ status: 400, body: { error: { code: 'invalid_request', message: 'Enter the repository as owner/repo, such as octo-org/widgets.' } } });
  const field = page.getByLabel('Add a repository', { exact: true });
  await field.fill('not a repository');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  const alert = page.locator('[data-message="error"]').filter({ hasText: 'Enter the repository as owner/repo' });
  await expect(alert).toBeVisible();
  await expect(page.locator('form.github-form').filter({ has: alert })).toHaveCount(1);
  await expect(field).toHaveValue('not a repository');
});

test('a disconnect that succeeds returns to the connect form', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, connected);
  await signInAsOperator(page, fixture);
  github.answer(notConnected);
  await page.getByRole('button', { name: 'Disconnect', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, disconnect GitHub', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'GitHub is disconnected.' })).toBeVisible();
  await expect(page.getByLabel('GitHub token', { exact: true })).toBeVisible();
});

test('a failure while loading offers Try again, which loads the settings', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, { status: 500, body: {} });
  await signInAsOperator(page, fixture);
  const alert = page.locator('[data-message="error"]').filter({ hasText: 'Factory could not load your GitHub settings.' });
  await expect(alert).toBeVisible();
  await expect(githubRegion(page)).not.toContainText(/\b(404|500|503)\b/);
  await expect(page.getByLabel('GitHub token', { exact: true })).toHaveCount(0);
  await expect(githubRegion(page).getByRole('button', { name: 'Try again', exact: true })).toBeVisible();
  await elementShot(page, 'github-load-error');
  github.answer(connected);
  await githubRegion(page).getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(githubRegion(page).getByText('octo-user', { exact: true })).toBeVisible();
});

for (const [name, reply] of [
  ['404 from the proxy', { status: 404, body: {} }],
  ['503 from the Controller', { status: 503, body: { error: { code: 'github_unavailable', message: 'Connecting GitHub needs the Controller\'s setup directory and model key secret.' } } }],
  ['available false', { status: 200, body: { available: false, connected: false, projects: [] } }],
] as const) {
  test(`GitHub is explained as not available here (${name})`, { tag: '@core' }, async ({ page }) => {
    const fixture = await runtime();
    await stubGitHub(page, reply as Reply | Status);
    await stubOtherPaths(page, { link: 'shown', folder: 'shown' });
    await signInAsOperator(page, fixture);
    await expect(page.getByText('This copy of Factory was started without GitHub support.', { exact: false })).toBeVisible();
    await expect(page.getByText('Start Factory with the desktop launcher, or ask the person who set it up to turn on GitHub.', { exact: false })).toBeVisible();
    await expect(githubRegion(page).getByRole('button', { name: 'Paste a public link', exact: true })).toBeVisible();
    await expect(githubRegion(page).getByRole('button', { name: 'Use your projects folder', exact: true })).toBeVisible();
    await expect(page.getByLabel('GitHub token', { exact: true })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Connect GitHub', exact: true })).toHaveCount(0);
  });
}

test('the connection screen on the real fixture is explained, not a broken form', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await signInAsOperator(page, fixture);
  await expect(githubRegion(page).getByRole('heading', { name: 'GitHub connection', exact: true })).toBeVisible();
  await expect(page.getByText(/This copy of Factory was started without GitHub support|Connect GitHub so finished work/).first()).toBeVisible();
});

const linkPath = /\/ui\/api\/v1\/git\/projects$/;
const folderPath = /\/ui\/api\/v1\/folder\/projects$/;
const unconfigured = { status: 503, body: { error: { code: 'github_unavailable', message: 'Connecting GitHub needs the Controller\'s setup directory and model key secret.' } } } as const;

// stubOtherPaths answers the public-link and projects-folder reads. A card is on the page only when its read answers ok
// (and the link card reports available), so these modes match what the real cards do.
async function stubOtherPaths(page: Page, cards: { link: 'shown' | 'unavailable' | 'hidden'; folder: 'shown' | 'hidden' }) {
  await page.route(linkPath, (route) => {
    if (cards.link === 'shown') return route.fulfill({ json: { available: true, projects: [] } });
    if (cards.link === 'unavailable') return route.fulfill({ json: { available: false, projects: [] } });
    return route.fulfill({ status: 404, json: {} });
  });
  await page.route(folderPath, (route) => {
    if (cards.folder === 'shown') return route.fulfill({ json: { path: '/projects', available: true, projects: [], truncated: false, refresh_pending: false } });
    return route.fulfill({ status: 503, json: {} });
  });
}

const tokenLinkHref = /^https:\/\/github\.com\/settings\/personal-access-tokens\/new\?/;
const shotCards = process.env.GITHUB_UI_SHOT_DIR;

// elementShot saves the GitHub card at desktop and phone width for the next-step states.
async function elementShot(page: Page, name: string) {
  if (!shotCards) return;
  await mkdir(shotCards, { recursive: true });
  for (const [label, viewport] of [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
    await page.setViewportSize(viewport);
    await githubRegion(page).screenshot({ path: join(shotCards, `${name}-${label}.png`) });
  }
  await page.setViewportSize({ width: 1280, height: 900 });
}

test('a token GitHub rejects offers a new token link that opens in a new tab', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, notConnected);
  await signInAsOperator(page, fixture);
  github.answer({ status: 422, body: { error: { code: 'github_token_rejected', message: 'GitHub did not accept that token.' } } });
  await page.getByLabel('GitHub token', { exact: true }).fill(secret);
  await page.getByRole('button', { name: 'Connect GitHub', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'GitHub did not accept that token.' })).toBeVisible();
  const link = githubRegion(page).getByRole('link', { name: 'Create a new GitHub token', exact: true });
  await expect(link).toHaveAttribute('href', tokenLinkHref);
  await expect(link).toHaveAttribute('target', '_blank');
  await expect(link).toHaveAttribute('rel', 'noopener noreferrer');
  // A rejected token shows one primary new-token link; the first-time steps and the grey link are hidden.
  await expect(githubRegion(page).getByRole('link', { name: 'Create a GitHub token', exact: true })).toHaveCount(0);
  await expect(githubRegion(page).locator('ol li')).toHaveCount(0);
  await expect(page.getByText('Factory stores the token encrypted and never shows it again.', { exact: true })).toBeVisible();
  await elementShot(page, 'github-token-rejected-new-token-link');
});

test('a repository the token cannot change offers a new token link and says how to use it', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, connected);
  await signInAsOperator(page, fixture);
  github.answer({ status: 422, body: { error: { code: 'github_repository_not_writable', message: 'This token can read the repository but not change it. Give it Contents and Pull requests: Read and write.' } } });
  await page.getByLabel('Add a repository', { exact: true }).fill('octo/site');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: "This token can't change this repository." })).toBeVisible();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'then disconnect GitHub above and paste it' })).toBeVisible();
  const link = githubRegion(page).getByRole('link', { name: 'Create a new GitHub token', exact: true });
  await expect(link).toHaveAttribute('href', tokenLinkHref);
  await expect(link).toHaveAttribute('target', '_blank');
  // Add stays on the page but is secondary while the permission error shows.
  await expect(page.getByRole('button', { name: 'Add', exact: true })).toHaveClass(/secondary/);
  await elementShot(page, 'github-repository-not-writable-new-token-link');
});

test('a rejected token found while adding a repository gets the same next step as a rejected token', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, connected);
  await signInAsOperator(page, fixture);
  github.answer({ status: 422, body: { error: { code: 'github_token_rejected', message: 'GitHub did not accept that token.' } } });
  await page.getByLabel('Add a repository', { exact: true }).fill('octo/site');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: 'GitHub no longer accepts the saved token. Disconnect GitHub, then connect it with a new token.' })).toBeVisible();
  const link = githubRegion(page).getByRole('link', { name: 'Create a new GitHub token', exact: true });
  await expect(link).toHaveAttribute('href', tokenLinkHref);
  await expect(link).toHaveAttribute('target', '_blank');
});

test('a repository the token cannot find says to check the name, then offers a new token', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, connected);
  await signInAsOperator(page, fixture);
  github.answer({ status: 409, body: { error: { code: 'github_repository_not_found', message: 'GitHub cannot find this repository, or this token cannot see it.' } } });
  await page.getByLabel('Add a repository', { exact: true }).fill('octo/site');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(page.locator('[data-message="error"]').filter({ hasText: "Factory can't find that repository. Check the name (owner/name)." })).toBeVisible();
  await expect(githubRegion(page).getByRole('link', { name: 'Create a new GitHub token', exact: true })).toHaveAttribute('href', tokenLinkHref);
});

test('a Factory that is starting is not called unconfigured, and Try again loads GitHub', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const github = await stubGitHub(page, { status: 503, body: { error: { code: 'not_ready', message: 'The server is not accepting requests.' } } });
  await signInAsOperator(page, fixture);
  await expect(githubRegion(page).locator('[data-message="note"]').filter({ hasText: 'Factory is starting or busy' })).toBeVisible();
  await expect(githubRegion(page)).not.toContainText('cannot be connected');
  await expect(githubRegion(page)).not.toContainText('started without GitHub support');
  await elementShot(page, 'github-starting');
  github.answer(connected);
  await githubRegion(page).getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(githubRegion(page).getByText('octo-user', { exact: true })).toBeVisible();
  await expect(githubRegion(page).locator('[data-message="note"]').filter({ hasText: 'Factory is starting or busy' })).toHaveCount(0);
});

test('the other project paths are offered, and each button brings its card into view', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await stubGitHub(page, unconfigured as Reply);
  await stubOtherPaths(page, { link: 'shown', folder: 'shown' });
  await signInAsOperator(page, fixture);
  await githubRegion(page).getByRole('button', { name: 'Paste a public link', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Add a project from a link', exact: true })).toBeInViewport();
  await page.goBack();
  await githubRegion(page).getByRole('button', { name: 'Use your projects folder', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Your projects folder', exact: true })).toBeInViewport();
});

for (const [name, cards, shownButtons] of [
  ['public link card hidden', { link: 'hidden', folder: 'shown' }, ['Use your projects folder']],
  ['public link not available', { link: 'unavailable', folder: 'shown' }, ['Use your projects folder']],
  ['projects folder card hidden', { link: 'shown', folder: 'hidden' }, ['Paste a public link']],
  ['both cards hidden', { link: 'hidden', folder: 'hidden' }, []],
] as const) {
  test(`a button is absent when its card is not on the page (${name})`, { tag: '@core' }, async ({ page }) => {
    const fixture = await runtime();
    await stubGitHub(page, unconfigured as Reply);
    await stubOtherPaths(page, cards);
    await signInAsOperator(page, fixture);
    await expect(githubRegion(page).getByRole('button', { name: 'Paste a public link', exact: true })).toHaveCount((shownButtons as readonly string[]).includes('Paste a public link') ? 1 : 0);
    await expect(githubRegion(page).getByRole('button', { name: 'Use your projects folder', exact: true })).toHaveCount((shownButtons as readonly string[]).includes('Use your projects folder') ? 1 : 0);
    for (const label of shownButtons) await expect(githubRegion(page).getByRole('button', { name: label, exact: true })).toBeVisible();
  });
}

test('a repository added on Settings appears in the Project picker without a reload', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  // The session's repository list is what the server reports; it changes when a repository is added.
  let repositories: string[] = [];
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, repositories } });
  });
  const github = await stubGitHub(page, { ...connected, projects: [] });
  await signInAsOperator(page, fixture);
  github.answer({ status: 201, body: added });
  repositories = [added.alias];
  await page.getByLabel('Add a repository', { exact: true }).fill('octo/site');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'octo/site was added.' })).toBeVisible();
  // Going to Tasks and schedules, where the Project picker is, shows the alias with no reload in between.
  await page.locator('a[href="#operations"]').first().click();
  await expect(page.locator('.select-picker:has(#repository) select option[value="site"]')).toHaveCount(1);
});

// Screenshots are written only when GITHUB_UI_SHOT_DIR is set, so CI never writes them.
test('screenshots of the GitHub states for review', async ({ page }) => {
  test.skip(!screenshotDir, 'GITHUB_UI_SHOT_DIR is not set');
  const fixture = await runtime();
  await mkdir(screenshotDir as string, { recursive: true });
  // The fixture does not proxy the AI model settings read, so the screenshots stub it to show the page as an operator sees it.
  await page.route('**/ui/api/v1/harness', (route) => route.fulfill({ json: { settings: { revision: 0, validation: 0, provider: '', model: '', status: '', confirmed: false }, worker_online: false, execution_ready: false, worker_models: [] } }));
  const github = await stubGitHub(page, notConnected);
  await page.route(intakePath, (route) => route.fulfill({ json: { sources: [{ alias: 'widgets', repository: 'octo/widgets', label: 'factory', enabled: true, last_checked_at: new Date(Date.now() - 2 * 60_000).toISOString(), last_error: 'issues_forbidden' }] } }));
  const shot = (label: string, name: string) => page.screenshot({ path: join(screenshotDir as string, `${label}-${name}.png`), fullPage: true });
  const viewports = [['desktop', { width: 1280, height: 900 }], ['phone', { width: 390, height: 844 }]] as const;
  for (const [label, viewport] of viewports) {
    await page.setViewportSize(viewport);
    await signInAsOperator(page, fixture);
    await visitSettings(page, 'issues');
    await intakeRegion(page).scrollIntoViewIfNeeded();
    await shot(label, 'issue-intake');
    await openSettings(page);

    await page.getByLabel('GitHub token', { exact: true }).fill('github_pat_example');
    await githubRegion(page).scrollIntoViewIfNeeded();
    await shot(label, 'not-connected');

    github.answer({ status: 400, body: { error: { code: 'invalid_request', message: 'GitHub did not accept this token. Create a new token and paste it again.' } } });
    await page.getByRole('button', { name: 'Connect GitHub', exact: true }).click();
    await expect(page.locator('[data-message="error"]').filter({ hasText: 'GitHub did not accept this token.' })).toBeVisible();
    await shot(label, 'not-connected-token-error');

    github.answer(connected);
    await reopen(page);
    await openSettings(page);
    await expect(page.getByText('Connected as octo-user. Factory uses the GitHub token ending in 1234.', { exact: true })).toBeVisible();
    await shot(label, 'connected');

    github.answer({ status: 400, body: { error: { code: 'invalid_request', message: 'Enter the repository as owner/repo, such as octo-org/widgets.' } } });
    await page.getByLabel('Add a repository', { exact: true }).fill('not a repository');
    await page.getByRole('button', { name: 'Add', exact: true }).click();
    await expect(page.locator('[data-message="error"]').filter({ hasText: 'Enter the repository as owner/repo' })).toBeVisible();
    await shot(label, 'connected-repository-error');

    github.answer({ status: 500, body: {} });
    await reopen(page);
    await openSettings(page);
    await expect(page.locator('[data-message="error"]').filter({ hasText: 'Factory could not load your GitHub settings.' })).toBeVisible();
    await shot(label, 'error');
    github.answer(notConnected);
  }
});

const intakePath = /\/ui\/api\/v1\/intake(\/.*)?$/;
const intakeRegion = (page: Page) => page.getByRole('region', { name: 'Start work from GitHub issues', exact: true });

test('issue intake shows the label, the toggle, the status line, and the permission explanation', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  const checked = new Date(Date.now() - 2 * 60_000).toISOString();
  await page.route(githubPath, (route) => route.fulfill({ json: connected }));
  await page.route(intakePath, (route) => route.fulfill({ json: { sources: [{ alias: 'widgets', repository: 'octo/widgets', label: 'factory', enabled: true, last_checked_at: checked, last_error: 'issues_forbidden' }] } }));
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'issues');
  const region = intakeRegion(page);
  await expect(region.getByRole('heading', { name: 'Start work from GitHub issues', exact: true })).toBeVisible();
  await expect(region.getByRole('switch', { name: 'Start work from issues in octo/widgets' })).toBeChecked();
  await region.getByRole('button', { name: 'factory', exact: true }).click();
  await expect(region.getByLabel('Label to watch')).toHaveValue('factory');
  await expect(region.getByText('Last checked 2 minutes ago.')).toHaveCount(0);
  await expect(region.locator('[data-message="error"]').filter({ hasText: 'GitHub needs a new token (the key Factory uses to reach GitHub). Create one, then disconnect and paste it.' })).toBeVisible();
  await expect(region.getByRole('link')).toHaveCount(0);
  await expect(region.getByText('Factory removes the label without closing or commenting on the issue.', { exact: false })).toBeVisible();
  await expect(region.getByText("GitHub links the pull request to the issue.", { exact: false })).toBeVisible();
});

test('issue intake explains a label already owned by another process, and leaves the toggle off', { tag: '@core' }, async ({ page }) => {
  const fixture = await runtime();
  await page.route(githubPath, (route) => route.fulfill({ json: connected }));
  await page.route(intakePath, (route, request) => {
    if (request.method() === 'PUT') return route.fulfill({ status: 409, json: { error: { code: 'intake_owner_conflict', message: 'Another Factory process already watches this label. Ask your administrator.' } } });
    return route.fulfill({ json: { sources: [{ alias: 'widgets', repository: 'octo/widgets', label: 'factory', enabled: false, last_error: '' }] } });
  });
  await signInAsOperator(page, fixture);
  await visitSettings(page, 'issues');
  const region = intakeRegion(page);
  const toggle = region.getByRole('switch', { name: 'Start work from issues in octo/widgets' });
  await toggle.click();
  await expect(region.locator('[data-message="error"]').filter({ hasText: 'Another Factory process already watches this label. Ask your administrator.' })).toBeVisible();
  await expect(toggle).not.toBeChecked();
});
