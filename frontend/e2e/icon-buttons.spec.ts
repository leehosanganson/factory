import { expect, reopen, test, type Locator, type Page } from './fixture.js';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

async function board(page: Page) {
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  const created = '2026-12-10T09:00:00Z';
  const thread = { id: 'menu', title: 'Update the spring menu', project: 'fixture', mine: true, status: 'done', created_at: created, updated_at: created };
  const job = { id: 'menu-job', status: 'succeeded', created_at: created, updated_at: created, specification: { repository: 'fixture', task: thread.title }, reply: 'Updated the lunch specials and added the new desserts.' };
  await page.route('**/ui/api/v1/threads?*', route => route.fulfill({ json: { threads: [thread], has_more: false } }));
  await page.route('**/ui/api/v1/threads/menu', route => route.fulfill({ json: { thread, jobs: [job], read_only: false } }));
  const note = { file: 'plan.md', title: 'Menu planning', hash: 'a'.repeat(64), updated_at: created };
  await page.route('**/ui/api/v1/folder/notebooks**', route => route.fulfill({ json: { notebooks: [{ name: 'cafe', title: 'Spring at the cafe' }], pages: [note], page: note, content: '# Menu planning\n\n## Lunch specials\n\n- Garden salad\n- Pea and mint soup\n- Lemon tart' } }));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('[data-thread-id="menu"]')).toBeVisible();
}

// The browser can report 31.99998 for a 32px box.
const hundredths = (value: number) => Math.round(value * 100) / 100;

// On a computer a page header is compact: its icons are 30px, everywhere else at least the given size.
async function checkControls(page: Page, size: number) {
  for (const control of await page.locator('button:visible, a[role=button]:visible, a.icon-action:visible').all()) {
    await expect(control).toHaveAccessibleName(/\S/);
  }
  // Read all at once: New project comes later than the rest, and moves the others along in the list.
  const controls = await page.locator('.icon-action:visible').evaluateAll(nodes => nodes.map(node => {
    const { width, height } = node.getBoundingClientRect();
    return { name: node.getAttribute('aria-label'), width, height, inHead: !!node.closest('.page-head') };
  }));
  expect(controls.length).toBeGreaterThan(0);
  for (const { name, width, height, inHead } of controls) {
    const least = size === 32 && inHead ? 30 : size;
    expect(hundredths(width), `width of ${name}`).toBeGreaterThanOrEqual(least);
    expect(hundredths(height), `height of ${name}`).toBeGreaterThanOrEqual(least);
  }
}

async function checkFocusHint(page: Page, control: Locator, name: string) {
  await expect(control).toHaveAccessibleName(name);
  await control.focus();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Shift+Tab');
  await expect(control).toBeFocused();
  const hint = control.locator('.icon-hint');
  await expect(hint).toBeVisible();
  await expect(hint).toHaveText(name);
}

for (const width of [390, 1280]) {
  test(`named controls and icon targets at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await board(page);
    const size = width === 390 ? 44 : 32;
    await checkControls(page, size);
    await page.locator('[data-thread-id="menu"]').click();
    await expect(page.getByRole('button', { name: 'Send back' })).toBeVisible();
    await expect(page.locator('.request-peek')).toHaveCSS('translate', 'none');
    await checkControls(page, size);
    await checkFocusHint(page, page.locator('.peek-actions a'), 'Open full page');
    await page.evaluate(() => { location.hash = '#notebook/cafe/plan.md'; });
    await checkFocusHint(page, page.getByRole('button', { name: 'Page options', exact: true }), 'Page options');
    await checkControls(page, size);
    await page.evaluate(() => { location.hash = '#harness'; });
    await expect(page.getByRole('heading', { name: 'AI model', exact: true })).toBeVisible();
    await checkControls(page, size);
  });
}

test('Refresh shows the same hint on hover and keyboard focus', async ({ page }) => {
  await board(page);
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
  const hint = refresh.locator('.icon-hint');
  await expect(hint).toBeHidden();
  await refresh.hover();
  await expect(hint).toBeHidden();
  await expect(hint).toBeVisible();
  await expect(hint).toHaveText('Refresh');
  await page.mouse.move(0, 0);
  await expect(hint).toBeHidden();
  await checkFocusHint(page, refresh, 'Refresh');
  await page.keyboard.press('Escape');
  await expect(hint).toBeHidden();
  await checkFocusHint(page, refresh, 'Refresh');
  await page.setViewportSize({ width: 1000, height: 700 });
  await expect(hint, 'the button moves, so its hint goes').toBeHidden();
  await expect(refresh).toHaveAccessibleName('Refresh');
});

test('a hint does not open when its button slides under a still mouse', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 844 });
  await board(page);
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
  const box = (await refresh.boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2 + 200);
  await refresh.evaluate(element => { element.style.translate = '0 200px'; });
  await expect.poll(() => refresh.evaluate(element => element.matches(':hover'))).toBe(true);
  await page.waitForTimeout(700);
  await expect(refresh.locator('.icon-hint')).toBeHidden();
  await page.mouse.move(box.x + box.width / 2 - 2, box.y + box.height / 2 + 200);
  await expect(refresh.locator('.icon-hint')).toBeVisible();
});

test.describe('touch controls', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });

  test('Refresh skips hover hints but keeps keyboard hints', async ({ page }) => {
    await board(page);
    const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
    await page.clock.install();
    await refresh.hover();
    await page.clock.runFor(500);
    await expect(refresh.locator('.icon-hint')).toBeHidden();
    await checkFocusHint(page, refresh, 'Refresh');
  });
});

test('Escape closes draft actions and returns focus to More', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await board(page);
  await page.evaluate(() => sessionStorage.setItem('factory.drafts.v1', JSON.stringify([{ key: 'draft', requestKey: 'draft', request: { task: 'Add a vegan lunch option', repository: 'fixture' } }])));
  await reopen(page);
  await page.locator('.drafts-tray summary').click();
  const more = page.locator('.draft-ticket').getByRole('button', { name: 'More', exact: true });
  await more.click();
  const edit = page.getByRole('button', { name: 'Edit', exact: true });
  await expect(edit).toBeVisible();
  await checkControls(page, 44);
  await page.keyboard.press('Tab');
  await expect(edit).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(edit).toBeHidden();
  await expect(more).toBeFocused();
  await expect(more).toHaveAttribute('aria-expanded', 'false');
});
