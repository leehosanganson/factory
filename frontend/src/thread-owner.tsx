import { useEffect, useState } from 'react';
import { Icon } from './icons';
import type { FormEvent } from 'react';
import { runAction } from './actions';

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

// ownerLabel is the request page's owner text: the name, marked "(you)" for the signed-in owner, or "No owner yet".
export function ownerLabel(fields: OwnerFields) {
  if (!fields.owner) return 'No owner yet';
  return fields.owner_mine ? `${fields.owner_name || fields.owner} (you)` : fields.owner_name || fields.owner;
}

// writeOwner saves a request's owner ('' for none) and shows the saved owner. A refusal throws with the reason to show.
async function writeOwner(threadID: string, owner: string, csrf: string, changed: (fields: OwnerFields) => void) {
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
    throw new Error('The owner was not saved. Check your connection, then try again.');
  }
  if (!response.ok) throw new Error('The owner was not saved. Try again.');
  const saved = await response.json() as OwnerFields;
  changed({ owner: saved.owner, owner_name: saved.owner_name, owner_mine: saved.owner_mine });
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
  // saved hides the reason to turn Save on just after a save, until the selection changes.
  const [saved, setSaved] = useState(false);
  const unchanged = choice === current;
  const showReason = unchanged && !pending && !saved;
  useEffect(() => { setChoice(current); }, [current]);
  useEffect(() => { setSaved(false); }, [threadID]);
  const label = ownerLabel(fields);
  if (!canChange) return showLabel ? <p className="thread-owner">Owner: {label}</p> : null;
  // A choice that is no longer among the people, such as a disabled owner, is still offered so the current value shows.
  const options = people.some((person) => person.id === current) || !current ? people : [...people, { id: current, name: fields.owner_name || current }];
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    setPending(true);
    setSaved(false);
    const previous = current;
    const outcome = await runAction({
      label: 'Owner saved.',
      run: () => writeOwner(threadID, choice, csrf, changed),
      // Undo writes the previous owner back, even after the sheet has closed.
      undo: () => writeOwner(threadID, previous, csrf, changed),
      target: `thread:${threadID}`,
    });
    setPending(false);
    if (outcome.ok) setSaved(true);
  }
  return (
    <form className="thread-owner thread-owner-form" onSubmit={save} aria-label="Request owner">
      {showLabel && <p>Owner: {label}</p>}
      <label htmlFor="thread-owner-select">Change owner</label>
      <select id="thread-owner-select" value={choice} disabled={pending} onChange={(event) => { setChoice(event.currentTarget.value); setSaved(false); }}>
        <option value="">No owner</option>
        {options.map((person) => <option key={person.id} value={person.id}>{person.name || person.id}</option>)}
      </select>
      <div className="thread-owner-actions">
        <button type="submit" className="secondary" disabled={pending || unchanged} aria-describedby={showReason ? 'thread-owner-save-reason' : undefined}><Icon name="save" />{pending ? 'Saving…' : 'Save owner'}</button>
        {showReason && <span className="muted disabled-reason" id="thread-owner-save-reason">Pick a different owner to turn on Save.</span>}
      </div>
    </form>
  );
}
