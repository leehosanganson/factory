import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { lanes, mockTickets, signIn, todoRow } from './tickets-mock.js';

// The empty board says what Factory does in one sentence, offers New request and one hint, and the Mine and
// Everyone switch sits in the title row at every width, so a phone board starts higher. Thread routes are mocked
// (tickets-mock.ts); the sign-in is the real runtime.

const promise = 'Assign work to an agent. It runs on your own servers. Nothing changes until you approve it.';
const scope = (page: Page) => page.getByRole('group', { name: 'Which requests to show' });
const head = (page: Page) => page.locator('[data-page="requests"] .page-head');
const noSideScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
const rows = () => [todoRow('s-1', 'Write the release notes'), todoRow('s-2', 'Tidy the backlog')];

for (const colorScheme of ['light', 'dark'] as const) {
  test.describe(`${colorScheme} mode`, () => {
    test.use({ colorScheme });

    for (const [name, viewport] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
      test(`the empty board on ${name} states the promise once, gives one hint and opens New request`, async ({ page }, testInfo) => {
        await page.setViewportSize(viewport);
        await mockTickets(page, []);
        await signIn(page, testInfo);
        const empty = page.locator('.empty-requests');
        await expect(empty.getByRole('heading', { name: 'No requests yet', level: 2 })).toBeVisible();
        await expect(empty.getByText(promise, { exact: true })).toBeVisible();
        await expect(page.getByText(promise, { exact: true })).toHaveCount(1);
        await expect(empty.getByText('Assign it to an agent to start the work, or to a person to keep it as a ticket.', { exact: true })).toBeVisible();
        // One action only, and no chat composer or Ask agent.
        await expect(empty.getByRole('button')).toHaveCount(1);
        await expect(empty.getByRole('textbox')).toHaveCount(0);
        await expect(page.getByRole('button', { name: /ask agent/i })).toHaveCount(0);
        await expect(empty).toBeInViewport({ ratio: 1 });
        expect(await noSideScroll(page)).toBe(true);
        await page.screenshot({ path: testInfo.outputPath(`empty-${name}-${colorScheme}.png`) });
        const start = empty.getByRole('button', { name: 'New request' });
        await expect(start).toHaveCSS('background-color', colorScheme === 'light' ? 'rgb(75, 82, 196)' : 'rgb(90, 97, 214)');
        await start.click();
        await expect(page.getByRole('dialog', { name: 'New request' }).getByLabel('Task', { exact: true })).toBeFocused();
      });
    }

    test.describe('on a phone', () => {
      test.use({ viewport: { width: 390, height: 844 } });

      test('the switch shares the title row, keeps 44px targets and the board starts higher', async ({ page }, testInfo) => {
        await mockTickets(page, rows());
        await signIn(page, testInfo);
        const group = scope(page);
        const title = page.getByRole('heading', { name: 'Requests', exact: true, level: 1 });
        const groupBox = (await group.boundingBox())!;
        const titleBox = (await title.boundingBox())!;
        const headBox = (await head(page).boundingBox())!;
        // The switch is inside the title row, beside the title, not on a row of its own.
        await expect(head(page).getByRole('group', { name: 'Which requests to show' })).toBeVisible();
        expect(groupBox.x).toBeGreaterThan(titleBox.x + titleBox.width);
        expect(groupBox.y + groupBox.height).toBeLessThanOrEqual(headBox.y + headBox.height);
        expect(groupBox.height).toBeGreaterThanOrEqual(44);
        for (const button of await group.getByRole('button').all()) expect((await button.boundingBox())!.height).toBeGreaterThanOrEqual(44);
        // Before, the switch took a row of its own and the first lane started 208px down; now about 140px.
        const first = lanes(page).first();
        await expect(first).toHaveText('Todo');
        expect((await first.boundingBox())!.y).toBeLessThan(160);
        expect(await noSideScroll(page)).toBe(true);
        await page.screenshot({ path: testInfo.outputPath(`board-phone-${colorScheme}.png`) });

        // The short word shows; the whole name stays for screen readers and the keyboard reaches and works both.
        const everyone = group.getByRole('button', { name: 'Everyone on this project', exact: true });
        await expect(everyone).toHaveText('Everyone on this project');
        expect((await everyone.boundingBox())!.width).toBeLessThan(110);
        const mine = group.getByRole('button', { name: 'Mine', exact: true });
        await expect(mine).toHaveAttribute('aria-pressed', 'true');
        await mine.focus();
        await page.keyboard.press('Tab');
        await expect(everyone).toBeFocused();
        await page.keyboard.press('Enter');
        await expect(everyone).toHaveAttribute('aria-pressed', 'true');
        await expect(mine).toHaveAttribute('aria-pressed', 'false');
      });

      test('with the Needs you jump the title row still fits without side scroll', async ({ page }, testInfo) => {
        // The jump shows when the waiting card is below the fold, so eight todos come first.
        const todos = Array.from({ length: 8 }, (_, index) => todoRow(`s-todo-${index}`, `Todo task ${index}`));
        await mockTickets(page, [...todos, todoRow('s-ask', 'Pick a colour', { status: 'needs_answer', assigned_agent: 'codex', agent: 'Codex' })]);
        await signIn(page, testInfo);
        await expect(page.getByRole('button', { name: '1 request needs you', exact: true })).toBeVisible();
        expect(await noSideScroll(page)).toBe(true);
        const box = (await head(page).boundingBox())!;
        for (const control of await head(page).locator('.page-actions button:visible').all()) {
          const own = (await control.boundingBox())!;
          expect(own.x).toBeGreaterThanOrEqual(box.x);
          expect(own.x + own.width).toBeLessThanOrEqual(box.x + box.width + 0.5);
        }
        await page.screenshot({ path: testInfo.outputPath(`board-phone-needs-you-${colorScheme}.png`) });
      });
    });

    test.describe('on a phone with a filter on', () => {
      test.use({ viewport: { width: 390, height: 844 } });

      test('the filter keeps its name beside Refresh and the switch takes the second line of the tools', async ({ page }, testInfo) => {
        await mockTickets(page, rows());
        await signIn(page, testInfo);
        await head(page).getByRole('button', { name: 'Filter', exact: true }).click();
        await page.getByLabel('Search requests').fill('release');
        const active = head(page).getByRole('button', { name: 'Filter: \u201crelease\u201d', exact: true });
        await expect(active).toBeVisible();
        expect((await active.locator('.filter-label').boundingBox())!.width).toBeGreaterThan(40);
        const refresh = (await head(page).getByRole('button', { name: 'Refresh' }).boundingBox())!;
        const group = (await scope(page).boundingBox())!;
        expect(group.y).toBeGreaterThanOrEqual(refresh.y + refresh.height);
        expect(group.height).toBeGreaterThanOrEqual(44);
        expect(await noSideScroll(page)).toBe(true);
        await page.screenshot({ path: testInfo.outputPath(`board-phone-filter-${colorScheme}.png`) });
      });
    });

    test('on a computer the switch keeps its place and full words in the title row', async ({ page }, testInfo) => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await mockTickets(page, rows());
      await signIn(page, testInfo);
      const group = scope(page);
      await expect(head(page).locator('.page-actions > .board-scope')).toBeVisible();
      await expect(group.getByRole('button', { name: 'Everyone on this project', exact: true })).toHaveText('Everyone on this project');
      const box = (await group.boundingBox())!;
      // Where it was before this change: first of the tools in the title row, at x 1019, y 39, 269 by 30px.
      expect(Math.round(box.x)).toBe(1019);
      expect(Math.round(box.y)).toBe(39);
      expect(Math.round(box.width)).toBe(269);
      expect(Math.round(box.height)).toBe(30);
      const refresh = (await head(page).getByRole('button', { name: 'Refresh' }).boundingBox())!;
      expect(box.x + box.width).toBeLessThan(refresh.x);
      await page.screenshot({ path: testInfo.outputPath(`board-desktop-${colorScheme}.png`) });
    });
  });
}
