// What the app's one stream of events says about notes and tickets, for the lists and pages that show them. No detail
// means that anything may have changed, such as after a new connection.
type Listener = (names?: string[]) => void;
function channel(key: string) {
  const listeners = new Set<Listener>();
  return {
    heard(data?: string) {
      let names: string[] | undefined;
      try { names = data === undefined ? undefined : (JSON.parse(data) as Record<string, string[] | undefined>)[key]; } catch { /* Anything may have changed. */ }
      for (const listener of listeners) listener(names);
    },
    on(listener: Listener) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
  };
}
// noteNews names the projects in which a note or a picture changed; ticketNews the tickets; scheduleNews nothing.
export const noteNews = channel('projects');
export const ticketNews = channel('ids');
export const scheduleNews = channel('');

// Start a read before awaiting it. A later read of the same resource invalidates this one, even
// when the earlier answer is already waiting in a batch to be displayed.
export function orderedReads() {
  const current = new Map<string, symbol>();
  return (key: string) => {
    const read = Symbol();
    current.set(key, read);
    return () => current.get(key) === read;
  };
}

const pauseMs = 1000;
const manyNames = 20;
// follow runs read for the news of one channel: never twice at the same time, and at most once a second, with all that
// was heard meanwhile. read gets no names when anything may have changed. It returns what stops it.
export function follow(news: ReturnType<typeof channel>, read: (names?: string[]) => Promise<unknown>) {
  let heard: Set<string> | 'all' | undefined;
  let timer: number | undefined;
  let busy = false;
  let stopped = false;
  const next = () => {
    if (busy || timer !== undefined || heard === undefined || stopped) return;
    timer = window.setTimeout(() => {
      timer = undefined;
      const names = heard === 'all' || heard!.size > manyNames ? undefined : [...heard!];
      heard = undefined;
      busy = true;
      void read(names).catch(() => {}).finally(() => { busy = false; next(); });
    }, pauseMs);
  };
  const off = news.on((names) => {
    if (!names) heard = 'all';
    else if (heard !== 'all') { heard ??= new Set(); for (const name of names) heard.add(name); }
    next();
  });
  return () => { stopped = true; off(); window.clearTimeout(timer); };
}
