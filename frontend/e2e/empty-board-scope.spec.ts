import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { lanes, mockTickets, signIn, todoRow } from './tickets-mock.js';

// The empty board says what Factory does in one sentence, offers New request and one hint, and the Mine and
// Everyone switch sits in the title row's tools at every width, so a phone board starts higher. When the tools do not
// fit beside the title on a phone, the Needs you jump stays beside the title and the rest make one left-aligned
// line under it, in tab order. Thread routes are mocked
// (tickets-mock.ts); the sign-in is the real runtime.

const promise = 'Assign work to an agent. It runs on your own servers. Nothing changes until you approve it.';
const scope = (page: Page) => page.getByRole('group', { name: 'Which requests to show' });
const head = (page: Page) => page.locator('[data-page="requests"] .page-head');
const noSideScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
const rows = () => [todoRow('s-1', 'Write the release notes'), todoRow('s-2', 'Tidy the backlog')];
const title = (page: Page) => page.getByRole('heading', { name: 'Requests', exact: true, level: 1 });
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
      test(`the empty board on ${name} states the promise once, gives one hint and opens New request`, async ({ page }, testInfo) => {
        await page.setViewportSize(viewport);
        await mockTickets(page, []);
        await signIn(page, testInfo);
        const empty = page.locator('.empty-requests');
        // A named region for screen readers, with no visible heading, icon or illustration.
        await expect(page.getByRole('region', { name: 'No requests yet', exact: true })).toBeVisible();
        await expect(empty.getByRole('heading')).toHaveCount(0);
        await expect(empty.locator('svg')).toHaveCount(0);
        await expect(empty.locator(':scope > *')).toHaveCount(3);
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
        const groupBox = (await group.boundingBox())!;
        const titleBox = (await title(page).boundingBox())!;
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

      test('with the Needs you jump it stays beside the title, the rest make one line under it, in tab order', async ({ page }, testInfo) => {
        await mockTickets(page, withQuestion());
        await signIn(page, testInfo);
        const jump = page.getByRole('button', { name: '1 request needs you', exact: true });
        await expect(jump).toBeVisible();
        await toolsUnderTitle(page);
        const heading = (await title(page).boundingBox())!;
        const jumpBox = (await jump.boundingBox())!;
        const headBox = (await head(page).boundingBox())!;
        expect(jumpBox.y).toBeLessThan(heading.y + heading.height);
        expect(jumpBox.y + jumpBox.height).toBeGreaterThan(heading.y);
        expect(Math.abs(jumpBox.x + jumpBox.width - (headBox.x + headBox.width))).toBeLessThanOrEqual(1);
        await page.screenshot({ path: testInfo.outputPath(`board-phone-needs-you-${colorScheme}.png`) });
        // Tab follows the reading order: the jump on the title row, then the line under it left to right.
        const order = [
          scope(page).getByRole('button', { name: 'Mine', exact: true }),
          scope(page).getByRole('button', { name: 'Everyone on this project', exact: true }),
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
        await page.getByLabel('Search requests').fill('release');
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
        await expect(popover).toHaveCSS('background-color', colorScheme === 'light' ? 'rgb(255, 255, 255)' : 'rgb(22, 23, 26)');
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

    test('on a computer the switch keeps its place and full words in the title row', async ({ page }, testInfo) => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await mockTickets(page, rows());
      await signIn(page, testInfo);
      const group = scope(page);
      await expect(head(page).locator('.page-actions .board-scope')).toBeVisible();
      await expect(group.getByRole('button', { name: 'Everyone on this project', exact: true })).toHaveText('Everyone on this project');
      const box = (await group.boundingBox())!;
      // First of the tools in the title row, at x 1069, y 39, 269 by 30px, beside Refresh and the 30px Filter icon.
      expect(Math.round(box.x)).toBe(1069);
      expect(Math.round(box.y)).toBe(39);
      expect(Math.round(box.width)).toBe(269);
      expect(Math.round(box.height)).toBe(30);
      const refresh = (await head(page).getByRole('button', { name: 'Refresh' }).boundingBox())!;
      expect(box.x + box.width).toBeLessThan(refresh.x);
      await page.screenshot({ path: testInfo.outputPath(`board-desktop-${colorScheme}.png`) });
    });
  });
}
