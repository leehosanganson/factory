import { onLateSave } from './live/leaving';
import { onTicketNews } from './thread-events';

const quietMs = 250, betweenReadsMs = 3000, longestReadMs = 30000;

// Each request gets its own deadline, even when one refresh needs several pages.
export function readSignal(page: AbortSignal) {
  return AbortSignal.any([page, AbortSignal.timeout(longestReadMs)]);
}

// Combine news during a read or its cooldown into one refresh. A timeout aborts
// only the current read; leaving the page also cancels future refreshes.
export function readOnNews(read: (page: AbortSignal) => Promise<void>, hears: (ids?: string[]) => boolean) {
  const controller = new AbortController();
  const { signal } = controller;
  let timer: number | undefined;
  let reading = false;
  let again = false;
  let ended = 0;
  async function run() {
    timer = undefined;
    reading = true;
    again = false;
    try {
      await read(signal);
    } finally {
      reading = false;
      ended = performance.now();
      if (again && !signal.aborted) soon();
    }
  }
  function soon() {
    if (reading) again = true;
    else timer ??= window.setTimeout(run, Math.max(quietMs, ended + betweenReadsMs - performance.now()));
  }
  const news = (ids?: string[]) => { if (hears(ids)) soon(); };
  const forget = [onTicketNews(news), onLateSave(news)];
  void run();
  return { soon, stop: () => { controller.abort(); window.clearTimeout(timer); for (const each of forget) each(); } };
}
