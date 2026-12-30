import { expect, test, type Page } from './fixture.js';
import { openReview, requestID, result, review } from './review-mock.js';

const refused = { state: 'refused', provider: 'github', reason: 'permission', tries: 1, at: '2026-12-21T14:05:00Z', job_id: 'run-1', computer: { name: 'mac-mini', online: true }, can_retry: true, can_check: false };
const uncertain = { ...refused, state: 'uncertain', can_retry: false, can_check: true };
const sending = { ...refused, state: 'sending', can_retry: false };
const away = { ...refused, can_retry: false, computer: { name: 'mac-mini', online: false } };
const again = { ...refused, tries: 2 };
const shots = process.env.WORK_COPY_SHOTS;

async function open(page: Page, delivery?: typeof refused & { queued?: boolean; message?: string }, operator = false, large = false) {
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
  ['waiting', { ...sending, queued: true, computer: away.computer }, 'Waiting for mac-mini', ''],
  ['again', again, 'GitHub refused it twice', 'Try again'], ['uncertain', uncertain, 'May be on GitHub already', 'Check GitHub'],
  ['offline', away, 'mac-mini is offline', ''], ['unfinished', undefined, 'Time limit reached', 'Start again'],
  ['missing', { ...refused, reason: 'missing' }, 'No pull request found on GitHub', 'Try again'],
  ['missing correction', { ...refused, reason: 'change_missing' }, 'Factory could not confirm this change.', 'Try again'],
  ['workflows', { ...refused, reason: 'workflows' }, 'GitHub does not let Factory change workflow files. Allow Workflows for the GitHub app or token, or download the change.', 'Try again'],
  ['large', refused, 'GitHub refused it', 'Try again'],
  ['older computer', { ...sending, queued: true, message: 'This computer needs an update.' }, 'This computer needs an update.', ''],
  ['changed', { ...refused, message: 'The pull request changed. Review it on GitHub.' }, 'The pull request changed. Review it on GitHub.', 'Try again'],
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
    await expect(ticket.getByText('1 file not in download')).toBeVisible();
    await expect(ticket.getByText('2 files')).toHaveCount(1);
    const restart = ticket.getByRole('button', { name: 'Start again' });
    expect((await restart.boundingBox())?.y).toBe((await download.boundingBox())?.y);
  }
  if (delivery) await expect(ticket.getByRole('button', { name: /1 passed/ })).toBeVisible();
  if (name === 'again') await expect(ticket.getByRole('link', { name: 'GitHub settings' })).toHaveAttribute('href', '#github');
  await expect(ticket.getByRole('button', { name: /^(Try again|Check GitHub|Start again)$/ })).toHaveText(action ? [action] : []);
  await shot(page, name);
  if (name === 'refused' || name === 'offline' || name === 'waiting') {
    await page.locator('.peek-actions').getByRole('button', { name: 'More actions' }).click();
    await expect(page.getByText('Start again', { exact: true })).toBeVisible();
    if (name === 'waiting') await expect(page.getByText('Complete', { exact: true })).toBeVisible();
    await page.keyboard.press('Escape');
  }
  await page.evaluate(() => { location.hash = '#board'; });
  const card = page.locator('.request-card').filter({ hasText: 'Add opening hours' });
  await expect(card.getByText(name === 'workflows' ? 'GitHub refused it' : words, { exact: true })).toBeVisible();
  await expect(card.getByRole('link', { name: /Download/ })).toHaveCount(0);
  await expect(card.getByRole('button', { name: /^(Try again|Check GitHub|Start again)$/ })).toHaveCount(0);
  await shot(page, `${name}-board`);
});

test('a pending check waits for an answer', async ({ page }) => {
  const mock = await open(page, uncertain);
  await page.route('**/jobs/run-1/publication-check', route => {
    const delivery = { ...sending, checking: true };
    mock.thread.delivery = mock.jobs[0].delivery = delivery;
    return route.fulfill({ status: 202, json: { delivery } });
  });
  await review(page).getByRole('button', { name: 'Check GitHub' }).click();
  await expect(review(page).getByText('Checking GitHub')).toBeVisible();
  await expect(page.getByText('No answer from GitHub.')).toHaveCount(0);
  mock.thread.delivery = mock.jobs[0].delivery = { ...uncertain, at: '2026-12-21T14:06:00Z' };
  await expect(page.getByText('No answer from GitHub.', { exact: true }).filter({ visible: true }).first()).toBeVisible({ timeout: 15000 });
});

test('checking an unconfirmed correction enables another try', async ({ page }) => {
  const mock = await open(page, uncertain);
  const ticket = review(page);
  await page.route('**/jobs/run-1/publication-check', route => {
    expect(route.request().method()).toBe('POST');
    const delivery = { ...sending, checking: true };
    mock.thread.delivery = mock.jobs[0].delivery = delivery;
    return route.fulfill({ status: 202, json: { delivery } });
  });
  await expect(ticket.getByRole('button', { name: 'Try again' })).toHaveCount(0);
  await ticket.getByRole('button', { name: 'Check GitHub' }).click();
  await expect(ticket.getByText('Checking GitHub')).toBeVisible();
  mock.thread.delivery = mock.jobs[0].delivery = { ...refused, reason: 'change_missing', at: '2026-12-21T14:06:00Z' };
  await expect(ticket.getByText('Factory could not confirm this change.', { exact: true })).toBeVisible({ timeout: 15000 });
  await expect(ticket.getByRole('button', { name: 'Try again' })).toBeEnabled();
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

test('checking in the ticket finds the pull request without sending', async ({ page }) => {
  const mock = await open(page, uncertain);
  await page.route('**/jobs/run-1/publication-check', route => {
    expect(route.request().method()).toBe('POST');
    mock.thread.delivery = mock.thread.outcome = undefined;
    mock.jobs = [result({ download: true })];
    mock.thread.pull_request = mock.jobs[0].pull_request;
    return route.fulfill({ status: 202, json: {} });
  });
  await review(page).getByRole('button', { name: 'Check GitHub' }).click();
  await expect(review(page).getByRole('link', { name: /#3/ })).toBeVisible();
  await page.evaluate(() => { location.hash = '#board'; });
  await expect(page.locator('[data-lane="finished"]')).toContainText('Add opening hours');
  await shot(page, 'sent-board');
  await page.getByRole('button', { name: 'Add opening hours to the footer' }).click();
  await expect(review(page).getByRole('link', { name: /#3/ })).toBeVisible();
  await shot(page, 'sent');
});

test('slow refresh on the ticket blocks another send', async ({ page }) => {
  const mock = await open(page, refused);
  const view = review(page);
  const retry = view.getByRole('button', { name: 'Try again' });
  await expect(retry).toBeVisible();
  let sends = 0;
  let release!: () => void;
  const slow = new Promise<void>(resolve => { release = resolve; });
  const read = '**/threads/' + requestID;
  await page.route(read, async route => {
    await slow;
    await route.fallback();
  });
  await page.route('**/jobs/run-1/publish', route => {
    sends++;
    mock.thread.delivery = mock.jobs[0].delivery = uncertain;
    return route.fulfill({ status: 409, json: { error: { code: 'delivery_uncertain' } } });
  });
  const refreshing = page.waitForRequest(read);
  await retry.click();
  await refreshing;
  try {
    await expect(view.getByRole('button', { name: /^(Sending…|Try again)$/ })).toBeDisabled({ timeout: 1000 });
  } finally { release(); }
  await expect(view.getByRole('button', { name: 'Check GitHub' })).toBeVisible();
  expect(sends).toBe(1);
});

test('a send stays off until a read works, in the ticket', async ({ page }) => {
  await open(page, refused);
  await page.route('**/jobs/run-1/publish', route => route.abort());
  let failing = false;
  let failed = 0;
  await page.route('**/threads/' + requestID, route => {
    if (!failing) return route.fallback();
    failed++;
    return route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Factory is busy.' } } });
  });
  failing = true;
  await review(page).getByRole('button', { name: 'Try again' }).click();
  await expect.poll(() => failed).toBeGreaterThan(0);
  await expect(review(page).getByRole('button', { name: 'Sending…' })).toBeDisabled();
  failing = false;
  await expect(review(page).getByRole('button', { name: 'Try again' })).toBeEnabled({ timeout: 10_000 });
});

test('a refused follow-up keeps the earlier change available for review', async ({ page }) => {
  await openReview(page, { thread: { mine: true, outcome: 'failed', delivery: refused },
    jobs: [result({ id: 'earlier' }), result({ status: 'failed', pull_request: undefined, delivery: refused })] });
  const decision = review(page).getByRole('region', { name: 'Outcome and next action' });
  const failed = review(page).locator('.thread-block[data-status=failed]');
  await expect(failed.getByText('GitHub refused it')).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Approve earlier result', exact: true })).toBeVisible();
  await expect(review(page).getByRole('button', { name: 'Send back' })).toBeVisible();
  await expect(decision).toContainText('Approve merges the pull request from an earlier run.');
  await shot(page, 'earlier');
});

const held = { ...refused, state: 'held', reason: 'secret', can_retry: false, can_allow: false, commit: 'a'.repeat(40), checked: true, findings_total: 1, findings: [{ kind: 'Password', path: 'app.go', line: 4 }] };
for (const width of [1280, 390]) for (const [delivery, words] of [
  [{ ...again, can_retry: false }, 'GitHub refused it twice'], [{ ...uncertain, can_check: false }, 'May be on GitHub already'], [held, 'Possible secret. Work not sent.'],
] as const) test(`a completed ticket still names kept work: ${delivery.state} at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 800 });
  const thread = { mine: true, title: 'Add opening hours to the footer', outcome: 'failed', failure_reason: 'The provider refused the push', completed_at: refused.at };
  await openReview(page, { operator: true, thread, jobs: [result({ status: 'failed', delivery, download: true, pull_request: undefined })] });
  const ticket = review(page);
  await expect(ticket.getByText(words, { exact: true })).toBeVisible();
  await expect(ticket.locator('.ticket-state')).toHaveText('Done');
  await expect(ticket.getByRole('button', { name: /^(Try again|Check GitHub|Send anyway|Start again|Send back|Send changes)$/ })).toHaveCount(0);
  await expect(ticket.getByRole('link', { name: 'GitHub settings' })).toHaveCount(0);
  await expect(ticket.getByRole('link', { name: /Download/ })).toBeVisible();
  for (const region of await page.locator('[data-announcer]').all()) await expect(region).not.toContainText(delivery === held ? 'Possible secret' : words);
  await page.getByRole('link', { name: 'Open full page' }).click();
  await expect(page.getByRole('region', { name: 'Ticket review' }).getByText(words, { exact: true })).toBeVisible();
  await page.evaluate(() => { location.hash = '#board'; });
  const card = page.locator('[data-lane="done"] .request-card', { hasText: thread.title });
  await expect(card).toBeVisible();
  await expect(card.getByText(words, { exact: true })).toHaveCount(0);
  await expect(card.getByRole('button', { name: /^(Try again|Check GitHub)$/ })).toHaveCount(0);
  await expect(card.locator('.turn-face')).toHaveCount(0);
});

test('completing a ticket whose send waits is not read out as a refusal', async ({ page }) => {
  const mock = await open(page, { ...sending, queued: true, computer: away.computer });
  const ticket = review(page);
  await expect(ticket.getByText('Waiting for mac-mini', { exact: true })).toBeVisible();
  await page.evaluate(() => {
    const said: string[] = [];
    (window as unknown as { said: string[] }).said = said;
    for (const region of document.querySelectorAll('[data-announcer]')) new MutationObserver(() => said.push(region.textContent || '')).observe(region, { childList: true, characterData: true, subtree: true });
  });
  mock.thread.completed_at = refused.at;
  mock.thread.delivery = undefined;
  mock.jobs[0].delivery = { ...refused, can_retry: false };
  await expect(ticket.getByText('GitHub refused it', { exact: true })).toBeVisible({ timeout: 15000 });
  await expect(ticket.locator('.ticket-state')).toHaveText('Done');
  await page.waitForTimeout(500);
  expect((await page.evaluate(() => (window as unknown as { said: string[] }).said)).join(' ')).not.toContain('GitHub refused it');
});

for (const delivery of [away, { ...uncertain, can_check: false }]) test('no turn without a delivery action: ' + delivery.state, async ({ page }) => {
  const title = 'Add opening hours to the footer';
  await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { notifications: [
    { id: 1, thread_id: requestID, title, status: 'done', created_at: refused.at },
  ] } }));
  await open(page, delivery);
  await page.evaluate(() => { location.hash = '#board'; });
  const card = page.locator('.request-card', { hasText: title });
  await expect(card).toBeVisible();
  await expect.soft(card.locator('.turn-face')).toHaveCount(0, { timeout: 800 });
  await expect.soft(page.getByRole('button', { name: 'Waiting for you: 1' })).toHaveCount(0, { timeout: 800 });
  await page.evaluate(() => { location.hash = '#inbox-title'; });
  await expect(page.getByRole('region', { name: 'Earlier' })).toContainText(title);
});

test('a person who can send again has the turn, also when a teammate is assigned', async ({ page }) => {
  await openReview(page, { thread: { mine: true, owner: 'priya', owner_name: 'Priya', delivery: refused }, jobs: [result({ status: 'failed', delivery: refused, pull_request: undefined })] });
  await page.evaluate(() => { location.hash = '#board'; });
  await expect(page.getByRole('button', { name: 'Waiting for you: 1' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Needs you' })).toBeVisible();
});

test('the first delivery line clears the ticket divider', async ({ page }) => {
  await open(page, refused);
  const ticket = review(page);
  const divider = (await ticket.locator('.ticket-facts').boundingBox())!;
  const line = (await ticket.getByText('GitHub refused it').boundingBox())!;
  expect(line.y - divider.y - divider.height).toBeGreaterThanOrEqual(12);
});

for (const width of [1440, 390]) test(`the Board list row leaves recovery to the ticket at ${width}`, async ({ page }) => {
  await page.setViewportSize({ width, height: 900 });
  const mock = await open(page, refused);
  // On a computer Done is rows only while a ticket is open.
  mock.thread.completed_at = refused.at;
  if (width === 390) await page.evaluate(() => { location.hash = '#board'; });
  const card = page.locator('.ticket-rows .request-card');
  await expect(card).toBeVisible({ timeout: 10_000 });
  await expect(card.getByRole('button', { name: 'Try again' })).toHaveCount(0);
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
      // Measure the controls after the sheet reaches its final size.
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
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
