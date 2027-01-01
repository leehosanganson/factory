import { expect, test, type Locator, type Page } from './fixture.js';
import { awkwardReview, expectNothingBroken, longTitle } from './awkward-samples.js';
import { openReview, requestID } from './review-mock.js';
import { project } from './projects-mock.js';
import { expectGap, expectSizes } from './sizes.js';

// Case                                     | Check
// Phone, upright, sideways, desktop, turn   | crowded ticket, both themes
// Many long projects, labels, Inbox count   | crowded ticket, both themes
// Focus and draft inside, one criterion     | pop-up editor, resize and sidebar crossing 860px
// Scrolled full page, no criteria           | visible Back link on resize without scrolling to the top
// Short window, large text, account open    | touch strip with 1, 12, 128 unread
// Two tabs, long description and comment    | storage event, visible words in both views
// Empty, older response, no edit permission | reader
// Reduced motion, focused comment, reload   | crowded ticket
// Failed storage, restart, two browsers     | blocked storage and unit/folding.test.ts
// The icon at the top (#1317): places, sizes | the fold icon is level with the logo
// Its tip: both themes, focus, hover, edges  | one look for every tip, a tip by keyboard focus
// Key [ in a field, a dialog, on a phone     | one key folds the sidebar
// Short window, letters twice as large       | the heading stays in sight
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
async function fullPage(page: Page) {
  await page.evaluate(hash => { location.hash = hash; }, `#request/${requestID}/page`);
  await expect(page.locator('.request-top')).toBeVisible();
  await expect(page.locator('.ticket-facts')).toBeVisible();
}

// The number stands above the drawing of the icon, to its right and inside the strip.
async function expectClearIcon(page: Page) {
  const inbox = page.locator('.sidebar').getByRole('link', { name: 'Inbox', exact: true });
  const badge = (await inbox.locator('.count-badge').boundingBox())!;
  const drawing = (await inbox.locator('svg path').boundingBox())!;
  expect(badge.y + badge.height).toBeLessThanOrEqual(drawing.y + .5);
  expect(badge.x + badge.width).toBeLessThanOrEqual(52);
  expect(badge.x + badge.width / 2).toBeGreaterThan(drawing.x + drawing.width / 2);
}

for (const [width, height] of [[1440, 900], [1180, 820], [820, 1180], [390, 844]]) test.describe(`${width}`, () => {
  test.use({ viewport: { width, height }, hasTouch: width < 1200 });
  test('crowded ticket', async ({ page }) => {
    const projects = Array.from({ length: 40 }, (_, i) => project(`p${i}`, `${i} ${longTitle}`));
    await page.route('**/ui/api/v1/project-groups', route => route.fulfill({ json: { projects, editable: true } }));
    await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { notifications: [{ id: 1, thread_id: 'other', status: 'comment', title: 'Market', created_at: '2026-12-21T10:00:00Z' }] } }));
    const full = awkwardReview();
    await openReview(page, { ...full, thread: { ...full.thread, position: 1 } });
    await fullPage(page);
    await expect(page.getByText('Looks good on my phone.')).toBeVisible();
    async function pictures(state: string) {
      if (!process.env.FOLD_PICTURES) return;
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        await page.screenshot({ path: `${process.env.FOLD_PICTURES}-${state}-${width}-${colorScheme}.png` });
      }
    }
    await pictures('open');
    const left = button(page, 'Fold sidebar'), right = button(page, 'Fold ticket column');
    if (width < 941) {
      await expect(left).toBeHidden();
      await expect(right).toBeHidden();
      await page.setViewportSize({ width: 1180, height: 820 });
      await expect(right).toBeVisible();
      return;
    }
    await expect(left).toBeVisible();
    const press = (target: typeof left) => width < 1200 ? target.tap() : target.click();
    const start = await left.boundingBox();
    if (width < 1200) expect(Math.min(start!.width, start!.height)).toBeGreaterThanOrEqual(44);
    await press(left);
    const openLeft = button(page, 'Open sidebar');
    await expect(openLeft).toBeVisible();
    expect((await openLeft.boundingBox())!.y).toBe(start!.y);
    await expect(page.locator('.sidebar')).toHaveCSS('width', '52px');
    await pictures('strip');
    const inbox = page.getByRole('link', { name: 'Inbox', exact: true });
    await expect(inbox).toHaveAccessibleDescription('1 unread');
    await expect(inbox.locator('.count-badge')).toBeInViewport();
    await inbox.hover();
    await expect(inbox.getByRole('tooltip')).toContainText('Inbox');
    await page.locator('.project-nav-list a').last().focus();
    await expect(page.locator('.project-nav-list a').last()).toBeInViewport();
    await expect(button(page, 'Your account')).toBeInViewport();
    const comment = page.locator('#thread-comment');
    await comment.fill('Keep this');
    const position = await right.boundingBox();
    await press(right);
    const openRight = button(page, 'Open ticket column');
    await expect(openRight).toBeVisible();
    expect(await openRight.boundingBox()).toEqual(position);
    await expect(comment).toBeFocused();
    await expect(comment).toHaveValue('Keep this');
    const available = await page.locator('.thread-review').evaluate(el => {
      const style = getComputedStyle(el);
      return el.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
    });
    await expect(page.locator('.ticket-body')).toHaveCSS('width', Math.min(1080, available) + 'px');
    await expect(page.locator('.ticket-facts')).toBeVisible();
    await expect(page.locator('.success-criteria')).toBeHidden();
    await expectNothingBroken(page, '.thread-result');
    await pictures('both');
    for (const name of ['Changed', 'Mentioned']) await expect(page.getByRole('region', { name })).toBeHidden();
    await page.reload();
    await expect(openLeft).toBeVisible();
    await expect(openRight).toBeVisible();
    await page.setViewportSize({ width: 820, height: 1180 });
    await expect(openRight).toBeHidden();
    await expect(page.locator('.success-criteria')).toBeVisible();
    await page.setViewportSize({ width, height });
    await expect(openRight).toBeVisible();
    await button(page, 'Success criteria 10 of 30').click();
    await expect(page.locator('.success-criteria')).toBeInViewport();
    for (const name of ['Changed', 'Mentioned']) {
      const heading = page.getByRole('region', { name }).getByRole('button', { name: new RegExp('^' + name) });
      await heading.focus();
      await expect(heading).toBeInViewport();
    }
    await openLeft.press('Enter');
    await expect(left).toBeFocused();
  });
});

test.describe('short touch strip', () => {
  test.use({ viewport: { width: 1180, height: 500 }, hasTouch: true });
  for (const count of [1, 12, 128]) test(count + ' unread', async ({ page }) => {
    const projects = Array.from({ length: 20 }, (_, i) => project('p' + i, i + longTitle));
    await page.route('**/ui/api/v1/project-groups', route => route.fulfill({ json: { projects, editable: true } }));
    const notifications = Array.from({ length: count }, (_, i) => ({ id: i + 1, thread_id: 'other' + i, status: 'comment', title: 'Market', created_at: '2026-12-21T10:00:00Z' }));
    await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { notifications } }));
    await openReview(page, awkwardReview());
    await fullPage(page);
    await button(page, 'Fold sidebar').tap();
    const strip = page.locator('.sidebar');
    const inbox = strip.getByRole('link', { name: 'Inbox', exact: true });
    await expect(inbox).toHaveAccessibleDescription(count + ' unread');
    await inbox.scrollIntoViewIfNeeded();
    await expectClearIcon(page);
    await expect(strip.locator('.project-nav-list a').first()).toBeVisible();
    for (const control of await strip.locator('button, a').all()) {
      const box = (await control.boundingBox())!;
      expect(Math.min(box.width, box.height), (await control.getAttribute('aria-label')) ?? '').toBeGreaterThanOrEqual(44);
    }
    if (process.env.FOLD_PICTURES) {
      await strip.screenshot({ path: process.env.FOLD_PICTURES + '-strip-' + count + '.png' });
      if (count === 128) await page.screenshot({ path: process.env.FOLD_PICTURES + '-short.png' });
    }
    await page.evaluate(() => { document.documentElement.style.fontSize = '200%'; });
    const projectLink = strip.locator('.project-nav-list a').last();
    await projectLink.focus();
    await expect(projectLink).toBeInViewport({ ratio: .99 });
    await button(page, 'Your account').tap();
    await expect(page.getByRole('dialog', { name: 'Account menu' })).toBeInViewport({ ratio: .99 });
    await button(page, 'Open sidebar').tap();
    await expect(button(page, 'Fold sidebar')).toBeInViewport();
  });
});

test.describe('wide', () => {
  test.use({ viewport: { width: 1440, height: 900 } });
  test('the number leaves the Inbox icon clear with a mouse', async ({ page }) => {
    let count = 1;
    await page.route('**/ui/api/v1/notifications*', route => route.fulfill({ json: { notifications: Array.from({ length: count }, (_, i) => ({ id: i + 1, thread_id: 'other' + i, status: 'comment', title: 'Market', created_at: '2026-12-21T10:00:00Z' })) } }));
    await openReview(page);
    await fullPage(page);
    await button(page, 'Fold sidebar').click();
    for (count of [1, 12, 128]) {
      await page.reload();
      await expect(page.locator('.sidebar').getByRole('link', { name: 'Inbox', exact: true })).toHaveAccessibleDescription(count + ' unread');
      await expectClearIcon(page);
    }
  });
  for (const [reducedMotion, moves] of [['no-preference', true], ['reduce', false]] as const) test(moves ? 'both sides pass through the middle' : 'reduced motion folds at once', async ({ page }) => {
    await page.emulateMedia({ reducedMotion });
    await openReview(page, awkwardReview());
    await fullPage(page);
    for (const [name, moving] of [['Fold sidebar', '.sidebar .nav-icon'], ['Fold ticket column', '.ticket-talk']]) {
      const [start, half, end] = await button(page, name).evaluate((node, selector) => {
        const thing = [...document.querySelectorAll(selector)].at(-1)!;
        const left = () => thing.getBoundingClientRect().left;
        const start = left();
        (node as HTMLElement).click();
        const animations = document.getAnimations().filter(animation => animation instanceof Animation && !(animation instanceof CSSTransition));
        for (const animation of animations) { animation.pause(); animation.currentTime = 40; }
        const half = left();
        for (const animation of animations) animation.finish();
        return [start, half, left()];
      }, moving);
      expect(Math.abs(end - start), name).toBeGreaterThan(1);
      if (!moves) expect(half, name).toBe(end);
      else {
        expect(half, name).toBeGreaterThan(Math.min(start, end));
        expect(half, name).toBeLessThan(Math.max(start, end));
      }
    }
  });
  test('keyboard names, tooltips and expanded state', async ({ page }) => {
    await openReview(page);
    await fullPage(page);
    for (const part of ['sidebar', 'ticket column']) {
      for (const action of ['Fold', 'Open']) {
        const name = action + ' ' + part;
        const toggle = button(page, name);
        await page.keyboard.press('Tab');
        await toggle.focus();
        await expect(toggle.getByRole('tooltip')).toHaveText(part === 'sidebar' ? name + '[' : name);
        await expect(toggle).toHaveAttribute('aria-expanded', String(action === 'Fold'));
        await expect(toggle.getByRole('tooltip')).toBeVisible();
        await toggle.press('Enter');
        await expect(button(page, (action === 'Fold' ? 'Open ' : 'Fold ') + part)).toBeFocused();
      }
    }
  });
  test('a second tab follows both choices', async ({ page, context }) => {
    await openReview(page);
    await fullPage(page);
    const second = await context.newPage();
    // The same session is signed in already, so the second tab only needs the same answers.
    for (const path of ['threads?limit=50', `threads/${requestID}`, `threads/${requestID}/entries`]) {
      const json = await page.evaluate(path => fetch(path).then(answer => answer.json()), '/ui/api/v1/' + path);
      await second.route(url => (url.pathname + url.search).startsWith('/ui/api/v1/' + path) && (path.endsWith('entries') || !url.pathname.endsWith('entries')), route => route.fulfill({ json }));
    }
    await second.goto(page.url());
    await expect(second.locator('.ticket-facts')).toBeVisible();
    for (const action of ['Fold', 'Open']) for (const part of ['sidebar', 'ticket column']) {
      await button(page, action + ' ' + part).click();
      await expect(button(second, part === 'sidebar' ? (action === 'Fold' ? 'Open sidebar' : 'Fold sidebar') : (action === 'Fold' ? 'Open ticket column' : 'Fold ticket column'))).toBeVisible();
    }
  });
  for (const by of ['resize', 'sidebar']) test('draft crossing 860px by ' + by, async ({ page }) => {
    await openReview(page, { criteria: [{ id: 'a', text: 'First', checked: true, revision: 1 }] });
    await fullPage(page);
    await button(page, 'Fold ticket column').click();
    await page.setViewportSize({ width: 1024, height: 820 });
    await button(page, 'Add criterion').click();
    const field = page.getByRole('textbox', { name: 'Criterion' });
    await field.fill('Half written');
    if (by === 'resize') await page.setViewportSize({ width: 1440, height: 820 });
    else await button(page, 'Fold sidebar').click();
    const open = button(page, 'Open ticket column');
    await expect(open).toBeFocused();
    await open.press('Enter');
    await expect(field).toHaveValue('Half written');
    if (by === 'resize') {
      await expect(button(page, 'Fold ticket column')).toBeFocused();
      await page.setViewportSize({ width: 1024, height: 820 });
      await expect(page.locator('.request-back')).toBeFocused();
      await expect(page.locator('.request-back')).toBeInViewport();
    }
  });
  for (const view of ['page', 'pop-up']) test('focused comment at the top: ' + view, async ({ page }) => {
    await openReview(page, awkwardReview());
    if (view === 'page') await fullPage(page);
    const comment = page.locator('#thread-comment');
    await comment.fill('Keep this');
    expect(await comment.evaluate(node => node.closest('.request-peek')?.scrollTop ?? window.scrollY)).toBe(0);
    const top = (await comment.boundingBox())!.y;
    for (const action of ['Fold', 'Open']) {
      await button(page, action + ' ticket column').click();
      await expect(comment).toBeFocused();
      await expect(comment).toBeInViewport();
      await page.locator('.ticket-talk').evaluate(async node => {
        await Promise.allSettled(node.getAnimations().map(animation => animation.finished));
      });
      expect(Math.abs((await comment.boundingBox())!.y - top)).toBeLessThan(2);
    }
  });
  test('resize a scrolled ticket without criteria', async ({ page }) => {
    await openReview(page, { ...awkwardReview(), criteria: [] });
    await fullPage(page);
    await expect(page.getByText('Looks good on my phone.')).toBeVisible();
    const fold = button(page, 'Fold ticket column');
    await fold.focus();
    await page.evaluate(() => window.scrollTo(0, 1200));
    await expect(fold).toBeInViewport();
    await page.setViewportSize({ width: 1024, height: 900 });
    const back = page.locator('.request-back');
    await expect(back).toBeFocused();
    await expect(back).toBeInViewport({ ratio: 1 });
    expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(400);
  });
  test('a focused date folded out of view returns focus to the toggle', async ({ page }) => {
    await openReview(page, awkwardReview());
    await fullPage(page);
    await expect(page.getByText('Looks good on my phone.')).toBeVisible();
    await page.evaluate(() => window.scrollTo(0, 1200));
    const date = page.locator('[data-ticket-dates]');
    await date.focus();
    await expect(date).toBeInViewport();
    const scroll = await page.evaluate(() => window.scrollY);
    expect(scroll).toBeGreaterThan(400);
    await button(page, 'Fold ticket column').click();
    await expect(date).toBeVisible();
    await expect(date).not.toBeInViewport();
    await expect(button(page, 'Open ticket column')).toBeFocused();
  });
  for (const view of ['page', 'pop-up']) test('words in a long description and message: ' + view, async ({ page }) => {
    const sample = awkwardReview();
    const words = 'Ask the supplier about the price of the seeds. '.repeat(90);
    sample.entries[0].body = words + 'Bookmark ' + words;
    // Leave enough text below the bookmark to scroll it to the bar even at the wider full-page measure.
    sample.entries[11].body = words + 'Bookmark ' + words.repeat(2);
    await openReview(page, sample);
    if (view === 'page') await fullPage(page);
    for (const area of ['.ticket-story', '.ticket-discussion']) {
      const block = page.locator(area).getByText('Bookmark');
      await expect(block).toBeVisible();
      const measure = (scroll = false) => block.evaluate((node, scroll) => {
        const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
        let text = walker.nextNode()!;
        while (!text.textContent!.includes('Bookmark')) text = walker.nextNode()!;
        const line = document.createRange();
        line.setStart(text, text.textContent!.indexOf('Bookmark'));
        line.collapse(true);
        const bar = document.querySelector('.request-top, .peek-actions')!;
        if (scroll) (node.closest('.request-peek') ?? window).scrollBy(0, line.getBoundingClientRect().top - bar.getBoundingClientRect().bottom - 4);
        return line.getBoundingClientRect().top;
      }, scroll);
      const start = await measure(true);
      for (const action of ['Fold', 'Open']) {
        // click() may scroll the pop-up before it presses.
        const box = (await button(page, action + ' ticket column').boundingBox())!;
        await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
        await expect(button(page, (action === 'Fold' ? 'Open' : 'Fold') + ' ticket column')).toBeVisible();
        await block.evaluate(async node => { await Promise.allSettled(node.closest('.ticket-story, .ticket-talk')!.getAnimations().map(a => a.finished)); });
        if (view === 'pop-up' && action === 'Fold') await expect(page.locator('.ticket-body')).toHaveCSS('width', '736px');
        expect(Math.abs(await measure() - start), area).toBeLessThan(25);
      }
    }
  });
  test('pop-up editor survives folding and the decision stays', async ({ page }) => {
    await openReview(page, { criteria: [{ id: 'a', text: 'First', checked: true, revision: 1 }] });
    await button(page, 'Add criterion').click();
    const field = page.getByRole('textbox', { name: 'Criterion' });
    await field.fill('Second');
    await button(page, 'Fold ticket column').click();
    await expect(button(page, 'Open ticket column')).toBeFocused();
    await expect(button(page, 'Approve')).toBeInViewport();
    await button(page, 'Success criteria 1 of 1').click();
    await expect(field).toHaveValue('Second');
  });
  test('folding while reading keeps the same message in place with motion on', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await openReview(page, awkwardReview());
    await fullPage(page);
    const message = page.getByText('Looks good on my phone.');
    await message.evaluate(node => window.scrollBy(0, node.getBoundingClientRect().top - 70));
    const top = (await message.boundingBox())!.y;
    for (const name of ['Fold sidebar', 'Fold ticket column', 'Open ticket column', 'Open sidebar']) {
      await button(page, name).click();
      await page.locator('.ticket-talk').evaluate(async node => {
        await Promise.allSettled(node.getAnimations().map(animation => animation.finished));
      });
      expect(Math.abs((await message.boundingBox())!.y - top), name).toBeLessThan(2);
    }
  });
  test('reader with no criteria or dates', async ({ page }) => {
    await openReview(page, { readOnly: true });
    await button(page, 'Fold ticket column').press('Enter');
    await expect(page.locator('.ticket-state')).toBeVisible();
    await expect(button(page, 'Add ticket fields')).toBeHidden();
    await expect(page.locator('.criteria-open')).toBeHidden();
  });
  test('blocked storage still works from pop-up to full page', async ({ page }) => {
    await page.addInitScript(() => Object.defineProperty(window, 'localStorage', { get() { throw Error('Denied'); } }));
    await openReview(page);
    await button(page, 'Fold ticket column').click();
    await fullPage(page);
    await expect(button(page, 'Open ticket column')).toBeVisible();
    await button(page, 'Fold sidebar').click();
    await expect(button(page, 'Open sidebar')).toBeVisible();
    await page.reload();
    await expect(button(page, 'Fold sidebar')).toBeVisible();
    await expect(button(page, 'Fold ticket column')).toBeVisible();
  });
});

// 1317: the icon at the top of the sidebar.
const sidebar = (page: Page) => page.locator('.sidebar');
const box = async (part: Locator) => (await part.boundingBox())!;
const middle = async (part: Locator) => { const { y, height } = await box(part); return y + height / 2; };
const longName = 'A project with a name that goes on and on because nobody stopped the person who wrote it';
async function openTicket(page: Page) {
  await page.route('**/ui/api/v1/project-groups', route => route.fulfill({ json: { projects: [project('p1', 'Garden'), project('p2', longName)], editable: true } }));
  await openReview(page, awkwardReview());
  await fullPage(page);
}

for (const [width, height, size] of [[1440, 900, 30], [941, 700, 30], [1180, 820, 44], [1024, 768, 44]]) test.describe(`fold icon at ${width}`, () => {
  test.use({ viewport: { width, height }, hasTouch: size === 44 });
  test('the fold icon is level with the logo and keeps its height', async ({ page }) => {
    await openTicket(page);
    const fold = button(page, 'Fold sidebar'), search = button(page, 'Search Factory'), home = page.getByRole('link', { name: 'Factory home' });
    await expectSizes(fold, { width: size, height: size });
    await expectGap(search, fold, 0);
    // The logo is drawn before the word, in the middle of the link.
    const logo = await home.evaluate(link => {
      const style = getComputedStyle(link, '::before'), word = document.createRange();
      word.selectNodeContents(link);
      const box = word.getBoundingClientRect();
      return { logo: link.getBoundingClientRect().y + parseFloat(style.marginTop) + parseFloat(style.height) / 2, word: box.y + box.height / 2, end: box.right };
    });
    const line = await middle(fold.locator('svg'));
    for (const [what, at] of Object.entries({ logo: logo.logo, word: logo.word, search: await middle(search.locator('svg')) })) expect(Math.abs(at - line), what).toBeLessThanOrEqual(.5);
    const [iconPlace, bar] = [await box(fold), await box(sidebar(page))];
    expect(logo.end).toBeLessThanOrEqual((await box(search)).x);
    expect(iconPlace.x + iconPlace.width).toBeLessThanOrEqual(bar.x + bar.width - 8);
    const title = page.locator('h2[data-current-thread]');
    const top = (await box(title)).y;
    await (size === 44 ? fold.tap() : fold.click());
    const open = button(page, 'Open sidebar');
    await expectSizes(open, { width: 44, height: size });
    expect(await middle(open.locator('svg'))).toBe(line);
    expect((await box(title)).y).toBe(top);
    await expect(home).toHaveCount(0);
    await expectGap(open, search, 0);
    // One column: the same field and the same middle for every icon.
    for (const part of [search, button(page, 'New ticket'), page.getByRole('link', { name: 'Inbox', exact: true }), button(page, 'Your account')]) {
      await expectSizes(part, { width: 44, height: size });
      expect((await box(part)).x).toBe((await box(open)).x);
    }
    await expect(page.locator('.icon-hint:popover-open')).toHaveCount(0);
  });
});

test.describe('1317', () => {
  test.use({ viewport: { width: 1440, height: 900 } });
  for (const colorScheme of ['light', 'dark'] as const) test('one look for every tip, beside the strip: ' + colorScheme, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    await openTicket(page);
    const look = (tip: Locator) => tip.evaluate(node => {
      const probe = document.body.appendChild(document.createElement('i'));
      const token = (name: string) => { probe.style.color = `var(${name})`; return getComputedStyle(probe).color; };
      const style = getComputedStyle(node), named = { ink: token('--ink'), panel: token('--panel'), line: token('--line-strong') };
      probe.remove();
      return [style.color === named.ink, style.backgroundColor === named.panel, style.borderTopColor === named.line, style.borderTopWidth];
    });
    for (const name of ['Fold sidebar', 'Search Factory', 'Fold ticket column']) {
      const control = button(page, name), tip = control.getByRole('tooltip');
      await control.hover();
      await expectSizes(tip, { height: 28, text: 13, padding: [4, 8, 4, 8] });
      expect(await look(tip), name).toEqual([true, true, true, '1px']);
      await expectGap(control, tip, 6);
      const [icon, words] = [await box(control), await box(tip)];
      expect(words.y, name + ' stands below').toBeGreaterThanOrEqual(icon.y + icon.height);
    }
    await expect(button(page, 'Fold sidebar').locator('kbd')).toHaveText('[');
    await button(page, 'Fold sidebar').click();
    const controls = [button(page, 'Open sidebar'), button(page, 'Search Factory'), page.getByRole('link', { name: 'Inbox', exact: true }), page.getByRole('link', { name: longName }), button(page, 'Your account')];
    for (const control of controls) {
      const tip = control.getByRole('tooltip');
      await control.hover();
      await expect(tip).toBeInViewport({ ratio: 1 });
      await expectGap(control, tip, 8);
      expect(Math.abs(await middle(tip) - await middle(control))).toBeLessThanOrEqual(1);
      expect(await look(tip)).toEqual([true, true, true, '1px']);
    }
    await expect(controls[3].getByRole('tooltip', { includeHidden: true })).toHaveText(longName);
    // The pressed icon goes to the other side; pointing at it there shows its tip again.
    await controls[0].hover();
    await controls[0].click();
    await button(page, 'Fold sidebar').hover();
    await expect(button(page, 'Fold sidebar').getByRole('tooltip')).toBeVisible();
  });
  test('a tip by keyboard focus closes with Escape and keeps its line in high contrast', async ({ page }) => {
    await page.emulateMedia({ forcedColors: 'active' });
    await openTicket(page);
    await page.getByRole('link', { name: 'Factory home' }).focus();
    await page.keyboard.press('Tab');
    await expect(button(page, 'Search Factory')).toBeFocused();
    await page.keyboard.press('Tab');
    const fold = button(page, 'Fold sidebar'), tip = fold.getByRole('tooltip');
    await expect(fold).toBeFocused();
    await expect(fold).toHaveAttribute('aria-keyshortcuts', '[');
    await expect(tip).toBeVisible();
    const [line, ground] = await tip.evaluate(node => [getComputedStyle(node).borderTopColor, getComputedStyle(node).backgroundColor]);
    expect(line).not.toBe(ground);
    await page.keyboard.press('Escape');
    await expect(tip).toBeHidden();
    await expect(fold).toBeFocused();
    await fold.press('Enter');
    // Folded, the icon comes first for the keyboard too.
    await page.keyboard.press('Tab');
    await expect(button(page, 'Search Factory')).toBeFocused();
  });
  test('one key folds the sidebar, except in a field, behind a menu or dialog and on a phone', async ({ page }) => {
    await openTicket(page);
    const open = button(page, 'Open sidebar'), fold = button(page, 'Fold sidebar'), search = button(page, 'Search Factory');
    await search.focus();
    await page.keyboard.press('[');
    await expect(open).toBeVisible();
    await expect(search).toBeFocused();
    await page.keyboard.press('[');
    await expect(fold).toBeVisible();
    await expect(search).toBeFocused();
    await page.getByRole('link', { name: 'Factory home' }).focus();
    await page.keyboard.press('[');
    await expect(open).toBeFocused();
    await page.keyboard.press('[');
    await expect(fold).toBeFocused();
    const comment = page.locator('#thread-comment');
    await comment.focus();
    await page.keyboard.type('[1]');
    await expect(comment).toHaveValue('[1]');
    await expect(fold).toBeVisible();
    await comment.blur();
    await page.keyboard.press('?');
    await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toContainText('Fold sidebar [');
    await page.keyboard.press('[');
    await expect(sidebar(page)).not.toHaveAttribute('data-folded');
    await page.keyboard.press('Escape');
    // Small menus leave the page behind them in use, but the key waits for them too.
    for (const [trigger, menu] of [[button(page, 'Your account'), page.getByRole('dialog', { name: 'Account menu' })], [button(page, 'More actions'), button(page, 'Save for reuse')]]) {
      await trigger.click();
      await expect(menu).toBeVisible();
      await page.keyboard.press('[');
      await expect(menu).toBeVisible();
      await expect(sidebar(page)).not.toHaveAttribute('data-folded');
      await page.keyboard.press('Escape');
      await expect(menu).toBeHidden();
      for (const then of [open, fold]) {
        await page.keyboard.press('[');
        await expect(then).toBeVisible();
      }
    }
    for (const [width, height] of [[820, 1180], [390, 844]]) {
      await page.setViewportSize({ width, height });
      await expect(page.locator('.phone-bar')).toBeAttached();
      await expect(fold).toHaveCount(0);
      await page.keyboard.press('[');
      await page.keyboard.press('?');
      await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toContainText('Command menu');
      await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).not.toContainText('Fold sidebar');
      await page.keyboard.press('Escape');
    }
    await page.keyboard.press('Control+k');
    await page.getByRole('combobox', { name: 'Search Factory' }).fill('sidebar');
    await expect(page.getByRole('option', { name: 'Fold sidebar' })).toHaveCount(0);
    await page.keyboard.press('Escape');
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(fold).toBeVisible();
    for (const [name, then] of [['Fold sidebar', open], ['Open sidebar', fold]] as const) {
      await page.keyboard.press('Control+k');
      await page.getByRole('combobox', { name: 'Search Factory' }).fill('sidebar');
      await expect(page.getByRole('option', { name })).toContainText('[');
      await page.getByRole('option', { name }).click();
      await expect(then).toBeVisible();
    }
  });
  test('an open tip does not stay behind when the key moves its button', async ({ page }) => {
    await openTicket(page);
    await page.getByRole('link', { name: 'Factory home' }).focus();
    for (const [name, moved] of [['Search Factory', 'Search Factory'], ['Fold sidebar', 'Open sidebar'], ['Open sidebar', 'Fold sidebar']]) {
      await page.keyboard.press('Tab');
      await button(page, name).focus();
      await expect(button(page, name).getByRole('tooltip')).toBeVisible();
      await page.keyboard.press('[');
      await expect(button(page, moved)).toBeFocused();
      await expect(page.locator('.icon-hint:popover-open')).toHaveCount(0);
      // The search is tried from the open bar; the fold icon from both sides.
      if (name === 'Search Factory') await page.keyboard.press('[');
    }
    // Focus that comes back shows the tip at the new place.
    await page.keyboard.press('Tab');
    await page.keyboard.press('Shift+Tab');
    const fold = button(page, 'Fold sidebar'), tip = fold.getByRole('tooltip');
    await expect(tip).toBeVisible();
    await expectGap(fold, tip, 6);
  });
  test('the heading stays in sight in a short window and with letters twice as large', async ({ page }) => {
    await page.setViewportSize({ width: 941, height: 300 });
    await openTicket(page);
    await page.evaluate(() => { document.documentElement.style.fontSize = '200%'; });
    for (const name of ['Fold sidebar', 'Open sidebar']) {
      const scroll = page.locator('.sidebar-scroll');
      await scroll.evaluate(node => { node.scrollTop = node.scrollHeight; });
      expect(await scroll.evaluate(node => node.scrollTop)).toBeGreaterThan(0);
      for (const part of [button(page, name), button(page, 'Search Factory')]) {
        await expect(part).toBeInViewport({ ratio: 1 });
        const [place, bar] = [await box(part), await box(sidebar(page))];
        expect(place.x + place.width).toBeLessThanOrEqual(bar.x + bar.width);
      }
      await button(page, name).click();
    }
  });
});
