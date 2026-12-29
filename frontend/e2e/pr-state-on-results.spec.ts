import AxeBuilder from '@axe-core/playwright';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// These specs mock the thread listing, one request and the digest so each state is fixed:
// a delivered pull request, a zip without GitHub, and a change with no delivery at all.
// DELIVERY_SHOT_DIR, when set, receives element screenshots for the review at both widths and both colour schemes.
const threadsPage = '**/ui/api/v1/threads?limit=50';
const shotDir = process.env.DELIVERY_SHOT_DIR;
const now = '2026-12-09T10:00:00Z';
const changes = [{ path: 'footer.html', added: 1, deleted: 1 }];
const prLink = 'https://github.com/example/site/pull/3';

async function fixture(): Promise<Runtime> {
  const path = dashboardRuntimeFile(test.info());
  return JSON.parse(await readFile(path, 'utf8'));
}

async function signIn(page: Page, token: string) {
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

async function shoot(locator: Locator, name: string) {
  if (shotDir) await locator.screenshot({ path: join(shotDir, name) });
}

// The review shots: the result header, a Finished card and the digest's Finished section, at phone and desktop width.
for (const width of [1280, 390]) {
  for (const scheme of ['light', 'dark'] as const) {
    test.describe(`review screenshots ${width} ${scheme}`, () => {
      test.skip(!shotDir, 'DELIVERY_SHOT_DIR is not set');
      test.use({ viewport: { width, height: 900 }, colorScheme: scheme, locale: 'en-US', timezoneId: 'UTC', permissions: ['clipboard-read', 'clipboard-write'] });

      test('saves the result header, a Finished card and the digest Finished section', async ({ page }) => {
        const { url, submitterToken } = await fixture();
        const suffix = `${width}-${scheme}`;
        const card = { id: 'shot-card', title: 'Ship the footer', status: 'done', created_at: now, updated_at: now, completed_at: now, pull_request: { url: prLink, number: 3 } };
        const result = { ...card, id: 'shot-result' };
        await page.route(threadsPage, (route: Route) => route.fulfill({ json: { threads: [card, result] } }));
        await page.route('**/ui/api/v1/threads/shot-result', (route: Route) => route.fulfill({ json: { thread: result, jobs: [job('with-pr', { changes, pull_request: { url: prLink, number: 3 } })] } }));
        await page.route('**/ui/api/v1/digest**', (route: Route) => route.fulfill({ json: {
          truncated: false, week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30',
          next_week_start: '2026-12-14', current_week_start: '2026-12-07', timezone: 'UTC',
          counts: { finished: 1, needs_attention: 0, in_progress: 0, waiting: 0 },
          finished: [{ id: 'shot-card', status: 'done', created_at: now, finished_at: now, title: 'Ship the footer', project: 'site', pull_request: { url: prLink, number: 3 } }],
          needs_attention: [], in_progress: [], waiting: [],
        } }));
        await page.goto(url);
        await signIn(page, submitterToken);
        await shoot(page.locator('section[data-lane="done"] article.ticket').first(), `card-${suffix}.png`);
        await page.locator('[data-thread-id="shot-result"]').click();
        const heading = page.locator('.thread-result h2');
        const line = page.locator('.thread-result .decision-block');
        await expect(line).toBeVisible();
        await heading.scrollIntoViewIfNeeded();
        const top = (await heading.boundingBox())!;
        const bottom = (await line.boundingBox())!;
        await page.screenshot({ path: join(shotDir!, `result-header-${suffix}.png`), clip: { x: 0, y: top.y - 8, width, height: bottom.y + bottom.height - top.y + 16 } });
        await visitPage(page, 'This week');
        await expect(page.getByRole('region', { name: 'Weekly summary' })).toBeVisible();
        await shoot(page.locator('#digest-finished').locator('..'), `digest-finished-${suffix}.png`);
      });
    });
  }
}

// mockRequest serves one finished request whose jobs are given, and lists it on the board.
async function mockRequest(page: Page, id: string, jobs: object[], completed = true) {
  const thread = { id, title: 'Fix the footer', status: 'done', created_at: now, updated_at: now, completed_at: completed ? now : undefined };
  await page.route(threadsPage, (route: Route) => route.fulfill({ json: { threads: [thread] } }));
  await page.route(`**/ui/api/v1/threads/${id}`, (route: Route) => route.fulfill({ json: { thread, jobs } }));
}

const job = (id: string, extra: object) => ({ id, status: 'succeeded', created_at: now, updated_at: now, ...extra });

test.describe('pull request state on results', () => {
  test.use({ permissions: ['clipboard-read', 'clipboard-write'] });

  test('a Factory merge names the approver rather than a GitHub login', async ({ page }) => {
    const { url, token } = await fixture();
    const pull_request = { url: prLink, number: 3, review: { state: 'merged', factory_by: 'Jo Lee' } };
    await mockRequest(page, 'pr-review', [job('merged', { changes, pull_request })]);
    await page.goto(url);
    await signIn(page, token);
    await page.locator('[data-thread-id="pr-review"]').click();
    await expect(page.locator('.thread-result .outcome-sentence')).toContainText('Approved and merged by Jo Lee.');
  });

  for (const [state, sentence, link] of [
    ['waiting', '', 'Review on GitHub (#3)'],
    ['approved', 'Approved by @maya on GitHub, 5m ago.', 'Open pull request #3'],
    ['changes_requested', 'Changes requested by @maya on GitHub.', 'Review on GitHub (#3)'],
    ['merged', 'Merged by @maya, 5m ago.', 'Open pull request #3'],
    ['closed', 'Pull request closed without merging.', 'Open pull request #3'],
  ]) {
    test(`owner sees the GitHub decision: ${state}`, async ({ page }) => {
      const { url, token } = await fixture();
      const review = state === 'waiting' || state === 'closed' ? { state } : { state, by: 'maya', at: new Date(Date.now() - 300000).toISOString() };
      const pull_request = { url: prLink, number: 3, review };
      await mockRequest(page, 'pr-review', [job('with-pr', { changes, pull_request, reply: 'Updated the footer links.' })], false);
      await page.goto(url);
      await signIn(page, token);
      await page.locator('[data-thread-id="pr-review"]').click();
      const decision = page.locator('.thread-result .decision-block');
      // The link itself says that a review is waiting.
      if (sentence) await expect(decision.locator('.outcome-sentence')).toHaveText(sentence);
      else await expect(decision.locator('.outcome-sentence')).toHaveCount(0);
      await expect(decision.getByRole('link', { name: link, exact: true })).toHaveAttribute('href', prLink);
      const help = 'Closes this ticket in Factory. It does not approve or merge the pull request.';
      const close = page.locator('.peek-actions').getByRole('button', { name: 'Close ticket', exact: true });
      await expect(close).toBeHidden();
      await page.locator('.peek-actions').getByLabel('More actions').click();
      await close.click();
      const confirm = page.getByRole('dialog', { name: 'Close this ticket?', exact: true });
      await expect(confirm).toContainText(help);
      await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect(confirm).toHaveCount(0);
      await expect(close).toBeHidden();
      await expect(decision.getByText(help)).toHaveCount(0);
      const more = page.locator('.peek-actions').getByLabel('More actions');
      await more.click();
      await expect(close).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(close).toBeHidden();
      await expect(more).toBeFocused();
      if (state === 'merged') {
        for (const colorScheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme });
          // The working arc loops while its job runs. Wait for all finite transitions before measuring contrast.
          await page.waitForFunction(() => document.getAnimations().every(animation => animation.effect?.getTiming().iterations === Infinity || animation.playState !== 'running'));
          const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
          expect(results.violations).toEqual([]);
        }
      }
    });
  }

  test('a result names its pull request near the top, and links to it', async ({ page }) => {
    const { url, submitterToken } = await fixture();
    await mockRequest(page, 'pr-result', [job('with-pr', { changes, pull_request: { url: prLink, number: 3 } })]);
    await page.goto(url);
    await signIn(page, submitterToken);
    await page.locator('[data-thread-id="pr-result"]').click();
    const line = page.locator('.thread-result .decision-block');
    await expect(line).toHaveCount(1);
    await expect(line.getByRole('link', { name: 'Review changes, pull request #3' })).toHaveAttribute('href', prLink);
  });

  test('on a phone the pull request link is tall enough to tap', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const { url, submitterToken } = await fixture();
    await mockRequest(page, 'pr-result', [job('with-pr', { changes, pull_request: { url: prLink, number: 3 } })]);
    await page.goto(url);
    await signIn(page, submitterToken);
    await page.locator('[data-thread-id="pr-result"]').click();
    const link = page.locator('.thread-result .decision-block').getByRole('link', { name: 'Review changes, pull request #3' });
    await expect(link).toBeVisible();
    expect(Math.round((await link.boundingBox())?.height ?? 0)).toBeGreaterThanOrEqual(44);
  });

  test('a result without GitHub offers the change as a zip', async ({ page }) => {
    const { url, submitterToken } = await fixture();
    await mockRequest(page, 'zip-result', [job('zip', { changes, download: true })]);
    await page.goto(url);
    await signIn(page, submitterToken);
    await page.locator('[data-thread-id="zip-result"]').click();
    await expect(page.getByRole('link', { name: 'Download the changed files (.zip)', exact: true })).toBeVisible();
  });

  test('a result with no change says so, and nothing about delivery', async ({ page }) => {
    const { url, submitterToken } = await fixture();
    await mockRequest(page, 'no-change', [job('none', { reply: 'Nothing needed to change.' })]);
    await page.goto(url);
    await signIn(page, submitterToken);
    await page.locator('[data-thread-id="no-change"]').click();
    await expect(page.locator('.thread-result').getByRole('heading', { level: 2 })).toBeVisible();
    await expect(page.locator('.thread-result .status')).toHaveText('Done');
    await expect(page.locator('.decision-block .outcome-sentence')).toHaveText('No files were changed.');
    await expect(page.locator('.decision-block a')).toHaveCount(0);
  });

  test('a finished card links to its pull request, or says where the change went', async ({ page }) => {
    const { url, submitterToken } = await fixture();
    const finished = (id: string, title: string, extra: object) => ({ id, title, status: 'done', created_at: now, updated_at: now, completed_at: now, ...extra });
    await page.route(threadsPage, (route: Route) => route.fulfill({ json: { threads: [
      finished('card-pr', 'Ship the footer', { pull_request: { url: prLink, number: 3 } }),
      finished('card-zip', 'Fix the header', { delivery: 'download' }),
      finished('card-folder', 'Tidy the styles', { delivery: 'folder' }),
      finished('card-unsafe', 'Fix the links', { pull_request: { url: 'javascript:alert(1)', number: 4 } }),
      finished('card-none', 'Tidy the notes', {}),
    ] } }));
    await page.goto(url);
    await signIn(page, submitterToken);
    const lane = page.locator('section[data-lane="done"]');
    const card = (id: string) => lane.locator('article.ticket', { has: page.locator(`[data-thread-id="${id}"]`) });
    await card('card-pr').hover();
    await card('card-pr').getByRole('button', { name: 'More', exact: true }).click();
    const link = page.getByRole('menuitem', { name: 'Pull request #3', exact: true });
    await expect(link).toHaveAttribute('href', prLink);
    await expect(link).toHaveAttribute('target', '_blank');
    await expect(link).toHaveAttribute('rel', 'noreferrer noopener');
    await page.keyboard.press('Escape');
    await expect(link).toBeHidden();
    await expect(card('card-zip').getByRole('img', { name: 'Ready to download' })).toBeVisible();
    await expect(card('card-zip').getByRole('link')).toHaveCount(0);
    await expect(card('card-folder').getByRole('img', { name: 'Changes saved on your Factory server' })).toBeVisible();
    await card('card-unsafe').hover();
    await expect(card('card-unsafe').getByRole('link')).toHaveCount(0);
    await card('card-unsafe').getByRole('button', { name: 'More', exact: true }).click();
    const menu = page.getByRole('menu', { name: 'Card' });
    await expect(menu).toBeVisible();
    await expect(menu.locator('a')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(card('card-none')).toBeVisible();
    await expect(card('card-none').getByRole('link')).toHaveCount(0);
    await expect(card('card-none').locator('.ticket-delivery')).toHaveCount(0);
  });

  test('on a phone, a long URL wraps under a single row of review actions', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const { url, token } = await fixture();
    const reply = 'https://example.org/' + 'preview'.repeat(50);
    await mockRequest(page, 'wide', [job('with-pr', { pull_request: { url: prLink, number: 3 }, download: true, reply })], false);
    await page.goto(url);
    await signIn(page, token);
    await page.locator('[data-thread-id="wide"]').click();
    const sheet = page.getByRole('dialog', { name: 'Ticket review' });
    await expect(sheet.locator('.task-reply')).toContainText(reply);
    expect(await sheet.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    const centers = await sheet.locator('.decision-actions > :not(.close-options)').evaluateAll(items => items.map(item => {
      const rect = item.getBoundingClientRect();
      return Math.round(rect.y + rect.height / 2);
    }));
    expect(centers).toHaveLength(2);
    await expect(sheet.locator('.comment-composer').getByRole('button', { name: 'Send back' })).toBeVisible();
    expect(new Set(centers).size).toBe(1);
  });

  test('on a 360px phone the card pull request link is tall enough to tap', async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 740 });
    const { url, submitterToken } = await fixture();
    await page.route(threadsPage, (route: Route) => route.fulfill({ json: { threads: [
      { id: 'card-pr', title: 'Ship the footer', status: 'done', created_at: now, updated_at: now, completed_at: now, pull_request: { url: prLink, number: 3 } },
    ] } }));
    await page.goto(url);
    await signIn(page, submitterToken);
    await page.locator('[data-thread-id="card-pr"]').focus();
    const link = page.locator('section[data-lane="done"]').getByRole('link', { name: 'Pull request #3', exact: true });
    await expect(link).toBeVisible();
    expect((await link.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
    const widths = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
    expect(widths.scroll).toBeLessThanOrEqual(widths.inner);
  });

  test('the weekly digest says Pull request #N on a finished request, and Copy as text keeps it', async ({ page }) => {
    const { url, submitterToken } = await fixture();
    const week = {
      truncated: false, week_start: '2026-12-07', week_end: '2026-12-14', previous_week_start: '2026-11-30',
      next_week_start: '2026-12-14', current_week_start: '2026-12-07', timezone: 'UTC',
      counts: { finished: 2, needs_attention: 0, in_progress: 0, waiting: 0 },
      finished: [
        { id: 'digest-pr', status: 'done', created_at: now, finished_at: now, title: 'Ship the footer', project: 'site', pull_request: { url: prLink, number: 3 } },
        { id: 'digest-none', status: 'done', created_at: now, finished_at: now, title: 'Tidy the notes', project: 'site' },
      ],
      needs_attention: [], in_progress: [], waiting: [],
    };
    await page.route('**/ui/api/v1/digest**', (route: Route) => route.fulfill({ json: week }));
    await page.goto(url);
    await signIn(page, submitterToken);
    await visitPage(page, 'This week');
    await expect(page.getByRole('region', { name: 'Weekly summary' })).toBeVisible();
    const finished = page.locator('#digest-finished').locator('..');
    await expect(finished.getByRole('link', { name: 'Pull request #3' })).toHaveAttribute('href', prLink);
    await expect(finished.getByRole('link', { name: /^Pull request #/ })).toHaveCount(1);
    await page.getByRole('button', { name: 'Copy as text', exact: true }).click();
    const copied = await page.evaluate(() => navigator.clipboard.readText());
    expect(copied).toContain(`Pull request #3 ${prLink}`);
    expect(copied.split('\n').find((line) => line.includes('Tidy the notes'))).not.toContain('Pull request #');
  });
});
