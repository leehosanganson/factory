import { expect, reopen, test, type Page } from './fixture.js';
import { openEditor } from './editor-page.js';
import { expectPageValue, placePageCursor } from './page-editor.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';
import { expectNoHorizontalScroll, settle } from './notebook-screens.js';

const assets = [
  { asset_id: 'A-142', kind: 'ticket', title: 'Order the soil', project: 'fixture', id: 'soil', done: false },
  { asset_id: 'A-31', kind: 'page', title: 'Raised beds, not pots', type: 'decision', project: 'house-plan', file: 'beds.md' },
  { asset_id: 'A-8', kind: 'ticket', title: 'Buy seeds', project: 'fixture', id: 'seeds', done: true },
  { asset_id: 'A-19', kind: 'picture', title: 'Plan [A] \\ beds.png', project: 'house-plan', file: 'plan.png' },
];
const links = 'First [Get seeds](#asset/A-8), then [Get soil](#asset/A-142).';
const decision = '[Layout](#asset/A-31)';
const missing = '[Private plans](#asset/A-404)';
const option = (page: Page, name: string) => page.getByRole('option', { name });

async function mockAssets(page: Page, wait?: Promise<void>) {
  const queries: string[] = [];
  await page.route('**/ui/api/v1/assets?*', async route => {
    const params = new URL(route.request().url()).searchParams;
    queries.push(params.toString());
    if (params.has('project')) await wait;
    const ids = params.get('ids')?.split(',');
    await route.fulfill({ json: { assets: assets.filter(row => !ids || ids.includes(row.asset_id)), incomplete: false } });
  });
  return queries;
}

async function comment(page: Page) {
  await mockTickets(page, [todoRow('garden', 'Build the raised beds')]);
  const entries = [links, 'See ' + decision + ' and ' + missing + '.', 'Made:\n- [Get soil](#asset/A-142), Builder'].map((body, i) => ({
    id: String(i), body, created_at: new Date().toISOString(),
    ...(i === 2 ? { kind: 'agent_reply', reply_state: 'done', author_kind: 'agent', author: 'product', author_name: 'Product' }
      : { kind: 'comment', author_kind: 'person', author: 'Mira Chen' }),
  }));
  const mention_choices = [{ kind: 'person', name: 'Mira Chen', id: 'mira' }, { kind: 'agent', name: 'Codex', id: 'codex' }];
  await page.route('**/threads/garden/entries?*', route => route.fulfill({ json: { entries, mention_choices, has_more: false } }));
  const sent: string[] = [];
  await page.route('**/threads/garden/comments', route => {
    const body = route.request().postDataJSON().body;
    sent.push(body);
    if (sent.length === 1) return route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Unavailable.' } } });
    const entry = { ...entries[0], id: 'new', body };
    entries.push(entry);
    return route.fulfill({ json: { entry } });
  });
  await signIn(page, test.info());
  await page.getByRole('button', { name: 'Build the raised beds', exact: true }).click();
  const input = page.getByRole('textbox', { name: 'Add a comment' });
  await expect(input).toBeVisible();
  return { input, sent };
}

test('one read across comments, current names, state and private words', async ({ page }) => {
  const queries = await mockAssets(page);
  await comment(page);
  const open = page.getByRole('link', { name: /Order the soil.*Open/ }).first();
  await expect(page.locator('.task-reply li').filter({ hasText: /Order the soil, Builder/ })).toBeVisible();
  await expect(open).toHaveAttribute('href', '#request/soil');
  await expect(page.getByRole('link', { name: /Buy seeds.*Done/ })).toHaveAttribute('href', '#request/seeds');
  await expect(page.getByRole('link', { name: /Raised beds.*Decision/ })).toHaveAttribute('href', '#notebook/house-plan/beds.md');
  await expect(page.getByText('Private plans', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: /Private plans/ })).toHaveCount(0);
  expect(queries).toEqual(['ids=A-8%2CA-142%2CA-31%2CA-404']);
  await open.hover();
  await expect(page.getByRole('tooltip').filter({ hasText: 'Ticket · A-142 · Open' })).toBeVisible();
});

test('typing through a late list, draft reload, editing one pick and retrying a failed post', async ({ page }) => {
  let release!: () => void;
  const queries = await mockAssets(page, new Promise<void>(resolve => { release = resolve; }));
  const { input, sent } = await comment(page);
  await input.fill('See @');
  await expect(option(page, 'Mira Chen')).toBeVisible();
  await input.pressSequentially('so');
  release();
  await input.pressSequentially('il');
  await expect(input).toHaveValue('See @soil');
  await expect(option(page, 'Order the soil')).toBeVisible();
  await input.press('Enter');
  await input.pressSequentially('and @31');
  await expect(option(page, 'Raised beds')).toBeVisible();
  await input.press('Tab');
  await input.pressSequentially('@A-19');
  await input.press('Enter');
  expect(queries.filter(q => q.startsWith('project'))).toEqual(['project=fixture']);
  const draft = 'See @Order the soil and @Raised beds, not pots @Plan [A] \\ beds.png ';
  await expect(input).toHaveValue(draft);
  await reopen(page);
  await expect(input).toHaveValue(draft);
  await input.focus();
  await input.evaluate(field => (field as HTMLTextAreaElement).setSelectionRange(10, 10));
  await input.press('x');
  const post = page.getByRole('button', { name: 'Comment', exact: true });
  await post.click();
  const failed = page.locator('.ticket-discussion li').filter({ hasText: 'Not sent' });
  await expect(failed).toContainText('See @Orderx the soil');
  await failed.getByRole('button', { name: 'Try again' }).click();
  await expect(input).toHaveValue('');
  const body = String.raw`See @Orderx the soil and [Raised beds, not pots](#asset/A-31) [Plan \[A\] \\ beds.png](#asset/A-19)`;
  await expect.poll(() => sent).toEqual([body, body]);
});

test('an incomplete list can find a full ID but not work in another project', async ({ page }) => {
  const reads: string[] = [];
  await page.route('**/ui/api/v1/assets?*', route => {
    const params = new URL(route.request().url()).searchParams;
    const id = params.get('ids');
    if (id) reads.push(id);
    const project = id === 'A-123' ? 'elsewhere' : 'house-plan';
    return route.fulfill({ json: { assets: id ? [{ ...assets[0], asset_id: id, project }] : [], incomplete: !id } });
  });
  const { editor } = await openEditor(page, 'See ');
  await placePageCursor(editor);
  await page.keyboard.type('@A-123');
  await expect.poll(() => reads).toContain('A-123');
  await expect(option(page, 'Order the soil')).toHaveCount(0);
  await page.keyboard.press('Backspace');
  await page.keyboard.type('4');
  await expect(option(page, 'Order the soil')).toContainText('A-124');
  await page.keyboard.press('Enter');
  await expectPageValue(editor, 'See [Order the soil](#asset/A-124)');
});

test('late answers do not replace the note or expose a missing link', async ({ page }) => {
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  await page.route('**/ui/api/v1/assets?*', async route => {
    await wait;
    await route.fulfill({ json: { assets, incomplete: false } });
  });
  const before = links + ' ' + missing + '\n\n';
  const { editor } = await openEditor(page, before);
  await placePageCursor(editor);
  await expect(editor).toContainText('Get seeds');
  await page.keyboard.type('Next: @bed');
  release();
  await page.keyboard.type('s');
  await expect(option(page, 'Raised beds')).toBeVisible();
  await expectPageValue(editor, before + 'Next: @beds');
  await expect(editor.getByRole('link', { name: /Buy seeds/ })).toBeVisible();
  await expect(editor.getByText('Private plans', { exact: true })).toBeVisible();
  await expect(editor.getByRole('link', { name: /Private plans/ })).toHaveCount(0);
});

test('a ticket chip in a note opens its own address', async ({ page }) => {
  await mockAssets(page);
  await mockTickets(page, [todoRow('soil', 'Order the soil')]);
  const { editor } = await openEditor(page, links + '\n');
  const chip = editor.getByRole('link', { name: /Order the soil/ });
  await chip.focus();
  await expect(page.getByRole('tooltip').filter({ hasText: 'Ticket · A-142 · Open' })).toBeVisible();
  await chip.click();
  await expect(page.getByRole('dialog', { name: 'Ticket review' }).getByRole('heading', { name: 'Order the soil' })).toBeVisible();
});

test('a note inserts Markdown, draws the link off the line and reuses it in Preview', async ({ page }) => {
  const queries = await mockAssets(page);
  const { editor } = await openEditor(page, 'See ');
  await placePageCursor(editor);
  await page.keyboard.type('@142');
  await expect(option(page, 'Order the soil')).toBeVisible();
  await page.keyboard.press('Enter');
  await expectPageValue(editor, 'See [Order the soil](#asset/A-142)');
  await page.keyboard.press('Enter');
  await expect(editor.getByRole('link', { name: /Order the soil/ })).toHaveAttribute('href', '#request/soil');
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  await page.getByRole('button', { name: 'Preview', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Preview' }).getByRole('link', { name: /Order the soil/ })).toBeVisible();
  expect(queries).toEqual(['project=house-plan', 'ids=A-142']);
});

for (const width of [1280, 390]) test.describe(`${width}px`, () => {
  test.use({ viewport: { width, height: 844 }, hasTouch: width === 390, contextOptions: { reducedMotion: 'reduce' } });
  async function picture(page: Page, name: string) {
    await expectNoHorizontalScroll(page);
    const dir = process.env.ASSET_LINK_SHOTS;
    if (!dir) return;
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await settle(page);
      await page.screenshot({ path: `${dir}/${name}-${width}-${colorScheme}.png`, animations: 'disabled' });
    }
  }
  test('users and assets stay in reach', async ({ page }) => {
    await mockAssets(page);
    const { input } = await comment(page);
    await expect(page.getByRole('paragraph').getByRole('link', { name: /Order the soil/ })).toBeVisible();
    await picture(page, 'comment-chips');
    await input.fill('Please check @');
    await expect(option(page, 'Mira Chen')).toBeInViewport();
    await expect(option(page, 'Order the soil')).toBeInViewport();
    await picture(page, 'comment-list');
    if (width === 390) await option(page, 'Order the soil').tap();
    else {
      await input.press('ArrowDown');
      await input.press('ArrowDown');
      await input.press('Enter');
    }
    await expect(input).toHaveValue('Please check @Order the soil ');
  });
  test('notes keep dates and offer assets, not people', async ({ page }) => {
    await mockAssets(page);
    const { editor } = await openEditor(page, `## Kitchen garden\n\n${links}\n\nLayout: ${decision}.\n\n`);
    await placePageCursor(editor);
    await page.keyboard.type('@2026-12-21');
    await expect(page.getByRole('listbox')).toHaveCount(0);
    await page.keyboard.press('Enter');
    await expect(editor.getByRole('link', { name: /Buy seeds/ })).toBeVisible();
    await picture(page, 'note-chips');
    await page.keyboard.type('Next: @');
    await expect(option(page, 'Raised beds')).toBeVisible();
    await expect(option(page, 'Mira Chen')).toHaveCount(0);
    await picture(page, 'note-list');
    if (width === 390) await option(page, 'Raised beds').tap();
    else await option(page, 'Raised beds').click();
    await expect(editor).toContainText('Next: [Raised beds, not pots](#asset/A-31)');
  });
});
