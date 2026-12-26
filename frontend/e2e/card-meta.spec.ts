import { expect, test, type Locator } from './fixture.js';
import { mockTickets, signIn, todoRow, card } from './tickets-mock.js';

// A card's details stay on one line at every width. When a due date or the Queued chip leaves no room, whole items are
// left out and named in the card's tooltip: a project name shows whole or not at all, never cut.
const rows = [
  { ...todoRow('due', 'Write release notes for 2.4', { project: 'docs-site', owner: 'bob', owner_name: 'Bob Lee' }), due_date: '2026-12-24' },
  { ...todoRow('queued', 'Speed up the search index rebuild', { status: 'in_progress', project: 'billing-api', agent: 'pi', assigned_agent: 'pi' }), queued: true },
  todoRow('plain', 'Audit onboarding emails for tone', { project: 'web-app' }),
  todoRow('closed', 'Remove unused feature flags', { status: 'done', project: 'web-app', agent: 'pi', assigned_agent: 'pi', completed_at: '2026-12-19T09:00:00Z' }),
] as never[];

const middle = async (item: Locator) => {
  const box = await item.boundingBox();
  if (!box) throw new Error('not rendered');
  return box.y + box.height / 2;
};

for (const width of [1440, 1100, 900]) {
  test(`card details stay on one line and never cut the project at ${width}px`, async ({ page }, info) => {
    // The dated card is due today. Past that day it would say more and need more room.
    await page.clock.setFixedTime(new Date('2026-12-24T10:00:00Z'));
    await page.setViewportSize({ width, height: 900 });
    await mockTickets(page, rows);
    await signIn(page, info);
    for (const [id, project] of [['due', 'docs-site'], ['queued', 'billing-api'], ['plain', 'web-app'], ['closed', 'web-app']]) {
      const article = page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');
      const meta = article.locator('.ticket-label');
      const name = article.locator('.card-place .ticket-project');
      // The board may still move between two measurements, so measure again until it rests.
      await expect(async () => {
        const line = await middle(meta);
        for (const part of ['.ticket-progress', '.ticket-due', '.ticket-when']) {
          const item = meta.locator(part);
          if (await item.count() && await item.isVisible()) expect(Math.abs(await middle(item) - line)).toBeLessThan(4);
        }
      }).toPass({ timeout: 5000 });
      if ((await name.boundingBox())!.width > 1) {
        await expect(name).toHaveText(project);
        expect(await name.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
      } else await expect(article.locator('.ticket-open')).toHaveAttribute('title', new RegExp(`Project: ${project}`));
    }
    // A plain card and a dated card always keep what matters most: the project, and the due date.
    await expect(card(page, 'plain').locator('.ticket-project')).toBeVisible();
    await expect(card(page, 'due').locator('.ticket-due')).toBeVisible();
  });
}
