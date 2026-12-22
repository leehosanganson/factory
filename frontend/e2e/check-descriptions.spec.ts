import AxeBuilder from '@axe-core/playwright';
import { expect, test, reopen } from './fixture.js';
import type { Locator, Page, Route, TestInfo } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// "How it was checked" leads every check with plain words ("Project check 1 passed."). The server sends
// the command only to operators, who find it under "Show the commands these checks ran". The mocked responses
// below mirror what the server sends to each role.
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
  // A submitter lands on Inbox and an operator on Requests; both show the mocked request list.
  await expect(page.getByRole('heading', { name: /^(Inbox|Requests)$/ }).first()).toBeVisible();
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
    const line = page.locator('.trust-line');
    const byline = line.locator('.agent-byline');
    await expect(byline).toHaveText(/^Done by\s*CX\s*Codex$/);
    await expect(byline.getByRole('img', { name: 'Codex', exact: true }).locator('.agent-face')).toHaveText('CX');
    await expect(line.getByText('OpenAI', { exact: true }).locator('+ span')).toHaveText('gpt-5.6-sol');
    await expect(line).toContainText('Sandboxed on your server');
    // The checks stand by name beside the next action, not as a count here.
    await expect(line).not.toContainText('check');
    await expect(page.locator('.safe-outcome .check-results > li')).toHaveText(['Project tests passed.', 'Go code check passed.', 'Project build passed.']);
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

// Done by names who did the run. It is plain text, not a link, so neither the words nor the agent's name use the link
// colour; only the agent's face is tinted.
for (const scheme of ['light', 'dark'] as const) {
  test('Done by is plain text, not a link, in ' + scheme, async ({ page }, testInfo) => {
    await page.emulateMedia({ colorScheme: scheme });
    const fixture = await runtime(testInfo);
    await openRequest(page, fixture, fixture.submitterToken, { ...checkedJob([{ name: 'tests', outcome: 'passed' }]), agent: 'Codex' });
    const byline = page.locator('.trust-line .agent-byline');
    await expect(byline).toHaveText(/^Done by\s*CX\s*Codex$/);
    await expect(byline.getByRole('link')).toHaveCount(0);
    expect(await byline.evaluate((element) => element.closest('a'))).toBeNull();
    const accent = await colourOf(page, '--accent');
    await expect(byline).not.toHaveCSS('color', accent);
    await expect(byline.locator('.agent-name')).not.toHaveCSS('color', accent);
    await expect(byline.locator('.agent-face')).toBeVisible();
  });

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
  const line = page.locator('.trust-line');
  await expect(line).toContainText('Ran on your server');
  await expect(page.locator('.safe-outcome .check-headline')).toContainText('not every check passed');
  await expect(page.locator('.safe-outcome .check-results > li').first()).toHaveText('Go code check failed.');
  await expect(line).not.toContainText(/sandbox|passed/);
});

test('older evidence shows only known facts', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.submitterToken, checkedJob([]));
  await expect(page.locator('.trust-line')).toHaveCount(0);
  await expect(page.locator('.safe-outcome')).toHaveCount(1);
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
  const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
  await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Project check 2 failed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Project tests passed.', { exact: true })).toBeVisible();
  const commands = block.locator('details.check-commands');
  await expect(block.locator('code').first()).toBeHidden();
  const toggle = commands.getByText('Show the commands these checks ran', { exact: true });
  expect((await toggle.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  await toggle.click();
  await expect(commands.getByRole('listitem')).toHaveText(['Project check 1: npm test', 'Project check 2: make lint']);
});

test('teammates and submitters see plain check wording without the command', async ({ page }, testInfo) => {
  const fixture = await runtime(testInfo);
  await openRequest(page, fixture, fixture.submitterToken, checkedJob([
    { name: 'check-01', outcome: 'passed' },
    { name: 'check-02', outcome: 'failed' },
  ]));
  const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
  await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Project check 2 failed.', { exact: true })).toBeVisible();
  await expect(block.locator('code')).toHaveCount(0);
  await expect(block.locator('details.check-commands')).toHaveCount(0);
});

// The screenshot matrix: operator (command) and submitter (plain wording) at both widths and colour schemes.
for (const width of [1280, 390]) {
  for (const scheme of ['light', 'dark'] as const) {
    test.describe(`${width}px ${scheme}`, () => {
      test.use({ viewport: { width, height: 900 }, colorScheme: scheme });

      test('saves How it was checked for an operator', async ({ page }, testInfo) => {
        const fixture = await runtime(testInfo);
        await openRequest(page, fixture, fixture.token, checkedJob([
          { name: 'check-01', outcome: 'passed', description: 'npm test' },
          { name: 'check-02', outcome: 'failed', description: 'make lint' },
          { name: 'check-03', outcome: 'passed', description: './scripts/verify-generated-translations-and-assets.sh --strict --report=reports/translations-and-assets.txt' },
          { name: 'website', outcome: 'passed' },
        ]));
        const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
        await expect(block.getByText('Project check 1 passed.', { exact: true })).toBeVisible();
        await expect(block.getByText('Website pages and links passed.', { exact: true })).toBeVisible();
        await block.getByText('Show the commands these checks ran', { exact: true }).click();
        await expect(block.locator('details.check-commands code')).toHaveCount(3);
        const box = await block.boundingBox();
        for (const code of await block.locator('code').all()) {
          const inner = await code.boundingBox();
          expect(inner && box && inner.x + inner.width <= box.x + box.width + 1).toBeTruthy();
        }
        await shot(page, 'operator-check-descriptions', block, scheme);
      });

      test('saves How it was checked for a submitter', async ({ page }, testInfo) => {
        const fixture = await runtime(testInfo);
        await openRequest(page, fixture, fixture.submitterToken, checkedJob([
          { name: 'check-01', outcome: 'passed' },
          { name: 'check-02', outcome: 'failed' },
        ]));
        const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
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
  const block = page.locator('.safe-outcome').filter({ has: page.getByRole('heading', { name: 'How it was checked', exact: true }) });
  await expect(block.getByText('Project tests passed.', { exact: true })).toBeVisible();
  await expect(block.getByText('Website pages and links passed.', { exact: true })).toBeVisible();
});
