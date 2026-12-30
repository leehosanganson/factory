import { expect, test, type Page } from './fixture.js';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { visitPage } from './navigation.js';
import { dashboardRuntimeFile, type Runtime } from './runtime.js';
import { openProjects, project } from './projects-mock.js';
import { mockTickets, todoRow } from './tickets-mock.js';

// The owner's rule: "icons with words means either the icon is not clear enough or the words are unnecessary".
// A control shows a clear icon alone, or words alone, never both.

// Icons that may stand beside words inside a control. Each selector names the icon itself, not the control around it,
// so a second icon added to the same control still fails.
const allowed = [
  { icon: '.sign-in-provider > svg:first-child', reason: 'identity: the service logo beside its sign-in label' },
  { icon: '.account-trigger > svg:last-child', reason: 'chevron: says the button opens a menu' },
  { icon: '.assignee-agent > .icon-action:has(.assignee-missing) > svg:first-child', reason: 'status: the missing count and info icon inspect, never assign' },
  { icon: '.assignee-chevron > svg', reason: 'chevron: says the assignee opens a list' },
  { icon: '.select-trigger > svg:last-child', reason: 'chevron: says the control is a list of choices' },
  { icon: '.request-templates-panel > summary > svg:last-child', reason: 'chevron: says the section opens' },
  { icon: '.rows-toggle > svg', reason: 'group heading: its status mark is the legend for the marks on cards, and its chevron says it opens' },
  { icon: '.drafts-tray > summary > svg', reason: 'group heading: the same as the board\'s other groups' },
  { icon: '.settings-list a > svg:last-child', reason: 'chevron: says the row opens a section' },
  { icon: '.setting-mark > svg', reason: 'state: says a setting is on, beside its shortest detail' },
  { icon: '[role="option"][aria-selected="true"] > svg:last-child', reason: 'tick: marks the chosen option' },
  { icon: '.nav-icon > svg', reason: 'navigation: the owner asked for an icon before each page name in the sidebar' },
  { icon: '.project-tile > svg', reason: 'project identity beside its name in navigation' },
  { icon: '.project-main > svg', reason: 'state: marks the main folder in the list of folders chosen for a new project' },
  { icon: ':is(.ticket-face, .comment-avatar) > svg', reason: 'face: stands for a person or agent beside the name' },
  { icon: '.command-menu [role="option"] > .command-mark > svg', reason: 'identity: the kind of the matched asset, not an action' },
  { icon: '.asset-title > [role="img"] > svg', reason: 'identity: type of the linked asset and state of a ticket' },
  { icon: '.mention-list [role="option"] > svg:first-child', reason: 'face: tells a person from an agent' },
  { icon: '[role="menuitemradio"][aria-checked="true"] > svg:last-child', reason: 'tick: marks the chosen row' },
  { icon: '[role="menu"][aria-label="Priority"] > .assignee-option > svg:first-child', reason: 'legend: the priority menu names the shapes that stand alone on cards' },
];

// mixed lists the visible controls that show both an icon and words. Hidden tips, screen-reader words and bare numbers
// are not words on screen. It waits for menus and sheets to finish opening, because a control that is still fading in is
// not visible yet and would be skipped.
const mixed = (page: Page) => page.evaluate(async (icons) => {
  await Promise.all(document.getAnimations().filter((animation) => animation.effect?.getComputedTiming().iterations !== Infinity).map((animation) => animation.finished.catch(() => undefined)));
  const seen = (element: Element) => {
    const box = element.getBoundingClientRect();
    return element.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && box.width > 1 && box.height > 1;
  };
  const words = (control: Element) => {
    const walker = document.createTreeWalker(control, NodeFilter.SHOW_TEXT);
    let text = '';
    while (walker.nextNode()) if (seen(walker.currentNode.parentElement!)) text += walker.currentNode.textContent;
    return text.trim();
  };
  const found: string[] = [];
  const checked: string[] = [];
  for (const control of document.querySelectorAll('button, a, summary, [role="button"], [role="option"], [role^="menuitem"]')) {
    if (!seen(control)) continue;
    const text = words(control);
    checked.push(control.getAttribute('aria-label') ?? text);
    if (!/\p{L}/u.test(text)) continue;
    if ([...control.querySelectorAll('svg')].some((icon) => seen(icon) && !icon.matches(icons))) found.push(text);
  }
  return { checked, found };
}, allowed.map(({ icon }) => icon).join(', '));

// control is one control the screen must show, so the check cannot pass by looking at the wrong screen.
async function expectIconOrWords(page: Page, screen: string, control: string) {
  const { checked, found } = await mixed(page);
  expect(checked, `${screen}: controls checked`).toContain(control);
  expect(found, `${screen}: controls with an icon beside words`).toEqual([]);
}

const at = '2026-12-19T09:00:00Z';
const pullRequest = { url: 'https://github.com/example/site/pull/3', number: 3 };
const pageText = '# Menu planning\n\nThe lunch menu needs new specials.\n';
const note = { file: 'plan.md', title: 'Menu planning', hash: createHash('sha256').update(pageText).digest('hex'), size: Buffer.byteLength(pageText), updated_at: at };

async function open(page: Page) {
  await mockTickets(page, [
    todoRow('todo', 'Write the release notes', { owner: 'bob', owner_name: 'Bob Lee', position: 9, priority: 'high', labels: ['Docs', 'Launch'] }),
    todoRow('free', 'Plan the summer menu', { position: 8 }),
    todoRow('ask', 'Choose the retry limit', { status: 'needs_answer', agent: 'Codex', assigned_agent: 'codex' }),
    todoRow('work', 'Speed up the search index', { status: 'in_progress', project: 'billing-api', agent: 'Codex', assigned_agent: 'codex' }),
    { ...todoRow('ready', 'Fix the footer', { status: 'done', agent: 'Codex', assigned_agent: 'codex' }), pull_request: pullRequest } as ReturnType<typeof todoRow>,
    todoRow('closed', 'Remove old flags', { status: 'done', agent: 'Codex', assigned_agent: 'codex', completed_at: at }),
  ]);
  const job = {
    id: 'ready-job', status: 'succeeded', created_at: at, updated_at: at, reply: 'Updated the footer links.', specification: { repository: 'fixture', task: 'Fix the footer' },
    changes: [{ path: 'footer.html', added: 1, deleted: 1 }], pull_request: { ...pullRequest, can_merge: true, review: { state: 'waiting' } },
  };
  await page.route('**/ui/api/v1/threads/ready', (route) => route.fulfill({ json: { thread: { ...todoRow('ready', 'Fix the footer', { status: 'done' }), pull_request: pullRequest }, jobs: [job], read_only: false } }));
  await page.route('**/ui/api/v1/notifications**', (route) => route.request().method() === 'GET'
    ? route.fulfill({ json: { notifications: [{ id: 'n1', kind: 'done', thread_id: 'ready', job_id: 'ready-job', title: 'Fix the footer', created_at: at }] } }) : route.fallback());
  await page.route('**/ui/api/v1/folder/notebooks**', (route) => {
    const path = new URL(route.request().url()).pathname.replace(/^\/ui\/api\/v1\/folder\/notebooks/, '');
    if (path === '') return route.fulfill({ json: { notebooks: [{ name: 'cafe', title: 'Spring at the cafe' }] } });
    if (path === '/cafe/pages') return route.fulfill({ json: { pages: [note], truncated: false, skipped: [] } });
    return route.fulfill({ json: { page: note, content: pageText } });
  });
  const fixture: Runtime = JSON.parse(await readFile(dashboardRuntimeFile(test.info()), 'utf8'));
  await page.goto(fixture.url);
  await page.getByLabel('Access token').fill(fixture.token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.locator('[data-thread-id="ready"]')).toBeVisible();
}

for (const [name, viewport] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(name, () => {
    test.use({ viewport });
    const phone = name === 'phone';

    test('the board, its filter and a review sheet', async ({ page }) => {
      await open(page);
      await expectIconOrWords(page, 'board', 'Filter');
      const filter = page.locator('.filter-button');
      await expect(filter.locator(':scope > svg')).toBeVisible();
      await filter.click();
      await page.getByLabel('Search tickets').fill('footer');
      const active = page.getByRole('button', { name: 'Filter: “footer”', exact: true });
      await expect(active.locator('.filter-label')).toBeVisible();
      await expectIconOrWords(page, 'board with a filter on', 'Filter: “footer”');
      await active.click();
      await expect(page.locator('#board-filters')).toBeHidden();
      await page.locator('[data-thread-id="ready"]').click();
      await expect(page.getByRole('button', { name: 'Approve', exact: true })).toBeVisible();
      await expect(page.locator('.request-peek')).toHaveCSS('translate', 'none');
      await expectIconOrWords(page, 'review sheet', 'Approve');
    });

    test('the card menu, the priority menu and the label picker', async ({ page }) => {
      await open(page);
      const button = page.locator('[data-thread-id="todo"]');
      const more = page.locator('article', { has: button }).getByRole('button', { name: 'More', exact: true });
      await button.focus();
      await page.keyboard.press('Shift');
      await more.press('Enter');
      await expect(page.getByRole('menuitem', { name: 'Priority' })).toBeVisible();
      await expectIconOrWords(page, 'card menu', 'Priority');
      await page.getByRole('menuitem', { name: 'Priority' }).click();
      const rows = page.getByRole('menu', { name: 'Priority' }).getByRole('menuitemradio');
      // The one exception: each shape a card shows alone is named here.
      await expect(rows).toHaveText(['No priority', 'Urgent', 'High', 'Medium', 'Low']);
      for (const row of await rows.all()) await expect(row.locator('svg').first()).toBeVisible();
      await expectIconOrWords(page, 'priority menu', 'High');
      await page.keyboard.press('Escape');
      await button.focus();
      await page.keyboard.press('l');
      await expect(page.getByRole('option', { name: 'Docs' })).toBeVisible();
      await expectIconOrWords(page, 'label picker', 'Docs');
    });

    test('a ticket sheet and its assignee list', async ({ page }) => {
      await open(page);
      await page.locator('[data-thread-id="free"]').click();
      const sheet = page.locator('.request-peek');
      const assignee = sheet.getByRole('button', { name: 'Assignee: No one' });
      await expect(assignee).toHaveText('No one');
      await expect(sheet.locator('.request-context .status-chip')).toHaveText('Todo');
      await expect(sheet.locator('.request-context .status-chip svg')).toHaveCount(0);
      await expect(sheet).toHaveCSS('translate', 'none');
      await expectIconOrWords(page, 'ticket sheet', 'Assignee: No one');
      await page.route('**/ui/api/v1/agents/codex', route => route.fulfill({ json: { capabilities: { items: [{ id: 'git', label: 'Git', kind: 'tool', state: 'missing' }], stale: false } } }));
      await assignee.click();
      await expect(page.getByText('1 missing')).toBeVisible();
      await expect(page.getByRole('menuitemradio', { name: 'No one' })).toBeVisible();
      await expectIconOrWords(page, 'assignee list', 'No one');
    });

    test('a notebook with its page menu open', async ({ page }) => {
      await open(page);
      await visitPage(page, 'Notebooks');
      await expect(page.getByRole('link', { name: 'Spring at the cafe', exact: true })).toBeVisible();
      await expectIconOrWords(page, 'notebooks', 'Spring at the cafe');
      await page.getByRole('link', { name: 'Spring at the cafe', exact: true }).click();
      await page.getByRole('link', { name: 'Menu planning', exact: true }).click();
      await page.getByRole('button', { name: 'Page options', exact: true }).click();
      await expect(page.getByRole('button', { name: 'Copy formatted text', exact: true })).toBeVisible();
      await expectIconOrWords(page, 'notebook menu', 'Copy formatted text');
    });

    test('a project with several folders, its lists and the new project form', async ({ page }) => {
      await openProjects(page, { projects: [project('p1', 'Bakery', ['bakery', 'suppliers'], { picture: 'bread' }), project('p2', 'Garden', ['names'])], address: '#project/p1' });
      await expect(page.locator('.folder-caption')).toHaveCount(2);
      await page.getByRole('button', { name: 'Links to notes' }).click();
      await expectIconOrWords(page, 'project', 'Options for Suppliers');
      await page.getByRole('button', { name: 'Options for Suppliers' }).click();
      await expectIconOrWords(page, 'folder menu', 'Take out');
      await page.keyboard.press('Escape');
      await page.getByRole('button', { name: 'Add to project' }).click();
      await page.getByRole('button', { name: 'Add folders' }).click();
      await page.getByRole('option').first().click();
      await expectIconOrWords(page, 'add list', 'Add');
      await page.keyboard.press('Escape');
      if (phone) await page.getByRole('button', { name: 'More', exact: true }).click();
      await page.getByRole('button', { name: 'New project' }).click();
      const form = page.getByRole('dialog', { name: 'New project' });
      await form.locator('.project-import summary').click();
      await form.getByRole('option').first().click();
      await expectIconOrWords(page, 'new project', 'Create project');
      await form.getByRole('button', { name: 'Change picture' }).click();
      await expectIconOrWords(page, 'pictures', 'Shop');
    });

    test('Inbox and Settings', async ({ page }) => {
      await page.addInitScript(() => Object.defineProperty(Notification, 'permission', { value: 'denied' }));
      await open(page);
      await visitPage(page, 'Inbox');
      await expect(page.locator('.notice-row').first()).toBeVisible();
      await expectIconOrWords(page, 'Inbox', 'Fix the footer');
      await visitPage(page, 'Settings');
      await expect(page.locator('.settings-list a').first()).toBeVisible();
      await expectIconOrWords(page, 'Settings', 'NotificationsBlocked by this browser');
    });

    test('the account menu and the command menu', async ({ page }) => {
      await open(page);
      if (phone) await page.getByRole('button', { name: 'More', exact: true }).click();
      await page.getByRole('button', { name: 'Your account', exact: true }).click();
      await expect(page.getByRole('button', { name: 'Sign out', exact: true })).toBeVisible();
      await expectIconOrWords(page, 'account menu', 'Sign out');
      await page.keyboard.press('Escape');
      if (phone) await page.keyboard.press('Escape');
      await page.keyboard.press('Control+k');
      await expect(page.getByRole('dialog', { name: 'Command menu' }).getByRole('option').first()).toBeVisible();
      await expectIconOrWords(page, 'command menu', 'Settings');
    });
  });
}
