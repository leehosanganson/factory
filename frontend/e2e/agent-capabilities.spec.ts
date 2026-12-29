import { claude, mockAgents, openAgent } from './agents-mock.js';
import { expect, test } from './fixture.js';

const items = [
  { id: 'git', label: 'Git', kind: 'tool', state: 'available' },
  { id: 'browser', label: 'Browser', kind: 'tool', state: 'reported' },
  { id: 'review', label: 'Code review', kind: 'skill', state: 'reported' },
  { id: 'gh', label: 'GitHub CLI', kind: 'tool', state: 'missing' },
];

test('a member checks tools and skills without assigning', async ({ page }, info) => {
  const mock = await mockAgents(page, [claude({ custom: 'Pip', role: 'Build', isolation: 'process' })]);
  const report = { items, stale: false, reported_at: new Date().toISOString() };
  await page.route('**/ui/api/v1/agents/claude', route => route.fulfill({ json: { label: 'Pip', role: 'Build', capabilities: report } }));
  await openAgent(page, '#agents/claude', info, 'submitter');
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  const rows = tools.getByRole('listitem');
  await expect(rows.first()).toContainText('GitHub CLI ToolMissing');
  await expect(tools.locator('time')).toHaveText('Just now');
  await expect(page.locator('.agent-head .agent-state')).toHaveText('Ready');
  for (const [width, height] of [[1440, 900], [1180, 820], [820, 1180], [390, 844]]) {
    await page.setViewportSize({ width, height });
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await expect(rows).toHaveCount(4);
      if (!info.repeatEachIndex) await page.screenshot({ path: info.outputPath(`profile-${width}-${colorScheme}.png`) });
    }
  }
  report.items = [...items, { ...items[0], id: 'long', label: 'A'.repeat(64) }, { ...items[0], id: 'last', label: 'Last' }];
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(rows).toHaveCount(5);
  await tools.getByRole('button', { name: 'Show 1 more' }).press('Enter');
  await expect(rows.last()).toContainText('Last');
  expect(await tools.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  report.stale = true;
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
  await expect(rows.filter({ hasText: 'Unknown' })).toHaveCount(6);
  expect(mock.writes).toHaveLength(0);
});

test('an older Worker has no tool list', async ({ page }, info) => {
  await mockAgents(page, [claude({ profile_revision: '1' })]);
  await openAgent(page, '#agents/claude', info);
  await expect(page.getByRole('region', { name: 'Tools and skills' })).toContainText('Not reported');
});
