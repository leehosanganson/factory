import { useSyncExternalStore } from 'react';

// TicketAttempt is one press of the New ticket window's Todo button. It lives outside the window, so a window that was
// left and built anew still knows what is being sent, and an answer finds the words it belongs to. form is everything
// the window held (formOf); fingerprint is what was sent, and the same one again keeps its key, so the server adds the
// ticket once. assigneeName names the assignee until the list it is in is read. error is why it was refused. The last attempt also survives a reload, but its answer does not.
export type TicketAttempt = { form: string; fingerprint: string; key: string; assignee: string; assigneeName: string; sending: boolean; error: string };

const storeKey = 'factory.compose.sent.v1';
let attempt = stored();
const listeners = new Set<() => void>();

function stored(): TicketAttempt | null {
  try {
    const { form, fingerprint, key, assignee, assigneeName } = JSON.parse(window.sessionStorage.getItem(storeKey) ?? '{}') as Record<string, unknown>;
    if ([form, fingerprint, key, assignee, assigneeName].every(value => typeof value === 'string')) return { form, fingerprint, key, assignee, assigneeName, sending: false, error: '' } as TicketAttempt;
  } catch { /* Without storage an attempt lasts as long as this page. */ }
  return null;
}

export const ticketAttempt = () => attempt;

export function setTicketAttempt(next: TicketAttempt | null) {
  attempt = next;
  try {
    if (next) window.sessionStorage.setItem(storeKey, JSON.stringify({ form: next.form, fingerprint: next.fingerprint, key: next.key, assignee: next.assignee, assigneeName: next.assigneeName }));
    else window.sessionStorage.removeItem(storeKey);
  } catch { /* It then lasts as long as this page. */ }
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export const useTicketAttempt = () => useSyncExternalStore(subscribe, ticketAttempt);
