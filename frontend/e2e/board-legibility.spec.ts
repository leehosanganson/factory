import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { card, mockTickets, signIn, todoRow } from './tickets-mock.js';

// The Requests board stays legible where earlier visual reviews found it faint or cramped: the Needs you jump reads as
// an amber chip with a clear edge in light mode, a phone's active filter shows its words rather than a stub, and at
// about 1000px a Needs you card keeps its face, project and time on one line with at least eight characters of
// the project showing. Thread routes are mocked
// (tickets-mock.ts); the sign-in is the real runtime.

const head = (page: Page) => page.locator('[data-page="requests"] .page-head');
const noSideScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
// The eight todos push the waiting card below the fold on a phone, which is when the Needs you jump shows.
const withQuestion = () => [...Array.from({ length: 8 }, (_, index) => todoRow(`l-todo-${index}`, `Todo task ${index}`)),
  todoRow('l-ask', 'Pick a colour for the release banner', { status: 'needs_answer', assigned_agent: 'codex', agent: 'Codex', project: 'billing-api' })];

// shown is how many characters of an element's words are visible before any ellipsis.
const shown = (words: Locator) => words.evaluate((element) => {
  const text = element.firstChild!;
  const right = element.getBoundingClientRect().right;
  const range = document.createRange();
  let count = 0;
  for (let end = 1; end <= text.textContent!.length; end++) {
    range.setStart(text, 0);
    range.setEnd(text, end);
    if (range.getBoundingClientRect().right > right + 0.5) break;
    count = end;
  }
  return count;
});

// colours reads an element's computed text, fill and inset edge colours, and the page colour behind it, as sRGB 0-255.
async function colours(element: Locator) {
  return element.evaluate((el) => {
    const parse = (value: string) => {
      const rgb = value.match(/rgba?\(([^)]+)\)/);
      if (rgb) return rgb[1].split(/[ ,/]+/).filter(Boolean).slice(0, 4).map(Number);
      const srgb = value.match(/color\(srgb ([^)]+)\)/);
      if (srgb) return srgb[1].split(/[ /]+/).filter(Boolean).map((part, index) => index < 3 ? Number(part) * 255 : Number(part));
      throw new Error(`unknown colour ${value}`);
    };
    const css = getComputedStyle(el);
    const edge = css.boxShadow.match(/(rgba?\([^)]+\)|color\([^)]+\))/);
    return { text: parse(css.color), fill: parse(css.backgroundColor), edge: edge ? parse(edge[1]) : null, page: parse(getComputedStyle(document.body).backgroundColor) };
  });
}

const luminance = ([r, g, b]: number[]) => {
  const [lr, lg, lb] = [r, g, b].map((value) => { const c = value / 255; return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4; });
  return 0.2126 * lr + 0.7152 * lg + 0.0722 * lb;
};
const contrast = (a: number[], b: number[]) => { const [high, low] = [luminance(a), luminance(b)].sort((x, y) => y - x); return (high + 0.05) / (low + 0.05); };

for (const colorScheme of ['light', 'dark'] as const) {
  test.describe(`${colorScheme} mode`, () => {
    test.use({ colorScheme });

    test('the phone Needs you jump has readable words and stands out from the page', async ({ page }, testInfo) => {
      await page.setViewportSize({ width: 390, height: 844 });
      await mockTickets(page, withQuestion());
      await signIn(page, testInfo);
      const jump = page.getByRole('button', { name: '1 request needs you', exact: true });
      await expect(jump).toBeVisible();
      const seen = await colours(jump);
      expect(contrast(seen.text, seen.fill)).toBeGreaterThanOrEqual(4.5);
      if (colorScheme === 'light') {
        // A visible amber edge marks the chip on the pale page: opaque, and at least 3:1 against the page and its fill.
        expect(seen.edge).not.toBeNull();
        expect(seen.edge![3] ?? 1).toBe(1);
        expect(contrast(seen.edge!, seen.page)).toBeGreaterThanOrEqual(3);
        expect(contrast(seen.edge!, seen.fill)).toBeGreaterThanOrEqual(3);
      }
      await page.screenshot({ path: testInfo.outputPath(`phone-needs-you-${colorScheme}.png`) });
    });

    test('the pill saying a filter hides a request that needs you has readable words and an amber edge', async ({ page }, testInfo) => {
      await page.setViewportSize({ width: 390, height: 844 });
      await mockTickets(page, withQuestion());
      await signIn(page, testInfo);
      await head(page).getByRole('button', { name: 'Filter', exact: true }).click();
      await page.getByLabel('Search requests').fill('Todo task');
      await head(page).getByRole('button', { name: 'Filter: “Todo task”', exact: true }).click();
      const pill = page.locator('.hidden-needs-you');
      await expect(pill).toContainText('1 needs you · hidden by filter');
      const seen = await colours(pill);
      expect(contrast(seen.text, seen.fill)).toBeGreaterThanOrEqual(4.5);
      // Show sits on the same fill, so its words must read too.
      const show = await colours(pill.getByRole('button', { name: 'Show', exact: true }));
      expect(contrast(show.text, seen.fill)).toBeGreaterThanOrEqual(4.5);
      if (colorScheme === 'light') {
        expect(seen.edge).not.toBeNull();
        expect(seen.edge![3] ?? 1).toBe(1);
        expect(contrast(seen.edge!, seen.page)).toBeGreaterThanOrEqual(3);
        expect(contrast(seen.edge!, seen.fill)).toBeGreaterThanOrEqual(3);
        await page.screenshot({ path: testInfo.outputPath('phone-hidden-needs-you-light.png') });
      }
    });

    test('at 1000px Needs you cards keep their meta on one line when eight characters of the project fit', async ({ page }, testInfo) => {
      await page.setViewportSize({ width: 1000, height: 900 });
      // A picked agent (its face is the assignee picker), a run's named agent chip beside the picker, and a short project
      // name; the todo keeps every lane on screen, so the cards are as narrow as they get at this width.
      await mockTickets(page, [
        todoRow('m-todo', 'Tidy the backlog'),
        todoRow('m-picked', 'Pick a colour for the release banner', { status: 'needs_answer', assigned_agent: 'codex', agent: 'Codex', project: 'billing-api-service' }),
        todoRow('m-named', 'Choose the retry limit', { status: 'needs_answer', agent: 'Codex', project: 'billing-api-service' }),
        todoRow('m-short', 'Confirm the banner copy', { status: 'needs_answer', assigned_agent: 'codex', agent: 'Codex', project: 'web' }),
      ]);
      await signIn(page, testInfo);
      await expect(card(page, 'm-named').locator('.ticket-agent')).toBeVisible();
      const top = async (item: Locator) => (await item.boundingBox())!.y;
      // The named chip and the empty assignee picker leave too little room for eight characters beside them, so that card's
      // project and time wrap together to a second line, as on a dated card, rather than cut the project shorter.
      for (const [id, project, oneLine] of [['m-picked', 'billing-api-service', true], ['m-named', 'billing-api-service', false], ['m-short', 'web', true]] as const) {
        const meta = card(page, id).locator('.ticket-label');
        await expect(meta.locator('.agent-face')).toBeVisible();
        const name = meta.locator('.ticket-project > span');
        await expect(name).toHaveText(project);
        // The project shows whole, or at least eight characters before its ellipsis.
        expect(await shown(name)).toBeGreaterThanOrEqual(Math.min(8, project.length));
        if (project.length <= 8) expect(await name.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
        // The time sits on the project's line, inside the card, as the short 2d; the whole 2d ago stays for screen readers and in its title.
        const when = meta.locator('.ticket-when');
        expect(Math.abs(await top(when) - await top(meta.locator('.ticket-project')))).toBeLessThanOrEqual(1);
        const faceTop = await top(meta.locator('.ticket-progress'));
        const projectBox = (await meta.locator('.ticket-project').boundingBox())!;
        if (oneLine) expect(projectBox.y).toBeLessThan(faceTop + 32);
        else expect(projectBox.y).toBeGreaterThanOrEqual(faceTop + 24);
        const metaBox = (await meta.boundingBox())!;
        const whenBox = (await when.boundingBox())!;
        expect(whenBox.x + whenBox.width).toBeLessThanOrEqual(metaBox.x + metaBox.width + 0.5);
        expect((await when.locator('.when-tail').boundingBox())!.width).toBeLessThanOrEqual(1);
        await expect(when).toHaveText('2d ago');
        await expect(when).toHaveAttribute('title', /^2d ago, /);
      }
      expect(await noSideScroll(page)).toBe(true);
      await page.locator('[data-lane="attention"]').screenshot({ path: testInfo.outputPath(`desktop-1000-needs-you-card-${colorScheme}.png`) });
    });
  });
}

test.describe('on a phone with a filter on', () => {
  async function search(page: Page, words: string) {
    await head(page).getByRole('button', { name: 'Filter', exact: true }).click();
    await page.getByLabel('Search requests').fill(words);
    const active = head(page).getByRole('button', { name: `Filter: “${words}”`, exact: true });
    await expect(active).toBeVisible();
    await active.click();
    await expect(page.locator('#board-filters')).toBeHidden();
    return active;
  }
  test('the chip shows a short search in full and keeps its words in its title at 390px', async ({ page }, testInfo) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await mockTickets(page, [todoRow('f-1', 'Write the release notes'), todoRow('f-2', 'Tidy the backlog')]);
    await signIn(page, testInfo);
    // Before, this search showed as “releas… beside a count of 1; a single filter's count now gives its room to the words.
    const active = await search(page, 'release');
    const label = active.locator('.filter-label');
    await expect(label).toHaveText('“release”');
    expect(await label.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    expect(await shown(active.locator('.filter-label'))).toBe('“release”'.length);
    await expect(active.locator('.filter-count')).toHaveCount(0);
    await expect(active).toHaveAttribute('title', 'Filter: “release”');
    const chip = (await head(page).locator('.filter-on').boundingBox())!;
    expect(chip.x + chip.width).toBeLessThanOrEqual(390 - 12 + 0.5);
    expect(await noSideScroll(page)).toBe(true);
    // The chip is one surface: neither its words nor Clear filters paints its own fill, even under the pointer.
    await active.hover();
    for (const part of [active, head(page).getByRole('button', { name: 'Clear filters', exact: true })]) await expect(part).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    await page.screenshot({ path: testInfo.outputPath('phone-filter-light.png') });

    // A search too long to fit still shows at least ten characters before the ellipsis; the title has it all.
    await head(page).getByRole('button', { name: 'Clear filters', exact: true }).click();
    const long = await search(page, 'release notes for the billing service');
    expect(await shown(long.locator('.filter-label'))).toBeGreaterThanOrEqual(10);
    await expect(long).toHaveAttribute('title', 'Filter: “release notes for the billing service”');
    expect(await noSideScroll(page)).toBe(true);
  });

  test('at 320px the chip and Clear filters stay on screen', async ({ page }, testInfo) => {
    await page.setViewportSize({ width: 320, height: 700 });
    await mockTickets(page, [todoRow('f-1', 'Write the release notes'), todoRow('f-2', 'Tidy the backlog')]);
    await signIn(page, testInfo);
    const active = await search(page, 'release notes for the billing service');
    await expect(active).toHaveAttribute('title', 'Filter: “release notes for the billing service”');
    for (const control of [active, head(page).getByRole('button', { name: 'Clear filters', exact: true }), head(page).getByRole('button', { name: 'Refresh', exact: true })]) {
      const box = (await control.boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(320 + 0.5);
    }
    expect(await noSideScroll(page)).toBe(true);
  });
});
