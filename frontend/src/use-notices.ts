import { useCallback, useEffect, useRef, useState } from 'react';
import { announce } from './announcer';
import { notify } from './actions';
import { setupOutcome } from './setup';
import type { Route } from './route';

export type Notices = ReturnType<typeof useNotices>;

// useNotices holds the messages that stand on the page itself.
export function useNotices(route: Route) {
  const [notice, setNoticeText] = useState('');
  const [setupNotice, setSetupNotice] = useState(() => setupOutcome().signedIn ? setupOutcome().message : '');
  // A message belongs to the page that produced it, so leaving the page clears it.
  const shownRoute = useRef(route);
  useEffect(() => {
    if (shownRoute.current !== route) { shownRoute.current = route; setNoticeText(''); setSetupNotice(''); }
  }, [route]);
  // The inline notice holds a failure to read the page's data, announced each time it is set, even with the same words.
  // The result of the person's own action goes to the action toast instead, as one message.
  const setNotice = useCallback((message: string, tone: 'error' | 'success' = 'error') => {
    if (tone === 'success') { if (message) notify(message); return; }
    setNoticeText(message);
    announce(message, 'assertive');
  }, []);
  function reset() {
    setNotice('');
    setSetupNotice('');
  }
  return { notice, setNotice, setupNotice, reset };
}
