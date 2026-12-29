import { expect, test, type Page, type Route } from './fixture.js';
import { openReview, requestID, review } from './review-mock.js';
import { mockEvents } from './tickets-mock.js';
import { awkwardReview, expectNothingBroken } from './awkward-samples.js';

const at = '2026-12-21T11:00:00Z';
const agent = { kind: 'agent', id: 'connected-1', name: 'Claude Code' };
const line = (text: string, id = 'first', checked = false) => ({ id, text, revision: 1, checked, ...(checked && { checked_by: agent, checked_at: at }) });
const todo = { thread: { status: 'todo', task: 'Say hello\nWelcome new readers.' }, jobs: [] };
const list = (page: Page) => review(page).getByRole('region', { name: 'Success criteria' });
const editor = (page: Page) => list(page).getByRole('textbox', { name: 'Criterion' });
const path = `**/ui/api/v1/threads/${requestID}/criteria`;
const detail = `**/ui/api/v1/threads/${requestID}`;
const left = (page: Page) => review(page).locator('.criteria-open');
const add = (page: Page) => review(page).getByRole('button', { name: 'Add success criteria' });

async function paste(page: Page, text: string) {
  await editor(page).evaluate((field, text) => {
    const clipboardData = new DataTransfer();
    clipboardData.setData('text/plain', text);
    field.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData }));
  }, text);
}

test('keyboard: add, paste, move, edit, remove and undo', async ({ page }) => {
  const mock = await openReview(page, todo);
  await expect(list(page)).toHaveCount(0);
  let seq = 0;
  let undone: Record<string, string> = {};
  await page.route(path, route => {
    expect(route.request().method()).toBe('POST');
    undone = route.request().postDataJSON();
    const { text } = undone;
    const added = line(text, String(++seq));
    mock.criteria = [...mock.criteria ?? [], added];
    return route.fulfill({ status: 201, json: added });
  });
  await add(page).press('Enter');
  await expect(editor(page)).toBeFocused();
  await editor(page).press('Backspace');
  await expect(add(page)).toBeFocused();
  await add(page).press('Enter');
  await editor(page).fill('Hello');
  await editor(page).press('Enter');
  await expect(list(page).getByText('0 of 1')).toBeVisible();
  await paste(page, '你好\nمرحبا');
  await expect(list(page).getByText('0 of 3')).toBeVisible();
  await editor(page).press('Escape');
  await expect(editor(page)).toHaveCount(0);
  const hello = list(page).getByRole('button', { name: 'Edit Hello', exact: true });
  // The line moves at once, and an edit asked for before the server answered still opens.
  await page.route(path + '/1/position', async route => {
    expect(route.request().method()).toBe('PUT');
    expect(route.request().postDataJSON()).toEqual({ below: '2' });
    await new Promise(done => setTimeout(done, 300));
    const moved = { ...line('Hello', '1'), revision: 2 };
    mock.criteria = [mock.criteria![1], moved, mock.criteria![2]];
    return route.fulfill({ json: moved });
  });
  await hello.press('Alt+ArrowDown');
  await expect(list(page).getByRole('checkbox').first()).toHaveAccessibleName('你好');
  await expect(hello).toBeFocused();
  await hello.press('Enter');
  await editor(page).fill('Good morning');
  await page.route(path + '/1', route => {
    if (route.request().method() === 'DELETE') {
      expect(route.request().postData()).toBeNull();
      mock.criteria!.splice(1, 1);
      return route.fulfill({ status: 204 });
    }
    expect(route.request().headers()['if-match']).toBe('"2"');
    expect(route.request().postDataJSON()).toEqual({ text: 'Good morning' });
    mock.criteria![1] = { ...line('Good morning', '1'), revision: 3 };
    return route.fulfill({ json: mock.criteria![1] });
  });
  await editor(page).press('Enter');
  await expect(editor(page)).toHaveCount(0);
  await list(page).getByRole('button', { name: 'Remove Good morning' }).press('Enter');
  await expect(left(page)).toHaveText('Success criteria 0 of 2');
  await review(page).getByRole('button', { name: 'Undo' }).press('Enter');
  await expect(list(page).getByRole('checkbox', { name: 'Good morning' })).toBeVisible();
  expect(undone).toEqual({ text: 'Good morning', above: '3' });
});

test('two people edit, then the line disappears without taking the draft or focus', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { ...todo, criteria: [line('Hello')] });
  await list(page).getByRole('button', { name: 'Edit Hello', exact: true }).click();
  await editor(page).fill('My words');
  const current = { ...line('Other words'), revision: 2 };
  await page.route(path + '/first', route => {
    expect(route.request().headers()['if-match']).toBe('"1"');
    mock.criteria = [current];
    return route.fulfill({ status: 409, json: { current, error: { code: 'revision_conflict', message: 'This criterion changed. Read it again.' } } });
  });
  await editor(page).press('Enter');
  await expect(review(page).getByText(/Changed elsewhere: Other words/)).toBeVisible();
  await expect(editor(page)).toHaveValue('My words');
  mock.criteria = [];
  await events.send([requestID]);
  await expect(review(page).getByText(/Removed elsewhere/)).toBeVisible();
  await expect(editor(page)).toBeFocused();
  await expect(editor(page)).toHaveValue('My words');
});

test('offline retry, failed refresh and an older read cannot undo a check', async ({ page }) => {
  const events = await mockEvents(page);
  await openReview(page, { ...todo, criteria: [line('Hello')] });
  const box = list(page).getByRole('checkbox');
  await page.route(path + '/first', route => route.abort(), { times: 1 });
  await box.click();
  await expect(review(page).getByText(/Could not save/)).toBeVisible();
  let release!: () => void;
  const wait = new Promise<void>(done => { release = done; });
  let started = false;
  await page.route(detail, async route => {
    if (started) return route.abort();
    started = true;
    await wait;
    return route.fulfill({ json: { ...todo, thread: { ...todo.thread, id: requestID, project: 'site' } } });
  });
  await events.send([requestID]);
  await expect.poll(() => started).toBe(true);
  await page.route(path + '/first', route => {
    expect(route.request().postDataJSON()).toEqual({ checked: true });
    return route.fulfill({ json: { ...line('Hello', 'first', true), revision: 2 } });
  });
  await box.click();
  await expect(box).toBeChecked();
  const late = page.waitForResponse(detail);
  release();
  await late;
  await expect(list(page).getByText('1 of 1')).toBeVisible();
  await expect(left(page)).toHaveCount(0);
  await expect(list(page).getByRole('img', { name: /Checked by Claude Code, .+/ }).locator('.agent-face')).toBeVisible();
});

test('two quick checks both count, also twice on one line', async ({ page }) => {
  const mock = await openReview(page, { ...todo, criteria: [line('Hello'), line('Bye', 'second')] });
  const sent: string[] = [];
  let release!: () => void;
  const wait = new Promise<void>(done => { release = done; });
  await page.route(path + '/*', async route => {
    const id = route.request().url().split('/').at(-1)!;
    const { checked } = route.request().postDataJSON();
    const at = mock.criteria!.findIndex(row => row.id === id);
    const old = mock.criteria![at];
    sent.push(`${id} ${checked}`);
    if (sent.length === 1) await wait;
    if (route.request().headers()['if-match'] !== `"${old.revision}"`) return route.fulfill({ status: 409, json: { current: old, error: { code: 'revision_conflict', message: 'Changed.' } } });
    const next = { ...line(String(old.text), id, checked), revision: Number(old.revision) + 1 };
    mock.criteria = mock.criteria!.map(row => row.id === id ? next : row);
    return route.fulfill({ json: next });
  });
  const [first, second] = [list(page).getByRole('checkbox', { name: 'Hello' }), list(page).getByRole('checkbox', { name: 'Bye' })];
  await first.click();
  await second.click();
  await first.click();
  await expect(second).toBeChecked();
  await expect(first).not.toBeChecked();
  expect(sent).toEqual(['first true']);
  release();
  await expect.poll(() => sent).toEqual(['first true', 'second true', 'first false']);
  await expect(list(page).getByText('1 of 2')).toBeVisible();
  await expect(first).not.toBeChecked();
  await expect(second).toBeChecked();
  await expect(review(page).locator('.discussion-error')).toHaveCount(0);
});

test('a check that meets a newer line shows that line, and signing out clears unsaved words', async ({ page }) => {
  const mock = await openReview(page, { ...todo, criteria: [line('Hello')] });
  await page.route(path + '/first', route => {
    const current = { ...line('Other words'), revision: 2 };
    mock.criteria = [current];
    return route.fulfill({ status: 409, json: { current, error: { code: 'revision_conflict', message: 'Changed.' } } });
  });
  await list(page).getByRole('checkbox').click();
  await expect(review(page).getByText(/Changed elsewhere: Other words/)).toBeVisible();
  await expect(list(page).getByRole('checkbox', { name: 'Other words' })).not.toBeChecked();
  await list(page).getByRole('button', { name: 'Add criterion' }).click();
  await editor(page).fill('Private words');
  const kept = () => page.evaluate(() => JSON.stringify(sessionStorage));
  await expect.poll(kept).toContain('Private words');
  await page.evaluate(() => { location.hash = '#board'; });
  await page.getByRole('button', { name: 'Your account' }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect.poll(kept).not.toContain('Private words');
});

test('trying again after a lost answer does not add the line twice', async ({ page }) => {
  const mock = await openReview(page, { ...todo, criteria: [line('Hello')] });
  let posts = 0;
  await page.route(path, route => {
    posts += 1;
    mock.criteria = [...mock.criteria!, line('Bye', 'second')];
    return route.abort();
  });
  await list(page).getByRole('button', { name: 'Add criterion' }).click();
  await editor(page).fill('Bye');
  await editor(page).press('Enter');
  await expect(review(page).getByText(/Could not save/)).toBeVisible();
  await expect(list(page).getByRole('checkbox', { name: 'Bye' })).toBeVisible();
  await expect(editor(page)).toHaveValue('Bye');
  await expect(editor(page)).toBeEditable();
  const detail = path.replace('/criteria', '');
  const offline = (route: Route) => route.abort();
  await page.route(detail, offline);
  const read = page.waitForEvent('requestfailed', request => request.url().endsWith(detail.replace('**', '')));
  await editor(page).press('Enter');
  await read;
  await expect(editor(page)).toBeEditable();
  await expect(editor(page)).toHaveValue('Bye');
  expect(posts).toBe(1);
  await page.unroute(detail, offline);
  await editor(page).press('Enter');
  await expect(editor(page)).toHaveValue('');
  expect(posts).toBe(1);
  await expect(list(page).getByRole('checkbox')).toHaveCount(2);
});

test('words not saved yet are still there after leaving the ticket', async ({ page }) => {
  await openReview(page, { ...todo, criteria: [line('Hello')] });
  await list(page).getByRole('button', { name: 'Edit Hello', exact: true }).click();
  await editor(page).fill('My words');
  const reopen = async () => {
    const hash = await page.evaluate(() => location.hash);
    await page.evaluate(() => { location.hash = '#board'; });
    await expect(list(page)).toHaveCount(0);
    await page.evaluate(value => { location.hash = value; }, hash);
  };
  await reopen();
  await expect(editor(page)).toHaveValue('My words');
  await expect(editor(page)).not.toBeFocused();
  await editor(page).click();
  await editor(page).press('Escape');
  await expect(editor(page)).toHaveCount(0);
  await reopen();
  await expect(list(page).getByRole('checkbox', { name: 'Hello' })).toBeVisible();
  await expect(editor(page)).toHaveCount(0);
});

test('a saved draft shows its criteria and lets you change them', async ({ page }) => {
  await openReview(page, todo);
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'New ticket', exact: true }).first().click();
  const form = page.getByRole('dialog', { name: 'New ticket' });
  await form.getByLabel('Ticket title').fill('Later');
  await form.getByRole('button', { name: 'Add success criteria' }).click();
  await form.getByLabel('Success criteria', { exact: true }).fill('One\nTwo');
  await form.getByRole('button', { name: 'Save draft' }).click();
  const tray = page.locator('.drafts-tray');
  if (!await tray.evaluate((node: HTMLDetailsElement) => node.open)) await tray.locator('summary').click();
  await expect(tray.getByText('2 success criteria')).toBeVisible();
  const saved = () => page.evaluate(() => JSON.parse(sessionStorage.getItem('factory.drafts.v1')!)[0]);
  const first = (await saved()).requestKey;
  await tray.getByRole('button', { name: 'More' }).click();
  await page.getByRole('button', { name: 'Edit', exact: true }).or(page.getByRole('menuitem', { name: 'Edit', exact: true })).click();
  const field = tray.getByLabel('Success criteria', { exact: true });
  await expect(field).toHaveValue('One\nTwo');
  await field.fill('One\nTwo\nThree');
  await tray.getByRole('button', { name: 'Save changes' }).click();
  await expect(tray.getByText('3 success criteria')).toBeVisible();
  const changed = await saved();
  expect(changed.requestKey).not.toBe(first);
  expect(changed.request.criteria).toHaveLength(3);
});

test('live changes preserve the comment draft and reading position', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 390, height: 844 });
  const events = await mockEvents(page);
  const entries = Array.from({ length: 4 }, (_, i) => ({ id: String(i), kind: 'comment', author: 'Mira', author_kind: 'person', body: 'Read this line.\n'.repeat(20), created_at: at }));
  const mock = await openReview(page, { entries });
  const field = review(page).locator('.comment-composer textarea').first();
  await field.fill('Unsent comment');
  const top = await field.evaluate(el => el.getBoundingClientRect().top);
  mock.criteria = [line('Hello')];
  await events.send([requestID]);
  await expect(list(page)).toBeVisible();
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Unsent comment');
  await expect.poll(() => field.evaluate(el => el.getBoundingClientRect().top)).toBeCloseTo(top, 0);
  const row = review(page).locator('[data-kind=comment]').nth(1);
  const before = await row.evaluate(el => { el.scrollIntoView(); return el.getBoundingClientRect().top; });
  mock.criteria = [line('Hello'), line('Bye', 'second')];
  await events.send([requestID]);
  await expect(list(page).getByRole('checkbox')).toHaveCount(2);
  await expect.poll(() => row.evaluate(el => el.getBoundingClientRect().top)).toBeCloseTo(before, 0);
});

test('readers see checks only, nothing for an empty list', async ({ page }) => {
  const events = await mockEvents(page);
  const mock = await openReview(page, { ...todo, readOnly: true, criteria: [line('Hello')] });
  await expect(list(page).getByRole('checkbox')).toBeDisabled();
  await expect(list(page).getByRole('button')).toHaveCount(0);
  mock.criteria = [];
  await events.send([requestID]);
  await expect(list(page)).toHaveCount(0);
  await expect(add(page)).toHaveCount(0);
});

test('a finished ticket permits edits, but no more than 30 lines', async ({ page }) => {
  await openReview(page, { criteria: awkwardReview().criteria, thread: { completed_at: at } });
  await expect(list(page).getByRole('checkbox')).toHaveCount(30);
  await expect(list(page).getByRole('button', { name: /Add criterion/ })).toHaveCount(0);
  await list(page).getByRole('button', { name: 'Edit ' + 'x'.repeat(500), exact: true }).click();
  await expect(editor(page)).toHaveValue('x'.repeat(500));
});

for (const touch of [false, true]) test.describe(touch ? 'touch' : 'mouse', () => {
  test.use({ hasTouch: touch });
  test('move the first line below the second', async ({ page }) => {
    const mock = await openReview(page, { ...todo, criteria: [line('Hello'), line('Bye', 'second')] });
    await page.route(path + '/first/position', route => {
      expect(route.request().postDataJSON()).toEqual({ below: 'second' });
      const moved = { ...line('Hello'), revision: 2 };
      mock.criteria = [line('Bye', 'second'), moved];
      return route.fulfill({ json: moved });
    });
    const start = list(page).getByRole('button', { name: 'Edit Hello', exact: true });
    if (touch) {
      const client = await page.context().newCDPSession(page);
      const box = (await start.boundingBox())!;
      await client.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: box.x + 20, y: box.y + 10 }] });
      const down = list(page).getByRole('button', { name: 'Move down' });
      await expect(down).toBeVisible();
      await client.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
      await down.tap();
    } else {
      const box = (await start.boundingBox())!;
      await page.mouse.move(box.x + 20, box.y + 10);
      await page.mouse.down();
      await page.mouse.move(box.x + 20, box.y + box.height * 2 + 20, { steps: 5 });
      await page.mouse.up();
    }
    await expect(list(page).getByRole('checkbox').first()).toHaveAccessibleName('Bye');
    await expect(editor(page)).toHaveCount(0);
  });
});

const shots = process.env.SHOTS;
const sizes = [[390, 844], [820, 1180], [1180, 820], [1440, 900]] as const;
for (const [width, height] of sizes) test.describe(`${width}`, () => {
  test.use({ viewport: { width, height }, hasTouch: width < 1200 });
  for (const colorScheme of ['light', 'dark'] as const) test(`one count, assets and the decision, ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    const criteria = [line('Welcome new readers by name', 'first', true), line('Show the greeting in English and Chinese', 'second'), line('Keep the existing links', 'third')];
    const assets = [{ kind: 'page', group: 'mentioned', asset_id: 'A-42', project: 'site', title: 'Release plan', file: 'plan.md', type: 'decision', removable: true, at }];
    const entries = Array.from({ length: 7 }, (_, i) => ({ id: String(i), kind: 'comment', body: 'Review the greeting on the home page.', author: 'bob', author_name: 'Bob Lee', author_kind: 'person', created_at: at }));
    await openReview(page, { criteria, assets, entries: [{ ...entries[0], id: 'start', kind: 'request', job_id: 'run-1', body: 'Say hello\nWelcome new readers to the site.' }, ...entries] });
    await expect(review(page).locator('.success-criteria + .ticket-asset-lists')).toBeVisible();
    await expect(left(page)).toHaveText('Success criteria 1 of 3');
    await expect(review(page).getByRole('button', { name: 'Approve', exact: true })).toBeEnabled();
    const jump = page.getByRole('button', { name: 'Success criteria 1 of 3' });
    await expect(jump).toHaveCount(0);
    await expectNothingBroken(page, '.thread-result');
    const sheet = page.locator('.request-peek');
    await sheet.evaluate(node => { node.scrollTop = node.scrollHeight; });
    if (width <= 820) await expect(jump).toBeInViewport();
    else await expect(jump).toHaveCount(0);
    for (const name of ['Approve', 'Send back']) {
      const button = review(page).getByRole('button', { name, exact: true });
      await expect(button).toBeInViewport();
      expect((await button.boundingBox())!.width).toBeGreaterThan(64);
    }
    if (shots) await page.screenshot({ path: `${shots}/scrolled-${width}-${colorScheme}.png` });
    // locator.click() first scrolls the sheet under this sticky bar, which can bring the list back and hide the button.
    if (width <= 820) {
      const box = (await jump.boundingBox())!;
      await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
      await expect(list(page)).toBeFocused();
    }
    await expect(list(page)).toBeInViewport();
    await expect(jump).toHaveCount(0);
    if (shots) {
      await page.setViewportSize({ width, height: 2200 });
      await sheet.evaluate(node => { node.scrollTop = 0; });
      await page.screenshot({ path: `${shots}/ticket-${width}-${colorScheme}.png` });
      await page.setViewportSize({ width, height });
    }
    await page.getByRole('button', { name: 'Close', exact: true }).first().click();
    const create = page.getByRole('button', { name: 'New ticket', exact: true }).first();
    await create.click();
    const form = page.getByRole('dialog', { name: 'New ticket' });
    await form.getByLabel('Ticket title').fill('Say hello');
    await form.getByLabel('Description').fill('Welcome new readers to the site.');
    await form.getByRole('button', { name: 'Add success criteria' }).click();
    const field = form.getByLabel('Success criteria', { exact: true });
    const words = criteria.map(row => row.text).join('\n');
    await field.fill(words);
    if (shots) await field.blur();
    if (shots) await page.screenshot({ path: `${shots}/new-${width}-${colorScheme}.png` });
    await form.getByRole('button', { name: 'Cancel' }).click();
    await create.click();
    await expect(field).toHaveValue(words);
  });
});
