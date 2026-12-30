import { colour } from './colours.js';
import AxeBuilder from '@axe-core/playwright';
import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Page, Route } from '@playwright/test';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { expectPageValue, pageValue, placePageCursor } from './page-editor.js';

// The notebook page editor: Markdown kept as plain text, styled as it is typed, against mocked folder routes.
const title = '# Renovation plan\n\n';
const long = 'Call the tiler about the grout colours, the delivery date, the price of the border tiles, the skirting boards and whether the old floor has to come up before the new tiles go down';
const body = '## Kitchen\n\nThe **cabinets** need _paint_ and `oil`.\n\n> Ask the landlord first.\n\n- Buy tiles\n  - grey grout\n- [x] Hire a plumber\n- [ ] Sand the floor\n\n1. ' + long + '\n\n### Hallway\n\n```\nmeasure twice\n```\n';
const pageText = title + body;
const created = '2026-12-10T09:00:00Z';
const sha = (content: string) => createHash('sha256').update(content).digest('hex');
type Said = { tone: string; text: string };

function pageInfo(content = pageText) {
  return { file: 'plan.md', title: 'Renovation plan', hash: sha(content), size: Buffer.byteLength(content), updated_at: created };
}

// openPage signs in and opens the page. Saves are recorded and answered with the new hash.
async function openPage(page: Page) {
  const saves: { content: string; base_hash: string }[] = [];
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [pageInfo()], truncated: false, skipped: [] } });
    if (route.request().method() === 'PUT') {
      const sent = route.request().postDataJSON() as { content: string; base_hash: string };
      saves.push(sent);
      return route.fulfill({ json: { page: pageInfo(sent.content) } });
    }
    return route.fulfill({ json: { page: pageInfo(), content: pageText } });
  });
  await page.goto(runtime.url);
  await page.getByLabel('Access token').fill(runtime.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 })).toBeVisible();
  const editor = page.getByLabel('Page text');
  await expectPageValue(editor, body);
  return { editor, saves };
}

// line is the editor line whose shown text contains words.
const line = (page: Page, words: string) => page.locator('#page-text .cm-line').filter({ hasText: words });

test('the editor is a labelled multi-line textbox with the page hint', async ({ page }) => {
  const { editor } = await openPage(page);
  await expect(page.getByRole('textbox', { name: 'Page text', exact: true })).toBeVisible();
  await expect(editor).toHaveAttribute('id', 'page-text');
  await expect(editor).toHaveAttribute('aria-multiline', 'true');
  await expect(editor).toHaveAccessibleDescription(/Select text to format it/);
  await expect(editor).toBeFocused();
});

test('typing saves the Markdown as typed, with the title kept', async ({ page }) => {
  const { editor, saves } = await openPage(page);
  await placePageCursor(editor);
  await page.keyboard.type('## Garden');
  await page.keyboard.press('Enter');
  await page.keyboard.type('- **beans** and peas');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
  expect(saves).toEqual([{ content: pageText + '## Garden\n- **beans** and peas', base_hash: sha(pageText) }]);
});

test('Markdown marks hide off the cursor line and show on it, and the text never changes', async ({ page }) => {
  const { editor } = await openPage(page);
  await placePageCursor(editor);
  // Off the cursor line the marks are hidden and the words are styled.
  await expect(line(page, 'Kitchen')).toHaveText('Kitchen');
  await expect(line(page, 'Kitchen')).toHaveClass(/cm-md-h2/);
  await expect(line(page, 'cabinets')).toHaveText('The cabinets need paint and oil.');
  expect(await line(page, 'cabinets').locator('.cm-md-code').getByText('oil', { exact: true }).evaluate((node) => getComputedStyle(node).fontFamily)).toMatch(/mono/i);
  expect(await line(page, 'cabinets').getByText('cabinets', { exact: true }).evaluate((node) => getComputedStyle(node).fontWeight)).toBe('600');
  await expect(line(page, 'landlord')).toHaveText('Ask the landlord first.');
  await expect(line(page, 'measure')).toHaveClass(/cm-md-fence/);
  const sizes = await page.evaluate(() => ['.cm-md-h2', '.cm-line:not([class*="cm-md-"])'].map((selector) => parseFloat(getComputedStyle(document.querySelector(`#page-text ${selector}`)!).fontSize)));
  expect(sizes[0]).toBeGreaterThan(sizes[1]);
  expect(sizes[1]).toBe(16);
  // On the cursor line the marks show, so they can be edited.
  await placePageCursor(editor, body.indexOf('Kitchen'));
  await expect(line(page, 'Kitchen')).toHaveText('## Kitchen');
  await placePageCursor(editor, body.indexOf('cabinets'));
  await expect(line(page, 'cabinets')).toHaveText('The **cabinets** need _paint_ and `oil`.');
  await expect(line(page, 'Kitchen')).toHaveText('Kitchen');
  await placePageCursor(editor, body.indexOf('landlord'));
  await expect(line(page, 'landlord')).toHaveText('> Ask the landlord first.');
  // Styling never changes the text, so nothing is unsaved.
  expect(await pageValue(editor)).toBe(body);
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
});

test('a page that opens on a heading shows it as a heading until someone places the cursor in it', async ({ page }) => {
  const { editor } = await openPage(page);
  await expect(editor).toBeFocused();
  await expect(line(page, 'Kitchen')).toHaveText('Kitchen');
  // The cursor already stands on the first line, so the click may move nothing.
  await line(page, 'Kitchen').click({ position: { x: 8, y: 12 } });
  await expect(line(page, 'Kitchen')).toHaveText('## Kitchen');
});

test('Ctrl+S saves from the editor', async ({ page }) => {
  const { editor, saves } = await openPage(page);
  await placePageCursor(editor);
  await page.keyboard.type('Paint the hall.');
  await page.keyboard.press('Control+s');
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
  expect(saves.map((save) => save.content)).toEqual([pageText + 'Paint the hall.']);
});

test('unsaved text asks before leaving the page', async ({ page }) => {
  const { editor } = await openPage(page);
  await placePageCursor(editor);
  await page.keyboard.type('Half a thought');
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await expect(leave).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page).toHaveURL(/#notebook\/house-plan\/plan\.md$/);
  await expectPageValue(editor, body + 'Half a thought');
});

test('Z typed in the editor types z and does not undo, and Ctrl+Z undoes typing', async ({ page }) => {
  await page.addInitScript(() => {
    const record: { tone: string; text: string }[] = [];
    (window as unknown as { said: typeof record }).said = record;
    new MutationObserver(() => {
      for (const region of document.querySelectorAll('[data-announcer]')) {
        if (region.textContent) record.push({ tone: region.getAttribute('data-announcer') ?? '', text: region.textContent });
      }
    }).observe(document, { subtree: true, childList: true, characterData: true });
  });
  const said = () => page.evaluate(() => (window as unknown as { said: Said[] }).said.map((entry) => entry.text).join(' '));
  const { editor } = await openPage(page);
  await placePageCursor(editor);
  await page.keyboard.press('z');
  await page.keyboard.type('ip');
  await expectPageValue(editor, body + 'zip');
  // Typing in the editor is undone by the editor's own history, not the app's Undo.
  await page.keyboard.press('Control+z');
  await expectPageValue(editor, body);
  await page.keyboard.press('Control+Shift+z');
  await expectPageValue(editor, body + 'zip');
  expect(await said()).not.toContain('Nothing to undo');
  // Outside the editor, Z is the app's Undo.
  await page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 }).click();
  await page.keyboard.press('z');
  await expect.poll(said).toContain('Nothing to undo');
  await expectPageValue(editor, body + 'zip');
});

test('task lines show a checkbox that toggles the Markdown as one undoable edit', async ({ page }) => {
  const { editor } = await openPage(page);
  await placePageCursor(editor, body.indexOf('Kitchen'));
  const done = editor.getByRole('checkbox', { name: 'Hire a plumber', exact: true });
  const open = editor.getByRole('checkbox', { name: 'Sand the floor', exact: true });
  await expect(done).toBeChecked();
  await expect(open).not.toBeChecked();
  // Off the cursor line the marks give way to the checkbox, and only a done task's text is struck through.
  await expect(line(page, 'plumber')).toHaveText('Hire a plumber');
  const struck = line(page, 'plumber').getByText('Hire a plumber', { exact: true });
  expect(await struck.evaluate((node) => getComputedStyle(node).textDecorationLine)).toBe('line-through');
  expect(await line(page, 'Sand').evaluate((node) => getComputedStyle(node).textDecorationLine)).toBe('none');
  const box = await done.boundingBox();
  expect(box?.width).toBeGreaterThanOrEqual(24);
  expect(box?.height).toBeGreaterThanOrEqual(24);
  await open.click();
  await expectPageValue(editor, body.replace('- [ ] Sand', '- [x] Sand'));
  await expect(open).toBeChecked();
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
  // The editor's own undo reverts the toggle in one step.
  await placePageCursor(editor, body.indexOf('Kitchen'));
  await page.keyboard.press('Control+z');
  await expectPageValue(editor, body);
  // On the cursor line the raw marks show, muted and not struck through.
  await placePageCursor(editor, body.indexOf('plumber'));
  await expect(line(page, 'plumber')).toHaveText('- [x] Hire a plumber');
  const marks = line(page, 'plumber').locator('.cm-md-task-mark');
  await expect(marks).toHaveText('[x]');
  expect(await marks.evaluate((node) => getComputedStyle(node).textDecorationLine)).toBe('none');
  expect(await marks.evaluate((node) => getComputedStyle(node).color)).not.toBe(await line(page, 'plumber').evaluate((node) => getComputedStyle(node).color));
});

test('lists show bullets and numbers with a hanging indent, and nested lists indent by level', async ({ page }) => {
  const { editor } = await openPage(page);
  await placePageCursor(editor, body.indexOf('Kitchen'));
  await expect(line(page, 'Buy tiles')).toHaveText('•Buy tiles');
  await expect(line(page, 'grey grout')).toHaveText('•grey grout');
  await expect(line(page, 'tiler')).toHaveText('1.' + long);
  // textStart is where the words of a line begin, after its bullet; wrapped lines start there too.
  const textStarts = (words: string) => line(page, words).evaluate((node) => {
    const text = [...node.childNodes].filter((child) => child.nodeType === Node.TEXT_NODE).at(-1)!;
    const range = document.createRange();
    range.selectNodeContents(text);
    return [...range.getClientRects()].map((rect) => Math.round(rect.left));
  });
  const top = await textStarts('Buy tiles');
  const nested = await textStarts('grey grout');
  expect(nested[0] - top[0]).toBeGreaterThanOrEqual(20);
  const wrapped = await textStarts('tiler');
  expect(wrapped.length).toBeGreaterThan(1);
  expect(new Set(wrapped).size).toBe(1);
  expect(wrapped[0]).toBe(top[0]);
  // On the cursor line the Markdown marks show as typed, and the text is never changed.
  await placePageCursor(editor, body.indexOf('grey'));
  await expect(line(page, 'grey grout')).toHaveText('  - grey grout');
  expect(await pageValue(editor)).toBe(body);
});

test('the cursor is a 2 px accent line and the project strip stays quiet during focus', async ({ page }) => {
  const { editor } = await openPage(page);
  await placePageCursor(editor, body.indexOf('Kitchen'));
  const accent = await page.evaluate(() => {
    const probe = document.createElement('span');
    probe.style.color = 'var(--accent)';
    document.body.append(probe);
    const color = getComputedStyle(probe).color;
    probe.remove();
    return color;
  });
  const cursor = page.locator('.markdown-editor .cm-cursor-primary');
  await expect(cursor).toHaveCSS('border-left-width', '2px');
  await expect(cursor).toHaveCSS('border-left-color', accent);
  const rule = page.locator('.writing-page .page-tools');
  const divider = await rule.evaluate((node) => getComputedStyle(node).borderBottomColor);
  expect(divider).not.toBe(accent);
  await expect(rule).toHaveCSS('border-bottom-width', '0px');
  await expect(rule.getByRole('link', { name: 'Back to pages' })).toContainText('house-plan');
  await expect(page.locator('.note-heading time')).toHaveAttribute('datetime', /2026-/);
  await expect(rule).toHaveCSS('box-shadow', `${await colour(page, 'line')} 0px -1px 0px 0px inset`);
  await page.getByRole('heading', { name: 'Renovation plan', exact: true, level: 1 }).click();
  await expect(rule).toHaveCSS('border-bottom-color', divider);
  await expect(cursor).toBeHidden();
});

test('blocks share one gap and headings step down in size', async ({ page }) => {
  const { editor } = await openPage(page);
  await placePageCursor(editor, body.indexOf('Kitchen'));
  const gaps = await page.locator('#page-text .cm-md-gap').evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().height));
  expect(gaps.length).toBeGreaterThanOrEqual(5);
  for (const gap of gaps) expect(gap).toBeCloseTo(12, 0);
  // Off the cursor line the fence lines shrink to the code block's padding.
  const edges = await page.locator('#page-text .cm-md-fence-edge').evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().height));
  expect(edges).toEqual([8, 8]);
  const heading = (name: string) => page.locator(`#page-text .${name}`).evaluate((node) => {
    const style = getComputedStyle(node);
    return { size: style.fontSize, weight: style.fontWeight, above: parseFloat(style.paddingTop), below: parseFloat(style.paddingBottom) };
  });
  const h2 = await heading('cm-md-h2');
  const h3 = await heading('cm-md-h3');
  expect([h2.size, h2.weight, h3.size, h3.weight]).toEqual(['24px', '600', '19px', '600']);
  expect(h2.above).toBeGreaterThan(h2.below);
  expect(h3.above).toBeGreaterThan(h3.below);
  // A fence line with the cursor shows its marks at full height.
  await placePageCursor(editor, body.indexOf('```'));
  await expect(page.locator('#page-text .cm-md-fence-edge')).toHaveCount(1);
  await expect(line(page, '```').first()).toHaveText('```');
});

test('a restored draft is not undone by Ctrl+Z', async ({ page }) => {
  const { editor } = await openPage(page);
  await placePageCursor(editor);
  await page.keyboard.type('Half a thought');
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  await page.getByRole('dialog', { name: 'Leave this page?', exact: true }).getByRole('button', { name: 'Leave', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await page.getByRole('region', { name: 'Unsaved text from earlier' }).getByRole('button', { name: 'Restore it', exact: true }).click();
  await expectPageValue(editor, body + 'Half a thought');
  await placePageCursor(editor);
  await page.keyboard.press('Control+z');
  await page.keyboard.press('Control+z');
  await expectPageValue(editor, body + 'Half a thought');
});

test('while the text is read-only, typing does nothing and Ctrl+S does not save', async ({ page }) => {
  const { editor, saves } = await openPage(page);
  await placePageCursor(editor);
  await page.keyboard.type('Kept for later.');
  await page.getByRole('link', { name: 'Back to pages', exact: true }).click();
  await page.getByRole('dialog', { name: 'Leave this page?', exact: true }).getByRole('button', { name: 'Leave', exact: true }).click();
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Unsaved text from earlier' })).toBeVisible();
  await expect(editor).toHaveAttribute('aria-readonly', 'true');
  await expect(editor.getByRole('checkbox', { name: 'Hire a plumber', exact: true })).toBeDisabled();
  await placePageCursor(editor);
  await page.keyboard.type('more');
  await page.keyboard.press('Control+s');
  await expect(page.getByRole('region', { name: 'Unsaved text from earlier' })).toBeVisible();
  expect(await pageValue(editor)).toBe(body);
  expect(saves).toEqual([]);
});

test('pasted Markdown goes in as text and is saved', async ({ page }) => {
  const { editor, saves } = await openPage(page);
  await placePageCursor(editor);
  const pasted = '## Garden\n\n- **beans**\n- [ ] peas\n';
  await editor.evaluate((node, text) => {
    const data = new DataTransfer();
    data.setData('text/plain', text);
    node.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
  }, pasted);
  await expectPageValue(editor, body + pasted);
  await page.keyboard.press('Control+s');
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
  expect(saves.map((save) => save.content)).toEqual([pageText + pasted]);
});

test('the editor has no axe violations', async ({ page }) => {
  await openPage(page);
  const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze();
  expect(results.violations.map((violation) => violation.id)).toEqual([]);
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('long lines wrap without sideways scroll and the text stays at least 14 px', async ({ page }) => {
    const { editor } = await openPage(page);
    await placePageCursor(editor);
    await page.keyboard.type('https://example.com/a/very/long/link/that/does/not/break/anywhere/at/all/' + 'x'.repeat(80));
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    const box = await editor.boundingBox();
    expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(390);
    const smallest = await page.evaluate(() => Math.min(...Array.from(document.querySelectorAll('#page-text, #page-text *'), (node) => parseFloat(getComputedStyle(node).fontSize))));
    expect(smallest).toBeGreaterThanOrEqual(14);
  });

  test('a task checkbox takes taps across 44 px', async ({ page }) => {
    const { editor } = await openPage(page);
    await placePageCursor(editor, body.indexOf('Kitchen'));
    const box = editor.getByRole('checkbox', { name: 'Sand the floor', exact: true });
    const area = (await box.boundingBox())!;
    const [x, y] = [area.x + area.width / 2, area.y + area.height / 2];
    const hits = await page.evaluate(([cx, cy]) => [[0, -21], [0, 21], [21, 0], [-21, 0]].map(([dx, dy]) => {
      const hit = document.elementFromPoint(cx + dx, cy + dy);
      return hit?.getAttribute('aria-label') ?? hit?.className ?? '';
    }), [x, y]);
    expect(hits).toEqual(Array(4).fill('Sand the floor'));
  });
});
