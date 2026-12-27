import type { Locator, Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { openProjects, project, site } from './projects-mock.js';
import { event, mockCalendar } from './calendar-mock.js';
import { todoRow } from './tickets-mock.js';

async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(page.viewportSize()!.width);
}

async function touchTarget(control: Locator) {
  await expect(control).toBeVisible();
  const box = (await control.boundingBox())!;
  // A hundredth of a pixel is rounding in the measure, not a smaller target.
  expect(box.height).toBeGreaterThanOrEqual(43.99);
  expect(box.width).toBeGreaterThanOrEqual(43.99);
}

const sizes = [[744, 1050], [820, 1100], [1024, 1290], [1024, 690], [1080, 730], [1133, 665], [1180, 740], [1376, 950]];
for (const [width, height] of sizes) test.describe(`iPad ${width}x${height}`, () => {
  test.use({ viewport: { width, height }, hasTouch: true, isMobile: true });

  test('the board, navigation and project fit, and turning keeps a draft', async ({ page }) => {
    await mockCalendar(page);
    await openProjects(page, { address: '#workbench', projects: [project('p1', 'Bakery', ['bakery', 'suppliers', site]), project('p2', 'Market', ['market'])] });
    const nav = page.getByRole('complementary', { name: 'Workspace navigation' });
    const more = page.getByRole('navigation', { name: 'Quick navigation' }).getByRole('button', { name: 'More' });
    const navigate = async (name: string) => {
      if (width < 941) {
        await touchTarget(more);
        await more.tap();
      }
      const link = nav.getByRole('link', { name, exact: true });
      await touchTarget(link);
      await link.tap();
      await expect(page.getByRole('heading', { name: name === 'Calendar' ? /^Calendar, / : name, exact: true, level: 1 })).toBeVisible();
      await fits(page);
    };

    await expect(page.getByRole('button', { name: /Paint the stall/ })).toBeVisible();
    const lanes = page.locator('.ticket-lanes > section');
    const first = (await lanes.nth(0).boundingBox())!;
    const second = (await lanes.nth(1).boundingBox())!;
    expect(second.y).toBe(first.y);
    expect(second.x).toBeGreaterThanOrEqual(first.x + first.width);
    await touchTarget(page.getByRole('button', { name: 'Add to Todo' }));
    await fits(page);

    await navigate('Inbox');
    await navigate('Assets');
    await navigate('Calendar');
    await touchTarget(page.getByRole('button', { name: 'New event' }));
    await touchTarget(page.locator('.calendar-date').first());
    await navigate('Goals');
    await navigate('Schedules');
    await navigate('Bakery');
    const table = page.locator('.project-paper table');
    await expect(table).toBeVisible();
    expect(await table.evaluate(t => t.getBoundingClientRect().right <= t.closest('.project-paper')!.getBoundingClientRect().right)).toBe(true);
    const tickets = page.getByRole('region', { name: 'Open tickets' });
    const ticketBox = (await tickets.boundingBox())!;
    expect((await table.boundingBox())!.x).toBeGreaterThan(ticketBox.x + ticketBox.width);
    await page.getByRole('button', { name: 'Show canvas' }).tap();
    await expect(page.locator('.project-canvas')).toBeVisible();
    await fits(page);

    const create = page.getByRole('button', { name: 'New ticket', exact: true });
    await touchTarget(create);
    await create.tap();
    const title = page.getByLabel('Ticket title', { exact: true });
    await title.fill('Check opening hours');
    await page.setViewportSize(width < height ? { width: 1133, height: 665 } : { width: 744, height: 1050 });
    await expect(page.getByRole('dialog', { name: 'New ticket' })).toBeVisible();
    await expect(title).toHaveValue('Check opening hours');
    await fits(page);
  });
});

const sideways = [[1024, 690], [1133, 665], [1180, 740]];
for (const [width, height] of sideways) test.describe(`iPad sideways ${width}x${height}`, () => {
  test.use({ viewport: { width, height }, hasTouch: true, isMobile: true });

  test('every project, the finished work and the whole month stay inside the window', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2026-12-26T12:00:00Z'));
    await mockCalendar(page, { events: ['Set up the stall', 'Tasting', 'Pick up the cake'].map((name, index) => event(`e${index}`, name, `2026-12-10T${10 + index}:00`, `2026-12-10T${11 + index}:00`)) });
    const names = ['Bakery', 'Brand', 'Kitchen', 'Market'];
    await openProjects(page, { address: '#workbench', names: [...names.map(name => name.toLowerCase()), site], projects: names.map((name, index) => project(`p${index}`, name, index ? [name.toLowerCase()] : [name.toLowerCase(), site])) });
    const rows = [...Array.from({ length: 10 }, (_, index) => todoRow(`t${index}`, `Task ${index}`, { project: site, position: 100 - index })),
      ...Array.from({ length: 3 }, (_, index) => todoRow(`d${index}`, `Done ${index}`, { project: site, status: 'done', completed_at: '2026-12-26T10:00:00Z' }))];
    await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: rows, has_more: false } }));
    await page.reload();

    const projects = page.getByRole('complementary', { name: 'Workspace navigation' }).locator('.project-nav-list').first();
    await expect(projects.getByRole('link')).toHaveCount(4);
    expect(await projects.evaluate(list => list.scrollHeight <= list.clientHeight)).toBe(true);

    const done = page.locator('.done-lane .rows-toggle');
    await expect(done).toBeVisible();
    const toggle = (await done.boundingBox())!;
    expect(toggle.y + toggle.height).toBeLessThanOrEqual(height);

    await page.evaluate(() => { location.hash = '#calendar'; });
    const weeks = page.locator('.calendar-weeks');
    await expect(weeks).toBeVisible();
    const grid = (await weeks.boundingBox())!;
    expect(grid.y + grid.height).toBeLessThanOrEqual(height);
    expect(await page.evaluate(() => document.documentElement.scrollHeight)).toBeLessThanOrEqual(height);
    const cell = (await page.locator('.calendar-cell[data-day="2026-12-10"]').boundingBox())!;
    const inside = await page.locator('.calendar-bar').evaluateAll((bars, box) => bars.filter(bar => {
      const one = bar.getBoundingClientRect();
      return one.x >= box.x && one.right <= box.x + box.width + 1 && one.y >= box.y && one.bottom <= box.y + box.height;
    }).length, cell);
    expect(inside).toBeGreaterThanOrEqual(1);
  });
});

for (const [width, height] of [[744, 1050], [820, 1100]]) test.describe(`iPad upright ${width}x${height}`, () => {
  test.use({ viewport: { width, height }, hasTouch: true, isMobile: true });

  test('a tap opens no tooltip, also when the dialog it opened closes again', async ({ page }) => {
    await openProjects(page, { address: '#workbench', projects: [project('p1', 'Bakery', ['bakery'])] });
    const create = page.getByRole('button', { name: 'New ticket', exact: true });
    await create.tap();
    const dialog = page.getByRole('dialog', { name: 'New ticket' });
    await expect(dialog).toBeVisible();
    await dialog.getByRole('button', { name: 'Cancel' }).tap();
    await expect(dialog).toBeHidden();
    await page.waitForTimeout(600);
    await expect(page.locator('.icon-hint:popover-open')).toHaveCount(0);
  });
});
