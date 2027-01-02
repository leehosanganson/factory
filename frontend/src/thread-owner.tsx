import { useEffect, useState } from 'react';
import type { Thread } from './thread-card';

export function shownAssignment(thread: Thread) {
  return { agent: thread.assigned_agent ?? '', owner: thread.owner ?? '', step: thread.active_step ?? '', revision: thread.owner_revision ?? 0 };
}

// Person is one enabled submitter or operator a request can be assigned to.
export type Person = { id: string; name: string };

// OwnerFields is the owner label a request carries. An unassigned request has no owner fields at all.
export type OwnerFields = { owner?: string; owner_name?: string; owner_mine?: boolean };

// People change their names while others have Factory open, so the list is read again this often and when the window is used again.
const peopleRefreshMs = 30000;

export type People = ReturnType<typeof usePeople>;

// usePeople loads the people a request can be assigned to, once the session is signed in, and keeps their names fresh. A failed load leaves the list as it was. loaded is false until the first list is here, so an empty one is not taken for everyone being gone.
export function usePeople(enabled: boolean, csrf: string, accountName?: string) {
  const [people, setPeople] = useState<Person[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  const [pending, setPending] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const load = () => fetch('/ui/api/v1/people', { credentials: 'same-origin', cache: 'no-store', signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) throw new Error();
        const next = (await response.json() as { people?: Person[] }).people ?? [];
        if (controller.signal.aborted) return;
        setPeople((previous) => JSON.stringify(previous) === JSON.stringify(next) ? previous : next);
        setLoaded(true);
      })
      .catch(() => { if (!controller.signal.aborted) setFailed(true); })
      .finally(() => { if (!controller.signal.aborted) setPending(false); });
    void load();
    const timer = window.setInterval(() => { if (!document.hidden) void load(); }, peopleRefreshMs);
    window.addEventListener('focus', load);
    return () => {
      controller.abort();
      window.clearInterval(timer);
      window.removeEventListener('focus', load);
    };
  }, [enabled, csrf, accountName, attempt]);
  const retry = () => { setPending(true); setAttempt(n => n + 1); };
  return { people, loaded, peopleError: !loaded && failed ? { retry, pending } : undefined };
}

// ownerLabel is the request page's owner text: the name, marked "(you)" for the signed-in owner, or "No owner yet".
export function ownerLabel(fields: OwnerFields) {
  if (!fields.owner) return 'No owner yet';
  return fields.owner_mine ? `${fields.owner_name || fields.owner} (you)` : fields.owner_name || fields.owner;
}

// SavedOwner is the answer to an owner change: revision names the change and earlier is the choice it replaced.
type SavedOwner = OwnerFields & { revision?: number; earlier?: { owner: string; chosen: boolean } };

async function putOwner(threadID: string, csrf: string, body: object, revision?: number): Promise<SavedOwner> {
  let response: Response;
  try {
    response = await fetch(`/ui/api/v1/threads/${encodeURIComponent(threadID)}/owner`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf, ...(revision ? { 'If-Match': `"${revision}"` } : {}) },
      credentials: 'same-origin',
      cache: 'no-store',
      body: JSON.stringify(body),
    });
  } catch {
    throw new Error('The assignee was not saved. Check your connection, then try again.');
  }
  if (response.status === 409) throw new Error('This ticket has changed.');
  if (!response.ok) throw new Error('The assignee was not saved. Try again.');
  return await response.json() as SavedOwner;
}

const ownerFields = ({ owner, owner_name, owner_mine, revision }: SavedOwner) => ({ owner, owner_name, owner_mine, owner_revision: revision });

// writeOwner saves a request's owner ('' for none). fields is the saved owner to show. undo takes this one change back,
// and with it whether anybody had chosen an owner at all; it fails when the ticket changed since. A refusal throws with
// the reason to show.
export async function writeOwner(thread: Thread, owner: string, csrf: string, refresh?: (id: string) => void) {
  const write = async (body: object, revision?: number) => {
    try { return await putOwner(thread.id, csrf, body, revision); }
    catch (error) { refresh?.(thread.id); throw error; }
  };
  const shown = shownAssignment(thread);
  const saved = await write({ owner, shown });
  const earlier = saved.earlier ?? { owner: shown.owner };
  return {
    fields: ownerFields(saved),
    undo: async () => ownerFields(await write({ ...earlier, shown: { ...shown, owner, revision: saved.revision ?? 0 } }, saved.revision)),
  };
}
