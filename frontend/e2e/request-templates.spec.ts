import { expect, test } from '@playwright/test';
import type { Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import type { Runtime } from './runtime.js';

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
  const path = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8'));
}

// E2E_TOUR set to a folder saves a screenshot of each state for review.
async function shot(page: Page, name: string) {
  const folder = process.env.E2E_TOUR;
  if (folder) await page.screenshot({ path: `${folder}/${name}.png`, fullPage: true });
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
  await page.getByRole('link', { name: 'Tasks and schedules', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Queue a request' })).toBeVisible();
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

async function mockSessionAgents(page: Page) {
  await page.route('**/ui/session', async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, agents } });
  });
}

test('starting from a template fills the task and agent, and both stay editable', async ({ page }) => {
  const writes = await mockTemplates(page, [hours]);
  const submitted = await mockJobs(page);
  await openTasks(page);
  const picker = page.getByLabel('Start from a template', { exact: true });
  await page.getByLabel('Project', { exact: true }).first().selectOption('fixture');
  await expect(picker).toBeVisible();
  await expect(page.getByLabel('Agent', { exact: true }).first()).toBeVisible();
  await shot(page, 'template-picker-desktop');
  await picker.selectOption('tpl-hours');
  const task = page.getByLabel('Task', { exact: true }).first();
  await expect(task).toHaveValue('Update the opening hours on the contact page.');
  await expect(page.getByLabel('Agent', { exact: true }).first()).toHaveValue('codex');
  await task.fill('Update the opening hours on the contact page and the footer.');
  await page.getByRole('button', { name: 'Queue request' }).click();
  await expect.poll(() => submitted.body).not.toBeNull();
  expect(submitted.body).toMatchObject({ task: 'Update the opening hours on the contact page and the footer.', agent: 'codex' });
  expect(writes).toHaveLength(0);
});

test('saving a finished request as a template asks for a name and keeps its task', async ({ page }) => {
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
  await page.reload();
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
  await page.getByRole('button', { name: 'Save as template', exact: true }).click();
  await page.getByLabel('Name for this saved request', { exact: true }).fill('Tidy notes');
  await shot(page, 'save-template-desktop');
  await page.getByRole('button', { name: 'Save template', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Saved as “Tidy notes”' })).toBeVisible();
  expect(writes).toEqual([{ method: 'POST', body: { project: 'fixture', name: 'Tidy notes', task: 'Tidy the notes.', agent: '' } }]);
});

test('saved requests can be renamed, edited and deleted only by their creator', async ({ page }) => {
  const writes = await mockTemplates(page, [hours, holidays]);
  await mockJobs(page);
  await openWorkbench(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByText('Saved requests', { exact: true }).click();
  await shot(page, 'manage-templates-phone');
  const row = page.locator(`[data-template-id="${hours.id}"]`);
  await expect(page.locator(`[data-template-id="${holidays.id}"]`).getByText('Saved by someone else. Ask them or an operator to change it.')).toBeVisible();
  await expect(page.locator(`[data-template-id="${holidays.id}"]`).getByRole('button', { name: 'Delete' })).toHaveCount(0);
  await row.getByRole('button', { name: 'Rename', exact: true }).click();
  await row.getByLabel('Name', { exact: true }).fill('Opening hours');
  await row.getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Saved “Opening hours”.' })).toBeVisible();
  await expect(row.locator('.template-name')).toHaveText('Opening hours');
  await row.getByRole('button', { name: 'Edit', exact: true }).click();
  await row.getByLabel('Task', { exact: true }).fill('Update the opening hours on the contact and footer pages.');
  await row.getByRole('button', { name: 'Save changes', exact: true }).click();
  await expect(row.locator('.template-task')).toHaveText('Update the opening hours on the contact and footer pages.');
  page.once('dialog', (dialog) => dialog.accept());
  await row.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Deleted “Opening hours”.' })).toBeVisible();
  await expect(row).toHaveCount(0);
  expect(writes.map((write) => write.method)).toEqual(['PUT', 'PUT', 'DELETE']);
  expect(writes[0].body).toMatchObject({ project: 'fixture', name: 'Opening hours', task: hours.task, agent: 'codex' });
});
