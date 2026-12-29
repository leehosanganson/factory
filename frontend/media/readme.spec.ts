import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import type { Browser, Page } from '@playwright/test';
import { expect, test } from '../e2e/fixture.js';
import { mockCalendar } from '../e2e/calendar-mock.js';
import { LiveMock } from '../e2e/live-mock.js';
import { dashboardRuntimeFile, type Runtime } from '../e2e/runtime.js';
import { mockEvents } from '../e2e/tickets-mock.js';
import { addPointer, ffmpeg, film, Hand } from './film.js';
import * as sample from './sample.js';

// Takes the pictures and films of the README from the real web app, with sample data in place of the server's answers.
const out = resolve(import.meta.dirname, '../../docs/media');
const work = process.env.MEDIA_WORK_DIR ?? join(tmpdir(), 'factory-media');
mkdirSync(out, { recursive: true });
mkdirSync(work, { recursive: true });

type Thread = (typeof sample.tickets)[number];
type Open = { address: string; heading: string; leaveOut?: string[] };

async function openApp(page: Page, { address, heading, leaveOut = [] }: Open) {
  const state = { threads: structuredClone(sample.tickets.filter(({ id }) => !leaveOut.includes(id))) as Thread[], jobs: structuredClone(sample.jobs), entries: structuredClone(sample.entries) };
  await page.clock.setFixedTime(new Date(sample.now));
  const json = (path: string | RegExp, body: () => unknown, method = 'GET') =>
    page.route(typeof path === 'string' ? '**/ui/api/v1/' + path : path, (route) => (route.request().method() === method ? route.fulfill({ json: body() }) : route.fallback()));
  for (const path of ['**/ui/session', '**/ui/login']) await page.route(path, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), account_name: 'Nora Lind', principal_id: 'nora', repositories: sample.folders, folder_projects: sample.folders.filter((name) => !sample.code.includes(name)), limited_projects: [], agents: sample.agents, execution_ready: true } });
  });
  await json('people', () => ({ people: sample.people }));
  await json('goals**', () => ({ goals: sample.goals }));
  await json('goals/open', () => sample.studioGoal);
  await json('project-groups**', () => ({ editable: false, projects: sample.projects }));
  await json('project-*/*/canvas', () => ({ editable: true, places: [] }));
  await json('notifications**', () => ({ notifications: [], has_more: false }));
  await json('threads?**', () => ({ threads: state.threads, has_more: false, supports_backlog: true }));
  await page.route(/\/v1\/threads\/([^/?]+)(\/entries)?(\?.*)?$/, (route) => {
    const [, id, entries] = /\/threads\/([^/?]+)(\/entries)?/.exec(route.request().url())!;
    if (route.request().method() !== 'GET') return route.fallback();
    if (entries) return route.fulfill({ json: { entries: state.entries[id] ?? [], has_more: false, next_cursor: '', mention_choices: sample.mentionChoices } });
    return route.fulfill({ json: { thread: state.threads.find((thread) => thread.id === id), jobs: state.jobs[id] ?? [], ...sample.extras[id] } });
  });
  await page.route('**/ui/api/v1/threads/*/presence', (route) => route.fulfill({ status: 204 }));
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const [, notebook, , file] = decodeURIComponent(new URL(route.request().url()).pathname.split('/notebooks')[1]).split('/');
    if (!notebook) return route.fulfill({ json: { notebooks: Object.entries(sample.titles).map(([name, title]) => ({ name, title })) } });
    if (file === 'studio.png') return route.fulfill({ body: sample.picture, contentType: 'image/svg+xml' });
    const infos = (sample.notes[notebook] ?? []).map(({ text, ...note }, index) => ({ ...note, hash: note.file, size: text.length, updated_at: sample.ago(200 + index * 1500) }));
    if (!file) return route.fulfill({ json: { pages: infos, pictures: notebook === 'studio' ? [{ file: 'studio.png', size: 9 }] : [], truncated: false, skipped: [] } });
    const at = infos.findIndex((note) => note.file === file);
    if (at < 0 || /\/(live|delegations)/.test(route.request().url())) return route.fulfill({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } });
    return route.fulfill({ json: { page: infos[at], content: `# ${infos[at].title}\n\n${sample.notes[notebook][at].text}` } });
  });
  await mockCalendar(page, { events: sample.events, tickets: sample.tickets.filter((ticket) => ticket.due_date), runs: sample.runs });
  const events = await mockEvents(page);
  const runtime = JSON.parse(readFileSync(dashboardRuntimeFile(test.info()), 'utf8')) as Runtime;
  await page.goto(runtime.url + address);
  const tagline = await page.locator('.entry-tagline').innerText();
  await page.getByLabel('Access token').fill(runtime.submitterToken);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: heading, exact: true }).first()).toBeVisible();
  return { state, events, tagline };
}

const settle = async (page: Page) => {
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await page.mouse.move(1, 1);
  await page.waitForTimeout(900);
};

const themes = ['light', 'dark'] as const;
const stills: [string, Open, { phone?: boolean; height?: number; prepare?: (page: Page) => Promise<void> }?][] = [
  ['canvas', { address: '#project/studio', heading: 'Pottery studio' }, { prepare: async (page) => {
    await page.getByRole('button', { name: 'Show canvas' }).click();
    await page.getByRole('button', { name: 'Show everything' }).click();
  } }],
  ['ticket', { address: '#request/prices/page', heading: 'Add class prices to the website' }, { height: 1060 }],
  ['goal', { address: '#goal/open', heading: 'Open the doors' }, { prepare: async (page) => {
    await page.getByRole('checkbox', { name: 'Test the kiln' }).check();
    await page.getByRole('button', { name: 'Test the kiln', exact: true }).click();
    await page.mouse.move(1, 1);
  } }],
  ['calendar', { address: '#calendar', heading: 'Calendar, May 2026' }, { height: 880 }],
  ['assign', { address: '#request/clay/page', heading: 'Order clay' }, { height: 520, prepare: async (page) => {
    await page.getByRole('main').getByRole('button', { name: /Priya Raman/ }).first().click();
    await page.getByRole('menuitemradio', { name: 'Claude Code' }).hover();
  } }],
  ['phone', { address: '#workbench', heading: 'Board' }, { phone: true }],
];
for (const [name, open, { phone, height = 800, prepare } = {}] of stills) for (const colorScheme of themes) test(`${name} ${colorScheme}`, async ({ browser }) => {
  const page = await browser.newPage({ colorScheme, deviceScaleFactor: 2, viewport: phone ? { width: 390, height: 844 } : { width: 1280, height }, timezoneId: 'UTC', ignoreHTTPSErrors: true });
  await openApp(page, open);
  await settle(page);
  await prepare?.(page);
  await page.waitForTimeout(700);
  const png = join(work, `${name}-${colorScheme}.png`);
  await page.screenshot({ path: png, animations: 'disabled' });
  ffmpeg('-i', png, '-c:v', 'libwebp', '-quality', '82', join(out, `${name}-${colorScheme}.webp`));
  await page.close();
});

test('share', async ({ browser }) => {
  const page = await browser.newPage({ colorScheme: 'light', viewport: { width: 1440, height: 900 }, deviceScaleFactor: 3, timezoneId: 'UTC', ignoreHTTPSErrors: true });
  const { tagline } = await openApp(page, { address: '#workbench', heading: 'Board', leaveOut: ['nearby'] });
  await expect(page.getByText('Order clay', { exact: true })).toBeVisible();
  await settle(page);
  // A chat shows this picture small, so it holds three whole lanes instead of the whole screen.
  const first = (await page.locator('[data-lane="work"]').boundingBox())!;
  const last = (await page.locator('[data-lane="review"], [data-lane="finished"]').boundingBox())!;
  const clip = { x: first.x, y: first.y, width: last.x + last.width - first.x, height: first.height };
  const board = await page.screenshot({ animations: 'disabled', clip });
  const png = await page.evaluate(async ({ tagline, screen }) => {
    const canvas = document.createElement('canvas');
    canvas.width = 1280;
    canvas.height = 640;
    const ctx = canvas.getContext('2d')!;
    // Resolve the app's light-dark() colours before drawing them on the canvas.
    document.body.append(canvas);
    const color = (name: string) => {
      canvas.style.color = 'var(' + name + ')';
      return getComputedStyle(canvas).color;
    };
    ctx.fillStyle = color('--paper');
    ctx.fillRect(0, 0, 1280, 640);
    const logo = new Image();
    logo.src = '/ui/assets/icon-192.png';
    await logo.decode();
    ctx.drawImage(logo, 64, 32, 96, 96);
    ctx.fillStyle = color('--ink');
    ctx.font = '700 76px Inter';
    ctx.fillText('Factory', 184, 107);
    ctx.fillStyle = color('--accent');
    ctx.font = '550 46px Inter';
    ctx.textAlign = 'right';
    ctx.fillText(tagline, 1216, 100);
    const bytes = Uint8Array.from(atob(screen), (c) => c.charCodeAt(0));
    const image = await createImageBitmap(new Blob([bytes], { type: 'image/png' }));
    ctx.drawImage(image, 64, 160, 1152, 1152 * image.height / image.width);
    return canvas.toDataURL().split(',')[1];
  }, { tagline, screen: board.toString('base64') });
  const bytes = Buffer.from(png, 'base64');
  expect(bytes.length).toBeLessThan(1_000_000);
  writeFileSync(join(out, 'share.png'), bytes);
  await page.close();
});

const filmPage = (browser: Browser, colorScheme: 'light' | 'dark') =>
  browser.newPage({ colorScheme, deviceScaleFactor: 2, viewport: { width: 1280, height: 720 }, timezoneId: 'UTC', ignoreHTTPSErrors: true });

for (const colorScheme of themes) test(`hero ${colorScheme}`, async ({ browser }) => {
  const page = await filmPage(browser, colorScheme);
  const { state, events } = await openApp(page, { address: '#workbench', heading: 'Board' });
  const opening = { ...sample.opening, row: structuredClone(sample.opening.row) };
  await page.route('**/ui/api/v1/threads', (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    state.threads.unshift(opening.row);
    state.jobs.opening = [opening.running('requirements')];
    state.entries.opening = [opening.request];
    return route.fulfill({ status: 201, json: { thread: opening.row, job: state.jobs.opening[0] } });
  });
  await page.route('**/ui/api/v1/threads/opening/merge', async (route) => {
    await page.waitForTimeout(500);
    Object.assign(state.threads[0], { completed_at: sample.ago(0) });
    return route.fulfill({ json: { thread: state.threads[0], merged: true } });
  });
  const works = async (stage: string) => { state.jobs.opening = [opening.running(stage)]; await events.send(['opening']); };
  await settle(page);
  await addPointer(page);
  const hand = new Hand(page);
  await hand.to(560, 470);
  await film(page, join(work, `hero-${colorScheme}`), join(out, `hero-${colorScheme}.webp`), 17, async () => {
    await page.waitForTimeout(700);
    await hand.press(page.getByRole('button', { name: 'New ticket' }).first());
    await expect(page.locator('#draft-task')).toBeFocused();
    await hand.type(opening.title);
    await hand.press(page.locator('#draft-body'));
    await hand.type(opening.body);
    await hand.press(page.locator('#draft-repository'));
    await hand.press(page.getByRole('option', { name: 'studio-website' }));
    await hand.press(page.locator('#draft-assignee'));
    await page.waitForTimeout(350);
    await hand.press(page.getByRole('menuitemradio', { name: 'Claude Code' }));
    await hand.press(page.locator('#assign-request'));
    await page.waitForTimeout(1200);
    await works('implement');
    await page.waitForTimeout(1300);
    await works('review');
    await page.waitForTimeout(1100);
    state.jobs.opening = [opening.done];
    Object.assign(state.threads[0], { status: 'done', check: 'passed', check_count: 1 });
    await events.send(['opening']);
    const approve = page.getByRole('dialog').getByRole('button', { name: 'Approve', exact: true });
    await approve.waitFor({ timeout: 8000 });
    await page.waitForTimeout(1500);
    await approve.scrollIntoViewIfNeeded();
    await hand.press(approve);
    await page.waitForTimeout(1500);
    await hand.press(page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }));
    await page.waitForTimeout(400);
    // The board moved sideways to show the new card. The film ends on whole lanes.
    await page.locator('.ticket-lanes').evaluate((lanes) => lanes.scrollTo({ left: 0, behavior: 'smooth' }));
    await page.waitForTimeout(1500);
  });
  await page.close();
});

for (const colorScheme of themes) test(`note ${colorScheme}`, async ({ browser }) => {
  const page = await filmPage(browser, colorScheme);
  await openApp(page, { address: '#workbench', heading: 'Board' });
  const mock = new LiveMock(`# Opening plan\n\n${sample.notes.studio[0].text}`);
  const cup = 'The first twenty people take home a small cup.';
  mock.agentLabels = { claude: 'Claude Code', pi: 'Pi' };
  mock.run = 'hold';
  mock.idle = 300;
  await mock.attach(page, 'studio', 'opening-plan.md', { id: 'nora', name: 'Nora Lind', kind: 'person' });
  await page.evaluate(() => { location.hash = '#notebook/studio/opening-plan.md'; });
  const line = page.locator('.cm-line', { hasText: cup });
  await expect(line).toBeVisible();
  const end = () => mock.text.trimEnd().length;
  const theo = (at: number) => ({ anchor: at, head: at });
  mock.join('theo-1', { id: 'theo', name: 'Theo Park', kind: 'person' }, theo(end()));
  await settle(page);
  await addPointer(page);
  const hand = new Hand(page);
  await hand.to(820, 420);
  await film(page, join(work, `note-${colorScheme}`), join(out, `note-${colorScheme}.webp`), 15, async () => {
    await page.waitForTimeout(600);
    let at = end();
    for (const letter of ' I bring the coffee.') {
      mock.remote([at, [0, letter], mock.text.length - at]);
      at += 1;
      mock.move('theo-1', theo(at));
      await page.waitForTimeout(70);
    }
    await page.waitForTimeout(500);
    const box = await line.evaluate((node) => {
      const range = document.createRange();
      range.selectNodeContents(node);
      const { x, y, width, height } = range.getBoundingClientRect();
      return { x, y: y + height / 2, end: x + width };
    });
    await hand.to(box.end + 6, box.y);
    await page.mouse.down();
    await hand.to(box.x + 1, box.y);
    await page.mouse.up();
    await page.waitForTimeout(400);
    const field = page.getByRole('textbox', { name: 'Tell an agent what to do with the selected text' });
    await hand.press(field);
    await hand.type('@Cla');
    await page.waitForTimeout(400);
    await page.keyboard.press('Enter');
    await hand.type('Make this a warm invitation.');
    await page.waitForTimeout(300);
    await page.keyboard.press('Enter');
    await page.waitForTimeout(1800);
    mock.finish('d-1', [{ find: cup, insert: 'Come early: the first twenty of you take home a small cup, made by us.' }]);
    await page.waitForTimeout(1900);
    await hand.press(page.getByRole('button', { name: 'Keep all' }));
    await page.waitForTimeout(400);
    await hand.to(760, 330);
    await page.waitForTimeout(900);
    await expect(page.locator('.live-status-words')).toHaveText('Saved');
  });
  await page.close();
});
