import { expect, test, type Page } from './fixture.js';
import { openReview, requestID, result, review } from './review-mock.js';

const title = 'Prepare sample settings';
const held = {
  state: 'held', provider: 'github', reason: 'secret', tries: 0, at: '2026-12-21T14:05:00Z', job_id: 'run-1',
  computer: { name: 'mac-mini', online: true }, can_allow: true, commit: 'b'.repeat(40), checked: true,
  findings_total: 2, findings: [
    { kind: 'GitHub token', path: 'config/settings.txt', line: 2 },
    { kind: 'Password', path: 'examples/local.env', line: 15 },
  ],
};

async function open(page: Page, overrides: Partial<typeof held> = {}) {
  const delivery = { ...held, ...overrides };
  return openReview(page, { thread: { title, mine: true, delivery, outcome: 'failed' },
    jobs: [result({ status: 'failed', delivery, download: true, pull_request: undefined,
      changes: held.findings.map(({ path }) => ({ path })), reply: 'Prepared sample settings.' })] });
}

const choice = (page: Page) => review(page).getByRole('region', { name: 'Outcome and next action' });
const send = (page: Page) => choice(page).getByRole('button', { name: 'Send anyway' });

test('held work shows locations and counts the findings not listed', async ({ page }) => {
  const findings = Array.from({ length: 20 }, (_, index) => ({ ...held.findings[0], line: index + 1 }));
  await open(page, { findings, findings_total: 23 });
  const list = review(page).getByRole('list', { name: 'Possible secrets' });
  await expect(list.getByRole('listitem')).toHaveCount(20);
  await expect(list.getByRole('listitem').last()).toContainText('config/settings.txt, line 20');
  await expect(review(page).getByText('3 more', { exact: true })).toBeVisible();
  await expect(send(page)).toBeInViewport();
});

test('an incomplete check without findings does not claim to have found a secret', async ({ page }) => {
  await open(page, { checked: false, findings: [], findings_total: 0 });
  await expect(review(page)).toContainText('Factory could not check all of it.');
  await expect(review(page)).not.toContainText('Possible secret');
  await expect(send(page)).toBeEnabled();
});

for (const online of [true, false]) test(`held work on the Board and in Inbox, online: ${online}`, async ({ page }) => {
  await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { notifications: [
    { id: 1, thread_id: requestID, title, status: 'done', created_at: held.at },
  ] } }));
  await open(page, { computer: { name: 'mac-mini', online }, can_allow: online });
  if (!online) {
    await expect(review(page)).toContainText('mac-mini is offline');
    await expect(send(page)).toHaveCount(0);
  }
  await page.evaluate(() => { location.hash = '#board'; });
  const card = page.locator('.request-card', { hasText: title });
  await expect(card.getByText('Possible secret')).toBeVisible();
  await expect(card.locator('[title$="waiting for you"]')).toHaveCount(online ? 1 : 0);
  await page.evaluate(() => { location.hash = '#inbox-title'; });
  await expect(page.getByRole('region', { name: online ? 'Needs you' : 'Earlier' })).toContainText('Possible secret');
});

for (const conflict of [false, true]) test(`release only the confirmed commit, conflict: ${conflict}`, async ({ page }) => {
  const mock = await open(page, { provider: 'gitlab' });
  let sends = 0;
  await page.route('**/ui/api/v1/jobs/run-1/publish', route => {
    sends++;
    expect(route.request().method()).toBe('POST');
    expect(route.request().postDataJSON()).toEqual({ allow_secrets: true, commit: held.commit });
    const delivery = conflict ? { ...held, provider: 'gitlab', commit: 'c'.repeat(40), findings: [], findings_total: 0, checked: false }
      : { ...held, provider: 'gitlab', state: 'sending' };
    mock.thread.delivery = mock.jobs[0].delivery = delivery;
    return conflict ? route.fulfill({ status: 409, json: { error: { code: 'secret_held' } } }) : route.fulfill({ status: 202, json: { delivery } });
  });
  await send(page).click();
  const dialog = page.getByRole('dialog', { name: 'Send to GitLab anyway?' });
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(send(page)).toBeFocused();
  expect(sends).toBe(0);
  await send(page).press('Enter');
  await dialog.getByRole('button', { name: 'Send anyway' }).click();
  await expect(review(page)).toContainText(conflict ? 'Factory could not check all of it.' : 'Sending to GitLab');
  await expect(review(page).getByRole('heading', { level: 2 })).toBeFocused();
  expect(sends).toBe(1);
});

test('Send back uses only the comment', async ({ page }) => {
  const mock = await open(page);
  const back = choice(page).getByRole('button', { name: 'Send back' });
  await back.click();
  const comment = page.locator('#thread-comment');
  await expect(comment).toBeFocused();
  await expect(comment).toHaveValue('');
  await comment.fill('Remove the credentials.');
  await back.click();
  await expect.poll(() => mock.bodies).toEqual(['Remove the credentials.']);
});

for (const [width, height] of [[390, 844], [820, 1180], [1133, 665], [1440, 900]]) {
  test.describe(`${width}px`, () => {
    test.use({ hasTouch: width < 1400, viewport: { width, height } });
    for (const colorScheme of ['light', 'dark'] as const) test(`held work in ${colorScheme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme });
      await open(page, { findings: [held.findings[0], { ...held.findings[1], path: `examples/${'development-'.repeat(6)}settings.env` }] });
      await expect(review(page)).toContainText('Possible secret. Work not sent.');
      for (const button of [send(page), choice(page).getByRole('button', { name: 'Send back' })]) {
        await expect(button).toBeInViewport();
        // The browser can measure 44px as a tiny fraction less.
        if (width < 1400) expect(Math.round((await button.boundingBox())!.height)).toBeGreaterThanOrEqual(44);
      }
      expect(await review(page).evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
      const dir = process.env.SECRET_CHECK_SHOTS;
      if (dir) await page.screenshot({ path: `${dir}/${width}-${colorScheme}.png`, animations: 'disabled' });
    });
  });
}
