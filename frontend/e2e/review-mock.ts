import { expect, test, type Page } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// One finished request with a two-file change, served from fixed answers. The sign-in is the real runtime.
export const requestID = 'safer-approve';
const at = '2026-12-21T10:00:00Z';
export const greetPreview = '@@ -10,4 +10,5 @@ func greet\n func greet() {\n-\tprint("hi")\n+\tprint("hello")\n+\tprint("again")\n }\n \n';
const changes = [
  { path: 'src/greet.go', added: 2, deleted: 1, preview: greetPreview },
  { path: 'README.md', added: 1, deleted: 0, preview: '@@ -0,0 +1 @@\n+Use `make run` to start.\n' },
];
type Fields = Record<string, unknown>;

export const result = (fields: Fields = {}): Fields => ({
  id: 'run-1', status: 'succeeded', created_at: at, updated_at: at, specification: { repository: 'site', task: 'Say hello' }, reply: 'Changed the greeting.', agent: 'Codex',
  changes, pull_request: { url: 'https://github.com/example/site/pull/3', number: 3, can_merge: true, review: { state: 'waiting' } },
  verification: { checks: [{ name: 'tests', outcome: 'passed' }] }, ...fields,
});

export const runningJob = (steps?: { code: string; at: string }[]) => ({
  id: 'run-1', status: 'running', created_at: at, updated_at: at, specification: { repository: 'site', task: 'Say hello' }, agent: 'Codex', steps,
});

export type ReviewMock = { thread: Fields; criteria?: Fields[]; assets?: Fields[]; jobs: Fields[]; readOnly: boolean; merges: number; bodies: string[]; refuseComment: boolean };

export async function openReview(page: Page, options: { entries?: Fields[]; jobs?: Fields[]; thread?: Fields; criteria?: Fields[]; assets?: Fields[]; goal?: Fields; readOnly?: boolean; operator?: boolean } = {}) {
  const mock: ReviewMock = {
    thread: { id: requestID, title: 'Say hello', status: 'done', created_at: at, updated_at: at, project: 'site', ...(options.readOnly ? { mine: false } : {}), ...options.thread },
    criteria: options.criteria, assets: options.assets, jobs: options.jobs ?? [result()], readOnly: !!options.readOnly, merges: 0, bodies: [], refuseComment: false,
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [mock.thread] } }));
  await page.route(`**/ui/api/v1/threads/${requestID}`, (route) => route.fulfill({ json: { thread: mock.thread, assets: mock.assets, ...(mock.criteria?.length ? { criteria: mock.criteria, criteria_summary: { total: mock.criteria.length, open: mock.criteria.filter(row => !row.checked).length } } : {}), jobs: mock.jobs, goal: options.goal, ...(mock.readOnly ? { read_only: true } : {}) } }));
  await page.route(`**/ui/api/v1/threads/${requestID}/entries**`, (route) => route.fulfill({ json: { entries: options.entries ?? [], has_more: false, next_cursor: '' } }));
  await page.route(`**/ui/api/v1/threads/${requestID}/comments`, (route) => {
    mock.bodies.push(route.request().postDataJSON().body);
    if (mock.refuseComment) return route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Factory is busy. Try again.' } } });
    mock.thread = { ...mock.thread, status: 'in_progress' };
    mock.jobs = [...mock.jobs, result({ id: 'run-' + (mock.jobs.length + 1), status: 'running', changes: undefined, pull_request: undefined, verification: undefined, reply: undefined })];
    return route.fulfill({ json: { entry: {}, started_job_id: 'run-2' } });
  });
  await page.route(`**/ui/api/v1/threads/${requestID}/merge`, (route) => {
    mock.merges++;
    mock.thread = { ...mock.thread, completed_at: at };
    return route.fulfill({ json: { thread: mock.thread, merged: true } });
  });
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(options.operator ? fixture.token : fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await showReview(page);
  return mock;
}

export async function showReview(page: Page) {
  await page.evaluate((hash) => { window.location.hash = hash; }, '#request/' + requestID);
  await expect(review(page).getByRole('heading', { level: 2 })).toBeVisible();
}

// oldContainers makes size containers hold their fixed children, as older Safari does and current Chrome no longer does.
export const oldContainers = (page: Page) => page.evaluate(() => {
  const found = [...document.querySelectorAll<HTMLElement>('*')].filter(node => getComputedStyle(node).containerName === 'ticket');
  for (const node of found) node.style.contain = 'layout';
  return found.length;
});

export const review = (page: Page) => page.locator('.thread-result');
export const diff = (page: Page, path = 'README.md') => review(page).getByRole('group', { name: 'Change to ' + path });

export async function savedNotes(page: Page, notes: { path: string; line: number; text: string; note: string; side?: 'old' | 'new' }[]) {
  await page.addInitScript(({ key, notes }) => {
    if (sessionStorage.getItem(key)) return;
    sessionStorage.setItem(key, JSON.stringify(notes.map((note) => ({ jobID: 'run-1', side: 'new', ...note }))));
  }, { key: 'factory.notes.v1:' + requestID, notes });
}

export async function addNote(page: Page, line: string, text: string, path?: string) {
  const name = new RegExp(`^(Add a|Edit the) note (to|on) ${line}$`);
  const button = diff(page, path).getByRole('button', { name });
  // On touch the whole line is the control.
  if (await page.evaluate(() => matchMedia('(hover: none)').matches)) await button.locator('..').tap();
  else await button.click();
  await page.getByLabel('Note on ' + line, { exact: true }).fill(text);
  await page.getByRole('button', { name: 'Done', exact: true }).click();
}
