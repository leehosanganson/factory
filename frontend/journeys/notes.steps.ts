import { expect, type Page } from '@playwright/test';
import { closeTicket, Given, openPage, openProject, Then, untilStored, When } from './shared.js';

const pageText = (page: Page) => page.getByRole('textbox', { name: 'Page text', exact: true });

// noteSays reads the note as a screen reader does: without the name that stands beside another writer's cursor.
const noteSays = (page: Page, words: string) => expect.poll(() => pageText(page).evaluate((note) => {
  const read = note.cloneNode(true) as HTMLElement;
  for (const hidden of read.querySelectorAll('[aria-hidden="true"]')) hidden.remove();
  return read.textContent;
})).toContain(words);
const linkTo = (page: Page, title: string) => pageText(page).getByText(title, { exact: true });

async function writeNote(page: Page, title: string) {
  await page.getByRole('button', { name: 'Add to project', exact: true }).click();
  await page.getByRole('button', { name: 'New note', exact: true }).click();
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
}

When('I write the note {string}', ({ page }, title: string) => writeNote(page, title));
Given('the note {string} that says {string}', async ({ page }, title: string, words: string) => {
  await writeNote(page, title);
  await pageText(page).click();
  await page.keyboard.type(words);
});
Given('it links to the note {string}', ({ page }, title: string) => link(page, title));
Then('{string} has the note {string}', async ({ page }, project: string, note: string) => {
  await closeTicket(page);
  await openProject(page, project);
  await expect(page.getByRole('link', { name: note, exact: true }).first()).toBeVisible();
});
Then('the note says {string}', ({ page }, words: string) => noteSays(page, words));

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
  await untilStored(async () => {
    await page.reload();
    await expect(page.getByRole('region', { name: 'Linked from' }).getByRole('link', { name: new RegExp(`^${from}`) })).toBeVisible({ timeout: 2000 });
  });
});

When('I leave the note', ({ page }) => openPage(page, 'Board'));
When('I change the note {string} to {string}', async ({ page }, title: string, words: string) => {
  await openNote(page, 'Garden', title);
  await pageText(page).click();
  await page.keyboard.press('Control+a');
  await page.keyboard.type(words);
});
When('I bring back the version before the last change of {string}', async ({ page }, title: string) => {
  const versions = page.getByRole('list', { name: 'Versions' }).getByRole('link');
  await untilStored(async () => {
    await openPage(page, 'Board');
    await openNote(page, 'Garden', title);
    await page.getByRole('link', { name: 'History', exact: true }).click();
    // The empty note, and one version for each time I left it.
    await expect(versions).toHaveCount(3, { timeout: 2000 });
  });
  await versions.nth(1).click();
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

When('{string} opens the note {string} in {string}', ({ teammates }, name: string, note: string, project: string) => openNote(teammates.get(name)!.page, project, note));
Then('I see that {string} is here', ({ page }, name: string) => expect(page.getByRole('button', { name: `Who is here: ${name}` })).toBeVisible());
When('I add the line {string}', ({ page }, words: string) => addLine(page, words));
When('{string} adds the line {string}', ({ teammates }, name: string, words: string) => addLine(teammates.get(name)!.page, words));
Then('{string} reads {string} in the note', ({ teammates }, name: string, words: string) => noteSays(teammates.get(name)!.page, words));

When('I add the picture {string}', async ({ page }, name: string) => {
  await addLine(page, '/pic');
  await expect(page.getByRole('option', { name: /picture/i }).first()).toBeVisible();
  const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.keyboard.press('Enter')]);
  await chooser.setFiles({ name, mimeType: 'image/png', buffer: await page.screenshot() });
});
Then('the note shows the picture {string}', async ({ page }, name: string) => {
  const picture = pageText(page).getByRole('img', { name, exact: true });
  // While the picture is being sent, the note already shows the copy on this computer.
  await expect.poll(() => picture.evaluate((shown: HTMLImageElement) => shown.naturalWidth > 0 && shown.src.startsWith('https:'))).toBe(true);
});
Then('{string} is in Assets', async ({ page }, name: string) => {
  await untilStored(async () => {
    await openPage(page, 'Board');
    await openPage(page, 'Assets');
    await expect(page.getByRole('list', { name: 'Assets' }).getByRole('link', { name, exact: true })).toBeVisible({ timeout: 2000 });
  });
});
