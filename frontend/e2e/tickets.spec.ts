import { expect, test } from './fixture.js';
import type { Page } from '@playwright/test';
import { card, lane, lanes, mockTickets, signIn, todoRow } from './tickets-mock.js';

// Plain tickets: a request can wait in Todo with no agent and no run. One Assignee picker, in the composer, on each
// card and on the request page, lists No one, people and agents. Picking an agent starts its work; picking a person
// keeps it a human task. The ticket routes are mocked (tickets-mock.ts); the sign-in is the real runtime.

const composer = (page: Page) => page.getByRole('dialog', { name: 'New request' });
async function openComposer(page: Page) {
  await page.getByRole('button', { name: 'New request' }).and(page.locator('#new-request')).click();
  await expect(composer(page)).toBeVisible();
}
const toast = (page: Page) => page.locator('.action-toast');

for (const [name, viewport] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`tickets on ${name}`, () => {
    test.use({ viewport });

    test('a person picked in the composer adds a ticket to Todo, the first lane', async ({ page }) => {
      const state = await mockTickets(page, []);
      await signIn(page, test.info());
      await expect(lane(page, 'todo')).toHaveCount(0);
      await openComposer(page);
      const dialog = composer(page);
      const picker = dialog.getByRole('button', { name: /^Assignee:/ });
      // An agent is picked at first, so the work starts now as before.
      await expect(picker).toHaveAccessibleName('Assignee: Any agent');
      await expect(dialog.getByRole('button', { name: 'Start', exact: true })).toBeVisible();
      await dialog.getByLabel('Task', { exact: true }).fill('Write the release notes');
      await picker.click();
      const menu = page.getByRole('menu', { name: 'Assignee' });
      await expect(menu.getByRole('group', { name: 'People' }).locator('.assignee-option-name')).toHaveText(['No one', 'Alice Ray', 'Bob Lee']);
      await expect(menu.getByRole('group', { name: 'Agents' }).locator('.assignee-option-name')).toHaveText(['Any agent', 'Codex', 'Claude Code (not ready)']);
      await menu.getByRole('menuitemradio', { name: 'Bob Lee' }).click();
      await expect(menu).toHaveCount(0);
      await expect(picker).toHaveAccessibleName('Assignee: Bob Lee');
      await dialog.getByRole('button', { name: 'Add ticket', exact: true }).click();
      await expect(dialog).toBeHidden();
      expect(state.created).toEqual([{ repository: 'fixture', task: 'Write the release notes', owner: 'bob', start: false }]);
      await expect(lanes(page).first()).toHaveText('Todo');
      const ticket = card(page, 'ticket-1');
      await expect(lane(page, 'todo').locator('[data-thread-id="ticket-1"]')).toBeVisible();
      await expect(ticket.getByRole('button', { name: 'Assignee: Bob Lee' })).toContainText('BL');
      // A ticket has no run, so a card offers no Send back or Stop.
      await expect(ticket.getByRole('button', { name: 'Send back' })).toHaveCount(0);
      await expect(ticket.getByRole('button', { name: 'Stop' })).toHaveCount(0);
    });

    test('No one adds an unassigned ticket; an agent still starts the work', async ({ page }) => {
      const state = await mockTickets(page, []);
      await signIn(page, test.info());
      await openComposer(page);
      const dialog = composer(page);
      await dialog.getByLabel('Task', { exact: true }).fill('Tidy the backlog');
      await dialog.getByRole('button', { name: /^Assignee:/ }).click();
      await page.getByRole('menuitemradio', { name: 'No one' }).click();
      await dialog.getByRole('button', { name: 'Add ticket', exact: true }).click();
      await expect(dialog).toBeHidden();
      expect(state.created[0]).toEqual({ repository: 'fixture', task: 'Tidy the backlog', start: false });
      await expect(card(page, 'ticket-1').getByRole('button', { name: 'Assignee: No one' })).toBeVisible();

      await openComposer(page);
      await dialog.getByLabel('Task', { exact: true }).fill('Fix the footer');
      await dialog.getByRole('button', { name: /^Assignee:/ }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await dialog.getByRole('button', { name: 'Start', exact: true }).click();
      await expect(dialog).toBeHidden();
      expect(state.created[1]).toEqual({ repository: 'fixture', task: 'Fix the footer', agent: 'codex' });
    });

    test('picking an agent on a todo card starts it, moves it to Working, and the toast offers Stop', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-agent', 'Update the onboarding copy')]);
      await signIn(page, test.info());
      const ticket = card(page, 't-agent');
      await expect(lane(page, 'todo').locator('[data-thread-id="t-agent"]')).toBeVisible();
      await ticket.getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await expect(toast(page)).toContainText('Codex started.');
      await expect(lane(page, 'work').locator('[data-thread-id="t-agent"]')).toBeVisible();
      await expect(lane(page, 'todo')).toHaveCount(0);
      await expect(card(page, 't-agent').getByRole('button', { name: 'Assignee: Codex' })).toBeVisible();
      expect(state.agentPuts).toEqual([{ id: 't-agent', agent: 'codex', key: expect.any(String) }]);
      await toast(page).getByRole('button', { name: 'Stop', exact: true }).click();
      await expect.poll(() => state.cancels).toEqual(['job-t-agent']);
    });

    test('picking a person clears the agent first, then sets the owner', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-pinned', 'Plan the offsite', { status: 'in_progress', agent: 'Codex', assigned_agent: 'codex' })]);
      await signIn(page, test.info());
      const ticket = card(page, 't-pinned');
      await ticket.getByRole('button', { name: 'Assignee: Codex' }).click();
      await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
      await expect(toast(page)).toContainText('Assigned to Alice Ray.');
      expect(state.agentPuts.map(({ agent }) => agent)).toEqual(['']);
      expect(state.ownerPuts).toEqual([{ id: 't-pinned', owner: 'alice' }]);
      await expect(ticket.getByRole('button', { name: 'Assignee: Alice Ray' })).toContainText('AR');
    });

    test('a refused agent says why in plain words and leaves the ticket in Todo', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-refused', 'Check the invoices')]);
      state.refuseAgent = { status: 409, code: 'agent_not_ready' };
      await signIn(page, test.info());
      await card(page, 't-refused').getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Any agent' }).click();
      await expect(toast(page)).toContainText('This agent is not ready. Choose another agent.');
      await expect(lane(page, 'todo').locator('[data-thread-id="t-refused"]')).toBeVisible();
      state.refuseAgent = { status: 409, code: 'thread_closed' };
      await card(page, 't-refused').getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await expect(toast(page)).toContainText('This request is already completed.');
      // A not-ready agent cannot be picked on a card.
      await card(page, 't-refused').getByRole('button', { name: 'Assignee: No one' }).click();
      await expect(page.getByRole('menuitemradio', { name: 'Claude Code (not ready)' })).toBeDisabled();
    });

    test('a todo ticket page shows its text and assignee, and Complete finishes it', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-page', 'Book the venue', { task: 'Book the venue\nTwo rooms for Friday.', ...{ owner: 'bob', owner_name: 'Bob Lee' } })]);
      await signIn(page, test.info());
      await page.locator('[data-thread-id="t-page"]').click();
      const review = page.locator('.thread-result');
      await expect(review.getByRole('heading', { name: 'Book the venue' })).toBeVisible();
      await expect(review.locator('.request-context .status')).toHaveText('Todo');
      await expect(review.locator('.ticket-task')).toHaveText('Book the venue\nTwo rooms for Friday.');
      // The assignee sits beside the status, not in a fold.
      await expect(review.locator('.request-context').getByRole('button', { name: 'Assignee: Bob Lee' })).toBeVisible();
      await review.getByRole('button', { name: 'Complete', exact: true }).click();
      await expect.poll(() => state.completes).toEqual(['t-page']);
      await expect(review.locator('.request-context .status')).toHaveText('Done');
      await expect(review.getByRole('button', { name: 'Complete', exact: true })).toHaveCount(0);
    });

    test('picking an agent on the ticket page starts the work there', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-start', 'Draft the survey')]);
      await signIn(page, test.info());
      await page.locator('[data-thread-id="t-start"]').click();
      const review = page.locator('.thread-result');
      await review.getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await expect(review.locator('.request-context .status')).toHaveText('Working');
      await expect(review.getByRole('button', { name: 'Complete', exact: true })).toHaveCount(0);
      expect(state.agentPuts).toEqual([{ id: 't-start', agent: 'codex', key: expect.any(String) }]);
    });
  });
}

test.describe('the Assignee picker with the keyboard', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('arrow keys move, Enter picks, Escape closes and returns focus', async ({ page }) => {
    const state = await mockTickets(page, [todoRow('t-keys', 'Sort the photos')]);
    await signIn(page, test.info());
    const trigger = card(page, 't-keys').getByRole('button', { name: 'Assignee: No one' });
    await trigger.focus();
    await page.keyboard.press('Enter');
    const menu = page.getByRole('menu', { name: 'Assignee' });
    await expect(menu.getByRole('menuitemradio', { name: 'No one' })).toBeFocused();
    await expect(menu.getByRole('menuitemradio', { name: 'No one' })).toHaveAttribute('aria-checked', 'true');
    await page.keyboard.press('Escape');
    await expect(menu).toHaveCount(0);
    await expect(trigger).toBeFocused();
    await page.keyboard.press('ArrowDown');
    await expect(menu.getByRole('menuitemradio', { name: 'No one' })).toBeFocused();
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('ArrowDown');
    await expect(menu.getByRole('menuitemradio', { name: 'Bob Lee' })).toBeFocused();
    // Home and End wrap to the ends; the not-ready agent is skipped.
    await page.keyboard.press('End');
    await expect(menu.getByRole('menuitemradio', { name: 'Codex' })).toBeFocused();
    await page.keyboard.press('ArrowUp');
    await page.keyboard.press('ArrowUp');
    await expect(menu.getByRole('menuitemradio', { name: 'Bob Lee' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(menu).toHaveCount(0);
    await expect(card(page, 't-keys').getByRole('button', { name: 'Assignee: Bob Lee' })).toBeFocused();
    expect(state.ownerPuts).toEqual([{ id: 't-keys', owner: 'bob' }]);
  });
});

test.describe('the Assignee picker on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('opens as a sheet with 44px rows, and the card trigger is 44px', async ({ page }) => {
    await mockTickets(page, [todoRow('t-phone', 'Water the plants')]);
    await signIn(page, test.info());
    const trigger = card(page, 't-phone').getByRole('button', { name: 'Assignee: No one' });
    const box = await trigger.boundingBox();
    // Rounded: layout can land a hair under a whole pixel while the board settles.
    expect(Math.round(box?.height ?? 0)).toBeGreaterThanOrEqual(44);
    expect(Math.round(box?.width ?? 0)).toBeGreaterThanOrEqual(44);
    await trigger.click();
    const sheet = page.getByRole('dialog', { name: 'Assignee' });
    await expect(sheet).toBeVisible();
    await expect(sheet.getByRole('menuitemradio', { name: 'No one' })).toBeFocused();
    for (const item of await sheet.getByRole('menuitemradio').all()) expect(Math.round((await item.boundingBox())?.height ?? 0)).toBeGreaterThanOrEqual(44);
    const sheetBox = (await sheet.boundingBox())!;
    expect(Math.round(sheetBox.y + sheetBox.height)).toBe(844);
    await page.keyboard.press('Escape');
    await expect(sheet).toHaveCount(0);
    await expect(trigger).toBeFocused();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
  });
});
