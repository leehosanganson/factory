import { readFileSync } from 'node:fs';
import { expect, type Locator, type Page } from '@playwright/test';
import { addTicket, choose, Given, openPage, openProject, openSettings, review, sheet, startTicket, Then, When } from './shared.js';

Then('I enlarge the picture {string} and see why {string} was left out', async ({ page }, caption: string, file: string) => {
  const image = page.getByRole('button', { name: caption, exact: true });
  await expect(page.getByText(file + ': unsupported file type')).toBeVisible();
  await image.click();
  await expect(page.getByRole('dialog', { name: caption })).toBeVisible();
  await expect.poll(() => page.getByRole('dialog', { name: caption }).locator('img').evaluate(node => (node as HTMLImageElement).naturalWidth)).toBe(192);
});

Then('I can download {string} from the reply and see it under Changed', async ({ page }, name: string) => {
  await expect(page.getByRole('region', { name: 'Changed' }).getByRole('link', { name: new RegExp(name) })).toBeVisible();
  const downloaded = page.waitForEvent('download');
  await page.getByRole('link', { name: 'Download ' + name }).click();
  const file = await downloaded;
  expect(file.suggestedFilename()).toBe(name);
  const design = process.env.FACTORY_JOURNEYS_FIG;
  if (design) expect(readFileSync(await file.path()).equals(readFileSync(design))).toBe(true);
});

When('I start a new ticket', ({ page }) => startTicket(page));
Then('the new ticket is for {string}', ({ page }, project: string) => expect(sheet(page, 'New ticket').getByRole('button', { name: 'Project', exact: true })).toHaveText(project));
When('I leave the new ticket {string} for {string} unsent', async ({ page }, title: string, name: string) => {
  await startTicket(page);
  const form = sheet(page, 'New ticket');
  await form.getByLabel('Ticket title', { exact: true }).fill(title);
  await form.getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name, exact: true }).click();
});
When('I reload the Board without sending', async ({ page }) => { await page.reload(); });
Then('the unfinished ticket {string} is still for {string}', async ({ page }, title: string, name: string) => {
  const form = sheet(page, 'New ticket');
  await expect(form.getByLabel('Ticket title', { exact: true })).toHaveValue(title);
  await expect(form.getByRole('button', { name: 'Assignee: ' + name, exact: true })).toBeVisible();
  await expect(form.getByRole('button', { name: 'Start now', exact: true })).toBeDisabled();
});
When('I press Control and Enter together', ({ page }) => page.keyboard.press('Control+Enter'));
async function ask(page: Page, task: string) {
  await startTicket(page);
  await sheet(page, 'New ticket').getByLabel('Ticket title', { exact: true }).fill(task);
  await sheet(page, 'New ticket').getByRole('button', { name: 'Start now', exact: true }).click();
  // Sending opens the ticket. A step that came before it would find the ticket over its page.
  await expect(review(page)).toBeVisible();
}
When('I ask for {string}', ({ page }, task: string) => ask(page, task));
Then('the ticket belongs to {string}', async ({ page }, project: string) => {
  // Sending a ticket opens it.
  const ticket = review(page);
  await ticket.getByText('Details', { exact: true }).click();
  await expect(ticket.getByText(`: ${project}`)).toBeVisible();
});
Then('Details shows the model and tokens for the run', async ({ page }) => {
  const details = review(page).locator('.technical-details').filter({ hasText: 'First run' });
  await details.locator('summary').first().click();
  await expect(details.getByText(/garden-model.*Tokens: 21 input · 0 cached · 7 output/)).toBeVisible();
});

Then('the agent answers {string}', ({ page }, words: string) => expect(page.getByText(words).first()).toBeVisible({ timeout: 45_000 }));
When('I add {string} to the ticket assets', async ({ page }, title: string) => {
  const ticket = review(page);
  await ticket.getByRole('button', { name: 'Add asset', exact: true }).click();
  await ticket.getByRole('searchbox', { name: 'Find asset' }).fill(title);
  await ticket.getByRole('option').filter({ hasText: title }).click();
});
Then('the reply links to {string} and {string} under Made', async ({ page }, first: string, second: string) => {
  const made = review(page).locator('[data-kind="agent_reply"]').getByText('Made:', { exact: true }).locator('+ ul');
  for (const title of [first, second]) {
    const changed = review(page).getByRole('region', { name: 'Changed' }).getByRole('link').filter({ hasText: title });
    await expect(changed).toHaveAttribute('href', /^#request\/.+/);
    await expect(made.getByRole('link', { name: title })).toHaveAttribute('href', (await changed.getAttribute('href'))!);
  }
});
Then('I see {string} under Changed', async ({ page }, title: string) => {
  await expect(review(page).getByRole('region', { name: 'Changed' }).getByRole('link').filter({ hasText: title })).toBeVisible();
});
Then('I see {string} under Mentioned', async ({ page }, title: string) => {
  const mentioned = review(page).getByRole('region', { name: 'Mentioned' });
  await expect(mentioned.getByRole('link').filter({ hasText: title })).toBeVisible();
  await expect(mentioned.getByRole('button', { name: 'Remove ' + title + ' from ticket' })).toBeEnabled();
});
When('I fold Mentioned', async ({ page }) => {
  await review(page).getByRole('button', { name: 'Mentioned 1', expanded: true }).click();
});
Then('I see only the count under Mentioned', async ({ page }) => {
  const list = review(page).getByRole('region', { name: 'Mentioned' });
  await expect(list.getByRole('button', { name: 'Mentioned 1', expanded: false })).toBeVisible();
  await expect(list.getByRole('link')).toHaveCount(0);
});
When('I reopen Mentioned', async ({ page }) => {
  await review(page).getByRole('button', { name: 'Mentioned 1', expanded: false }).click();
});
When('I take {string} off this ticket', async ({ page }, title: string) => {
  await review(page).getByRole('button', { name: 'Remove ' + title + ' from ticket' }).click();
});
When('I undo the removal', async ({ page }) => {
  await review(page).getByRole('button', { name: 'Undo', exact: true }).click();
});
When('I keep the result', async ({ page }) => {
  // Changes to notes are kept one by one, and then confirmed.
  await page.getByRole('button', { name: /^(Approve these changes|Confirm)$/ }).click();
});
When('I read the changes from the first line', async ({ page }) => {
  await review(page).getByRole('link', { name: 'Review changes', exact: true }).click();
  await expect(review(page).getByText('Week 1: sow a row of beans.')).toBeInViewport();
});
Then('Approve is in sight, though the changes go on below', async ({ page }) => {
  await expect(page.getByRole('button', { name: 'Approve these changes', exact: true })).toBeInViewport({ ratio: 1 });
  const last = review(page).getByText('Week 60: sow a row of beans.');
  await expect(last).toHaveCount(1);
  await expect(last).not.toBeInViewport();
});
When('I approve once without scrolling', async ({ page }) => {
  // The mouse presses where the button stands; click() would scroll to it.
  const button = page.getByRole('button', { name: 'Approve these changes', exact: true });
  await expect(button).toBeInViewport({ ratio: 1 });
  const box = (await button.boundingBox())!;
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
});
Then('the ticket is done', ({ page }) => expect(review(page).getByText('Done', { exact: true }).first()).toBeVisible());

const lane = (page: Page, name: string) => page.getByRole('region', { name, exact: true }).getByRole('article');

async function openTicket(page: Page, title: string) {
  await openPage(page, 'Board');
  await page.getByRole('button', { name: title, exact: true }).click();
  await expect(review(page).getByRole('heading', { name: title })).toBeVisible();
}

async function comment(page: Page, words: string) {
  const box = review(page).getByRole('textbox', { name: 'Add a comment', exact: true });
  const [, name, rest] = /^@(Claude Code|Product) (.*)$/.exec(words) ?? [];
  if (name) {
    await box.pressSequentially(`@${name.slice(0, 2)}`);
    await expect(page.getByRole('option', { name: new RegExp(name) })).toBeVisible();
    await page.keyboard.press('Enter');
  }
  await box.pressSequentially(rest ?? words);
  await review(page).getByRole('button', { name: 'Comment', exact: true }).click();
  await expect(box).toHaveValue('');
}

const complete = (page: Page) => review(page).getByRole('button', { name: 'Complete', exact: true }).click();

Given('the ticket {string}', ({ page }, title: string) => addTicket(page, title));
Given('the ticket {string} is due today', ({ page }, title: string) => addTicket(page, title, { due: 'Today' }));
When('I write the ticket {string} with criteria {string} and {string}', ({ page }, title: string, first: string, second: string) => addTicket(page, title, { criteria: [first, second] }));
When('I check off {string}', ({ page }, name: string) => review(page).getByRole('checkbox', { name }).click());
When('I reload the ticket', async ({ page }) => { await page.reload(); });

When('I fold both sides of the full ticket', async ({ page }) => {
  await page.getByRole('link', { name: 'Open full page' }).click();
  await page.getByRole('button', { name: 'Fold sidebar' }).click();
  await page.getByRole('button', { name: 'Fold ticket column' }).click();
});
Then('the sidebar and the ticket column are still folded', async ({ page }) => {
  await expect(page.getByRole('button', { name: 'Open sidebar' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open ticket column' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Success criteria' })).toBeHidden();
});
When('I open both sides again', async ({ page }) => {
  await page.getByRole('button', { name: 'Open sidebar' }).click();
  await page.getByRole('button', { name: 'Open ticket column' }).click();
});
Then('I can see the sidebar names and {string}', async ({ page }, line: string) => {
  await expect(page.getByRole('link', { name: 'Board', exact: true })).toHaveText('Board');
  await expect(page.getByRole('checkbox', { name: line })).toBeVisible();
});

const foldIcon = (page: Page) => page.getByRole('button', { name: /^(Fold|Open) sidebar$/ });
const middle = async (part: Locator) => { const box = (await part.boundingBox())!; return box.y + box.height / 2; };
const logo = (page: Page) => page.getByRole('link', { name: 'Factory home' });
When('I open its full page', async ({ page }) => {
  await page.getByRole('link', { name: 'Open full page' }).click();
  await expect(page.locator('.request-top')).toBeVisible();
});
When('I point at the icon beside the search', ({ page }) => foldIcon(page).hover());
Then('its tip says {string} and stands on one line with the logo', async ({ page }, words: string) => {
  await expect(foldIcon(page).getByRole('tooltip')).toBeVisible();
  await expect(foldIcon(page).getByRole('tooltip')).toContainText(words);
  expect(Math.abs(await middle(foldIcon(page)) - await middle(logo(page)))).toBeLessThanOrEqual(.5);
});
When('I press that icon', ({ page }) => foldIcon(page).click());
Then('the same icon leads the strip, at the same height', async ({ page }) => {
  await expect(page.getByRole('button', { name: 'Open sidebar' })).toBeVisible();
  const [fold, search] = [await foldIcon(page).boundingBox(), await page.getByRole('button', { name: 'Search Factory' }).boundingBox()];
  expect(fold!.y).toBe(15);
  expect(fold!.y + fold!.height).toBeLessThanOrEqual(search!.y);
  await expect(logo(page)).toBeHidden();
});
When('I point at the icon that leads the strip', ({ page }) => foldIcon(page).hover());
Then('its tip says {string} and covers no other icon', async ({ page }, words: string) => {
  const tip = foldIcon(page).getByRole('tooltip');
  await expect(tip).toBeVisible();
  await expect(tip).toContainText(words);
  const strip = (await page.getByRole('complementary', { name: 'Workspace navigation' }).boundingBox())!;
  expect((await tip.boundingBox())!.x).toBeGreaterThanOrEqual(strip.x + strip.width);
});
When('I press that icon again', ({ page }) => foldIcon(page).click());
Then('the names in the left bar are back', async ({ page }) => {
  await expect(page.getByRole('button', { name: 'Fold sidebar' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Board', exact: true })).toContainText('Board');
  await expect(page.getByRole('link', { name: 'Board', exact: true }).getByRole('tooltip', { includeHidden: true })).toHaveCount(0);
});
When('I press the key {string}', ({ page }, key: string) => page.keyboard.press(key));
Then('only the icons of the left bar are left', async ({ page }) => {
  await expect(page.getByRole('button', { name: 'Open sidebar' })).toBeVisible();
  await expect(page.getByRole('complementary', { name: 'Workspace navigation' })).toHaveCSS('width', '52px');
});
When('I write {string} in the comment field', async ({ page }, words: string) => {
  const field = page.locator('#thread-comment');
  await field.click();
  await page.keyboard.type(words);
  await expect(field).toHaveValue(words);
});
When('I leave the comment field and press {string}', async ({ page }, key: string) => {
  await page.locator('#thread-comment').blur();
  await page.keyboard.press(key);
});
Then('the keyboard shortcuts name {string} for {string}', async ({ page }, key: string, action: string) => {
  await page.keyboard.press('?');
  const list = page.getByRole('dialog', { name: 'Keyboard shortcuts' });
  await expect(list.locator('p', { hasText: action }).locator('kbd')).toHaveText(key);
  await list.getByRole('button', { name: 'Close' }).click();
});
When('I choose {string} in the command menu', async ({ page }, name: string) => {
  await page.keyboard.press('Control+k');
  await page.getByRole('combobox', { name: 'Search Factory' }).fill(name);
  await page.getByRole('option', { name }).click();
});
Then('{string} is checked off', ({ page }, name: string) => expect(review(page).getByRole('checkbox', { name })).toBeChecked());
When('I read a long discussion to its end', async ({ page }) => {
  await page.setViewportSize({ width: 1180, height: 660 });
  const ticket = review(page);
  const title = ticket.getByRole('heading', { name: 'Plant herbs' });
  const criteria = ticket.getByRole('region', { name: 'Success criteria' });
  const head = (await title.boundingBox())!;
  expect((await criteria.boundingBox())!.x).toBeGreaterThan(head.x + head.width);
  for (let day = 1; day <= 8; day++) {
    const words = 'Watered on day ' + day;
    await comment(page, words);
    await expect(ticket.getByText(words, { exact: true })).toBeVisible();
  }
  await ticket.getByRole('button', { name: /Show .* earlier/ }).click();
  const first = ticket.getByText('Watered on day 1', { exact: true });
  await first.scrollIntoViewIfNeeded();
  await expect(first).toBeInViewport();
  await expect(title).not.toBeInViewport();
});
Then('{string} is still in sight', ({ page }, name: string) => expect(review(page).getByRole('checkbox', { name })).toBeInViewport());
When('I write the ticket {string} for tomorrow', ({ page }, title: string) => addTicket(page, title, { due: 'Tomorrow' }));
When('I write the ticket {string} for {string}', ({ page }, title: string, assignee: string) => addTicket(page, title, { assignee }));

Then('the Board columns read {string} from left to right', async ({ page }, names: string) => {
  await openPage(page, 'Board');
  const heads = page.locator('.ticket-lanes [id^="lane-"]');
  await expect(heads).toHaveText(names.split(', '));
  const places = await heads.evaluateAll((all) => all.map((one) => one.getBoundingClientRect().x));
  for (const [index, place] of places.entries()) if (index) expect(place).toBeGreaterThan(places[index - 1]);
});

Then('the Board shows {string} under {string}', async ({ page }, title: string, name: string) => {
  await openPage(page, 'Board');
  await expect(lane(page, name).filter({ hasText: title })).toBeVisible();
});
Then('the Board shows {string} under {string}, due tomorrow', async ({ page }, title: string, name: string) => {
  await openPage(page, 'Board');
  const tomorrow = new Date();
  tomorrow.setDate(tomorrow.getDate() + 1);
  const month = tomorrow.toLocaleString('en-US', { month: 'short' });
  await expect(lane(page, name).filter({ hasText: title })).toContainText(new RegExp(`Due .*${month} ${tomorrow.getDate()}`));
});
When('I open the ticket {string}', ({ page }, title: string) => openTicket(page, title));
When('I give it to {string}', async ({ page }, name: string) => {
  await review(page).getByRole('button', { name: /^Assignee/ }).click();
  await page.getByRole('menuitemradio', { name, exact: true }).click();
});
When('I give {string} to {string} in another tab', async ({ page, factory }, title: string, name: string) => {
  const tab = await page.context().newPage();
  await tab.goto(factory.url);
  await openTicket(tab, title);
  await review(tab).getByRole('button', { name: /^Assignee/ }).click();
  await tab.getByRole('menuitemradio', { name, exact: true }).click();
  await expect(review(tab).getByRole('button', { name: 'Assignee: ' + name })).toBeVisible();
  await tab.close();
});
When('I try to undo the earlier assignment', async ({ page }) => {
  await page.getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(page.getByText('Not undone. This ticket has changed.', { exact: true }).filter({ visible: true }).first()).toBeVisible();
});
When('I undo the assignee', async ({ page }) => {
  await page.getByRole('button', { name: 'Undo', exact: true }).click();
  await expect(review(page).getByRole('button', { name: 'Assignee: No one', exact: true })).toBeVisible();
});
Then('I am the reviewer on the ticket and the Board', async ({ page, isMobile }) => {
  await page.setViewportSize(isMobile ? { width: 390, height: 844 } : { width: 1440, height: 900 });
  const ticket = review(page);
  await expect(ticket.getByRole('button', { name: 'Assignee: Claude Code', exact: true })).toBeVisible();
  await ticket.locator('.request-details > summary').click();
  await expect(ticket.getByRole('button', { name: 'Reviewer: Admin', exact: true })).toBeVisible();
  await openPage(page, 'Board');
  await expect(lane(page, 'Working').getByRole('button', { name: 'Assignee: Claude Code, reviewer Admin (you)', exact: true })).toBeVisible();
});
Then('the ticket is with {string}', ({ page }, name: string) => expect(review(page).getByRole('button', { name: new RegExp(`^Assignee: ${name}(, waiting for (you|them))?$`) })).toBeVisible());
Then('the ticket says {string}', ({ page }, status: string) => expect(review(page).getByText(status, { exact: true }).first()).toBeVisible({ timeout: 45_000 }));
const releaseComment = new WeakMap<Page, () => void>();
When('the next comment takes a while', async ({ page }) => {
  const held = new Promise<void>(resolve => releaseComment.set(page, resolve));
  await page.route('**/threads/*/comments', async route => {
    await held;
    await route.continue();
  }, { times: 1 });
});
When(/^the next comment is (offline|refused)$/, async ({ page }, problem: string) => {
  await page.route('**/threads/*/comments', route => problem === 'offline' ? route.abort() : route.fulfill({ status: 409, json: {} }), { times: 1 });
});
Then('the comment says {string}', ({ page }, status: string) => expect(review(page).getByText(status, { exact: true })).toBeVisible());
Then('the comment {string} is saved', ({ page }, words: string) =>
  expect(review(page).locator('.ticket-discussion li').filter({ hasText: words }).locator('time')).toBeVisible());
Then('I see {string} before {string} in the discussion', ({ page }, first: string, second: string) =>
  expect(review(page).locator('.discussion-text')).toContainText([first, second]));
When('I discard the comment {string}', ({ page }, words: string) =>
  review(page).locator('.ticket-discussion li').filter({ hasText: words }).getByRole('button', { name: 'Discard' }).click());
When('I try the comment again', ({ page }) => review(page).getByRole('button', { name: 'Try again' }).click());
Then('the comment arrives once', async ({ page }) => {
  releaseComment.get(page)?.();
  const row = review(page).locator('.ticket-discussion li').filter({ hasText: 'Get blue paint' });
  await expect(row.locator('time')).toBeVisible();
  await page.reload();
  await expect(row).toHaveCount(1);
  await expect(row.locator('time')).toBeVisible();
});
Then('the comment has the heading {string}', ({ page }, name: string) =>
  expect(review(page).getByRole('heading', { name, exact: true })).toBeVisible());
When('I comment {string}', ({ page }, words: string) => comment(page, words));
Then('I read the comment {string}', ({ page }, words: string) => expect(review(page).getByText(words)).toBeVisible());
Then('the answer links to the decision {string} by {string}', async ({ page }, title: string, agent: string) => {
  await review(page).locator('.task-reply a.asset-chip').filter({ hasText: title }).click();
  await expect(page.getByRole('heading', { name: title }).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Type: Decision' })).toBeVisible();
  await page.getByRole('link', { name: 'History', exact: true }).click();
  await expect(page.getByRole('main').getByText(agent).first()).toBeVisible();
});
When('I send it back with {string}', async ({ page }, words: string) => {
  await review(page).getByRole('textbox', { name: 'Add a comment', exact: true }).fill(words);
  await review(page).getByRole('form', { name: 'Post to discussion' }).getByRole('button', { name: /^Send (back|changes)$/ }).click();
});
When('{string} starts their ticket {string}', async ({ users }, name: string, title: string) => {
  const { page } = users.get(name)!;
  await openTicket(page, title);
  await review(page).getByRole('button', { name: 'Start', exact: true }).click();
  await expect(review(page).getByText('Working', { exact: true })).toBeVisible();
});
When('{string} finishes their ticket', async ({ users }, name: string) => {
  const { page } = users.get(name)!;
  await complete(page);
  await expect(review(page).getByText('Done', { exact: true }).first()).toBeVisible();
});
When('I complete the ticket {string}', async ({ page }, title: string) => {
  await openTicket(page, title);
  await complete(page);
  await expect(review(page).getByText('Done', { exact: true }).first()).toBeVisible();
});

Then('the agent asks {string}', ({ page }, question: string) => expect(review(page).getByText(question).first()).toBeVisible());
When('I answer {string}', async ({ page }, words: string) => {
  await review(page).getByLabel('Your answer', { exact: true }).fill(words);
  await review(page).getByRole('button', { name: 'Answer', exact: true }).click();
});
When('I approve the result', ({ page }) => review(page).getByRole('button', { name: 'Approve', exact: true }).click());

const inInbox = (page: Page, words: string) => page.getByRole('main').getByRole('button', { name: new RegExp(words) }).first();

When('I open the Inbox', ({ page }) => openPage(page, 'Inbox'));
Then('{string} needs me', ({ page }, title: string) => expect(page.getByRole('region', { name: 'Needs you', exact: true }).getByRole('button', { name: title, exact: true })).toBeVisible({ timeout: 45_000 }));
Then('I find {string} in the Inbox', async ({ page }, words: string) => {
  await openPage(page, 'Inbox');
  await expect(inInbox(page, words)).toBeVisible();
});
When('I open {string} from the Inbox', ({ page }, words: string) => inInbox(page, words).click());
Then('{string} finds {string} in the Inbox', async ({ users }, name: string, words: string) => {
  const { page } = users.get(name)!;
  await openPage(page, 'Inbox');
  await expect(inInbox(page, words)).toBeVisible();
});
When('{string} opens it, comments {string} and completes it', async ({ users }, name: string, words: string) => {
  const { page } = users.get(name)!;
  await inInbox(page, 'Assigned to you').click();
  await comment(page, words);
  await expect(review(page).getByText(words)).toBeVisible();
  await complete(page);
  await expect(review(page).getByText('Done', { exact: true }).first()).toBeVisible();
});

When('{string} asks for {string} in {string}', async ({ users }, name: string, task: string, project: string) => {
  const { page } = users.get(name)!;
  await openProject(page, project);
  await ask(page, task);
  await expect(review(page).getByText('Working', { exact: true }).first()).toBeVisible({ timeout: 45_000 });
});
When('{string} stops the agent and sends {string}', ({ users }, name: string, words: string) => stopAndSend(users.get(name)!.page, words));
When('I stop the builder and send {string}', async ({ page }, words: string) => {
  await expect(review(page).locator('.ticket-state')).toHaveText('Working', { timeout: 45_000 });
  await stopAndSend(page, words);
});
async function stopAndSend(page: Page, words: string) {
  const ticket = review(page);
  await ticket.getByRole('button', { name: 'Stop and send new instructions', exact: true }).click();
  await ticket.getByLabel('New instructions', { exact: true }).fill(words);
  await ticket.getByRole('button', { name: 'Stop and send', exact: true }).click();
}
Then('the agent answers {string} with {string}', ({ users }, name: string, words: string) => expect(review(users.get(name)!.page).getByText(words).first()).toBeVisible({ timeout: 45_000 }));
When('Factory loses touch with the computer', ({ factory }) => factory.interruptRun());
When('I mark the interrupted run for {string} as stopped in Activity', async ({ page }, title: string) => {
  await openSettings(page, 'Activity');
  await page.getByRole('heading', { name: 'Interrupted runs (1)' }).click();
  await page.getByRole('button', { name: new RegExp(title) }).click();
  await page.getByRole('button', { name: 'Mark as stopped' }).click();
  await page.getByRole('dialog', { name: 'Mark this run as stopped?' }).getByRole('button', { name: 'Mark as stopped' }).click();
});
Then('Activity has no interrupted runs', async ({ page }) => {
  await expect(page.getByRole('main')).toContainText('Run marked as stopped.');
  await expect(page.getByRole('heading', { name: /^Interrupted runs/ })).toHaveCount(0);
});
Then('I can start the ticket again', ({ page }) => expect(review(page).getByRole('button', { name: 'Start again' })).toBeEnabled());

// An admin can stop any work from the list of recent tickets, also work that is not theirs.
When('I cancel {string} under the recent tickets', async ({ page }, title: string) => {
  await openSettings(page, 'Activity');
  await page.getByRole('heading', { name: /^Recent tickets/ }).click();
  await page.getByRole('region', { name: /^Recent tickets/ }).getByRole('link', { name: new RegExp(title) }).click();
  await page.getByRole('button', { name: 'Request cancellation', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Request cancellation', exact: true })).toBeHidden();
  await page.keyboard.press('Escape');
});

const moreActions = async (page: Page, name: string) => {
  await review(page).getByRole('button', { name: 'More actions', exact: true }).click();
  await page.getByRole('button', { name, exact: true }).click();
};

When('I close the ticket for good', async ({ page }) => {
  await moreActions(page, 'Close ticket');
  await sheet(page, 'Close this ticket?').getByRole('button', { name: 'Close ticket', exact: true }).click();
  await expect(sheet(page, 'Close this ticket?')).toBeHidden();
});
Then('the Board does not show {string} as open work', async ({ page }, title: string) => {
  await openPage(page, 'Board');
  for (const name of ['Todo', 'Working', 'Needs you', 'Ready to review', 'Stopped']) await expect(lane(page, name).filter({ hasText: title })).toHaveCount(0);
});

When('I note {string} beside {string}', async ({ page }, words: string, line: string) => {
  await review(page).getByRole('button', { name: `Add a note to “${line}”`, exact: true }).click();
  await review(page).getByLabel(`Note on “${line}”`, { exact: true }).fill(words);
  await review(page).getByRole('button', { name: 'Done', exact: true }).click();
});

When('I save the ticket for reuse as {string}', async ({ page }, name: string) => {
  await moreActions(page, 'Save for reuse');
  const form = page.getByRole('form', { name: 'Save for reuse' });
  await form.getByLabel('Template name', { exact: true }).fill(name);
  await form.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(form).toBeHidden();
});
When('I use the template {string} in {string}', async ({ page }, name: string, project: string) => {
  await openPage(page, 'Schedules');
  await page.getByRole('region', { name: 'Templates' }).getByRole('button', { name: `Use ${name}`, exact: true }).click();
  const form = sheet(page, 'New ticket');
  await expect(form.getByRole('button', { name: 'Project', exact: true })).toHaveText(project);
  await form.getByRole('button', { name: 'Start now', exact: true }).click();
  await expect(form).toBeHidden();
});
Then('the Board shows {int} tickets {string} under {string}', async ({ page }, count: number, title: string, name: string) => {
  await openPage(page, 'Board');
  await expect(lane(page, name).filter({ hasText: title })).toHaveCount(count);
});

When('I save the draft {string}', async ({ page }, title: string) => {
  await startTicket(page);
  await sheet(page, 'New ticket').getByLabel('Ticket title', { exact: true }).fill(title);
  await sheet(page, 'New ticket').getByRole('button', { name: 'Save draft', exact: true }).click();
  await expect(sheet(page, 'New ticket')).toBeHidden();
});
When('I change the draft {string} to {string} and send it', async ({ page }, title: string, words: string) => {
  await page.getByRole('heading', { name: 'Drafts', exact: true }).click();
  const draft = page.getByRole('region', { name: 'Drafts', exact: true }).getByRole('article');
  await expect(draft).toContainText(title);
  await draft.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  await draft.getByRole('textbox', { name: 'Edit specification' }).fill(words);
  await draft.getByRole('button', { name: 'Save changes', exact: true }).click();
  await draft.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(draft).toBeHidden();
});

Given('the ticket {string} in {string} with high priority and the label {string}', async ({ page }, title: string, project: string, label: string) => {
  await openProject(page, project);
  await addTicket(page, title, { priority: 'High', label });
});
Given('the tickets {string} and {string} in {string}', async ({ page }, first: string, second: string, project: string) => {
  for (const title of [first, second]) {
    await openProject(page, project);
    await addTicket(page, title);
  }
});
async function filterBy(page: Page, field: string, option: string) {
  const filters = page.getByRole('region', { name: 'Filter and sort' });
  if (!await filters.isVisible()) await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await choose(page, filters.getByLabel(field, { exact: true }), option);
}
When('I filter the Board by high priority', async ({ page }) => {
  await openPage(page, 'Board');
  await filterBy(page, 'Priority', 'High');
});
When('I clear the filters and filter by the label {string}', async ({ page }, label: string) => {
  await page.getByRole('button', { name: 'Clear filters', exact: true }).click();
  await filterBy(page, 'Label', label);
});
Then('the Board shows {string} but not {string}', async ({ page }, shown: string, hidden: string) => {
  await expect(lane(page, 'Todo').filter({ hasText: shown })).toBeVisible();
  await expect(lane(page, 'Todo').filter({ hasText: hidden })).toHaveCount(0);
});

let messageServer = '';
Given('I have a message server of my own', async ({ factory }) => { messageServer = await factory.startMessageServer(); });
When('I send the alerts to my own message server', async ({ page }) => {
  await openPage(page, 'Inbox');
  await page.getByRole('link', { name: 'Notification settings', exact: true }).click();
  await page.getByRole('region', { name: 'On your phone', exact: true }).getByRole('button', { name: 'Set up', exact: true }).click();
  await page.getByRole('button', { name: 'My own ntfy server', exact: true }).click();
  const form = page.getByRole('form', { name: 'Use my own ntfy server' });
  await form.getByLabel('Server address', { exact: true }).fill(messageServer);
  await form.getByRole('button', { name: 'Save and send a test', exact: true }).click();
});
Then('my phone gets a test alert', ({ factory }) => expect.poll(() => factory.messages.length).toBe(1));
Then('my phone gets an alert about {string}', ({ factory }, title: string) => expect.poll(() => factory.messages.slice(1).join(), { timeout: 45_000 }).toContain(title));

async function tabTo(page: Page, target: Locator) {
  await expect(target).toBeVisible();
  for (let i = 0; i < 40 && !await target.evaluate(el => el === document.activeElement); i++) await page.keyboard.press('Tab');
  await expect(target).toBeFocused();
}

const todoTitles = (page: Page) => lane(page, 'Todo').locator('.ticket-open');
Given('I reach the Board with the keyboard', async ({ page }) => {
  await tabTo(page, page.getByRole('link', { name: 'Board', exact: true }));
  await page.keyboard.press('Enter');
});
When('I choose "Add to Todo" with the keyboard', async ({ page }) => {
  await tabTo(page, page.getByRole('button', { name: 'Add to Todo' }));
  await page.keyboard.press('Enter');
});
When('I type {string} and press Enter', async ({ page }, title: string) => {
  await page.keyboard.type(title);
  await page.keyboard.press('Enter');
});
Then('I can type another title straight away', async ({ page }) => {
  const title = page.getByRole('textbox', { name: 'Title', exact: true });
  await expect(title).toBeFocused();
  await expect(title).toHaveValue('');
});
When('I press Escape', ({ page }) => page.keyboard.press('Escape'));
When('I move to the second ticket in Todo', async ({ page }) => {
  await expect(todoTitles(page)).toHaveText(['Dig beds', 'Buy seeds', 'Water plants']);
  await tabTo(page, todoTitles(page).nth(1));
});
When('I press Shift and Up together', ({ page }) => page.keyboard.press('Shift+ArrowUp'));
Then('that ticket is first in Todo', ({ page }) => expect(todoTitles(page)).toHaveText(['Buy seeds', 'Dig beds', 'Water plants']));
Then('the new order survives a reload', async ({ page }) => {
  await page.reload();
  await expect(todoTitles(page)).toHaveText(['Buy seeds', 'Dig beds', 'Water plants']);
});
Then('I am still on that ticket', ({ page }) => expect(todoTitles(page).first()).toBeFocused());
When('I press Enter', ({ page }) => page.keyboard.press('Enter'));
When('I close the ticket with Escape', async ({ page }) => {
  await expect(review(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(review(page)).toBeHidden();
});
Then('I am back on the first ticket in Todo', ({ page }) => expect(todoTitles(page).first()).toBeFocused());

// carry drags one thing above another with the mouse and leaves it in the hand.
async function carry(page: Page, from: Locator, over: Locator) {
  const start = (await from.boundingBox())!;
  const to = (await over.boundingBox())!;
  await page.mouse.move(start.x + 40, start.y + start.height / 2);
  await page.mouse.down();
  await page.mouse.move(to.x + 40, to.y + 2, { steps: 8 });
}
async function carryCard(page: Page, title: string, above: string) {
  await openPage(page, 'Board');
  const card = (name: string) => lane(page, 'Todo').filter({ hasText: name });
  await expect(card(title)).toBeVisible();
  await expect(card(above)).toBeVisible();
  await carry(page, card(title), card(above));
}
When('I put {string} in the phone Backlog sheet', async ({ page }, title: string) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openPage(page, 'Board');
  await todoTitles(page).filter({ hasText: title }).press('Shift+ArrowLeft');
  await expect(page.getByRole('dialog', { name: 'Backlog' }).getByRole('button', { name: title })).toBeVisible();
});
When('I undo the move from the sheet', async ({ page }) => {
  await page.getByRole('dialog', { name: 'Backlog' }).getByRole('button', { name: 'Undo', exact: true }).click();
  await page.keyboard.press('Escape');
});
When('I put {string} in Backlog with the keyboard', async ({ page }, title: string) => {
  await openPage(page, 'Board');
  await todoTitles(page).filter({ hasText: title }).press('Shift+ArrowLeft');
  await expect(page.getByRole('complementary', { name: 'Backlog' }).getByText(title)).toBeVisible();
});
Then('I see when {string} last changed in Backlog', async ({ page }, title: string) => {
  const ticket = page.getByRole('complementary', { name: 'Backlog' }).getByRole('article').filter({ hasText: title });
  await expect(ticket.locator('time')).toHaveText('now');
});
Then('only {string} is in Todo', ({ page }, title: string) => expect(todoTitles(page)).toHaveText([title]));
When('I drag {string} from Backlog above {string}', async ({ page }, title: string, above: string) => {
  const source = page.getByRole('complementary', { name: 'Backlog' }).getByRole('button', { name: title });
  const saved = page.waitForResponse(response => response.request().method() === 'PUT' && response.url().endsWith('/position') && response.request().postDataJSON().backlog === false);
  await source.dragTo(lane(page, 'Todo').filter({ hasText: above }), { targetPosition: { x: 40, y: 3 } });
  expect((await saved).status()).toBe(200);
});
When('I drag {string} to Working', async ({ page }, title: string) => {
  await openPage(page, 'Board');
  const ticket = lane(page, 'Todo').filter({ hasText: title });
  await expect(ticket).toBeVisible();
  await carry(page, ticket, page.getByRole('region', { name: 'Working', exact: true }));
  await page.mouse.up();
});
Then('I can choose an assignee', ({ page }) => expect(page.getByRole('menu', { name: 'Assignee' })).toBeVisible());
When('I drag {string} above {string} and let go halfway with Escape', async ({ page }, title: string, above: string) => {
  await carryCard(page, title, above);
  await page.keyboard.press('Escape');
  await page.mouse.up();
});
When('I drag {string} above {string}', async ({ page }, title: string, above: string) => {
  await carryCard(page, title, above);
  await page.mouse.up();
});
Then('{string} is above {string} in Todo', ({ page }, first: string, second: string) => expect(todoTitles(page)).toHaveText([first, second]));
Then('that order survives a reload: {string}, then {string}', async ({ page }, first: string, second: string) => {
  await page.reload();
  await expect(todoTitles(page)).toHaveText([first, second]);
});
const criterion = (page: Page, name: string) => review(page).getByRole('button', { name: 'Edit ' + name, exact: true });
When('I drag the criterion {string} above {string}', async ({ page }, text: string, above: string) => {
  await carry(page, criterion(page, text), criterion(page, above));
  await page.mouse.up();
});
Then('the first criterion is {string}', ({ page }, text: string) => expect(review(page).getByRole('region', { name: 'Success criteria' }).getByRole('checkbox').first()).toHaveAccessibleName(text));
