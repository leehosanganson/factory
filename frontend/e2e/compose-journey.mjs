import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';

export function journeyConfig(env) {
  const url = new URL(env.FACTORY_TEST_ORIGIN);
  assert.ok(['localhost', '127.0.0.1', '[::1]'].includes(url.hostname), 'Target must be loopback');
  assert.ok(['http:', 'https:'].includes(url.protocol) && url.href === `${url.origin}/`, 'Use a plain origin without credentials, paths or queries');
  const required = name => { assert.ok(env[name]?.trim(), `Set ${name}`); return env[name]; };
  const provider = required('FACTORY_TEST_PROVIDER');
  assert.ok(['fixture', 'real'].includes(provider), 'Classify provider as fixture or real');
  if (provider === 'real') required('FACTORY_TEST_LIVE_AUTHORIZATION');
  return { origin: url.origin, provider, state: required('FACTORY_TEST_STORAGE_STATE'), evidence: required('FACTORY_TEST_EVIDENCE'), task: required('FACTORY_TEST_TASK'), followup: required('FACTORY_TEST_FOLLOWUP'), repository: env.FACTORY_TEST_REPOSITORY || 'local' };
}

export async function runJourney(config) {
  const { chromium, expect } = await import('@playwright/test');
  const { mkdir, writeFile, stat } = await import('node:fs/promises');
  const state = await stat(config.state);
  assert.ok(state.isFile() && (state.mode & 0o077) === 0, 'Browser session file must be private');
  await mkdir(config.evidence, { recursive: true, mode: 0o700 });
  assert.equal((await stat(config.evidence)).mode & 0o077, 0, 'Evidence directory must be private');
  let browser;
  let page;
  const result = { status: 'failed', provider: config.provider, origin: config.origin, started: new Date().toISOString(), workspaceVerification: 'not tested', independentVisualReview: 'pending' };
  try {
    browser = await chromium.launch({ chromiumSandbox: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE || undefined });
    const context = await browser.newContext({ storageState: config.state, ignoreHTTPSErrors: true, viewport: { width: 1440, height: 900 } });
    page = await context.newPage();
    await page.goto(`${config.origin}/ui`);
    await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
    const threads = page.getByRole('region', { name: /^(Your Threads|Threads)$/ });
    const draftForm = threads.getByRole('form', { name: 'New draft', exact: true });
    if (await draftForm.count()) {
      await draftForm.getByLabel('Repository alias', { exact: true }).fill(config.repository);
      await draftForm.getByLabel('Task', { exact: true }).fill(config.task);
      await draftForm.getByRole('button', { name: 'Add draft', exact: true }).click();
      const draft = threads.locator('article.draft-ticket').filter({ hasText: config.task });
      await expect(draft).toHaveCount(1);
      await draft.getByRole('button', { name: 'Queue', exact: true }).click();
    } else {
      await threads.locator('#thread-repository').fill(config.repository);
      await threads.locator('#thread-task').fill(config.task);
      await threads.getByRole('button', { name: 'Create Thread', exact: true }).click();
    }
    const notice = page.locator('.notice');
    await expect(notice).toContainText(/Thread [0-9a-f-]+ created with Job [0-9a-f-]+/);
    const ids = (await notice.innerText()).match(/Thread ([0-9a-f-]+) created with Job ([0-9a-f-]+)/);
    assert.ok(ids);
    result.thread = ids[1];
    result.firstJob = ids[2];
    const heading = threads.getByRole('heading', { name: `Thread ${result.thread}`, exact: true });
    await expect(heading).toBeVisible();
    const jobs = threads.locator('.thread-job');
    const jobByID = id => jobs.filter({ has: page.locator('strong').getByText(`Job ${id}`, { exact: true }) });
    const first = jobByID(result.firstJob);
    await expect(first).toHaveCount(1);
    await expect(first.locator('.status')).toHaveText(/^(succeeded|failed|canceled)$/, { timeout: 180_000 });
    result.firstOutcome = (await first.locator('.status').textContent()).trim().toLowerCase();
    assert.equal(result.firstOutcome, 'succeeded');
    const operatorRow = threads.locator('.thread-row').filter({ has: page.getByRole('button', { name: result.thread, exact: true }) });
    if (await operatorRow.count()) await expect(operatorRow.locator('.status')).toHaveText('done');
    await page.screenshot({ path: `${config.evidence}/g2-result-desktop.png`, fullPage: true });
    await page.reload();
    await threads.getByRole('button', { name: result.thread, exact: true }).click();
    await expect(first.locator('.status')).toHaveText('succeeded');
    const actions = page.getByRole('region', { name: 'Current Thread actions' });
    await actions.locator('#thread-append-repository').fill(config.repository);
    await actions.getByLabel('Follow-up task', { exact: true }).fill(config.followup);
    await actions.getByRole('button', { name: /^(Send follow-up|Append Job)$/ }).click();
    await expect(notice).toContainText(/Job [0-9a-f-]+ appended/);
    result.followupJob = (await notice.innerText()).match(/Job ([0-9a-f-]+) appended/)[1];
    const followup = jobByID(result.followupJob);
    await expect(followup.locator('.status')).toHaveText(/^(succeeded|failed|canceled)$/, { timeout: 180_000 });
    result.followupOutcome = (await followup.locator('.status').textContent()).trim().toLowerCase();
    assert.equal(result.followupOutcome, 'succeeded');
    result.jobs = await jobs.locator('strong').allTextContents();
    await page.screenshot({ path: `${config.evidence}/g2-followup-desktop.png`, fullPage: true });
    await page.setViewportSize({ width: 390, height: 844 });
    await page.screenshot({ path: `${config.evidence}/g2-followup-mobile.png`, fullPage: true });
    result.status = 'ui-journey-passed';
  } catch (error) {
    result.error = error instanceof Error ? error.message.slice(0, 500) : 'Journey failed';
    if (page) await page.screenshot({ path: `${config.evidence}/failure.png`, fullPage: true }).catch(() => {});
    throw error;
  } finally {
    result.finished = new Date().toISOString();
    await writeFile(`${config.evidence}/journey.json`, JSON.stringify(result, null, 2), { mode: 0o600 });
    if (browser) await browser.close();
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await runJourney(journeyConfig(process.env));
}
