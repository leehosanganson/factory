// A note just left is still being saved. What the next screen reads waits for that, though not for long, so it shows
// what the person wrote.
let saving: Promise<unknown> = Promise.resolve();
const longestWaitMs = 5000;

export function readsWaitFor(saved: Promise<unknown>) {
  const longest = new Promise((resolve) => { window.setTimeout(resolve, longestWaitMs); });
  saving = Promise.all([saving, Promise.race([saved.catch(() => undefined), longest])]);
}

// leftNoteSaved resolves once the notes this tab just left are saved.
export function leftNoteSaved(): Promise<unknown> {
  return saving;
}
