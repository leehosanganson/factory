import AxeBuilder from '@axe-core/playwright';
import { layCanvas, placeCanvas, type CanvasItem, type Place } from '../src/canvas-layout.js';
import { shortReads, ticketEvents } from './link-events.js';
import { colour } from './colours.js';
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

type Spot = { folder: string; item: string; x: number; y: number };
type Open = { notes?: Note[]; view?: string; failed?: boolean; alone?: boolean; editable?: boolean; places?: Spot[]; address?: string; gone?: string[] };
const spot = (file: string, x: number, y: number): Spot => ({ folder: 'bakery', item: 'page:' + file, x, y });

// openCanvas opens a project of two notebooks and a code folder. notes can change what the server holds, and places is
// where it keeps the cards. refuse makes changes of the places fail, unread makes reading them fail, and hold and wait
// make a change or an answer wait. sent is every change that arrived.
async function openCanvas(page: Page, { notes = plan, view = 'canvas', failed = false, alone = false, editable = true, places = [], address = '#project/p1', gone = [] }: Open = {}) {
  const state = {
    notes, failed, read: [] as string[], editable, places, refuse: false, unread: false, reads: 0,
    hold: undefined as Promise<void> | undefined, wait: undefined as Promise<void> | undefined,
    sent: [] as { method: string; path: string; moved: Spot[]; rest: Spot[] }[],
  };
  await openProjects(page, { projects: address !== '#project/p1' ? [] : [project('p1', 'Bakery', alone ? ['bakery'] : ['bakery', 'suppliers', site, ...gone], { picture: 'bread' })] });
  if (alone) await page.route('**/ui/api/v1/threads?**', (route) => route.fulfill({ json: { threads: [], has_more: false } }));
  await page.route('**/ui/api/v1/folder/notebooks/bakery/**', (route) => {
    const { pathname, search } = new URL(route.request().url());
    const file = decodeURIComponent(pathname.split('/').at(-1)!);
    state.read.push(file + search);
    if (file === 'shop.png') return route.fulfill({ body: shop, contentType: 'image/svg+xml' });
    if (state.failed) return route.fulfill({ status: 503, json: { error: { code: 'folder_unavailable' } } });
    const infos = state.notes.map(({ file, title, type, links }, i) => ({ file, title, type, links, hash: file, size: (state.notes[i].text ?? '').length + title.length + 5, updated_at: day(10 - i) }));
    if (file === 'pages') return route.fulfill({ json: { pages: infos, pictures: alone ? [] : [{ file: 'shop.png', size: 9, updated_at: day(10) }], truncated: false, skipped: [] } });
    const at = state.notes.findIndex((note) => note.file === file);
    if (at < 0) return route.fulfill({ status: 404, json: { error: { code: 'page_not_found' } } });
    return route.fulfill({ json: { page: infos[at], content: `# ${infos[at].title}\n\n${state.notes[at].text ?? ''}\n` } });
  });
  await page.route('**/ui/api/v1/project-*/*/canvas', async (route) => {
    const method = route.request().method();
    if (method === 'GET') {
      state.reads++;
      const json = { editable: state.editable, places: state.places };
      await state.wait;
      return state.unread ? route.fulfill({ status: 503, json: { error: { code: 'projects_unavailable' } } }) : route.fulfill({ json });
    }
    const { moved, rest } = (route.request().postDataJSON() ?? { moved: [], rest: [] }) as { moved: Spot[]; rest: Spot[] };
    state.sent.push({ method, path: decodeURIComponent(new URL(route.request().url()).pathname.split('/v1/')[1]), moved, rest });
    const { refuse, hold } = state;
    await hold;
    if (refuse) return route.fulfill({ status: 503, json: { error: { code: 'projects_unavailable', message: 'Refused.' } } });
    const old = state.places;
    const has = (list: Spot[], one: Spot) => list.some(({ folder, item }) => folder === one.folder && item === one.item);
    if (method === 'DELETE') state.places = [];
    else state.places = [...moved, ...old.filter((one) => !has(moved, one)), ...rest.filter((one) => !has(old, one) && !has(moved, one))];
    return method === 'DELETE' ? route.fulfill({ json: { editable: true, places: old } }) : route.fulfill({ status: 204 });
  });
  await page.evaluate((hash) => { location.hash = hash; }, address);
  await expect(page.locator('h1')).toHaveText(address === '#project/p1' ? 'Bakery' : 'Opening plan');
  if (view === 'canvas') {
    if (page.viewportSize()!.width < 941) await page.getByRole('button', { name: 'Project options' }).click();
    await page.getByRole('button', { name: 'Show canvas' }).click();
    if (alone && failed) await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
    else await expect(alone && !notes.length ? page.getByText('Nothing here yet.') : cards(page).first()).toBeVisible();
  }
  return state;
}
const canvas = (page: Page) => page.getByRole('region', { name: 'Canvas' });
const cards = (page: Page) => page.locator('.canvas-card');
const card = (page: Page, text: string) => cards(page).filter({ has: page.getByRole('link', { name: text, exact: true }) });
const canvasPlace = (page: Page) => page.locator('.project-canvas.is-empty');
const tool = (page: Page, name: string) => canvas(page).getByRole('button', { name, exact: true });
const box = async (page: Page, text: string) => (await card(page, text).boundingBox())!;

test('a new ticket adds a line to a note until the mention is removed', async ({ page }) => {
  await ticketEvents(page);
  const note = { asset_id: 'A-1', kind: 'page', project: 'bakery', file: 'plan.md' };
  const ticket = { asset_id: 'A-2', id: 'changed', kind: 'ticket', title: 'Order the oven', project: 'bakery', status: 'todo', state: 'todo', updated_at: day(1), created_at: day(1) };
  let present = false, mentions = true;
  let reads = 0;
  await page.route('**/assets?links=bakery', route => {
    reads++;
    return route.fulfill({ json: { assets: present ? [note, { ...ticket, links: mentions ? ['A-1'] : [] }] : [note] } });
  });
  await openCanvas(page, { alone: true, notes: [{ file: 'plan.md', title: 'Opening plan' }] });
  await expect.poll(() => reads).toBe(1);
  const change = () => page.evaluate(() => window.dispatchEvent(new Event('change-ticket')));
  // A ticket of another project does not ask for the lines again.
  await change();
  await page.waitForTimeout(600);
  expect(reads).toBe(1);
  await page.route('**/ui/api/v1/threads?**', route => route.fulfill({ json: { threads: [ticket], has_more: false } }));
  present = true;
  await change();
  await expect(card(page, ticket.title)).toBeVisible();
  await expect(card(page, ticket.title)).toContainText('Linked to Opening plan');
  await expect(page.locator('.canvas-wires g')).toHaveCount(1);
  mentions = false;
  await change();
  await expect(page.locator('.canvas-wires g')).toHaveCount(0);
});

test('tickets that never answer say so, and the next news brings them', async ({ page }) => {
  await shortReads(page);
  await ticketEvents(page);
  await openCanvas(page, { alone: true, notes: [{ file: 'plan.md', title: 'Opening plan' }] });
  const ticket = { id: 'changed', title: 'Order the oven', project: 'bakery', status: 'todo', state: 'todo', updated_at: day(1), created_at: day(1) };
  let stall = true;
  await page.route('**/ui/api/v1/threads?**', route => stall ? undefined : route.fulfill({ json: { threads: [ticket], has_more: false } }));
  await page.evaluate(() => { location.hash = '#everything'; });
  await expect(page.locator('h1')).toHaveText('Assets');
  await page.evaluate(() => { location.hash = '#project/p1'; });
  await expect(page.getByText('Tickets could not be loaded.')).toBeVisible({ timeout: 10000 });
  stall = false;
  await page.evaluate(() => window.dispatchEvent(new Event('change-ticket')));
  await expect(card(page, ticket.title)).toBeVisible({ timeout: 10000 });
  await expect(page.getByText('Tickets could not be loaded.')).toHaveCount(0);
});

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
    await expect(page.getByRole('region', { name: 'Open tickets' })).toBeVisible();
    if (page.viewportSize()!.width < 941) await page.getByRole('button', { name: 'Project options' }).click();
    await page.getByRole('button', { name: 'Show canvas' }).click();
    await expect(page.getByRole('button', { name: page.viewportSize()!.width < 941 ? 'Project options' : 'Show lists' })).toBeFocused();
    await expect(page.getByRole('region', { name: 'Open tickets' })).toHaveCount(0);
    await page.evaluate(() => { location.hash = '#goals'; });
    await expect(page.locator('h1')).toHaveText('Goals');
    await page.goBack();
    await expect(canvas(page)).toBeVisible();
    if (page.viewportSize()!.width < 941) await page.getByRole('button', { name: 'Project options' }).click();
    await page.getByRole('button', { name: 'Show lists' }).click();
    await page.evaluate(() => { location.hash = '#goals'; });
    await expect(page.locator('h1')).toHaveText('Goals');
    await page.goBack();
    await expect(page.getByRole('region', { name: 'Open tickets' })).toBeVisible();
    await expect(canvas(page)).toHaveCount(0);
  });

  test('drags, zooms and opens a card', async ({ page }) => {
    await openCanvas(page, { editable: false });
    const before = await box(page, 'Opening plan');
    const frame = (await canvas(page).boundingBox())!;
    // A drag that starts on a card moves the canvas when nobody may move the cards, and does not open the card.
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
    await page.getByRole('button', { name: width < 941 ? 'Project options' : 'Show lists' }).focus();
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

test('asset links join two notes once in both directions', async ({ page }) => {
  const notes = [{ file: 'one.md', title: 'First' }, { file: 'two.md', title: 'Second' }];
  const assets = notes.map((note, i) => ({ ...note, kind: 'page', project: 'bakery', asset_id: 'A-' + (i + 1), links: ['A-' + (2 - i)] }));
  await page.route('**/ui/api/v1/assets?links=bakery', route => route.fulfill({ json: { assets, incomplete: true } }));
  await openCanvas(page, { alone: true, notes });
  await expect(page.getByText('Some lines may be missing.')).toBeVisible();
  await expect(page.locator('.canvas-wires g')).toHaveCount(1);
  for (const note of notes) {
    await card(page, note.title).hover();
    await expect(page.locator('.canvas-wires g[data-lit="true"]')).toHaveCount(1);
  }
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

test('the keyboard moves and zooms the canvas', async ({ page }) => {
  await openCanvas(page);
  await page.locator('.canvas-frame').focus();
  const before = await box(page, 'Opening plan');
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('ArrowDown');
  const moved = await box(page, 'Opening plan');
  expect(moved.x - before.x).toBeCloseTo(-72, 0);
  expect(moved.y - before.y).toBeCloseTo(-72, 0);
  await page.keyboard.press('+');
  await expect.poll(async () => (await box(page, 'Opening plan')).width).toBeGreaterThan(moved.width * 1.2);
  // Without Shift the arrows leave a card where it is, also when it has the focus.
  const place = await where(page, 'Menu');
  await card(page, 'Menu').getByRole('link').focus();
  await page.keyboard.press('ArrowLeft');
  expect(await where(page, 'Menu')).toEqual(place);
  await page.keyboard.press('0');
  const frame = (await canvas(page).boundingBox())!;
  for (const one of await cards(page).all()) expect((await one.boundingBox())!.x).toBeGreaterThanOrEqual(frame.x);
  // An open picture keeps its keys to itself.
  const whole = await box(page, 'Opening plan');
  await cards(page).getByRole('button', { name: 'shop.png' }).click();
  await expect(page.getByRole('dialog', { name: 'shop.png' })).toBeVisible();
  await page.keyboard.press('ArrowRight');
  expect(await box(page, 'Opening plan')).toEqual(whole);
});

test('a focused card has one ring, and cards that step back have another ground', async ({ page }) => {
  await openCanvas(page);
  await page.getByRole('button', { name: 'Show lists' }).focus();
  await page.keyboard.press('Tab');
  await expect(async () => {
    await page.keyboard.press('Tab');
    await expect(card(page, 'Opening plan').getByRole('link')).toBeFocused({ timeout: 200 });
  }).toPass();
  const plan = card(page, 'Opening plan');
  await expect(plan).toHaveCSS('outline-style', 'solid');
  await expect(plan).toHaveCSS('box-shadow', new RegExp(`^${(await colour(page, 'line')).replace(/[()]/g, '\\$&')} 0px 0px 0px 1px$`));
  const ground = (title: string) => card(page, title).evaluate((node) => getComputedStyle(node).backgroundColor);
  expect(await ground('Names for the shop')).not.toBe(await ground('Menu'));
});

test('the empty project offers one start and keeps notes and canvas in the header', async ({ page }) => {
  await openCanvas(page, { notes: [], alone: true, view: 'lists' });
  await expect(page.locator('.first-steps')).toHaveText('No tickets or notes yet.');
  const ticket = page.getByRole('main').getByRole('button', { name: 'New ticket' });
  await expect(ticket).toHaveCount(0);
  await page.getByRole('button', { name: 'Add to project' }).click();
  await ticket.click();
  await expect(page.getByLabel('Ticket title', { exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await page.locator('.project-add').getByRole('button').click();
  await expect(page.getByRole('button', { name: 'New note', exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Show canvas' }).click();
  await expect(canvasPlace(page)).toBeVisible();
});

test('an empty canvas starts the first note and the first request', async ({ page }) => {
  await openCanvas(page, { notes: [], alone: true });
  await canvasPlace(page).getByRole('button', { name: 'New ticket' }).click();
  await expect(page.getByLabel('Ticket title', { exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await canvasPlace(page).getByRole('button', { name: 'New note' }).click();
  await expect(page.getByLabel('Page title', { exact: true })).toBeFocused();
});

test('a phone shows a small canvas whole, with titles large enough to read', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openCanvas(page, { notes: plan.slice(0, 3), alone: true, view: 'lists' });
  if (page.viewportSize()!.width < 941) await page.getByRole('button', { name: 'Project options' }).click();
  await page.getByRole('button', { name: 'Show canvas' }).click();
  await expect(cards(page)).toHaveCount(3);
  for (const one of await cards(page).all()) {
    const { x, width } = (await one.boundingBox())!;
    expect(x).toBeGreaterThanOrEqual(0);
    expect(x + width).toBeLessThanOrEqual(390);
  }
  const { width } = await box(page, 'Opening plan');
  const size = await card(page, 'Opening plan').getByRole('link').evaluate((node) => parseFloat(getComputedStyle(node).fontSize));
  expect(size * width / 240).toBeGreaterThanOrEqual(14);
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

test('words that could not be loaded are tried again with the next list of notes', async ({ page }) => {
  await openCanvas(page);
  await tool(page, 'Zoom in').click();
  await expect(card(page, 'Menu')).toContainText('Rye loaf');
  let broken = true, tried = 0;
  await page.route('**/notebooks/bakery/pages/menu.md', (route) => { tried++; return broken ? route.abort() : route.fallback(); });
  await page.reload();
  await expect.poll(() => tried).toBeGreaterThan(0);
  await expect(card(page, 'Menu')).not.toContainText('Rye loaf');
  broken = false;
  // The person comes back after a minute, and the list says the same.
  await page.evaluate(() => {
    const now = Date.now;
    window.dispatchEvent(new Event('blur'));
    Date.now = () => now() + 61_000;
    window.dispatchEvent(new Event('focus'));
    Date.now = now;
  });
  await expect(card(page, 'Menu')).toContainText('Rye loaf');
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
  await expect(card(page, 'Opening plan')).toBeInViewport({ ratio: 1 });
  const request = card(page, 'Order the oven');
  const title = request.getByRole('link');
  const wide = () => title.evaluate((node) => parseFloat(getComputedStyle(node).fontSize));
  await expect(request.locator('time')).toBeVisible();
  const near = await wide();
  await tool(page, 'Show everything').click();
  await expect(request.locator('time')).toBeHidden();
  expect(await wide()).toBeGreaterThan(near * 1.3);
  await expect(request.getByRole('img', { name: 'Needs you' })).toBeVisible();
  await expect(request.getByRole('img', { name: 'Waiting for Mia' })).toBeVisible();
  expect(await title.evaluate((node) => node.scrollHeight <= node.parentElement!.parentElement!.clientHeight)).toBe(true);
});

// where is the place of a card on the canvas, however the canvas is moved or zoomed.
const where = (page: Page, text: string) => card(page, text).evaluate((node: HTMLElement) => ({ x: parseFloat(node.style.left), y: parseFloat(node.style.top) }));
const everywhere = (page: Page) => cards(page).evaluateAll((all) => Object.fromEntries(all.map((node) => [(node as HTMLElement).dataset.id!, [(node as HTMLElement).style.left, (node as HTMLElement).style.top].map(parseFloat)])));
// drawnAgain tells which cards and lines React draws again from now on. It gives such a node new properties, also when
// nothing about it changed.
async function drawnAgain(page: Page) {
  await page.evaluate(() => {
    const nodes = [...document.querySelectorAll('.canvas-card, .canvas-wires g')];
    const drawn = (node: Element) => (node as unknown as Record<string, unknown>)[Object.keys(node).find((key) => key.startsWith('__reactProps'))!];
    const before = nodes.map(drawn);
    Object.assign(window, { again: () => nodes.filter((node, i) => drawn(node) !== before[i]).map((node) => node.getAttribute('data-id') ?? 'line') });
  });
  return () => page.evaluate(() => (window as unknown as { again: () => string[] }).again());
}

// take presses a card on its words and carries it, without letting go.
async function take(page: Page, text: string, dx: number, dy: number) {
  const { x, y } = (await card(page, text).getByRole('link').locator('span').first().boundingBox())!;
  await page.mouse.move(x + 8, y + 8);
  await page.mouse.down();
  await page.mouse.move(x + 8 + dx, y + 8 + dy, { steps: 6 });
}
async function carry(page: Page, text: string, dx: number, dy: number) {
  await take(page, text, dx, dy);
  await page.mouse.up();
}
function gate() {
  let open = () => {};
  return { shut: new Promise<void>((done) => { open = done; }), open: () => open() };
}
const near = (a: number, b: number) => expect(Math.abs(a - b)).toBeLessThanOrEqual(1);
const shownPath = (page: Page) => page.evaluate(() => location.hash);

test.describe('moving cards', () => {
  test.use({ viewport: { width: 1280, height: 844 }, contextOptions: { reducedMotion: 'reduce' } });

  test('a card goes where the mouse carries it, with its lines, and nothing else moves', async ({ page }) => {
    const state = await openCanvas(page);
    await expect(tool(page, 'Tidy up')).toHaveCount(0);
    const before = await everywhere(page);
    const start = await where(page, 'Names for the shop');
    const seen = await box(page, 'Opening plan');
    // The words are a link. Everywhere else a hand takes the card.
    const cursors = card(page, 'Menu').getByRole('link').evaluate((node) => [getComputedStyle(node.querySelector('span')!).cursor, getComputedStyle(node, '::after').cursor]);
    expect(await cursors).toEqual(['pointer', 'grab']);
    const id = (await card(page, 'Menu').getAttribute('data-id'))!;
    await take(page, 'Menu', 150, -90);
    const held = card(page, 'Menu');
    await expect(held).toHaveAttribute('data-lifted', 'true');
    await expect(page.locator('.canvas-card[data-lifted="true"]')).toHaveCount(1);
    await expect(page.locator('.canvas-frame')).toHaveCSS('cursor', 'grabbing');
    expect(await held.evaluate((node) => [getComputedStyle(node).zIndex, getComputedStyle(node).boxShadow.includes('56px')])).toEqual(['1', true]);
    const now = await everywhere(page);
    const { z } = await page.locator('.canvas-plane').evaluate((node) => ({ z: new DOMMatrix(getComputedStyle(node).transform).a }));
    near(now[id][0], before[id][0] + 150 / z);
    near(now[id][1], before[id][1] - 90 / z);
    expect({ ...now, [id]: 0 }).toEqual({ ...before, [id]: 0 });
    // The view still showed everything by itself, and it stays as it was.
    const after = await box(page, 'Opening plan');
    near(after.x, seen.x);
    near(after.y, seen.y);
    const touches = () => held.evaluate((node: HTMLElement) => {
      const left = parseFloat(node.style.left), top = parseFloat(node.style.top);
      return [...document.querySelectorAll('.canvas-wires circle')].map((one) => [Number(one.getAttribute('cx')), Number(one.getAttribute('cy'))])
        .some(([x, y]) => x >= left - 1 && x <= left + node.offsetWidth + 1 && y >= top - 1 && y <= top + node.offsetHeight + 1);
    });
    expect(await touches()).toBe(true);
    expect(state.sent).toEqual([]);
    await page.mouse.up();
    // One message: the card that moved, and where all the others stand.
    await expect.poll(() => state.sent.length).toBe(1);
    const [{ method, path, moved, rest }] = state.sent;
    expect([method, path]).toEqual(['PUT', 'project-groups/p1/canvas']);
    expect(moved).toEqual([spot('menu.md', Math.round(now[id][0]), Math.round(now[id][1]))]);
    expect(rest.map(({ folder, item }) => folder + ' ' + item).sort()).toEqual([
      ...plan.filter(({ file }) => file !== 'menu.md').map(({ file }) => 'bakery page:' + file), 'bakery picture:shop.png', 'bakery request:oven',
      'suppliers page:plan.md', 'suppliers request:flour', site + ' ', site + ' request:menu',
    ].sort());
    const other = rest.find(({ item }) => item === 'page:names.md')!;
    expect([other.x, other.y]).toEqual([Math.round(start.x), Math.round(start.y)]);
    expect([...moved, ...rest].every(({ x, y }) => Number.isInteger(x) && Number.isInteger(y))).toBe(true);
    await expect(held).toHaveAttribute('data-lifted', 'false');
    const last = await everywhere(page);
    for (const [key, [x, y]] of Object.entries(now)) { near(last[key][0], x); near(last[key][1], y); }
    expect(await shownPath(page)).toBe('#project/p1');
    // It is there again after a reload of the places, and Z takes it back.
    await expect(tool(page, 'Tidy up')).toBeVisible();
    await page.keyboard.press('z');
    await expect.poll(() => state.sent.length).toBe(2);
    expect(state.sent[1]).toMatchObject({ moved: [spot('menu.md', Math.round(before[id][0]), Math.round(before[id][1]))], rest: [] });
    // Now every card has a place, so the next move is about one card only.
    await carry(page, 'Menu', 40, 0);
    await expect.poll(() => state.sent.length).toBe(3);
    expect(state.sent[2].rest).toEqual([]);
  });

  test('a card without a link moves with the mouse, and its words are not selected', async ({ page }) => {
    const state = await openCanvas(page, { gone: ['cellar'] });
    const away = page.locator('.canvas-card[data-kind="away"]');
    await expect(away).toContainText('Not available');
    await expect(away.locator('a, button')).toHaveCount(0);
    const { x, y } = (await away.locator('.canvas-caption > span').nth(1).boundingBox())!;
    await page.mouse.move(x + 2, y + 6);
    await page.mouse.down();
    await page.mouse.move(x + 90, y - 80, { steps: 6 });
    await expect(away).toHaveAttribute('data-lifted', 'true');
    expect(await page.evaluate(() => String(getSelection()))).toBe('');
    await page.mouse.up();
    await expect.poll(() => state.sent.length).toBe(1);
    expect(state.sent[0].moved).toMatchObject([{ folder: 'cellar', item: '' }]);
  });

  test('a click and a small slip open the card, and empty space moves the canvas', async ({ page }) => {
    const state = await openCanvas(page);
    const before = await everywhere(page);
    const seen = await box(page, 'Menu');
    const frame = (await canvas(page).boundingBox())!;
    await page.mouse.move(frame.x + 12, frame.y + 12);
    await page.mouse.down();
    await page.mouse.move(frame.x + 72, frame.y + 52, { steps: 4 });
    await page.mouse.up();
    near((await box(page, 'Menu')).x, seen.x + 60);
    near((await box(page, 'Menu')).y, seen.y + 40);
    expect(await everywhere(page)).toEqual(before);
    await take(page, 'Menu', 4, 3);
    await expect(card(page, 'Menu')).toHaveAttribute('data-lifted', 'false');
    await page.mouse.up();
    await expect(page).toHaveURL(/#notebook\/bakery\/menu\.md$/);
    expect(state.sent).toEqual([]);
  });

  test('a finger on a card moves the canvas', async ({ page }) => {
    const state = await openCanvas(page);
    const before = await everywhere(page);
    const seen = await box(page, 'Menu');
    const drag = (pointerType: string) => card(page, 'Menu').evaluate((node, pointerType) => {
      const { left, top } = node.getBoundingClientRect();
      const frame = node.closest('.canvas-frame')!;
      Object.assign(frame, { setPointerCapture: () => undefined, hasPointerCapture: () => true });
      const send = (type: string, x: number, buttons: number) => node.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerId: 21, pointerType, button: type === 'pointermove' ? -1 : 0, buttons, clientX: left + 20 + x, clientY: top + 20 }));
      send('pointerdown', 0, 1);
      send('pointermove', 50, 1);
      send('pointerup', 50, 0);
    }, pointerType);
    await drag('touch');
    await expect.poll(async () => Math.round((await box(page, 'Menu')).x - seen.x)).toBe(50);
    expect(await everywhere(page)).toEqual(before);
    expect(state.sent).toEqual([]);
    // A pen takes the card, like the mouse.
    await drag('pen');
    await expect.poll(() => state.sent.length).toBe(1);
    expect(state.sent[0].moved[0].item).toBe('page:menu.md');
  });

  test('Escape puts the card back, and letting go then opens nothing', async ({ page }) => {
    const state = await openCanvas(page);
    const before = await everywhere(page);
    await take(page, 'Menu', 200, 60);
    expect(await everywhere(page)).not.toEqual(before);
    await page.keyboard.press('Escape');
    expect(await everywhere(page)).toEqual(before);
    await expect(card(page, 'Menu')).toHaveAttribute('data-lifted', 'false');
    // Back over its own words the card stays put.
    const { x, y } = await box(page, 'Menu');
    await page.mouse.move(x + 60, y + 20);
    await page.mouse.up();
    await page.waitForTimeout(300);
    expect(await everywhere(page)).toEqual(before);
    expect(await shownPath(page)).toBe('#project/p1');
    expect(state.sent).toEqual([]);
  });

  test('a card that could not be saved goes back, and can be tried again', async ({ page }) => {
    const state = await openCanvas(page);
    const before = await everywhere(page);
    const { shut, open } = gate();
    Object.assign(state, { refuse: true, hold: shut });
    await carry(page, 'Menu', 120, 80);
    await expect.poll(() => state.sent.length).toBe(1);
    // It stands at its new place before the server answers.
    const wanted = await everywhere(page);
    expect(wanted).not.toEqual(before);
    open();
    await expect(page.getByText('The card was not moved.')).toBeVisible();
    expect(await everywhere(page)).toEqual(before);
    await expect(page.locator('[data-announcer="assertive"]')).toHaveText('The card was not moved.');
    Object.assign(state, { refuse: false, hold: undefined });
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect.poll(() => state.sent.length).toBe(2);
    expect(state.sent[1]).toEqual(state.sent[0]);
    expect(await everywhere(page)).toEqual(wanted);
    await expect(page.getByText('The card was not moved.')).toHaveCount(0);
  });

  test('two quick moves are sent in order, and the second does not keep what the first could not save', async ({ page }) => {
    const state = await openCanvas(page);
    const menu = await where(page, 'Menu');
    const { shut, open } = gate();
    Object.assign(state, { refuse: true, hold: shut });
    await carry(page, 'Menu', 120, 80);
    await carry(page, 'Names for the shop', 60, 40);
    await expect.poll(() => state.sent.length).toBe(1);
    await page.waitForTimeout(300);
    expect(state.sent.map(({ moved }) => moved[0].item)).toEqual(['page:menu.md']);
    Object.assign(state, { refuse: false, hold: undefined });
    open();
    await expect.poll(() => state.sent.map(({ moved }) => moved[0].item)).toEqual(['page:menu.md', 'page:names.md']);
    expect(state.sent[1].rest.find(({ item }) => item === 'page:menu.md')).toEqual(spot('menu.md', Math.round(menu.x), Math.round(menu.y)));
    // Both saved: the second tells of its own card only.
    const slow = gate();
    state.hold = slow.shut;
    await carry(page, 'Menu', 30, 30);
    await carry(page, 'Names for the shop', 30, 30);
    slow.open();
    await expect.poll(() => state.sent.slice(2).map(({ moved, rest }) => [moved[0].item, rest.length])).toEqual([['page:menu.md', 0], ['page:names.md', 0]]);
  });

  test('Shift and the arrow keys move a card, and one save tells of several presses', async ({ page }) => {
    const state = await openCanvas(page);
    const link = card(page, 'Menu').getByRole('link');
    const start = await where(page, 'Menu');
    await expect(link).toHaveAttribute('aria-keyshortcuts', 'Shift+ArrowUp Shift+ArrowDown Shift+ArrowLeft Shift+ArrowRight');
    for (const other of [card(page, 'Order the oven').getByRole('link'), cards(page).getByRole('button', { name: 'shop.png' })]) await expect(other).toHaveAttribute('aria-keyshortcuts', /Shift/);
    await link.focus();
    await page.keyboard.press('ArrowRight');
    expect(await where(page, 'Menu')).toEqual(start);
    for (const key of ['ArrowRight', 'ArrowRight', 'ArrowRight', 'ArrowUp']) await page.keyboard.press('Shift+' + key);
    expect(await where(page, 'Menu')).toEqual({ x: start.x + 72, y: start.y - 24 });
    await expect.poll(() => state.sent.length).toBe(1);
    expect(state.sent[0].moved).toEqual([spot('menu.md', Math.round(start.x + 72), Math.round(start.y - 24))]);
    expect(state.sent[0].rest).toHaveLength((await cards(page).count()) - 1);
    await expect(page.locator('[data-announcer="polite"]')).toHaveText('Moved.');
    await expect(link).toBeFocused();
    // Far away it is still in sight.
    for (let i = 0; i < 45; i++) await page.keyboard.press('Shift+ArrowDown');
    const frame = (await canvas(page).boundingBox())!;
    const seen = await box(page, 'Menu');
    expect(seen.y).toBeGreaterThan(frame.y);
    expect(seen.y + seen.height).toBeLessThanOrEqual((await tool(page, 'Zoom in').boundingBox())!.y);
    // Leaving the page at once still saves it.
    const far = await where(page, 'Menu');
    await page.keyboard.press('Shift+ArrowLeft');
    await page.evaluate(() => { location.hash = '#goals'; });
    await expect.poll(() => state.sent.at(-1)!.moved[0].x).toBe(Math.round(far.x - 24));
  });

  test('Tidy up takes the places away, and Undo brings them back', async ({ page }) => {
    const hidden = spot('finished.md', 5, 5);
    const state = await openCanvas(page, { places: [spot('menu.md', 900, 700), spot('plan.md', -300, -200), hidden] });
    const moved = await everywhere(page);
    expect(await where(page, 'Menu')).toEqual({ x: 900, y: 700 });
    await tool(page, 'Tidy up').click();
    await expect(tool(page, 'Tidy up')).toHaveCount(0);
    await expect(tool(page, 'Zoom out')).toBeFocused();
    await expect.poll(() => state.sent.map(({ method, path }) => method + ' ' + path)).toEqual(['DELETE project-groups/p1/canvas']);
    // The automatic layout, all of it in sight.
    await expect.poll(async () => (await where(page, 'Menu')).x).not.toBe(900);
    const frame = (await canvas(page).boundingBox())!;
    for (const node of await cards(page).all()) {
      const { x, y } = (await node.boundingBox())!;
      expect(x).toBeGreaterThan(frame.x);
      expect(y).toBeGreaterThan(frame.y);
    }
    const toast = page.locator('.action-toast');
    await expect(toast).toContainText('Tidied up.');
    await toast.getByRole('button', { name: 'Undo' }).click();
    await expect.poll(() => state.sent.length).toBe(2);
    expect(state.sent[1]).toMatchObject({ method: 'PUT', moved: [spot('menu.md', 900, 700), spot('plan.md', -300, -200), hidden], rest: [] });
    expect(await everywhere(page)).toEqual(moved);
    await expect(tool(page, 'Tidy up')).toBeVisible();
  });

  test('Undo of Tidy up also brings back what this person looked at', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await openCanvas(page, { places: plan.map(({ file }, i) => spot(file, 30_000 + i * 300, 30_000)) });
    await card(page, 'Menu').getByRole('link').focus();
    await tool(page, 'Zoom in').click();
    const seen = await box(page, 'Menu');
    await tool(page, 'Tidy up').click();
    await expect.poll(async () => (await where(page, 'Menu')).x).toBeLessThan(20_000);
    await page.locator('.action-toast').getByRole('button', { name: 'Undo' }).click();
    await expect.poll(async () => (await where(page, 'Menu')).x).toBeGreaterThan(20_000);
    await expect.poll(async () => (await box(page, 'Menu')).x).toBeCloseTo(seen.x, 0);
    expect((await box(page, 'Menu')).width).toBeCloseTo(seen.width, 0);
  });

  test('a pen that was lifted outside does not stop the next press', async ({ page }) => {
    const state = await openCanvas(page);
    await card(page, 'Menu').evaluate((node) => node.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 77, pointerType: 'pen', button: 0, buttons: 1 })));
    await carry(page, 'Menu', 60, 40);
    await expect.poll(() => state.sent.length).toBe(1);
  });

  test('a message holds at most 2,000 places', async ({ page }) => {
    const many = Array.from({ length: 2100 }, (_, i): Note => ({ file: `n${i}.md`, title: `Note ${i}` }));
    const state = await openCanvas(page, { notes: many });
    await expect(cards(page)).toHaveCount(2106);
    await page.keyboard.press('Tab');
    await card(page, 'Note 3').getByRole('link').focus();
    await page.keyboard.press('Shift+ArrowDown');
    await expect.poll(() => state.sent.length).toBe(1);
    expect(state.sent[0].moved.length + state.sent[0].rest.length).toBe(2000);
    state.places = many.map(({ file }, i) => spot(file, i, 0));
    await tool(page, 'Tidy up').click();
    await page.locator('.action-toast').getByRole('button', { name: 'Undo' }).click();
    await expect.poll(() => state.sent.slice(2).map(({ moved, rest }) => [moved.length, rest.length])).toEqual([[2000, 0], [100, 0]]);
  });

  test('without places, or when nobody may change them, cards do not move', async ({ page }) => {
    const state = await openCanvas(page, { editable: false, places: [spot('menu.md', 4000, 4000)] });
    const automatic = await everywhere(page);
    expect(Object.values(automatic).flat().every((value) => value < 4000)).toBe(true);
    const push = async () => {
      const seen = await box(page, 'Opening plan');
      await carry(page, 'Opening plan', 50, 30);
      near((await box(page, 'Opening plan')).x, seen.x + 50);
      near((await box(page, 'Names for the shop')).width, seen.width);
      expect(await everywhere(page)).toEqual(automatic);
    };
    await push();
    await card(page, 'Menu').getByRole('link').focus();
    await page.keyboard.press('Shift+ArrowDown');
    expect(await everywhere(page)).toEqual(automatic);
    await expect(card(page, 'Menu').getByRole('link')).not.toHaveAttribute('aria-keyshortcuts', /./);
    await expect(tool(page, 'Tidy up')).toHaveCount(0);
    // The same when they cannot be read, and the error says so. Trying again reads the notes and the places.
    Object.assign(state, { unread: true, editable: true });
    await page.evaluate(() => { location.hash = '#goals'; });
    await expect(page.locator('h1')).toHaveText('Goals');
    await page.goBack();
    await expect(page.getByText('The places of the cards could not be loaded.')).toBeVisible();
    await push();
    expect(state.sent).toEqual([]);
    state.unread = false;
    state.notes = [...state.notes, { file: 'late.md', title: 'Late note' }];
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect(page.getByText('The places of the cards could not be loaded.')).toHaveCount(0);
    await expect(card(page, 'Late note')).toHaveCount(1);
    await expect.poll(() => where(page, 'Menu')).toEqual({ x: 4000, y: 4000 });
  });

  test('the canvas waits for the notes and the places', async ({ page }) => {
    const state = await openCanvas(page, { view: 'lists', places: [spot('menu.md', 700, 900)] });
    const { shut, open } = gate();
    state.wait = shut;
    if (page.viewportSize()!.width < 941) await page.getByRole('button', { name: 'Project options' }).click();
    await page.getByRole('button', { name: 'Show canvas' }).click();
    await expect.poll(() => state.read.includes('pages?links=true')).toBe(true);
    await page.waitForTimeout(300);
    await expect(cards(page)).toHaveCount(0);
    open();
    await expect(card(page, 'Menu')).toBeVisible();
    expect(await where(page, 'Menu')).toEqual({ x: 700, y: 900 });
  });

  test('a folder on its own has its own address', async ({ page }) => {
    const state = await openCanvas(page, { address: '#project/folder/bakery' });
    await carry(page, 'Menu', 100, 60);
    await expect.poll(() => state.sent.map(({ method, path }) => method + ' ' + path)).toEqual(['PUT project-folders/bakery/canvas']);
  });

  test('of two hundred cards only the one that moves is drawn again, and its lines', async ({ page }) => {
    const many = Array.from({ length: 200 }, (_, i): Note => ({ file: `n${i}.md`, title: `Note ${i}`, links: i ? [`n${Math.floor(i / 6)}.md`] : [], text: 'Words' }));
    await openCanvas(page, { notes: many });
    await expect(cards(page)).toHaveCount(206);
    await take(page, 'Note 1', 20, 20);
    const again = await drawnAgain(page);
    await page.mouse.move(700, 500, { steps: 10 });
    const drawn = await again();
    expect(drawn.filter((one) => one !== 'line')).toEqual([JSON.stringify(['bakery', 'n1.md'])]);
    // Note 1 is linked with note 0, and with six others.
    expect(drawn.filter((one) => one === 'line')).toHaveLength(7);
    await page.mouse.up();
  });
});

test.describe('cards that others move', () => {
  test.use({ viewport: { width: 1280, height: 844 }, contextOptions: { reducedMotion: 'no-preference' }, liveBoard: true });

  // mockCanvasEvents holds the stream open until something is said. The browser then connects again.
  async function mockCanvasEvents(page: Page) {
    let said: ((body: string) => void) | undefined;
    await page.route('**/ui/api/v1/threads/events', (route) => new Promise<void>((done) => {
      said = (body) => { said = undefined; void route.fulfill({ contentType: 'text/event-stream', body: 'retry: 50\n\n' + body }).then(done, done); };
    }));
    return async (event: string, data: object) => {
      await expect.poll(() => !!said).toBe(true);
      said!(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`);
    };
  }

  // record notes every place on the way of the menu from now on.
  const record = (page: Page) => card(page, 'Menu').evaluate((node: HTMLElement) => {
    const all: number[] = [];
    Object.assign(window, { stops: all });
    new MutationObserver(() => all.push(parseFloat(node.style.left))).observe(node, { attributeFilter: ['style'] });
  });
  const stops = (page: Page) => page.evaluate(() => (window as unknown as { stops: number[] }).stops);

  test('a card glides to where somebody put it, and the view stays', async ({ page }) => {
    const say = await mockCanvasEvents(page);
    const state = await openCanvas(page, { places: [spot('menu.md', 0, 0), spot('plan.md', 500, 0)] });
    const seen = await box(page, 'Opening plan');
    // A slow computer may miss the short way there, so it gets a few chances.
    let x = 0;
    await expect(async () => {
      const from = x;
      x = x ? 0 : -900;
      state.places = [spot('menu.md', x, 300), spot('plan.md', 500, 0)];
      await record(page);
      await say('canvas', { project: 'p1' });
      await expect.poll(async () => (await stops(page)).at(-1)).toBe(x);
      const between = (await stops(page)).filter((at) => at > Math.min(from, x) + 1 && at < Math.max(from, x) - 1);
      expect(between.length).toBeGreaterThan(1);
    }).toPass({ timeout: 20_000 });
    near((await box(page, 'Opening plan')).x, seen.x);
    near((await box(page, 'Opening plan')).y, seen.y);
    // With reduced motion it is there at once.
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await record(page);
    state.places = [spot('menu.md', 333, 300), spot('plan.md', 500, 0)];
    await say('canvas', { project: 'p1' });
    await expect.poll(async () => (await stops(page)).at(-1)).toBe(333);
    expect(await stops(page)).toEqual([333]);
  });

  test('when somebody moves everything out of sight, the canvas shows the cards again', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const say = await mockCanvasEvents(page);
    const state = await openCanvas(page, { places: plan.map(({ file }, i) => spot(file, i * 300, 0)) });
    const inSight = () => card(page, 'Opening plan').evaluate((node) => {
      const a = node.getBoundingClientRect(), b = node.closest('.canvas-frame')!.getBoundingClientRect();
      return a.left < b.right && a.right > b.left && a.top < b.bottom && a.bottom > b.top;
    });
    // Once for a canvas nobody touched, and once for one this person moved.
    for (const y of [20_000, -20_000]) {
      expect(await inSight()).toBe(true);
      state.places = [...plan.map(({ file }, i) => spot(file, i * 300, y)), ...state.places.filter(({ item }) => !item.startsWith('page:'))];
      await say('canvas', { project: 'p1' });
      await expect.poll(() => where(page, 'Opening plan')).toEqual({ x: 0, y });
      await expect.poll(inSight).toBe(true);
      await tool(page, 'Zoom in').click();
    }
  });

  test('news that changes nothing draws no card again, also while one is carried', async ({ page }) => {
    const say = await mockCanvasEvents(page);
    const state = await openCanvas(page, { places: [spot('menu.md', 0, 0), spot('plan.md', 500, 0)] });
    await take(page, 'Menu', 40, 40);
    const again = await drawnAgain(page);
    const { reads } = state;
    await say('canvas', { project: 'p1' });
    await expect.poll(() => state.reads).toBe(reads + 1);
    // The app also reads its other lists every five seconds.
    await page.waitForTimeout(6000);
    expect(await again()).toEqual([]);
    // A place that changed still arrives.
    state.places = [spot('menu.md', 0, 0), spot('plan.md', 520, 0)];
    await say('canvas', { project: 'p1' });
    await expect.poll(() => where(page, 'Opening plan')).toEqual({ x: 520, y: 0 });
    await page.keyboard.press('Escape');
    await page.mouse.up();
  });

  test('Undo of a move after somebody tidied up brings the whole picture back', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const say = await mockCanvasEvents(page);
    const state = await openCanvas(page);
    const first = await everywhere(page);
    await carry(page, 'Menu', 60, 300);
    await expect(page.locator('[data-announcer="polite"]')).toHaveText('Moved.');
    // The automatic picture may be another one by then.
    state.places = [];
    await say('canvas', { project: 'p1' });
    await expect(tool(page, 'Tidy up')).toHaveCount(0);
    await page.keyboard.press('z');
    await expect.poll(() => state.sent.length).toBe(2);
    expect(state.sent[1].moved).toHaveLength(1);
    expect(state.sent[1].moved.length + state.sent[1].rest.length).toBe(Object.keys(first).length);
    await expect(tool(page, 'Tidy up')).toBeVisible();
    const rounded = (all: Awaited<ReturnType<typeof everywhere>>) => JSON.stringify(all).replace(/-?\d+\.\d+/g, (n) => String(Math.round(+n)));
    expect(rounded(await everywhere(page))).toBe(rounded(first));
  });

  test('when everything went out of sight during a drag, Escape shows the cards again', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const say = await mockCanvasEvents(page);
    const state = await openCanvas(page, { places: plan.map(({ file }, i) => spot(file, i * 300, 0)) });
    await take(page, 'Menu', 40, 40);
    const held = await where(page, 'Menu');
    const seen = await box(page, 'Menu');
    state.places = plan.map(({ file }, i) => spot(file, i * 300, 20_000));
    await say('canvas', { project: 'p1' });
    await expect.poll(async () => (await where(page, 'Opening plan')).y).toBe(20_000);
    expect(await where(page, 'Menu')).toEqual(held);
    expect(await box(page, 'Menu')).toEqual(seen);
    await page.keyboard.press('Escape');
    await page.mouse.up();
    await expect(card(page, 'Menu').getByRole('link')).toBeInViewport();
  });

  test('the places are read again for this canvas and after a new connection only', async ({ page }) => {
    const say = await mockCanvasEvents(page);
    const state = await openCanvas(page);
    const { reads } = state;
    for (const data of [{ project: 'p2' }, { folder: 'bakery' }, { folder: 'p1' }]) await say('canvas', data);
    await say('threads', { ids: [] });
    await say('canvas', { project: 'p2' });
    await page.waitForTimeout(300);
    expect(state.reads).toBe(reads);
    await say('canvas', { project: 'p1' });
    await expect.poll(() => state.reads).toBe(reads + 1);
    state.places = [spot('menu.md', 640, 480)];
    await say('ready', {});
    await expect.poll(() => state.reads).toBe(reads + 2);
    await expect.poll(() => where(page, 'Menu')).toEqual({ x: 640, y: 480 });
  });

  test('nobody pulls a card out of a hand, and an old answer does not undo a move', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const say = await mockCanvasEvents(page);
    const state = await openCanvas(page, { places: [spot('menu.md', 0, 0), spot('plan.md', 500, 0), spot('staff.md', 0, 400)] });
    await take(page, 'Menu', 100, 40);
    const held = await where(page, 'Menu');
    // Somebody moves the same card and another one.
    state.places = [spot('menu.md', -700, -700), spot('plan.md', 500, 0), spot('staff.md', 40, 440)];
    await say('canvas', { project: 'p1' });
    await expect.poll(() => where(page, 'Who works when')).toEqual({ x: 40, y: 440 });
    expect(await where(page, 'Menu')).toEqual(held);
    // Let go, but not saved yet: still where this person put it, whatever is read.
    const save = gate();
    state.hold = save.shut;
    await page.mouse.up();
    await expect.poll(() => state.sent.length).toBe(1);
    const mine = await where(page, 'Menu');
    near(mine.x, held.x);
    state.places = [spot('menu.md', -700, -700), spot('plan.md', 500, 0), spot('staff.md', 80, 480)];
    await say('canvas', { project: 'p1' });
    await expect.poll(() => where(page, 'Who works when')).toEqual({ x: 80, y: 480 });
    expect(await where(page, 'Menu')).toEqual(mine);
    // An answer that was written before the save arrives after it.
    const answer = gate();
    state.wait = answer.shut;
    state.places = [spot('menu.md', -700, -700), spot('plan.md', 500, 0), spot('staff.md', 120, 520)];
    const { reads } = state;
    await say('canvas', { project: 'p1' });
    await expect.poll(() => state.reads).toBe(reads + 1);
    save.open();
    await expect(page.locator('[data-announcer="polite"]')).toHaveText('Moved.');
    state.wait = undefined;
    answer.open();
    await expect.poll(() => where(page, 'Who works when')).toEqual({ x: 120, y: 520 });
    expect(await where(page, 'Menu')).toEqual(mine);
    // A later move of somebody else counts again.
    state.places = state.places.map((one) => one.item === 'page:menu.md' ? { ...one, x: -50, y: -60 } : one);
    await say('canvas', { project: 'p1' });
    await expect.poll(() => where(page, 'Menu')).toEqual({ x: -50, y: -60 });
  });
});

const item = (id: string, ...links: string[]): CanvasItem => ({ id, w: 240, h: 120, links });
const apart = (a: Place, b: Place) => a.x >= b.x + b.w || b.x >= a.x + a.w || a.y >= b.y + b.h || b.y >= a.y + a.h;
const alone = (places: Map<string, Place>) => [...places].every(([id, a]) => [...places].every(([other, b]) => id === other || apart(a, b)));

test('without saved places the layout is the automatic one', async () => {
  const items = [item('plan', 'menu', 'oven'), item('menu'), item('oven'), item('names')];
  expect(placeCanvas(items, new Map(), 1.7)).toEqual(layCanvas(items, 1.7));
  expect(placeCanvas(items, new Map([['gone', { x: 1, y: 1 }]]), 1.7)).toEqual(layCanvas(items, 1.7));
});

test('a new card goes beside one it is linked with, or below them all, and moves no other', async () => {
  const saved = new Map([['plan', { x: -500, y: 40 }], ['menu', { x: 900, y: -300 }], ['oven', { x: 100, y: 600 }]]);
  // One links to the menu, one is linked from the plan, one leads to a new one, and two to nothing.
  const items = [item('plan', 'rota'), item('menu'), item('oven'), item('bread', 'menu'), item('rota'), item('shift', 'rota'), item('names'), item('colours')];
  const { places, bounds } = placeCanvas(items, saved, 1.7);
  for (const [id, at] of saved) expect(places.get(id)).toMatchObject(at);
  expect(alone(places)).toBe(true);
  const beside = (a: string, b: string) => {
    const one = places.get(a)!, other = places.get(b)!;
    expect(Math.max(one.x - other.x - other.w, other.x - one.x - one.w)).toBe(96);
    expect(Math.abs(one.y - other.y)).toBeLessThan(480);
  };
  beside('bread', 'menu');
  beside('rota', 'plan');
  beside('shift', 'rota');
  const lowest = Math.max(...[...places].filter(([id]) => !['names', 'colours'].includes(id)).map(([, { y, h }]) => y + h));
  for (const id of ['names', 'colours']) expect(places.get(id)!.y).toBeGreaterThan(lowest);
  expect(bounds).toMatchObject({ x: Math.min(...[...places.values()].map(({ x }) => x)), y: -300 });
  // The order in which the notes come does not matter.
  const turned = placeCanvas([...items].reverse(), saved, 1.7).places;
  for (const [id, place] of places) expect(turned.get(id)).toEqual(place);
});

test('new cards find room among many, and one without room near goes below', async () => {
  // A wall of cards around the plan, and forty new ones that all link to it.
  const wall = Array.from({ length: 15 }, (_, i) => Array.from({ length: 9 }, (_, j) => [`w${i}-${j}`, { x: (j - 4) * 272, y: (i - 7) * 152 }] as const)).flat();
  const saved = new Map([...wall.filter(([id]) => id !== 'w7-4'), ['plan', { x: 0, y: 0 }] as const]);
  const items = [item('plan'), ...[...saved.keys()].filter((id) => id !== 'plan').map((id) => item(id)), ...Array.from({ length: 40 }, (_, i) => item(`new${i}`, 'plan'))];
  const { places } = placeCanvas(items, saved, 1.7);
  expect(alone(places)).toBe(true);
  expect(places.get('new0')!.y).toBeGreaterThan(7 * 152 + 120);
  // The second of a row does not land on a card that went beside the first.
  const row = placeCanvas([item('plan'), item('a'), item('b', 'a'), item('c')], new Map([['plan', { x: 0, y: 0 }]]), 1.7).places;
  expect(alone(row)).toBe(true);
});

test('between placed cards a line is faint only where it runs behind another', async () => {
  const items = [item('plan', 'menu', 'oven'), item('menu'), item('oven'), item('names')];
  const faint = (names: { x: number; y: number }) => placeCanvas(items, new Map([['plan', { x: 0, y: 0 }], ['menu', { x: 800, y: 0 }], ['oven', { x: 0, y: 500 }], ['names', names]]), 1.7)
    .wires.map(({ to, over, lane }) => [to, !!over, lane]);
  expect(faint({ x: 400, y: 20 })).toEqual([['menu', true, undefined], ['oven', false, undefined]]);
  expect(faint({ x: 20, y: 250 })).toEqual([['menu', false, undefined], ['oven', true, undefined]]);
  expect(faint({ x: 400, y: 300 })).toEqual([['menu', false, undefined], ['oven', false, undefined]]);
});

test('the canvas fits the window, so the page itself does not scroll', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openCanvas(page);
  await expect(page.locator('.page-frame.has-canvas')).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollHeight - innerHeight)).toBeLessThanOrEqual(0);
});
