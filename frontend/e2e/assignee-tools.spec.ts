import { expect, test, type Page, type TestInfo } from './fixture.js';
import { agents, mockTickets, signIn, todoRow } from './tickets-mock.js';

const pip = { ...agents[0], label: 'Pip', role: 'Build' };
const kit = { ...agents[1], label: 'Kit', role: 'Testing', ready: true };
const items = [
  { id: 'git', label: 'Git', kind: 'tool', state: 'available' },
  { id: 'browser', label: 'Browser', kind: 'tool', state: 'reported' },
  { id: 'review', label: 'Code review', kind: 'skill', state: 'reported' },
  { id: 'gh', label: 'GitHub CLI', kind: 'tool', state: 'missing' },
];

test.describe('inspection safety', () => {
  test.use({ hasTouch: true });

  async function open(page: Page, info: TestInfo) {
    const choices = [pip, kit];
    const state = await mockTickets(page, [todoRow('draft', 'Draft the January newsletter')], undefined, choices);
    let status = 200;
    await page.route('**/threads/draft/entries?*', route => route.fulfill({ json: { entries: [] } }));
    await page.route('**/ui/api/v1/agents/codex', route => route.fulfill({ status, json: status === 200 ? { capabilities: { items, stale: false } } : {} }));
    await page.route('**/ui/api/v1/agents/claude', route => route.fulfill({ json: { capabilities: { stale: true } } }));
    await signIn(page, info);
    await page.locator('[data-thread-id="draft"]').click();
    const trigger = page.locator('#thread-assignee');
    await trigger.click();
    const inspect = page.getByRole('menuitem', { name: /Tools and skills for Pip/ });
    await expect(inspect).toBeVisible();
    const remove = async (code: number) => {
      status = code;
      await page.evaluate(() => window.dispatchEvent(new Event('focus')));
      await expect(inspect).toHaveCount(0);
    };
    const unchanged = async () => {
      await page.keyboard.press('Escape');
      await expect(trigger).toBeFocused();
      await expect(trigger).toHaveAccessibleName('Assignee: No one');
      expect(state.agentPuts).toEqual([]);
      expect(state.ownerPuts).toEqual([]);
    };
    return { choices, inspect, remove, unchanged };
  }

  test('a removed agent stays closed when it returns', async ({ page }, info) => {
    const { choices, inspect, unchanged } = await open(page, info);
    await inspect.click();
    const details = page.getByRole('region', { name: 'Tools and skills' });
    await expect(details).toBeVisible();
    const refresh = () => page.evaluate(() => window.dispatchEvent(new Event('focus')));
    choices.shift();
    await refresh();
    await expect(page.getByRole('menuitemradio', { name: /Kit/ })).toBeVisible();
    const menu = page.locator('.assignee-menu');
    await expect.soft(menu).toBeFocused({ timeout: 1000 });
    choices.unshift(pip);
    await refresh();
    await expect(inspect).toBeVisible();
    await expect(details).toHaveCount(0);
    await expect(menu).toBeFocused();
    await page.keyboard.press('Enter');
    await unchanged();
  });

  test('tapping the count inspects instead of assigning', async ({ page }, info) => {
    const { unchanged } = await open(page, info);
    await page.getByText('1 missing').tap();
    await expect.soft(page.getByRole('region', { name: 'Tools and skills' })).toContainText('GitHub CLI');
    await unchanged();
  });

  for (const target of ['icon', 'count']) test('a lost report leaves the old ' + target + ' safe to tap', async ({ page }, info) => {
    const { inspect, remove, unchanged } = await open(page, info);
    const box = (await (target === 'icon' ? inspect.locator('svg') : page.getByText('1 missing')).boundingBox())!;
    await remove(404);
    await page.touchscreen.tap(box.x + box.width / 2, box.y + box.height / 2);
    await expect(page.getByRole('menuitemradio', { name: /Pip/ })).toBeVisible();
    await unchanged();
  });

  test('an agent that moves up into a removed agent’s row is not picked by a tap on the old button', async ({ page }, info) => {
    const { choices, inspect, unchanged } = await open(page, info);
    const refresh = () => page.evaluate(() => window.dispatchEvent(new Event('focus')));
    await page.route(/\/agents\/(claude|zed)$/, route => route.fulfill({ status: 404, json: {} }));
    choices.push({ ...kit, name: 'zed', label: 'Zed' });
    await refresh();
    await expect(page.getByRole('menuitemradio', { name: /Zed/ })).toBeVisible();
    const box = (await inspect.locator('svg').boundingBox())!;
    choices.shift();
    await refresh();
    await expect(inspect).toHaveCount(0);
    await expect(page.getByRole('menuitem', { name: /Tools and skills/ })).toHaveCount(0);
    const row = (await page.getByRole('menuitemradio', { name: /Kit/ }).boundingBox())!;
    expect(box.y).toBeGreaterThan(row.y - 1);
    expect(box.y).toBeLessThan(row.y + row.height);
    await page.touchscreen.tap(box.x + box.width / 2, box.y + box.height / 2);
    await unchanged();
  });

  test('arrows reach inspection in both directions', async ({ page }, info) => {
    const { inspect, unchanged } = await open(page, info);
    const pipName = page.getByRole('menuitemradio', { name: /Pip/ });
    await pipName.press('ArrowDown');
    await expect(inspect).toBeFocused();
    await page.keyboard.press('ArrowDown');
    await expect(page.getByRole('menuitemradio', { name: /Kit/ })).toBeFocused();
    await page.keyboard.press('ArrowUp');
    await expect(inspect).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(page.getByRole('button', { name: 'Back', exact: true })).toBeFocused();
    await unchanged();
  });

  test('refusal keeps focus in the list without selecting a name', async ({ page }, info) => {
    const { inspect, remove, unchanged } = await open(page, info);
    await inspect.focus();
    await remove(403);
    await expect(page.locator('.assignee-menu')).toBeFocused();
    await page.keyboard.press('Enter');
    await unchanged();
  });

  test('no single setup shows Unknown without a list', async ({ page }, info) => {
    const { unchanged } = await open(page, info);
    const inspect = page.getByRole('menuitem', { name: /Tools and skills for Kit/ });
    await expect(inspect).not.toContainText('missing');
    await inspect.click();
    const tools = page.getByRole('region', { name: 'Tools and skills' });
    await expect(tools).toContainText('Unknown');
    await expect(tools.getByRole('listitem')).toHaveCount(0);
    await unchanged();
  });
});

for (const [width, height] of [[1440, 900], [1180, 820], [820, 1180], [390, 844]]) {
  test.describe('inspect before assigning at ' + width, () => {
    test.use({ viewport: { width, height }, hasTouch: width < 1440 });
    test('only Assign starts work', async ({ page }, info) => {
      const state = await mockTickets(page, [todoRow('draft', 'Draft the January newsletter')], undefined, [pip, kit]);
      await page.route('**/threads/draft/entries?*', route => route.fulfill({ json: { entries: [] } }));
      const reported_at = new Date().toISOString();
      await page.route('**/ui/api/v1/agents/*', route => route.fulfill({ json: { capabilities: {
        reported_at, items: route.request().url().endsWith('/codex') ? items : items.slice(0, 2), stale: false,
      } } }));
      await signIn(page, info);
      await page.locator('[data-thread-id="draft"]').click();
      const trigger = page.locator('#thread-assignee');
      const inspect = page.getByRole('menuitem', { name: 'Tools and skills for Pip' });
      const back = page.getByRole('button', { name: 'Back', exact: true });
      const assign = page.getByRole('button', { name: 'Assign', exact: true });
      const press = (button: typeof trigger) => width === 1440 ? button.press('Enter') : button.tap();
      await press(trigger);
      await expect(page.getByText('1 missing')).toBeVisible();
      const starts = await page.getByRole('group', { name: 'Agents' }).locator('.assignee-option-name').evaluateAll(names => names.map(name => name.getBoundingClientRect().left));
      expect(starts).toEqual([starts[0], starts[0], starts[0]]);
      await expect(page.getByRole('menuitem', { name: 'Tools and skills for Kit' })).toBeVisible();
      const pictures = async (name: string) => {
        if (info.repeatEachIndex) return;
        for (const colorScheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme });
          await page.screenshot({ path: info.outputPath(name + '-' + width + '-' + colorScheme + '.png'), animations: 'disabled' });
        }
      };
      await pictures('picker');
      if (width === 1440) {
        await page.keyboard.press('End');
        await page.keyboard.press('ArrowUp');
        await page.keyboard.press('ArrowUp');
        await expect(inspect).toBeFocused();
      }
      await press(inspect);
      await expect(back).toBeFocused();
      const tools = page.getByRole('region', { name: 'Tools and skills' });
      await expect(tools.getByRole('listitem').first()).toContainText('GitHub CLI ToolMissing');
      await expect(tools.locator('time')).toBeVisible();
      await expect(assign).toBeInViewport();
      await pictures('inspect');
      await press(back);
      await expect(inspect).toBeFocused();
      await press(inspect);
      await page.keyboard.press('Escape');
      await expect(trigger).toHaveAccessibleName('Assignee: No one');
      await expect(trigger).toBeFocused();
      expect(state.agentPuts).toEqual([]);
      await press(trigger);
      await press(inspect);
      await press(assign);
      await expect.poll(() => state.agentPuts.map(write => write.agent)).toEqual(['codex']);
    });
  });
}

test('a long list refreshes without assigning or counting old results', async ({ page }, info) => {
  await page.setViewportSize({ width: 390, height: 500 });
  const others = Array.from({ length: 40 }, (_, i) => ({ ...pip, name: 'agent' + i, label: 'Other ' + i }));
  const state = await mockTickets(page, [], undefined, [...others, agents[1]]);
  const report = { items: Array.from({ length: 32 }, (_, i) => ({ ...items[3], id: String(i), label: 'A'.repeat(63) + i })), stale: true };
  let reads = 0;
  let status = 200;
  await page.route('**/ui/api/v1/agents/*', route => {
    reads++;
    return route.request().url().endsWith('/claude') ? route.fulfill({ status, json: { capabilities: report } }) : route.fulfill({ json: {} });
  });
  await signIn(page, info);
  await page.locator('#new-request').click();
  const trigger = page.locator('#draft-assignee');
  await trigger.click();
  await expect.poll(() => reads).toBeGreaterThan(0);
  expect(reads).toBeLessThan(40);
  const search = page.getByRole('searchbox', { name: 'Find people or agents' });
  await search.fill('Claude');
  const inspect = page.getByRole('menuitem', { name: /Tools and skills for Claude/ });
  await expect(inspect).toBeVisible();
  await expect(page.getByText(/missing/i)).toHaveCount(0);
  await inspect.click();
  const tools = page.getByRole('region', { name: 'Tools and skills' });
  await expect(tools.getByRole('listitem').filter({ hasText: 'Unknown' })).toHaveCount(32);
  await expect(page.getByText('Not ready', { exact: true })).toBeVisible();
  const refresh = () => page.evaluate(() => window.dispatchEvent(new Event('focus')));
  report.stale = false;
  await refresh();
  await expect(tools.getByText('Missing')).toHaveCount(32);
  await page.keyboard.press('Tab');
  await expect(tools).toBeFocused();
  await page.keyboard.press('End');
  await expect(tools.getByRole('listitem').last()).toBeInViewport();
  expect(await tools.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  const back = page.getByRole('button', { name: 'Back', exact: true });
  await expect(back).toBeInViewport();
  await expect(page.getByRole('button', { name: 'Assign', exact: true })).toBeInViewport();
  status = 500;
  await refresh();
  await expect(tools.getByText('Missing')).toHaveCount(0);
  await back.click();
  await expect(search).toHaveValue('Claude');
  await expect(inspect).toBeFocused();
  status = 403;
  await refresh();
  await expect(inspect).toHaveCount(0);
  await expect(page.getByRole('menuitemradio', { name: /Claude/ })).toBeVisible();
  expect(state.created).toEqual([]);
});

for (const place of ['new ticket', 'ticket'] as const) for (const width of [1280, 390, 320]) test(`agents without a tools report show their whole name and job: ${place}, ${width} wide`, async ({ page }, info) => {
  await page.setViewportSize({ width, height: 720 });
  const team = [['Designer', 'Screens and design'], ['Builder', 'Features and fixes'], ['Product', 'What is worth building']]
    .map(([label, role], index) => ({ ...agents[0], id: `agent-${index}`, name: `agent-${index}`, label, role, ready: true }));
  await mockTickets(page, [todoRow('draft', 'Draft the January newsletter')], undefined, team);
  await page.route('**/threads/draft/entries?*', route => route.fulfill({ json: { entries: [] } }));
  await page.route('**/ui/api/v1/agents/agent-*', route => route.fulfill({ json: {} }));
  await signIn(page, info);
  if (place === 'ticket') {
    await page.locator('[data-thread-id="draft"]').click();
    await page.locator('#thread-assignee').click();
  } else {
    await page.keyboard.press('c');
    await page.getByRole('dialog').getByRole('button', { name: /^Assignee/ }).click();
  }
  for (const { label, role } of team) {
    const row = page.getByRole('menuitemradio', { name: new RegExp(label) });
    await expect(row).toBeVisible();
    await expect(row.locator('.agent-role')).toHaveText(role);
    const cut = await row.evaluate(element => [...element.querySelectorAll<HTMLElement>('.assignee-option-name, .agent-role')].some(part => part.scrollWidth > part.clientWidth));
    expect(cut, `${role} is cut off`).toBe(false);
    const lines = await row.locator('.assignee-option-name').evaluate(name => { const range = document.createRange(); range.selectNode(name.firstChild!); return range.getClientRects().length; });
    expect(lines, `${label} is on one line`).toBe(1);
  }
  await page.screenshot({ path: info.outputPath('menu.png') });
});
