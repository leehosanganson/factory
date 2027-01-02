import { nativeField } from './controls.js';
import { visitPage } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Templates are checked against a small in-memory store served by mocked template calls.
// The session, sign-in and the real submitter token come from the running dashboard fixture.
const agents = [
  { name: 'claude', label: 'Claude Code', ready: false },
  { name: 'codex', label: 'Codex', ready: true },
];
const created = '2026-12-09T10:00:00Z';

type Template = { id: string; project: string; name: string; task: string; agent: string; can_edit: boolean; created_by: string; created_at: string; updated_at: string };
type Write = { method: string; body: Record<string, unknown> | null };

const hours: Template = { id: 'tpl-hours', project: 'fixture', name: 'Update opening hours', task: 'Update the opening hours on the contact page.', agent: 'codex', can_edit: true, created_by: 'Submitter', created_at: created, updated_at: created };
const holidays: Template = { id: 'tpl-holidays', project: 'fixture', name: 'Add holiday notice', task: 'Add a holiday notice to the home page.', agent: '', can_edit: false, created_by: 'Someone else', created_at: created, updated_at: created };

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

// E2E_TOUR set to a folder saves a screenshot of each state for review.
// shot saves the visible viewport at its native width, scrolled so the named element is on screen.
async function shot(page: Page, name: string, element?: Locator) {
  const folder = process.env.E2E_TOUR;
  if (!folder) return;
  if (element) await element.scrollIntoViewIfNeeded();
  await page.screenshot({ path: `${folder}/${name}.png` });
}

async function mockTemplates(page: Page, initial: Template[]): Promise<Write[]> {
  const writes: Write[] = [];
  let templates = [...initial];
  await page.route('**/ui/api/v1/templates**', async (route: Route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (request.method() === 'GET') {
      const project = url.searchParams.get('project');
      return route.fulfill({ json: { templates: templates.filter((item) => !project || item.project === project) } });
    }
    const body = request.postData() ? JSON.parse(request.postData() || '{}') as Record<string, unknown> : null;
    writes.push({ method: request.method(), body });
    if (request.method() === 'POST') {
      const saved: Template = { id: 'tpl-new', project: String(body?.project), name: String(body?.name), task: String(body?.task), agent: String(body?.agent ?? ''), can_edit: true, created_by: 'Submitter', created_at: created, updated_at: created };
      templates = [...templates, saved];
      return route.fulfill({ status: 201, json: { template: saved } });
    }
    const id = decodeURIComponent(url.pathname.split('/').pop() ?? '');
    if (request.method() === 'PUT') {
      templates = templates.map((item) => (item.id === id ? { ...item, name: String(body?.name), task: String(body?.task), agent: String(body?.agent ?? '') } : item));
      return route.fulfill({ json: { template: templates.find((item) => item.id === id) } });
    }
    templates = templates.filter((item) => item.id !== id);
    return route.fulfill({ status: 204 });
  });
  return writes;
}

async function mockJobs(page: Page): Promise<{ body: Record<string, unknown> | null }> {
  const submitted: { body: Record<string, unknown> | null } = { body: null };
  await page.route('**/ui/api/v1/jobs**', (route: Route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: { jobs: [], has_more: false } });
    submitted.body = JSON.parse(route.request().postData() || '{}');
    return route.fulfill({ status: 202, json: { job: { id: 'template-job', status: 'queued', created_at: created, updated_at: created }, replayed: false } });
  });
  return submitted;
}

// openTasks signs in as the operator, the only role that has the Schedules page.
async function openTasks(page: Page) {
  const runtime = await fixture();
  await mockSessionAgents(page);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Schedules');
  await expect(page.getByRole('heading', { name: 'Templates' })).toBeVisible();
}

// openWorkbench signs in as a submitter, who sees saved requests on the Requests page.
async function openWorkbench(page: Page) {
  const runtime = await fixture();
  await mockSessionAgents(page);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
}

// Sign-in answers from /ui/login and later reads from /ui/session, so both carry the two agents.
// Mocking only /ui/session left the Agent field waiting for a later session read.
async function mockSessionAgents(page: Page) {
  for (const path of ['**/ui/session', '**/ui/login']) {
    await page.route(path, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({ response, json: { ...body, agents } });
    });
  }
}

test('the composer fills the task from the saved request listbox', async ({ page }) => {
  await mockTemplates(page, [hours]);
  await openWorkbench(page);
  await page.getByRole('button', { name: 'New ticket' }).click();
  await page.getByLabel('Project', { exact: true }).click();
  await page.getByRole('option', { name: 'fixture' }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  const templates = page.getByLabel('Templates');
  await templates.press('Tab');
  await expect(page.getByRole('button', { name: 'Save draft' })).toBeFocused();
  await templates.click();
  await page.getByRole('option', { name: hours.name }).click();
  await expect(page.getByLabel('Ticket title', { exact: true })).toHaveValue(hours.task);
  await expect(page.locator('#draft-assignee')).toHaveAccessibleName('Assignee: Codex');
  await expect(page.locator('#assign-request')).toHaveAccessibleDescription(/Codex/);
});

test('Use opens New ticket filled in from a saved request, and the text stays editable', async ({ page }) => {
  const writes = await mockTemplates(page, [hours]);
  await openTasks(page);
  const saved = page.getByRole('region', { name: 'Templates' });
  await saved.getByRole('button', { name: hours.name, exact: true }).click();
  await expect(saved.getByText(hours.task)).toBeVisible();
  await saved.getByRole('button', { name: `Use ${hours.name}`, exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  const task = dialog.getByLabel('Ticket title', { exact: true });
  await expect(task).toHaveValue(hours.task);
  await expect(dialog.getByRole('button', { name: /^Assignee:/ })).toHaveAccessibleName('Assignee: Codex');
  await task.fill('Update the opening hours on the contact page and the footer.');
  const sent = page.waitForRequest((request) => request.method() === 'POST' && request.url().endsWith('/v1/threads'));
  await dialog.getByRole('button', { name: 'Start now', exact: true }).click();
  expect((await sent).postDataJSON()).toEqual({ repository: 'fixture', task: 'Update the opening hours on the contact page and the footer.', agent: 'codex' });
  expect(writes).toHaveLength(0);
});

test('Use asks before it replaces an unsent request', async ({ page }) => {
  await mockTemplates(page, [hours]);
  await openTasks(page);
  await visitPage(page, 'Board');
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  await dialog.getByLabel('Ticket title', { exact: true }).fill('My own words.');
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await visitPage(page, 'Schedules');
  const use = page.getByRole('button', { name: `Use ${hours.name}`, exact: true });
  await use.click();
  const confirm = page.getByRole('dialog', { name: 'Replace your unsent ticket?', exact: true });
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(dialog).toBeHidden();
  await use.click();
  await confirm.getByRole('button', { name: 'Replace', exact: true }).click();
  await expect(dialog.getByLabel('Ticket title', { exact: true })).toHaveValue(hours.task);
});

test('Use asks before it replaces tasks without a title', async ({ page }) => {
  await mockTemplates(page, [hours]);
  await openTasks(page);
  await visitPage(page, 'Board');
  const open = page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request'));
  await open.click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  await dialog.getByRole('button', { name: 'Add a task' }).click();
  const field = dialog.getByPlaceholder('Task', { exact: true });
  await field.fill('My own task');
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await visitPage(page, 'Schedules');
  const use = page.getByRole('button', { name: `Use ${hours.name}`, exact: true });
  await use.click();
  const confirm = page.getByRole('dialog', { name: 'Replace your unsent ticket?', exact: true });
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await visitPage(page, 'Board');
  await open.click();
  await expect(field).toHaveValue('My own task');
  await page.keyboard.press('Escape');
  await visitPage(page, 'Schedules');
  await use.click();
  await confirm.getByRole('button', { name: 'Replace', exact: true }).click();
  await expect(dialog.getByLabel('Ticket title', { exact: true })).toHaveValue(hours.task);
  await expect(field).toHaveCount(0);
});

test('a saved request chosen just before leaving does not fill in a later New ticket', async ({ page }) => {
  await mockTemplates(page, [hours]);
  await openTasks(page);
  // Use, then another page in the same moment: the board is never shown, so nothing takes the saved request.
  await page.getByRole('button', { name: `Use ${hours.name}`, exact: true }).evaluate((button: HTMLButtonElement) => {
    button.click();
    window.location.hash = '#goals';
  });
  await expect(page.getByRole('heading', { level: 1, name: 'Goals', exact: true })).toBeVisible();
  await page.locator('#new-request').click();
  const dialog = page.getByRole('dialog', { name: 'New ticket' });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel('Ticket title', { exact: true })).toHaveValue('');
});

test('Repeat on a schedule asks before it replaces an unsent schedule', async ({ page }) => {
  await mockTemplates(page, [hours]);
  await openTasks(page);
  await page.getByRole('button', { name: 'New schedule', exact: true }).click();
  const sheet = page.getByRole('dialog', { name: 'New schedule', exact: true });
  await page.locator('#schedule-task').fill('My own words.');
  await page.keyboard.press('Escape');
  await expect(sheet).toBeHidden();
  const repeat = async () => {
    await page.locator(`[data-template-id="${hours.id}"]`).getByRole('button', { name: `More for ${hours.name}`, exact: true }).click();
    await page.getByRole('button', { name: 'Repeat on a schedule', exact: true }).click();
  };
  const confirm = page.getByRole('dialog', { name: 'Replace your unsent schedule?', exact: true });
  await repeat();
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(sheet).toBeHidden();
  await expect(page.locator('#schedule-task')).toHaveValue('My own words.');
  await repeat();
  await confirm.getByRole('button', { name: 'Replace', exact: true }).click();
  await expect(sheet).toBeVisible();
  await expect(page.locator('#schedule-task')).toHaveValue(hours.task);
  // The same request again asks nothing.
  await page.keyboard.press('Escape');
  await repeat();
  await expect(sheet).toBeVisible();
  await expect(confirm).toHaveCount(0);
});

test('a server without saved requests shows no empty heading', async ({ page }) => {
  await page.route('**/ui/api/v1/templates**', (route) => route.fulfill({ status: 404, json: { error: { message: 'Not found.' } } }));
  const runtime = await fixture();
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  const read = page.waitForResponse('**/ui/api/v1/templates**');
  await visitPage(page, 'Schedules');
  await read;
  await expect(page.getByRole('heading', { name: 'Schedules', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Templates' })).toHaveCount(0);
});

test('a saved request is repeated, edited and deleted from its row on a phone', async ({ page }) => {
  const writes = await mockTemplates(page, [hours]);
  await page.setViewportSize({ width: 390, height: 844 });
  await openTasks(page);
  const row = page.locator(`[data-template-id="${hours.id}"]`);
  const more = row.getByRole('button', { name: `More for ${hours.name}`, exact: true });
  expect((await more.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  await more.click();
  await page.getByRole('button', { name: 'Repeat on a schedule', exact: true }).click();
  const schedule = page.getByRole('dialog', { name: 'New schedule', exact: true });
  await expect(page.locator('#schedule-task')).toHaveValue(hours.task);
  await expect(nativeField(page.locator('#schedule-repository'))).toHaveValue('fixture');
  await expect(page.locator('#schedule-repeat').getByRole('radio', { name: 'Days', exact: true })).toBeFocused();
  await shot(page, 'saved-request-repeat-390');
  await page.keyboard.press('Escape');
  await expect(schedule).toBeHidden();

  await more.click();
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  const edit = page.getByRole('dialog', { name: 'Edit template', exact: true });
  await edit.getByLabel('Name', { exact: true }).fill('Opening hours');
  await edit.getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect(edit).toHaveCount(0);
  await expect(row.getByRole('heading')).toHaveText('Opening hours');

  await row.getByRole('button', { name: 'More for Opening hours', exact: true }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  await page.getByRole('dialog', { name: 'Delete “Opening hours”?', exact: true }).getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(row).toHaveCount(0);
  await expect(page.getByText('No templates yet.', { exact: true })).toBeVisible();
  expect(writes.map((write) => write.method)).toEqual(['PUT', 'DELETE']);
});

test('a delete answered after sign-out says nothing to the next person', async ({ page }) => {
  await mockTemplates(page, [hours]);
  let answer = () => {};
  let answered = false;
  const held = new Promise<void>((resolve) => { answer = resolve; });
  await page.route('**/ui/api/v1/templates/**', async (route: Route) => {
    if (route.request().method() !== 'DELETE') return route.fallback();
    await held;
    await route.fulfill({ status: 204 });
    answered = true;
  });
  await openTasks(page);
  await page.getByRole('button', { name: `More for ${hours.name}`, exact: true }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  const sent = page.waitForRequest((request) => request.method() === 'DELETE');
  await page.getByRole('dialog').getByRole('button', { name: 'Delete', exact: true }).click();
  await sent;
  await page.getByRole('button', { name: 'Account' }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await page.getByLabel('Access token').fill((await fixture()).token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('button', { name: 'Account' })).toBeVisible();
  answer();
  await expect.poll(() => answered).toBe(true);
  await page.waitForTimeout(500);
  await expect(page.getByText(`Deleted “${hours.name}”.`)).toHaveCount(0);
});

for (const [role, place] of [['submitter', 'the Board'], ['operator', 'Schedules']] as const) test(`saving a finished request asks for a name, keeps its task and tells the ${role} where it is`, async ({ page }) => {
  const runtime = await fixture();
  const threadID = 'template-source-thread';
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const job = { id: 'template-source-job', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: 'Tidy the notes.' }, reply: 'Tidied.' };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  const writes = await mockTemplates(page, []);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(role === 'operator' ? runtime.token : runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your tickets' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Ticket review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  const more = page.locator('.peek-actions').getByRole('button', { name: 'More actions', exact: true });
  await more.click();
  await page.getByRole('button', { name: 'Save for reuse', exact: true }).click();
  await expect(page.getByLabel('Template name', { exact: true })).toBeFocused();
  await page.getByLabel('Template name', { exact: true }).fill('Tidy notes');
  await shot(page, 'saved-request-save-form-390', page.getByRole('form', { name: 'Save for reuse' }));
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: `Saved as “Tidy notes”. Find it on ${place}.` })).toBeVisible();
  await expect(more).toBeFocused();
  expect(writes).toEqual([{ method: 'POST', body: { project: 'fixture', name: 'Tidy notes', task: 'Tidy the notes.', agent: '' } }]);
});

test('saved requests can be renamed, edited and deleted only by their creator', async ({ page }) => {
  const writes = await mockTemplates(page, [hours, holidays]);
  await mockJobs(page);
  await openWorkbench(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator('.request-templates-panel').getByText('Templates', { exact: true }).click();
  await shot(page, 'saved-requests-panel-390', page.locator('.request-templates-panel'));
  const row = page.locator(`[data-template-id="${hours.id}"]`);
  await expect(page.locator(`[data-template-id="${holidays.id}"]`).getByText('Saved by someone else. Ask them or an admin to change it.')).toBeVisible();
  await expect(page.locator(`[data-template-id="${holidays.id}"]`).getByRole('button', { name: 'Delete' })).toHaveCount(0);
  await row.getByRole('button', { name: 'Rename', exact: true }).click();
  await shot(page, 'saved-request-rename-390', row.locator('form'));
  await row.getByLabel('Name', { exact: true }).fill('Opening hours');
  await row.getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved “Opening hours”.' })).toBeVisible();
  await expect(row.locator('.template-name')).toHaveText('Opening hours');
  await row.getByRole('button', { name: 'Edit', exact: true }).click();
  await row.getByLabel('Ticket', { exact: true }).fill('Update the opening hours on the contact and footer pages.');
  await row.getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect(row.locator('.template-task')).toHaveText('Update the opening hours on the contact and footer pages.');
  await row.getByRole('button', { name: 'Delete', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Delete “Opening hours”?', exact: true });
  await expect(confirm.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused();
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(confirm).toHaveCount(0);
  await expect(row.getByRole('button', { name: 'Delete', exact: true })).toBeFocused();
  await row.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(confirm).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(confirm).toHaveCount(0);
  await expect(row.getByRole('button', { name: 'Delete', exact: true })).toBeFocused();
  // Neither Cancel nor Escape deleted it.
  await expect(row).toHaveCount(1);
  expect(writes.map((write) => write.method)).toEqual(['PUT', 'PUT']);
  await row.getByRole('button', { name: 'Delete', exact: true }).click();
  await confirm.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Deleted “Opening hours”.' })).toBeVisible();
  await expect(row).toHaveCount(0);
  expect(writes.map((write) => write.method)).toEqual(['PUT', 'PUT', 'DELETE']);
  expect(writes[0].body).toMatchObject({ project: 'fixture', name: 'Opening hours', task: hours.task, agent: 'codex' });
});

test('a failed saved requests load says so, and Try again loads them', async ({ page }) => {
  await mockTemplates(page, []);
  await mockJobs(page);
  let failing = true;
  await page.route('**/ui/api/v1/templates**', (route) => (failing && route.request().method() === 'GET'
    ? route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'Failed.' } } })
    : route.fallback()));
  await openWorkbench(page);
  await page.setViewportSize({ width: 390, height: 844 });
  const panel = page.locator('.request-templates-panel');
  await expect(panel.filter({ hasText: 'Factory could not load templates.' })).toBeVisible();
  await expect(panel.locator('summary')).toHaveCount(0);
  await expect(panel.getByText('Not loaded', { exact: true })).toHaveCount(0);
  failing = false;
  await panel.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(panel).toHaveCount(0);
});

test('an empty saved requests panel has no heading', async ({ page }) => {
  await mockTemplates(page, []);
  await mockJobs(page);
  await openWorkbench(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByText('Templates', { exact: true })).toHaveCount(0);
});
