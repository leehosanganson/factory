import { useSyncExternalStore } from 'react';

const tickMs = 15_000;
const listeners = new Set<() => void>();
let timer: number | undefined;
function subscribe(listener: () => void) {
  listeners.add(listener);
  timer ??= window.setInterval(() => { for (const tick of listeners) tick(); }, tickMs);
  return () => {
    listeners.delete(listener);
    if (listeners.size) return;
    window.clearInterval(timer);
    timer = undefined;
  };
}

// useClockWords keeps words that depend on the time of day, such as 5m ago, up to date. The component renders again only
// when its own words change.
export const useClockWords = (words: () => string) => useSyncExternalStore(subscribe, words);
