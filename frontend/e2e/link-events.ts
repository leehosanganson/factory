import type { Page } from './fixture.js';

export async function ticketEvents(page: Page) {
  await page.addInitScript(() => {
    const Native = window.EventSource;
    window.EventSource = class extends Native {
      constructor(url: string | URL) {
        super(url);
        if (!String(url).endsWith('/threads/events')) return;
        window.addEventListener('change-ticket', () => this.dispatchEvent(new MessageEvent('threads', { data: '{"ids":["changed"]}' })));
        window.addEventListener('reconnect', () => { this.dispatchEvent(new Event('error')); this.dispatchEvent(new Event('ready')); });
      }
    };
  });
}

// The app gives a read 30 seconds. Here that is one second.
export async function shortReads(page: Page) {
  await page.addInitScript(() => {
    const native = AbortSignal.timeout.bind(AbortSignal);
    AbortSignal.timeout = ms => native(ms === 30000 ? 1000 : ms);
  });
}
