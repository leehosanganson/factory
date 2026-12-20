import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from './fixture.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function signIn(page: Page) {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('#requests-title')).toBeVisible();
}

const threads = '**/ui/api/v1/threads?limit=50';
const notices = '**/ui/api/v1/notifications?limit=50';
const created = '2026-12-10T09:00:00Z';
const row = { id: 'article', title: 'Review the article', mine: true, project: 'fixture', status: 'in_progress', created_at: created, updated_at: created };

for (const [title, path] of [['Requests', threads], ['Inbox', notices], ['Notebooks', '**/ui/api/v1/folder/notebooks']]) {
  test(`${title} waits 300ms for static loading rows, then offers retry on failure`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    let release!: () => void;
    const held = new Promise<void>(resolve => { release = resolve; });
    let failed = false;
    if (title === 'Notebooks') await page.route('**/ui/api/v1/folder/notebooks/working**', route => route.fulfill({ json: { hand_offs: [] } }));
    await page.route(path, async route => {
      if (failed) return route.fulfill({ json: { threads: [], notifications: [], notebooks: [] } });
      await held;
      failed = true;
      return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'List unavailable.' } } });
    });
    await signIn(page);
    if (title !== 'Requests') await page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: title, exact: true }).click();
    const rows = page.locator(`[data-page="${title.toLowerCase()}"] .loading-rows`).first();
    await expect(rows).toBeAttached();
    // Seek the reveal to either side of the threshold without depending on runner speed.
    expect(await rows.evaluate(element => {
      const [animation] = element.getAnimations();
      animation.pause();
      return [299, 301].map(time => {
        animation.currentTime = time;
        return getComputedStyle(element).visibility;
      });
    })).toEqual(['hidden', 'visible']);
    await expect(rows.locator('span').first()).toHaveCSS('animation-name', 'none');
    release();
    const error = page.locator('.list-error');
    await expect(error).toBeVisible();
    if (title === 'Requests') await expect(page.locator('.all-clear')).toHaveCount(0);
    await error.getByRole('button', { name: 'Try again' }).click();
    await expect(error).toHaveCount(0);
    await expect(page.getByText(({ Requests: 'No requests yet.', Inbox: 'No finished requests yet.', Notebooks: 'No notebooks yet.' } as Record<string, string>)[title], { exact: true })).toBeVisible();
    if (title === 'Requests') {
      await page.locator('.empty-requests').getByRole('button', { name: 'New request' }).click();
      await expect(page.getByRole('dialog', { name: 'New request' }).getByLabel('Task', { exact: true })).toBeFocused();
    }
  });
}

for (const colorScheme of ['light', 'dark'] as const) {
  test(`counts and helper text meet AA, and phone navigation tracks Inbox in ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme, reducedMotion: 'no-preference' });
    await page.route(threads, route => route.fulfill({ json: { threads: [row] } }));
    await page.route(notices, route => route.fulfill({ json: { notifications: [{ id: 1, thread_id: row.id, status: 'done', created_at: created }] } }));
    await signIn(page);
    await expect(page.locator('.sidebar .count-badge')).toHaveCount(2);
    await expect(page.locator('.lane-count').first()).toBeVisible();
    const ratios = await page.locator('.lane-count, .count-badge, .page-subtitle, .job-meta').evaluateAll(elements => {
      const luminance = (value: string) => value.match(/\d+/g)!.slice(0, 3).map(n => {
        const v = Number(n) / 255;
        return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
      }).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
      return elements.map(element => {
        let surface = element;
        while (getComputedStyle(surface).backgroundColor === 'rgba(0, 0, 0, 0)') surface = surface.parentElement!;
        const a = luminance(getComputedStyle(element).color);
        const b = luminance(getComputedStyle(surface).backgroundColor);
        return (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
      });
    });
    expect(Math.min(...ratios)).toBeGreaterThanOrEqual(4.5);
    await page.setViewportSize({ width: 390, height: 844 });
    const nav = page.getByRole('navigation', { name: 'Quick navigation' });
    const buttons = nav.locator('a, button');
    await expect(buttons).toHaveText(['Requests', 'Inbox', 'Notebooks', 'New', 'More']);
    for (const target of await buttons.all()) {
      const box = (await target.boundingBox())!;
      expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
      await expect(target).toBeInViewport({ ratio: 1 });
    }
    const more = nav.getByRole('button', { name: 'More' });
    await expect(more).not.toHaveCSS('transition-duration', '0s');
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await expect(more).toHaveCSS('transition-duration', '0s');
    await more.click();
    await expect(page.locator('.menu-drawer')).toHaveCSS('animation-name', 'none');
    await page.keyboard.press('Escape');
    const current = nav.locator('[aria-current="page"]');
    await expect(current).toHaveText('Requests');
    await expect(nav.locator('.count-badge')).toBeVisible();
    await nav.getByRole('link', { name: 'Inbox' }).click();
    await expect(current).toHaveText('Inbox');
    await expect(page.getByRole('button', { name: row.title })).toBeVisible();
    await expect(nav.locator('.count-badge')).toHaveCount(0);
    await nav.getByRole('link', { name: 'Notebooks' }).click();
    await expect(current).toHaveText('Notebooks');
  });
}
