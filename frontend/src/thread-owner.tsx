import { useEffect, useState } from 'react';
import type { FormEvent } from 'react';

// Person is one enabled submitter or operator a request can be assigned to.
export type Person = { id: string; name: string };

// OwnerFields is the owner label a request carries. An unassigned request has no owner fields at all.
export type OwnerFields = { owner?: string; owner_name?: string; owner_mine?: boolean };

// usePeople loads the people a request can be assigned to, once the session is signed in. A failed load leaves the list empty.
export function usePeople(enabled: boolean, csrf: string): Person[] {
  const [people, setPeople] = useState<Person[]>([]);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    fetch('/ui/api/v1/people', { credentials: 'same-origin', cache: 'no-store', signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) return;
        const page = await response.json() as { people?: Person[] };
        setPeople(page.people ?? []);
      })
      .catch(() => undefined);
    return () => controller.abort();
  }, [enabled, csrf]);
  return people;
}

// ownerWords names the owner for a sentence: "you" for the signed-in owner, the name for anyone else, and nothing when unassigned.
export function ownerWords(fields: OwnerFields) {
  if (!fields.owner) return '';
  return fields.owner_mine ? 'you' : fields.owner_name || fields.owner;
}

// ownerLabel is the request page's owner text: the name, marked "(you)" for the signed-in owner, or "No owner yet".
export function ownerLabel(fields: OwnerFields) {
  if (!fields.owner) return 'No owner yet';
  return fields.owner_mine ? `${fields.owner_name || fields.owner} (you)` : fields.owner_name || fields.owner;
}

// ThreadOwnerControl shows a request's owner. Its submitter, the owner or an operator may change it; everyone else sees the label only.
// showLabel false leaves out the "Owner:" line, for a page that already shows it in a summary line.
export function ThreadOwnerControl({ threadID, fields, people, canChange, csrf, changed, showLabel = true }: {
  threadID: string;
  fields: OwnerFields;
  people: Person[];
  canChange: boolean;
  csrf: string;
  changed: (fields: OwnerFields) => void;
  showLabel?: boolean;
}) {
  const current = fields.owner ?? '';
  const [choice, setChoice] = useState(current);
  const [pending, setPending] = useState(false);
  const [notice, setNotice] = useState('');
  const unchanged = choice === current;
  // The reason to turn Save on is hidden while a status such as "Owner saved." shows, until the selection changes.
  const showReason = unchanged && !pending && !notice;
  useEffect(() => { setChoice(current); }, [current]);
  useEffect(() => { setNotice(''); }, [threadID]);
  const label = ownerLabel(fields);
  if (!canChange) {
    // The notice stays visible after a save hands the request to someone else and the picker goes away.
    return <>{showLabel && <p className="thread-owner">Owner: {label}</p>}{notice && <p className="muted" role="status">{notice}</p>}</>;
  }
  // A choice that is no longer among the people, such as a disabled owner, is still offered so the current value shows.
  const options = people.some((person) => person.id === current) || !current ? people : [...people, { id: current, name: fields.owner_name || current }];
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    setPending(true);
    setNotice('');
    try {
      const response = await fetch(`/ui/api/v1/threads/${encodeURIComponent(threadID)}/owner`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        credentials: 'same-origin',
        cache: 'no-store',
        body: JSON.stringify({ owner: choice }),
      });
      if (!response.ok) throw new Error(String(response.status));
      const saved = await response.json() as OwnerFields;
      changed({ owner: saved.owner, owner_name: saved.owner_name, owner_mine: saved.owner_mine });
      setNotice('Owner saved.');
    } catch {
      setNotice('The owner was not saved. Try again.');
    } finally {
      setPending(false);
    }
  }
  return (
    <form className="thread-owner thread-owner-form" onSubmit={save} aria-label="Request owner">
      {showLabel && <p>Owner: {label}</p>}
      <label htmlFor="thread-owner-select">Change owner</label>
      <select id="thread-owner-select" value={choice} disabled={pending} onChange={(event) => { setChoice(event.currentTarget.value); setNotice(''); }}>
        <option value="">No owner</option>
        {options.map((person) => <option key={person.id} value={person.id}>{person.name || person.id}</option>)}
      </select>
      <div className="thread-owner-actions">
        <button type="submit" className="secondary" disabled={pending || unchanged} aria-describedby={showReason ? 'thread-owner-save-reason' : undefined}>{pending ? 'Saving…' : 'Save owner'}</button>
        {showReason && <span className="muted disabled-reason" id="thread-owner-save-reason">Pick a different owner to turn on Save.</span>}
      </div>
      {notice && <p className="muted" role="status">{notice}</p>}
    </form>
  );
}
