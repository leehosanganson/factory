import { expect, test, type Locator } from './fixture.js';
import { mockTickets, signIn, todoRow, card } from './tickets-mock.js';

const rows = [
  { ...todoRow('due', 'Write release notes for 2.4', { project: 'docs-site', owner: 'bob', owner_name: 'Bob Lee' }), due_date: '2026-12-24' },
  { ...todoRow('queued', 'Speed up the search index rebuild', { status: 'in_progress', project: 'billing-api', agent: 'pi', assigned_agent: 'pi' }), queued: true },
  todoRow('plain', 'Audit onboarding emails for tone', { project: 'web-app' }),
  todoRow('closed', 'Remove unused feature flags', { status: 'done', project: 'web-app', agent: 'pi', assigned_agent: 'pi', completed_at: '2026-12-19T09:00:00Z' }),
] as never[];

const middle = async (item: Locator) => {
  const box = await item.boundingBox();
  if (!box) throw new Error('not rendered');
  return box.y + box.height / 2;
};

for (const width of [1440, 1100, 900]) {
  test(`card details stay on one line and keep the full project available at ${width}px`, async ({ page }, info) => {
    // The dated card is due today. Past that day it would say more and need more room.
    await page.clock.setFixedTime(new Date('2026-12-24T10:00:00Z'));
    await page.setViewportSize({ width, height: 900 });
    await mockTickets(page, rows);
    await signIn(page, info);
    for (const [id, project] of [['due', 'docs-site'], ['queued', 'billing-api'], ['plain', 'web-app'], ['closed', 'web-app']]) {
      const article = page.locator(`[data-thread-id="${id}"]`).locator('xpath=ancestor::article[1]');
      const meta = article.locator('.ticket-label');
      const name = article.locator('.card-place .ticket-project');
      // The board may still move between two measurements, so measure again until it rests.
      await expect(async () => {
        const line = await middle(meta);
        for (const part of ['.ticket-progress', '.ticket-due']) {
          const item = meta.locator(part);
          if (await item.count() && await item.isVisible()) expect(Math.abs(await middle(item) - line)).toBeLessThan(4);
        }
      }).toPass({ timeout: 5000 });
      await expect(name).toHaveText(project);
      await expect(article.locator('.card-place')).toHaveAccessibleName(project);
      await expect(article.locator('.ticket-when')).toHaveCount(0);
    }
    // A plain card and a dated card always keep what matters most: the project, and the due date.
    await expect(card(page, 'plain').locator('.ticket-project')).toBeVisible();
    await expect(card(page, 'due').locator('.ticket-due')).toBeVisible();
  });
}

for (const width of [390, 820, 1024, 1180, 1280, 1366, 1440]) {
  test(`cards leave decisions inside the ticket and align faces at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 900 });
    const review = { status: 'done', assigned_agent: 'codex', project: 'web-app' };
    await mockTickets(page, [
      todoRow('checked', 'Add class prices', { ...review, check: 'passed', check_count: 3 }),
      todoRow('unchecked', 'Draft the newsletter', { ...review, project: 'long-newsletter-project-name-that-cannot-fit-on-one-line' }),
      todoRow('ask', 'Choose a colour', { status: 'needs_answer', project: 'web-app' }),
    ]);
    await signIn(page, info);
    const cards = page.locator('.ticket-lane .request-card');
    await expect(cards).toHaveCount(3);
    const checked = card(page, 'checked');
    const unchecked = card(page, 'unchecked');
    const edge = async (item: Locator) => item.evaluate(el => Math.round(el.getBoundingClientRect().right));
    const face = (item: Locator) => item.locator('.ticket-face[data-face]').last();
    await expect(checked.locator('.ticket-check')).toHaveCount(0);
    await expect(checked.locator('.ticket-face')).toHaveCount(1);
    const mark = unchecked.getByRole('img', { name: 'long-newsletter-project-name-that-cannot-fit-on-one-line' });
    await expect(mark).toHaveAttribute('title', 'long-newsletter-project-name-that-cannot-fit-on-one-line');
    await expect(mark.locator('.project-stamp')).toBeVisible();
    await expect(mark.locator('.ticket-project')).toHaveCSS('width', '1px');
    await expect(face(checked)).toBeVisible();
    const right = await edge(face(checked));
    expect(await edge(face(unchecked))).toBe(right);
    expect(await edge(checked.locator('.ticket-label'))).toBe(right);
    for (const item of [checked, unchecked, card(page, 'ask')]) {
      await item.hover();
      await expect(cards.getByRole('button', { name: /^(Approve|Answer)(:|$)/, includeHidden: true })).toHaveCount(0);
    }
    // Pointing at a card can move the lanes sideways.
    expect(await edge(face(checked))).toBe(await edge(checked.locator('.ticket-label')));
  });
}

for (const [width, hasTouch] of [[390, true], [820, true], [1180, true], [1440, false]] as const) test.describe(`the face at ${width}px`, () => {
  test.use({ hasTouch, viewport: { width, height: 900 } });
  test('has its own tap area and opens its list on the screen', async ({ page }, info) => {
    await mockTickets(page, ['a', 'b', 'c'].map((id) => todoRow(id, `Working on ${id} and on every page of the website that still uses the older form library`, { status: 'in_progress', project: 'web-app' })) as never[]);
    await signIn(page, info);
    const face = card(page, 'b').locator('.assignee-trigger');
    await expect(face).toBeVisible();
    const box = (await face.boundingBox())!;
    if (hasTouch) expect(Math.round(Math.min(box.width, box.height))).toBeGreaterThanOrEqual(44);
    // The larger tap area stays inside its own card and off the title's words.
    const own = (await card(page, 'b').boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(own.y);
    expect(box.y + box.height).toBeLessThanOrEqual(own.y + own.height + 1);
    const title = (await card(page, 'b').locator('.ticket-open > span').boundingBox())!;
    expect(title.y + title.height <= box.y + 2 || title.x + title.width <= box.x).toBe(true);
    await face.click();
    const list = page.locator('.assignee-menu:visible').first();
    await expect(list).toBeVisible();
    await expect(async () => {
      const menu = (await list.boundingBox())!;
      expect(menu.x).toBeGreaterThanOrEqual(0);
      expect(menu.x + menu.width).toBeLessThanOrEqual(width);
      expect(await list.evaluate((el) => { const at = el.getBoundingClientRect(); return el.contains(document.elementFromPoint(at.right - 8, at.top + 12)); })).toBe(true);
    }).toPass({ timeout: 5000 });
  });
});

test('Needs you is amber only while it holds a card', async ({ page }, info) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const amber = () => page.getByRole('heading', { name: 'Needs you' }).evaluate((el) => {
    const probe = document.body.appendChild(document.createElement('i'));
    probe.style.color = 'var(--warn)';
    const same = getComputedStyle(probe).color === getComputedStyle(el).color;
    probe.remove();
    return same;
  });
  const waiting = todoRow('ask', 'Pick a colour', { status: 'needs_answer', agent: 'Codex' });
  const todo = todoRow('todo', 'Order clay');
  await mockTickets(page, [waiting, todo] as never[]);
  await signIn(page, info);
  await expect(card(page, 'ask')).toBeVisible();
  expect(await amber()).toBe(true);
  await page.unrouteAll({ behavior: 'ignoreErrors' });
  await mockTickets(page, [todo] as never[]);
  await page.reload();
  await expect(card(page, 'todo')).toBeVisible();
  const empty = page.getByRole('heading', { name: 'Needs you' });
  if (await empty.count()) expect(await amber()).toBe(false);
});
