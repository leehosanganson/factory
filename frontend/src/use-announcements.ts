import { useAnnounce } from './announcer';
import { passwordAdvice, passwordRefused } from './sign-in-page';
import type { Address } from './use-address';
import type { Inbox } from './use-inbox';
import type { TicketLists } from './use-ticket-lists';
import type { OpenTicket } from './use-open-ticket';
import type { SignIn } from './sign-in';

// useAnnouncements reads out the messages of the page's own state. Messages that come together are read in this order.
export function useAnnouncements({ sessionLoaded, signInNotice, loginHint, loginError }: SignIn, setupNotice: string, { route, requestID }: Address, { thread, unavailable }: OpenTicket, { own: { threads, threadPageError, threadLoading }, project: { projectError }, boardScope }: TicketLists, inbox: Inbox) {
  useAnnounce(!sessionLoaded && 'Opening Factory', 'polite', 1000);
  useAnnounce(signInNotice);
  useAnnounce(loginHint);
  useAnnounce(loginError === passwordRefused ? `${passwordRefused} ${passwordAdvice}` : loginError, 'assertive');
  useAnnounce(setupNotice);
  // A message is read when it changes, so a failed refresh that repeats the same words is read once.
  useAnnounce(!!requestID && thread?.id !== requestID && unavailable !== requestID && 'Loading ticket', 'polite', 1000);
  useAnnounce(!!requestID && thread?.id !== requestID && unavailable === requestID && 'This ticket is not available.', 'assertive');
  useAnnounce(threadPageError, 'assertive');
  useAnnounce(boardScope === 'project' && projectError, 'assertive');
  useAnnounce(route === 'inbox' && inbox.inboxError, 'assertive');
  useAnnounce(route === 'inbox' && !inbox.inboxError && !inbox.rows && 'Loading Inbox', 'polite', 1000);
  useAnnounce(route === 'workbench' && !!threadLoading && !threads.length && 'Loading tickets', 'polite', 1000);
}
