import { chooseOption, nativeField } from './controls.js';
import { visitPage } from './navigation.js';
import { expect, test, reopen } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Saved requests are checked against a small in-memory store served by mocked template calls.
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

// openTasks signs in as the operator, the only role that has the Tasks and schedules page.
async function openTasks(page: Page) {
  const runtime = await fixture();
  await mockSessionAgents(page);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Tasks and schedules');
  await expect(page.getByRole('heading', { name: 'Send a request' })).toBeVisible();
}

// openWorkbench signs in as a submitter, who sees saved requests on the Requests page.
async function openWorkbench(page: Page) {
  const runtime = await fixture();
  await mockSessionAgents(page);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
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
  await page.getByRole('button', { name: 'New request' }).click();
  await page.getByLabel('Project', { exact: true }).click();
  await page.getByRole('option', { name: 'fixture' }).click();
  await page.getByLabel('Start from a saved request').click();
  await page.getByRole('option', { name: hours.name }).click();
  await expect(page.getByLabel('Task', { exact: true })).toHaveValue(hours.task);
});

test('starting from a saved request fills the task and agent, and both stay editable', async ({ page }) => {
  const writes = await mockTemplates(page, [hours]);
  const submitted = await mockJobs(page);
  await page.setViewportSize({ width: 1280, height: 800 });
  await openTasks(page);
  const picker = page.getByLabel('Start from a saved request', { exact: true });
  await chooseOption(page.getByLabel('Project', { exact: true }).first(), 'fixture');
  await expect(picker).toBeVisible();
  await expect(page.getByLabel('Assign to', { exact: true }).first()).toBeVisible();
  await shot(page, 'saved-request-picker-1280', picker.locator('xpath=ancestor::form[1]'));
  await chooseOption(picker, 'tpl-hours');
  const task = page.getByLabel('Task', { exact: true }).first();
  await expect(task).toHaveValue('Update the opening hours on the contact page.');
  await expect(nativeField(page.getByLabel('Assign to', { exact: true }).first())).toHaveValue('codex');
  await task.fill('Update the opening hours on the contact page and the footer.');
  await page.getByRole('button', { name: 'Send request' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).toMatchObject({ task: 'Update the opening hours on the contact page and the footer.', agent: 'codex' });
  expect(writes).toHaveLength(0);
});

test('the picker fits a phone and shows saved requests for the chosen project', async ({ page }) => {
  await mockTemplates(page, [hours]);
  await mockJobs(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await openTasks(page);
  await chooseOption(page.getByLabel('Project', { exact: true }).first(), 'fixture');
  const picker = page.getByLabel('Start from a saved request', { exact: true });
  await expect(picker).toBeVisible();
  await shot(page, 'saved-request-picker-390', picker.locator('xpath=ancestor::form[1]'));
});

test('saving a finished request asks for a name and keeps its task', async ({ page }) => {
  const runtime = await fixture();
  const threadID = 'template-source-thread';
  const thread = { id: threadID, status: 'done', created_at: created, updated_at: created };
  const job = { id: 'template-source-job', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: 'Tidy the notes.' }, reply: 'Tidied.' };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  const writes = await mockTemplates(page, []);
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await reopen(page);
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: 'Save for reuse', exact: true }).click();
  await page.getByLabel('Name for this saved request', { exact: true }).fill('Tidy notes');
  await shot(page, 'saved-request-save-form-390', page.getByRole('form', { name: 'Save for reuse' }));
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved as “Tidy notes”' })).toBeVisible();
  expect(writes).toEqual([{ method: 'POST', body: { project: 'fixture', name: 'Tidy notes', task: 'Tidy the notes.', agent: '' } }]);
});

test('saved requests can be renamed, edited and deleted only by their creator', async ({ page }) => {
  const writes = await mockTemplates(page, [hours, holidays]);
  await mockJobs(page);
  await openWorkbench(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByText('Saved requests', { exact: true }).click();
  await shot(page, 'saved-requests-panel-390', page.locator('.request-templates-panel'));
  const row = page.locator(`[data-template-id="${hours.id}"]`);
  await expect(page.locator(`[data-template-id="${holidays.id}"]`).getByText('Saved by someone else. Ask them or an operator to change it.')).toBeVisible();
  await expect(page.locator(`[data-template-id="${holidays.id}"]`).getByRole('button', { name: 'Delete' })).toHaveCount(0);
  await row.getByRole('button', { name: 'Rename', exact: true }).click();
  await shot(page, 'saved-request-rename-390', row.locator('form'));
  await row.getByLabel('Name', { exact: true }).fill('Opening hours');
  await row.getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect(page.locator('[data-message="note"]').filter({ hasText: 'Saved “Opening hours”.' })).toBeVisible();
  await expect(row.locator('.template-name')).toHaveText('Opening hours');
  await row.getByRole('button', { name: 'Edit', exact: true }).click();
  await row.getByLabel('Task', { exact: true }).fill('Update the opening hours on the contact and footer pages.');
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
  await expect(page.locator('.request-templates-panel summary')).toHaveText('Saved requests');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByText('Saved requests', { exact: true }).click();
  const panel = page.locator('.request-templates-panel');
  await expect(panel.locator('[data-message="note"]').filter({ hasText: 'Factory could not load your saved requests.' })).toBeVisible();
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
  await expect(page.getByText('Saved requests', { exact: true })).toHaveCount(0);
});
