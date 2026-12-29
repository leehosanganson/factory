import { expect, test } from './fixture.js';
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

test('ticket links refresh on live changes but not a quick return', async ({ page }) => {
  let reads = 0;
  await page.addInitScript(() => {
    const Native = window.EventSource;
    window.EventSource = class extends Native {
      constructor(url: string | URL) {
        super(url);
        if (String(url).endsWith('/threads/events')) window.addEventListener('change-ticket', () => this.dispatchEvent(new MessageEvent('threads', { data: '{"ids":["changed"]}' })));
      }
    };
  });
  await page.route('**/ui/api/v1/assets?linked_from=A-7', route => route.fulfill({ json: { assets: [{ ...source, title: 'Plan ' + ++reads }], incomplete: false } }));
  await openReview(page, { thread, jobs: [] });
  const linked = review(page).getByRole('region', { name: 'Linked from' });
  await expect(linked).toContainText('Plan 1');
  await page.evaluate(() => { window.dispatchEvent(new Event('blur')); window.dispatchEvent(new Event('focus')); });
  await page.waitForTimeout(350);
  expect(reads).toBe(1);
  await page.evaluate(() => window.dispatchEvent(new Event('change-ticket')));
  await expect(linked).toContainText('Plan 2');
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
