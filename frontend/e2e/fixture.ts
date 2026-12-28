import { expect as baseExpect, test as base, type Page } from '@playwright/test';

export * from '@playwright/test';

// Chrome can measure a 44px button as 43.99998px, so sizes compare with a tolerance far smaller than a pixel.
const close = 0.01;
export const expect = baseExpect.extend({
  toBeGreaterThanOrEqual(actual: number, least: number) {
    return { pass: actual >= least - close, message: () => `expected ${actual} ${this.isNot ? 'not ' : ''}to be at least ${least}` };
  },
  toBeLessThanOrEqual(actual: number, most: number) {
    return { pass: actual <= most + close, message: () => `expected ${actual} ${this.isNot ? 'not ' : ''}to be at most ${most}` };
  },
}) as typeof baseExpect;

// The announcer repeats visible messages in hidden screen-reader regions, so a page-wide text lookup would find
// each message twice. Every spec imports test from here so page.getByText matches only what people see.
//
// The board's event stream is refused unless a spec asks for it with test.use({ liveBoard: true }), so the board keeps
// its 5-second timed refresh. The real stream knows nothing about the lists a spec makes up, and an open stream never
// lets the network go idle. A spec that mocks the stream needs no option: its later route wins.
//
// FACTORY_E2E_SLOWDOWN=4 gives the page a quarter of the processor. CI tries the tests a pull request changes this way.
const slowdown = Number(process.env.FACTORY_E2E_SLOWDOWN) || 1;
export const test = base.extend<{ page: Page; liveBoard: boolean }>({
  liveBoard: [false, { option: true }],
  page: async ({ page, liveBoard }, use) => {
    if (slowdown > 1) await (await page.context().newCDPSession(page)).send('Emulation.setCPUThrottlingRate', { rate: slowdown });
    if (!liveBoard) await page.route('**/ui/api/v1/threads/events', (route) => route.fulfill({ status: 404 }));
    const getByText = page.getByText.bind(page);
    page.getByText = (text, options) => getByText(text, options).and(page.locator(':not([data-announcer])'));
    await use(page);
    // The dashboard keeps polling, so a test can end while a mocked route is still fetching. Closing the page would
    // then fail a test that already passed.
    if (!page.isClosed()) await page.unrouteAll({ behavior: 'ignoreErrors' });
  },
});

// reopen loads the current page again as a fresh navigation: the same tab, so cookies, localStorage and sessionStorage are
// kept. It leaves for about:blank first. whileAway runs there, for routes that must not catch the old page's background
// requests.
export async function reopen(page: Page, whileAway?: () => Promise<unknown>) {
  const url = page.url();
  await page.goto('about:blank');
  await whileAway?.();
  await page.goto(url);
}
