import { expect, test } from './fixture.js';
import { contrast } from './colours.js';
import { mockTickets, signIn, todoRow } from './tickets-mock.js';

for (const colorScheme of ['light', 'dark'] as const) test(`hover and pressed fills keep labels readable in ${colorScheme}`, async ({ page }) => {
  await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
  await mockTickets(page, [todoRow('one', 'Write a note')]);
  await signIn(page, test.info());
  const samples = page.locator('.workbench');
  await samples.evaluate(surface => {
    const row = surface.appendChild(document.createElement('div'));
    row.style.cssText = 'position:fixed;top:100px;left:100px;z-index:1000;background:var(--panel)';
    row.innerHTML = ['main', 'secondary', 'quiet', 'page-create', 'danger-text', 'danger'].map(kind =>
      '<button class="' + kind + '">' + kind + '</button>').join('') +
      '<span class="segments"><button aria-pressed="true">Button</button><label><input type="radio" checked>Radio</label></span>';
    row.id = 'samples';
  });
  const fills = [];
  for (const control of await page.locator('#samples button, #samples label').all()) {
    const states = [];
    await control.hover();
    for (const state of ['hover', 'pressed']) {
      if (state === 'pressed') await page.mouse.down();
      const { ink, fill, name } = await control.evaluate(element => {
        // Resolve color-mix() and transparent fills to the pixels on the panel.
        const ctx = document.createElement('canvas').getContext('2d')!;
        const rgb = (color: string) => {
          ctx.fillStyle = color;
          ctx.fillRect(0, 0, 1, 1);
          return Array.from(ctx.getImageData(0, 0, 1, 1).data).slice(0, 3);
        };
        rgb(getComputedStyle(document.querySelector('#samples')!).backgroundColor);
        const css = getComputedStyle(element);
        return { fill: rgb(css.backgroundColor), ink: rgb(css.color), name: element.textContent };
      });
      expect.soft(contrast(ink, fill), name + ' ' + state).toBeGreaterThanOrEqual(4.5);
      states.push(fill);
    }
    await page.mouse.up();
    fills.push(states);
  }
  expect(fills.at(-1)).toEqual(fills.at(-2));
  // A choice that cannot be picked now does not react.
  const radio = page.locator('#samples label');
  await radio.locator('input').evaluate((input: HTMLInputElement) => { input.disabled = true; });
  await radio.hover();
  await expect(radio).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
});

for (const touch of [false, true]) test.describe(touch ? 'touch' : 'mouse', () => {
  test.use({ hasTouch: touch, viewport: { width: 1133, height: 665 } });
  for (const colorScheme of ['light', 'dark'] as const) test(`flat buttons have one height and readable labels in ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
    await mockTickets(page, [todoRow('one', 'Write a note')]);
    await signIn(page, test.info());
    const create = page.getByRole('button', { name: 'New ticket', exact: true }).first();
    const size = touch ? '44px' : '30px';
    await expect(create).toHaveCSS('height', size);
    await expect(page.getByRole('button', { name: 'Filter', exact: true })).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    // An open group is not the board's main action.
    await expect(page.locator('.done-lane .rows-toggle')).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
    await create.click();
    const form = page.locator('.ticket-compose');
    await expect(form).toBeVisible();
    await page.getByLabel('Ticket title', { exact: true }).fill('Write a note');
    const buttons = form.locator('button:visible');
    for (const button of await buttons.all()) {
      await expect(button).toHaveCSS('height', size);
      await expect(button).toHaveCSS('border-width', '0px');
      await expect(button).toHaveCSS('box-shadow', 'none');
    }
    // Put every variant on the same surface, including states that cannot occur together in a form.
    const samples = await form.evaluate(surface => {
      const rgb = (css: string) => (css.match(/[\d.]+/g) ?? []).slice(0, 3).map(Number);
      return ['main', 'secondary', 'quiet', 'page-create', 'icon-action', 'danger-text', 'danger', 'disabled', 'waiting'].map(kind => {
        const button = surface.appendChild(document.createElement('button'));
        button.className = kind;
        button.disabled = kind === 'disabled' || kind === 'waiting';
        if (kind === 'waiting') button.setAttribute('aria-busy', 'true');
        button.textContent = 'Save';
        const css = getComputedStyle(button);
        const fill = css.backgroundColor === 'rgba(0, 0, 0, 0)' ? getComputedStyle(surface).backgroundColor : css.backgroundColor;
        const result = { kind, fill: rgb(fill), ink: rgb(css.color), shadow: css.boxShadow, opacity: css.opacity };
        button.remove();
        return result;
      });
    });
    for (const sample of samples) {
      expect(sample.opacity, sample.kind).toBe('1');
      expect(contrast(sample.ink, sample.fill), sample.kind).toBeGreaterThanOrEqual(4.5);
    }
    const waiting = samples.find(s => s.kind === 'waiting')!;
    expect(waiting.shadow).toContain('inset');
    expect(waiting.fill).not.toEqual(samples.find(s => s.kind === 'disabled')!.fill);
  });
});
