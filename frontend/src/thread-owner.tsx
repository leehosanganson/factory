import { useEffect, useState } from 'react';

// Person is one enabled submitter or operator a request can be assigned to.
export type Person = { id: string; name: string };

// OwnerFields is the owner label a request carries. An unassigned request has no owner fields at all.
export type OwnerFields = { owner?: string; owner_name?: string; owner_mine?: boolean };

// People change their names while others have Factory open, so the list is read again this often and when the window is used again.
const peopleRefreshMs = 30000;

// usePeople loads the people a request can be assigned to, once the session is signed in, and keeps their names fresh. A failed load leaves the list as it was. loaded is false until the first list is here, so an empty one is not taken for everyone being gone.
export function usePeople(enabled: boolean, csrf: string, accountName?: string): { people: Person[]; loaded: boolean } {
  const [people, setPeople] = useState<Person[]>([]);
  const [loaded, setLoaded] = useState(false);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const load = () => fetch('/ui/api/v1/people', { credentials: 'same-origin', cache: 'no-store', signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) return;
        const next = (await response.json() as { people?: Person[] }).people ?? [];
        if (controller.signal.aborted) return;
        setPeople((previous) => JSON.stringify(previous) === JSON.stringify(next) ? previous : next);
        setLoaded(true);
      })
      .catch(() => undefined);
    void load();
    const timer = window.setInterval(() => { if (!document.hidden) void load(); }, peopleRefreshMs);
    window.addEventListener('focus', load);
    return () => {
      controller.abort();
      window.clearInterval(timer);
      window.removeEventListener('focus', load);
    };
  }, [enabled, csrf, accountName]);
  return { people, loaded };
}

// ownerLabel is the request page's owner text: the name, marked "(you)" for the signed-in owner, or "No owner yet".
export function ownerLabel(fields: OwnerFields) {
  if (!fields.owner) return 'No owner yet';
  return fields.owner_mine ? `${fields.owner_name || fields.owner} (you)` : fields.owner_name || fields.owner;
}

// writeOwner saves a request's owner ('' for none) and returns the saved owner. A refusal throws with the reason to show.
export async function writeOwner(threadID: string, owner: string, csrf: string): Promise<OwnerFields> {
  let response: Response;
  try {
    response = await fetch(`/ui/api/v1/threads/${encodeURIComponent(threadID)}/owner`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
      credentials: 'same-origin',
      cache: 'no-store',
      body: JSON.stringify({ owner }),
    });
  } catch {
    throw new Error('The assignee was not saved. Check your connection, then try again.');
  }
  if (!response.ok) throw new Error('The assignee was not saved. Try again.');
  const saved = await response.json() as OwnerFields;
  return { owner: saved.owner, owner_name: saved.owner_name, owner_mine: saved.owner_mine };
}
