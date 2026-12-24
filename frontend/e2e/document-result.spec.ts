import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { addNote, diff, openReview, result, review } from './review-mock.js';

// A document an agent wrote is shown as a page in the ticket's result, and notes on it are the notes on its lines.

type Change = { path: string; added: number; deleted: number; preview?: string; preview_truncated?: boolean; binary?: boolean };
const lines = (text: string) => text.split('\n');
const added = (path: string, text: string, extra: Partial<Change> = {}): Change =>
  ({ path, added: lines(text).length, deleted: 0, preview: `@@ -0,0 +1,${lines(text).length} @@\n${lines(text).map((line) => '+' + line).join('\n')}\n`, ...extra });
const removed = (path: string, text: string): Change =>
  ({ path, added: 0, deleted: lines(text).length, preview: `@@ -1,${lines(text).length} +0,0 @@\n${lines(text).map((line) => '-' + line).join('\n')}\n` });
const changed = (path: string, preview: string): Change => ({ path, added: 1, deleted: 1, preview });

const guide = '# Moving guide\n\nPack the **kitchen** first.\nLabel every box.\n\n## Rooms\n\n1. Kitchen\n1. Hall\n\n| Room | Boxes |\n| --- | --- |\n| Kitchen | 12 |\n\n```\nnpm run pack\n```';
const plan = '@@ -1,5 +1,5 @@\n # Plan\n \n-The van comes on Monday at nine.\n+The van comes on Friday at nine.\n \n - Keys\n@@ -20,4 +20,5 @@\n Call the movers.\n \n+Pay the deposit.\n+\n ## Later\n \n';

const open = (page: Page, changes: Change[], fields = {}) => openReview(page, { jobs: [result({ changes, ...fields })] });
const view = (page: Page, path: string) => review(page).getByRole('group', { name: 'View of ' + path });
const showLines = (page: Page, path: string) => view(page, path).getByRole('button', { name: 'Lines', exact: true }).click();
const showDocument = (page: Page, path: string) => view(page, path).getByRole('button', { name: 'Document', exact: true }).click();

test('a new document is a page, with no marks and no signs', async ({ page }) => {
  await open(page, [added('guide.md', guide), added('notes.markdown', 'Short.'), added('src/a.go', 'package a')]);
  const guidePage = diff(page, 'guide.md');
  await expect(guidePage.getByRole('heading', { name: 'Moving guide', exact: true })).toBeVisible();
  // The ticket's own headings end at level 3.
  await expect(guidePage.getByRole('heading', { level: 4 })).toHaveText('Moving guide');
  await expect(guidePage.getByRole('heading', { level: 5 })).toHaveText('Rooms');
  await expect(guidePage.locator('p').first()).toHaveText('Pack the kitchen first. Label every box.');
  await expect(guidePage.locator('strong')).toHaveText('kitchen');
  await expect(guidePage.locator('ol')).toHaveCount(1);
  await expect(guidePage.getByRole('listitem')).toHaveCount(2);
  await expect(guidePage.getByRole('cell', { name: '12', exact: true })).toBeVisible();
  await expect(guidePage.locator('pre')).toHaveText('npm run pack');
  await expect(guidePage.locator('ins, del, .diff-line, .diff-marker')).toHaveCount(0);
  await expect(diff(page, 'notes.markdown').locator('p')).toHaveText('Short.');
  // The row keeps its name and counts, and a file of another kind keeps its lines and has no switch.
  await expect(review(page).locator('.changed-files summary').first()).toHaveText('guide.md +17');
  await expect(diff(page, 'src/a.go').locator('.diff-added')).toHaveCount(1);
  await expect(review(page).locator('.view-switch')).toHaveCount(2);
});

test('text in a document is never HTML, a remote picture or an unsafe link', async ({ page }) => {
  const asked: string[] = [];
  page.on('request', (request) => { if (request.url().includes('example.test')) asked.push(request.url()); });
  await open(page, [added('a.md', '<img src="https://example.test/a.png" onerror="window.hurt = 1">\n\n![Map](https://example.test/b.png)\n\n[Run](javascript:alert(1))\n\n[Site](https://example.test/c)')]);
  const drawn = diff(page, 'a.md');
  await expect(drawn).toContainText('<img src=');
  await expect(drawn.locator('img')).toHaveCount(0);
  await expect(drawn.getByRole('link', { name: 'Run' })).toHaveCount(0);
  await expect(drawn.getByRole('link', { name: 'Site' })).toHaveAttribute('rel', 'noopener noreferrer');
  expect(asked).toEqual([]);
  expect(await page.evaluate(() => (window as { hurt?: number }).hurt)).toBeUndefined();
});

test('a changed document marks the changed words and keeps a line between two parts', async ({ page }) => {
  await open(page, [changed('plan.md', plan)]);
  const drawn = diff(page, 'plan.md');
  await expect(drawn.locator('del')).toHaveText(['Removed: Monday']);
  await expect(drawn.locator('ins')).toHaveText(['Added: Friday', 'Added: Pay the deposit.']);
  await expect(drawn.locator('.edited-text').first()).toContainText('The van comes on');
  await expect(drawn.getByRole('heading', { name: 'Plan', exact: true })).toBeVisible();
  await expect(drawn.getByRole('heading', { name: 'Later', exact: true })).toBeVisible();
  await expect(drawn.locator('.diff-hunk[data-gap]')).toHaveText(['Starting at line 20']);
  await expect(drawn.locator('.diff-line, .unchanged-fold')).toHaveCount(0);
});

test('a task shows a box that cannot be pressed, empty or ticked', async ({ page }) => {
  await open(page, [
    added('new.md', '- [ ] Agree who decides\n- [x] Book the van\n- [link] stays'),
    changed('tasks.md', '@@ -1,3 +1,4 @@\n - [x] Book the van\n-- [ ] Pack\n+- [x] Pack\n+- [ ] Clean\n - Sleep\n'),
  ]);
  const fresh = diff(page, 'new.md');
  await expect(fresh.getByRole('listitem').getByRole('img')).toHaveCount(2);
  await expect(fresh.getByRole('listitem').filter({ hasText: 'Agree who decides' }).getByRole('img', { name: 'Not done', exact: true })).toBeVisible();
  await expect(fresh.getByRole('listitem').filter({ hasText: 'Book the van' }).getByRole('img', { name: 'Done', exact: true })).toBeVisible();
  await expect(fresh).toContainText('[link] stays');
  await expect(fresh.getByRole('checkbox')).toHaveCount(0);
  const tasks = diff(page, 'tasks.md');
  await expect(tasks.getByRole('listitem').getByRole('img', { name: 'Done', exact: true })).toHaveCount(2);
  await expect(tasks.locator('li', { has: page.locator('del') }).getByRole('img', { name: 'Not done', exact: true })).toBeVisible();
  await expect(tasks.locator('li', { has: page.locator('ins') }).getByRole('img')).toHaveCount(2);
  await expect(tasks).not.toContainText('[ ]');
  await addNote(page, '“Agree who decides”', 'Mira does.', 'new.md');
  await expect(fresh.locator('.line-note')).toContainText('Mira does.');
});

test('a part that starts inside a table or code is still drawn as one', async ({ page }) => {
  await open(page, [
    changed('rows.md', '@@ -30,3 +30,3 @@\n | Bath | 4 |\n-| Hall | 2 |\n+| Hall | 3 |\n | Loft | 9 |\n'),
    changed('code.md', '@@ -30,5 +30,5 @@\n # not a heading\n-run old\n+run new\n ```\n \n After.\n'),
  ]);
  const rows = diff(page, 'rows.md');
  await expect(rows.getByRole('row')).toHaveText(['Bath4', 'HallRemoved: 2Added: 3', 'Loft9']);
  await expect(rows.locator('p')).toHaveCount(0);
  const code = diff(page, 'code.md');
  await expect(code.getByRole('heading')).toHaveCount(0);
  await expect(code.locator('ins')).toContainText('run new');
  await expect(code.getByText('After.', { exact: true })).toBeVisible();
});

test('a change of spacing or line ends alone is said in words', async ({ page }) => {
  await open(page, [changed('wrap.md', '@@ -1,2 +1 @@\n-One two\n-three.\n+One two three.\n'), changed('ends.md', '@@ -1 +1 @@\n-Same.\r\n+Same.\n')]);
  for (const path of ['wrap.md', 'ends.md']) {
    await expect(diff(page, path)).toContainText('Only spacing or line breaks changed.');
    await expect(diff(page, path).locator('ins, del')).toHaveCount(0);
  }
});

test('a deleted document is struck and folded', async ({ page }) => {
  await open(page, [removed('old.md', '# Old plan\n\nNot needed.')]);
  const row = review(page).locator('.changed-files details');
  await expect(row).not.toHaveAttribute('open');
  await expect(row.locator('summary code')).toHaveText('Removed: old.md');
  await expect(row.locator('summary code')).toHaveCSS('text-decoration-line', 'line-through');
  await expect(view(page, 'old.md')).toBeHidden();
  await row.locator('summary').click();
  await expect(diff(page, 'old.md').locator('del')).toHaveText(['Removed: Old plan', 'Removed: Not needed.']);
  await addNote(page, 'removed “Not needed.”', 'Keep it.', 'old.md');
  await showLines(page, 'old.md');
  await expect(diff(page, 'old.md').getByRole('button', { name: 'Remove the note on removed line 3', exact: true })).toBeVisible();
});

const notShown = "The rest of this file's change is not shown here.";
const start = '# Long guide\n\nThe start.';
const cut = { preview_truncated: true, added: 6 };
const unchecked = { verification: { checks: [], limitations: ['Factory found no tests or checks to run in this project.'] } };

test('a new document that was cut short is read whole from the finished file, in both views', async ({ page }) => {
  let reads = 0;
  await page.route('**/ui/api/v1/jobs/run-1/files?path=docs%2Flong%20guide.md', (route) => {
    reads++;
    return route.fulfill({ contentType: 'text/plain', body: start + '\n\nThe end.\n' });
  });
  const mock = await open(page, [added('docs/long guide.md', start, cut)], { pull_request: undefined, download: true, can_accept: true });
  const drawn = diff(page, 'docs/long guide.md');
  await expect(drawn).toContainText('The end.');
  await expect(drawn).not.toContainText(notShown);
  await addNote(page, '“The end.”', 'Too short.', 'docs/long guide.md');
  await showLines(page, 'docs/long guide.md');
  await expect(drawn.locator('.diff-number')).toHaveText(['1', '2', '3', '4', '5']);
  await expect(drawn).not.toContainText(notShown);
  await expect(drawn.locator('.line-note')).toContainText('Too short.');
  expect(reads).toBe(1);
  await page.getByRole('button', { name: 'Send back with 1 note', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual(['Notes on lines of the change:\n\n- `docs/long guide.md`, line 5: `The end.`\n  Too short.']);
});

for (const [name, change, fields, status] of [
  ['the file cannot be read', added('long.md', start, cut), { download: true, pull_request: undefined }, 404],
  ['the file is too long to draw', added('long.md', start, cut), { download: true, pull_request: undefined }, 200],
  ['the run kept no files', added('long.md', start, cut), {}, 0],
  ['the document was only changed', { ...changed('long.md', plan), preview_truncated: true }, { download: true, pull_request: undefined }, 0],
] as const) {
  test(`a cut document says that the rest is not shown when ${name}`, async ({ page }) => {
    let reads = 0;
    await page.route('**/ui/api/v1/jobs/run-1/files?**', (route) => {
      reads++;
      return route.fulfill(status === 200 ? { contentType: 'text/plain', body: 'Line\n'.repeat(3000) } : { status: status || 500 });
    });
    await open(page, [change], fields);
    if (status) await expect.poll(() => reads).toBe(1);
    await expect(diff(page, 'long.md').getByText(notShown, { exact: true })).toBeVisible();
    await showLines(page, 'long.md');
    await expect(diff(page, 'long.md').getByText(notShown, { exact: true })).toBeVisible();
    expect(reads).toBe(status ? 1 : 0);
  });
}

test('a note on a block goes with its line number, and notes show in both views', async ({ page }) => {
  const mock = await open(page, [added('guide.md', guide), changed('plan.md', plan)]);
  const drawn = diff(page, 'guide.md');
  await addNote(page, '“Pack the kitchen first.”', 'Why first?', 'guide.md');
  await addNote(page, '“Hall”', 'And the loft.', 'guide.md');
  await addNote(page, '“The van comes on Friday at nine.”', 'Ask for eight.', 'plan.md');
  // Under its own block, not at the end of the page.
  await expect(drawn.locator('.document-block', { hasText: 'Label every box' }).locator('+ .line-note')).toContainText('Why first?');
  await showLines(page, 'guide.md');
  await expect(drawn.locator('.diff-line', { hasText: 'Pack the' }).locator('+ .line-note')).toContainText('Why first?');
  // A line inside a paragraph has a note of its own, and the paragraph shows it.
  await addNote(page, 'line 4', 'Which labels?', 'guide.md');
  await addNote(page, 'line 5', 'More air here.', 'guide.md');
  await showDocument(page, 'guide.md');
  await expect(drawn.locator('.line-note p:first-child')).toHaveText(['Why first?', 'Which labels?', 'More air here.', 'And the loft.']);
  await drawn.getByRole('button', { name: 'Edit the note on “Label every box.”', exact: true }).click();
  await page.getByLabel('Note on “Label every box.”', { exact: true }).fill('Which label?');
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await drawn.getByRole('button', { name: 'Remove the note on line 5', exact: true }).click();
  await expect(drawn.locator('.line-note')).toHaveCount(3);
  expect((await new AxeBuilder({ page }).include('.thread-result').withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
  await page.getByRole('button', { name: 'Send back with 4 notes', exact: true }).click();
  await expect.poll(() => mock.bodies).toEqual([[
    'Notes on lines of the change:', '',
    '- `guide.md`, line 3: `Pack the **kitchen** first.`', '  Why first?',
    '- `guide.md`, line 4: `Label every box.`', '  Which label?',
    '- `guide.md`, line 9: `1. Hall`', '  And the loft.',
    '- `plan.md`, line 3: `The van comes on Friday at nine.`', '  Ask for eight.',
  ].join('\n')]);
});

test('a note stays in sight when the change has no block to put it under', async ({ page }) => {
  await open(page, [changed('blank.md', '@@ -4,2 +4,3 @@\n \n+\n \n')]);
  await showLines(page, 'blank.md');
  await addNote(page, 'line 5', 'Why this space?', 'blank.md');
  await showDocument(page, 'blank.md');
  const drawn = diff(page, 'blank.md');
  await expect(drawn).toContainText('Only spacing or line breaks changed.');
  await expect(drawn.locator('.line-note')).toContainText('Why this space?');
  await drawn.getByRole('button', { name: 'Remove the note on line 5', exact: true }).click();
  await expect(drawn.locator('.line-note')).toHaveCount(0);
});

test('the settings at the top of a document are shown', async ({ page }) => {
  await open(page, [added('new.md', '---\ntitle: Moving\nowner: Mira\n---\n\n# Guide'), changed('old.md', '@@ -1,6 +1,6 @@\n ---\n title: Moving\n-owner: Mira\n+owner: Jo\n ---\n \n # Guide\n')]);
  for (const path of ['new.md', 'old.md']) {
    await expect(diff(page, path).getByText('title: Moving').first()).toBeVisible();
    await expect(diff(page, path).getByRole('heading', { name: 'Guide', exact: true })).toBeVisible();
  }
  await expect(diff(page, 'new.md')).toContainText('owner: Mira');
  await expect(diff(page, 'old.md').locator('ins')).toContainText('Jo');
});

test('the page is one Tab stop, and the arrow keys move between its blocks', async ({ page }) => {
  await open(page, [added('guide.md', '# Guide\n\nPack.\n\n- Kitchen\n- Hall')]);
  const drawn = diff(page, 'guide.md');
  await review(page).locator('.changed-files summary').focus();
  await page.keyboard.press('Tab');
  await expect(view(page, 'guide.md').getByRole('button', { name: 'Document', exact: true })).toBeFocused();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  const add = (name: string) => drawn.getByRole('button', { name: 'Add a note to ' + name, exact: true });
  await expect(add('“Guide”')).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(add('“Pack.”')).toBeFocused();
  await expect(add('“Pack.”')).toHaveCSS('opacity', '1');
  await page.keyboard.press('End');
  await expect(add('“Hall”')).toBeFocused();
  await page.keyboard.press('ArrowUp');
  await page.keyboard.press('Enter');
  await expect(page.getByLabel('Note on “Kitchen”', { exact: true })).toBeFocused();
  await page.keyboard.type('Which one?');
  await page.keyboard.press('Escape');
  await expect(drawn.getByRole('button', { name: 'Edit the note on “Kitchen”', exact: true }).first()).toBeFocused();
  await expect(review(page)).toBeVisible();
});

test('the switch keeps its place and hides with the file', async ({ page }) => {
  await open(page, [added('guide.md', guide)]);
  const pair = view(page, 'guide.md');
  await expect(pair.getByRole('button', { name: 'Document', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await pair.getByRole('button', { name: 'Lines', exact: true }).focus();
  await page.keyboard.press('Enter');
  await expect(pair.getByRole('button', { name: 'Lines', exact: true })).toBeFocused();
  await expect(pair.getByRole('button', { name: 'Lines', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await expect(diff(page, 'guide.md').locator('.diff-line')).toHaveCount(17);
  await review(page).locator('.changed-files summary').click();
  await expect(pair).toBeHidden();
  await review(page).locator('.changed-files summary').click();
  await expect(diff(page, 'guide.md').locator('.diff-line')).toHaveCount(17);
});

test('an onlooker reads the document without note controls', async ({ page }) => {
  await openReview(page, { readOnly: true, jobs: [result({ changes: [added('guide.md', guide)] })], thread: { owner: 'alice', owner_name: 'Alice' } });
  await expect(diff(page, 'guide.md').getByRole('heading', { name: 'Moving guide', exact: true })).toBeVisible();
  await expect(page.locator('.line-note-add')).toHaveCount(0);
  await showLines(page, 'guide.md');
  await expect(diff(page, 'guide.md').locator('.diff-line')).toHaveCount(17);
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('a tap on a paragraph opens the note box, a tap on a link does not, and the switch is easy to tap', async ({ page }) => {
    await open(page, [added('a-long-name-for-a-moving-guide.md', guide + '\n\n[Movers](https://example.test/)')]);
    const drawn = diff(page, 'a-long-name-for-a-moving-guide.md');
    for (const button of await view(page, 'a-long-name-for-a-moving-guide.md').getByRole('button').all()) {
      const size = (await button.boundingBox())!;
      expect(Math.min(size.width, size.height)).toBeGreaterThanOrEqual(44);
    }
    await drawn.getByRole('link', { name: 'Movers' }).evaluate((link) => link.addEventListener('click', (event) => event.preventDefault()));
    await drawn.getByRole('link', { name: 'Movers' }).tap();
    await expect(page.locator('.line-note-box')).toHaveCount(0);
    await drawn.locator('p', { hasText: 'Pack the' }).tap();
    await expect(page.getByLabel('Note on “Pack the kitchen first.”', { exact: true })).toBeFocused();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  });

  test('a faint plus shows where a note can go, on the first block and then on the one last tapped', async ({ page }) => {
    await open(page, [added('guide.md', guide)]);
    const drawn = diff(page, 'guide.md');
    const plus = (name: string) => drawn.getByRole('button', { name: `Add a note to “${name}”`, exact: true });
    await expect(plus('Moving guide')).toHaveCSS('opacity', '1');
    await expect(plus('Moving guide')).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    await expect(plus('Rooms')).toHaveCSS('opacity', '0');
    // It stands in the edge of the page, not on the words, and the words keep the whole width.
    const mark = (await plus('Moving guide').boundingBox())!, words = (await drawn.getByRole('heading').first().boundingBox())!, edges = (await drawn.boundingBox())!;
    expect(mark.x).toBeGreaterThanOrEqual(words.x + words.width);
    expect(mark.x + mark.width).toBeLessThanOrEqual(edges.x + edges.width);
    expect(words.width).toBeGreaterThanOrEqual(edges.width - 30);
    await drawn.getByRole('heading', { name: 'Rooms', exact: true }).tap();
    await page.getByRole('button', { name: 'Done', exact: true }).tap();
    await expect(plus('Rooms')).toHaveCSS('opacity', '1');
    await expect(plus('Moving guide')).toHaveCSS('opacity', '0');
  });

  for (const [scheme, tint] of [['light', 'rgb(239, 240, 255)'], ['dark', 'rgb(32, 33, 58)']] as const) {
    test(`a pressed block has our own tint in ${scheme}, not the flash of the browser`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await open(page, [added('guide.md', guide)]);
      const block = diff(page, 'guide.md').locator('.document-block', { hasText: 'Pack the' });
      await expect(block).toHaveCSS('-webkit-tap-highlight-color', 'rgba(0, 0, 0, 0)');
      await expect(block).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
      await block.scrollIntoViewIfNeeded();
      const box = (await block.boundingBox())!;
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      await page.mouse.down();
      await expect(block).toHaveCSS('background-color', tint);
      await page.mouse.up();
      // It stays while the note is written, and ends with it.
      await expect(page.getByLabel('Note on “Pack the kitchen first.”', { exact: true })).toBeFocused();
      await expect(block).toHaveCSS('background-color', tint);
      await page.getByRole('button', { name: 'Done', exact: true }).tap();
      await expect(block).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    });
  }

  test('the switch, the icons of a note and the fold arrow are easy to tap', async ({ page }) => {
    await open(page, [added('guide.md', guide)]);
    const drawn = diff(page, 'guide.md');
    await addNote(page, '“Rooms”', 'Which rooms?', 'guide.md');
    for (const button of [...await view(page, 'guide.md').getByRole('button').all(), ...await drawn.locator('.line-note').getByRole('button').all()]) {
      const size = (await button.boundingBox())!;
      expect(Math.min(size.width, size.height)).toBeGreaterThanOrEqual(44);
    }
    await expect(drawn.locator('.line-note').getByRole('button')).toHaveCount(2);
    // The whole row folds the file, so the arrow at its start does too, over 44 by 44.
    const row = review(page).locator('.changed-files summary');
    const { height } = (await row.boundingBox())!;
    expect(height).toBeGreaterThanOrEqual(44);
    await row.tap({ position: { x: 2, y: 2 } });
    await expect(drawn).toBeHidden();
    await row.tap({ position: { x: 42, y: 42 } });
    await expect(drawn).toBeVisible();
  });
});

test('a newer run shows its own text, never the text read from the run before it', async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await page.route('**/ui/api/v1/jobs/run-1/files?**', (route) => route.fulfill({ contentType: 'text/plain', body: start + '\n\nThe first end.\n' }));
  await page.route('**/ui/api/v1/jobs/run-2/files?**', async (route) => {
    await held;
    await route.fulfill({ contentType: 'text/plain', body: '# Short guide\n\nThe second end.\n' });
  });
  const run = (id: string, text: string) => result({ id, changes: [added('long.md', text, cut)], ...unchecked, pull_request: undefined, download: true, can_accept: true });
  const mock = await openReview(page, { jobs: [run('run-1', start)] });
  const drawn = page.locator('.current-attempt').getByRole('group', { name: 'Change to long.md' });
  const mark = page.locator('.current-attempt .check-mark');
  await expect(drawn).toContainText('The first end.');
  await expect(mark).toHaveCount(0);
  mock.jobs = [run('run-1', start), run('run-2', '# Short guide')];
  // The page asks for the ticket again every five seconds.
  await expect(drawn.getByRole('heading', { name: 'Short guide', exact: true })).toBeVisible({ timeout: 15_000 });
  await expect(drawn).not.toContainText('The first end.');
  await expect(drawn).toContainText(notShown);
  await expect(mark).toContainText('Not checked');
  release();
  await expect(drawn).toContainText('The second end.');
  await expect(drawn).not.toContainText('The first end.');
  await expect(drawn).not.toContainText(notShown);
  await expect(mark).toHaveCount(0);
});

// Reading is the check for a finished result that is documents only.
const approve = (page: Page) => review(page).getByRole('button', { name: 'Approve', exact: true });
const toast = (page: Page) => page.locator('[data-announcer="polite"]');

test('documents need no other check, and Approve says so first', async ({ page }) => {
  const mock = await open(page, [added('guide.md', guide), added('terms.MD', 'Terms.'), changed('plan.markdown', plan)], unchecked);
  await expect(review(page).locator('.check-mark')).toHaveCount(0);
  await expect(review(page).getByRole('button', { name: 'Check this work', exact: true })).toHaveCount(0);
  await approve(page).click();
  await expect(toast(page)).toHaveText(/Approved\.$/);
  expect(mock.merges).toBe(1);
});

test('an approved document names who approved it, with the pull request as a small link', async ({ page }) => {
  await openReview(page, { thread: { completed_at: '2026-12-21T10:00:00Z' }, jobs: [result({ changes: [added('guide.md', guide)], ...unchecked, pull_request: { url: 'https://github.com/example/site/pull/3', number: 3, review: { state: 'merged', factory_by: 'Jo Lee' } } })] });
  await expect(review(page).locator('.outcome-sentence')).toHaveText('Approved by Jo Lee.');
  await expect(review(page).locator('.decision-block').getByRole('link', { name: 'Open pull request #3' })).toBeVisible();
});

test('a note that was not sent still makes Approve ask', async ({ page }) => {
  const mock = await open(page, [added('guide.md', guide)], unchecked);
  await addNote(page, '“Rooms”', 'Which rooms?', 'guide.md');
  await approve(page).click();
  await expect(page.getByRole('group', { name: 'Approve anyway?' })).toContainText('Your note on a line was not sent.');
  await expect(page.getByRole('group', { name: 'Approve anyway?' })).not.toContainText('No tests or checks ran');
  expect(mock.merges).toBe(0);
});

const guideOnly = [added('guide.md', guide)];
for (const [name, changes, fields, mark] of [
  ['a file of another kind changed', [...guideOnly, added('src/a.go', 'package a')], unchecked, 'Not checked'],
  ['the list is cut short', guideOnly, { ...unchecked, changes_truncated: true }, 'Not checked'],
  ['a changed document is cut short', [{ ...changed('guide.md', plan), preview_truncated: true }], unchecked, 'Not checked'],
  ['a new document is cut short and cannot be read', [added('guide.md', start, cut)], unchecked, 'Not checked'],
  ['a document has no preview', [...guideOnly, { path: 'more.md', added: 40, deleted: 0 }], unchecked, 'Not checked'],
  ...['terms.txt', 'requirements.txt', 'dev-requirements.txt', 'requirements/base.txt', 'CMakeLists.txt', 'AGENTS.md', 'AGENT.md', 'web/claude.md', 'QWEN.markdown', 'docs/copilot-instructions.md', 'agents/writer.md', 'commands/ship.md', 'rules/style.md', 'CLAUDE.local.md', 'GEMINI.md', 'tools/review/SKILL.md', 'skills/review/steps.md', 'prompts/plan.md', '.claude/rules.md', '.github/copilot-instructions.md', 'docs/.agent/notes.md'].map((path) => [`${path} changed`, [...guideOnly, added(path, 'Text.')], unchecked, 'Not checked'] as const),
  ['a document is removed', [...guideOnly, removed('old.md', '# Old plan')], unchecked, 'Not checked'],
  ['a document is not text', [{ path: 'guide.md', added: 0, deleted: 0, binary: true }], unchecked, 'Not checked'],
  ['a check failed', guideOnly, { verification: { checks: [{ name: 'tests', outcome: 'failed' }] } }, '1 failed'],
  ['a check did not finish', guideOnly, { verification: { checks: [{ name: 'tests', outcome: 'unavailable' }] } }, '1 not finished'],
] as const) {
  test(`Approve still asks when ${name}`, async ({ page }) => {
    const mock = await open(page, [...changes], fields);
    await expect(review(page).locator('.check-mark').last()).toContainText(mark);
    await approve(page).click();
    await expect(page.getByRole('group', { name: 'Approve anyway?' })).toBeVisible();
    expect(mock.merges).toBe(0);
  });
}

test('a new document that was cut short counts as read once the whole of it is on the page', async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((done) => { release = done; });
  await page.route('**/ui/api/v1/jobs/run-1/files?**', async (route) => { await held; await route.fulfill({ contentType: 'text/plain', body: start + '\n\nThe end.\n' }); });
  await open(page, [added('long.md', start, cut)], { ...unchecked, download: true, pull_request: undefined, can_accept: true });
  await expect(review(page).locator('.check-mark')).toContainText('Not checked');
  await approve(page).click();
  const question = page.getByRole('group', { name: 'Approve anyway?' });
  await expect(question).toContainText('No tests or checks ran on this work.');
  release();
  await expect(diff(page, 'long.md')).toContainText('The end.');
  await expect(question).toHaveCount(0);
  await expect(approve(page)).toBeVisible();
  await expect(review(page).locator('.check-mark')).toHaveCount(0);
});

test('a page that only sounds like instructions for agents is still a document', async ({ page }) => {
  await open(page, [added('constraints.md', 'No lift.'), added('our-agents.md', 'Travel agents.'), added('skills.md', 'What we can do.')], unchecked);
  await expect(diff(page, 'constraints.md')).toBeVisible();
  await expect(review(page).locator('.check-mark')).toHaveCount(0);
});

test('documents of an unfinished run are not checked work', async ({ page }) => {
  await openReview(page, { thread: { status: 'done', outcome: 'failed' }, jobs: [result({ status: 'failed', changes: guideOnly, pull_request: undefined, ...unchecked })] });
  await expect(review(page).locator('.check-mark').first()).toContainText('Not checked');
});
