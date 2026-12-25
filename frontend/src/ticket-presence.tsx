import { useEffect, useSyncExternalStore } from 'react';
import { Face } from './face';
import './ticket-presence.css';

// Who else has a ticket open. This tab says that it has one open; who is there with it comes on the event stream only.

type Person = { id: string; name: string; typing: boolean };

const nobody: Person[] = [];
const here = new Map<string, Person[]>();
const listeners = new Set<() => void>();
const changed = () => listeners.forEach((listener) => listener());
function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}
const useOthers = (id: string) => useSyncExternalStore(subscribe, () => here.get(id) ?? nobody);

export function forgetPresence(id?: string) {
  if (id === undefined) here.clear();
  else here.delete(id);
  changed();
}

// readPresence takes the data of one presence event.
export function readPresence(data: string) {
  try {
    const { id, people } = JSON.parse(data) as { id?: string; people?: Person[] };
    if (!id || !Array.isArray(people)) return;
    here.set(id, people);
    changed();
  } catch { /* The next event carries the whole list again. */ }
}

// A stream that ends is soon back and then says again who is there, so the faces stay for this long meanwhile.
const uncertainMs = 10_000;

// doubtPresence forgets everyone the stream does not name again soon.
export function doubtPresence() {
  const before = [...here];
  if (!before.length) return;
  window.setTimeout(() => {
    for (const [id, people] of before) if (here.get(id) === people) here.delete(id);
    changed();
  }, uncertainMs);
}

const repeatMs = 5000;
const typingMs = 3000;
let typed: ((text: string) => void) | undefined;

// noteTyping tells the others that this person writes, until they pause or the field is empty.
export const noteTyping = (text: string) => typed?.(text);

// useTicketPresence says that this tab shows the ticket, while it can be seen.
export function useTicketPresence(id: string, csrf: string) {
  useEffect(() => {
    let client = '';
    let timer: number | undefined;
    let typingUntil = 0;
    // One word at a time, so they arrive in the order they were said.
    let last = Promise.resolve();
    const say = (state: 'open' | 'typing' | 'closed') => {
      const body = JSON.stringify({ client_id: client, state });
      last = last.then(async () => {
        try {
          await fetch(`/ui/api/v1/threads/${encodeURIComponent(id)}/presence`, {
            method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
            body, keepalive: state === 'closed', signal: AbortSignal.timeout(repeatMs),
          });
        } catch { /* Said again soon; a tab that falls silent is forgotten. */ }
      });
    };
    const repeat = () => {
      window.clearTimeout(timer);
      const left = typingUntil - Date.now();
      say(left > 0 ? 'typing' : 'open');
      if (left <= 0) typingUntil = 0;
      timer = window.setTimeout(repeat, left > 0 ? left : repeatMs);
    };
    const open = () => {
      if (client) return;
      client = crypto.randomUUID();
      forgetPresence(id);
      repeat();
    };
    const close = () => {
      if (!client) return;
      window.clearTimeout(timer);
      typingUntil = 0;
      say('closed');
      client = '';
    };
    const look = () => document.visibilityState === 'hidden' ? close() : open();
    const type = (text: string) => {
      const before = typingUntil;
      typingUntil = text.trim() ? Date.now() + typingMs : 0;
      if (client && !before !== !typingUntil) repeat();
    };
    look();
    typed = type;
    document.addEventListener('visibilitychange', look);
    return () => {
      document.removeEventListener('visibilitychange', look);
      if (typed === type) typed = undefined;
      close();
      forgetPresence(id);
    };
  }, [id, csrf]);
}

const facesShown = 3;

// TicketPeople is a face for each other person who has the ticket open.
export function TicketPeople({ id }: { id: string }) {
  const people = useOthers(id);
  if (!people.length) return null;
  const shown = people.length > facesShown ? facesShown - 1 : people.length;
  const names = `Also here: ${people.map((person) => person.name).join(', ')}`;
  return <span className="ticket-people" role="img" aria-label={names} title={names}>
    {people.slice(0, shown).map((person) => <Face key={person.id} name={person.name} captioned/>)}
    {shown < people.length && <span className="ticket-face" aria-hidden="true">+{people.length - shown}</span>}
  </span>;
}

// TicketTyping names who is writing a comment.
export function TicketTyping({ id }: { id: string }) {
  const names = useOthers(id).filter((person) => person.typing).map((person) => person.name);
  if (!names.length) return null;
  const who = names.length > 2 ? `${names.length} people` : names.join(' and ');
  return <p className="ticket-typing"><span>{who}</span> {names.length > 1 ? 'are' : 'is'} typing</p>;
}
