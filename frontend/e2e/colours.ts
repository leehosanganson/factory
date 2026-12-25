import type { Page } from '@playwright/test';

// colour is a colour of the theme as the browser computes it, so that a test names the role and not the shade.
export const colour = (page: Page, token: string) => page.evaluate((name) => {
  const probe = document.body.appendChild(document.createElement('i'));
  probe.style.color = `var(--${name})`;
  const { color } = getComputedStyle(probe);
  probe.remove();
  return color;
}, token);
