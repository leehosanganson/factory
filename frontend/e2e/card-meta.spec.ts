import { expect, test, type Locator } from '@playwright/test';
import { mockTickets, signIn, todoRow, card } from './tickets-mock.js';

// A card's meta row keeps the project name whole: when a due date or the Queued chip leaves no room, the date and
// time wrap to a second line instead of cutting the project to a letter or stranding the face on a line of its own.
// Plain cards and Done rows keep their meta on one line.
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
  test(`card meta keeps the project name whole and plain meta on one line at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 900 });
    await mockTickets(page, rows);
    await signIn(page, info);
    for (const [id, project] of [['due', 'docs-site'], ['queued', 'billing-api'], ['plain', 'web-app']]) {
      const meta = card(page, id).locator('.ticket-label');
      const name = meta.locator('.ticket-project > span');
      await expect(name).toHaveText(project);
      expect(await name.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
      expect(Math.abs(await middle(meta.locator(':scope > *').first()) - await middle(meta.locator('.ticket-project')))).toBeLessThan(4);
    }
    const plain = card(page, 'plain').locator('.ticket-label');
    expect(Math.abs(await middle(plain.locator('.ticket-when')) - await middle(plain.locator('.ticket-project')))).toBeLessThan(4);
    const due = card(page, 'due').locator('.ticket-label');
    const dueWhen = await middle(due.locator('.ticket-when'));
    expect(Math.abs(await middle(due.locator('.ticket-due')) - dueWhen)).toBeLessThan(4);
    const done = page.locator('.ticket-rows').locator('[data-thread-id="closed"]').locator('xpath=ancestor::article[1]').locator('.ticket-label');
    await expect(done).toBeVisible();
    expect(Math.abs(await middle(done.locator('.ticket-when')) - await middle(done.locator('.ticket-project')))).toBeLessThan(4);
  });
}
