import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { expect } from '@playwright/test';
import { Given, When, Then } from './shared.js';
import { expectSizes } from '../e2e/sizes.js';

Given('the agent updated the trip notes', async ({ factory, paper }) => {
  paper.id = factory.tripNotes();
  const claim = await factory.workerCall('claims', { worker_id: 'computer', boot_id: 'boot-one', claim_id: 'trip', ready_agents: ['claude'], repositories: ['trails'], thread_sessions: true, folder_projects: true, execution_ready: true });
  const { attempt: { job_id, ...identity } } = await claim.json();
  const call = (action: string, body: object) => factory.workerCall(`attempts/${job_id}/${action}`, { ...identity, ...body });
  const { pages } = await (await call('notes', { working: true })).json();
  const id = (title: string) => pages.find((p: { path: string }) => p.path === `pages/${title}.md`).id;
  const text = (words: string) => Buffer.from(words).toString('base64');
  const picture = readFileSync('public/icon-192.png');
  await call('note-result', { picture: { upload: '1'.repeat(32), file: 'lake.png', size: picture.length, sha256: createHash('sha256').update(picture).digest('hex'), offset: 0, data: picture.toString('base64'), done: true } });
  const changes = [
    { operation: 'edit', id: id('Packing list'), text: text('Bring a raincoat and spare socks.') },
    { operation: 'create', path: 'pages/Lake trail.md', text: text('![Trail](lake.png) Follow the shore.') },
    { operation: 'rename', id: id('Campsite'), path: 'pages/Base camp.md' },
    { operation: 'remove', id: id('Bus times') },
  ];
  for (const change of changes) await call('note-result', { change });
  await call('note-result', { changes: changes.length, files: 1 });
  await call('finish', { status: 'succeeded', evidence: { checks: [], limitations: ['Factory did not run checks because this is a notebook.'], reply: 'I updated the packing list and the route.', changes: [
    { path: 'pages/Packing list.md', added: 1, deleted: 1 }, { path: 'pages/Lake trail.md', added: 1, deleted: 0 },
    { path: 'pages/Base camp.md', added: 1, deleted: 0 }, { path: 'pages/Campsite.md', added: 0, deleted: 1 }, { path: 'pages/Bus times.md', added: 0, deleted: 1 },
  ] } });
  factory.tripNotes(true);
});

When('I open the trip review', async ({ page, paper }) => {
  await page.evaluate(id => { location.hash = '#request/' + id; }, paper.id);
  const notes = page.getByRole('list', { name: 'Changed notes' });
  await expect(notes.getByText('Renamed from Campsite')).toBeVisible();
  await expect(notes.getByRole('img', { name: 'Trail' })).toHaveJSProperty('naturalWidth', 192);
  await expectSizes(notes.getByText('4 changes'), { height: 20, width: page.viewportSize()!.width < 600 ? 76 : 74 });
  const button = (name: string) => page.getByRole('button', { name, exact: true }).first();
  await expect(button('Confirm')).toBeDisabled();
  await expect(button('Remove')).toHaveAttribute('aria-pressed', 'true');
  const phone = page.viewportSize()!.width < 600;
  for (const [name, computer, mobile] of [['Accept all', 95, 100], ['Choose version for Packing list', 134, 137], ['Keep', 60, 63], ['Drop', 57, 58], ['Remove', 80, 87], ['Keep note', 95, 96], ['Confirm', 81, 186]] as const) {
    await expectSizes(button(name), { width: phone ? mobile : computer, height: phone ? 44 : 30, radius: 7, text: phone ? 15 : 14 });
  }
  // The icon says new or removed; the words of a whole note stay plain.
  for (const words of ['Follow the shore.', 'Last bus at 6 pm.']) await expect(notes.locator('.review-text', { hasText: words })).toHaveCSS('text-decoration-line', 'none');
  await notes.evaluate(el => el.scrollIntoView({ block: 'start' }));
});
When('I keep the note about bus times', async ({ page }) => {
  const keep = page.getByRole('button', { name: 'Keep note' });
  await keep.click();
  await expectSizes(keep, { width: page.viewportSize()!.width < 600 ? 101 : 96 });
});
When('I compare the packing lists', async ({ page }) => {
  await page.getByRole('button', { name: 'Choose version' }).click();
  await expect(page.getByText('Bring a raincoat and gloves.')).toBeVisible();
  await expect(page.getByRole('radio', { checked: true })).toHaveCount(0);
  await expectSizes(page.locator('.note-version strong').first(), { text: 14 });
  await page.locator('.review-pages').evaluate(el => el.scrollIntoView({ block: 'start' }));
});
When('I choose the agent’s version', async ({ page }) => {
  await page.getByRole('radio', { name: /’s version/ }).check();
  await expect(page.getByRole('button', { name: 'Confirm' })).toBeEnabled();
});
When('the Controller restarts during review', async ({ factory }) => factory.restartController());
Then('I confirm and the notes are saved', async ({ page, factory }) => {
  await page.getByRole('button', { name: 'Confirm' }).click();
  await expect(page.getByText('Notes saved', { exact: true })).toBeVisible();
  for (const [name, expected] of [['Packing list', 'Bring a raincoat and spare socks.'], ['Bus times', 'Last bus at 6 pm.'], ['Base camp', 'Camp by the lake.'], ['Lake trail', '![Trail](lake.png) Follow the shore.']]) {
    const response = await page.request.get(factory.url + '/ui/api/v1/folder/notebooks/trails/pages/' + encodeURIComponent(name + '.md'));
    expect((await response.json()).content).toBe(expected);
  }
  await page.reload();
  await expect(page.getByText('Notes saved', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Confirm' })).toHaveCount(0);
  await expect(page.getByText('No pages changed.')).toHaveCount(0);
  await expect(page.locator('.status-chip', { hasText: 'Done' }).first()).toBeVisible();
  const made = page.getByRole('region', { name: /^Changed/ });
  for (const name of ['Packing list', 'Lake trail', 'Base camp']) await expect(made.getByText(name, { exact: true })).toBeVisible();
  await expect(made.getByText('Bus times')).toHaveCount(0);
});
