import { expect, test, type Page } from './fixture.js';
import { longName, mockSettings, openSettingsPage, settingsPages } from './settings-mocks.js';

const phone = { width: 390, height: 844 };
const desktop = { width: 1280, height: 900 };

// Reads the rows that match and returns what is wrong with them: a cut name, or two parts drawn over each other.
const rowProblems = (page: Page, rows: string, name: string) => page.locator(rows).evaluateAll((items, selector) => items.flatMap((row) => {
  const label = row.querySelector<HTMLElement>(selector);
  if (!label) return [`no name in ${row.textContent}`];
  const problems = label.scrollWidth > label.clientWidth ? [`${label.textContent} is cut`] : [];
  const parts = [...row.children].filter(part => !part.matches('.sr-only') && part.getBoundingClientRect().width > 0);
  const text = (part: Element) => { const range = document.createRange(); range.selectNodeContents(part); return range.getBoundingClientRect(); };
  parts.forEach((a, i) => parts.slice(i + 1).forEach((b) => {
    for (const [x, y] of [[a.getBoundingClientRect(), b.getBoundingClientRect()], [text(a), text(b)]]) {
      if (x.left < y.right - 1 && y.left < x.right - 1 && x.top < y.bottom - 1 && y.top < x.bottom - 1) problems.push(`${a.textContent} overlaps ${b.textContent || b.className}`);
    }
  }));
  for (const part of parts) if (part.scrollWidth > part.clientWidth + 1 && !part.matches('button, .actions')) problems.push(`${part.textContent} is cut`);
  return problems;
}), name);

test('a long project name is whole on a phone, with nothing over it', { tag: '@core' }, async ({ page }) => {
  await page.setViewportSize(phone);
  await mockSettings(page, 'long');
  for (const [hash, rows, name] of [
    ['#settings/code/link', '.github-repositories > li', 'strong'],
    ['#settings/code/folder', '.github-repositories > li', 'strong'],
    ['#settings/code/github', '.github-repositories > li', 'strong'],
    ['#settings/code', '.project-directory > li', 'strong'],
    ['#settings/issues', '.intake-row', 'h2'],
  ]) {
    await openSettingsPage(page, hash);
    await expect(page.locator(rows).filter({ hasText: longName }).first()).toBeVisible();
    expect(await rowProblems(page, rows, name), hash).toEqual([]);
    expect(await page.evaluate(() => document.documentElement.scrollWidth), hash).toBeLessThanOrEqual(phone.width);
  }
  await openSettingsPage(page, '#setup');
  const summary = page.locator('#setup-checklist summary');
  await expect(summary).toContainText('done');
  if (!await page.locator('.setup-steps').isVisible()) await summary.click();
  await expect(page.locator('.setup-step', { hasText: 'Your projects' }).locator('.setup-step-detail')).toHaveText('2 projects');
  expect(await rowProblems(page, '.setup-step', '.setup-step-name')).toEqual([]);
});

test('an issue intake row keeps its name, label and switch on one line on a phone', async ({ page }) => {
  await page.setViewportSize(phone);
  await mockSettings(page, 'many');
  await openSettingsPage(page, '#settings/issues');
  const centres = await page.locator('.intake-row').first().evaluate(row => [...row.children].map((part) => { const box = part.getBoundingClientRect(); return box.top + box.height / 2; }));
  expect(centres).toHaveLength(3);
  expect(Math.max(...centres) - Math.min(...centres)).toBeLessThanOrEqual(1);
});

for (const [size, height] of [[desktop, 30], [phone, 44]] as const) test(`every Settings page shows the same load error at ${size.width}`, { tag: '@core' }, async ({ page }) => {
  await page.setViewportSize(size);
  const control = await mockSettings(page, 'many');
  control.fail = true;
  const places: Record<string, unknown> = {};
  for (const { name, hash, thing } of settingsPages) {
    await openSettingsPage(page, hash);
    const error = page.locator('.settings-page [data-message="error"]');
    if (name.startsWith('agent')) await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    await expect(error, name).toHaveCount(1);
    await expect(error.locator('span'), name).toHaveText(`Factory could not load ${thing}. Check your connection.`);
    places[name] = await error.evaluate((node) => {
      const box = node.getBoundingClientRect();
      const button = node.querySelector('button')!.getBoundingClientRect();
      const head = node.closest('.settings-page')!.querySelector('.page-head')!.getBoundingClientRect();
      // Detail pages use the reading width; errors align with their own content column.
      const content = node.closest('.settings-page')!.querySelector('.page-content')!.getBoundingClientRect();
      return { left: Math.round(box.left - content.left), gap: Math.round(box.top - head.bottom), button: Math.round(button.height) };
    });
  }
  const first = places.settings as { button: number; left: number };
  expect(first.left).toBe(0);
  expect(first.button).toBe(height);
  expect(places).toEqual(Object.fromEntries(settingsPages.map(({ name }) => [name, first])));
});

test('Users does not say Ready or Not ready when readiness cannot be read', async ({ page }) => {
  const control = await mockSettings(page, 'many');
  await openSettingsPage(page, '#agents');
  await expect(page.locator('.agent-state')).toHaveText(['Ready', 'Not ready']);
  control.fail = true;
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(page.locator('.agent-state')).toHaveText(['Status unavailable', 'Status unavailable']);
  control.fail = false;
  await page.getByRole('button', { name: 'Try again', exact: true }).click();
  await expect(page.locator('.agent-state')).toHaveText(['Ready', 'Not ready']);
  await expect(page.locator('.settings-page [data-message="error"]')).toHaveCount(0);
});

test('a status that could not load is quiet everywhere and never counted', async ({ page }) => {
  const control = await mockSettings(page, 'many');
  control.fail = true;
  await openSettingsPage(page, '#setup');
  const unavailable = page.locator('.settings-page .setting-state, .settings-page .setup-step-detail, .settings-page .setup-checklist-count').filter({ hasText: /^Status unavailable$/ });
  for (const section of ['users', 'settings/code', 'settings/checks']) {
    await expect(page.locator(`.settings-list a[href="#${section}"] .setting-state`), section).toHaveText('Status unavailable');
  }
  await expect(page.locator('.setup-checklist-count')).toHaveText('Status unavailable');
  const colours = await unavailable.evaluateAll((nodes) => {
    const probe = document.createElement('i');
    probe.style.color = 'var(--muted)';
    document.querySelector('.workbench')!.append(probe);
    const muted = getComputedStyle(probe).color;
    probe.remove();
    return nodes.map(node => getComputedStyle(node).color === muted);
  });
  expect(colours.length).toBeGreaterThanOrEqual(6);
  expect(colours.every(Boolean)).toBe(true);
});

test('Settings says so when only the notebooks list could not load', async ({ page }) => {
  await mockSettings(page, 'many');
  await page.route('**/ui/api/v1/folder/notebooks', (route) => route.fulfill({ status: 500, json: {} }));
  await openSettingsPage(page, '#setup');
  await expect(page.locator('.settings-list a[href="#settings/code"] .setting-state')).toHaveText('Status unavailable');
  await expect(page.locator('.settings-page [data-message="error"] span')).toHaveText('Factory could not load some settings. Check your connection.');
});
