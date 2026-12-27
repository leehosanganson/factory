import type { Locator, Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { openProjects, project, site } from './projects-mock.js';
import { mockCalendar } from './calendar-mock.js';

async function fits(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(page.viewportSize()!.width);
}

async function touchTarget(control: Locator) {
  await expect(control).toBeVisible();
  const box = (await control.boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
  expect(box.width).toBeGreaterThanOrEqual(44);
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
