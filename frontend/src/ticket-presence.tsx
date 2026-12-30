import { useEffect, useSyncExternalStore } from 'react';
import { idempotency } from './api';
import { Face } from './face';
import './ticket-presence.css';

// Who else has a ticket open. This tab says that it has one open; who is there with it comes on the event stream only.

type Person = { id: string; name: string; typing: boolean };

const nobody: Person[] = [];
// The ticket this tab shows, and how it says that its person types or leaves.
let mine: { id: string; type: (text: string) => void; leave: () => Promise<void> } | undefined;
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

const isPerson = (value: Person | null) => typeof value?.id === 'string' && typeof value.name === 'string';

// readPresence takes the data of one presence event. The stream also names people on tickets this person has open in other tabs.
export function readPresence(data: string) {
  try {
    const { id, people } = JSON.parse(data) as { id?: string; people?: (Person | null)[] };
    if (!id || id !== mine?.id || !Array.isArray(people)) return;
    here.set(id, people.filter((person): person is Person => isPerson(person)));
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
const leaveMs = 1000;

// noteTyping tells the others that this person writes, until they pause or the field is empty.
export const noteTyping = (text: string) => mine?.type(text);

// leavePresence says that this person leaves, while their session still counts. A slow answer does not hold up the sign-out.
export const leavePresence = () => Promise.race([mine?.leave(), new Promise<void>((done) => { window.setTimeout(done, leaveMs); })]);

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
      client = idempotency();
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
    const self = { id, type, leave: () => { close(); return last; } };
    mine = self;
    look();
    document.addEventListener('visibilitychange', look);
    return () => {
      document.removeEventListener('visibilitychange', look);
      if (mine === self) mine = undefined;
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
