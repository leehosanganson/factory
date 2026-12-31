import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { expect, test } from './fixture.js';
import { openReview, result, review } from './review-mock.js';

// Each check says its result and its time and opens what it printed; Approve says which branch it merges into.
const passed = { name: 'tests', outcome: 'passed', output: 'ok  \texample.com/site\t0.2s', duration_ms: 12_400 };
const failed = { name: 'lint', outcome: 'failed', output: 'greet.go:12: unused variable <b>name</b>\n<img src=x onerror="document.title=\'hacked\'">', duration_ms: 65_000 };
const long = { name: 'tests', outcome: 'failed', output: Array.from({ length: 60 }, (_, line) => `line ${line + 1} of the test run`).join('\n'), output_truncated: true, duration_ms: 3_840_000 };
const checked = (...checks: object[]) => result({ verification: { checks } });
const row = (page: Page, name: string) => review(page).locator('.check-results').getByRole('button', { name });
const output = (page: Page, name: string) => review(page).getByRole('region', { name: name + ' output', exact: true });
const sideways = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);

test('a check shows its time and opens what it printed, with the keyboard too', async ({ page }) => {
  await openReview(page, { jobs: [checked(passed, { name: 'website', outcome: 'passed', duration_ms: 400 }, { name: 'build', outcome: 'passed' })] });
  await expect(review(page).locator('.check-results')).toHaveCount(0);
  await review(page).locator('.check-mark').click();
  await expect(review(page).locator('.check-results > li')).toHaveText(['Project tests passed. 12s', 'Website pages and links passed. <1s', 'Project build passed.']);
  // Only the check that printed something opens.
  await expect(review(page).locator('.check-results').getByRole('button')).toHaveCount(1);
  const tests = row(page, 'Project tests passed. 12s');
  await expect(tests).toHaveAttribute('aria-expanded', 'false');
  await expect(output(page, 'Project tests')).toHaveCount(0);
  await tests.focus();
  await page.keyboard.press('Enter');
  await expect(tests).toHaveAttribute('aria-expanded', 'true');
  await expect(output(page, 'Project tests')).toHaveText('ok example.com/site 0.2s');
  await page.keyboard.press('Tab');
  await expect(output(page, 'Project tests')).toBeFocused();
  await page.keyboard.press('Shift+Tab');
  await page.keyboard.press('Space');
  await expect(output(page, 'Project tests')).toHaveCount(0);
});

test('a failed check starts open, and what it printed stays text', async ({ page }) => {
  await openReview(page, { jobs: [checked(passed, failed)] });
  await expect(row(page, 'Project lint check failed. 1m 5s')).toHaveAttribute('aria-expanded', 'true');
  await expect(output(page, 'Project lint check')).toContainText('unused variable <b>name</b>');
  await expect(output(page, 'Project lint check')).toContainText('<img src=x');
  await expect(output(page, 'Project lint check').locator('*')).toHaveCount(0);
  await expect(page).not.toHaveTitle(/hacked/);
  // The check that passed is one press away and starts closed.
  await expect(row(page, 'Project tests')).toHaveCount(0);
  await review(page).locator('.check-mark').click();
  await expect(row(page, 'Project tests passed. 12s')).toHaveAttribute('aria-expanded', 'false');
  await row(page, 'Project lint check').click();
  await expect(output(page, 'Project lint check')).toHaveCount(0);
});

test('a check that did not finish has a warning mark, and its words are for screen readers', async ({ page }) => {
  const detail = 'Time ran out (checks share 40% of the remaining run time).';
  await openReview(page, { jobs: [checked({ name: 'tests', outcome: 'not_completed', detail, output: 'still waiting', duration_ms: 600_000 })] });
  await expect(review(page).getByText(detail)).toBeVisible();
  await expect(row(page, 'Project tests did not finish. 10m')).toBeVisible();
  await expect(review(page).locator('.check-name > span').first()).toHaveClass('visually-hidden');
  await expect(review(page).locator('.check-time')).toHaveText('10m');
  await expect(output(page, 'Project tests')).toHaveText('still waiting');
});

for (const width of [1280, 390]) {
  test(`long output starts at its end and scrolls inside itself at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const wide = { ...long, output: long.output + '\n' + 'x'.repeat(400) };
    await openReview(page, { jobs: [checked(wide)] });
    const block = output(page, 'Project tests');
    await expect(block).toBeVisible();
    await expect(block).toHaveText(/^…/);
    // The box holds whole lines and starts on one, so no line is cut in half.
    expect(await block.evaluate((element) => [element.clientHeight % 20, element.scrollTop % 20])).toEqual([0, 0]);
    await expect(review(page).locator('.check-time')).toHaveText('1h 4m');
    const box = await block.evaluate((element) => ({ below: element.scrollHeight - element.clientHeight - element.scrollTop, above: element.scrollTop, beside: element.scrollWidth - element.clientWidth }));
    expect(box.below).toBeLessThanOrEqual(1);
    expect(box.above).toBeGreaterThan(100);
    expect(box.beside).toBe(0);
    // The top fades while there is more above.
    const fade = () => block.evaluate((element) => getComputedStyle(element).getPropertyValue('--output-fade'));
    await expect.poll(fade).toBe('40px');
    expect(await sideways(page)).toBe(0);
    await block.focus();
    await page.keyboard.press('Home');
    await expect.poll(() => block.evaluate((element) => element.scrollTop)).toBe(0);
    await expect.poll(fade).toBe('0px');
    if (width === 390) expect((await row(page, 'Project tests').boundingBox())!.height).toBeGreaterThanOrEqual(44);
  });
}

test('output behind the fold also starts at its end', async ({ page }) => {
  const checks = Array.from({ length: 6 }, (_, index) => ({ ...long, name: `check-0${index + 1}` }));
  await openReview(page, { jobs: [checked(...checks)] });
  await review(page).getByText('1 more check, 1 did not pass', { exact: true }).click();
  const block = output(page, 'Project check 6');
  await expect(block).toBeVisible();
  expect(await block.evaluate((element) => element.scrollTop)).toBeGreaterThan(100);
});

test('a check whose last lines were blank says that its output was cut', async ({ page }) => {
  await openReview(page, { jobs: [checked({ name: 'tests', outcome: 'failed', output_truncated: true, duration_ms: 2_000 })] });
  await expect(row(page, 'Project tests failed. 2s')).toHaveAttribute('aria-expanded', 'true');
  await expect(output(page, 'Project tests')).toHaveText('…');
});

test('every chevron of the checks is the same size and stands at the right edge', async ({ page }) => {
  await openReview(page, { jobs: [checked(...Array.from({ length: 7 }, (_, index) => ({ ...passed, name: `check-0${index + 1}` })))] });
  await review(page).locator('.check-mark').click();
  const chevrons = review(page).locator('.check-results button > svg:last-child, .more-checks > summary > svg');
  await expect(chevrons).toHaveCount(6);
  // The fold is a row like the others.
  const fold = review(page).locator('.more-checks > summary');
  await expect(fold).toHaveCSS('font-weight', '400');
  expect((await fold.boundingBox())!.height).toBe((await review(page).locator('.check-row').first().boundingBox())!.height);
  const boxes = await Promise.all((await chevrons.all()).map(async (chevron) => (await chevron.boundingBox())!));
  for (const box of boxes) {
    expect(box.width).toBe(16);
    expect(box.x).toBeCloseTo(boxes[0].x, 0);
  }
  await expect(review(page).getByText('2 more checks', { exact: true })).toBeVisible();
});

test('on a phone the link and checks precede the shared Send back and Approve row', async ({ page }) => {
  // The sheet slides in, which would move what is measured.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: 390, height: 844 });
  const pull_request = { url: 'https://github.com/example/site/pull/16', number: 16, can_merge: true, review: { state: 'waiting', base: 'release/2026-12-long-running-branch' } };
  const mock = await openReview(page, { jobs: [result({ pull_request, verification: { checks: [failed] } })] });
  const box = async (locator: ReturnType<typeof review>) => (await locator.boundingBox())!;
  const approve = review(page).getByRole('button', { name: 'Approve', exact: true });
  const ask = review(page).getByRole('button', { name: 'Check this work', exact: true });
  const link = review(page).locator('.decision-actions .pr-link');
  const sendBack = review(page).getByRole('button', { name: 'Send back', exact: true });
  const [first, second, below] = [await box(approve), await box(sendBack), await box(link)];
  const check = await box(ask);
  expect(check.width).toBeLessThan(first.width);
  expect(check.height).toBeGreaterThanOrEqual(44);
  expect(check.y + check.height).toBeLessThanOrEqual(first.y);
  expect([second.y, second.width, second.height]).toEqual([first.y, first.width, first.height]);
  const row = await box(review(page).locator('.choice-buttons'));
  expect(second.x).toBe(row.x);
  expect(first.x + first.width).toBe(row.x + row.width);
  expect(below.y + below.height).toBeLessThanOrEqual(first.y);
  // A passing check leaves the same decision row.
  mock.jobs = [result({ pull_request, verification: { checks: [passed] } })];
  await page.reload();
  await expect(ask).toHaveCount(0);
  expect(await box(approve)).toMatchObject({ width: first.width, height: first.height });
  expect(await box(sendBack)).toMatchObject({ width: second.width, height: second.height, y: (await box(approve)).y });
  expect((await box(link)).y + (await box(link)).height).toBeLessThanOrEqual((await box(approve)).y);
  expect(await sideways(page)).toBe(0);
  // Who does the work stands with the status, above the decision.
  const assignee = review(page).locator('.request-context').getByRole('button', { name: /^Assignee:/ });
  expect((await box(assignee)).y).toBeLessThan((await box(approve)).y);
});

test('Approve names the branch the pull request goes into', async ({ page }) => {
  const pull = (base?: string) => ({ url: 'https://github.com/example/site/pull/16', number: 16, can_merge: true, review: { state: 'approved', base } });
  const mock = await openReview(page, { jobs: [result({ pull_request: pull('main'), verification: { checks: [] } })] });
  const link = review(page).locator('.decision-actions .pr-link');
  await expect(link).toHaveText('Review PR #16');
  await expect(link.locator('svg')).toHaveCount(0);
  await expect(link).toHaveAccessibleName('Review changes, pull request #16 into main');
  await expect(review(page).locator('.ticket-choice').getByText('Into main', { exact: true })).toBeInViewport();
  const approve = review(page).getByRole('button', { name: 'Approve', exact: true });
  await expect(approve).toHaveAttribute('title', 'Merges pull request 16 into main');
  await approve.click();
  await expect(page.getByRole('group', { name: 'Approve anyway?', exact: true })).toContainText('If you approve, pull request #16 is merged into main.');
  // A branch Factory does not know is left out.
  mock.jobs = [result({ pull_request: pull(), verification: { checks: [] } })];
  await page.reload();
  await expect(link).toHaveAccessibleName('Review changes, pull request #16');
  await approve.click();
  await expect(page.getByRole('group', { name: 'Approve anyway?', exact: true })).toContainText('If you approve, pull request #16 is merged.');
});

for (const scheme of ['light', 'dark'] as const) {
  for (const width of [1280, 390]) {
    test(`check output fits and stays readable in ${scheme} at ${width} px`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await page.setViewportSize({ width, height: 900 });
      const pull_request = { url: 'https://github.com/example/site/pull/16', number: 16, can_merge: true, review: { state: 'waiting', base: 'main' } };
      const many = ['tests', 'lint', 'vet', 'build', 'website', 'check-01', 'check-02', 'check-03'].map((name, index) => ({ name, outcome: 'passed', duration_ms: 900 + index * 7_300, ...(name === 'website' ? {} : { output: 'ok' }) }));
      const states = { passed: [passed, { ...passed, name: 'vet', duration_ms: 3_000 }, { name: 'website', outcome: 'passed', duration_ms: 800 }], failed: [passed, failed], long: [{ ...passed, name: 'vet' }, long], many };
      const mock = await openReview(page, { jobs: [result({ pull_request, verification: { checks: states.passed } })] });
      for (const [name, checks] of Object.entries(states)) {
        mock.jobs = [result({ pull_request, verification: { checks } })];
        await page.reload();
        const mark = review(page).locator('.check-mark');
        await expect(mark).toBeVisible();
        await mark.click();
        await expect(mark).toHaveAttribute('aria-expanded', 'true');
        if (name === 'passed') await row(page, 'Project tests').click();
        expect(await sideways(page)).toBe(0);
        if (name !== 'many') expect((await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa']).analyze()).violations).toEqual([]);
      }
    });
  }
}

test('a mixed failure stays failed, with no link or log when withheld', async ({ page }) => {
  const setup = { program: 'cmp', environment: 'sandbox', worker_name: 'Spruce', mixed: true };
  await openReview(page, { jobs: [checked({ name: 'tests', outcome: 'failed', setup })] });
  await expect(review(page).getByRole('button', { name: /^1 failed:/ })).toBeVisible();
  await expect(review(page).getByText('cmp missing on Spruce')).toBeVisible();
  await expect(review(page).getByRole('link', { name: 'Spruce' })).toHaveCount(0);
  await expect(output(page, 'Project tests')).toHaveCount(0);
});

test('an incomplete version pair cannot turn a failed check into a setup problem', async ({ page }) => {
  await openReview(page, { jobs: [checked({ ...failed, setup: { program: 'Go', environment: 'host', installed: '1.26.11' } })] });
  await expect(review(page).getByRole('button', { name: /^1 failed:/ })).toBeVisible();
  await expect(review(page).getByText(/1\.26\.11/)).toHaveCount(0);
});

test('a setup problem and a separate failed test both count on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const setup = { program: 'go', environment: 'host', installed: '1.26.11', minimum: '1.26.12', worker_name: 'Spruce' };
  await openReview(page, { jobs: [checked({ ...long, setup }, failed)] });
  await expect(review(page).getByRole('button', { name: /^1 failed, 1 setup problem:/ })).toBeVisible();
  await expect(review(page).getByText('Go 1.26.11 on Spruce')).toBeVisible();
  await expect(review(page).getByText('Needs 1.26.12 or later')).toBeVisible();
  await expect(output(page, 'Project lint check')).toHaveText(failed.output);
});

test('unfinished direct checks count only confirmed setup, not skips or truncated output', async ({ page }) => {
  const setup = { program: 'docker', environment: 'host', worker_name: 'Spruce' };
  await openReview(page, { jobs: [checked(
    { name: 'check-01', outcome: 'not_completed', setup },
    { name: 'check-02', outcome: 'not_completed', setup: { ...setup, program: 'cmp' }, output: 'cmp not found' },
    { name: 'check-03', outcome: 'not_completed', detail: 'Check skipped.', setup },
    { name: 'check-04', outcome: 'not_completed', output_truncated: true },
    { name: 'check-05', outcome: 'skipped', setup },
  )] });
  await expect(review(page).getByText('2 setup problems', { exact: true })).toBeVisible();
  await expect(review(page).getByText('docker missing on Spruce')).toBeVisible();
  await expect(review(page).getByText('cmp missing on Spruce')).toBeVisible();
  await expect(output(page, 'Project check 2')).toHaveText('cmp not found');
  await expect(output(page, 'Project check 1')).toHaveCount(0);
});
