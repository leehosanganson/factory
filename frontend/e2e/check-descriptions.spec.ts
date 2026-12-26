import AxeBuilder from '@axe-core/playwright';
import { expect, test, reopen } from './fixture.js';
import type { Locator, Page, Route, TestInfo } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// Each check has a mark beside the decision, with plain words ("Project check 1 passed.") as its name. The mark opens
// the list in words. The server sends the command only to operators, who see it under its check. The mocked responses below mirror what the server sends to each role.
// CHECK_DESCRIPTION_SHOTS, when set to a folder, saves the block at both widths and both colour schemes.
const shotDir = process.env.CHECK_DESCRIPTION_SHOTS;
const threadID = 'check-description-thread';
const created = '2026-01-01T12:00:00Z';

const checkedJob = (checks: Record<string, unknown>[]) => ({
  status: 'succeeded',
  created_at: created,
  updated_at: created,
  specification: { repository: 'fixture', task: 'Run the project checks' },
  verification: { checks, limitations: [] },
});

async function runtime(testInfo: TestInfo): Promise<Runtime> {
  const path = dashboardRuntimeFile(testInfo);
  return JSON.parse(await readFile(path, 'utf8')) as Runtime;
}

// openRequest signs in with token and opens the mocked request, which holds one finished job.
async function openRequest(page: Page, fixture: Runtime, token: string, job: Record<string, unknown>) {
  const thread = { id: threadID, status: 'finished', created_at: created, updated_at: created };
  await page.route('**/ui/api/v1/threads?limit=50', (route: Route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route: Route) => route.fulfill({ json: { thread, jobs: [{ id: 'check-job', ...job }] } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  // A submitter lands on Inbox and an operator on Board; both show the mocked request list.
  await expect(page.getByRole('heading', { name: /^(Inbox|Board)$/ }).first()).toBeVisible();
  await reopen(page);
  await page.locator(`[data-thread-id="${threadID}"]`).first().click();
  await expect(page.getByRole('dialog', { name: 'Request review', exact: true }).getByRole('heading', { level: 2 })).toBeVisible();
}

for (const scheme of ['light', 'dark'] as const) {
  test('owner sees sandbox, service and all checks passed in ' + scheme, async ({ page }, testInfo) => {
    await page.emulateMedia({ colorScheme: scheme });
    const fixture = await runtime(testInfo);
    await openRequest(page, fixture, fixture.submitterToken, {
      ...checkedJob(['tests', 'vet', 'build'].map((name) => ({ name, outcome: 'passed' }))),
      agent: 'Codex', run: { service_label: 'OpenAI', isolation: 'sandbox', model: 'gpt-5.6-sol' },
    });
    const context = page.locator('.request-context');
    await expect(context.locator('.agent-face')).toHaveAttribute('title', 'Codex');
    await expect(context.getByRole('img', { name: 'Sandboxed on your server', exact: true })).toBeVisible();
    // Who read the text is always in view, also on a phone; the model is one press away.
    await expect(context.getByText('OpenAI', { exact: true })).toBeVisible();
    await expect(context).not.toContainText(/Done by|sandbox|gpt/i);
    const mark = page.locator('.check-mark');
    await expect(mark).toHaveText('3 passed');
    await expect(mark).toHaveAccessibleName('3 passed: Project tests passed, Go code check passed, Project build passed');
    await expect(page.locator('.safe-outcome')).toHaveCount(0);
    await page.locator('.request-details > summary').click();
    await expect(page.locator('.request-details').getByText('OpenAI · gpt-5.6-sol · Sandboxed on your server', { exact: true })).toBeVisible();
    const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
    expect(results.violations).toEqual([]);
  });
}

// colourOf resolves a colour token in the page's current scheme, as computed rgb().
const colourOf = (page: Page, token: string) => page.evaluate((name) => {
  const probe = document.createElement('span');
  probe.style.color = `var(${name})`;
  document.querySelector('.thread-result')!.append(probe);
  const colour = getComputedStyle(probe).color;
  probe.remove();
  return colour;
}, token);

for (const scheme of ['light', 'dark'] as const) {
  // The comment box's button (Send back or Comment) is disabled while the box is empty. Once there is text its words turn
  // dark, as on every other secondary button.
  test('the comment button looks enabled once there is text, in ' + scheme, async ({ page }, testInfo) => {
    // Buttons ease between colours; reduced motion reads the settled ones.
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
    const fixture = await runtime(testInfo);
    await openRequest(page, fixture, fixture.submitterToken, checkedJob([{ name: 'tests', outcome: 'passed' }]));
    const composer = page.getByRole('form', { name: 'Post to discussion' });
    const send = composer.locator('button[type="submit"]');
    await expect(send).toHaveText(/^(Send back|Comment)$/);
    const look = () => send.evaluate((button) => {
      const style = getComputedStyle(button);
      return { background: style.backgroundColor, color: style.color };
    });
    await expect(send).toBeDisabled();
    const disabled = await look();
    await composer.getByRole('textbox').fill('Use the old refund fixture.');
    await expect(send).toBeEnabled();
    const enabled = await look();
    expect(enabled.background).not.toBe(disabled.background);
    expect(enabled.color).not.toBe(disabled.color);
    expect(enabled.color).toBe(await colourOf(page, '--ink-soft'));
  });
}

test('a failed check prevents a pass claim for a process run', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.token, {
    ...checkedJob([{ name: 'tests', outcome: 'passed' }, { name: 'vet', outcome: 'failed' }]),
    run: { service_label: 'Anthropic', isolation: 'process' },
  });
  // A run without a sandbox is its own mark beside the status, and Details says it in words.
  await expect(page.locator('.request-context').getByRole('img', { name: 'Ran without a sandbox', exact: true })).toBeVisible();
  await expect(page.locator('.request-details')).toContainText('Anthropic · Ran without a sandbox');
  await expect(page.locator('.check-mark')).toHaveText('1 failed');
  await expect(page.locator('.safe-outcome .check-results > li')).toHaveText(['Go code check failed.']);
});

test('older evidence shows only known facts', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.submitterToken, checkedJob([]));
  await expect(page.locator('.run-place')).toHaveCount(0);
  await expect(page.locator('.check-mark')).toHaveCount(1);
});

async function shot(page: Page, name: string, block: Locator, scheme: string) {
  if (!shotDir) return;
  mkdirSync(shotDir, { recursive: true });
  await block.scrollIntoViewIfNeeded();
  await page.mouse.move(0, 0);
  await block.screenshot({ path: join(shotDir, `${name}-${page.viewportSize()?.width ?? 0}-${scheme}.png`) });
}

test('operator reads plain check outcomes first and finds each command one press away', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.token, checkedJob([
    { name: 'check-01', outcome: 'passed', description: 'npm test' },
    { name: 'check-02', outcome: 'failed', description: 'make lint' },
    { name: 'tests', outcome: 'passed' },
  ]));
  const block = page.locator('.safe-outcome');
  await expect(block.locator('.check-results > li')).toHaveText(['Project check 2 failed.']);
  const mark = page.locator('.check-mark');
  await mark.click();
  await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Project tests passed.', { exact: true })).toBeVisible();
  await expect(block.locator('code')).toHaveText(['make lint', 'npm test']);
  await mark.click();
  await expect(block.locator('code')).toHaveCount(0);
});

test('teammates and submitters see plain check wording without the command', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.submitterToken, checkedJob([
    { name: 'check-01', outcome: 'passed' },
    { name: 'check-02', outcome: 'failed' },
  ]));
  await page.locator('.check-mark').click();
  const block = page.locator('.safe-outcome');
  await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Project check 2 failed.', { exact: true })).toBeVisible();
  await expect(block.locator('code')).toHaveCount(0);
});

// The screenshot matrix: operator (command) and submitter (plain wording) at both widths and colour schemes.
for (const width of [1280, 390]) {
  for (const scheme of ['light', 'dark'] as const) {
    test.describe(`${width}px ${scheme}`, () => {
      test.use({ viewport: { width, height: 900 }, colorScheme: scheme });

      test('saves the opened checks for an operator', async ({ page }, testInfo) => {
        const fixture = await runtime(testInfo);
        await openRequest(page, fixture, fixture.token, checkedJob([
          { name: 'check-01', outcome: 'passed', description: 'npm test' },
          { name: 'check-02', outcome: 'failed', description: 'make lint' },
          { name: 'check-03', outcome: 'passed', description: './scripts/verify-generated-translations-and-assets.sh --strict --report=reports/translations-and-assets.txt' },
          { name: 'website', outcome: 'passed' },
        ]));
        await page.locator('.check-mark').click();
        const block = page.locator('.safe-outcome');
        await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
        await expect(block.getByText('Website pages and links passed.', { exact: true })).toBeVisible();
        await expect(block.locator('code')).toHaveCount(3);
        const box = await block.boundingBox();
        for (const code of await block.locator('code').all()) {
          const inner = await code.boundingBox();
          expect(inner && box && inner.x + inner.width <= box.x + box.width + 1).toBeTruthy();
        }
        await shot(page, 'operator-check-descriptions', block, scheme);
      });

      test('saves the opened checks for a submitter', async ({ page }, testInfo) => {
        const fixture = await runtime(testInfo);
        await openRequest(page, fixture, fixture.submitterToken, checkedJob([
          { name: 'check-01', outcome: 'passed' },
          { name: 'check-02', outcome: 'failed' },
        ]));
        await page.locator('.check-mark').click();
        const block = page.locator('.safe-outcome');
        await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
        await shot(page, 'submitter-check-descriptions', block, scheme);
      });
    });
  }
}

test('named checks keep their plain words for operators', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.token, checkedJob([
    { name: 'tests', outcome: 'passed' },
    { name: 'website', outcome: 'passed' },
  ]));
  await page.locator('.check-mark').click();
  const block = page.locator('.safe-outcome');
  await expect(block.getByText('Project tests passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Website pages and links passed.', { exact: true })).toBeVisible();
});
