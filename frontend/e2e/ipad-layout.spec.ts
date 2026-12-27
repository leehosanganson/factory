import type { Locator, Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { openProjects, project, site } from './projects-mock.js';
import { event, mockCalendar } from './calendar-mock.js';
import { todoRow } from './tickets-mock.js';

async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(page.viewportSize()!.width);
}

async function separateTargets(area: Locator, minimum: number) {
  const problems = await area.locator('a:visible, button:visible').evaluateAll((controls, min) => {
    const boxes = controls.map(control => {
      const { left, right, top, bottom, height } = control.getBoundingClientRect();
      // Clip scrolled rows to the part a person can see.
      const clip = control.closest('.project-nav-list, .calendar-hours, .calendar-strip')?.getBoundingClientRect();
      return { name: control.getAttribute('aria-label') || control.textContent, left, right, height,
        top: Math.max(top, clip?.top ?? 0), bottom: Math.min(bottom, clip?.bottom ?? innerHeight) };
    }).filter(box => box.bottom > box.top);
    const errors: string[] = [];
    for (const [index, a] of boxes.entries()) {
      if (a.height < min - .01) errors.push(a.name + ' is only ' + a.height + 'px tall');
      for (const b of boxes.slice(index + 1)) {
        if (a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom) errors.push(a.name + ' overlaps ' + b.name);
      }
    }
    return errors;
  }, minimum);
  expect.soft(problems).toEqual([]);
}

async function touchTarget(control: Locator, height = 44) {
  await expect(control).toBeVisible();
  const box = (await control.boundingBox())!;
  // A hundredth of a pixel is rounding in the measure, not a smaller target.
  expect(box.height).toBeGreaterThanOrEqual(height - .01);
  expect(box.width).toBeGreaterThanOrEqual(43.99);
}

for (const [width, height] of [[812, 375], [932, 430]]) test.describe('phone sideways ' + width, () => {
  test.use({ viewport: { width, height }, hasTouch: true, isMobile: true });
  test('keeps bottom navigation and the pocket calendar', async ({ page }) => {
    await mockCalendar(page);
    await openProjects(page, { address: '#calendar', projects: [] });
    const bar = page.getByRole('navigation', { name: 'Quick navigation' });
    await expect(bar).toBeVisible();
    expect.soft((await bar.boundingBox())!.width).toBe(width);
    await expect(page.locator('.pocket-month')).toBeVisible();
    await fits(page);
  });
});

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
      await touchTarget(link, width >= 941 && height < 760 ? 40 : 44);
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

  test('projects stay reachable and calendar controls have separate targets', async ({ page }) => {
    // August spans six weeks, so each day gets the least space.
    await page.clock.setFixedTime(new Date('2026-08-10T12:00:00Z'));
    await mockCalendar(page, { events: ['Set up the stall', 'Tasting', 'Pick up the cake'].map((name, index) => event(`e${index}`, name, '2026-08-10T10:00', '2026-08-10T11:00')) });
    const names = ['Bakery', 'Brand', 'Kitchen', 'Market', 'Stall', 'Tea', 'Wine'];
    await openProjects(page, { address: '#workbench', names: [...names.map(name => name.toLowerCase()), site], projects: names.map((name, index) => project(`p${index}`, name, index ? [name.toLowerCase()] : [name.toLowerCase(), site])) });
    const rows = [...Array.from({ length: 10 }, (_, index) => todoRow(`t${index}`, `Task ${index}`, { project: site, position: 100 - index })),
      ...Array.from({ length: 3 }, (_, index) => todoRow(`d${index}`, `Done ${index}`, { project: site, status: 'done', completed_at: '2026-08-10T10:00:00Z' }))];
    await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: rows, has_more: false } }));
    await page.reload();

    const projects = page.getByRole('complementary', { name: 'Workspace navigation' }).locator('.project-nav-list').first();
    await expect(projects.getByRole('link')).toHaveCount(names.length);
    await expect(projects).toHaveAttribute('data-below', /./);
    await separateTargets(page.locator('.sidebar'), 40);
    await projects.getByRole('link').last().scrollIntoViewIfNeeded();
    await expect(projects).toHaveAttribute('data-above', /./);
    await separateTargets(page.locator('.sidebar'), 40);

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
    await expect(weeks.locator('.calendar-date')).toHaveCount(42);
    await expect(weeks.locator('.calendar-more')).toBeVisible();
    const cell = (await page.locator('.calendar-cell[data-day="2026-08-10"]').boundingBox())!;
    const inside = await page.locator('.calendar-bar').evaluateAll((bars, box) => bars.filter(bar => {
      const one = bar.getBoundingClientRect();
      return one.x >= box.x && one.right <= box.x + box.width + 1 && one.y >= box.y && one.bottom <= box.y + box.height;
    }).length, cell);
    expect.soft(inside).toBeGreaterThanOrEqual(1);
    await separateTargets(page.locator('.calendar-month'), 28);
    await page.locator('.calendar-more').tap();
    await expect(page.locator('.calendar-day-sheet .calendar-line')).toHaveCount(3);
    await page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).tap();
    await page.getByRole('button', { name: 'Week', exact: true }).tap();
    await expect(page.locator('.calendar-block')).toHaveCount(3);
    await separateTargets(page.locator('.calendar-week'), 44);
  });
});

for (const [width, height] of [[744, 1050], [820, 1100]]) test.describe(`iPad upright ${width}x${height}`, () => {
  test.use({ viewport: { width, height }, hasTouch: true, isMobile: true });

  test('a tap and restored focus show no tip until the mouse moves', async ({ page }) => {
    await openProjects(page, { address: '#workbench', projects: [project('p1', 'Bakery', ['bakery'])] });
    const create = page.getByRole('button', { name: 'New ticket', exact: true });
    await create.tap();
    const dialog = page.getByRole('dialog', { name: 'New ticket' });
    await expect(dialog).toBeVisible();
    await dialog.getByRole('button', { name: 'Cancel' }).tap();
    await expect(dialog).toBeHidden();
    await page.waitForTimeout(600);
    await expect(page.locator('.icon-hint:popover-open')).toHaveCount(0);
    await page.locator('.rail-search').hover();
    await expect(page.locator('.icon-hint:popover-open')).toContainText('Search Factory');
  });
});
