import { useSyncExternalStore } from 'react';

// The documents whose record was cut short, but whose whole text is on this page now, read from the files of the run that wrote them.
const shown = new Set<string>();
const listeners = new Set<() => void>();
let changes = 0;
const key = (jobID: string, path: string) => jobID + '\n' + path;
const tell = () => {
  changes++;
  listeners.forEach((listener) => listener());
};
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};

// showWhole marks a document as whole until the returned function is called.
export function showWhole(jobID: string, path: string) {
  shown.add(key(jobID, path));
  tell();
  return () => {
    shown.delete(key(jobID, path));
    tell();
  };
}

export const isShownWhole = (jobID: string, path: string) => shown.has(key(jobID, path));

// useShownWhole draws a component again when a document becomes whole.
export const useShownWhole = () => useSyncExternalStore(subscribe, () => changes);
