import { onLateSave } from './live/leaving';
import { onTicketNews } from './thread-events';

// Reads now, and again after news it hears, a save that took long or a stream that came back (no ids: anything may
// have changed). News during a read makes one more read after it, so steady news can't keep cancelling a slow answer.
export function readOnNews(read: (signal: AbortSignal) => Promise<void>, hears: (ids?: string[]) => boolean) {
  const controller = new AbortController();
  const { signal } = controller;
  let timer: number | undefined;
  let reading = false;
  let again = false;
  async function run() {
    timer = undefined;
    again = reading;
    if (reading) return;
    reading = true;
    await read(signal);
    reading = false;
    if (again && !signal.aborted) void run();
  }
  const soon = () => { timer ??= window.setTimeout(run, 250); };
  const news = (ids?: string[]) => { if (hears(ids)) soon(); };
  const forget = [onTicketNews(news), onLateSave(news)];
  void run();
  return { soon, stop: () => { controller.abort(); window.clearTimeout(timer); for (const each of forget) each(); } };
}
