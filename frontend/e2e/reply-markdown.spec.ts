import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';
import { mkdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import type { Runtime } from './runtime.js';

// The agent's reply on a finished request is shown with the notebook Markdown renderer: headings, lists, tables and
// code are elements, HTML in the reply stays text, and wide tables and code scroll inside their own box on a phone.
// The request is mocked; the sign-in is the real runtime.
const created = '2026-01-01T12:00:00Z';
const threadID = 'reply-markdown-thread';
const longURL = `https://example.com/${'very-long-path-segment-'.repeat(12)}end`;
const reply = [
  '# Footer links updated',
  '',
  'I changed the footer so every link points to the **new** pages.',
  '',
  '- Updated `footer.html`',
  '- Checked the [contact page](https://example.com/contact)',
  '- Left [this one](javascript:alert(3)) alone',
  '',
  '| Page | Old link | New link | Status | Notes about the change that are long |',
  '| --- | --- | --- | :---: | --- |',
  '| Home | /old-home-page-address | /home | done | the home link now points to the new page |',
  '| Contact | /old-contact-page-address | /contact | done | the contact link now points to the new page |',
  '',
  '```',
  'const footer = document.querySelector("footer"); footer.dataset.updated = "2026-01-01T12:00:00Z"; // a long line of code',
  '```',
  '',
  `Full log: ${longURL}`,
  '',
  'Done.',
  'Changed the footer.',
  'Tests pass.',
  '',
  '<script>alert(1)</script>',
  '<img src=x onerror="alert(2)">',
].join('\n');

async function runtime(): Promise<Runtime> {
  const runtimeFile = test.info().config.metadata.dashboardRuntimeFile;
  if (typeof runtimeFile !== 'string') throw new Error('Playwright runtime fixture path is missing');
  return JSON.parse(await readFile(runtimeFile, 'utf8')) as Runtime;
}

// openFinished mocks one finished request with the reply above, signs in as a submitter and opens it from the board.
async function openFinished(page: Page) {
  const fixture = await runtime();
  const thread = { id: threadID, title: 'Fix the footer', status: 'done', created_at: created, updated_at: created };
  const job = {
    id: 'reply-markdown-job', status: 'succeeded', created_at: created, updated_at: created, download: true, reply,
    specification: { repository: 'site', task: 'Fix the footer links' },
    verification: { checks: [{ name: 'check-01', outcome: 'passed' }] },
    changes: [{ path: 'footer.html', added: 2, deleted: 2 }],
  };
  await page.route('**/ui/api/v1/threads?limit=50', (route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${threadID}`, (route) => route.fulfill({ json: { thread, jobs: [job] } }));
  await page.route('**/ui/api/v1/goals**', (route) => route.request().method() === 'GET' ? route.fulfill({ json: { goals: [] } }) : route.fallback());
  await page.goto(fixture.url);
  const token = page.getByLabel('Access token', { exact: true });
  await expect(token.or(page.getByRole('heading', { name: 'Requests', exact: true }))).toBeVisible();
  if (await token.isVisible()) {
    await token.fill(fixture.submitterToken);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await page.locator(`[data-thread-id="${threadID}"]`).click();
  const review = page.getByRole('dialog', { name: 'Request review', exact: true });
  await expect(review.getByRole('heading', { name: "Agent's reply" })).toBeVisible();
  return review.locator('.task-reply');
}

async function expectNoSidewaysScroll(page: Page) {
  const widths = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
  expect(widths.scroll).toBeLessThanOrEqual(widths.inner);
}

test('the agent reply shows headings, lists, tables and code, and keeps HTML as text', async ({ page }) => {
  const dialogs: string[] = [];
  page.on('dialog', (dialog) => { dialogs.push(dialog.message()); void dialog.dismiss(); });
  const replyBox = await openFinished(page);

  await expect(replyBox.getByRole('heading', { name: 'Footer links updated' })).toBeVisible();
  await expect(replyBox.locator('strong')).toHaveText('new');
  await expect(replyBox.locator('ul > li')).toHaveCount(3);
  await expect(replyBox.locator('li code')).toHaveText('footer.html');
  await expect(replyBox.getByRole('link', { name: 'contact page' })).toHaveAttribute('href', 'https://example.com/contact');
  await expect(replyBox.getByRole('link', { name: 'contact page' })).toHaveAttribute('rel', 'noopener noreferrer');
  // A javascript: link is shown as its text and address, never as a link.
  await expect(replyBox.getByRole('link', { name: 'this one' })).toHaveCount(0);
  await expect(replyBox).toContainText('this one (javascript:alert(3))');

  const table = replyBox.getByRole('region', { name: 'Table' }).locator('table');
  await expect(table.locator('th')).toHaveText(['Page', 'Old link', 'New link', 'Status', 'Notes about the change that are long']);
  await expect(table.locator('tbody tr')).toHaveCount(2);
  await expect(replyBox.locator('pre code')).toContainText('const footer = document.querySelector("footer");');
  await expect(replyBox).not.toContainText('|');
  await expect(replyBox).not.toContainText('```');

  // HTML in the reply is shown as text and never becomes an element.
  await expect(replyBox).toContainText('<script>alert(1)</script>');
  await expect(replyBox).toContainText('<img src=x onerror="alert(2)">');
  await expect(replyBox.locator('script, img')).toHaveCount(0);
  expect(dialogs).toEqual([]);

  // A reply written as short plain lines keeps each line, instead of running them together.
  const plainLines = replyBox.locator('p', { hasText: 'Done.' });
  await expect(plainLines.locator('br')).toHaveCount(2);
  expect(await plainLines.innerText()).toBe('Done.\nChanged the footer.\nTests pass.');

  await page.setViewportSize({ width: 360, height: 800 });
  await expectNoSidewaysScroll(page);
  // The wide table and the long code line scroll inside their own box; the long address wraps inside the reply.
  const frame = replyBox.getByRole('region', { name: 'Table' });
  expect(await frame.evaluate((element) => element.scrollWidth > element.clientWidth)).toBe(true);
  await expect(replyBox.getByText('Scroll sideways to see more columns')).toBeVisible();
  // Each column stays wide enough for a few words, so no row grows tall with one word a line (squeezed rows were over 150px).
  for (const height of await frame.locator('tr').evaluateAll((rows) => rows.map((row) => row.getBoundingClientRect().height))) expect(height).toBeLessThan(120);
  expect(await replyBox.locator('pre').evaluate((element) => element.scrollWidth > element.clientWidth)).toBe(true);
  const replyWidth = await replyBox.evaluate((element) => element.getBoundingClientRect().right);
  const urlLine = replyBox.locator('p', { hasText: 'Full log:' });
  expect(await urlLine.evaluate((element) => element.getBoundingClientRect().right)).toBeLessThanOrEqual(replyWidth);
  expect(await replyBox.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(0);
  expect(dialogs).toEqual([]);
});

// The screenshot test is opt-in so normal runs write no files. Set REPLY_MARKDOWN_SHOT_DIR to a directory to write them.
const screenshotDir = process.env.REPLY_MARKDOWN_SHOT_DIR;

test('screenshots of a formatted agent reply at phone and desktop widths', async ({ page }) => {
  test.skip(!screenshotDir, 'set REPLY_MARKDOWN_SHOT_DIR to write the reply screenshots');
  const replyBox = await openFinished(page);
  await mkdir(screenshotDir!, { recursive: true });
  const outcome = replyBox.locator('xpath=..');
  for (const [label, viewport] of [['1280', { width: 1280, height: 900 }], ['360', { width: 360, height: 800 }]] as const) {
    await page.setViewportSize(viewport);
    for (const scheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await outcome.screenshot({ path: join(screenshotDir!, `reply-${label}-${scheme}.png`) });
      await page.screenshot({ path: join(screenshotDir!, `page-${label}-${scheme}.png`), fullPage: true });
    }
  }
});
