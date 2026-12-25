import { expect, test } from './fixture.js';
import { openEditor, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue } from './page-editor.js';

test('an empty page starts an insertion or a page link from the keyboard hints', async ({ page }) => {
  const { editor } = await openEditor(page, '', new LiveMock(title));
  const start = page.getByRole('group', { name: 'Start writing' });
  await start.getByRole('button', { name: 'Insert' }).click();
  await expect(page.getByRole('listbox', { name: 'Insert' })).toBeVisible();
  await page.keyboard.press('Escape');
  await start.getByRole('button', { name: 'Link to a page' }).click();
  await page.getByRole('option', { name: 'Budget' }).click();
  await expectPageValue(editor, '[Budget](budget.md)');
  await expect(start).toHaveCount(0);
});

for (const width of [390, 1280]) test(`the outline jumps to headings and incoming links at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  const body = '## Materials\n\n```\n## Code\n```\n\n' + 'Line\n\n'.repeat(80) + '### **First** estimates\n\nTotal';
  const { editor } = await openEditor(page, body);
  await page.route('**/pages/plan.md/links', route => route.fulfill({ json: { links: [
    { file: 'budget.md', title: 'Budget', snippet: 'See [the plan](plan.md).' },
  ] } }));
  await page.reload();
  await editor.waitFor();
  const open = async () => {
    if (width === 390) await page.getByRole('button', { name: 'Page outline' }).click();
  };
  await editor.focus();
  await page.keyboard.press('Control+Alt+o');
  const jump = page.getByRole('button', { name: 'First estimates' });
  await expect(jump).toBeVisible();
  await expect(page.getByRole('button', { name: 'Code', exact: true })).toHaveCount(0);
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('End');
  await expect(jump).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(editor).toBeFocused();
  await expect(editor.locator('.cm-md-h3')).toBeInViewport();
  await open();
  await page.getByRole('button', { name: 'Linked from 1' }).click();
  const linked = page.getByRole('region', { name: 'Linked from' });
  await expect(linked).toBeFocused();
  await expect(linked.getByRole('link')).toHaveText('BudgetSee the plan.');
});
