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
const body = '## Kitchen\n\nThe **cabinets** need _paint_ and `oil`.\n\n> Ask the landlord first.\n\n- Buy tiles\n- [x] Hire a plumber\n\n```\nmeasure twice\n```\n';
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
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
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
  expect(sizes[1]).toBe(15);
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
});
