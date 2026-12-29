import { useSyncExternalStore } from 'react';
import { announce } from './announcer';
import type { TicketRequest } from './request-composer';

export const ticketRequestKey = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('');

// QuickTicket is a ticket sent from the title field. A retry keeps its key, so the server never adds it twice.
export type QuickTicket = TicketRequest & { key: string };
export type FailedTicket = QuickTicket & { message: string; retrying?: boolean };

// The title field's text and the tickets that were not added live here, outside the board, so they are still there after
// the person opens a request or another page, even when a send fails while they are away. Signing out clears them.
export type QuickTickets = { open: boolean; text: string; repository: string; failed: FailedTicket[] };
const none: QuickTickets = { open: false, text: '', repository: '', failed: [] };

let quick = none;
// visit changes on sign-out, so a send that ends later says nothing to the next person.
let visit = 0;
const listeners = new Set<() => void>();
function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export const useQuickTickets = () => useSyncExternalStore(subscribe, () => quick);

export function setQuickTickets(next: Partial<QuickTickets>) {
  quick = { ...quick, ...next };
  for (const listener of listeners) listener();
}

export function clearQuickTickets() {
  visit++;
  setQuickTickets(none);
}

export const discardQuickTicket = (key: string) => setQuickTickets({ failed: quick.failed.filter((row) => row.key !== key) });

export async function sendQuickTicket(ticket: QuickTicket, add: (ticket: TicketRequest, key: string) => Promise<void>) {
  const from = visit;
  const { repository, task, key } = ticket;
  const retry = quick.failed.find(row => row.key === key);
  if (retry?.retrying) return;
  if (retry) setQuickTickets({ failed: quick.failed.map(row => row === retry ? { ...row, retrying: true } : row) });
  try {
    await add({ repository, task }, key);
    if (retry && visit === from) discardQuickTicket(key);
  } catch (error) {
    if (visit !== from) return;
    const message = error instanceof TypeError ? 'Could not reach Factory.' : (error as Error).message;
    const failed = { repository, task, key, message };
    setQuickTickets({ failed: retry ? quick.failed.map(row => row.key === key ? failed : row) : [...quick.failed, failed] });
    announce(`Not added: ${task}. ${message}`, 'assertive');
  }
}
