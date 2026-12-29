import { readFile } from 'node:fs/promises';
import { visitPage } from './navigation.js';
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

for (const [title, path] of [['Board', threads], ['Inbox', notices]]) {
  test(`${title} waits 300ms for static loading rows, then offers retry on failure`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    if (title === 'Board') {
      await page.setViewportSize({ width: 390, height: 844 });
      await page.route(notices, route => route.fulfill({ json: { notifications: [] } }));
      await page.route('**/ui/api/v1/templates', route => route.fulfill({ json: { templates: [] } }));
    }
    let release!: () => void;
    const held = new Promise<void>(resolve => { release = resolve; });
    let failed = false;
    await page.route(path, async route => {
      if (failed) return route.fulfill({ json: { threads: [], notifications: [], notebooks: [] } });
      await held;
      failed = true;
      return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'List unavailable.' } } });
    });
    await signIn(page);
    if (title !== 'Board') await visitPage(page, title);
    const rows = page.locator(`[data-page="${title === 'Board' ? 'requests' : title.toLowerCase()}"] .loading-rows`).first();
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
    const extras = page.locator('.request-templates-panel, #inbox-title');
    const scope = page.getByRole('group', { name: 'Which tickets to show' });
    const position = title === 'Board' ? await scope.boundingBox() : null;
    if (title === 'Board') await expect(extras).toHaveCount(0);
    release();
    const error = page.locator('.list-error');
    await expect(error).toBeVisible();
    if (title === 'Board') {
      await expect(page.locator('.all-clear')).toHaveCount(0);
      await expect(extras).toHaveCount(0);
      expect((await scope.boundingBox())!.y).toBe(position!.y);
    }
    await error.getByRole('button', { name: 'Try again' }).click();
    await expect(error).toHaveCount(0);
    const empty: Record<string, string> = { Inbox: 'All caught up' };
    await expect(title === 'Board' ? page.locator('.request-path') : page.getByText(empty[title], { exact: true })).toBeVisible();
    if (title === 'Board') {
      await expect(extras).toHaveCount(0);
      expect((await scope.boundingBox())!.y).toBe(position!.y);
      await page.locator('.empty-requests').getByRole('button', { name: 'New ticket' }).click();
      await expect(page.getByRole('dialog', { name: 'New ticket' }).getByLabel('Ticket title', { exact: true })).toBeFocused();
    }
  });
}

test('Inbox counts grouped comments once and opens the request discussion', async ({ page }) => {
  const notification = { id: 7, thread_id: row.id, status: 'comment', count: 2, created_at: created };
  await page.route(threads, route => route.fulfill({ json: { threads: [row] } }));
  await page.route(notices, route => route.fulfill({ json: { notifications: [notification] } }));
  await page.route('**/threads/article', route => route.fulfill({ json: { thread: row, jobs: [] } }));
  await page.route('**/threads/article/entries?*', route => route.fulfill({ json: { entries: [
    { id: 'note', author: 'Alice', author_kind: 'person', kind: 'comment', body: 'Check the introduction', created_at: created, delivery: 'none' },
    { id: 'reply', author: 'mira', author_name: 'Mira Chen', author_kind: 'person', kind: 'comment', body: 'Done, thanks', created_at: created, delivery: 'none' },
  ], has_more: false } }));
  await signIn(page);
  const inbox = page.getByRole('navigation', { name: 'Pages' }).getByRole('link', { name: 'Inbox' });
  await expect(inbox).toHaveAccessibleDescription('1 unread');
  await inbox.click();
  await expect(inbox).toHaveAccessibleDescription('1 unread');
  // The mark says these are comments, and the row says how many.
  await expect(page.locator('.notice-row .row-mark')).toHaveAttribute('title', '2 new comments');
  await expect(page.locator('.notice-row .notice-ask')).toHaveText('2 new comments');
  await page.getByRole('button', { name: '2 new comments on Review the article' }).click();
  await expect(page.getByText('Check the introduction')).toBeVisible();
  // Comment faces show the same two letters as the faces on cards, and the letters fit the circle.
  const faces = page.locator('.comment-avatar');
  await expect(faces).toHaveText(['MC', 'AE']);
  for (const face of await faces.all()) expect(await face.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
});

test('Inbox remembers the highest seen notice after reload until a newer one arrives', async ({ page }) => {
  const notifications = [7, 4].map(id => ({ id, thread_id: row.id, status: 'done', created_at: created }));
  await page.route(threads, route => route.fulfill({ json: { threads: [row] } }));
  await page.route(notices, route => route.fulfill({ json: { notifications } }));
  await signIn(page);
  const nav = page.getByRole('navigation', { name: 'Pages' });
  const badge = nav.locator('.count-badge');
  await expect(badge).toHaveAttribute('data-count', '1');
  await nav.getByRole('link', { name: 'Inbox' }).click();
  await expect(badge).toHaveAttribute('data-count', '1');
  await nav.getByRole('link', { name: 'Board' }).click();
  await expect(page.locator('#requests-title')).toBeVisible();
  const loaded = page.waitForResponse(notices);
  await page.reload();
  await loaded;
  await expect(page.locator('.request-card')).toHaveCount(1);
  await expect(badge).toHaveCount(0);
  notifications.unshift({ ...notifications[0], id: 8 });
  await page.reload();
  await expect(badge).toHaveAttribute('data-count', '1');
});

test('the last phone card scrolls fully above the bottom bar', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const cards = Array.from({ length: 18 }, (_, i) => ({ ...row, id: String(i) }));
  await page.route(threads, route => route.fulfill({ json: { threads: cards } }));
  await page.route(notices, route => route.fulfill({ json: { notifications: [] } }));
  await page.route('**/ui/api/v1/templates', route => route.fulfill({ status: 404 }));
  await signIn(page);
  await expect(page.locator('.request-card')).toHaveCount(cards.length);
  const last = page.locator('.request-card').last();
  await expect(last).not.toBeInViewport();
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  await expect(last).toBeInViewport({ ratio: 1 });
  const card = (await last.boundingBox())!;
  const bar = (await page.getByRole('navigation', { name: 'Quick navigation' }).boundingBox())!;
  expect(card.y + card.height).toBeLessThan(bar.y);
  await expect(page.locator('.request-templates-panel, #inbox-title')).toHaveCount(0);
});

// contrast is the WCAG ratio of two computed colours, as rgb(), rgba() or color(srgb ... / alpha). A translucent first colour is composited over the opaque second one, as the reader sees it.
function contrast(one: string, two: string) {
  const parse = (value: string) => {
    const numbers = value.match(/[\d.]+/g)!.map(Number);
    const channels = value.startsWith('color(') ? numbers.slice(0, 3) : numbers.slice(0, 3).map(n => n / 255);
    return { channels, alpha: numbers.length > 3 ? numbers[3] : 1 };
  };
  const back = parse(two).channels;
  const front = parse(one);
  const seen = front.channels.map((v, i) => v * front.alpha + back[i] * (1 - front.alpha));
  const luminance = (channels: number[]) => channels.map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
  const [a, b] = [luminance(seen), luminance(back)];
  return (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
}

test('on a phone in light mode the loading rows show, Refresh is a plain icon and New reads as an action', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.emulateMedia({ colorScheme: 'light' });
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route(threads, async route => { await held; return route.fulfill({ json: { threads: [row] } }); });
  await page.route(notices, route => route.fulfill({ json: { notifications: [] } }));
  await signIn(page);
  const rows = page.locator('[data-page="requests"] .loading-rows');
  await expect(rows).toBeVisible();
  const [block, paper] = await rows.locator('span').first().evaluate(element => [getComputedStyle(element, '::before').backgroundColor, getComputedStyle(document.body).backgroundColor]);
  expect(contrast(block, paper)).toBeGreaterThanOrEqual(1.3);
  release();
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
  await expect(refresh).toBeVisible();
  await expect(refresh).toHaveCSS('border-top-width', '0px');
  await expect(refresh).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const ink = await refresh.locator('svg').evaluate(element => getComputedStyle(element).color);
  expect(contrast(ink, paper)).toBeGreaterThanOrEqual(3);
  const box = (await refresh.boundingBox())!;
  expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
  // New is the bar's one accent icon, so it reads as an action rather than a place.
  const tile = page.getByRole('navigation', { name: 'Quick navigation' }).getByRole('button', { name: 'New ticket' });
  const [fill, word] = await tile.evaluate(element => [getComputedStyle(element.closest('.phone-bar')!).backgroundColor, getComputedStyle(element).color]);
  expect(contrast(fill, word)).toBeGreaterThanOrEqual(4.5);
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`disabled buttons recede but stay legible and the file count sits beside the pull request in ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    const prLink = 'https://github.com/example/site/pull/3';
    const done = { ...row, id: 'shipped', title: 'Ship the footer', status: 'done', pull_request: { url: prLink, number: 3 } };
    await page.route(threads, route => route.fulfill({ json: { threads: [done] } }));
    await page.route(notices, route => route.fulfill({ json: { notifications: [] } }));
    await page.route('**/ui/api/v1/threads/shipped', route => route.fulfill({ json: { thread: done, jobs: [{ id: 'job-1', status: 'succeeded', created_at: created, updated_at: created, changes: [{ path: 'footer.html', added: 1, deleted: 1 }], pull_request: { url: prLink, number: 3 } }] } }));
    await signIn(page);
    await page.locator('[data-thread-id="shipped"]').click();
    const decision = page.locator('.decision-actions');
    await expect(decision.locator('.file-total')).toHaveText('1 file');
    await expect(decision.getByRole('link', { name: /pull request #3/ })).toBeVisible();
    const disabled = page.locator('.thread-review button:disabled').filter({ visible: true });
    await expect(disabled.first()).toBeVisible();
    const looks = await disabled.evaluateAll(elements => elements.map(element => {
      let surface: Element = element;
      while (getComputedStyle(surface).backgroundColor === 'rgba(0, 0, 0, 0)') surface = surface.parentElement!;
      const probe = element.parentElement!.appendChild(document.createElement('span'));
      probe.style.color = 'var(--muted)';
      const muted = getComputedStyle(probe).color;
      probe.remove();
      const enabled = element.cloneNode(true) as HTMLButtonElement;
      enabled.disabled = false;
      element.after(enabled);
      const enabledColor = getComputedStyle(enabled).color;
      enabled.remove();
      return [getComputedStyle(element).opacity, getComputedStyle(element).color, getComputedStyle(surface).backgroundColor, muted, enabledColor];
    }));
    for (const [opacity, color, surface, muted, enabledColor] of looks) {
      expect(opacity).toBe('1');
      // Disabled controls are exempt from the 4.5:1 text rule; they fade to recede but keep at least 3:1, so the label is still legible.
      const seen = contrast(color, surface);
      expect(seen).toBeGreaterThanOrEqual(3);
      expect(seen).toBeLessThanOrEqual(contrast(muted, surface));
      expect(color).not.toBe(enabledColor);
    }
  });
}

for (const colorScheme of ['light', 'dark'] as const) {
  test(`counts and helper text meet AA, and phone navigation tracks Inbox in ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme, reducedMotion: 'no-preference' });
    await page.route(threads, route => route.fulfill({ json: { threads: [row] } }));
    await page.route(notices, route => route.fulfill({ json: { notifications: [{ id: 1, thread_id: row.id, status: 'done', created_at: created }] } }));
    await signIn(page);
    await expect(page.locator('.sidebar .count-badge')).toHaveCount(1);
    await expect(page.locator('.sidebar').getByRole('link', { name: 'Inbox' })).toHaveAccessibleDescription('1 unread');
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
    const buttons = nav.locator('a:visible, button:visible');
    await expect(buttons).toHaveCount(5);
    for (const [index, name] of ['Inbox', 'Board', 'New ticket', 'Assets', 'More'].entries()) await expect(buttons.nth(index)).toHaveAccessibleName(name);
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
    await expect(current).toHaveAccessibleName('Board');
    await expect(nav.locator('.count-badge')).toBeVisible();
    await nav.getByRole('link', { name: 'Inbox' }).click();
    await expect(current).toHaveAccessibleName('Inbox');
    await expect(page.getByRole('button', { name: row.title })).toBeVisible();
    await expect(nav.locator('.count-badge')).toBeVisible();
    await nav.getByRole('link', { name: 'Assets' }).click();
    await expect(nav.locator('.count-badge')).toHaveCount(0);
    await expect(current).toHaveAccessibleName('Assets');
  });
}

test('on a phone the Requests title keeps its place while loading, after an error and when empty', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  let calls = 0;
  await page.route(threads, async route => {
    calls++;
    if (calls === 1) { await held; return route.fulfill({ status: 500, json: { error: { code: 'internal', message: 'List unavailable.' } } }); }
    return route.fulfill({ json: { threads: [] } });
  });
  await signIn(page);
  const title = page.locator('[data-page="requests"] h1');
  await expect(page.locator('[data-page="requests"] .loading-rows')).toBeAttached();
  const loading = (await title.boundingBox())!.y;
  release();
  const error = page.locator('.list-error');
  await expect(error).toBeVisible();
  expect((await title.boundingBox())!.y).toBeCloseTo(loading, 0);
  await error.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.request-path')).toBeVisible();
  expect((await title.boundingBox())!.y).toBeCloseTo(loading, 0);
});
