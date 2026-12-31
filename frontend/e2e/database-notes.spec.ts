import { expect, test, type Page, type Route } from './fixture.js';
import { signIn } from './tickets-mock.js';
import { expectNoHorizontalScroll, settle } from './notebook-screens.js';

function note(id: string, text = 'Look east.') {
  const current = { path: `pages/${id}.md`, text };
  return { id, title: id, seen: 'old', path: current.path, status: 'changed', regions: [], choice: false, original: current, current, proposed: 'Look west.', combined: 'Look west.' };
}
const review = { agent: 'Pip', pictures: [], kept: false, truncated: false };
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
async function open(page: Page, answer: (route: Route) => Promise<void>) {
  await page.route('**/ui/api/v1/folder/notebooks', route => route.fulfill({ json: { notebooks: [{ name: 'trails', title: 'Trails' }] } }));
  await page.route('**/trails/results/trip**', answer);
  await signIn(page, test.info());
  await page.evaluate(() => { location.hash = '#notebook/trails/result/trip'; });
}
async function picture(page: Page, name: string) {
  if (process.env.NOTE_PROOF) await page.screenshot({ path: `../bin/pictures/${name}.png`, animations: 'disabled', fullPage: true });
}

test('a changed note needs another pick; retries keep the other choices', async ({ page }) => {
  let reads = 0, writes = 0;
  const requests: unknown[] = [];
  await open(page, async route => {
    if (route.request().method() === 'GET') {
      if (++reads === 1) return route.abort();
      return route.fulfill({ json: { ...review, pages: [note('Lake'), { ...note('Hill'), seen: reads === 2 ? 'old' : 'new' }] } });
    }
    const { decisions } = route.request().postDataJSON();
    requests.push(decisions);
    switch (++writes) {
      case 1: return route.fulfill({ status: 409, json: { error: { code: 'notes_changed' }, notes: ['Hill'] } });
      case 2: return route.abort();
      case 3: return route.fulfill({ status: 500, json: { error: { message: 'Try again.' } } });
      default: return route.fulfill({ json: { kept: false, decisions } });
    }
  });
  await button(page, 'Try again').click();
  const confirm = button(page, 'Confirm');
  const lake = page.getByRole('group', { name: 'Lake' });
  const drop = lake.getByRole('button', { name: 'Drop' });
  await expect(page.locator('.note-words del').first()).toContainText('east');
  await expect(page.locator('.note-words ins').first()).toContainText('west');
  await drop.click();
  await confirm.click();
  await expect(page.getByRole('listitem').filter({ hasText: 'Hill' })).toBeFocused();
  await expect(confirm).toBeDisabled();
  await expect(drop).toHaveAttribute('aria-pressed', 'true');
  await picture(page, 'changed');
  await page.getByRole('group', { name: 'Hill' }).getByRole('button', { name: 'Drop' }).click();
  for (let i = 0; i < 2; i++) {
    await confirm.click();
    await expect(page.locator('.review [data-message="error"]')).toBeVisible();
    await expect(drop).toHaveAttribute('aria-pressed', 'true');
    await expect(confirm).toBeEnabled();
  }
  await picture(page, 'retry');
  await confirm.click();
  await expect(page.getByText('Discarded. These changes are not in your notes.')).toBeVisible();
  await picture(page, 'discarded');
  expect(requests.slice(1)).toEqual(Array(3).fill([{ id: 'Lake', seen: 'old', pick: 'drop' }, { id: 'Hill', seen: 'new', pick: 'drop' }]));
});

test('an empty proposal offers no decision', async ({ page }) => {
  await open(page, route => route.fulfill({ json: { ...review, pages: [] } }));
  await expect(page.getByText('No pages changed.')).toBeVisible();
  await expect(button(page, 'Confirm')).toHaveCount(0);
  await picture(page, 'empty');
});

test('another reviewer finished first', async ({ page }) => {
  const result = { kept: false, decisions: [{ id: 'Lake', seen: 'old', pick: 'drop' }] };
  let finished = false;
  await open(page, route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { ...review, pages: [note('Lake')], result: finished ? result : undefined } });
    finished = true;
    return route.fulfill({ status: 409, json: { error: { code: 'result_decided' }, result } });
  });
  await button(page, 'Confirm').click();
  await expect(page.getByText('Dropped')).toBeVisible();
  await expect(button(page, 'Confirm')).toHaveCount(0);
  await picture(page, 'already-decided');
});

test('review disappears when access is lost', async ({ page }) => {
  await open(page, route => route.request().method() === 'GET' ? route.fulfill({ json: { ...review, pages: [note('Lake')] } })
    : route.fulfill({ status: 404, json: { error: { code: 'not_found' } } }));
  await button(page, 'Confirm').click();
  await expect(page.getByText('This result is no longer saved.', { exact: false })).toBeVisible();
  await expect(page.getByText('Lake')).toHaveCount(0);
  await picture(page, 'access-lost');
});

test('taken name, renamed and removed notes, version pictures and keyboard choices', async ({ page }) => {
  const path = 'pages/New.md';
  const conflict = { ...note('New'), choice: true, combined: null };
  const pages = [
    { ...conflict, status: 'renamed', original: { path: 'pages/Old.md', text: 'Hello' }, current: { path: 'pages/Other.md', text: 'Hello' }, occupied: { path, text: 'Taken' } },
    { ...conflict, id: 'gone', title: 'Gone', current: null },
    { ...conflict, id: 'pics', title: 'Pictures', current: { path, text: '![Mine](old.png)' }, proposed: '![Agent](new.png)' },
    note('Long'.repeat(30), 'word'.repeat(150)),
  ];
  await page.route('**/pictures/old.png', route => route.fulfill({ path: 'public/icon-192.png' }));
  await open(page, route => route.request().url().endsWith('new.png') ? route.fulfill({ path: 'public/icon-192.png' }) : route.fulfill({ json: { ...review, pages } }));
  await button(page, 'Drop').click();
  await button(page, 'Accept all').click();
  await expect(button(page, 'Keep')).toHaveAttribute('aria-pressed', 'true');
  const confirm = button(page, 'Confirm');
  await expect(confirm).toBeDisabled();
  for (const choose of await button(page, 'Choose version').all()) await choose.press('Enter');
  const taken = page.getByRole('radiogroup', { name: 'New' });
  await expect(taken.getByText('Name taken by New')).toBeVisible();
  await expect(taken.getByText('Renamed to Other')).toBeVisible();
  await expect(taken.getByRole('radio')).toHaveCount(1);
  await taken.getByRole('radio').press('Space');
  const gone = page.getByRole('radiogroup', { name: 'Gone' });
  await expect(gone.getByText('Note removed')).toBeVisible();
  await gone.getByRole('radio').first().press('ArrowDown');
  await expect(gone.getByRole('radio', { name: 'Pip’s version' })).toBeChecked();
  const pics = page.getByRole('radiogroup', { name: 'Pictures' });
  await expect(pics.getByAltText('Mine')).toHaveAttribute('src', /trails\/pictures\/old.png/);
  await expect(pics.getByAltText('Agent')).toHaveAttribute('src', /results\/trip\/pictures\/after\/new.png/);
  await pics.getByRole('radio').first().check();
  await expect(confirm).toBeEnabled();
  await expect(page.locator('.note-words ins')).toContainText('Look west.');
  for (const [width, height] of [[390, 844], [820, 1180], [1133, 665], [1280, 900]]) {
    await page.setViewportSize({ width, height });
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await settle(page);
      await expectNoHorizontalScroll(page);
      await picture(page, `versions-${width}-${colorScheme}`);
    }
  }
});
