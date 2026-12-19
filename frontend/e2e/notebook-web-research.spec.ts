import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

const task = 'Find kitchen counter materials and compare their prices.';
const refusal = 'Web research is not turned on for any Worker. Ask your administrator.';
const label = 'Also search the web';
const shots = resolve(process.cwd(), '..', '.local', 'web-research-ui');

async function openHandOff(page: Page, available: boolean) {
  const runtime: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const posted: unknown[] = [];
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith('/notebooks')) return route.fulfill({ json: { notebooks: [{ name: 'house', title: 'House' }, { name: 'garden', title: 'Garden' }] } });
    if (path.endsWith('/sources')) return route.fulfill({ json: { sources: [], skipped: [], folder: `projects/${path.split('/').at(-2)}/sources`, web_research: available && path.endsWith('/house/sources') } });
    return route.fulfill({ json: { page: { file: 'plan.md', title: 'Kitchen', hash: 'a'.repeat(64) }, content: '# Kitchen' } });
  });
  await page.route('**/ui/api/v1/threads', (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    const body = route.request().postDataJSON();
    posted.push(body);
    if (body.web_research) return route.fulfill({ status: 400, json: { error: { code: 'invalid_request', message: refusal } } });
    return route.fulfill({ status: 201, json: { thread: { id: 'thread-1' }, job: { id: 'job-1', status: 'queued' } } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await page.evaluate(() => { window.location.hash = '#notebook/house/plan.md'; });
  await page.getByRole('button', { name: 'Assign', exact: true }).click();
  const form = page.getByRole('form', { name: 'Assign to an agent' });
  await page.getByRole('button', { name: 'Request options', exact: true }).click();
  await page.getByText('Add sources', { exact: true }).click();
  await expect(form.getByText('No files to choose yet.')).toBeVisible();
  await form.getByLabel('What should the agent do?').fill(task);
  return { form, posted };
}

test('a notebook without a research Worker has no web checkbox', async ({ page }) => {
  const { form } = await openHandOff(page, false);
  await expect(form.getByRole('checkbox', { name: label })).toHaveCount(0);
});

test('canceling or switching notebooks clears the web research choice', async ({ page }) => {
  const { form, posted } = await openHandOff(page, true);
  const box = form.getByRole('checkbox', { name: label });
  const open = page.getByRole('button', { name: 'Assign', exact: true });
  await box.check();
  await form.getByRole('button', { name: 'Cancel' }).click();
  await page.getByRole('dialog', { name: 'Discard your text?', exact: true }).getByRole('button', { name: 'Discard', exact: true }).click();
  await expect(form).toBeHidden();
  await open.click();
  await page.getByRole('button', { name: 'Request options', exact: true }).click();
  await page.getByText('Add sources', { exact: true }).click();
  await expect(box).toBeVisible();
  await expect(box).not.toBeChecked();

  await box.check();
  await page.evaluate(() => { window.location.hash = '#notebook/garden/plan.md'; });
  await expect(form).toBeHidden();
  await open.click();
  await page.getByRole('button', { name: 'Request options', exact: true }).click();
  await page.getByText('Add sources', { exact: true }).click();
  await expect(form.getByText('No files to choose yet.')).toBeVisible();
  await expect(box).toHaveCount(0);
  await form.getByLabel('What should the agent do?').fill(task);
  await form.getByRole('button', { name: 'Send to the agent' }).click();
  await expect(page.getByRole('region', { name: 'Sent to the agent' })).toBeVisible();
  expect(posted).toEqual([{ repository: 'garden', task }]);
});

for (const viewport of [{ width: 1280, height: 800 }, { width: 390, height: 844 }]) {
  test(`web research is optional and a refusal can be retried without it at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const { form, posted } = await openHandOff(page, true);
    const box = form.getByRole('checkbox', { name: label, exact: true });
    const send = form.getByRole('button', { name: 'Send to the agent' });
    const shot = async (state: string) => {
      await box.evaluate((element) => element.scrollIntoView({ block: 'center' }));
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(viewport.width);
      await page.screenshot({ path: resolve(shots, `${viewport.width}x${viewport.height}-${state}.png`) });
    };
    await expect(box).toBeVisible();
    await expect(box).not.toBeChecked();
    await expect(box).toHaveAccessibleDescription('Factory searches the web for your request and adds the pages it finds as sources. Your request text is sent to the search service.');
    expect(await box.evaluate((element) => element.closest('label')!.getBoundingClientRect().height)).toBeGreaterThanOrEqual(44);
    await shot('form');
    await form.getByText(label, { exact: true }).click();
    await expect(box).toBeChecked();
    await shot('ticked');
    const summary = form.getByText('Add sources (web)', { exact: true });
    await summary.click();
    await expect(summary).toBeVisible();
    await expect(box).toBeHidden();
    await expect(form.locator('#hand-off-help')).toHaveText('Your request and the notebook text are sent to the AI service. Your request text is sent to the search service.');
    await send.click();
    await expect(form.locator('[data-message="error"]')).toHaveText(refusal);
    expect(posted).toEqual([{ repository: 'house', task, web_research: true }]);
    await summary.click();
    await shot('refusal');
    await box.uncheck();
    await send.click();
    await expect(page.getByRole('region', { name: 'Sent to the agent' })).toBeVisible();
    expect(posted[1]).toEqual({ repository: 'house', task });
  });
}
