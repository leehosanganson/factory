import { expect, test } from '@playwright/test';
import { mockTickets, signIn, todoRow, card } from './tickets-mock.js';

// A card's meta row keeps the project name whole: when a due date or the Queued chip leaves no room, the date and
// time wrap to a second line instead of cutting the project to a letter or stranding the face on a line of its own.
const rows = [
  { ...todoRow('due', 'Write release notes for 2.4', { project: 'docs-site', owner: 'bob', owner_name: 'Bob Lee' }), due_date: '2026-12-24' },
  { ...todoRow('queued', 'Speed up the search index rebuild', { status: 'in_progress', project: 'billing-api', agent: 'pi', assigned_agent: 'pi' }), queued: true },
] as never[];

for (const width of [1440, 1100, 900]) {
  test(`card meta keeps the project name and face on one line at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 800 });
    await mockTickets(page, rows);
    await signIn(page, info);
    for (const [id, project] of [['due', 'docs-site'], ['queued', 'billing-api']]) {
      const meta = card(page, id).locator('.ticket-label');
      const name = meta.locator('.ticket-project > span');
      await expect(name).toHaveText(project);
      expect(await name.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
      const face = await meta.locator('.ticket-face').boundingBox();
      const folder = await meta.locator('.ticket-project').boundingBox();
      expect(face && folder && Math.abs((face.y + face.height / 2) - (folder.y + folder.height / 2))).toBeLessThan(4);
    }
  });
}
