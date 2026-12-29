import { useCallback, useEffect, useLayoutEffect, useRef, type RefObject } from 'react';
import { noteNews, scheduleNews, ticketNews } from './asset-news';
import { heardCalendar } from './calendar-news';
import { heardCanvas } from './canvas-places';
import { doubtPresence, forgetPresence, readPresence } from './ticket-presence';

// A listener gets the ids that changed, or nothing after a dropped stream came back.
const ticketListeners = new Set<(ids?: string[]) => void>();
export function onTicketNews(listener: (ids?: string[]) => void) {
  ticketListeners.add(listener);
  return () => { ticketListeners.delete(listener); };
}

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
    let busy: number | undefined;
    let retry: number | undefined;
    let dropped = false;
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
        // There is no replay, even between the initial reads and the first connection.
        for (const news of [noteNews, ticketNews, scheduleNews]) news.heard();
        if (dropped) for (const notify of ticketListeners) notify();
        dropped = false;
      });
      source.addEventListener('threads', (event) => {
        let ids: string[] | undefined;
        try { ids = (JSON.parse((event as MessageEvent<string>).data) as { ids?: string[] }).ids; } catch { /* Without ids everything is read again. */ }
        tell(ids);
        ticketNews.heard((event as MessageEvent<string>).data);
        for (const notify of ticketListeners) notify(ids);
        heardCalendar();
      });
      source.addEventListener('calendar', () => { heardCalendar(); scheduleNews.heard(); });
      source.addEventListener('notes', (event) => noteNews.heard((event as MessageEvent<string>).data));
      source.addEventListener('presence', (event) => readPresence((event as MessageEvent<string>).data));
      source.addEventListener('canvas', (event) => heardCanvas((event as MessageEvent<string>).data));
      source.addEventListener('error', () => {
        live.current = false;
        dropped = true;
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
