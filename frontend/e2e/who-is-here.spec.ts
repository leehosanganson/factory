import { expect, test } from './fixture.js';
import type { Locator, Page } from '@playwright/test';
import { openEditor, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { placePageCursor } from './page-editor.js';
import { mockInvites } from './settings-mocks.js';
import { card, mockTickets, signIn, todoRow, type Row } from './tickets-mock.js';

// Who is on a notebook page and where, faces people can read, names that follow a change, and who can invite.
const wide = { width: 1280, height: 800 };
const phone = { width: 390, height: 844 };
const ana = { id: 'u-ana', name: 'Ana Silva', kind: 'person' as const };
const ben = { id: 'u-ben', name: 'Ben Okafor', kind: 'person' as const };
const agent = { id: 'research', name: 'Research agent', kind: 'agent' as const };
const body = 'Intro words.\n\n## Rooms\n\n' + 'Paint a wall.\n\n'.repeat(40) + '## Budget\n\nTiles cost 40 a box.\n';

const faces = (page: Page) => page.getByRole('button', { name: /^Who is here: / });
const list = (page: Page) => page.getByRole('list', { name: 'Who is here' });
const words = (page: Page) => list(page).getByRole('listitem').evaluateAll((rows) => rows.map((row) => [...row.querySelectorAll('.live-roster-name, .live-roster-place')].map((part) => part.textContent).join(' ')));

// cursorTo puts a tab's cursor in the page and passes it on to the others, as the server does.
async function cursorTo(mock: LiveMock, editor: Locator, client: string, words: string) {
  const at = mock.text.indexOf(words);
  const sent = editor.page().waitForRequest((request) => request.url().endsWith('/presence') && request.postDataJSON().cursor?.head === at);
  await placePageCursor(editor, body.indexOf(words));
  await sent;
  mock.move(client, { anchor: at, head: at });
}

for (const [screen, viewport] of [['desktop', wide], ['phone', phone]] as const) test.describe(`on a ${screen}`, () => {
  test.use({ viewport, hasTouch: screen === 'phone' });

  test('two people on one page each see the other, where they are, and an agent at work', async ({ page }) => {
    const mock = new LiveMock(title + body);
    const mine = (await openEditor(page, body, mock)).editor;
    mock.join('client-1', ana);
    await expect(faces(page)).toHaveCount(0);
    const other = await page.context().newPage();
    const theirs = (await openEditor(other, body, mock, ben)).editor;
    mock.join('client-2', ben);

    // Someone who has not put a cursor in the page has a name and no place.
    await expect(faces(page)).toHaveAccessibleName('Who is here: Ben Okafor');
    await expect(faces(other)).toHaveAccessibleName('Who is here: Ana Silva');
    await faces(page).click();
    await expect.poll(() => words(page)).toEqual(['Ben Okafor']);
    await expect(list(page).getByRole('button')).toHaveCount(0);
    await expect(faces(page)).toHaveAttribute('aria-expanded', 'true');

    // The open list follows the other person's cursor, and an agent that starts work.
    await cursorTo(mock, theirs, 'client-2', 'Tiles cost');
    await expect.poll(() => words(page)).toEqual(['Ben Okafor in Budget']);
    mock.delegate('working', 'Reading the page');
    await expect.poll(async () => (await words(page)).length).toBe(2);
    await expect(list(page).getByRole('img', { name: 'Reading the page' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(list(page)).toHaveCount(0);
    await expect(faces(page)).toBeFocused();

    // Ana moves, and Ben sees it. Picking her goes to her words.
    await cursorTo(mock, mine, 'client-1', 'Paint a wall.');
    await faces(other).click();
    await expect.poll(async () => (await words(other))[0]).toBe('Ana Silva in Rooms');
    await list(other).getByRole('button', { name: /^Ana Silva/ }).click();
    await expect(list(other)).toHaveCount(0);
    await expect(theirs.getByText('Paint a wall.').first()).toBeInViewport();
    await expect(theirs.getByText('Tiles cost')).not.toBeInViewport();

    // A new name arrives without a reload, and someone who leaves is gone.
    await faces(other).click();
    mock.join('client-1', { ...ana, name: 'Ana Costa' }, { anchor: mock.text.indexOf('Tiles'), head: mock.text.indexOf('Tiles') });
    await expect.poll(async () => (await words(other))[0]).toBe('Ana Costa in Budget');
    mock.leave('client-1');
    await expect.poll(async () => (await words(other)).length).toBe(1);
    await expect(faces(other)).toHaveAccessibleName(/^Who is here: (?!Ana)/);
    await other.close();
  });

  test('this person\'s own other tab is not someone else on the page', async ({ page }) => {
    const mock = new LiveMock(title + body);
    const at = mock.text.indexOf('words.');
    await openEditor(page, body, mock, ana);
    mock.join('client-old', ana, { anchor: at, head: at });
    // The other tab's cursor shows that its arrival was drawn, and still nobody is named.
    await expect(page.locator('.live-caret')).toHaveCount(1);
    await expect(faces(page)).toHaveCount(0);
    mock.join('client-ben', ben);
    await expect(faces(page)).toHaveAccessibleName('Who is here: Ben Okafor');
    await faces(page).click();
    await expect.poll(() => words(page)).toEqual(['Ben Okafor']);
  });

  test('the list opens from the faces, closes from them too, and its rows are easy to press', async ({ page }) => {
    const mock = new LiveMock(title + body);
    const at = (text: string) => ({ anchor: mock.text.indexOf(text), head: mock.text.indexOf(text) });
    mock.join('c-ben', ben, at('Paint'));
    mock.join('c-mw', { id: 'u-mw', name: 'Mary Wong', kind: 'person' }, at('Tiles'));
    mock.join('c-agent', agent, at('Tiles'));
    await openEditor(page, body, mock);
    await faces(page).click();
    await expect(list(page).getByRole('button')).toHaveCount(3);
    if (screen === 'phone') {
      // One sheet from the bottom edge, with rows a thumb can hit.
      const sheet = page.getByRole('dialog', { name: 'Who is here' });
      await expect(sheet).toBeVisible();
      await expect.poll(async () => { const box = (await sheet.boundingBox())!; return Math.round(box.y + box.height); }).toBe(phone.height);
      for (const row of await list(page).getByRole('button').all()) expect((await row.boundingBox())!.height).toBeGreaterThanOrEqual(44);
      await page.touchscreen.tap(195, 200);
    } else {
      await faces(page).click();
    }
    await expect(list(page)).toHaveCount(0);

    // By keyboard: Enter opens it on the first row, the arrows move, and Enter goes there.
    await faces(page).focus();
    await page.keyboard.press('Enter');
    await expect(list(page).getByRole('button', { name: /^Ben Okafor/ })).toBeFocused();
    await page.keyboard.press('ArrowDown');
    await expect(list(page).getByRole('button', { name: /^Mary Wong/ })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(list(page)).toHaveCount(0);
    await expect(page.getByLabel('Page text').getByText('Tiles cost')).toBeInViewport();
    await expect(page.locator('.cm-line').filter({ hasText: 'Tiles' }).locator('.writing-agent [data-kind="agent"]')).toHaveAccessibleName(agent.name);
  });

  test('a face can be read, and an agent has its working face', async ({ page }) => {
    const readable = async (all: Locator) => {
      await expect(all.first()).toBeVisible();
      const found = await all.evaluateAll((nodes) => nodes.filter((node) => (node as HTMLElement).offsetWidth).map((node) => {
        const range = document.createRange();
        range.selectNodeContents(node);
        return { text: node.textContent, size: parseFloat(getComputedStyle(node).fontSize), room: node.getBoundingClientRect().width - range.getBoundingClientRect().width };
      }));
      for (const face of found) {
        expect(face.size, `size of ${face.text}`).toBeGreaterThanOrEqual(14);
        expect(face.room, `room around ${face.text}`).toBeGreaterThanOrEqual(4);
      }
    };
    const mock = new LiveMock(title + body);
    for (const [id, name] of [['mw', 'Mona Wm'], ['b', 'Ben'], ['c', 'Cai Lo'], ['d', 'Di']]) mock.join(`c-${id}`, { id: `u-${id}`, name, kind: 'person' });
    mock.delegate('working', 'Reading the page');
    await openEditor(page, body, mock);
    await expect(page.getByRole('list', { name: 'Agents at work' })).toBeVisible();
    await readable(page.locator('.live-face'));
    const working = page.getByRole('list', { name: 'Agents at work' }).getByRole('listitem');
    expect((await working.boundingBox())!.height).toBe(screen === 'phone' ? 44 : 30);
    const corner = (face: Locator) => face.evaluate((node) => parseFloat(getComputedStyle(node).borderTopLeftRadius) + (getComputedStyle(node).borderTopLeftRadius.endsWith('%') ? 100 : 0));
    expect(await corner(working.locator('.live-face'))).toBeGreaterThan(8);
    await expect(working.locator('.live-face')).toHaveAttribute('data-kind', 'agent');
    expect(await corner(page.locator('.live-roster .live-face').first())).toBeGreaterThan(8);
    // Faces are round, never stretched.
    for (const face of [page.locator('.live-roster .live-face').first(), working.locator('.live-face')]) {
      const box = (await face.boundingBox())!;
      expect(Math.abs(box.width - box.height)).toBeLessThanOrEqual(1);
    }
  });

  test('a card and its assignee list have faces that can be read', async ({ page }, info) => {
    await mockTickets(page, [todoRow('t1', 'Write the newsletter', { owner: 'alice', owner_name: 'Alice Ray' })]);
    await signIn(page, info);
    const size = (face: Locator) => face.evaluate((node) => parseFloat(getComputedStyle(node).fontSize));
    expect(await size(card(page, 't1').locator('.ticket-face').first())).toBeGreaterThanOrEqual(12);
    await page.locator('[data-thread-id="t1"]').first().click();
    await page.locator('#thread-assignee').click();
    for (const face of await page.getByRole('menu', { name: 'Assignee' }).locator('.ticket-face').all()) expect(await size(face)).toBeGreaterThanOrEqual(12);
  });

  test('a new name reaches a board that is already open', async ({ page }, info) => {
    const row = todoRow('t1', 'Write the newsletter', { owner: 'bob', owner_name: 'Admin' });
    await mockTickets(page, [row]);
    let name = 'Admin';
    await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people: [{ id: 'alice', name: 'Alice Ray' }, { id: 'bob', name }] } }));
    await signIn(page, info);
    await page.locator('[data-thread-id="t1"]').first().click();
    const assignee = page.locator('#thread-assignee');
    await expect(assignee).toContainText('Admin');
    await assignee.click();
    await expect(page.getByRole('menuitemradio', { name: 'Admin' })).toBeVisible();
    name = row.owner_name = 'Bob Lee';
    // The window is used again, as after a look at another one.
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    await expect(page.getByRole('menuitemradio', { name: 'Bob Lee' })).toBeVisible();
    await expect(page.getByRole('menuitemradio', { name: 'Admin' })).toHaveCount(0);
  });

  for (const on of [true, false]) test(`a member ${on ? 'finds Invite on Users' : 'reads who can invite where the team is listed'}`, async ({ page }) => {
    const row = todoRow('t1', 'Write the newsletter');
    await mockTickets(page, [row]);
    await mockInvites(page, 'submitter', { on });
    if (screen === 'phone') await page.getByRole('navigation', { name: 'Quick navigation' }).getByRole('button', { name: 'More', exact: true }).click();
    await page.getByRole('button', { name: 'Your account' }).click();
    await expect(page.getByRole('link', { name: 'Your account' }).or(page.getByRole('button', { name: 'Sign out' })).first()).toBeVisible();
    await page.getByRole('link', { name: 'Users', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'People', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Invite', exact: true })).toHaveCount(on ? 1 : 0);
    await page.evaluate(() => { location.hash = '#request/t1'; });
    await page.reload();
    await page.locator('#thread-assignee').click();
    const people = page.getByRole('menu', { name: 'Assignee' }).getByRole('group', { name: 'People' });
    await expect(people).toBeVisible();
    await expect(people.getByText('Only the admin can invite')).toHaveCount(on ? 0 : 1);
    if (!on) await expect(people).toHaveAttribute('aria-description', 'Only the admin can invite');
  });
});

test('a name saved in one tab shows in another, and never replaces one being typed', async ({ page }) => {
  const account = { accountName: 'Admin' };
  await mockInvites(page, 'operator', account);
  await page.getByRole('button', { name: 'Your account' }).click();
  await page.getByRole('link', { name: 'Account settings' }).click();
  const field = page.getByLabel('Your name', { exact: true });
  const used = () => page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(field).toHaveValue('Admin');
  account.accountName = 'Priya Nair';
  await used();
  await expect(field).toHaveValue('Priya Nair');
  await field.fill('Priya N');
  account.accountName = 'Priya Rao';
  const read = page.waitForResponse('**/ui/session');
  await used();
  await read;
  await page.waitForTimeout(300);
  await expect(field).toHaveValue('Priya N');
});

test('names are read again every 30 seconds, but not in a hidden window or after sign-out, and a failed read keeps them', async ({ page }, info) => {
  await mockTickets(page, [todoRow('t1', 'Write the newsletter')]);
  let reads = 0;
  let answer: 'names' | 'refused' | 'lost' = 'names';
  await page.route('**/ui/api/v1/people', (route) => {
    reads += 1;
    if (answer === 'lost') return route.abort();
    return answer === 'refused' ? route.fulfill({ status: 503, json: {} }) : route.fulfill({ json: { people: [{ id: 'alice', name: 'Alice Ray' }] } });
  });
  await page.clock.install();
  await signIn(page, info);
  await page.locator('[data-thread-id="t1"]').first().click();
  await page.locator('#thread-assignee').click();
  const alice = page.getByRole('menuitemradio', { name: 'Alice Ray' });
  await expect(alice).toBeVisible();
  const later = async (more: number) => {
    const before = reads;
    await page.clock.runFor(31_000);
    if (!more) await page.waitForTimeout(300); // A read that should not happen gets the time to show up.
    await expect.poll(() => reads - before).toBe(more);
  };
  await later(1);
  for (answer of ['refused', 'lost'] as const) {
    await later(1);
    await expect(alice).toBeVisible();
  }
  answer = 'names';
  const hide = (hidden: boolean) => page.evaluate((value) => { Object.defineProperty(document, 'hidden', { configurable: true, value }); }, hidden);
  await hide(true);
  await later(0);
  await hide(false);
  await later(1);
  await page.keyboard.press('Escape');
  await expect(alice).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(page.locator('.request-peek')).toBeHidden();
  await page.getByRole('button', { name: 'Your account' }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByLabel('Access token')).toBeVisible();
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await later(0);
});

test('someone without an account here reads nothing about who can invite', async ({ page }, info) => {
  await mockTickets(page, [todoRow('t1', 'Write the newsletter')]);
  // An access token has no account, so the server does not say whether it may invite.
  await signIn(page, info);
  await page.locator('[data-thread-id="t1"]').first().click();
  await page.locator('#thread-assignee').click();
  await expect(page.getByRole('menu', { name: 'Assignee' }).getByRole('group', { name: 'People' })).toBeVisible();
  await expect(page.getByText('Only the admin can invite')).toHaveCount(0);
});

test('the admin reads nothing about who can invite', async ({ page }) => {
  await mockTickets(page, [todoRow('t1', 'Write the newsletter')]);
  await mockInvites(page, 'operator');
  await page.locator('[data-thread-id="t1"]').first().click();
  await page.locator('#thread-assignee').click();
  await expect(page.getByRole('menu', { name: 'Assignee' })).toBeVisible();
  await expect(page.getByText('Only the admin can invite')).toHaveCount(0);
});

for (const width of [1280, 1440]) test(`a card never goes past its lane on a laptop ${width} wide`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 800 });
  const long = 'Internationalisierungsanforderungen-für-Gemeinschaftsküchen and a title that goes on for longer than one line of the card';
  const row = (id: string, status: string, fields: Partial<Row> = {}) => todoRow(id, long, { status, agent: 'Codex', assigned_agent: 'codex', owner: 'alice', owner_name: 'Alice Ray', labels: ['a-label-that-is-long', 'writing'], ...fields });
  await mockTickets(page, [row('t1', 'todo'), row('n1', 'needs_answer'), row('w1', 'in_progress'), row('w2', 'in_progress'), row('r1', 'done')]);
  await signIn(page, info);
  await expect(page.locator('[data-thread-id="w1"]').first()).toBeVisible();
  // The lanes scroll sideways, so a lane may start past the window; its cards stay inside it, and the page itself never scrolls.
  const whole = async () => {
    const lanes = await page.locator('.ticket-lanes > .ticket-lane').evaluateAll((nodes) => nodes.filter((node) => node.querySelector('[data-thread-id]')).map((node) => {
      const lane = node.getBoundingClientRect();
      const cards = [...node.querySelectorAll('.ticket')].map((one) => one.getBoundingClientRect());
      return { width: lane.width, left: Math.min(...cards.map((one) => one.left)) - lane.left, right: lane.right - Math.max(...cards.map((one) => one.right)) };
    }));
    expect(lanes.length).toBeGreaterThanOrEqual(3);
    for (const lane of lanes) {
      expect(lane.width).toBeGreaterThanOrEqual(264);
      expect(lane.left).toBeGreaterThanOrEqual(0);
      expect(lane.right).toBeGreaterThanOrEqual(0);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
  };
  await whole();
  await page.locator('[data-thread-id="t1"]').first().click();
  await expect(page.locator('.thread-result h2').first()).toBeVisible();
  await page.waitForTimeout(400);
  await whole();
});
