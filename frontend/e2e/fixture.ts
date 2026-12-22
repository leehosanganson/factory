import { test as base, type Page } from '@playwright/test';

export * from '@playwright/test';

// The announcer repeats visible messages in hidden screen-reader regions, so a page-wide text lookup would find
// each message twice. Every spec imports test from here so page.getByText matches only what people see.
export const test: typeof base = base.extend<{ page: Page }>({
  page: async ({ page }, use) => {
    const getByText = page.getByText.bind(page);
    page.getByText = (text, options) => getByText(text, options).and(page.locator(':not([data-announcer])'));
    await use(page);
    // The dashboard keeps polling, so a test can end while a mocked route is still fetching. Closing the page would
    // then fail a test that already passed.
    if (!page.isClosed()) await page.unrouteAll({ behavior: 'ignoreErrors' });
  },
});

// reopen loads the current page again as a fresh navigation. page.reload() just after page.route() sometimes failed the
// navigation itself with net::ERR_TOO_MANY_RETRIES; leaving for about:blank first is the same page load (same tab, so
// cookies, localStorage and sessionStorage are kept) without that race. whileAway runs on about:blank, for routes that
// must not catch the old page's background requests.
export async function reopen(page: Page, whileAway?: () => Promise<unknown>) {
  const url = page.url();
  await page.goto('about:blank');
  await whileAway?.();
  await page.goto(url);
}
