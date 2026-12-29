import { expect, test } from './fixture.js';
import { minimumButtonSize } from './controls.js';
import type { Page } from '@playwright/test';
import { card, lane, lanes, mockTickets, signIn, todoRow, type Ticketing } from './tickets-mock.js';
import { openBoardFilters, visitPage } from './navigation.js';
import { colour } from './colours.js';

// Plain tickets: a request can wait in Todo with no agent and no run. One Assignee picker, in the composer, on each
// card and on the request page, lists No one, people and agents. Assigning an existing ticket starts work; picking a person
// keeps it a human task. The ticket routes are mocked (tickets-mock.ts); the sign-in is the real runtime.

const composer = (page: Page) => page.getByRole('dialog', { name: 'New ticket' });
async function openComposer(page: Page) {
  await page.getByRole('button', { name: 'New ticket' }).and(page.locator('#new-request')).click();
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
      // With an agent picked, Start now is the main action.
      await expect(picker).toHaveAccessibleName('Assignee: Any agent');
      await expect(dialog.getByRole('button', { name: 'Start now', exact: true })).toBeVisible();
      await dialog.getByLabel('Ticket title', { exact: true }).fill('Write the release notes');
      await picker.click();
      const menu = page.getByRole('menu', { name: 'Assignee' });
      await expect(menu.getByRole('group', { name: 'People' }).locator('.assignee-option-name')).toHaveText(['No one', 'Alice Ray', 'Bob Lee']);
      await expect(menu.getByRole('group', { name: 'Agents' }).locator('.assignee-option-name')).toHaveText(['Any agent', 'Codex', 'Claude Code (not ready)']);
      await menu.getByRole('menuitemradio', { name: 'Bob Lee' }).click();
      await expect(menu).toHaveCount(0);
      await expect(picker).toHaveAccessibleName('Assignee: Bob Lee');
      await dialog.getByRole('button', { name: 'Add to Todo', exact: true }).click();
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

    test('No one removes the pin but keeps the name on the latest run', async ({ page }, info) => {
      const state = await mockTickets(page, [todoRow('recent', 'Edit the plan', { status: 'done', assigned_agent: 'claude', agent: 'codex' })]);
      await signIn(page, info);
      const picker = card(page, 'recent').locator('.assignee-trigger');
      await expect(picker).toHaveAccessibleName(/Assignee: Claude Code/);
      await picker.click();
      await page.getByRole('menuitemradio', { name: 'No one' }).click();
      await expect(picker).toHaveAccessibleName('Assignee: Codex, waiting for you');
      expect(state.agentPuts.map(write => write.agent)).toEqual(['']);
    });

    test('No one adds an unassigned ticket; an agent still starts the work', async ({ page }) => {
      const state = await mockTickets(page, []);
      await signIn(page, test.info());
      await openComposer(page);
      const dialog = composer(page);
      await dialog.getByLabel('Ticket title', { exact: true }).fill('Tidy the backlog');
      await dialog.getByRole('button', { name: /^Assignee:/ }).click();
      await page.getByRole('menuitemradio', { name: 'No one' }).click();
      await dialog.getByRole('button', { name: 'Add to Todo', exact: true }).click();
      await expect(dialog).toBeHidden();
      expect(state.created[0]).toEqual({ repository: 'fixture', task: 'Tidy the backlog', start: false });
      await expect(card(page, 'ticket-1').getByRole('button', { name: 'Assignee: No one' }).locator('svg')).toBeVisible();

      await openComposer(page);
      await dialog.getByLabel('Ticket title', { exact: true }).fill('Fix the footer');
      await dialog.getByRole('button', { name: /^Assignee:/ }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await dialog.getByRole('button', { name: 'Start now', exact: true }).click();
      await expect(dialog).toBeHidden();
      expect(state.created[1]).toEqual({ repository: 'fixture', task: 'Fix the footer', agent: 'codex' });
    });

    test('picking an agent on a todo card starts it, moves it to Working, and Stop is on the card', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-agent', 'Update the onboarding copy')]);
      // Keep the list refresh pending so only the older assignment response (no state) can move the card.
      let release = () => {};
      const refresh = new Promise<void>(resolve => { release = resolve; });
      await page.route('**/ui/api/v1/threads?limit=50', async route => {
        if (state.agentPuts.length) await refresh;
        await route.fulfill({ json: { threads: state.rows.map(row => ({ ...row, state: row.status === 'todo' ? 'todo' : 'working' })) } });
      });
      await signIn(page, test.info());
      const ticket = card(page, 't-agent');
      await expect(lane(page, 'todo').locator('[data-thread-id="t-agent"]')).toBeVisible();
      await ticket.getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      // The banner names the ticket that started.
      await expect(toast(page).locator('[data-outcome]')).toHaveText('Codex started on “Update the onboarding copy”.');
      await expect(lane(page, 'work').locator('[data-thread-id="t-agent"]')).toBeVisible();
      release();
      await expect(lane(page, 'todo').locator('.request-card')).toHaveCount(0);
      await expect(card(page, 't-agent').getByRole('button', { name: 'Assignee: Codex' })).toBeVisible();
      expect(state.agentPuts).toEqual([{ id: 't-agent', agent: 'codex', key: expect.any(String) }]);
      // Stop has one place: the card, beside the work it stops. The toast only says what happened.
      await expect(toast(page).getByRole('button')).toHaveCount(0);
      const stop = card(page, 't-agent').getByRole('button', { name: 'Stop: Codex started on “Update the onboarding copy”' });
      await expect(stop).toBeVisible();
      await card(page, 't-agent').hover();
      await expect(card(page, 't-agent').getByRole('button', { name: 'Stop', exact: true })).toHaveCount(0);
      await stop.click();
      await expect.poll(() => state.cancels).toEqual(['job-t-agent']);
    });

    test('Stop for work an assignment started stays in view, even when the card moves lanes', async ({ page }) => {
      const tasks = ['Update the onboarding copy', 'Plan the offsite', 'Water the plants', 'Fix the footer', 'Tidy the backlog', 'Write the release notes', 'Check the invoices', 'Book the venue'];
      const state = await mockTickets(page, tasks.map((task, index) => todoRow(`t-${index}`, task)));
      await signIn(page, test.info());
      const target = card(page, 't-6');
      await target.scrollIntoViewIfNeeded();
      await target.getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await expect(lane(page, 'work').locator('[data-thread-id="t-6"]')).toBeVisible();
      const stop = card(page, 't-6').getByRole('button', { name: 'Stop: Codex started on “Check the invoices”' });
      await expect(stop).toBeInViewport({ ratio: 1 });
      // On a phone it also clears the bottom bar.
      const bar = page.getByRole('navigation', { name: 'Quick navigation' });
      if (await bar.count()) expect((await stop.boundingBox())!.y + (await stop.boundingBox())!.height).toBeLessThanOrEqual((await bar.boundingBox())!.y);
      state.rows[6].status = 'done';
      await expect(lane(page, 'finished').locator('[data-thread-id="t-6"]')).toBeVisible({ timeout: 12000 });
      await expect(stop).toHaveCount(0);
    });

    test('the started banner ends when another request or the composer opens, and Stop stays on the card', async ({ page }) => {
      await mockTickets(page, [todoRow('t-first', 'Update the onboarding copy'), todoRow('t-second', 'Plan the offsite'), todoRow('t-other', 'Water the plants')]);
      await signIn(page, test.info());
      await card(page, 't-first').getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await expect(toast(page)).toContainText('Codex started on “Update the onboarding copy”.');
      await openComposer(page);
      await expect(toast(page)).toHaveCount(0);
      await composer(page).getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect(composer(page)).toBeHidden();
      await expect(card(page, 't-first').getByRole('button', { name: 'Stop: Codex started on “Update the onboarding copy”' })).toBeVisible();

      await card(page, 't-second').getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await expect(toast(page)).toContainText('Codex started on “Plan the offsite”.');
      await page.locator('[data-thread-id="t-other"]').click();
      await expect(page.locator('.thread-result').getByRole('heading', { name: 'Water the plants' })).toBeVisible();
      await expect(toast(page)).toHaveCount(0);
      await expect(card(page, 't-second').getByRole('button', { name: /^Stop: Codex started on/ })).toBeVisible();
    });

    test('the assignee sheet slides without changing its rows\' size, and not at all with reduced motion', async ({ page }) => {
      test.skip(name !== 'phone', 'The picker is a sheet on a phone only.');
      await page.emulateMedia({ reducedMotion: 'no-preference' });
      await mockTickets(page, [todoRow('t-sheet', 'Plan the offsite')]);
      await signIn(page, test.info());
      const picker = card(page, 't-sheet').getByRole('button', { name: 'Assignee: No one' });
      await picker.click();
      const sheet = page.locator('.assignee-sheet[open]');
      await expect(sheet).toBeVisible();
      // Seek the slide to several points: each row keeps whole pixels and its 44px target throughout.
      const sizes = await sheet.evaluate((element) => {
        const [animation] = element.getAnimations();
        animation.pause();
        return [20, 60, 100, 140].flatMap((time) => {
          animation.currentTime = time;
          return [...element.querySelectorAll('.assignee-option')].map((option) => option.getBoundingClientRect().height);
        });
      });
      expect(sizes.length).toBeGreaterThan(0);
      for (const size of sizes) {
        expect(size).toBe(Math.round(size));
        expect(size).toBeGreaterThanOrEqual(44);
      }
      await page.keyboard.press('Escape');
      await expect(sheet).toHaveCount(0);
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await picker.click();
      await expect(sheet).toHaveCSS('animation-name', 'none');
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
      const picker = ticket.getByRole('button', { name: 'Assignee: Codex, reviewer Alice Ray (you)', exact: true });
      await expect(picker).toContainText('CO');
      await picker.click();
      await expect(page.getByRole('menuitemradio', { name: 'Alice Ray' })).toHaveAttribute('aria-checked', 'true');
      await expect(page.getByRole('menuitemradio', { name: 'Codex' })).toHaveAttribute('aria-checked', 'false');
    });

    test('a refused agent says why in plain words and leaves the ticket in Todo', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-refused', 'Check the invoices')]);
      await signIn(page, test.info());
      const refusals: [Ticketing['refuse'], string, string][] = [
        [() => ({ status: 409, code: 'agent_not_ready' }), 'Any agent', 'This agent is not ready. Choose another agent.'],
        [() => ({ status: 409, code: 'thread_closed' }), 'Codex', 'This ticket is already completed.'],
        [() => ({ status: 400, code: 'invalid_request' }), 'Codex', 'That agent is not available. Choose another.'],
        [() => ({ status: 404, code: 'not_found' }), 'Codex', 'This ticket is not available.'],
        [() => 'abort', 'Codex', 'The assignee was not saved. Check your connection, then try again.'],
      ];
      for (const [refuse, agent, words] of refusals) {
        state.refuse = refuse;
        await card(page, 't-refused').getByRole('button', { name: 'Assignee: No one' }).click();
        await page.getByRole('menuitemradio', { name: agent }).click();
        await expect(toast(page).locator('[data-outcome]')).toHaveText(words);
        await expect(toast(page)).toHaveAttribute('data-toast', 'error');
        await expect(lane(page, 'todo').locator('[data-thread-id="t-refused"]')).toBeVisible();
      }
      // A known agent can take a ticket while it waits for its Worker.
      state.refuse = undefined;
      await card(page, 't-refused').getByRole('button', { name: 'Assignee: No one' }).click();
      await page.getByRole('menuitemradio', { name: 'Claude Code (not ready)' }).click();
      await expect.poll(() => state.agentPuts.at(-1)?.agent).toBe('claude');
    });

    test('a todo ticket page shows its text and assignee, and Complete finishes it', async ({ page }) => {
      const state = await mockTickets(page, [todoRow('t-page', 'Book the venue', { task: 'Book the venue\nTwo rooms for Friday.', ...{ owner: 'bob', owner_name: 'Bob Lee' } })]);
      await signIn(page, test.info());
      await page.locator('[data-thread-id="t-page"]').click();
      const review = page.locator('.thread-result');
      await expect(review.getByRole('heading', { name: 'Book the venue' })).toBeVisible();
      await expect(review.locator('.request-context .status')).toHaveText('Todo');
      await expect(review.locator('.ticket-task')).toHaveText('Two rooms for Friday.');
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
      const search = page.getByRole('searchbox', { name: 'Find people or agents' });
      await expect(page.getByRole('group', { name: 'People', exact: true })).toBeInViewport();
      await expect(page.getByRole('group', { name: 'Agents', exact: true })).toBeInViewport();
      await search.fill('not a match');
      await expect(page.getByText('No matches', { exact: true })).toBeVisible();
      await expect(page.locator('[data-announcer="polite"]')).toContainText('No matches');
      await search.fill('cod');
      await expect(page.getByRole('menuitemradio', { name: 'Bob Lee' })).toHaveCount(0);
      await page.getByRole('menuitemradio', { name: 'Codex' }).click();
      await expect(review.locator('.request-context .status')).toHaveText('Working');
      await expect(review.getByRole('button', { name: 'Complete', exact: true })).toHaveCount(0);
      expect(state.agentPuts).toEqual([{ id: 't-start', agent: 'codex', key: expect.any(String) }]);
    });
  });
}

// A running request whose agent works for Bob, who reviews its work.
const pinned = () => todoRow('t-pinned', 'Plan the offsite', { status: 'in_progress', agent: 'Codex', assigned_agent: 'codex', owner: 'bob', owner_name: 'Bob Lee' });
const pinnedCard = (page: Page) => card(page, 't-pinned');

test.describe('a person pick is all or nothing', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('when the owner write fails after the agent was cleared, the agent comes back and nothing changed', async ({ page }) => {
    const state = await mockTickets(page, [pinned()]);
    state.refuse = (write) => write === 'owner' ? { status: 500, code: 'internal' } : undefined;
    await signIn(page, test.info());
    await pinnedCard(page).getByRole('button', { name: 'Assignee: Codex' }).click();
    await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
    await expect(toast(page).locator('[data-outcome]')).toHaveText('Alice Ray was not set as assignee. Nothing changed.');
    await expect(toast(page)).toHaveAttribute('data-toast', 'error');
    expect(state.agentPuts.map(({ agent }) => agent)).toEqual(['', 'codex']);
    expect(state.agentPuts.at(-1)?.start).toBe(false);
    expect(state.ownerPuts.map(({ owner }) => owner)).toEqual(['alice']);
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Bob Lee', exact: true })).toBeVisible();
  });

  test('when putting the agent back fails too, the message says exactly what was saved', async ({ page }) => {
    const state = await mockTickets(page, [pinned()]);
    state.refuse = (write, value) => write === 'owner' || value === 'codex' ? { status: 500, code: 'internal' } : undefined;
    await signIn(page, test.info());
    await pinnedCard(page).getByRole('button', { name: 'Assignee: Codex' }).click();
    await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
    await expect(toast(page).locator('[data-outcome]')).toHaveText('Codex was removed, but Alice Ray was not set as assignee.');
    // Clearing the pin does not hide the running agent or change its reviewer.
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Bob Lee', exact: true })).toBeVisible();
  });

  test('Undo takes back exactly the saved change, and says when the ticket changed since', async ({ page }) => {
    const row = todoRow('t-open', 'Order the badges');
    await mockTickets(page, [row]);
    const answer = (owner: string, owner_name: string, earlier: unknown, revision?: number) => {
      Object.assign(row, { owner, owner_name });
      return { json: { id: 't-open', owner, owner_name, owner_mine: false, revision, earlier } };
    };
    const sent: { body: unknown; match?: string }[] = [];
    let conflict = true;
    await page.route('**/ui/api/v1/threads/t-open/owner', async (route) => {
      const match = route.request().headers()['if-match'];
      sent.push({ body: route.request().postDataJSON(), match });
      if (!match) return route.fulfill(answer('bob', 'Bob Lee', { owner: '', chosen: false }, 1766000000000001));
      if (conflict) return route.fulfill({ status: 409, json: { error: { code: 'revision_conflict', message: 'Refused.' } } });
      return route.fulfill(answer('', '', { owner: 'bob', chosen: true }));
    });
    await signIn(page, test.info());
    const ticket = card(page, 't-open');
    await ticket.getByRole('button', { name: 'Assignee: No one' }).click();
    await page.getByRole('menuitemradio', { name: 'Bob Lee' }).click();
    await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(toast(page).locator('[data-outcome]')).toHaveText('Not undone. This ticket has changed.');
    await expect(ticket.getByRole('button', { name: 'Assignee: Bob Lee, waiting for them', exact: true })).toBeVisible();
    conflict = false;
    await ticket.getByRole('button', { name: 'Undo: Assigned to Bob Lee' }).click();
    await expect(ticket.getByRole('button', { name: 'Assignee: No one', exact: true })).toBeVisible();
    const back = { body: { owner: '', chosen: false }, match: '"1766000000000001"' };
    expect(sent).toEqual([{ body: { owner: 'bob' }, match: undefined }, back, back]);
  });

  test('Undo of a person pick sets the owner back, then the agent', async ({ page }) => {
    const state = await mockTickets(page, [pinned()]);
    await signIn(page, test.info());
    await pinnedCard(page).getByRole('button', { name: 'Assignee: Codex' }).click();
    await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Alice Ray (you)', exact: true })).toBeVisible();
    await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Bob Lee', exact: true })).toBeVisible();
    expect(state.ownerPuts.map(({ owner }) => owner)).toEqual(['alice', 'bob']);
    expect(state.agentPuts.map(({ agent }) => agent)).toEqual(['', 'codex']);
    expect(state.agentPuts.at(-1)?.start).toBe(false);
  });

  test('an Undo that fails partway takes back its own first step and says nothing changed', async ({ page }) => {
    const state = await mockTickets(page, [pinned()]);
    await signIn(page, test.info());
    await pinnedCard(page).getByRole('button', { name: 'Assignee: Codex' }).click();
    await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Alice Ray (you)', exact: true })).toBeVisible();
    state.refuse = (write, value) => write === 'agent' && value === 'codex' ? { status: 500, code: 'internal' } : undefined;
    await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(toast(page).locator('[data-outcome]')).toHaveText('Not undone. Codex was not set again. Nothing changed.');
    expect(state.ownerPuts.map(({ owner }) => owner)).toEqual(['alice', 'bob', 'alice']);
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Alice Ray (you)', exact: true })).toBeVisible();
    // Undo is still on the card, to try again.
    await expect(pinnedCard(page).getByRole('button', { name: 'Undo: Assigned to Alice Ray' })).toBeVisible();
  });

  test('an Undo whose own take-back fails says exactly what was saved', async ({ page }) => {
    const state = await mockTickets(page, [pinned()]);
    await signIn(page, test.info());
    await pinnedCard(page).getByRole('button', { name: 'Assignee: Codex' }).click();
    await page.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Alice Ray (you)', exact: true })).toBeVisible();
    state.refuse = (write, value) => (write === 'agent' && value === 'codex') || (write === 'owner' && value === 'alice') ? { status: 500, code: 'internal' } : undefined;
    await toast(page).getByRole('button', { name: 'Undo', exact: true }).click();
    await expect(toast(page).locator('[data-outcome]')).toHaveText('Bob Lee is the owner again, but Codex was not set again.');
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Bob Lee', exact: true })).toBeVisible();
  });
});

test.describe('the reviewer of an agent\'s work', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('a running request shows its agent and its reviewer, and the Reviewer changes without the agent', async ({ page }) => {
    const state = await mockTickets(page, [pinned()]);
    await signIn(page, test.info());
    // The card shows the agent's tile and names the reviewer.
    const trigger = pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Bob Lee', exact: true });
    await expect(trigger).toHaveAttribute('title', 'Assignee: Codex, reviewer Bob Lee');
    await page.locator('[data-thread-id="t-pinned"]').click();
    const context = page.locator('.thread-result .request-context');
    await expect(context.getByRole('button', { name: 'Assignee: Codex', exact: true })).toBeVisible();
    const details = page.locator('.request-details');
    await details.locator('summary').press('Enter');
    const reviewer = details.getByRole('button', { name: 'Reviewer: Bob Lee', exact: true });
    await expect(reviewer).toBeVisible();
    await reviewer.click();
    const menu = page.getByRole('menu', { name: 'Reviewer' });
    // People only: an agent never approves.
    await expect(menu.locator('.assignee-option-name')).toHaveText(['No one', 'Alice Ray', 'Bob Lee']);
    await menu.getByRole('menuitemradio', { name: 'Alice Ray' }).click();
    await expect(toast(page)).toContainText('Reviewer: Alice Ray.');
    await expect(details.getByRole('button', { name: 'Reviewer: Alice Ray', exact: true })).toBeVisible();
    await expect(context.getByRole('button', { name: 'Assignee: Codex', exact: true })).toBeVisible();
    expect(state.ownerPuts).toEqual([{ id: 't-pinned', owner: 'alice' }]);
    expect(state.agentPuts).toEqual([]);
    await expect(pinnedCard(page).getByRole('button', { name: 'Assignee: Codex, reviewer Alice Ray (you)', exact: true })).toBeVisible();
  });
});

test.describe('a todo request on other screens', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  test('goals, Everyone, the inbox and search show it as Todo', async ({ page }) => {
    const errors: string[] = [];
    page.on('pageerror', (error) => errors.push(error.message));
    const at = '2026-12-19T09:00:00Z';
    await mockTickets(page, [todoRow('t-mine', 'Order the new badges')]);
    const goal = { id: 'goal-badges', project: 'fixture', name: 'Badges', description: '', closed: false, can_edit: true, created_at: at, updated_at: at };
    const progress = { total: 1, done: 0, in_progress: 0, needs_attention: 0 };
    await page.route('**/ui/api/v1/goals**', (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      if (new URL(route.request().url()).pathname.endsWith('/goals')) return route.fulfill({ json: { goals: [{ ...goal, progress }] } });
      return route.fulfill({ json: { goal, progress, requests: [{ id: 't-mine', title: 'Order the new badges', status: 'todo', mine: true, created_at: at, updated_at: at }], pull_requests: [] } });
    });
    await page.route('**/ui/api/v1/threads?scope=project*', (route) => route.fulfill({ json: {
      threads: [{ id: 't-team', title: 'Paint the meeting room', status: 'todo', job_ids: [], mine: false, project: 'fixture', created_at: at, updated_at: at }], has_more: false,
    } }));
    await page.route('**/ui/api/v1/notifications?limit=50', (route) => route.fulfill({ json: { notifications: [{ id: 1, thread_id: 't-mine', status: 'todo', created_at: at }] } }));
    await signIn(page, test.info());

    // The inbox row and the board search.
    await visitPage(page, 'Inbox');
    await expect(page.locator('.notification-list .notice-row .row-mark')).toHaveAttribute('aria-label', 'Todo');
    await visitPage(page, 'Board');
    await openBoardFilters(page);
    await page.getByRole('searchbox', { name: 'Search tickets' }).fill('badges');
    await expect(lane(page, 'todo').locator('[data-thread-id="t-mine"]')).toBeVisible();
    await page.getByRole('searchbox', { name: 'Search tickets' }).fill('');

    await page.getByRole('button', { name: 'Everyone', exact: true }).click();
    await expect(lane(page, 'todo').locator('[data-thread-id="t-team"]')).toBeVisible();

    await visitPage(page, 'Goals');
    await page.getByRole('link', { name: 'Badges', exact: true }).click();
    await expect(page.locator('.goal-requests li')).toHaveText([/^Order the new badges, \S.*, Todo$/]);
    expect(errors).toEqual([]);
  });
});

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
    // The last agent can take work even while offline.
    await page.keyboard.press('End');
    await expect(menu.getByRole('menuitemradio', { name: 'Claude Code (not ready)' })).toBeFocused();
    await page.keyboard.press('ArrowUp');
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
    await mockTickets(page, [todoRow('t-phone', 'Water the plants'), todoRow('t-person', 'Feed the cat', { owner: 'bob', owner_name: 'Bob Lee' }), pinned()]);
    await signIn(page, test.info());
    const trigger = card(page, 't-phone').getByRole('button', { name: 'Assignee: No one' });
    // Every card trigger, whatever its glyph, is a 44px target.
    for (const each of [trigger, card(page, 't-person').getByRole('button', { name: 'Assignee: Bob Lee' }), pinnedCard(page).getByRole('button', { name: /^Assignee: Codex/ })]) {
      const box = await each.boundingBox();
      // Rounded: layout can land a hair under a whole pixel while the board settles.
      expect(Math.round(box?.height ?? 0)).toBeGreaterThanOrEqual(44);
      expect(Math.round(box?.width ?? 0)).toBeGreaterThanOrEqual(44);
    }
    // No one yet is an empty place where a face would stand, with its name in the tooltip.
    await expect(trigger).toHaveText('');
    await expect(trigger.locator('svg')).toBeVisible();
    await expect(trigger).toHaveAttribute('title', 'Assignee: No one');
    await trigger.click();
    const sheet = page.getByRole('dialog', { name: 'Assignee' });
    await expect(sheet).toBeVisible();
    await expect(sheet.getByRole('menuitemradio', { name: 'No one' })).toBeFocused();
    for (const item of await sheet.getByRole('menuitemradio').all()) expect(Math.round((await item.boundingBox())?.height ?? 0)).toBeGreaterThanOrEqual(44);
    // The sheet has finished its slide before it is measured against the bottom edge.
    await expect.poll(() => sheet.evaluate((element) => element.getAnimations().length)).toBe(0);
    const sheetBox = (await sheet.boundingBox())!;
    expect(Math.round(sheetBox.y + sheetBox.height)).toBe(844);
    await page.keyboard.press('Escape');
    await expect(sheet).toHaveCount(0);
    await expect(trigger).toBeFocused();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
  });
});

// Board density: a card is two lines (the title, then one meta row), faces carry two distinct letters that fit,
// the way a request goes shows only on an empty board, and desktop card tools are 32px targets.
const denseRows = () => [
  todoRow('d-mira', 'Rename billing environment variables', { owner: 'mira', owner_name: 'Mira Chen', project: 'billing-api' }),
  todoRow('d-codex', 'Add CSV export to the invoices page', { status: 'in_progress', assigned_agent: 'codex', agent: 'Codex', project: 'web-app' }),
  todoRow('d-claude', 'Migrate the docs site to the new theme', { status: 'in_progress', assigned_agent: 'claude', agent: 'Claude Code', project: 'docs-site' }),
];
for (const [name, viewport] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`board density on ${name}`, () => {
    test.use({ viewport });

    test('cards have a project, a title and one meta row, faces are distinct and fit, and the empty picture is left out', async ({ page }) => {
      await mockTickets(page, denseRows());
      await page.route('**/ui/api/v1/people', (route) => route.fulfill({ json: { people: [{ id: 'alice', name: 'Alice Ray' }, { id: 'mira', name: 'Mira Chen' }] } }));
      await signIn(page, test.info());
      await expect(card(page, 'd-claude')).toBeVisible();
      await expect(page.locator('.empty-requests')).toHaveCount(0);
      for (const id of ['d-mira', 'd-codex', 'd-claude']) {
        const ticket = card(page, id);
        const title = (await ticket.locator('.ticket-open').boundingBox())!;
        const parts = [ticket.locator('.ticket-face').first(), ticket.locator('.card-place')];
        const boxes = await Promise.all(parts.map(async (part) => (await part.boundingBox())!));
        const middles = boxes.map((box) => box.y + box.height / 2);
        await expect(ticket.locator('.card-place .ticket-project')).not.toBeEmpty();
        expect(boxes[1].width).toBeGreaterThan(1);
        expect(Math.max(...middles) - Math.min(...middles)).toBeLessThanOrEqual(3);
        for (const box of boxes) expect(box.y).toBeGreaterThanOrEqual(title.y + title.height - 1);
        await expect(ticket.locator('.ticket-people')).toHaveCount(0);
        const height = (await ticket.boundingBox())!.height;
        // A project, a title of at most two lines and one meta row.
        expect(height).toBeLessThanOrEqual(name === 'phone' ? 96 : 104);
      }
      const faces = { 'd-mira': 'Mira Chen', 'd-codex': 'Codex', 'd-claude': 'Claude Code' };
      for (const [id, who] of Object.entries(faces)) {
        const face = card(page, id).locator('.ticket-face').first();
        await expect(face).toHaveAttribute('title', who);
        if (id === 'd-mira') await expect(face).toHaveText('MC');
        else {
          await expect(face).toHaveAttribute('data-kind', 'agent');
          await expect(face).toHaveText(id === 'd-codex' ? 'CO' : 'CC');
        }
        expect(await face.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
      }
      if (name === 'desktop') {
        await card(page, 'd-codex').hover();
        const tools = card(page, 'd-codex').locator('.card-tools .icon-action');
        await expect(tools.first()).toBeVisible();
        const minimum = await minimumButtonSize(page);
        for (const tool of await tools.all()) {
          const box = (await tool.boundingBox())!;
          expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(minimum);
          expect((await tool.locator('svg').boundingBox())!.width).toBe(16);
        }
      }
    });

    test('an empty board shows the way a request goes and offers a primary New ticket', async ({ page }) => {
      await mockTickets(page, []);
      await signIn(page, test.info());
      const empty = page.locator('.empty-requests');
      await expect(empty.getByRole('listitem')).toHaveCount(4);
      await expect(page.locator('[data-page="requests"] .page-subtitle')).toHaveCount(0);
      const start = empty.getByRole('button', { name: 'New ticket' });
      await expect(start).not.toHaveClass(/secondary/);
      // The primary fill, as on the sidebar's New request, without the pointer on it.
      await page.mouse.move(0, 0);
      await expect(start).toHaveCSS('background-color', await colour(page, 'action'));
    });
  });
}

test.describe('the Needs you shortcut on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('shows the words Needs you and the count', async ({ page }) => {
    const todos = Array.from({ length: 16 }, (_, index) => todoRow(`n-todo-${index}`, `Todo task ${index}`));
    await mockTickets(page, [...todos, todoRow('n-ask', 'Pick a colour', { status: 'needs_answer', assigned_agent: 'codex', agent: 'Codex' })]);
    await signIn(page, test.info());
    await expect(page.locator('[data-thread-id="n-ask"]')).toBeAttached();
    await expect(page.locator('.answer-jump')).toBeHidden();
    await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
    const jump = page.getByRole('button', { name: '1 ticket needs you', exact: true });
    await expect(jump).toBeVisible();
    await expect(jump).toHaveText(/Needs you\s*1/);
    expect((await jump.locator('.jump-short').boundingBox())!.width).toBeGreaterThan(20);
  });
});

// On a computer the card's action tray shows on hover and on keyboard focus. It must not cover the card's title, nor
// the project of the card above it in the lane.
test.describe('card tools on desktop', () => {
  test.use({ viewport: { width: 1440, height: 900 } });

  const textBoxes = (target: import('@playwright/test').Locator) => target.evaluateAll((elements) => elements.flatMap((element) => {
    const range = document.createRange();
    range.selectNodeContents(element);
    return Array.from(range.getClientRects(), ({ x, y, width, height }) => ({ x, y, width, height }));
  }));
  type Box = { x: number; y: number; width: number; height: number };
  const overlaps = (a: Box, b: Box) => a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;

  test('leave the title and the card above readable on hover and on keyboard focus', async ({ page }) => {
    const working = { status: 'in_progress', assigned_agent: 'codex', agent: 'Codex', project: 'web-app' };
    // Four lanes make the cards as narrow as on a busy board, so a long title reaches the tray's corner.
    await mockTickets(page, [
      todoRow('w-todo', 'Write release notes for 2.4'),
      todoRow('w-ask', 'Pick a colour', { ...working, status: 'needs_answer' }),
      todoRow('w-review', 'Fix broken links', { ...working, status: 'done' }),
      todoRow('w-upper', 'Add a dark theme to the settings page', working),
      todoRow('w-lower', 'Migrate the login form to the new form library', working),
    ]);
    await signIn(page, test.info());
    const upper = card(page, 'w-upper');
    const lower = card(page, 'w-lower');
    await expect(lower).toBeVisible();
    // Both cards sit in one lane, one above the other.
    expect((await lower.boundingBox())!.y).toBeGreaterThan((await upper.boundingBox())!.y);
    expect((await lower.boundingBox())!.width).toBeLessThan(320);
    const check = async (ticket: typeof lower, above?: typeof upper) => {
      const tools = ticket.locator('.card-tools');
      await expect(tools).toBeVisible();
      const box = (await tools.boundingBox())!;
      const title = await textBoxes(ticket.locator('.ticket-open > span'));
      expect(title.length).toBeGreaterThan(0);
      for (const line of title) expect(overlaps(box, line), `tools ${JSON.stringify(box)} cover title line ${JSON.stringify(line)}`).toBe(false);
      if (above) for (const text of await textBoxes(above.locator('.ticket-project'))) {
        expect(overlaps(box, text), `tools ${JSON.stringify(box)} cover ${JSON.stringify(text)} on the card above`).toBe(false);
      }
    };
    await upper.hover();
    await check(upper);
    await lower.hover();
    await check(lower, upper);
    await page.mouse.move(0, 0);
    const open = lower.locator('.thread-select');
    await open.focus();
    await page.keyboard.press('Shift+Tab');
    await page.keyboard.press('Tab');
    await expect(open).toBeFocused();
    await check(lower, upper);
  });
});
