import { expect, test, type Page } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

const refused = { state: 'refused', provider: 'github', reason: 'permission', tries: 1, at: '2026-12-21T14:05:00Z', job_id: 'run-1', computer: { name: 'mac-mini', online: true }, can_retry: true, can_check: false };
const uncertain = { ...refused, state: 'uncertain', can_retry: false, can_check: true };
const sending = { ...refused, state: 'sending', can_retry: false };
const away = { ...refused, can_retry: false, computer: { name: 'mac-mini', online: false } };
const again = { ...refused, tries: 2 };
const shots = process.env.WORK_COPY_SHOTS;

async function open(page: Page, delivery?: typeof refused, operator = false, large = false) {
  return openReview(page, { operator,
    thread: { mine: true, title: 'Add opening hours to the footer', delivery, outcome: 'failed', failure_reason: 'Time limit reached' },
    jobs: [result({ status: 'failed', delivery, download: !large, download_too_large: large, download_left_out: delivery ? undefined : 1,
      pull_request: undefined, changes: [{ path: 'index.html' }, { path: 'footer.css' }], reply: 'Added the weekend hours.' })],
  });
}

async function shot(page: Page, name: string) {
  if (shots) await page.screenshot({ path: `${shots}/${name}.png`, animations: 'disabled' });
}

for (const [name, delivery, words, action] of [
  ['refused', refused, 'GitHub refused it', 'Try again'], ['sending', sending, 'Sending to GitHub', ''],
  ['again', again, 'GitHub refused it twice', 'Try again'], ['uncertain', uncertain, 'May be on GitHub already', 'Check GitHub'],
  ['offline', away, 'mac-mini is offline', ''], ['unfinished', undefined, 'Time limit reached', 'Start again'],
  ['large', refused, 'GitHub refused it', 'Try again'],
] as const) test(`work copy: ${name}`, async ({ page }) => {
  await open(page, delivery, name === 'again', name === 'large');
  const ticket = review(page);
  await expect(ticket.getByText(words, { exact: true })).toBeVisible();
  await expect(ticket.getByText(delivery?.state === 'sending' ? 'Working' : delivery ? 'Needs you' : 'Run failed', { exact: true }).first()).toBeVisible();
  const download = ticket.getByRole('link', { name: /Download/ });
  if (name === 'large') {
    await expect(ticket.getByText('Too large to copy')).toBeVisible();
    await expect(download).toHaveCount(0);
  } else await expect(download).toHaveAttribute('href', '/ui/api/v1/jobs/run-1/download');
  if (!delivery) {
    await expect(ticket.getByText('Unfinished', { exact: true })).toBeVisible();
    await expect(ticket.getByText('1 left out')).toBeVisible();
    await expect(ticket.getByText('2 files')).toHaveCount(1);
    const restart = ticket.getByRole('button', { name: 'Start again' });
    expect((await restart.boundingBox())?.y).toBe((await download.boundingBox())?.y);
  }
  if (delivery) await expect(ticket.getByRole('button', { name: /1 passed/ })).toBeVisible();
  if (name === 'again') await expect(ticket.getByRole('link', { name: 'GitHub settings' })).toHaveAttribute('href', '#github');
  await expect(ticket.getByRole('button', { name: /^(Try again|Check GitHub|Start again)$/ })).toHaveText(action ? [action] : []);
  await shot(page, name);
  if (name === 'refused') {
    await page.locator('.peek-actions').getByRole('button', { name: 'More actions' }).click();
    await expect(page.getByText('Start again', { exact: true })).toBeVisible();
    await page.keyboard.press('Escape');
  }
  await page.evaluate(() => { location.hash = '#board'; });
  const card = page.locator('.request-card').filter({ hasText: 'Add opening hours' });
  await expect(card.getByText(words, { exact: true })).toBeVisible();
  if (name === 'offline') await expect(card.getByRole('link', { name: /Download/ })).toHaveAttribute('href', '/ui/api/v1/jobs/run-1/download');
  if (delivery && action) await expect(card.getByRole('button', { name: action })).toBeVisible();
  await shot(page, `${name}-board`);
});

test('a check with no answer does not enable a send', async ({ page }) => {
  await open(page, { ...uncertain, provider: 'gitlab' });
  await page.route('**/jobs/run-1/publication-check', route => route.fulfill({ status: 202, json: { delivery: { ...uncertain, provider: 'gitlab' } } }));
  await review(page).getByRole('button', { name: 'Check GitLab' }).click();
  await expect(page.getByText('No answer from GitLab.', { exact: true }).filter({ visible: true }).first()).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Try again' })).toHaveCount(0);
});

test('a double press sends the same change once, without running the agent', async ({ page }) => {
  const mock = await open(page, { ...again, provider: 'gitlab' });
  const ticket = review(page);
  await expect(ticket.getByText('GitLab refused it twice')).toBeVisible();
  await expect(ticket.getByText('GitLab settings')).toHaveCount(0);
  let sends = 0;
  await page.route('**/jobs/run-1/publish', route => {
    sends++;
    expect(route.request().method()).toBe('POST');
    expect(route.request().postData()).toBeNull();
    expect(!!route.request().headers()['x-csrf-token']).toBeTruthy();
    const delivery = { ...sending, provider: 'gitlab' };
    mock.thread.delivery = mock.jobs[0].delivery = delivery;
    return route.fulfill({ status: 202, json: { delivery } });
  });
  await ticket.getByRole('button', { name: 'Try again' }).dblclick();
  await expect(ticket.getByText('Sending to GitLab')).toBeVisible();
  await expect(ticket.getByRole('heading', { level: 2 })).toBeFocused();
  expect(sends).toBe(1);
  expect(mock.bodies).toEqual([]);
});

test('checking from the board finds the pull request without sending', async ({ page }) => {
  const mock = await open(page, uncertain);
  await page.route('**/jobs/run-1/publication-check', route => {
    expect(route.request().method()).toBe('POST');
    mock.thread.delivery = mock.thread.outcome = undefined;
    mock.jobs = [result({ download: true })];
    mock.thread.pull_request = mock.jobs[0].pull_request;
    return route.fulfill({ status: 202, json: {} });
  });
  await page.evaluate(() => { location.hash = '#board'; });
  await page.locator('.request-card').getByRole('button', { name: 'Check GitHub' }).click({ timeout: 3500 });
  await expect(page.locator('[data-lane="finished"]')).toContainText('Add opening hours');
  await shot(page, 'sent-board');
  await page.getByRole('button', { name: 'Add opening hours to the footer' }).click();
  await expect(review(page).getByRole('link', { name: /GitHub.*#3/ })).toBeVisible();
  await shot(page, 'sent');
});

for (const lost of [false, true]) test(`refresh after ${lost ? 'lost answer' : 'conflict'}`, async ({ page }) => {
  const mock = await open(page, refused);
  await page.route('**/jobs/run-1/publish', route => {
    mock.thread.delivery = mock.jobs[0].delivery = uncertain;
    return lost ? route.abort() : route.fulfill({ status: 409, json: { error: { code: 'delivery_uncertain' } } });
  });
  await review(page).getByRole('button', { name: 'Try again' }).click({ timeout: 3500 });
  await expect(review(page).getByRole('button', { name: 'Check GitHub' })).toBeVisible();
  await expect(page.getByText(lost ? 'No answer from Factory.' : 'Check GitHub before trying again.', { exact: true }).filter({ visible: true }).first()).toBeVisible();
});

for (const [width, height] of [[390, 844], [820, 1180], [1133, 665], [1440, 900]]) {
  test.describe(`${width}px`, () => {
    test.use({ hasTouch: width < 1400, viewport: { width, height } });
    for (const colorScheme of ['light', 'dark'] as const) test(`repeat refusal at 107% in ${colorScheme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme });
      await open(page, again, true);
      await page.evaluate(() => document.documentElement.style.setProperty('font-size', '107%', 'important'));
      const ticket = review(page);
      const retry = ticket.getByRole('button', { name: 'Try again' });
      await expect(retry).toBeInViewport();
      for (const target of [retry, ticket.getByRole('link', { name: /Download/ }), ticket.getByRole('link', { name: 'GitHub settings' })]) {
        const box = (await target.boundingBox())!;
        expect(box.x + box.width).toBeLessThanOrEqual(width);
        if (width < 1400) expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
      }
      await shot(page, `${width}-${colorScheme}`);
    });
  });
}
