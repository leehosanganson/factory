import { expect, test } from './fixture.js';
import { card, lanes, mockEvents, mockTickets, signIn, todoRow } from './tickets-mock.js';

const tasks = () => Array.from({ length: 25 }, (_, i) => todoRow(`bed-${i}`, `Dig bed ${i}`, { position: 50 - i }));
const question = () => todoRow('colour', 'Choose a colour', { position: 60, status: 'needs_answer', assigned_agent: 'codex' });

test('empty Mine keeps Team work through New ticket and search, without a second empty message', async ({ page }, info) => {
  await mockTickets(page, []);
  let reads = 0;
  await page.route('**/ui/api/v1/threads?scope=project', route => {
    reads++;
    return route.fulfill({ json: { threads: [todoRow('team', 'Paint the fence', { mine: false })] } });
  });
  await signIn(page, info);
  const team = page.getByRole('region', { name: 'Your team is working on' });
  await expect(team).toBeVisible();
  const baseline = reads;
  const start = page.locator('.empty-requests').getByRole('button', { name: 'New ticket' });
  await start.click();
  await expect(page.getByRole('dialog', { name: 'New ticket' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(start).toBeFocused();
  await page.locator('.filter-button').click();
  await page.getByLabel('Search tickets').fill('paint');
  await expect(page.getByText('No matching tickets')).toBeVisible();
  await expect(page.locator('.empty-requests h2, .request-path, .ticket-examples')).toHaveCount(0);
  await expect(start).toBeVisible();
  await expect(team).toBeVisible();
  expect(reads).toBe(baseline);
});

for (const retry of [false, true]) test(`last failed addition keeps a focus target (retry: ${retry})`, async ({ page }, info) => {
  const state = await mockTickets(page, tasks().slice(0, 1));
  await signIn(page, info);
  const add = page.getByRole('button', { name: 'Add to Todo' });
  await add.click();
  await page.route('**/ui/api/v1/threads', route => route.abort(), { times: 1 });
  await page.keyboard.type('Save seeds');
  await page.keyboard.press('Enter');
  const failed = page.locator('.failed-tickets');
  await expect(failed).toContainText('Save seeds');
  await page.keyboard.press('Escape');
  state.rows = [];
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(card(page, 'bed-0')).toHaveCount(0);
  if (!retry) {
    await failed.getByRole('button', { name: 'Discard' }).click();
    await expect(page.locator('.empty-requests button').first()).toBeFocused();
    return;
  }
  let release!: () => void;
  await page.route('**/ui/api/v1/threads', async route => {
    await new Promise<void>(done => { release = done; });
    await route.fallback();
  });
  const button = failed.getByRole('button', { name: 'Retry' });
  await button.click();
  await expect.poll(() => !!release).toBe(true);
  await expect(button).toBeFocused();
  await expect(button).toBeDisabled();
  release();
  await expect(page.locator('.ticket-open')).toHaveText('Save seeds');
  await expect(add).toBeFocused();
});

test('a lost project requires a new choice even with one left', async ({ page }, info) => {
  const state = await mockTickets(page, tasks().slice(0, 1));
  let repositories = ['fixture', 'garden'];
  for (const path of ['**/ui/login', '**/ui/session']) await page.route(path, async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), execution_ready: true, repositories } });
  });
  await signIn(page, info);
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  const project = page.locator('#quick-add-project');
  await project.click();
  await page.getByRole('option', { name: 'garden' }).click();
  const title = page.locator('.quick-add input[type=text]');
  await title.fill('Keep me');
  repositories = ['fixture'];
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(project).toContainText('Choose project');
  await title.press('Enter');
  await expect(title).toHaveValue('Keep me');
  expect(state.created).toEqual([]);
  await project.click();
  await page.getByRole('option', { name: 'fixture' }).click();
  await title.press('Enter');
  await expect.poll(() => state.created).toMatchObject([{ task: 'Keep me', repository: 'fixture' }]);
});

test('phone puts questions first without shifting the card being read', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const state = await mockTickets(page, tasks());
  const events = await mockEvents(page);
  await signIn(page, info);
  // Safari cannot rely on browser scroll anchoring.
  await page.evaluate(() => document.documentElement.style.setProperty('overflow-anchor', 'none'));
  const reading = card(page, 'bed-12');
  await reading.evaluate(el => el.scrollIntoView({ block: 'center' }));
  const top = async () => (await reading.boundingBox())!.y;
  const before = await top();
  state.rows.unshift(question());
  await events.send(['colour']);
  await expect(lanes(page).first()).toHaveText('Needs you');
  await expect.poll(top).toBeCloseTo(before, 0);
  state.rows.shift();
  await events.send(['colour']);
  await expect(card(page, 'colour')).toHaveCount(0);
  await expect.poll(top).toBeCloseTo(before, 0);
});

for (const moved of [true, false]) test(`phone keeps the next card when the reading anchor leaves (moved: ${moved})`, async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const earlier = Array.from({ length: 5 }, (_, i) => ({ ...question(), id: `ask-${i}`, position: 70 - i }));
  const state = await mockTickets(page, [...earlier, question(), ...tasks()]);
  const events = await mockEvents(page);
  await signIn(page, info);
  const anchor = card(page, 'colour');
  await anchor.evaluate(el => {
    document.documentElement.style.setProperty('overflow-anchor', 'none');
    window.scrollBy(0, el.getBoundingClientRect().top - document.querySelector('.page-head')!.getBoundingClientRect().bottom - 12);
  });
  const next = card(page, 'bed-0');
  await expect(next).toBeInViewport({ ratio: 1 });
  const before = (await next.boundingBox())!.y;
  state.rows = [...earlier, ...tasks()];
  if (moved) state.rows.push({ ...question(), status: 'in_progress' });
  await events.send(['colour']);
  await expect(page.locator('[data-lane="attention"] [data-thread-id="colour"]')).toHaveCount(0);
  await expect(anchor).toHaveCount(moved ? 1 : 0);
  await expect.poll(async () => (await next.boundingBox())!.y).toBeCloseTo(before, 0);
});

for (const width of [320, 390]) test(`active filter stays legible at ${width}`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 844 });
  await mockTickets(page, [todoRow('bed', 'Plant roses', { position: 3, priority: 'high' })]);
  await signIn(page, info);
  const filter = page.locator('.filter-button');
  for (const mode of ['priority', 'search', 'both']) {
    await filter.click();
    if (mode === 'search') await page.getByLabel('Search tickets').fill('roses');
    else {
      await page.locator('#board-priority-filter').click();
      await page.getByRole('option', { name: 'High', exact: true }).click();
    }
    await page.getByRole('button', { name: 'Done', exact: true }).click();
    await expect(filter).toHaveAccessibleName(/Filter: /);
    await expect(filter.locator(width === 320 ? 'svg' : '.filter-label')).toBeInViewport({ ratio: 1 });
    if (width === 320 || mode === 'both') await expect(filter.locator('.filter-count:visible')).toHaveText(mode === 'both' ? '2' : '1');
    if (mode === 'priority') await page.getByRole('button', { name: 'Clear filters' }).click();
  }
});

test('empty tablet filter leaves New ticket uncovered', async ({ page }, info) => {
  await page.setViewportSize({ width: 820, height: 1180 });
  await mockTickets(page, []);
  await signIn(page, info);
  const start = page.locator('.empty-requests button').first();
  await expect(start).toBeVisible();
  await page.locator('.filter-button').click();
  const panel = (await page.locator('#board-filters').boundingBox())!;
  const button = (await start.boundingBox())!;
  expect(button.x + button.width <= panel.x || button.y >= panel.y + panel.height).toBe(true);
});

test('empty refresh preserves Retry focus and the open quick field', async ({ page }, info) => {
  const state = await mockTickets(page, tasks().slice(0, 1));
  await signIn(page, info);
  await page.getByRole('button', { name: 'Add to Todo' }).click();
  await page.route('**/ui/api/v1/threads', route => route.abort(), { times: 1 });
  const title = page.locator('.quick-add input[type=text]');
  await title.fill('Save seeds');
  await title.press('Enter');
  const retry = page.locator('.failed-tickets').getByRole('button', { name: 'Retry' });
  await expect(retry).toBeVisible();
  await title.fill('Grow beans');
  state.rows = [];
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
  await refresh.click();
  await expect(card(page, 'bed-0')).toHaveCount(0);
  let release!: () => void;
  await page.route('**/ui/api/v1/threads?limit=50', async route => {
    await new Promise<void>(done => { release = done; });
    await route.fallback();
  }, { times: 1 });
  await retry.focus();
  await refresh.evaluate((button: HTMLButtonElement) => button.click());
  await expect.poll(() => !!release).toBe(true);
  try {
    await expect(retry).toBeFocused();
    await expect(title).toHaveValue('Grow beans');
  } finally { release(); }
  await expect(page.getByText('Refreshing…')).toBeHidden();
  await expect(retry).toBeFocused();
  await expect(title).toHaveValue('Grow beans');
});

test('editing a saved draft without randomUUID renews the request key', async ({ page }, info) => {
  await mockTickets(page, []);
  await signIn(page, info);
  await page.evaluate(() => {
    sessionStorage.setItem('factory.drafts.open', '1');
    sessionStorage.setItem('factory.drafts.v1', JSON.stringify([{ key: 'A', requestKey: 'old', request: { task: 'Seed', repository: 'fixture' } }]));
  });
  await page.reload();
  await page.locator('.drafts-tray').getByRole('button', { name: 'More' }).click();
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  await page.evaluate(() => Object.defineProperty(crypto, 'randomUUID', { value: undefined }));
  await page.getByLabel('Edit specification').fill('Plant seeds');
  await page.getByRole('button', { name: 'Save changes' }).click();
  await expect(page.locator('.drafts-tray')).toContainText('Plant seeds');
  await expect.poll(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('factory.drafts.v1')!)[0].requestKey)).toMatch(/^[a-f0-9]{32}$/);
});

test('the latest visibility report wins when a question comes fully into view', async ({ page }, info) => {
  await page.addInitScript(() => {
    window.IntersectionObserver = class extends IntersectionObserver {
      constructor(callback: IntersectionObserverCallback, options?: IntersectionObserverInit) {
        super((entries, observer) => {
          const entry = entries[entries.length - 1];
          if (!entry.target.matches('.ticket-open') || entry.intersectionRatio < 0.999) return callback(entries, observer);
          const report = (intersectionRatio: number) => ({ target: entry.target, intersectionRatio } as IntersectionObserverEntry);
          callback([report(0.5), report(0.999999)], observer);
          entry.target.setAttribute('data-reported', 'true');
        }, options);
      }
    };
  });
  await mockTickets(page, [question(), ...tasks()]);
  await signIn(page, info);
  await expect(card(page, 'colour').locator('.ticket-open')).toHaveAttribute('data-reported', 'true');
  await expect(page.locator('.answer-jump')).toBeHidden();
});

for (const width of [390, 820, 1440]) test(`sticky header marks a covered question out of sight at ${width}`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 844 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await mockTickets(page, [question(), ...tasks()]);
  await signIn(page, info);
  const questionTitle = card(page, 'colour').locator('.ticket-open');
  const jump = page.locator('.answer-jump');
  // On an upright iPad Needs you starts partly past the right edge: bring its lane into sight first.
  await page.locator('.ticket-lanes').evaluate((one, width) => { if (width === 820) one.scrollLeft = 300; }, width);
  await expect(questionTitle).toBeInViewport({ ratio: 1 });
  await expect(jump).toBeHidden();
  for (const gap of [2, -2, -1, 1, 2, -2]) {
    await questionTitle.evaluate((el, gap) => window.scrollBy(0, el.getBoundingClientRect().top - document.querySelector('.page-head')!.getBoundingClientRect().bottom - gap), gap);
    await expect(jump).toBeVisible({ visible: gap < 0 });
    const samples = await page.evaluate(async () => {
      const states = [];
      for (let i = 0; i < 5; i++) {
        await new Promise(requestAnimationFrame);
        states.push(!!document.querySelector('.answer-jump'));
      }
      return states;
    });
    expect(samples).toEqual(Array(5).fill(gap < 0));
  }
});

test('phone filter leaves the match visible and Done keeps the query', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockTickets(page, [question(), todoRow('bed', 'Plant roses', { position: 3, labels: ['Spring'] })]);
  await signIn(page, info);
  const filter = page.locator('.filter-button');
  await filter.click();
  await page.getByLabel('Search tickets').fill('roses');
  const panel = page.locator('#board-filters');
  const box = (await panel.boundingBox())!;
  const result = card(page, 'bed');
  await expect(result).toBeInViewport({ ratio: 1 });
  expect((await result.boundingBox())!.y).toBeGreaterThanOrEqual(box.y + box.height);
  await panel.getByRole('button', { name: 'Done' }).click();
  await expect(panel).toBeHidden();
  await expect(filter).toBeFocused();
  await expect(filter).toContainText('roses');
});

for (const width of [390, 1440]) test(`plain cards align faces beside titles at ${width}`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 844 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const owner = { owner: 'bob', owner_name: 'Bob Lee', position: 5 };
  await mockTickets(page, [todoRow('plain', 'Paint', owner), todoRow('due', 'Dry', { ...owner, position: 4, due_date: '2027-03-30' })]);
  await signIn(page, info);
  const face = async (id: string) => (await card(page, id).locator('.assignee-trigger').boundingBox())!;
  const title = (await card(page, 'plain').locator('.ticket-open').boundingBox())!;
  const plain = await face('plain');
  expect(plain.x).toBeCloseTo((await face('due')).x, 0);
  expect(Math.abs(plain.y + plain.height / 2 - title.y - title.height / 2)).toBeLessThan(2);
  if (width === 390) expect(Math.min(plain.width, plain.height)).toBeGreaterThanOrEqual(44);
});

test('the question shortcut does not displace the toolbar or sit under a tip', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockTickets(page, [question(), ...tasks()]);
  await signIn(page, info);
  const filter = page.locator('.filter-button');
  const jump = page.locator('.answer-jump');
  await expect(card(page, 'colour')).toBeInViewport();
  await page.evaluate(() => window.scrollTo(0, 10));
  await expect(jump).toBeHidden();
  const box = await filter.boundingBox();
  for (const y of [400, 10, 400]) {
    await page.evaluate(y => window.scrollTo(0, y), y);
    await expect(jump).toBeVisible({ visible: y > 10 });
    await expect.poll(() => filter.boundingBox()).toEqual(box);
  }
  await filter.hover();
  await expect(filter.locator('.icon-hint')).toBeHidden();
});
