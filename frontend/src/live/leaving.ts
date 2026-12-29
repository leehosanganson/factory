// A note just left is still being saved. What the next screen reads waits for that, though not for long, so it shows
// what the person wrote.
let saving: Promise<unknown> = Promise.resolve();
const longestWaitMs = 5000;

// What was read before a save that took longer is read again after it.
const lateListeners = new Set<() => void>();
export function onLateSave(listener: () => void) {
  lateListeners.add(listener);
  return () => { lateListeners.delete(listener); };
}

export function readsWaitFor(saved: Promise<unknown>) {
  let late = false;
  const longest = new Promise<void>((resolve) => { window.setTimeout(() => { late = true; resolve(); }, longestWaitMs); });
  const done = saved.catch(() => undefined).then(() => { if (late) for (const notify of lateListeners) notify(); });
  saving = Promise.all([saving, Promise.race([done, longest])]);
}

// leftNoteSaved resolves once the notes this tab just left are saved.
export function leftNoteSaved(): Promise<unknown> {
  return saving;
}
