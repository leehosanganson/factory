import AxeBuilder from '@axe-core/playwright';
import { claude, mockAgents, openAgent } from './agents-mock.js';
import { expect, test } from './fixture.js';
import { mockEvents, todoRow, type Row } from './tickets-mock.js';

const ticket = (id: number, title: string, status = 'todo') => ({ ...todoRow(`ticket-${id}`, title, { project: 'Garden', status }), asset_id: `A-${id}` });
const group = (...tickets: Row[]) => ({ tickets, more: false });
const empty = { working: group(), next: group(), waiting: group(), finished: group() };
const person = { kind: 'person', id: 'bob', name: 'Bob Lee', me: false };
const agent = { kind: 'agent', id: 'claude', name: 'Builder', role: 'Features and fixes', me: false };
const work = {
  working: group(ticket(61, 'Fit the date picker on phones', 'in_progress')),
  next: group(ticket(64, 'Show the week number in Calendar'), ticket(66, 'Sort goals by date')),
  waiting: group(ticket(58, 'Faster search', 'done'), ticket(60, 'Set the greenhouse temperature', 'needs_answer'), { ...ticket(57, 'Import the seed list', 'done'), outcome: 'failed' }),
  finished: group({ ...ticket(52, 'Rename a project in place', 'done'), completed_at: '2026-12-22T12:00:00Z' }),
};

for (const [width, height] of [[390, 900], [820, 1180], [1180, 820], [1440, 900]] as const) {
  for (const user of [person, agent]) test(`${user.kind} work at ${width}`, async ({ page }, info) => {
    await page.setViewportSize({ width, height });
    await mockAgents(page, [claude({ custom: agent.name, role: agent.role, profile_revision: '1', instructions: 'Check phone layouts first.' })]);
    await page.route(`**/users/${user.kind}/${user.id}/work`, route => route.fulfill({ json: { user, ...work } }));
    await openAgent(page, '#users', info, user === person ? 'submitter' : 'operator');
    await page.getByRole('list', { name: user === person ? 'People' : 'Agents', exact: true }).getByRole('link', { name: new RegExp(user.name) }).press('Enter');
    await page.mouse.move(0, 0);
    const profile = page.getByRole('region', { name: user.name, exact: true });
    await expect(profile.getByRole('heading', { name: user.name })).toBeVisible();
    const rows = profile.locator('.agent-work');
    await expect(rows).toHaveCount(7);
    await expect(rows.first()).toContainText('A-61');
    await expect(rows.first()).toContainText('Garden');
    await expect(rows.filter({ hasText: 'greenhouse temperature' })).toContainText('Needs an answer');
    await expect(rows.filter({ hasText: 'seed list' })).toContainText('Run failed');
    await expect(profile.getByText('Needs you')).toHaveCount(0);
    await expect(profile.getByRole('heading', { level: 3 })).toHaveText([...(user === agent ? ['Tools and skills'] : []), 'Working on', 'Up next', 'Needs a person', 'Finished lately', ...(user === agent ? ['How to work'] : [])]);
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
      expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
      if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/${user.kind}-${width}-${colorScheme}.png`, fullPage: true });
    }
    await rows.nth(1).click();
    await expect(page).toHaveURL(/#request\/ticket-64$/);
  });
}

test('a live change adds work outside the board page; a long list fits on a phone', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockAgents(page, []);
  const events = await mockEvents(page);
  let tickets: Row[] = [];
  const user = { ...person, name: 'Long'.repeat(20) };
  await page.route('**/users/person/bob/work', route => route.fulfill({ json: { user, ...empty, next: { tickets, more: tickets.length === 20 } } }));
  await openAgent(page, '#users/bob', info);
  await expect(page.getByText('No tickets yet.')).toBeVisible();
  tickets = Array.from({ length: 20 }, (_, i) => ticket(i, 'Long'.repeat(30)));
  await events.send(['ticket-19']);
  await expect(page.locator('.agent-work')).toHaveCount(20);
  await expect(page.getByRole('heading', { level: 3 })).toHaveText(['Up next']);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.getByRole('link', { name: /A-19/ }).click();
  await expect(page).toHaveURL(/#request\/ticket-19$/);
});

test('loading, retry and a removed user with an encoded ID', async ({ page }, info) => {
  await mockAgents(page, []);
  let release: () => void;
  const loading = new Promise<void>(resolve => { release = resolve; });
  let status = 503;
  await page.route('**/users/person/bob%20lee/work', async route => {
    await loading;
    await route.fulfill({ status, json: { error: { code: status === 404 ? 'user_not_found' : 'unavailable' } } });
  });
  await openAgent(page, '#users/bob%20lee', info);
  await expect(page.locator('.loading-rows')).toBeVisible();
  release!();
  const retry = page.getByRole('button', { name: 'Try again' });
  await expect(retry).toBeVisible();
  status = 404;
  await retry.click();
  await expect(page.getByText('This user is not here any more.')).toBeVisible();
  await expect(retry).toHaveCount(0);
});

for (const key of ['click', 'Enter', 'Control+Enter']) test(`a notebook mention opens the person on ${key} without editing the note or nesting links`, async ({ page }, info) => {
  await mockAgents(page, []);
  const content = '# Planting\n\nCheck with @Bob Lee.\n\n[Ask @Bob Lee](https://example.org)\n\n`@Bob Lee`';
  const note = { file: 'plan.md', title: 'Planting', hash: 'a'.repeat(64), updated_at: '2026-12-23T12:00:00Z' };
  await page.route('**/folder/notebooks/house/pages**', route => route.fulfill({ json: { pages: [note], page: note, content } }));
  await page.route('**/users/person/bob/work', route => route.fulfill({ json: { user: person, ...empty } }));
  await openAgent(page, '#notebook/house/plan.md', info);
  const link = page.getByRole('link', { name: '@Bob Lee' });
  await expect(link).toHaveCount(1);
  if (key === 'click') await link.click();
  else if (key === 'Enter') await link.press('Enter');
  else {
    // The cursor stands in the mention itself, so its line shows the plain words.
    await page.locator('.cm-line', { hasText: 'Check with' }).click({ position: { x: 5, y: 8 } });
    for (const step of ['End', 'ArrowLeft', 'ArrowLeft']) await page.keyboard.press(step);
    await expect(link).toHaveCount(0);
    await page.keyboard.press('Control+Enter');
  }
  await expect(page.getByRole('heading', { name: person.name })).toBeVisible();
});
