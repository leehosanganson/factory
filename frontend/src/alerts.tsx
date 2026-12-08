import { useEffect, useRef, useState } from 'react';
import { threadLabel } from './thread-board';
import type { Thread } from './thread-board';

const storageKey = 'factory.alerts';
const baseTitle = document.title;
// Statuses that mean the person should come back and look.
const alertWords: Record<string, { title: string; body: string }> = {
  done: { title: 'is finished', body: 'Check the result before you use it.' },
  need_attention: { title: 'needs your attention', body: 'Open Factory to see what it needs.' },
};

type Permission = NotificationPermission | 'unsupported';

function permission(): Permission {
  return 'Notification' in window ? window.Notification.permission : 'unsupported';
}

function storedOn() {
  try { return window.localStorage.getItem(storageKey) === 'on'; } catch { return false; }
}

// useDoneAlerts tells the person when a request moves to Finished or Needs attention.
// The tab title counts unseen changes while the page is hidden, and a browser
// notification is shown when the person turned alerts on and the browser allows them.
export function useDoneAlerts(threads: Thread[], onOpen: (id: string) => void) {
  const [enabled, setEnabled] = useState(storedOn);
  const [allowed, setAllowed] = useState<Permission>(permission);
  const [asked, setAsked] = useState(false);
  const seen = useRef<Map<string, string> | null>(null);
  const unseen = useRef(0);
  const open = useRef(onOpen);
  open.current = onOpen;

  useEffect(() => {
    const clear = () => { if (!document.hidden) { unseen.current = 0; document.title = baseTitle; } };
    document.addEventListener('visibilitychange', clear);
    window.addEventListener('focus', clear);
    return () => { document.removeEventListener('visibilitychange', clear); window.removeEventListener('focus', clear); document.title = baseTitle; };
  }, []);

  useEffect(() => {
    const previous = seen.current;
    const next = new Map(threads.map((thread) => [thread.id, thread.status]));
    seen.current = next;
    // The first list only records where things stand; nothing has changed yet.
    if (!previous) return;
    for (const thread of threads) {
      const before = previous.get(thread.id);
      const words = alertWords[thread.status];
      // Only the owner's own requests carry a title; others' requests are not theirs to follow.
      if (!thread.title || !before || before === thread.status || !words) continue;
      if (document.hidden) {
        unseen.current += 1;
        document.title = `(${unseen.current}) ${baseTitle}`;
      }
      if (enabled && permission() === 'granted' && document.hidden) {
        const note = new window.Notification(`"${threadLabel(thread)}" ${words.title}`, { body: words.body, tag: thread.id });
        note.onclick = () => { window.focus(); open.current(thread.id); note.close(); };
      }
    }
  }, [threads, enabled]);

  async function turnOn() {
    if (!('Notification' in window)) return;
    const result = window.Notification.permission === 'default' ? await window.Notification.requestPermission() : window.Notification.permission;
    setAllowed(result);
    setAsked(true);
    if (result !== 'granted') return;
    try { window.localStorage.setItem(storageKey, 'on'); } catch { /* the setting lasts for this page only */ }
    setEnabled(true);
  }

  function turnOff() {
    try { window.localStorage.removeItem(storageKey); } catch { /* nothing stored */ }
    setEnabled(false);
  }

  return { enabled: enabled && allowed === 'granted', allowed, asked, turnOn, turnOff };
}

export function AlertsControl({ alerts }: { alerts: ReturnType<typeof useDoneAlerts> }) {
  if (alerts.allowed === 'unsupported') return null;
  if (alerts.enabled) return <p className="alerts-control muted">You will get a notification when a request finishes or needs you. <button className="quiet" type="button" onClick={alerts.turnOff}>Turn off</button></p>;
  // Explain a block only after the person asks, so the page does not open with a warning.
  if (alerts.allowed === 'denied' && alerts.asked) return <p className="alerts-control muted">This browser blocks notifications from Factory. To get them, allow notifications for this site in the browser's settings.</p>;
  return <p className="alerts-control"><button className="secondary" type="button" onClick={() => void alerts.turnOn()}>Notify me when work finishes</button></p>;
}
