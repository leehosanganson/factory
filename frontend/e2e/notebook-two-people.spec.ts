import { visitPage } from './navigation.js';
import { expect, test } from './fixture.js';
import type { Locator, Page, Route } from '@playwright/test';
import type { ChangeSetJSON } from '../src/live/contract.js';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { pageValue, placePageCursor, selectedPageText, selectPageText } from './page-editor.js';
import { LiveMock } from './live-mock.js';

// Two people type in one live page at the same time with real key presses, on a slow computer and an uneven network.
// Every letter must stay where its author typed it. The two never type at exactly the same place, so the right page is
// one exact text however their keys interleave.
const title = '# Renovation plan\n\n';
const ana = { id: 'u-ana', name: 'Ana', kind: 'person' as const };
const ben = { id: 'u-ben', name: 'Ben', kind: 'person' as const };
// Keys are typed one at a time; { press } is a named key.
type Keys = (string | { press: string })[];
// Each author starts with the caret where their mark is: ^ for Ana and ~ for Ben.
type Case = { name: string; start: string; ana: Keys; ben: Keys; expected: string; meanwhile?: (mock: LiveMock) => Promise<void> };

const cases: Case[] = [
  { name: 'in the same line, one before the other', start: 'Start ~middle end^', ana: [' one two three four five six seven.'], ben: ['I can start at nine. '], expected: 'Start I can start at nine. middle end one two three four five six seven.' },
  { name: 'in two words side by side', start: 'red^ ~blue', ana: ['dish brown and warm'], ben: ['pale sky over '], expected: 'reddish brown and warm pale sky over blue' },
  { name: 'while one deletes around the other\'s caret', start: 'keep ab^~cd end', ana: ['one two three four five'], ben: [{ press: 'Delete' }, { press: 'Delete' }, { press: 'Delete' }], expected: 'keep abone two three four fiveend' },
  { name: 'while one deletes the words before the other\'s caret', start: 'First words go~ here^', ana: [' and these letters stay'], ben: Array.from({ length: 9 }, () => ({ press: 'Backspace' })), expected: 'First here and these letters stay' },
  { name: 'while one presses Enter above', start: 'Top~line\nLower^ line', ana: [' text that keeps its order'], ben: [{ press: 'Enter' }, 'new', { press: 'Enter' }, 'lines', { press: 'Enter' }], expected: 'Top\nnew\nlines\nline\nLower text that keeps its order line' },
  { name: 'with emoji and accented letters', start: '🚀 Café~ and thé^ 👩‍🎨', ana: [' crème brûlée 🍮 déjà vu'], ben: [' ñandú 🦤 über'], expected: '🚀 Café ñandú 🦤 über and thé crème brûlée 🍮 déjà vu 👩‍🎨' },
  // The suggestions touch the text on both sides of Ana's caret, and arrive one by one while both type.
  {
    name: 'while an agent suggests changes around the caret', start: 'The wall^ is blue. Ben says~ yes.', ana: [' in the long hallway'], ben: [' very quietly'], expected: 'The wall in the long hallway is blue. Ben says very quietly yes.',
    meanwhile: async (mock) => {
      for (const [find, insert] of [['The wall', 'One wall'], [' is blue.', ' is grey.'], [' yes.', ' no.']]) {
        await new Promise((resolve) => setTimeout(resolve, 150));
        const from = mock.text.indexOf(find);
        mock.suggest(from, from + find.length, insert);
      }
    },
  },
];

// openNotebook opens the notebook that holds the page.
async function openNotebook(page: Page, mock: LiveMock, user: typeof ana, signIn: boolean) {
  const info = { file: 'plan.md', title: 'Renovation plan', hash: createHash('sha256').update(mock.text).digest('hex'), size: Buffer.byteLength(mock.text), updated_at: '2026-12-10T09:00:00Z' };
  await page.route('**/ui/api/v1/folder/notebooks**', (route: Route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'house-plan', title: 'House renovation plan' }] } });
    if (path === '/house-plan/pages') return route.fulfill({ json: { pages: [info], truncated: false, skipped: [] } });
    return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
  });
  await mock.attach(page, 'house-plan', 'plan.md', user);
  // Each step takes an uneven time to reach the server, so answers, refusals and the other person's steps interleave.
  await page.route('**/live/steps', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, Math.random() * 120));
    await route.fallback();
  });
  const runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(runtime.url);
  if (signIn) {
    await page.getByLabel('Access token').fill(runtime.token);
    await page.getByRole('button', { name: 'Sign in' }).click();
  }
  await expect(page.getByRole('heading', { name: 'Requests', exact: true })).toBeVisible();
  await visitPage(page, 'Notebooks');
  await page.getByRole('link', { name: 'House renovation plan', exact: true }).click();
}

async function openPage(page: Page, mock: LiveMock, user: typeof ana, signIn: boolean): Promise<Locator> {
  await openNotebook(page, mock, user, signIn);
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  const editor = page.getByLabel('Page text');
  await expect.poll(() => pageValue(editor)).toBe(mock.text.slice(title.length));
  // recordInput lists what the browser itself put in the editor, so a key press that went elsewhere is not blamed on the page.
  await editor.evaluate((node) => {
    const seen: string[] = [];
    (window as unknown as { typed: string[] }).typed = seen;
    node.addEventListener('beforeinput', (event) => seen.push((event as InputEvent).data ?? ''), true);
  });
  return editor;
}

// slow makes the page run as on a busy computer, where drawing falls behind the keys.
async function slow(page: Page, rate: number) {
  const session = await page.context().newCDPSession(page);
  await session.send('Emulation.setCPUThrottlingRate', { rate });
}

// typeKeys presses the keys in order without waiting for the page to deal with each one, as fingers do.
async function typeKeys(page: Page, keys: Keys) {
  const presses: Promise<void>[] = [];
  for (const key of keys.flatMap((key): Keys => (typeof key === 'string' ? [...key] : [key]))) {
    presses.push(typeof key === 'string' ? page.keyboard.type(key) : page.keyboard.press(key.press));
    await page.waitForTimeout(Math.random() * 40);
  }
  await Promise.all(presses);
}

for (const entry of cases) {
  test(`two people typing ${entry.name} keep every letter in its place`, async ({ page }) => {
    const start = entry.start.replace(/[\^~]/g, '');
    const caret = (mark: string, other: string) => entry.start.replace(other, '').indexOf(mark);
    const mock = new LiveMock(title + start);
    const first = await openPage(page, mock, ana, true);
    const other = await page.context().newPage();
    const second = await openPage(other, mock, ben, false);
    await placePageCursor(first, caret('^', '~'));
    await placePageCursor(second, caret('~', '^'));
    await slow(page, 6);
    await slow(other, 6);
    await Promise.all([typeKeys(page, entry.ana), typeKeys(other, entry.ben), entry.meanwhile?.(mock)]);
    const typed = (tab: Page) => tab.evaluate(() => (window as unknown as { typed: string[] }).typed.join(''));
    const letters = (keys: Keys) => keys.filter((key) => typeof key === 'string').join('');
    expect(await typed(page)).toBe(letters(entry.ana));
    expect(await typed(other)).toBe(letters(entry.ben));
    await expect.poll(async () => [await pageValue(first), await pageValue(second), mock.text.slice(title.length)]).toEqual([entry.expected, entry.expected, entry.expected]);
    await other.close();
  });
}

// betweenReactTasks lets a test act at the one moment these faults need: after React has drawn a change, and before it
// runs the effects of that drawing. React does its work in tasks it posts to itself. While window.between is set, the
// clock React reads runs fast, so it ends its turn after every task, and window.between is called after each turn.
async function betweenReactTasks(page: Page) {
  await page.addInitScript(() => {
    const hooked = window as unknown as Hooked;
    const now = performance.now.bind(performance);
    let skew = 0;
    performance.now = () => now() + (hooked.between ? (skew += 6) : skew);
    const handler = Object.getOwnPropertyDescriptor(MessagePort.prototype, 'onmessage')!;
    Object.defineProperty(MessagePort.prototype, 'onmessage', {
      ...handler,
      set(this: MessagePort, run: (event: MessageEvent) => void) {
        handler.set!.call(this, (event: MessageEvent) => {
          run.call(this, event);
          hooked.between?.();
        });
      },
    });
    hooked.streams = [];
    window.EventSource = class extends EventSource {
      constructor(url: string | URL, options?: EventSourceInit) {
        super(url, options);
        hooked.streams.push(this);
      }
    };
  });
}

type Hooked = { between?: () => void; streams: EventSource[] };

// This is the regression test for letters put back in the wrong place: the editor used to take React's copy of the text
// back in an effect. Once the other person's change is in, one letter is typed in every gap between React's tasks, so
// each effect runs with a copy that is a letter old.
test('letters typed before React has finished drawing the other person\'s change stay in order', async ({ page }) => {
  await betweenReactTasks(page);
  const mock = new LiveMock(title + 'Ana: \nBen: ');
  const editor = await openPage(page, mock, ana, true);
  await placePageCursor(editor, 'Ana: '.length);
  const words = 'one two three four five six seven';
  await editor.evaluate((node, text) => {
    type View = { state: { doc: object; replaceSelection(text: string): object }; dispatch(spec: object, more: object): void };
    const view = (node as unknown as { cmTile: { root: { view: View } } }).cmTile.root.view;
    const letters = [...text];
    (window as unknown as Hooked).between = () => {
      if (letters.length && view.state.doc.toString().includes('Ben: hello')) view.dispatch(view.state.replaceSelection(letters.shift()!), { userEvent: 'input.type' });
    };
  }, words);
  mock.remote([mock.text.length, [0, 'hello']]);
  const expected = `Ana: ${words}\nBen: hello`;
  await expect.poll(async () => [await pageValue(editor), mock.text.slice(title.length)]).toEqual([expected, expected]);
});

test('a title change that lands after the page is drawn and before its editor is made leaves the editor in step', async ({ page }) => {
  await betweenReactTasks(page);
  const mock = new LiveMock(title + 'Buy tiles today');
  const changes: ChangeSetJSON = ['# Renovation'.length, [0, ' big'], mock.text.length - '# Renovation'.length];
  const step = { epoch: mock.epoch, seq: 1, steps: [{ rev: 1, client_id: 'c-ben-1', step_id: 'remote-0', author: ben, changes, at: '2026-12-10T09:00:00Z' }] };
  await openNotebook(page, mock, ana, true);
  await page.evaluate((data) => {
    const hooked = window as unknown as Hooked & { landed?: boolean };
    hooked.between = () => {
      if (!document.querySelector('.markdown-editor') || document.querySelector('.cm-editor')) return;
      hooked.between = undefined;
      hooked.landed = true;
      hooked.streams.at(-1)!.dispatchEvent(new MessageEvent('steps', { data: JSON.stringify(data), lastEventId: `${data.epoch}:1` }));
    };
  }, step);
  await page.getByRole('link', { name: 'Renovation plan', exact: true }).click();
  const editor = page.getByLabel('Page text');
  await expect(editor).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { landed?: boolean }).landed)).toBe(true);
  // The mock server now makes the same change, which the page already has.
  mock.remote(changes);
  await expect.poll(() => pageValue(editor)).toBe('# Renovation big plan\n\nBuy tiles today');
  await placePageCursor(editor);
  await page.keyboard.type(' or later');
  const right = '# Renovation big plan\n\nBuy tiles today or later';
  await expect.poll(async () => [await pageValue(editor), mock.text]).toEqual([right, right]);
});

test('focus in another field stays there when the other person changes the page\'s title and changes it back', async ({ page }) => {
  const mock = new LiveMock(title + 'Buy tiles today');
  const editor = await openPage(page, mock, ana, true);
  await selectPageText(editor, 'tiles');
  await page.keyboard.press('Control+Shift+Enter');
  const field = page.getByRole('textbox', { name: 'Tell an agent what to do with the selected text' });
  await expect(field).toBeFocused();
  await page.keyboard.type('Find ');
  mock.remote(['# Renovation'.length, [0, ' big'], mock.text.length - '# Renovation'.length]);
  await expect.poll(() => pageValue(editor)).toBe('# Renovation big plan\n\nBuy tiles today');
  await page.keyboard.type('the grey ');
  await expect(field).toBeFocused();
  // The heading matches the page's title again, so it is hidden again.
  mock.remote(['# Renovation'.length, [' big'.length], mock.text.length - '# Renovation big'.length]);
  await expect.poll(() => pageValue(editor)).toBe('Buy tiles today');
  await page.keyboard.type('ones');
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Find the grey ones');
  expect(await selectedPageText(editor)).toBe('tiles');
  expect(mock.text).toBe(title + 'Buy tiles today');
});

test('typing goes on at the caret while the other person changes the page\'s title', async ({ page }) => {
  const mock = new LiveMock(title + 'Buy tiles today');
  const first = await openPage(page, mock, ana, true);
  await placePageCursor(first, 'Buy tiles'.length);
  await slow(page, 6);
  const words = ' and grout and a long brush, then ask the shop on the corner whether the grey ones come in a larger size';
  // The new title reaches the page while the letters after "brush" are typed.
  await typeKeys(page, [words.slice(0, 27)]);
  mock.remote(['# Renovation'.length, [0, ' big'], mock.text.length - '# Renovation'.length]);
  await typeKeys(page, [words.slice(27)]);
  const right = '# Renovation big plan\n\nBuy tiles' + words + ' today';
  await expect.poll(async () => [await pageValue(first), mock.text]).toEqual([right, right]);
});
