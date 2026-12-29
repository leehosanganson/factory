import { useCallback, useEffect, useLayoutEffect, useRef, type RefObject } from 'react';
import { noteNews, scheduleNews, ticketNews } from './asset-news';
import { heardCalendar } from './calendar-news';
import { heardCanvas } from './canvas-places';
import { doubtPresence, forgetPresence, readPresence } from './ticket-presence';

const busyWaitMs = 250;
const retryMs = 60_000;

// useThreadEvents listens to the server's ticket events and runs changed with the ids that changed, or with nothing
// after a connection, when anything may have been missed. changed answers false while another read is running, and is
// then asked again. The returned live ref is true while the stream is up; a server without the stream leaves it false,
// and the timed refresh carries on as before. refresh asks for the same read without an event.
export function useThreadEvents(enabled: boolean, changed: (ids?: string[]) => boolean): { live: RefObject<boolean>; refresh: () => void } {
  const live = useRef(false);
  const latest = useRef(changed);
  const read = useRef(() => {});
  useLayoutEffect(() => {
    latest.current = changed;
  });
  useEffect(() => {
    if (!enabled) return;
    let source: EventSource | undefined;
    let connected = false;
    let busy: number | undefined;
    let retry: number | undefined;
    const tell = (ids?: string[]) => {
      window.clearTimeout(busy);
      if (!latest.current(ids)) busy = window.setTimeout(() => tell(), busyWaitMs);
    };
    read.current = () => tell();
    const connect = () => {
      source = new EventSource('/ui/api/v1/threads/events');
      source.addEventListener('ready', () => {
        live.current = true;
        doubtPresence();
        heardCanvas();
        heardCalendar();
        tell();
        // The pages read everything when they open, so only a connection that came back can have missed something.
        if (connected) for (const news of [noteNews, ticketNews, scheduleNews]) news.heard();
        connected = true;
      });
      source.addEventListener('threads', (event) => {
        let ids: string[] | undefined;
        try { ids = (JSON.parse((event as MessageEvent<string>).data) as { ids?: string[] }).ids; } catch { /* Without ids everything is read again. */ }
        tell(ids);
        ticketNews.heard((event as MessageEvent<string>).data);
        heardCalendar();
      });
      source.addEventListener('calendar', () => { heardCalendar(); scheduleNews.heard(); });
      source.addEventListener('notes', (event) => noteNews.heard((event as MessageEvent<string>).data));
      source.addEventListener('presence', (event) => readPresence((event as MessageEvent<string>).data));
      source.addEventListener('canvas', (event) => heardCanvas((event as MessageEvent<string>).data));
      source.addEventListener('error', () => {
        live.current = false;
        doubtPresence();
        // The browser reconnects a dropped stream itself; a refused one stays closed, so it is tried again later.
        if (source?.readyState === EventSource.CLOSED) retry = window.setTimeout(connect, retryMs);
      });
    };
    connect();
    return () => {
      live.current = false;
      read.current = () => {};
      source?.close();
      forgetPresence();
      window.clearTimeout(busy);
      window.clearTimeout(retry);
    };
  }, [enabled]);
  const refresh = useCallback(() => read.current(), []);
  return { live, refresh };
}
