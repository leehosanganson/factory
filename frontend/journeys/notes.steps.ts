import { readFile } from 'node:fs/promises';
import { expect, type Page } from '@playwright/test';
import { awayFromMidnight, closeTicket, Given, openPage, openProject, Then, When } from './shared.js';

const pageText = (page: Page) => page.getByRole('textbox', { name: 'Page text', exact: true });

// noteSays reads the note without the name that stands beside another writer's cursor.
const noteSays = (page: Page, words: string) => expect.poll(() => pageText(page).evaluate((note) => {
  const read = note.cloneNode(true) as HTMLElement;
  for (const hidden of read.querySelectorAll('.live-caret')) hidden.remove();
  return read.textContent;
})).toContain(words);
const linkTo = (page: Page, title: string) => pageText(page).getByText(title, { exact: true });

// wordsSaved waits until the page can be left without losing words. Until the server has them, the browser asks before a
// page load, and Playwright answers that question with yes.
const wordsSaved = (page: Page) => expect.poll(() => page.evaluate(() => window.dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true);

async function writeNote(page: Page, title: string) {
  await page.getByRole('button', { name: 'Add to project', exact: true }).click();
  await page.locator('header').getByRole('button', { name: 'New note', exact: true }).click();
  await page.getByLabel('Page title', { exact: true }).fill(title);
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: title }).first()).toBeVisible();
}

async function openNote(page: Page, project: string, title: string) {
  await openProject(page, project);
  await page.getByRole('main').getByRole('link', { name: title, exact: true }).first().click();
  await expect(pageText(page)).toBeVisible();
}

// addLine starts a new line at the end of the open note.
async function addLine(page: Page, words: string) {
  await pageText(page).click();
  await page.keyboard.press('Control+End');
  await page.keyboard.press('Enter');
  await page.keyboard.type(words);
}

async function link(page: Page, title: string) {
  await addLine(page, `See [[${title.slice(0, 4)}`);
  await expect(page.getByRole('option', { name: title }).first()).toBeVisible();
  await page.keyboard.press('Enter');
  // The link is drawn when the cursor leaves its line.
  await page.keyboard.press('Enter');
  await expect(linkTo(page, title)).toBeVisible();
  await wordsSaved(page);
}

When('I create the note {string} in another tab', async ({ page, factory }, title: string) => {
  const tab = await page.context().newPage();
  await tab.goto(factory.url + '/ui');
  await openProject(tab, 'Garden');
  await writeNote(tab, title);
  await tab.close();
});
When('I write the note {string}', ({ page }, title: string) => writeNote(page, title));
Given('the note {string} that says {string}', async ({ page }, title: string, words: string) => {
  await writeNote(page, title);
  await pageText(page).click();
  await page.keyboard.type(words);
  await wordsSaved(page);
});
Given('the note {string} that says {string} for today', async ({ page }, title: string, words: string) => {
  await awayFromMidnight();
  await writeNote(page, title);
  await pageText(page).click();
  const day = new Date();
  await page.keyboard.type(`${words} @${[day.getFullYear(), day.getMonth() + 1, day.getDate()].map((part) => String(part).padStart(2, '0')).join('-')}`);
  await wordsSaved(page);
  await openPage(page, 'Board');
  await openProject(page, 'Garden');
});
Given('it links to the note {string}', ({ page }, title: string) => link(page, title));
Then('{string} has the note {string}', async ({ page }, project: string, note: string) => {
  await closeTicket(page);
  await openProject(page, project);
  await expect(page.getByRole('link', { name: note, exact: true }).first()).toBeVisible();
});
Then('the note says {string}', ({ page }, words: string) => noteSays(page, words));
Then('the note {string} in {string} says {string}', async ({ page }, title: string, project: string, words: string) => {
  await closeTicket(page);
  await openNote(page, project, title);
  await noteSays(page, words);
});

When('I add {string} in bold', async ({ page }, words: string) => {
  await addLine(page, words);
  await page.keyboard.press('Shift+Home');
  await page.getByRole('group', { name: 'Formatting' }).getByRole('button', { name: 'Bold', exact: true }).click();
});
Then('the note shows {string} in bold', async ({ page }, words: string) => {
  await expect.poll(() => pageText(page).getByText(words, { exact: true }).evaluate((shown) => Number(getComputedStyle(shown).fontWeight))).toBeGreaterThanOrEqual(600);
});
When('I add a link to the note {string}', ({ page }, title: string) => link(page, title));
When('I follow the link to {string}', ({ page }, title: string) => linkTo(page, title).click());
Then('{string} is linked from {string}', async ({ page }, title: string, from: string) => {
  await expect(page.getByRole('heading', { name: title }).first()).toBeVisible();
  await expect(page.getByRole('region', { name: 'Linked from' }).getByRole('link', { name: new RegExp(from) })).toBeVisible();
});

// A scenario has a Worker only when one of its steps starts it, so this step checks that none of them did.
Given('no computer is connected', async ({ page, factory }) => {
  const workers = await page.request.get(factory.url + '/ui/api/v1/harness');
  expect((await workers.json()).worker_online).toBe(false);
});
When('I start the notes {string}', async ({ page }, title: string) => {
  await page.getByRole('button', { name: 'Add an asset', exact: true }).click();
  await page.getByRole('button', { name: 'Start notes', exact: true }).click();
  const form = page.getByRole('dialog', { name: 'Start notes', exact: true });
  await form.getByRole('textbox', { name: 'Title', exact: true }).fill(title);
  await page.keyboard.press('Enter');
  await page.getByRole('main').getByRole('link', { name: 'Welcome', exact: true }).click();
  await expect(pageText(page)).toBeVisible();
});
When('I load the page again', async ({ page }) => {
  await wordsSaved(page);
  await page.reload();
  await expect(pageText(page)).toBeVisible();
});
Then('the note is in {string}', ({ page }, name: string) => expect(page.getByRole('main').getByRole('link', { name: 'Back to pages', exact: true })).toHaveText(name));
Then('{string} is in the list of projects', async ({ page }, name: string) => {
  const list = page.getByRole('navigation').getByRole('link', { name, exact: true });
  if (page.viewportSize()!.width < 600) await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(list.first()).toBeVisible();
  if (page.viewportSize()!.width < 600) await page.keyboard.press('Escape');
});

When('I leave the note', ({ page }) => openPage(page, 'Board'));
When('I change the note {string} to {string}', async ({ page }, title: string, words: string) => {
  await closeTicket(page);
  await openNote(page, 'Garden', title);
  await pageText(page).click();
  await page.keyboard.press('Control+a');
  await page.keyboard.type(words);
  await wordsSaved(page);
});
// The history has the empty note, and one version for each time I changed it and left it.
const versions = (page: Page) => page.getByRole('list', { name: 'Versions' }).getByRole('link');
const historyHas = async (page: Page, title: string, count: number) => {
  await openPage(page, 'Board');
  await openNote(page, 'Garden', title);
  const history = page.getByRole('link', { name: 'History', exact: true });
  const options = page.getByRole('button', { name: 'Page options', exact: true });
  await expect(history.or(options).first()).toBeVisible();
  // A phone keeps it behind the options of the page.
  if (!await history.isVisible()) await options.click();
  await history.click();
  await expect(versions(page)).toHaveCount(count);
};
Then('the history of {string} has {int} versions', ({ page }, title: string, count: number) => historyHas(page, title, count));
When('I bring back the version before the last change of {string}', async ({ page }, title: string) => {
  await historyHas(page, title, 3);
  await versions(page).nth(1).click();
  await page.getByRole('button', { name: 'Restore', exact: true }).click();
  await page.getByRole('region', { name: 'Confirm restore' }).getByRole('button', { name: 'Restore', exact: true }).click();
});

When('I tell the agent {string} about the whole note', async ({ page }, words: string) => {
  await pageText(page).click();
  await page.keyboard.press('Control+a');
  const instruction = page.getByRole('group', { name: 'Instruction for an agent' });
  await instruction.getByRole('textbox').fill(words);
  await instruction.getByRole('button', { name: 'Send to the agent', exact: true }).click();
});
Then('the agent suggests a change', ({ page }) => expect(page.getByRole('region', { name: 'Suggestions' })).toContainText('1 suggestion from Claude Code', { timeout: 45_000 }));

When('{string} opens the note {string} in {string}', ({ users }, name: string, note: string, project: string) => openNote(users.get(name)!.page, project, note));
Then('I see that {string} is here', ({ page }, name: string) => expect(page.getByRole('button', { name: `Who is here: ${name}` })).toBeVisible());
When('I add the line {string}', ({ page }, words: string) => addLine(page, words));
When('{string} adds the line {string}', ({ users }, name: string, words: string) => addLine(users.get(name)!.page, words));
When('{string} leaves the note', async ({ users }, name: string) => {
  const { page } = users.get(name)!;
  await wordsSaved(page);
  await openPage(page, 'Board');
});
Then('I see that {string} updated the note, without loading the page again', async ({ page }, name: string) => {
  await expect(page.getByRole('button', { name: new RegExp(`^Updated just now by .*${name}`) })).toBeVisible();
});
Then('{string} reads {string} in the note', ({ users }, name: string, words: string) => noteSays(users.get(name)!.page, words));

When('I add the picture {string}', async ({ page }, name: string) => {
  await addLine(page, '/pic');
  await expect(page.getByRole('option', { name: /picture/i }).first()).toBeVisible();
  const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.keyboard.press('Enter')]);
  await chooser.setFiles({ name, mimeType: 'image/png', buffer: await page.screenshot() });
});
Then('opening the picture {string} shows when it changed', async ({ page }, name: string) => {
  await pageText(page).getByRole('button', { name, exact: true }).click();
  const picture = page.getByRole('dialog', { name, exact: true });
  await expect(picture.locator('time')).toHaveText(/^Updated /);
  await picture.getByRole('button', { name: 'Close' }).click();
});

Then('the note shows the picture {string}', async ({ page }, name: string) => {
  const picture = pageText(page).getByRole('img', { name, exact: true });
  // While the picture is being sent, the note already shows the copy on this computer.
  await expect.poll(() => picture.evaluate((shown: HTMLImageElement) => shown.naturalWidth > 0 && shown.src.startsWith('https:'))).toBe(true);
  await wordsSaved(page);
});
Then('{string} is in Assets', async ({ page }, name: string) => {
  await openPage(page, 'Assets');
  await expect(page.getByRole('list', { name: 'Assets' }).getByRole('link', { name, exact: true })).toBeVisible();
});

const openComment = (page: Page) => page.getByRole('group', { name: 'Comment', exact: true });
const comments = (page: Page) => page.getByRole('button', { name: '1 open comment', exact: true });

When('I comment {string} on the word {string}', async ({ page }, words: string, word: string) => {
  await pageText(page).getByText(word).first().dblclick({ position: { x: 10, y: 8 } });
  await page.getByRole('group', { name: 'Formatting' }).getByRole('button', { name: 'Comment', exact: true }).click();
  const card = page.getByRole('group', { name: 'New comment', exact: true });
  await card.getByRole('textbox', { name: 'Comment', exact: true }).fill(words);
  await card.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(comments(page)).toBeVisible();
});
When('{string} answers my comment with {string}', async ({ users }, name: string, words: string) => {
  const { page } = users.get(name)!;
  await page.getByRole('button', { name: /^Comment by / }).click();
  await openComment(page).getByRole('textbox', { name: 'Reply', exact: true }).fill(words);
  await openComment(page).getByRole('button', { name: 'Send', exact: true }).click();
  await expect(openComment(page)).toContainText(words);
});
Then('I read the answer {string} beside the note', async ({ page }, words: string) => {
  await page.getByRole('button', { name: /^Comment by / }).click();
  await expect(openComment(page)).toContainText(words);
});
When('I resolve the comment', ({ page }) => openComment(page).getByRole('button', { name: 'Resolve', exact: true }).click());
Then('no comment is open for {string}', ({ users }, name: string) => expect(comments(users.get(name)!.page)).toHaveCount(0));

When('I mark the note as a decision', async ({ page }) => {
  await page.getByRole('button', { name: 'Type: Note', exact: true }).click();
  await page.getByRole('menuitemradio', { name: 'Decision', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Type: Decision', exact: true })).toBeVisible();
  await wordsSaved(page);
});
When('I look for decisions in Assets', async ({ page }) => {
  await openPage(page, 'Assets');
  await page.getByRole('group', { name: 'Kind', exact: true }).getByRole('button', { name: 'Decisions', exact: true }).click();
});

let file: { name: string; text: string };
When('I download the note as {string}', async ({ page }, kind: string) => {
  await page.getByRole('button', { name: 'Page options', exact: true }).click();
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: `Download ${kind}`, exact: true }).click()]);
  file = { name: download.suggestedFilename(), text: await readFile(await download.path(), 'utf8') };
});
// eslint-disable-next-line no-empty-pattern
Then('I have the file {string}', ({}, name: string) => {
  expect(file.name).toBe(name);
  expect(file.text).not.toBe('');
});
// eslint-disable-next-line no-empty-pattern
Then('I have the file {string} that says {string}', ({}, name: string, words: string) => {
  expect(file.name).toBe(name);
  expect(file.text).toContain(words);
});

When('my connection is lost', ({ factory }) => factory.connect(false));
When('my connection is back', ({ factory }) => factory.connect(true));
// A second after the connection is lost, the same words follow "Offline".
Then('the note shows {string}', ({ page }, words: string) => expect(page.getByRole('main').getByText(new RegExp(`^(Offline · )?${words}$`))).toBeVisible({ timeout: 30_000 }));
Then('the note {string} in {string} still says {string}', async ({ page }, title: string, project: string, words: string) => {
  await wordsSaved(page);
  await openPage(page, 'Board');
  await page.reload();
  await openNote(page, project, title);
  await noteSays(page, words);
});

When('I keep what the agent did in {string}', async ({ page }, title: string) => {
  await page.getByRole('main').getByRole('button', { name: title, exact: true }).click();
  await page.getByRole('button', { name: 'Approve these changes', exact: true }).click();
});
When('I let the agent combine the changes', async ({ page }) => {
  await page.getByRole('button', { name: 'Combine the changes', exact: true }).click();
  await page.getByRole('button', { name: 'Yes, combine the changes', exact: true }).click();
});
Then('the result says {string}', async ({ page }, words: string) => {
  await page.getByRole('link', { name: 'Review the combined changes', exact: true }).click({ timeout: 45_000 });
  await expect(page.getByRole('main').getByText(words, { exact: true })).toBeVisible();
});
Then('I can keep the combined changes', async ({ page }) => {
  await page.getByRole('button', { name: 'Keep these changes', exact: true }).click();
  await expect(page.getByRole('main').getByText('Kept. These changes are now in your notes.')).toBeVisible();
});

Given('the trip notes are in the database', ({ factory }) => { factory.tripNotes(); });
// openTripNote opens a trip note from the notebook's list. The trip's project also has code, so its page shows no notes.
async function openTripNote(page: Page, title: string) {
  await page.evaluate(() => { location.hash = '#notebook/trails'; });
  await page.getByRole('main').getByRole('link', { name: title, exact: true }).first().click();
  await expect(pageText(page)).toBeVisible();
}
When('I open the trip note {string}', ({ page }, title: string) => openTripNote(page, title));
When('I reload the page', async ({ page }) => {
  await wordsSaved(page);
  await page.reload();
  await expect(pageText(page)).toBeVisible();
});

// tabWith is the tab that was opened on a note, by the name the note had then.
const openTabs = new WeakMap<Page, Map<string, Page>>();
const tabWith = (page: Page, title: string) => openTabs.get(page)!.get(title)!;
Given('the trip notes {string} and {string} are open in two more tabs', async ({ page, factory }, first: string, second: string) => {
  const tabs = new Map<string, Page>();
  for (const title of [first, second]) {
    const tab = await page.context().newPage();
    await tab.goto(factory.url + '/ui');
    await expect(tab.getByRole('heading', { name: 'Board', exact: true })).toBeVisible();
    await openTripNote(tab, title);
    tabs.set(title, tab);
  }
  openTabs.set(page, tabs);
  await page.bringToFront();
});
// The server tells an open tab within fifteen seconds that its note has moved.
Then('the tab with {string} goes on as {string}', async ({ page }, before: string, after: string) => {
  const tab = tabWith(page, before);
  await expect.poll(() => decodeURIComponent(new URL(tab.url()).hash), { timeout: 25_000 }).toContain(`/${after}.md`);
  await addLine(tab, 'Bring pegs.');
  await wordsSaved(tab);
  await tab.reload();
  await noteSays(tab, 'Bring pegs.');
});
Then('the tab with {string} says that the note is gone and keeps its text', async ({ page }, title: string) => {
  const tab = tabWith(page, title);
  await expect(tab.getByRole('region', { name: 'Note not here any more' }).getByText('This note was renamed or removed. Copy your text to keep it.')).toBeVisible({ timeout: 25_000 });
  await noteSays(tab, 'Last bus at 6 pm.');
});
