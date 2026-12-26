import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { lanes, mockTickets, signIn, todoRow } from './tickets-mock.js';
import { colour } from './colours.js';

// The empty board draws the way a request goes, offers New request, and the Mine and
// Everyone switch sits in the title row's tools at every width, so a phone board starts higher. When the tools do not
// fit beside the title on a phone, the Needs you jump stays beside the title and the rest make one left-aligned
// line under it, in tab order. Thread routes are mocked
// (tickets-mock.ts); the sign-in is the real runtime.

const scope = (page: Page) => page.getByRole('group', { name: 'Which tickets to show' });
const head = (page: Page) => page.locator('[data-page="requests"] .page-head');
const noSideScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
const rows = () => [todoRow('s-1', 'Write the release notes'), todoRow('s-2', 'Tidy the backlog')];
const title = (page: Page) => page.getByRole('heading', { name: 'Board', exact: true, level: 1 });
// The eight todos push the waiting card below the fold, which is when the Needs you jump shows.
const withQuestion = () => [...Array.from({ length: 8 }, (_, index) => todoRow(`s-todo-${index}`, `Todo task ${index}`)),
  todoRow('s-ask', 'Pick a colour', { status: 'needs_answer', assigned_agent: 'codex', agent: 'Codex' })];

// toolsUnderTitle checks the wrapped header: the switch, Refresh and Filter on one line below the title, starting at
// the title's left edge, left to right in the same order as the page source (and so the tab order).
async function toolsUnderTitle(page: Page) {
  const heading = (await title(page).boundingBox())!;
  const boxes = [];
  for (const control of await head(page).locator('.board-tools button:visible').all()) boxes.push((await control.boundingBox())!);
  expect(boxes.length).toBeGreaterThan(2);
  expect(Math.abs(boxes[0].x - heading.x)).toBeLessThanOrEqual(1);
  for (const [index, box] of boxes.entries()) {
    expect(box.y).toBeGreaterThanOrEqual(heading.y + heading.height);
    expect(Math.abs((box.y + box.height / 2) - (boxes[0].y + boxes[0].height / 2))).toBeLessThanOrEqual(1);
    if (index) expect(box.x).toBeGreaterThanOrEqual(boxes[index - 1].x + boxes[index - 1].width - 0.5);
  }
  expect(await noSideScroll(page)).toBe(true);
}

for (const colorScheme of ['light', 'dark'] as const) {
  test.describe(`${colorScheme} mode`, () => {
    test.use({ colorScheme });

    for (const [name, viewport] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
      test(`the empty board on ${name} shows the way a request goes and opens New ticket`, async ({ page }, testInfo) => {
        await page.setViewportSize(viewport);
        await mockTickets(page, []);
        await signIn(page, testInfo);
        const empty = page.locator('.empty-requests');
        // The invitation names the first ticket without helper text.
        await expect(page.getByRole('region', { name: 'No tickets yet', exact: true })).toBeVisible();
        await expect(empty.getByRole('heading')).toHaveText('Your first ticket');
        await expect(empty.locator('p')).toHaveCount(0);
        await expect(empty.getByRole('listitem')).toHaveText(['Todo', 'Working', 'Ready to review', 'Done']);
        await expect(empty.locator('li svg')).toHaveCount(4);
        // One primary action and three examples, no chat composer or Ask agent.
        await expect(empty.getByRole('button')).toHaveCount(4);
        await expect(empty.getByRole('group', { name: 'Examples' }).getByRole('button')).toHaveCount(3);
        await expect(empty.getByRole('textbox')).toHaveCount(0);
        await expect(page.getByRole('button', { name: /ask agent/i })).toHaveCount(0);
        await expect(empty).toBeInViewport({ ratio: 1 });
        expect(await noSideScroll(page)).toBe(true);
        await page.screenshot({ path: testInfo.outputPath(`empty-${name}-${colorScheme}.png`) });
        const start = empty.getByRole('button', { name: 'New ticket' });
        await page.mouse.move(0, 0);
        await expect(start).toHaveCSS('background-color', await colour(page, 'action'));
        await start.click();
        await expect(page.getByRole('dialog', { name: 'New ticket' }).getByLabel('Request', { exact: true })).toBeFocused();
      });
    }

    test.describe('on a phone', () => {
      test.use({ viewport: { width: 390, height: 844 } });

      test('the switch sits below the title and Search, keeps 44px targets and the board starts higher', async ({ page }, testInfo) => {
        await mockTickets(page, rows());
        await signIn(page, testInfo);
        const group = scope(page);
        const groupBox = (await group.boundingBox())!;
        const titleBox = (await title(page).boundingBox())!;
        const headBox = (await head(page).boundingBox())!;
        await expect(head(page).getByRole('button', { name: 'Search Factory' })).toBeVisible();
        await expect(head(page).getByRole('group', { name: 'Which tickets to show' })).toBeVisible();
        expect(groupBox.y).toBeGreaterThanOrEqual(titleBox.y + titleBox.height);
        expect(groupBox.y + groupBox.height).toBeLessThanOrEqual(headBox.y + headBox.height);
        expect(groupBox.height).toBeGreaterThanOrEqual(44);
        for (const button of await group.getByRole('button').all()) expect((await button.boundingBox())!.height).toBeGreaterThanOrEqual(44);
        // Before, the switch took a row of its own and the first lane started 208px down; now about 140px.
        const first = lanes(page).first();
        await expect(first).toHaveText('Todo');
        expect((await first.boundingBox())!.y).toBeLessThan(160);
        expect(await noSideScroll(page)).toBe(true);
        await page.screenshot({ path: testInfo.outputPath(`board-phone-${colorScheme}.png`) });

        // The keyboard reaches and works both.
        const everyone = group.getByRole('button', { name: 'Everyone', exact: true });
        await expect(everyone).toHaveText('Everyone');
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

      test('with the Needs you jump it stays beside the title, the rest make one line under it, in tab order', async ({ page }, testInfo) => {
        await mockTickets(page, withQuestion());
        await signIn(page, testInfo);
        const jump = page.getByRole('button', { name: '1 ticket needs you', exact: true });
        await expect(jump).toBeVisible();
        await toolsUnderTitle(page);
        const heading = (await title(page).boundingBox())!;
        const jumpBox = (await jump.boundingBox())!;
        const headBox = (await head(page).boundingBox())!;
        expect(jumpBox.y).toBeLessThan(heading.y + heading.height);
        expect(jumpBox.y + jumpBox.height).toBeGreaterThan(heading.y);
        const search = head(page).getByRole('button', { name: 'Search Factory' });
        const searchBox = (await search.boundingBox())!;
        expect(searchBox.x).toBeGreaterThanOrEqual(jumpBox.x + jumpBox.width);
        expect(Math.abs(searchBox.x + searchBox.width - (headBox.x + headBox.width - 16))).toBeLessThanOrEqual(1);
        await page.screenshot({ path: testInfo.outputPath(`board-phone-needs-you-${colorScheme}.png`) });
        // Tab follows the reading order: the jump on the title row, then the line under it left to right.
        const order = [
          search,
          scope(page).getByRole('button', { name: 'Mine', exact: true }),
          scope(page).getByRole('button', { name: 'Everyone', exact: true }),
          head(page).getByRole('link', { name: 'This week', exact: true }),
          head(page).getByRole('button', { name: 'Refresh', exact: true }),
          head(page).getByRole('button', { name: 'Filter', exact: true }),
        ];
        await jump.focus();
        for (const next of order) {
          await page.keyboard.press('Tab');
          await expect(next).toBeFocused();
        }
      });

      test('at 320px the tools make one line under the title', async ({ page }, testInfo) => {
        await page.setViewportSize({ width: 320, height: 700 });
        await mockTickets(page, rows());
        await signIn(page, testInfo);
        await toolsUnderTitle(page);
        expect((await scope(page).boundingBox())!.height).toBeGreaterThanOrEqual(44);
        await page.screenshot({ path: testInfo.outputPath(`board-phone-320-${colorScheme}.png`) });
      });

      test('with a filter on the tools make one line under the title, and the open popover is opaque', async ({ page }, testInfo) => {
        await mockTickets(page, rows());
        await signIn(page, testInfo);
        await head(page).getByRole('button', { name: 'Filter', exact: true }).click();
        await page.getByLabel('Search tickets').fill('release');
        const active = head(page).getByRole('button', { name: 'Filter: \u201crelease\u201d', exact: true });
        await expect(active).toBeVisible();
        expect((await active.locator('.filter-label').boundingBox())!.width).toBeGreaterThan(40);
        await toolsUnderTitle(page);
        // The active filter keeps an 8px gap from Refresh.
        const refresh = (await head(page).getByRole('button', { name: 'Refresh', exact: true }).boundingBox())!;
        const chip = (await head(page).locator('.filter-on').boundingBox())!;
        expect(Math.round(chip.x - (refresh.x + refresh.width))).toBe(8);
        // Once its 140ms fade has settled, the popover is opaque, opens below the tools, and covers what is under it.
        const popover = page.locator('#board-filters');
        await expect(popover).toHaveCSS('opacity', '1');
        await expect(popover).toHaveCSS('background-color', await colour(page, 'raised'));
        expect((await popover.boundingBox())!.y).toBeGreaterThanOrEqual(chip.y + chip.height);
        const covered = await popover.evaluate((element) => {
          const box = element.getBoundingClientRect();
          return [[box.left + 8, box.top + 8], [box.right - 8, box.top + 8], [box.left + 8, box.bottom - 8], [box.left + box.width / 2, box.top + box.height / 2]]
            .every(([x, y]) => element.contains(document.elementFromPoint(x, y)));
        });
        expect(covered).toBe(true);
        await page.screenshot({ path: testInfo.outputPath(`board-phone-filter-${colorScheme}.png`) });
      });
    });

    test('on a computer the switch keeps its place in the title row', async ({ page }, testInfo) => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await mockTickets(page, rows());
      await signIn(page, testInfo);
      const group = scope(page);
      await expect(head(page).locator('.page-actions .board-scope')).toBeVisible();
      await expect(group.getByRole('button', { name: 'Everyone', exact: true })).toHaveText('Everyone');
      const box = (await group.boundingBox())!;
      const heading = (await title(page).boundingBox())!;
      expect(box.x).toBeGreaterThan(heading.x + heading.width);
      expect(Math.abs(box.y + box.height / 2 - heading.y - heading.height / 2)).toBeLessThanOrEqual(1);
      expect(box.height).toBeGreaterThanOrEqual(34);
      const refresh = (await head(page).getByRole('button', { name: 'Refresh' }).boundingBox())!;
      expect(box.x + box.width).toBeLessThan(refresh.x);
      await page.screenshot({ path: testInfo.outputPath(`board-desktop-${colorScheme}.png`) });
    });
  });
}
