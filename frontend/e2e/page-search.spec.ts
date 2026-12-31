import AxeBuilder from '@axe-core/playwright';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import type { Page, Route } from '@playwright/test';
import { openEditor } from './editor-page.js';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import { checkScreen, expectNoHorizontalScroll, settle, widths } from './notebook-screens.js';

// Finding pages from the command menu, and the pages that link to the page being read. The Worker's answers are mocked.
const dir = resolve(process.cwd(), '..', '.local', 'page-search');
const budget = { notebook: 'house-plan', notebook_title: 'House renovation plan', file: 'budget.md', title: 'Budget', snippet: 'Paint costs 900 for the hall, and the kitchen budget is still open.' };
const paint = { notebook: 'search', notebook_title: 'Search', file: 'paint-colours.md', title: 'Paint colours', snippet: 'Stay inside the budget (900).' };
const found = (...results: object[]) => ({ json: { results, truncated: false } });

const menu = (page: Page) => page.getByRole('dialog', { name: 'Command menu', exact: true });
const box = (page: Page) => menu(page).getByRole('combobox', { name: 'Search Factory', exact: true });
const pages = (page: Page) => menu(page).getByRole('group', { name: 'Pages', exact: true }).getByRole('option');

// answerSearch answers each search with answer, and returns the searches asked for.
async function answerSearch(page: Page, answer: (query: string, route: Route) => unknown) {
  const queries: string[] = [];
  await page.route('**/ui/api/v1/folder/notebooks/search**', route => {
    const query = new URL(route.request().url()).searchParams.get('q')!;
    queries.push(query);
    return answer(query, route);
  });
  return queries;
}

async function expectAccessible(page: Page, scope: string) {
  const found = await new AxeBuilder({ page }).include(scope).withTags(['wcag2a', 'wcag2aa']).analyze();
  expect(found.violations.map(violation => [violation.id, violation.nodes.map(node => node.failureSummary)])).toEqual([]);
}

test('typing in the command menu finds pages, and Enter opens the chosen one', async ({ page }) => {
  await openEditor(page, 'Text\n');
  const queries = await answerSearch(page, (_, route) => route.fulfill(found(paint, budget)));
  await page.keyboard.press('Control+k');
  await expect(menu(page).getByRole('option').first()).toBeVisible();
  await expect(pages(page)).toHaveCount(0);
  await box(page).pressSequentially(' Budget 900');
  await expect(pages(page)).toHaveCount(2);
  expect(queries.at(-1)).toBe('Budget 900');
  expect(queries.length, 'it waits until the typing stops').toBeLessThan('Budget 900'.length);

  await expect(pages(page).first()).toHaveAccessibleName(/^Note\s+Paint colours\s+Search\s+Stay inside the budget \(900\)\.$/);
  await expect(pages(page).first().locator('mark')).toHaveText(['budget', '900']);
  await expect(pages(page).first()).toHaveAttribute('aria-selected', 'true');
  await box(page).press('ArrowDown');
  await expect(pages(page).nth(1)).toHaveAttribute('aria-selected', 'true');
  await expect(box(page)).toHaveAttribute('aria-activedescendant', (await pages(page).nth(1).getAttribute('id'))!);
  await expectAccessible(page, '.command-menu');
  await box(page).press('Enter');
  await expect(menu(page)).toBeHidden();
  await expect(page.getByRole('heading', { level: 1, name: 'Budget', exact: true })).toBeVisible();
  await expect(page).toHaveURL(/#notebook\/house-plan\/budget\.md$/);
});

test('a late request joins goals and pages without moving the choice', async ({ page }) => {
  await openEditor(page, 'Text\n');
  let release = () => {};
  const held = new Promise<void>(done => { release = done; });
  await page.route('**/ui/api/v1/threads?limit=100*', async route => {
    await held;
    await route.fulfill({ json: { threads: [{ id: 'renew', title: 'Paint the door', project: 'house-plan' }] } });
  });
  await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [{ id: 'finish', name: 'Finish painting', project: 'house-plan' }] } }));
  await answerSearch(page, (_, route) => route.fulfill(found({ ...paint, type: 'decision' })));
  await page.keyboard.press('Control+k');
  await box(page).fill('paint');
  const goal = menu(page).getByRole('option', { name: /Goal Finish painting/ });
  await expect(goal).toBeVisible();
  await expect(pages(page).getByRole('img', { name: 'Decision' })).toBeVisible();
  await box(page).press('ArrowDown');
  release();
  const request = menu(page).getByRole('option', { name: /Ticket: Queued Paint the door/ });
  await expect(request).toBeVisible();
  await expect(pages(page)).toHaveAttribute('aria-selected', 'true');
  await box(page).press('ArrowUp');
  await expect(request).toHaveAttribute('aria-selected', 'true');
  await box(page).press('ArrowUp');
  await expect(goal).toHaveAttribute('aria-selected', 'true');
  await box(page).press('Enter');
  await expect(page).toHaveURL(/#goal\/finish$/);
  await page.keyboard.press('Control+k');
  await box(page).fill('door');
  await request.click();
  await expect(page).toHaveURL(/#request\/renew$/);
});

test('a late request does not take the place of the first page under Enter', async ({ page }) => {
  await openEditor(page, 'Text\n');
  let release = () => {};
  const held = new Promise<void>(done => { release = done; });
  await page.route('**/ui/api/v1/threads?limit=100*', async route => {
    await held;
    await route.fulfill({ json: { threads: [{ id: 'renew', title: 'Paint the door', project: 'house-plan' }] } });
  });
  await answerSearch(page, (_, route) => route.fulfill(found(budget)));
  await page.keyboard.press('Control+k');
  await box(page).fill('paint');
  await expect(pages(page).first()).toHaveAttribute('aria-selected', 'true');
  release();
  await expect(menu(page).getByRole('option', { name: /Ticket: Queued Paint the door/ })).toBeVisible();
  await expect(pages(page).first()).toHaveAttribute('aria-selected', 'true');
  await box(page).press('Enter');
  await expect(page).toHaveURL(/#notebook\/house-plan\/budget\.md$/);
});

test('a result that stays first after another letter keeps its place under Enter', async ({ page }) => {
  await openEditor(page, 'Text\n');
  let release = () => {};
  const held = new Promise<void>(done => { release = done; });
  await page.route('**/ui/api/v1/threads?limit=100*', route => route.fulfill({ json: { threads: [{ id: 'renew', title: 'Painting the door', project: 'house-plan' }] } }));
  await page.route('**/ui/api/v1/goals', async route => {
    await held;
    await route.fulfill({ json: { goals: [{ id: 'finish', name: 'Finish painting', project: 'house-plan' }] } });
  });
  await answerSearch(page, (_, route) => route.fulfill(found()));
  await page.keyboard.press('Control+k');
  await box(page).fill('paint');
  const request = menu(page).getByRole('option', { name: /Ticket: Queued Painting the door/ });
  await expect(request).toHaveAttribute('aria-selected', 'true');
  await box(page).press('i');
  await expect(box(page)).toHaveValue('painti');
  release();
  await expect(menu(page).getByRole('option', { name: /Goal Finish painting/ })).toBeVisible();
  await expect(request).toHaveAttribute('aria-selected', 'true');
  await box(page).press('Enter');
  await expect(page).toHaveURL(/#request\/renew$/);
});

test('results show the state of a request and the title of its project', async ({ page }) => {
  await openEditor(page, 'Text\n');
  // The left bar lists the project, as it does for anyone who can read its requests.
  await page.route('**/ui/session', async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), repositories: ['local', 'house-plan'], folder_projects: ['house-plan'] } });
  });
  await page.reload();
  await expect(page.getByRole('navigation', { name: 'Projects' }).getByRole('link', { name: 'House renovation plan' })).toBeVisible();
  await page.route('**/ui/api/v1/threads?limit=100*', route => route.fulfill({ json: { threads: [
    { id: 'door', title: 'Paint the door', project: 'house-plan', state: 'todo', status: 'todo' },
    { id: 'wall', title: 'Paint the wall', project: 'house-plan', state: 'done', status: 'done' },
  ] } }));
  await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [{ id: 'finish', name: 'Finish painting', project: 'house-plan' }] } }));
  await answerSearch(page, (_, route) => route.fulfill(found({ ...budget, title: 'Paint budget' })));
  await page.keyboard.press('Control+k');
  await box(page).fill('paint');
  await expect(pages(page)).toHaveCount(1);
  await expect(menu(page).getByRole('img', { name: 'Ticket: Todo', exact: true })).toBeVisible();
  await expect(menu(page).getByRole('img', { name: 'Ticket: Done', exact: true })).toBeVisible();
  await expect(menu(page).locator('.command-title > .muted')).toHaveText(Array(4).fill('House renovation plan'));
});

test('requests that cannot be read are not told as no matches', async ({ page }) => {
  await openEditor(page, 'Text\n');
  await page.route('**/ui/api/v1/threads?limit=100*', route => route.fulfill({ status: 500, body: 'Broken' }));
  await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [] } }));
  await answerSearch(page, (_, route) => route.fulfill(found()));
  await page.keyboard.press('Control+k');
  await box(page).fill('paint');
  await expect(menu(page).getByText('Some tickets or goals could not be searched.', { exact: true })).toBeVisible();
  await expect(menu(page).getByText('No matches')).toHaveCount(0);
});

test('many matching requests come after goals, and the last row shows the rest in Assets', async ({ page }) => {
  await openEditor(page, 'Text\n');
  const threads = Array.from({ length: 40 }, (_, n) => ({ id: 'paint-' + n, title: 'Paint wall ' + n, project: 'house-plan' }));
  await page.route('**/ui/api/v1/threads?limit=100*', route => route.fulfill({ json: { threads } }));
  await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [{ id: 'finish', name: 'Finish painting', project: 'house-plan' }] } }));
  await answerSearch(page, (_, route) => route.fulfill(found()));
  await page.keyboard.press('Control+k');
  await box(page).fill('paint');
  const work = menu(page).getByRole('group', { name: 'Goals and tickets', exact: true }).getByRole('option');
  await expect(work).toHaveCount(8);
  await expect(work.first()).toContainText('Finish painting');
  await expect(work.last()).toHaveText('Show all 40 tickets');
  await expect(page.getByRole('status').filter({ hasText: '7 results found' })).toHaveCount(1);
  await expect(work.filter({ hasText: 'Show all 40 tickets' }).locator('mark')).toHaveCount(0);
  await work.filter({ hasText: 'Show all 40 tickets' }).click();
  await expect(page).toHaveURL(/#everything\?q=paint&kind=request$/);
});

test('commands come before pages and work while pages load, and Escape closes the menu', async ({ page }) => {
  await openEditor(page, 'Text\n');
  let answer = () => {};
  const held = new Promise<void>(done => { answer = done; });
  const queries = await answerSearch(page, async (_, route) => { await held; await route.fulfill(found(budget)).catch(() => {}); });
  await page.keyboard.press('Control+k');
  await box(page).fill('goal');
  await expect.poll(() => queries).toEqual(['goal']);
  await expect(menu(page).getByRole('option')).toHaveText(['Goals']);
  await expect(menu(page).locator('[data-message]')).toHaveCount(0);
  answer();
  await expect(menu(page).getByRole('option')).toHaveCount(2);
  await expect(menu(page).getByRole('option').first()).toHaveText('Goals');
  await expect(menu(page).getByRole('option', { selected: true }), 'pages that arrive do not move the choice').toHaveText('Goals');
  await page.keyboard.press('Escape');
  await expect(menu(page)).toBeHidden();
  await page.keyboard.press('Control+k');
  await box(page).fill('goal');
  await box(page).press('Enter');
  await expect(page).toHaveURL(/#goals$/);
});

test('an answer to an older search is dropped', async ({ page }) => {
  await openEditor(page, 'Text\n');
  let answerOld = () => {};
  const held = new Promise<void>(done => { answerOld = done; });
  let oldAnswered = false;
  const queries = await answerSearch(page, async (query, route) => {
    if (query !== 'paint') return route.fulfill(found(budget));
    await held;
    await route.fulfill(found(paint)).catch(() => {});
    oldAnswered = true;
  });
  await page.keyboard.press('Control+k');
  await box(page).fill('paint');
  await expect.poll(() => queries).toEqual(['paint']);
  await expect(menu(page).getByText('Searching pages…')).toBeVisible();
  await box(page).fill('open');
  await expect(pages(page)).toHaveCount(1);
  answerOld();
  await expect.poll(() => oldAnswered).toBe(true);
  await expect(pages(page)).toHaveCount(1);
  await expect(pages(page)).toContainText('Budget');
  // Found pages go as soon as the words change, so Enter never opens a page from the search before.
  await answerSearch(page, () => {});
  await box(page).fill('zzz');
  await expect(menu(page).getByRole('option')).toHaveCount(0);
});

test('a failed search says so in one line and leaves the commands usable', async ({ page }) => {
  await openEditor(page, 'Text\n');
  await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [] } }));
  await page.route('**/ui/api/v1/threads?limit=100*', route => route.fulfill({ json: { threads: [] } }));
  const outdated = "Factory's helper for your notebooks is an older version. Update it to search pages and see links between them.";
  await answerSearch(page, (query, route) => query === 'notebooks'
    ? route.fulfill({ status: 409, json: { error: { code: 'worker_outdated', message: outdated } } })
    : query === 'goals' ? route.fulfill({ status: 502, body: 'Bad gateway' })
      : route.fulfill({ json: { results: [], truncated: query === 'much' } }));
  await page.keyboard.press('Control+k');
  await box(page).fill('nothing');
  await expect(menu(page).getByText('No matches', { exact: true })).toBeVisible();
  await box(page).fill('much');
  await expect(menu(page).getByText('No pages found yet. Some pages were not searched.', { exact: true })).toBeVisible();
  await box(page).fill('x'.repeat(201));
  await expect(menu(page).getByText('Use up to 200 characters to search pages.', { exact: true })).toBeVisible();
  await box(page).fill('notebooks');
  await expect(menu(page).getByRole('paragraph').filter({ hasText: outdated })).toBeVisible();
  await box(page).fill('goals');
  await expect(menu(page).getByText('Could not search pages. Try again.', { exact: true })).toBeVisible();
  await expect(menu(page).locator('[data-message]')).toHaveCount(1);
  await box(page).press('Enter');
  await expect(page).toHaveURL(/#goals$/);
});

test('the command menu finds pages in a phone-sized window with a keyboard and keeps its query when resized', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openEditor(page, 'Text\n');
  await answerSearch(page, (_, route) => route.fulfill({ json: { results: [budget, paint], truncated: true } }));
  await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [] } }));
  await visitPage(page, 'Notebooks');
  await expect(page.locator('.everything-page')).toBeVisible();
  await page.keyboard.press('Control+k');
  await expect(box(page)).toBeFocused();
  await expect(box(page)).toHaveCSS('font-size', '16px');
  await settle(page);
  const searchTop = (await box(page).boundingBox())!.y;
  for (const query of ['s', 'budget 900']) {
    await box(page).fill(query);
    await expect(pages(page)).toHaveCount(2);
    await expect(menu(page).getByText('More pages may match.', { exact: true })).toBeVisible();
    expect((await box(page).boundingBox())!.y).toBe(searchTop);
    for (const size of widths) {
      // The typed words stay when the window changes between the desktop and phone layouts.
      await page.setViewportSize({ width: size.width, height: size.height });
      await expect(box(page)).toHaveValue(query);
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        await settle(page);
        await expectNoHorizontalScroll(page);
        await expectAccessible(page, '.command-menu');
        await page.screenshot({ path: `${dir}/search-${query === 's' ? 'commands' : 'pages'}-${colorScheme}-${size.name}.png`, animations: 'disabled' });
      }
    }
  }
  await pages(page).first().click();
  await expect(page.getByRole('heading', { level: 1, name: 'Budget', exact: true })).toBeVisible();
});

for (const size of [{ height: 844, keyboard: 336 }, { height: 480, keyboard: 0 }]) test(`the phone's command menu reaches its last result on a ${size.height}px screen with a ${size.keyboard}px keyboard`, async ({ page }) => {
  await page.setViewportSize({ width: 390, height: size.height });
  await openEditor(page, 'Text\n');
  await answerSearch(page, (_, route) => route.fulfill({ json: { results: Array.from({ length: 20 }, (_, index) => ({ ...budget, file: `budget-${index}.md`, title: `Budget ${index}` })), truncated: true } }));
  await page.route('**/ui/api/v1/goals', route => route.fulfill({ json: { goals: [] } }));
  await visitPage(page, 'Notebooks');
  await page.keyboard.press('Control+k');
  // A phone's keyboard covers the page without making the window smaller.
  await page.evaluate(inset => document.documentElement.style.setProperty('--keyboard-inset', `${inset}px`), size.keyboard);
  await box(page).fill('budget 900');
  await expect(pages(page).last()).toBeAttached();
  await pages(page).last().scrollIntoViewIfNeeded();
  await settle(page);
  const [field, last, note] = await Promise.all([box(page), pages(page).last(), menu(page).getByText('More pages may match.', { exact: true })].map(part => part.boundingBox()));
  expect(field!.y).toBeGreaterThanOrEqual(0);
  expect(last!.y).toBeGreaterThanOrEqual(field!.y + field!.height);
  expect(last!.y + last!.height).toBeLessThanOrEqual(note!.y);
  expect(note!.y + note!.height).toBeLessThanOrEqual(size.height - size.keyboard);
});

test('Linked from lists the pages that link here, below the text and out of print and downloads', async ({ page }) => {
  await openEditor(page, 'Text\n');
  // Nothing links to the first page, and a failed list says nothing.
  await expect(page.getByText('Linked from')).toHaveCount(0);
  let answer = () => {};
  const held = new Promise<void>(done => { answer = done; });
  let asked = 0;
  await page.route('**/ui/api/v1/folder/notebooks/house-plan/pages/*/links', async route => {
    if (!route.request().url().includes('/budget.md/')) return route.fulfill({ status: 503, json: { error: { code: 'notebook_unavailable', message: 'Offline.' } } });
    asked++;
    await held;
    await route.fulfill({ json: { links: [
      { file: 'plan.md', title: 'Renovation plan', snippet: 'The costs are in Budget, which is not final.' },
      { file: 'paint-colours.md', title: 'Paint colours', snippet: 'See Budget' },
    ] } });
  });
  await page.evaluate(() => { location.hash = '#notebook/house-plan/budget.md'; });
  await expect(page.getByRole('heading', { level: 1, name: 'Budget', exact: true })).toBeVisible();
  const editor = page.getByLabel('Page text');
  await editor.fill('Rent is 900.');
  await expect.poll(() => asked).toBe(1);
  await expect(page.getByText('Linked from')).toHaveCount(0);
  const before = await editor.boundingBox();
  answer();
  const linked = page.getByRole('region', { name: 'Linked from', exact: true });
  await expect(linked.getByRole('link')).toHaveText(['Renovation planThe costs are in Budget, which is not final.', 'Paint coloursSee Budget']);
  expect(await editor.boundingBox()).toEqual(before);
  await expect(editor).toHaveText('Rent is 900.');
  await expectAccessible(page, '.linked-from');
  await checkScreen(page, 'linked-from', { dir, dark: true });

  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  const download = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Download Markdown (.md)', exact: true }).click();
  expect(await readFile(await (await download).path(), 'utf8')).not.toContain('Linked from');
  await page.emulateMedia({ media: 'print' });
  await expect(linked).toBeHidden();
  await page.emulateMedia({ media: 'screen' });

  await editor.press('ControlOrMeta+s');
  await expect(page.getByText('Saved.', { exact: true })).toBeVisible();
  await linked.getByRole('link', { name: /^Paint colours/ }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Paint colours', exact: true })).toBeVisible();
  await expect(page.getByText('Linked from')).toHaveCount(0);
});
