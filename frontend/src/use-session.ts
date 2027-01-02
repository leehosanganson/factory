import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { forgetActions } from './actions';
import { clearComments, restoreWrites, ticketWrites } from './ticket-writes';
import type { Session } from './request-review';
import { clearUnsentText } from './draft-storage';
import { passwordChangeRequiredEvent } from './api';
import { routeFromHash } from './route';

// projectsOf changes when the projects the signed-in person may open, or who else may open them, do.
export const projectsOf = (session: Session) => JSON.stringify([session.repositories ?? [], session.folder_projects ?? [], session.limited_projects ?? []]);

// One empty list for every session without folders, so effects and contexts that compare it see no change.
export const noFolders: string[] = [];

export type SignedIn = ReturnType<typeof useSession>;

// useSession holds who is signed in, and notices when the browser belongs to someone else by now. unmount takes the whole
// app off the page; it must never change.
export function useSession(unmount: () => void) {
  const [sessionFailed, setSessionFailed] = useState(false);
  const [session, setSession] = useState<Session>({ authenticated: false });
  const { authenticated, role, csrf, principal_id, must_change_password } = session;
  const signedIn = useRef({ authenticated, role, csrf, principal_id, must_change_password, read: 0, prompted: '' });
  useLayoutEffect(() => {
    signedIn.current = { authenticated, role, csrf, principal_id, must_change_password, read: 0, prompted: '' };
  }, [authenticated, role, csrf, principal_id, must_change_password]);
  const mounted = useRef(true);
  // Each sign-in and sign-out counts one up, so that a late answer for the person before can be told.
  const loginGeneration = useRef(0);

  const checkSession = useCallback(async (): Promise<'same' | 'changed' | 'unknown' | 'overtaken'> => {
    const started = signedIn.current;
    if (!started.authenticated || started.must_change_password) return 'changed';
    const read = ++started.read;
    const controller = new AbortController();
    const timeout = window.setTimeout(() => controller.abort(), 4000);
    let current: Session | undefined;
    try {
      const response = await fetch('/ui/session', { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
      if (response.ok) current = await response.json();
    } catch { /* A failed check says nothing about who is signed in. */ }
    finally { window.clearTimeout(timeout); }
    if (!mounted.current || started !== signedIn.current) return 'changed';
    const fallback = started.prompted ? 'changed' : 'unknown';
    if (read !== started.read) return started.prompted ? 'changed' : 'overtaken';
    if (typeof current?.authenticated !== 'boolean') { setSessionFailed(true); return fallback; }
    setSessionFailed(false);
    if (!current.authenticated || current.role !== started.role || current.csrf !== started.csrf || current.principal_id !== started.principal_id) {
      // A note can block the reload. Ask only once for the same answer, but keep checking.
      const replacement = current.authenticated ? JSON.stringify([current.principal_id, current.role, current.csrf]) : 'signed out';
      if (started.prompted === replacement) return 'changed';
      started.prompted = replacement;
      // Unmount first so the old editor cannot block navigation or write back a draft after cleanup.
      const replaced = current.authenticated && (!started.principal_id || current.principal_id !== started.principal_id);
      if (replaced || !current.authenticated) clearComments();
      else ticketWrites.reset();
      if (replaced) unmount();
      // Without a personal ID we cannot tell who returns, so remove the words even on expiry.
      if (replaced || !started.principal_id) clearUnsentText();
      window.location.reload();
      return 'changed';
    }
    started.prompted = '';
    if (typeof current.execution_ready === 'boolean') setSession((previous) => {
      // Someone on the invite page stays there when the admin turns invites off, and the page says so on their next action.
      const can_invite = current.can_invite || previous.can_invite && routeFromHash(window.location.hash) === 'users';
      return previous.execution_ready === current.execution_ready && previous.can_invite === can_invite && previous.account_name === current.account_name && JSON.stringify(previous.agents ?? []) === JSON.stringify(current.agents ?? []) && projectsOf(previous) === projectsOf(current)
        ? previous : { ...previous, account_name: current.account_name, execution_ready: current.execution_ready, can_invite, agents: current.agents, repositories: current.repositories, folder_projects: current.folder_projects, limited_projects: current.limited_projects };
    });
    return 'same';
  }, [unmount]);
  useEffect(() => {
    // Back can bring a signed-in page out of the browser's memory. Nobody sees it until the server says that it is still theirs.
    if (!authenticated) return;
    let visit = 0;
    const hide = (event: PageTransitionEvent) => {
      visit++;
      if (event.persisted) document.documentElement.hidden = true;
    };
    const show = async (event: PageTransitionEvent) => {
      if (!event.persisted) return;
      const mine = ++visit;
      let answer;
      let failed = 0;
      // The checks on focus and every five seconds can overtake this one. That says nothing, so ask again.
      // A check left over from an earlier visit stops, or the two would overtake each other for ever.
      do {
        answer = await checkSession();
        if (mine !== visit) return;
      } while (answer === 'overtaken' || answer === 'unknown' && failed++ === 0);
      if (answer !== 'same') { unmount(); window.location.reload(); }
      else document.documentElement.hidden = false;
    };
    window.addEventListener('pagehide', hide);
    window.addEventListener('pageshow', show);
    return () => { window.removeEventListener('pagehide', hide); window.removeEventListener('pageshow', show); };
  }, [authenticated, checkSession, unmount]);
  // Before the effects of the pages, whose first reads belong to the new session.
  useLayoutEffect(forgetActions, [authenticated]);
  useLayoutEffect(() => {
    if (authenticated) restoreWrites(principal_id);
    return () => ticketWrites.reset();
  }, [authenticated, principal_id, csrf, must_change_password]);
  useEffect(() => {
    const requireChange = () => setSession((previous) => previous.authenticated && !previous.must_change_password ? { ...previous, must_change_password: true } : previous);
    window.addEventListener(passwordChangeRequiredEvent, requireChange);
    return () => window.removeEventListener(passwordChangeRequiredEvent, requireChange);
  }, []);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  // overtakeChecks makes the answer of a check that is still on its way count for nothing.
  const overtakeChecks = () => { signedIn.current.read++; };
  return { session, setSession, sessionFailed, checkSession, overtakeChecks, mounted, loginGeneration };
}
