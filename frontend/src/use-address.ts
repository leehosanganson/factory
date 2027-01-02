import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { appear } from './motion';
import { leavePage } from './actions';
import { confirmLeave, hasUnsavedWork } from './notebook-page';
import { agentAddress, replaceOldLinks, decodeRequestID, pageOf, routeFromHash, type Route } from './route';
import type { SignedIn } from './use-session';

export type Address = ReturnType<typeof useAddress>;

// useAddress follows the address bar: which page and ticket it names, and where each page was left.
export function useAddress({ session, checkSession }: SignedIn) {
  const { authenticated } = session;
  const [route, setRoute] = useState<Route>(() => routeFromHash(window.location.hash));
  const [hash, setHash] = useState(() => window.location.hash);
  const request = /^#request\/([^/]+)(\/page)?$/.exec(hash);
  const requestID = request ? decodeRequestID(request[1]) : '';
  const fullPage = Boolean(request?.[2]);
  // newRequest is set from a press on New ticket until the Board is there to open it.
  const [newRequest, setNewRequest] = useState(false);
  const lastHash = useRef(window.location.hash);
  const placeOf = useRef(new Map<string, number>());
  const revertingHash = useRef(false);
  // leaving is set while a navigation the person agreed to in the leave confirm goes ahead.
  const leaving = useRef(false);
  useEffect(() => {
    // A navigation that would leave unsaved notebook text or a picture still being added is undone unless the person agrees to leave.
    const changed = () => {
      if (revertingHash.current) {
        revertingHash.current = false;
        return;
      }
      if (leaving.current) leaving.current = false;
      else if (!lastHash.current.startsWith('#request/') && hasUnsavedWork()) {
        const target = window.location.hash;
        revertingHash.current = true;
        window.location.hash = lastHash.current;
        void confirmLeave().then((ok) => {
          if (!ok) {
            setNewRequest(false);
            return;
          }
          leaving.current = true;
          window.location.hash = target;
        });
        return;
      }
      // Board and Inbox come back where they were left. A ticket has its own way back (openThread).
      if (!lastHash.current.startsWith('#request/')) placeOf.current.set(routeFromHash(lastHash.current), window.scrollY);
      replaceOldLinks();
      lastHash.current = window.location.hash;
      const next = routeFromHash(window.location.hash);
      setRoute(next);
      setHash(window.location.hash);
      if (next === 'workbench') void checkSession();
    };
    window.addEventListener('hashchange', changed);
    return () => window.removeEventListener('hashchange', changed);
  }, [checkSession]);
  // A finished action's message does not follow the person to another page.
  useEffect(() => leavePage(pageOf(hash)), [hash]);
  // The AI model settings became each agent's own page, so their addresses, which are still in links and notes, lead there.
  const moved = authenticated && session.role === 'operator' ? agentAddress(hash, session.agents ?? []) : undefined;
  const replaceAddress = useCallback((address: string) => {
    if (!address.startsWith('#')) { window.location.replace(address); return; }
    window.history.replaceState(null, '', address);
    lastHash.current = address;
    setRoute(routeFromHash(address));
    setHash(address);
  }, []);
  useLayoutEffect(() => { if (moved) replaceAddress(moved); }, [moved, replaceAddress]);
  useEffect(() => {
    if (route === 'harness' || route === 'agents' || route === 'users') {
      const id = hash === '#setup' ? 'setup-checklist-title' : route === 'harness' ? 'settings-title' : `${route}-title`;
      const heading = (route === 'agents' && document.getElementById('agent-title')) || document.getElementById(id);
      // Setup is first in Settings. Keep any load error above it in view too.
      window.scrollTo(0, 0);
      heading?.focus({ preventScroll: true });
    } else if (route === 'inbox' || hash === '#workbench') window.scrollTo(0, placeOf.current.get(route) ?? 0);
    else if (route === 'project') window.scrollTo(0, 0);
  }, [route, hash, authenticated]);
  const lastRoute = useRef(route);
  useLayoutEffect(() => {
    if (lastRoute.current === route) return;
    lastRoute.current = route;
    const page = document.querySelector('.page-frame');
    if (page) appear(page);
  }, [route]);
  // markShown is for an address that selectThread put in the history itself, which the browser does not report.
  function markShown(address: string) {
    lastHash.current = address;
    setHash(address);
  }
  return { route, hash, requestID, fullPage, replaceAddress, markShown, newRequest, setNewRequest };
}
