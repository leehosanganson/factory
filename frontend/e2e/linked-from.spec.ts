import { expect, test } from './fixture.js';
import { shortReads, ticketEvents } from './link-events.js';
import { openEditor, title } from './editor-page.js';
import { openReview, review } from './review-mock.js';

test('a note drops legacy links and the outline count after access loss', async ({ page }) => {
  await openEditor(page, '## Work');
  await page.route('**/pages/plan.md', route => route.fulfill({ json: { page: { file: 'plan.md', title: 'Renovation plan', asset_id: 'A-7' }, content: title + '## Work' } }));
  await page.route('**/ui/api/v1/assets?linked_from=A-7', route => route.fulfill({ status: 404 }));
  let denied = false;
  await page.route('**/pages/plan.md/links', route => denied ? route.fulfill({ status: 404 }) : route.fulfill({ json: { links: [{ file: 'budget.md', title: 'Budget', snippet: 'Plan' }] } }));
  await page.reload();
  const linked = page.getByRole('region', { name: 'Linked from' });
  await expect(linked).toContainText('Budget');
  await expect(page.locator('.outline-links')).toHaveCount(1);
  await page.evaluate(() => window.dispatchEvent(new Event('blur')));
  denied = true;
  await page.clock.setFixedTime(Date.now() + 61000);
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(linked).toHaveCount(0);
  await expect(page.locator('.outline-links')).toHaveCount(0);
});

const source = { asset_id: 'A-42', project: 'site', kind: 'page', file: 'plan.md', title: 'Release plan', type: 'decision' };
const thread = { asset_id: 'A-7', status: 'todo', task: 'Say hello\nWelcome new readers.' };

test('link refresh finishes a slow read and combines changes', async ({ page }) => {
  await ticketEvents(page);
  let reads = 0;
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/assets?linked_from=A-7', async route => {
    const n = ++reads;
    if (n === 2) await wait;
    await route.fulfill({ json: { assets: [{ ...source, title: 'Plan ' + n }] } });
  });
  await openReview(page, { thread, jobs: [] });
  const linked = review(page).getByRole('region', { name: 'Linked from' });
  await expect(linked).toContainText('Plan 1');
  const change = () => page.evaluate(() => window.dispatchEvent(new Event('change-ticket')));
  await change();
  await expect.poll(() => reads).toBe(2);
  for (let i = 0; i < 3; i++) { await change(); await page.waitForTimeout(350); }
  expect(reads).toBe(2);
  release();
  await expect(linked).toContainText('Plan 3');
});

test('steady news reads the links at most every three seconds', async ({ page }) => {
  await ticketEvents(page);
  const reads: number[] = [];
  await page.route('**/ui/api/v1/assets?linked_from=A-7', route => {
    reads.push(performance.now());
    return route.fulfill({ json: { assets: [{ ...source, title: 'Plan ' + reads.length }] } });
  });
  await openReview(page, { thread, jobs: [] });
  await expect(review(page).getByRole('region', { name: 'Linked from' })).toContainText('Plan 1');
  await page.waitForTimeout(3100);
  // The first news after a quiet time is read at once.
  await page.evaluate(() => { window.dispatchEvent(new Event('change-ticket')); });
  await expect.poll(() => reads.length, { timeout: 1500 }).toBe(2);
  await page.evaluate(() => {
    const steady = window.setInterval(() => window.dispatchEvent(new Event('change-ticket')), 100);
    window.setTimeout(() => window.clearInterval(steady), 5000);
  });
  await page.waitForTimeout(9000);
  expect(reads).toHaveLength(4);
  expect(reads[2]! - reads[1]!).toBeGreaterThan(2900);
  expect(reads[3]! - reads[2]!).toBeGreaterThan(2900);
});

test('a link read that never answers gives way to the next news', async ({ page }) => {
  await shortReads(page);
  await ticketEvents(page);
  let reads = 0;
  await page.route('**/ui/api/v1/assets?linked_from=A-7', route => ++reads === 1 ? undefined : route.fulfill({ json: { assets: [source] } }));
  await openReview(page, { thread, jobs: [] });
  await expect.poll(() => reads).toBe(1);
  await page.evaluate(() => window.dispatchEvent(new Event('change-ticket')));
  await expect(review(page).getByRole('region', { name: 'Linked from' })).toContainText('Release plan', { timeout: 10000 });
  expect(reads).toBe(2);
});

test('ticket links refresh on live changes but not a quick return', async ({ page }) => {
  let reads = 0;
  await ticketEvents(page);
  await page.route('**/ui/api/v1/assets?linked_from=A-7', route => route.fulfill({ json: { assets: [{ ...source, title: 'Plan ' + ++reads }], incomplete: false } }));
  await openReview(page, { thread, jobs: [] });
  const linked = review(page).getByRole('region', { name: 'Linked from' });
  await expect(linked).toContainText('Plan 1');
  await page.evaluate(() => { window.dispatchEvent(new Event('blur')); window.dispatchEvent(new Event('focus')); });
  await page.waitForTimeout(350);
  expect(reads).toBe(1);
  await page.evaluate(() => window.dispatchEvent(new Event('change-ticket')));
  await expect(linked).toContainText('Plan 2');
  await page.evaluate(() => window.dispatchEvent(new Event('reconnect')));
  await expect(linked).toContainText('Plan 3');
});

test('Linked from shows the source once and opens it by keyboard', async ({ page }) => {
  await page.route('**/ui/api/v1/assets?linked_from=A-7', route => route.fulfill({ json: { assets: [source], incomplete: false } }));
  await openReview(page, { thread, jobs: [] });
  const linked = review(page).getByRole('region', { name: 'Linked from' });
  const pictures = process.env.LINK_PICTURES;
  if (pictures) {
    if (!pictures.endsWith('before')) await expect(linked).toBeVisible();
    for (const [width, height] of [[390, 844], [820, 1180], [1180, 820], [1440, 900]]) {
      await page.setViewportSize({ width, height });
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        await page.screenshot({ path: `${pictures}-${width}-${colorScheme}.png`, animations: 'disabled' });
      }
    }
  }
  const link = linked.getByRole('link', { name: /Decision.*Release plan.*A-42/i });
  await expect(link).toHaveAttribute('href', '#notebook/site/plan.md');
  await link.press('Enter');
  await expect(page).toHaveURL(/#notebook\/site\/plan.md/);
});

test('Linked from folds a hundred rows and clears them on access loss', async ({ page }) => {
  let denied = false;
  const assets = Array.from({ length: 100 }, (_, i) => ({ ...source, title: '樹'.repeat(120), file: `${i}.md`, asset_id: `A-${100 + i}` }));
  await page.route('**/ui/api/v1/assets?linked_from=A-7', route => denied ? route.fulfill({ status: 404 }) : route.fulfill({ json: { assets, incomplete: true } }));
  await page.setViewportSize({ width: 390, height: 844 });
  await openReview(page, { thread, jobs: [] });
  const linked = review(page).getByRole('region', { name: 'Linked from' });
  await expect(linked.getByRole('link')).toHaveCount(5);
  await expect(review(page)).toContainText('Some links may be missing');
  await linked.getByRole('button', { name: 'Show 95 more' }).press('Enter');
  await expect(linked.getByRole('link')).toHaveCount(100);
  await linked.getByRole('link').first().focus();
  expect(await linked.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true);
  await page.evaluate(() => window.dispatchEvent(new Event('blur')));
  denied = true;
  await page.clock.setFixedTime(Date.now() + 61000);
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(linked).toHaveCount(0);
});
