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

test('a check that did not finish says so in words', async ({ page }) => {
  await openReview(page, { jobs: [checked({ name: 'tests', outcome: 'not_completed', output: 'still waiting', duration_ms: 600_000 })] });
  await expect(review(page).getByText('did not finish.', { exact: true })).toBeVisible();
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
    await expect(review(page).locator('.check-time')).toHaveText('1h 4m');
    const box = await block.evaluate((element) => ({ below: element.scrollHeight - element.clientHeight - element.scrollTop, above: element.scrollTop, beside: element.scrollWidth - element.clientWidth }));
    expect(box.below).toBeLessThanOrEqual(1);
    expect(box.above).toBeGreaterThan(100);
    expect(box.beside).toBe(0);
    expect(await sideways(page)).toBe(0);
    await block.focus();
    await page.keyboard.press('Home');
    await expect.poll(() => block.evaluate((element) => element.scrollTop)).toBe(0);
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

test('Approve names the branch the pull request goes into', async ({ page }) => {
  const pull = (base?: string) => ({ url: 'https://github.com/example/site/pull/16', number: 16, can_merge: true, review: { state: 'approved', base } });
  const mock = await openReview(page, { jobs: [result({ pull_request: pull('main'), verification: { checks: [] } })] });
  const link = review(page).locator('.decision-actions .pr-link');
  await expect(link).toHaveText('#16main');
  await expect(link.locator('svg')).toHaveCount(3);
  await expect(link).toHaveAccessibleName('Open pull request #16, into main');
  const approve = review(page).getByRole('button', { name: 'Approve', exact: true });
  await expect(approve).toHaveAttribute('title', 'Merges pull request 16 into main');
  await approve.click();
  await expect(page.getByRole('group', { name: 'Approve anyway?', exact: true })).toContainText('If you approve, pull request #16 is merged into main.');
  // A branch Factory does not know is left out.
  mock.jobs = [result({ pull_request: pull(), verification: { checks: [] } })];
  await page.reload();
  await expect(link).toHaveText('#16');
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
