import { expect, test } from '@playwright/test';
import type { Locator, Page, Route, TestInfo } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// A disabled primary action names what is missing. The line is muted, linked from the button with
// aria-describedby, and shown only while the button is disabled for that reason.
// DISABLED_REASON_SHOTS, when set to a folder, saves screenshots of each reason at both widths.
const shotDir = process.env.DISABLED_REASON_SHOTS;
const threadID = 'reason-thread';
const created = '2026-01-01T12:00:00Z';

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = testInfo.config.metadata.dashboardRuntimeFile;
  if (typeof path !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// shot saves the whole form with a margin, so the focus ring and the reason line are never cropped.
async function shot(page: Page, name: string, locator: Locator) {
  if (!shotDir) return;
  mkdirSync(shotDir, { recursive: true });
  await locator.scrollIntoViewIfNeeded();
  const box = await locator.boundingBox();
  if (!box) throw new Error(`no box for ${name}`);
  // Move the pointer off the form so no button shows its hover fill in the capture.
  await page.mouse.move(0, 0);
  const margin = 24;
  const x = Math.max(0, box.x - margin);
  const y = Math.max(0, box.y - margin);
  const viewport = page.viewportSize();
  await page.screenshot({
    path: join(shotDir, `${name}-${viewport?.width ?? 0}.png`),
    clip: { x, y, width: Math.min(box.x + box.width + margin, viewport?.width ?? 0) - x, height: Math.min(box.y + box.height + margin, viewport?.height ?? 0) - y },
  });
}

const linkPath = /\/ui\/api\/v1\/git\/projects(\/.*)?$/;

async function signInAsOperator(page: Page, fixture: Runtime) {
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  // Wait for the signed-in dashboard, or a later reload can land on the sign-in form before the session cookie is set.
  await expect(page.locator('nav[aria-label="Pages"]').first()).toBeVisible();
}

// withRepositories answers the session with these project names, after sign-in, as the feature specs do.
async function withRepositories(page: Page, repositories: string[]) {
  await page.route('**/ui/session', async (route: Route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, repositories } });
  });
  await page.reload();
}

// openThread mocks one request, its job and the review, then opens it as a submitter.
async function openThread(page: Page, fixture: Runtime, status: string, job: Record<string, unknown>) {
  const thread = { id: threadID, status, created_at: created, updated_at: created };
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route: Route) => route.fulfill({ json: { thread, jobs: [{ id: 'reason-job', created_at: created, updated_at: created, ...job }] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await page.reload();
  await page.getByRole('region', { name: 'Your requests' }).locator(`[data-thread-id="${threadID}"]`).click();
  await expect(page.getByRole('region', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

// expectReason checks the empty state: the button is disabled and its description is the reason.
// The line must be on screen inside its form and sit below the primary button, at both widths.
async function expectReason(button: Locator, reason: Locator, text: string) {
  await expect(button).toBeDisabled();
  await expect(reason).toHaveText(text);
  await expect(button).toHaveAttribute('aria-describedby', (await reason.getAttribute('id')) ?? '');
  await expect(button).toHaveAccessibleDescription(text);
  await expect(reason).toBeVisible();
  // Panels fade and slide in when they open. Measure only once they have settled.
  await button.page().waitForFunction(() => document.getAnimations().every((animation) => animation.playState !== 'running'));
  // Measure all three boxes in one step, so a layout shift above the form cannot land between readings.
  const buttonHandle = await button.elementHandle();
  if (!buttonHandle) throw new Error('button has no element');
  const boxes = await reason.evaluate((node, primaryNode) => {
    const box = (element: Element | null) => {
      if (!element) return null;
      const rect = element.getBoundingClientRect();
      return { x: rect.x, y: rect.y, width: rect.width, height: rect.height };
    };
    return { line: box(node), form: box(node.closest('form')), primary: box(primaryNode as Element) };
  }, buttonHandle);
  const { line, form, primary } = boxes;
  if (!line || !form || !primary) throw new Error('reason, form or button has no box');
  expect(line.height).toBeGreaterThan(0);
  expect(line.x).toBeGreaterThanOrEqual(form.x - 1);
  expect(line.x + line.width).toBeLessThanOrEqual(form.x + form.width + 1);
  expect(line.y).toBeGreaterThanOrEqual(primary.y + primary.height - 1);
  expect(primary.height).toBeLessThan(80);
}

const widths = [1280, 390];
for (const width of widths) {
test.describe(`at ${width}px`, () => {
test.use({ viewport: { width, height: 800 } });

test('Send answer names what is missing and hides the line once an answer is written', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openThread(page, fixture, 'needs_answer', {
    status: 'succeeded', specification: { repository: 'fixture', task: 'Update the notes.' },
    awaiting_answer: { question: 'Which file should I edit?' },
  });
  const form = page.locator('.answer-form');
  const send = form.getByRole('button', { name: 'Send answer', exact: true });
  const reason = form.locator('.disabled-reason');
  await expectReason(send, reason, 'Write an answer to send it.');
  // Capture the whole section so the heading above the form is in the picture.
  await shot(page, 'answer-reason', page.locator('section.answer-request'));
  await form.getByLabel('Your answer').fill('notes.md');
  await expect(reason).toHaveCount(0);
  await expect(send).toBeEnabled();
  await expect(send).not.toHaveAttribute('aria-describedby', /.+/);
});

test('Stop and send names what is missing and hides the line once instructions are written', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openThread(page, fixture, 'in_progress', {
    status: 'running', specification: { repository: 'fixture', task: 'Update the notes.' },
  });
  await page.getByRole('button', { name: /Stop and send new instructions/ }).click();
  const form = page.locator('.stop-redirect');
  const stopAndSend = form.getByRole('button', { name: 'Stop and send', exact: true });
  const reason = form.locator('.disabled-reason');
  await expectReason(stopAndSend, reason, 'Write new instructions to send them.');
  await expect(form.getByRole('button', { name: 'Keep going', exact: true })).toBeVisible();
  await shot(page, 'stop-and-send-reason', form);
  await form.getByLabel('New instructions').fill('Use the other file.');
  await expect(reason).toHaveCount(0);
  await expect(stopAndSend).toBeEnabled();
});

test('Save for reuse names what is missing and hides the line once a name is written', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openThread(page, fixture, 'done', {
    status: 'succeeded', specification: { repository: 'fixture', task: 'Update the notes.' }, reply: 'Done.',
  });
  await page.getByRole('button', { name: 'Save for reuse', exact: true }).click();
  const form = page.getByRole('form', { name: 'Save for reuse' });
  const save = form.getByRole('button', { name: 'Save', exact: true });
  const reason = form.locator('.disabled-reason');
  await expectReason(save, reason, 'Enter a name to save it.');
  await shot(page, 'template-save-reason', form);
  await form.getByLabel('Name for this saved request').fill('Update notes');
  await expect(reason).toHaveCount(0);
  await expect(save).toBeEnabled();
});
  test('Add link names what is missing and hides the line once a link is written', async ({ page }, testInfo) => {
    const fixture = await runtime(testInfo);
    await page.route(linkPath, (route: Route) => route.fulfill({ json: { available: true, projects: [] } }));
    await signInAsOperator(page, fixture);
    await page.locator('a[href="#harness"]').first().click();
    const form = page.locator('form.git-link-form');
    const add = form.getByRole('button', { name: 'Add link', exact: true });
    const reason = form.locator('.disabled-reason');
    await expectReason(add, reason, 'Enter a public https:// link to add it.');
    await shot(page, 'add-link-reason', form);
    await form.getByLabel('Public link').fill('https://gitlab.com/group/project');
    await expect(reason).toHaveCount(0);
    await expect(add).toBeEnabled();
  });

  test('Create goal names what is missing and hides the line once a project is chosen', async ({ page }, testInfo) => {
    const fixture = await runtime(testInfo);
    await signInAsOperator(page, fixture);
    await withRepositories(page, ['fixture', 'local']);
    const goalsLink = page.locator('nav[aria-label="Pages"]').getByRole('link', { name: 'Goals', exact: true });
    await expect(goalsLink).toBeVisible();
    await goalsLink.click();
    await page.getByRole('button', { name: 'New goal', exact: true }).first().click();
    const form = page.getByRole('form', { name: 'New goal' });
    const create = form.getByRole('button', { name: 'Create goal', exact: true });
    const reason = form.locator('.disabled-reason');
    await expectReason(create, reason, 'Choose a project to create a goal.');
    await shot(page, 'create-goal-reason', form);
    await form.getByLabel('Project').selectOption('fixture');
    await expect(reason).toHaveCount(0);
    await expect(create).toBeEnabled();
  });

  test('Create empty project names what is missing and hides the line once a name is typed', async ({ page }, testInfo) => {
    const fixture = await runtime(testInfo);
    await page.route('**/ui/api/v1/folder/projects', (route: Route) => route.fulfill({ json: { path: '~/.factory/projects', available: true, projects: [], truncated: false, refresh_pending: false } }));
    await signInAsOperator(page, fixture);
    await page.locator('a[href="#harness"]').first().click();
    const form = page.locator('form.github-form').filter({ has: page.locator('#folder-new-name') });
    const create = form.getByRole('button', { name: 'Create empty project', exact: true });
    const reason = form.locator('.disabled-reason');
    await expectReason(create, reason, 'Enter a project name to create it.');
    // The reason must sit under the primary button, above the secondary one, at every width.
    const secondary = form.getByRole('button', { name: 'Check the folder again', exact: true });
    const reasonBox = await reason.boundingBox();
    const secondaryBox = await secondary.boundingBox();
    if (!reasonBox || !secondaryBox) throw new Error('reason or secondary button has no box');
    expect(reasonBox.y).toBeLessThan(secondaryBox.y);
    await shot(page, 'create-project-reason', form);
    await form.getByLabel('Name for a new empty project').fill('my-notes');
    await expect(reason).toHaveCount(0);
    await expect(create).toBeEnabled();
  });

  test('Save label names what is missing and hides the line once a label is written', async ({ page }, testInfo) => {
    const fixture = await runtime(testInfo);
    await page.route(/\/ui\/api\/v1\/intake(\/.*)?$/, (route: Route) => route.fulfill({ json: { sources: [{ alias: 'fixture', repository: 'fixture', label: 'factory', enabled: false, last_error: '' }] } }));
    await page.route(/\/ui\/api\/v1\/github(\/.*)?$/, (route: Route) => route.fulfill({ json: { available: true, connected: true, login: 'octo-user', token_last_four: '1234', projects: [{ alias: 'fixture', repository: 'fixture', base_branch: 'main' }] } }));
    await signInAsOperator(page, fixture);
    await page.locator('a[href="#harness"]').first().click();
    const label = page.locator('#issue-label-fixture');
    const form = label.locator('xpath=ancestor::form');
    const save = form.getByRole('button', { name: 'Save label', exact: true });
    await label.fill('');
    const reason = form.locator('.disabled-reason');
    await expectReason(save, reason, 'Enter a label to watch.');
    await shot(page, 'save-label-reason', form);
    await label.fill('factory-work');
    await expect(reason).toHaveCount(0);
    await expect(save).toBeEnabled();
  });
});
}
