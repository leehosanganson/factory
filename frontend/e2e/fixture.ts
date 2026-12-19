import { test as base, type Page } from '@playwright/test';

export * from '@playwright/test';

// The announcer repeats visible messages in hidden screen-reader regions, so a page-wide text lookup would find
// each message twice. Every spec imports test from here so page.getByText matches only what people see.
export const test: typeof base = base.extend<{ page: Page }>({
  page: async ({ page }, use) => {
    const getByText = page.getByText.bind(page);
    page.getByText = (text, options) => getByText(text, options).and(page.locator(':not([data-announcer])'));
    await use(page);
  },
});
