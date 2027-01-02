import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Page, Route } from '@playwright/test';
import { expect, test } from './fixture.js';
import { LiveMock } from './live-mock.js';
import { visitPage } from './navigation.js';
import { expectNoHorizontalScroll, expectTapTargets } from './notebook-screens.js';
import { expectPageValue } from './page-editor.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';

// A notebook's page list and an agent's finished work stay out of the way: calm rows, one reply box, results that leave
// when they are decided, faces that stay, and list lines drawn as list lines.
const body = '- Order the tiles\n- [ ] Measure the hall\n\nOpen the kitchen on Monday.\n\nPaint the hall.\n\n' + Array.from({ length: 40 }, (_, i) => `Note ${i + 1}.\n`).join('\n');
const text = `# Renovation plan\n\n${body}`;
const ago = (hours: number) => new Date(Date.now() - hours * 3_600_000).toISOString();
const info = (file: string, title: string, hours: number) => ({ file, title, hash: createHash('sha256').update(text).digest('hex'), size: Buffer.byteLength(text), updated_at: ago(hours) });
const codex = { id: 'codex', name: 'Codex', kind: 'agent' } as const;
const claude = { id: 'claude', name: 'Claude Code', kind: 'agent' } as const;
const ana = { id: 'u-ana', name: 'Ana', kind: 'person' } as const;
const ben = { id: 'u-ben', name: 'Ben', kind: 'person' } as const;
type List = { pages: unknown[]; skipped?: unknown[] };

const bar = (page: Page) => page.getByRole('region', { name: 'Suggestions' });
const results = (page: Page) => page.getByRole('list', { name: 'Agent results' });
const replies = (page: Page) => page.getByRole('textbox', { name: /^Describe the change for / });

async function openNotebook(page: Page, list: List = { pages: [info('plan.md', 'Renovation plan', 2)] }) {
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { truncated: false, skipped: [], ...list } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(runtime.url);
  // Tabs of one browser share the sign-in.
  const token = page.getByLabel('Access token');
  const requests = page.getByRole('heading', { name: 'Board', exact: true });
  await expect(token.or(requests).first()).toBeVisible();
  if (await token.isVisible()) {
    await token.fill(runtime.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await expect(requests).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'House renovation plan', level: 1 })).toBeVisible();
}

async function openPlan(page: Page, mock: LiveMock, user: typeof ana | typeof ben = ana) {
  await openNotebook(page);
  await mock.attach(page, 'house-plan', 'plan.md', user);
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expectPageValue(page.getByLabel('Page text'), mock.text.replace('# Renovation plan\n\n', ''));
}

// finish ends one piece of agent work with its edits as suggestions. given is the heading and the words it was given.
function finish(mock: LiveMock, id: string, agent: typeof codex | typeof claude, edits: { find: string; insert: string }[], given?: { heading: string; instruction: string }) {
  mock.delegate('working', 'Making the change', id);
  const work = mock.delegationOf(id)!;
  work.agent = agent;
  if (given) Object.assign(work, { target: { kind: 'section', heading_path: ['Renovation plan', given.heading] }, instruction: given.instruction });
  mock.finish(id, edits);
}

for (const [size, width] of [['a laptop', 1280], ['a phone', 390]] as const) test(`a notebook's pages are rows with a title and a short time, on ${size}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await openNotebook(page, { pages: [info('plan.md', 'Renovation plan', 2), info('ideas.md', '', 50)], skipped: [{ file: 'archive.md', problem: 'This file is larger than 256 KB.' }] });
  const rows = page.getByRole('list', { name: 'Pages' }).getByRole('listitem');
  // A page without a title goes by its file name.
  await expect(rows).toHaveText([/^Renovation plan2h$/, /^ideas\.md2d$/]);
  await expect(rows.first().locator('time')).toHaveAttribute('title', /\d{4}/);
  await expect(page.getByText('Updated', { exact: false })).toHaveCount(0);
  await expect(page.getByRole('list', { name: 'Skipped files' })).toHaveText('archive.md: This file is larger than 256 KB.');
  // The download stands with the other page actions, on the title's row and above the list.
  const download = (await page.getByRole('button', { name: 'Download all notes (.zip)', exact: true }).boundingBox())!;
  expect(download.y + download.height).toBeLessThanOrEqual((await rows.first().boundingBox())!.y);
  await expectNoHorizontalScroll(page);
  await expectTapTargets(page);
  // The whole row opens the page, also where the time is.
  const row = (await rows.last().boundingBox())!;
  await page.mouse.click(row.x + row.width - 6, row.y + row.height / 2);
  await expect(page).toHaveURL(/#notebook\/house-plan\/ideas\.md$/);
});

for (const [size, width, height] of [['a laptop', 1280, 30], ['a phone', 390, 44]] as const) test(`an empty notebook asks for the title of its first page, and never replaces one, on ${size}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const list: List = { pages: [] };
  await openNotebook(page, list);
  const title = page.getByLabel('Page title', { exact: true });
  await expect(title).toBeVisible();
  await expect(page.locator('main').getByRole('button', { name: 'New page', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Cancel', exact: true })).toHaveCount(0);
  await expect(page.locator('main p')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Download all notes (.zip)' })).toHaveCount(0);
  const sent: unknown[] = [];
  let refusal: { code: string; message: string } | null = { code: 'notebook_full', message: 'This notebook is full.' };
  await page.route('**/folder/notebooks/house-plan/pages/Ideas.md', (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    sent.push(route.request().postDataJSON());
    return refusal ? route.fulfill({ status: 409, json: { error: refusal } }) : route.fulfill({ json: { page: info('Ideas.md', 'Ideas', 0) } });
  });
  const create = page.getByRole('button', { name: 'Create', exact: true });
  await expect(create).toBeDisabled();
  await title.fill(' Ideas ');
  const [field, button] = [(await title.boundingBox())!, (await create.boundingBox())!];
  expect([Math.round(field.height), Math.round(button.height)]).toEqual([height, height]);
  expect(Math.abs(field.y - button.y)).toBeLessThan(1);
  await create.click();
  await expect(page.locator('[data-message="error"]')).toHaveText('This notebook is full.');
  await expect(title).toHaveValue(' Ideas ');
  refusal = null;
  await create.click();
  await expect(page).toHaveURL(/#notebook\/house-plan\/Ideas\.md$/);
  // Without a hash the save never replaces a page.
  expect(sent).toEqual(Array.from({ length: 2 }, () => ({ content: '# Ideas\n\n', base_hash: '' })));
});

for (const width of [1280, 390]) for (const close of ['Cancel', 'Escape']) test(`New page is one row above the pages, and ${close} closes it, at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await openNotebook(page);
  const start = page.locator('main').getByRole('button', { name: 'New page', exact: true });
  await start.click();
  await expect(page.getByLabel('Page title', { exact: true })).toBeFocused();
  const [form, cancel] = [page.getByRole('form', { name: 'New page', exact: true }), page.getByRole('button', { name: 'Cancel', exact: true })];
  expect((await form.boundingBox())!.height).toBeLessThanOrEqual(44);
  if (close === 'Escape') await page.keyboard.press('Escape');
  else await cancel.click();
  await expect(page.getByLabel('Page title', { exact: true })).toHaveCount(0);
  await expect(start).toBeFocused();
});

test('finished work leaves when its last suggestion is kept or dropped; other outcomes stay on one line until dismissed', async ({ page }) => {
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }, { find: 'Paint', insert: 'Sand and paint' }]);
  await expect(bar(page)).toContainText('2 suggestions from Codex');
  await expect(bar(page)).not.toContainText('Select a change');
  await page.locator('.live-suggest-insert').first().click();
  await page.getByRole('group', { name: /^Suggested by Codex/ }).getByRole('button', { name: 'Keep', exact: true }).click();
  // One is left, so the work and its reply box stay.
  await expect(bar(page)).toContainText('1 suggestion from Codex');
  await expect(replies(page)).toHaveCount(1);
  await bar(page).getByRole('button', { name: 'Drop all' }).click();
  await expect(bar(page)).toHaveCount(0);
  await expect(page.locator('.live-agent-area')).toHaveCount(0);
  await expect(replies(page)).toHaveCount(0);

  finish(mock, 'd-2', claude, []);
  mock.delegate('working', 'Making the change', 'd-3');
  mock.delegationOf('d-3')!.agent = codex;
  mock.fail('d-3');
  await expect(results(page).getByRole('listitem')).toHaveCount(2);
  await expect(results(page)).toContainText('No changes.');
  await expect(results(page)).toContainText("The agent couldn't finish this");
  await expect(replies(page)).toHaveCount(0);
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    for (const row of await results(page).getByRole('listitem').all()) expect((await row.boundingBox())!.height, `at ${width}`).toBeLessThan(53);
  }
  await results(page).getByRole('button', { name: "Dismiss Claude Code's result" }).click();
  await results(page).getByRole('button', { name: "Dismiss Codex's result" }).click();
  await expect(results(page)).toHaveCount(0);
});

test('one reply box at a time, for the newest open work, and every piece of work can still be answered', async ({ page }) => {
  const mock = new LiveMock(text);
  mock.agentLabels = { codex: 'Codex', claude: 'Claude Code' };
  await openPlan(page, mock);
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }], { heading: 'Kitchen', instruction: 'Move the opening.' });
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex');
  finish(mock, 'd-2', claude, [{ find: 'Paint', insert: 'Sand and paint' }]);
  await expect(replies(page)).toHaveCount(1);
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Claude Code');
  await replies(page).fill('Say which paint.');
  // A result that arrives while someone writes does not take their box, and no change needs one of its own.
  finish(mock, 'd-3', codex, [], { heading: 'Hall', instruction: 'Check the dates.' });
  await expect(results(page)).toContainText('No changes');
  await expect(replies(page)).toHaveCount(1);
  await expect(replies(page)).toHaveValue('Say which paint.');
  // The other agent's face moves the box to its work; the words typed before are kept.
  await bar(page).getByRole('button', { name: 'Tell Codex what to change: “Kitchen”' }).click();
  await expect(replies(page)).toHaveCount(1);
  await expect(replies(page)).toBeFocused();
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex: “Kitchen”');
  await bar(page).getByRole('button', { name: 'Tell Claude Code what to change' }).click();
  await expect(replies(page)).toHaveValue('Say which paint.');
  // Work without changes can be answered from its line.
  const tell = results(page).getByRole('button', { name: 'Tell Codex what to change: “Hall”' });
  await tell.click();
  await expect(tell).toHaveAttribute('aria-expanded', 'true');
  await expect(replies(page)).toHaveCount(1);
  await expect(results(page).getByRole('textbox')).toBeFocused();
  await tell.click();
  await expect(tell).toHaveAttribute('aria-expanded', 'false');
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Claude Code');
});

for (const width of [390, 360]) test(`the hint of the reply box is not cut off on a phone of ${width} px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const mock = new LiveMock(text);
  mock.agentLabels = { codex: 'Codex', claude: 'Claude Code' };
  await openPlan(page, mock);
  // The hint and the words are on one line in full, and the box stays in the page.
  const fits = async () => {
    await expect.poll(() => replies(page).evaluate((field: HTMLTextAreaElement) => {
      const style = getComputedStyle(field);
      const pen = document.createElement('canvas').getContext('2d')!;
      pen.font = `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
      return field.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight) - pen.measureText(field.placeholder).width;
    })).toBeGreaterThanOrEqual(0);
    await expectNoHorizontalScroll(page);
  };
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }]);
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex');
  await fits();
  // A longer name, with the face of the other agent beside the box.
  finish(mock, 'd-2', claude, [{ find: 'Paint', insert: 'Sand and paint' }]);
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Claude Code');
  await fits();
});

test('when the chosen work settles, the box goes to the work still waiting', async ({ page }) => {
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }, { find: 'Paint', insert: 'Sand and paint' }]);
  finish(mock, 'd-2', claude, [{ find: 'Order', insert: 'Buy' }]);
  await bar(page).getByRole('button', { name: 'Tell Codex what to change' }).click();
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex');
  for (const [words, decision] of [['Tuesday', 'Keep'], ['Sand and paint', 'Drop']] as const) {
    await page.locator('.live-suggest-insert', { hasText: words }).click();
    await page.getByRole('group', { name: /^Suggested by Codex/ }).getByRole('button', { name: decision, exact: true }).click();
    await expect(page.locator('.live-suggest-insert', { hasText: words })).toHaveCount(0);
  }
  await expect(bar(page)).toContainText('1 suggestion from Claude Code');
  await expect(replies(page)).toHaveCount(1);
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Claude Code');
});

test('two works from one agent are told apart by what each was given', async ({ page }) => {
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }], { heading: 'Kitchen', instruction: 'Move the opening.' });
  // One work needs no more than the agent's name.
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex');
  finish(mock, 'd-2', codex, [{ find: 'Paint', insert: 'Sand and paint' }], { heading: 'Hall', instruction: 'Say how the walls are made ready before anyone starts to paint them.' });
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex: “Hall”');
  await expect(page.locator('.live-instruct.is-reply')).toHaveAttribute('title', 'Describe the change for Codex: “Hall”');
  await expect(bar(page).getByRole('button', { name: 'Dismiss Codex\'s result: “Hall”', exact: true })).toBeVisible();
  const kitchen = bar(page).getByRole('button', { name: 'Tell Codex what to change: “Kitchen”', exact: true });
  await expect(kitchen).toHaveAttribute('title', 'Tell Codex what to change: “Kitchen”');
  await kitchen.click();
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex: “Kitchen”');
  await expect(bar(page).getByRole('button', { name: 'Tell Codex what to change: “Hall”', exact: true })).toBeVisible();
  // Works about the same part go by the first words of their instructions.
  finish(mock, 'd-3', codex, [{ find: 'Order', insert: 'Buy' }], { heading: 'Hall', instruction: 'Name the shop.' });
  const shop = bar(page).getByRole('button', { name: 'Tell Codex what to change: “Name the shop.”', exact: true });
  await expect(bar(page).getByRole('button', { name: 'Tell Codex what to change: “Say how the walls are made ready before…”', exact: true })).toBeVisible();
  await shop.click();
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Codex: “Name the shop.”');
  // None of these words are written on the page.
  await expect(bar(page)).not.toContainText('Hall');
  await expect(bar(page)).not.toContainText('Name the shop');
});

test('a box left empty gives way to newer work, and one with words stays when its suggestions are decided', async ({ page }) => {
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }]);
  await replies(page).click();
  await page.getByRole('heading', { name: 'Renovation plan', level: 1 }).click();
  await expect(replies(page)).not.toBeFocused();
  finish(mock, 'd-2', claude, [{ find: 'Paint', insert: 'Sand and paint' }]);
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Claude Code');
  // Someone in the box keeps it, also before the first word.
  await replies(page).click();
  finish(mock, 'd-3', codex, [{ find: 'Order', insert: 'Buy' }]);
  await expect(bar(page)).toContainText('3 suggestions');
  await expect(replies(page)).toBeFocused();
  await expect(replies(page)).toHaveAccessibleName('Describe the change for Claude Code');
  await replies(page).fill('Say which paint.');
  await bar(page).getByRole('button', { name: 'Drop all' }).click();
  await expect(bar(page)).toHaveCount(0);
  await expect(results(page).getByRole('listitem')).toHaveCount(1);
  await expect(results(page)).toContainText('All decided');
  await expect(results(page)).not.toContainText('suggestion');
  await expect(replies(page)).toHaveValue('Say which paint.');
});

for (const [size, width] of [['1280', 1280], ['390', 390]] as const) test(`the faces of people on the page stay visible while suggestions are shown, at ${size}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  mock.join('c-ben', ben, { anchor: 30, head: 30 });
  const face = page.locator('.live-roster .live-face').first();
  await expect(face).toBeVisible();
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }]);
  finish(mock, 'd-2', claude, [{ find: 'Paint', insert: 'Sand and paint' }]);
  await expect(bar(page)).toContainText('2 suggestions');
  // onTop is true when nothing is drawn over the face.
  const onTop = () => face.evaluate((node) => {
    const box = node.getBoundingClientRect();
    const top = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
    return Boolean(top && (node.contains(top) || top.contains(node)) && !top.closest('.live-suggest-bar'));
  });
  expect(await onTop()).toBe(true);
  // The reply box passes under the title row as the page scrolls.
  const offset = await page.locator('.live-suggest-reply').evaluate((node) => node.getBoundingClientRect().top);
  for (const back of [40, 24, 8]) {
    await page.evaluate((top) => window.scrollTo(0, top), offset - back);
    await expect(face).toBeInViewport({ ratio: 1 });
    expect(await onTop(), `with the reply box ${back} px from the top`).toBe(true);
  }
});

test('a suggested list or task line shows its bullet or box, never the signs', async ({ page }) => {
  const mock = new LiveMock(text);
  await openPlan(page, mock);
  const inserted = page.locator('.live-suggest-insert');
  finish(mock, 'd-1', codex, [{ find: '- [ ] Measure the hall\n', insert: '- [ ] Measure the hall\n- [ ] Call the plumber\n- [x] Pick the paint\n- Sweep\n' }]);
  await expect(inserted).toHaveCount(1);
  await expect(inserted).not.toContainText('[');
  await expect(inserted).not.toContainText('- ');
  await expect(inserted.getByRole('img', { name: 'To do' })).not.toHaveCount(0);
  await expect(inserted.getByRole('img', { name: 'Done' })).toHaveCount(1);
  await expect(inserted).toContainText('•Sweep');
  // The new lines stand under the one they replace, clear of the text below, with their words lined up with the list's.
  const sweep = (await inserted.locator('.live-suggest-words', { hasText: 'Sweep' }).boundingBox())!;
  const below = (await page.locator('.cm-line', { hasText: 'Open the kitchen' }).boundingBox())!;
  expect(sweep.y + sweep.height).toBeLessThanOrEqual(below.y + 1);
  // No empty line follows them: only the usual gap between blocks is left.
  expect(below.y - sweep.y - sweep.height).toBeLessThan(sweep.height * 1.6);
  const tiles = await page.locator('.cm-line', { hasText: 'Order the tiles' }).evaluate((node) => {
    const words = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
    while (words.nextNode()) {
      const at = words.currentNode.textContent!.indexOf('Order');
      if (at < 0) continue;
      const range = document.createRange();
      range.setStart(words.currentNode, at);
      range.setEnd(words.currentNode, at + 5);
      return range.getBoundingClientRect().left;
    }
    return 0;
  });
  expect(Math.abs(sweep.x - tiles)).toBeLessThanOrEqual(2);
  await page.locator('.live-suggest-chip').click();
  await expect(page.getByRole('group', { name: /^Suggested by Codex/ })).toHaveAccessibleName(/to do: Call the plumber/);
  await page.getByRole('group', { name: /^Suggested by Codex/ }).getByRole('button', { name: 'Keep', exact: true }).click();
  // Keeping it writes the text as the agent gave it.
  await expect.poll(() => mock.text).toContain('- [ ] Call the plumber\n- [x] Pick the paint\n- Sweep\n');
  await expect(inserted).toHaveCount(0);
  // Ticking a box is a change inside the mark.
  finish(mock, 'd-2', codex, [{ find: '[ ] Measure', insert: '[x] Measure' }]);
  await expect(inserted.getByRole('img', { name: 'Done' })).toHaveCount(1);
  await expect(inserted).not.toContainText('[');
});

test('two people see the same open suggestions, with a short time on an old one', async ({ page, context }) => {
  const mock = new LiveMock(text);
  finish(mock, 'd-1', codex, [{ find: 'Monday', insert: 'Tuesday' }, { find: 'Paint', insert: 'Sand and paint' }]);
  for (const suggestion of mock.suggestions) suggestion.created_at = ago(2);
  await openPlan(page, mock);
  const other = await context.newPage();
  await openPlan(other, mock, ben);
  for (const each of [page, other]) {
    await expect(each.locator('.live-suggest-insert')).toHaveText(['Tuesday', 'Sand and paint']);
    await expect(bar(each)).toContainText('2 suggestions from Codex');
    await expect(bar(each).locator('time')).toHaveText('2h');
  }
  await page.locator('.live-suggest-insert').first().click();
  const offer = page.getByRole('group', { name: /^Suggested by Codex/ });
  await expect(offer.locator('time')).toHaveText('2h');
  await offer.getByRole('button', { name: 'Keep', exact: true }).click();
  for (const each of [page, other]) {
    await expect(each.locator('.live-suggest-insert')).toHaveText(['Sand and paint']);
    await expect(bar(each)).toContainText('1 suggestion from Codex');
  }
});
