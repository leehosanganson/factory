import { useCallback, useLayoutEffect, useRef, useState } from 'react';
import type { Notification } from './inbox';
import type { Session } from './request-review';
import { api } from './api';
import type { Address } from './use-address';

export type Inbox = ReturnType<typeof useInbox>;

// useInbox reads the notifications and remembers, in this browser, which of them the person has seen.
export function useInbox(session: Session, { route, requestID }: Address) {
  const [notifications, setNotifications] = useState<Notification[]>();
  const [inboxError, setInboxError] = useState('');
  const [lastSeen, setLastSeen] = useState(0);
  const [opened, setOpened] = useState<number[]>([]);
  // What had been read when the Inbox opened. Its rows keep their unread marks until the person leaves the page.
  const [visit, setVisit] = useState<{ seen: number }>();
  const inboxRead = useRef<AbortController | null>(null);
  const refreshInbox = useCallback(async () => {
    if (inboxRead.current) return;
    const controller = new AbortController();
    inboxRead.current = controller;
    try {
      const page = await api<{ notifications?: Notification[] }>('/v1/notifications?limit=50', { signal: controller.signal }, session.csrf);
      if (!controller.signal.aborted) {
        setNotifications(page.notifications ?? []);
        setInboxError('');
      }
    } catch {
      if (!controller.signal.aborted) setInboxError("Couldn't load Inbox.");
    } finally {
      if (inboxRead.current === controller) inboxRead.current = null;
    }
  }, [session.csrf]);
  // Completion IDs are ordered, but the API has no read receipts.
  const seenKey = session.principal_id && 'factory.inbox.lastSeen.' + session.principal_id;
  useLayoutEffect(() => { setOpened([]); setLastSeen(0); setVisit(undefined); }, [seenKey]);
  useLayoutEffect(() => {
    if (route !== 'inbox') setVisit(undefined);
    if (!notifications) return;
    const newest = route === 'inbox' ? Math.max(0, ...notifications.map(item => item.id)) : 0;
    let seen = newest;
    // The open ticket's latest notice counts as read, however the ticket was opened.
    const read = notifications.find(item => item.thread_id === requestID)?.id;
    const add = (ids: number[]) => read && !ids.includes(read) ? [...ids, read] : ids;
    let saved: number[] = [];
    let stored = 0;
    if (seenKey) {
      try {
        const value = Number(localStorage.getItem(seenKey));
        const listed = new Set(notifications.map(item => item.id));
        saved = (localStorage.getItem(seenKey + '.opened') ?? '').split(',').map(Number).filter(id => listed.has(id));
        if (newest) localStorage.removeItem(seenKey + '.opened');
        else if (read && !saved.includes(read)) localStorage.setItem(seenKey + '.opened', add(saved).join(','));
        stored = Number.isSafeInteger(value) ? value : 0;
        seen = Math.max(stored, newest);
        if (newest > stored) localStorage.setItem(seenKey, String(newest));
      } catch { /* Keep tracking this tab when browser storage is blocked. */ }
    }
    setOpened(previous => add([...new Set([...previous, ...saved])]));
    if (route === 'inbox') setVisit(previous => previous ?? { seen: Math.max(stored, lastSeen) });
    setLastSeen(previous => Math.max(previous, seen));
  }, [route, requestID, notifications, seenKey, lastSeen]);
  // Newest first. A comment or assignment doesn't settle an earlier question.
  const notices = new Map<string, Notification>();
  const transitions = new Map<string, string>();
  for (const item of notifications ?? []) {
    if (!notices.has(item.thread_id)) notices.set(item.thread_id, item);
    if (!transitions.has(item.thread_id) && (item.status === 'needs_answer' || item.status === 'done')) {
      transitions.set(item.thread_id, item.status);
    }
  }
  const inboxRows = [...notices.values()];
  const unreadSince = (seen: number) => (item: Notification) => item.id > seen && !opened.includes(item.id);
  const unread = inboxRows.filter(unreadSince(visit?.seen ?? lastSeen)).length;
  function stop() {
    inboxRead.current?.abort();
    inboxRead.current = null;
  }
  function reset() {
    setNotifications(undefined);
    setOpened([]);
    setInboxError('');
    setLastSeen(0);
  }
  return {
    rows: notifications && inboxRows, asked: (id: string) => transitions.get(id) === 'needs_answer', isUnread: unreadSince(visit?.seen ?? lastSeen), unread,
    inboxError, refreshInbox, stop, reset,
  };
}
