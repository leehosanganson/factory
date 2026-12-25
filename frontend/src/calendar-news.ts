// The calendar's page asks to hear when something it may show has changed. One stream of the app tells it.
const listeners = new Set<() => void>();

export function heardCalendar() { for (const listener of listeners) listener(); }
export function onCalendarNews(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}
