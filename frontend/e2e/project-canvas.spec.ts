import AxeBuilder from '@axe-core/playwright';
import { layCanvas } from '../src/canvas-layout.js';
import { expect, test, type Page } from './fixture.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import { openProjects, project, site } from './projects-mock.js';

type Note = { file: string; title: string; type?: string; links?: string[]; text?: string };
const day = (n: number) => new Date(2026, 1, n).toISOString();
const plan: Note[] = [
  { file: 'plan.md', title: 'Opening plan', links: ['oven.md', 'menu.md', 'shop.png', 'staff.md'], text: 'Doors open at 7:30. Mia is on the till, Ruth is on the ovens.\n\n- [x] Sign the lease\n- [ ] Oven delivered' },
  { file: 'oven.md', title: 'We buy the used oven', type: 'decision', links: ['mills.md'], text: 'It bakes 40 loaves an hour, and the shop fits it before the first of March.' },
  { file: 'mills.md', title: 'Which mill has the best flour?', type: 'research', links: ['plan.md'], text: '| Mill | 25 kg |\n| --- | ---: |\n| Hill Farm | £19 |\n| Old Weir | £21 |' },
  { file: 'menu.md', title: 'Menu', links: ['gone.md'], text: 'Rye loaf\n\nCinnamon buns' },
  { file: 'staff.md', title: 'Who works when', text: 'Mia: Monday to Friday.' },
  { file: 'names.md', title: 'Names for the shop', text: 'The Early Loaf\n\nCrumb' },
];
const shop = '<svg xmlns="http://www.w3.org/2000/svg" width="400" height="280"><rect width="400" height="280" fill="#cfe0ea"/><rect x="60" y="90" width="280" height="190" fill="#b5603c"/><rect x="50" y="70" width="300" height="50" fill="#f3e3c4"/><rect x="95" y="150" width="90" height="70" fill="#fff3d0"/><rect x="225" y="150" width="60" height="130" fill="#5a3322"/></svg>';

// openCanvas opens a project of two notebooks and a code folder. notes can change what the server holds.
async function openCanvas(page: Page, { notes = plan, view = 'canvas', failed = false, alone = false }: { notes?: Note[]; view?: string; failed?: boolean; alone?: boolean } = {}) {
  const state = { notes, failed, read: [] as string[] };
  await openProjects(page, { projects: [project('p1', 'Bakery', alone ? ['bakery'] : ['bakery', 'suppliers', site], { picture: 'bread' })] });
  if (alone) await page.route('**/ui/api/v1/threads?**', (route) => route.fulfill({ json: { threads: [], has_more: false } }));
  await page.route('**/ui/api/v1/folder/notebooks/bakery/**', (route) => {
    const { pathname, search } = new URL(route.request().url());
    const file = decodeURIComponent(pathname.split('/').at(-1)!);
    state.read.push(file + search);
    if (file === 'shop.png') return route.fulfill({ body: shop, contentType: 'image/svg+xml' });
    if (state.failed) return route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable' } } });
    const infos = state.notes.map(({ file, title, type, links }, i) => ({ file, title, type, links, hash: file, size: (state.notes[i].text ?? '').length + title.length + 5, updated_at: day(10 - i) }));
    if (file === 'pages') return route.fulfill({ json: { pages: infos, pictures: alone ? [] : [{ file: 'shop.png', size: 9 }], truncated: false, skipped: [] } });
    const at = state.notes.findIndex((note) => note.file === file);
    if (at < 0) return route.fulfill({ status: 404, json: { error: { code: 'page_not_found' } } });
    return route.fulfill({ json: { page: infos[at], content: `# ${infos[at].title}\n\n${state.notes[at].text ?? ''}\n` } });
  });
  await page.evaluate(() => { location.hash = '#project/p1'; });
  await expect(page.locator('h1')).toHaveText('Bakery');
  if (view === 'canvas') {
    await page.getByRole('button', { name: 'Show canvas' }).click();
    await expect(alone ? page.getByText('Nothing here yet.') : cards(page).first()).toBeVisible();
  }
  return state;
}
const canvas = (page: Page) => page.getByRole('region', { name: 'Canvas' });
const cards = (page: Page) => page.locator('.canvas-card');
const card = (page: Page, text: string) => cards(page).filter({ has: page.getByRole('link', { name: text, exact: true }) });
const tool = (page: Page, name: string) => canvas(page).getByRole('button', { name, exact: true });
const box = async (page: Page, text: string) => (await card(page, text).boundingBox())!;

for (const width of [1280, 390]) test.describe(`canvas at ${width}`, () => {
  test.use({ viewport: { width, height: 844 } });

  test('shows the notes, pictures, code and open requests of a project, and what is linked', async ({ page }) => {
    await openCanvas(page);
    // Six notes and a picture, the other notebook's note, the code and the open requests. Nothing of other projects.
    await expect(cards(page).getByRole('link')).toHaveText([...plan.map(({ title }) => title), 'Suppliers', site, 'Order the oven', 'Menu on the website', 'Compare flour prices']);
    await expect(cards(page).getByRole('button', { name: 'shop.png' })).toHaveCount(1);
    await expect(card(page, 'Opening plan')).toContainText('Linked to We buy the used oven, Menu, shop.png, Who works when, Which mill has the best flour?');
    await expect(card(page, 'Menu on the website')).toContainText(`Linked to ${site}`);
    await expect(card(page, 'Names for the shop')).not.toContainText('Linked');
    await expect(card(page, 'We buy the used oven').getByRole('img', { name: 'Decision' })).toHaveCount(1);
    // One line for each pair, and none to a page that is not there.
    await expect(page.locator('.canvas-wires g')).toHaveCount(7);
    await tool(page, 'Show everything').click();
    // Every card stands inside the canvas, and none covers another.
    const frame = (await canvas(page).boundingBox())!;
    const all = await cards(page).evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect()).map(({ left, top, right, bottom }) => ({ left, top, right, bottom })));
    for (const one of all) {
      expect(one.left).toBeGreaterThanOrEqual(frame.x);
      expect(one.top).toBeGreaterThanOrEqual(frame.y);
      expect(one.right).toBeLessThanOrEqual(frame.x + frame.width);
      expect(one.bottom).toBeLessThanOrEqual(frame.y + frame.height);
      expect(all.filter((other) => other !== one && other.left < one.right && one.left < other.right && other.top < one.bottom && one.top < other.bottom)).toEqual([]);
    }
    await expectNoHorizontalScroll(page);
    expect(await page.evaluate(() => document.documentElement.scrollHeight - innerHeight)).toBeLessThanOrEqual(0);
    const { violations } = await new AxeBuilder({ page }).analyze();
    expect(violations).toEqual([]);
  });

  test('a project opens the way this person last looked at it', async ({ page }) => {
    await openCanvas(page, { view: 'lists' });
    await expect(page.getByRole('region', { name: 'Open requests' })).toBeVisible();
    await page.getByRole('button', { name: 'Show canvas' }).click();
    await expect(page.getByRole('button', { name: 'Show lists' })).toBeFocused();
    await expect(page.getByRole('region', { name: 'Open requests' })).toHaveCount(0);
    await page.evaluate(() => { location.hash = '#goals'; });
    await expect(page.locator('h1')).toHaveText('Goals');
    await page.goBack();
    await expect(canvas(page)).toBeVisible();
    await page.getByRole('button', { name: 'Show lists' }).click();
    await page.evaluate(() => { location.hash = '#goals'; });
    await expect(page.locator('h1')).toHaveText('Goals');
    await page.goBack();
    await expect(page.getByRole('region', { name: 'Open requests' })).toBeVisible();
    await expect(canvas(page)).toHaveCount(0);
  });

  test('drags, zooms and opens a card', async ({ page }) => {
    await openCanvas(page);
    const before = await box(page, 'Opening plan');
    const frame = (await canvas(page).boundingBox())!;
    // A drag that starts on a card moves the canvas and does not open the card.
    await page.mouse.move(before.x + before.width / 2, before.y + 20);
    await page.mouse.down();
    await page.mouse.move(before.x + before.width / 2 + 30, before.y + 60, { steps: 5 });
    await page.mouse.up();
    const moved = await box(page, 'Opening plan');
    expect(moved.x - before.x).toBeCloseTo(30, 0);
    expect(moved.y - before.y).toBeCloseTo(40, 0);
    await expect(page).toHaveURL(/#project\/p1$/);
    // The wheel moves it, and with Ctrl it zooms where the pointer is.
    await page.mouse.move(moved.x + 10, moved.y + 10);
    await page.mouse.wheel(20, 30);
    await expect.poll(async () => Math.round((await box(page, 'Opening plan')).y - moved.y)).toBe(-30);
    const rolled = await box(page, 'Opening plan');
    await page.mouse.move(rolled.x, rolled.y);
    await page.keyboard.down('Control');
    await page.mouse.wheel(0, -40);
    await page.keyboard.up('Control');
    await expect.poll(async () => (await box(page, 'Opening plan')).width).toBeGreaterThan(rolled.width * 1.3);
    const near = await box(page, 'Opening plan');
    expect(Math.abs(near.x - rolled.x)).toBeLessThan(1.5);
    expect(Math.abs(near.y - rolled.y)).toBeLessThan(1.5);
    await tool(page, 'Zoom out').click();
    expect((await box(page, 'Opening plan')).width).toBeLessThan(near.width);
    await tool(page, 'Show everything').click();
    const whole = await box(page, 'Opening plan');
    expect(whole.x).toBeGreaterThanOrEqual(frame.x);
    await card(page, 'Opening plan').getByRole('link').click();
    await expect(page).toHaveURL(/#notebook\/bakery\/plan\.md$/);
  });

  test('a card reached with the keyboard comes into sight', async ({ page }) => {
    await openCanvas(page);
    for (let i = 0; i < 12; i++) await tool(page, 'Zoom in').click();
    const frame = (await canvas(page).boundingBox())!;
    await page.getByRole('button', { name: 'Show lists' }).focus();
    const links = await cards(page).getByRole('link').count();
    for (let i = 0; i < 30; i++) {
      await page.keyboard.press('Tab');
      if (await card(page, 'Menu on the website').getByRole('link').evaluate((node) => node === document.activeElement)) break;
    }
    expect(links).toBeGreaterThan(8);
    await expect(card(page, 'Menu on the website').getByRole('link')).toBeFocused();
    const seen = await box(page, 'Menu on the website');
    expect(seen.x + seen.width / 2).toBeGreaterThan(frame.x);
    expect(seen.x + seen.width / 2).toBeLessThan(frame.x + frame.width);
    expect(seen.y + seen.height / 2).toBeGreaterThan(frame.y);
    expect(seen.y + seen.height / 2).toBeLessThan(frame.y + frame.height);
    await expect(card(page, site)).toHaveAttribute('data-dim', 'false');
    await expect(card(page, 'Menu')).toHaveAttribute('data-dim', 'true');
  });

  test('a type lights up its cards', async ({ page }) => {
    await openCanvas(page);
    await tool(page, 'Decisions').click();
    await expect(tool(page, 'Decisions')).toHaveAttribute('aria-pressed', 'true');
    await page.mouse.move(0, 0);
    await expect(page.locator('.canvas-card[data-dim="false"]')).toHaveCount(1);
    await expect(card(page, 'We buy the used oven')).toHaveAttribute('data-dim', 'false');
    await tool(page, 'Decisions').click();
    await expect(page.locator('.canvas-card[data-dim="true"]')).toHaveCount(0);
  });
});

test('pointing at a card shows what it is linked to', async ({ page }) => {
  await openCanvas(page);
  await card(page, 'We buy the used oven').hover();
  await expect(page.locator('.canvas-card[data-dim="false"]')).toHaveCount(3);
  for (const title of ['Opening plan', 'Which mill has the best flour?']) await expect(card(page, title)).toHaveAttribute('data-dim', 'false');
  await expect(page.locator('.canvas-wires g[data-lit="true"]')).toHaveCount(2);
  await page.mouse.move(0, 0);
  await expect(page.locator('.canvas-card[data-dim="true"]')).toHaveCount(0);
});

test('two fingers zoom the canvas', async ({ page }) => {
  await openCanvas(page);
  const before = await box(page, 'Opening plan');
  await page.locator('.canvas-frame').evaluate((node) => {
    const { left, top } = node.getBoundingClientRect();
    const send = (type: string, pointerId: number, x: number) => node.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerId, pointerType: 'touch', button: type === 'pointermove' ? -1 : 0, clientX: left + x, clientY: top + 200 }));
    // The browser refuses to follow a finger that is not on the glass.
    Object.assign(node, { setPointerCapture: () => undefined, hasPointerCapture: () => true });
    send('pointerdown', 11, 300);
    send('pointerdown', 12, 400);
    send('pointermove', 11, 250);
    send('pointermove', 12, 450);
    send('pointerup', 11, 250);
    send('pointerup', 12, 450);
  });
  await expect.poll(async () => (await box(page, 'Opening plan')).width).toBeGreaterThan(before.width * 1.8);
});

test('two hundred notes ask for the text of only those on the screen', async ({ page }) => {
  const many = Array.from({ length: 200 }, (_, i): Note => ({ file: `n${i}.md`, title: `Note ${i}`, links: i ? [`n${Math.floor(i / 6)}.md`] : [], text: 'Words' }));
  const state = await openCanvas(page, { notes: many });
  await expect(cards(page)).toHaveCount(206);
  expect(state.read.filter((path) => path === 'pages?links=true')).toHaveLength(1);
  await page.waitForTimeout(1500);
  expect(state.read.filter((path) => path.endsWith('.md')).length).toBeLessThan(60);
  await tool(page, 'Show everything').click();
  await expect(page.locator('.canvas-text')).toHaveCount(0);
});

test('notes that cannot be read leave the rest and can be tried again', async ({ page }) => {
  const state = await openCanvas(page, { failed: true });
  await expect(page.getByText('Some notes could not be loaded.')).toBeVisible();
  await expect(card(page, 'Suppliers')).toHaveCount(1);
  await expect(card(page, 'Opening plan')).toHaveCount(0);
  state.failed = false;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(card(page, 'Opening plan')).toHaveCount(1);
  await expect(page.getByText('Some notes could not be loaded.')).toHaveCount(0);
});

test('the canvas works after its first card arrives', async ({ page }) => {
  const state = await openCanvas(page, { notes: [{ file: 'first.md', title: 'First note', text: 'Words' }], alone: true, failed: true });
  state.failed = false;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(card(page, 'First note')).toBeVisible();
  const before = await box(page, 'First note');
  await page.mouse.move(before.x + 20, before.y + 20);
  await page.mouse.wheel(0, 40);
  await expect.poll(async () => (await box(page, 'First note')).y).toBeLessThan(before.y - 20);
});

test('notes that are linked with each other stand on one side, so no line runs behind a card', async () => {
  const card = (id: string, ...links: string[]) => ({ id, w: 240, h: 148, links });
  const { places, wires } = layCanvas([card('plan', 'menu', 'mill', 'oven', 'rota'), card('menu'), card('mill', 'oven'), card('oven'), card('rota')], 1.6);
  const plan = places.get('plan')!;
  expect(wires).toHaveLength(5);
  expect(places.get('mill')!.x > plan.x).toBe(places.get('oven')!.x > plan.x);
});

test('a line never runs behind a card, however many a note links to', async ({ page }) => {
  // A hub with three columns on each side, one of its notes with more of its own, and two links across.
  const notes = Array.from({ length: 34 }, (_, i): Note => ({
    file: `n${i}.md`, title: `Note ${i}`, text: i % 4 ? 'Words' : 'Words '.repeat(80),
    links: i === 0 ? Array.from({ length: 24 }, (_, to) => `n${to + 1}.md`) : i === 5 ? ['n22.md'] : i === 30 ? ['n1.md', 'n9.md'] : i > 24 ? ['n1.md'] : [],
  }));
  await openCanvas(page, { notes });
  await tool(page, 'Show everything').click();
  const lines = page.locator('.canvas-wires g');
  const behind = () => lines.evaluateAll((all) => all.filter((line) => line.getAttribute('data-faint') !== 'true').flatMap((line) => {
    const path = line.querySelector('path')!;
    const matrix = path.getScreenCTM()!;
    const boxes = [...document.querySelectorAll('.canvas-card')].map((card) => card.getBoundingClientRect());
    const crossed = new Set<number>();
    for (let at = 0; at <= path.getTotalLength(); at += 4) {
      const { x, y } = path.getPointAtLength(at).matrixTransform(matrix);
      boxes.forEach((one, i) => { if (x > one.left + 1 && x < one.right - 1 && y > one.top + 1 && y < one.bottom - 1) crossed.add(i); });
    }
    return [...crossed];
  }));
  expect(await behind()).toEqual([]);
  // Only the two links across may do so, and they are drawn faint until one of their cards is pointed at.
  const faint = page.locator('.canvas-wires g[data-faint="true"]');
  await expect(faint).toHaveCount(2);
  await expect(faint.first()).toHaveCSS('opacity', '0.45');
  await card(page, 'Note 5').hover();
  await expect(page.locator('.canvas-wires g[data-faint="true"][data-lit="true"]')).toHaveCSS('opacity', '1');
});

test('a table on a card ends with a whole row, and no cell takes two lines', async ({ page }) => {
  await openCanvas(page, { notes: [{ file: 'mill.md', title: 'Mill', text: '| Mill | 25 kg | Days |\n| --- | --- | --- |\n' + '| Hill Farm | £19 | Monday |\n'.repeat(12) }] });
  const rows = card(page, 'Mill').locator('tr');
  await expect(rows).toHaveCount(13);
  await expect.poll(() => rows.evaluateAll((all) => all.filter((row) => getComputedStyle(row).visibility === 'visible').length)).toBeGreaterThan(1);
  const seen = await rows.evaluateAll((all) => all.filter((row) => getComputedStyle(row).visibility === 'visible').map((row) => ({ bottom: row.getBoundingClientRect().bottom, height: (row as HTMLElement).offsetHeight })));
  expect(seen.length).toBeLessThan(13);
  const edge = (await card(page, 'Mill').boundingBox())!;
  expect(Math.max(...seen.map(({ bottom }) => bottom))).toBeLessThanOrEqual(edge.y + edge.height);
  expect(Math.max(...seen.map(({ height }) => height))).toBeLessThan(36);
  // Every column is in sight, and nothing scrolls.
  expect(await card(page, 'Mill').locator('table').evaluate((table) => table.parentElement!.scrollWidth - table.parentElement!.clientWidth)).toBe(0);
});

test('from far away a request shows its title in larger words, and no date', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openCanvas(page);
  const request = card(page, 'Order the oven');
  const title = request.getByRole('link');
  const wide = () => title.evaluate((node) => parseFloat(getComputedStyle(node).fontSize));
  await expect(request.locator('time')).toBeVisible();
  const near = await wide();
  await tool(page, 'Show everything').click();
  await expect(request.locator('time')).toBeHidden();
  expect(await wide()).toBeGreaterThan(near * 1.3);
  await expect(request.getByRole('img')).toHaveCount(1);
  expect(await title.evaluate((node) => node.scrollHeight <= node.parentElement!.parentElement!.clientHeight)).toBe(true);
});
