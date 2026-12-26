import { useCallback, useEffect, useRef, useState } from 'react';
import { useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { CardPopover, moveFocus } from './card-popover';
import { Face } from './face';
import { Icon } from './icons';

type Person = { id: string; name: string; admin?: boolean; off?: boolean };
export type ProjectPeople = { project: string; notebook?: boolean; title?: string; limited: boolean; members: string[]; revision: number };
type Reason = 'storage' | 'no_worker' | 'no_sandbox' | 'names_unknown';
export type Access = { projects: ProjectPeople[]; people: Person[]; limiting: { offered: boolean; reason?: Reason } };

const guide = 'https://github.com/leehosanganson/factory/blob/main/docs/features/server-install.md#limiting-who-can-open-a-project';
const reasons: Record<Reason, string> = {
  storage: 'Needs PostgreSQL',
  no_worker: "Factory's helper is offline",
  no_sandbox: 'Needs the sandbox',
  names_unknown: 'Waiting for the projects folder',
};
const shownFaces = 4;

// useProjectAccess reads who may open every project. known changes when the projects do, so the list is read again.
// access is undefined until the first read ends.
export function useProjectAccess(csrf: string, known: string) {
  const [access, setAccess] = useState<Access>();
  const [failed, setFailed] = useState(false);
  const latest = useRef(0);
  const read = useCallback(async () => {
    const order = ++latest.current;
    try {
      const value = await api<Access>('/v1/projects/access', {}, csrf);
      if (order !== latest.current) return;
      setAccess(value);
      setFailed(false);
    } catch {
      if (order === latest.current) setFailed(true);
    }
  }, [csrf]);
  useEffect(() => { void read(); }, [read, known]);
  return { access, failed, read };
}

// ProjectPeopleButton shows who may open a project, as one group mark or a lock and faces, and opens the choice.
export function ProjectPeopleButton({ project, access, csrf, read, changed, menu }: {
  menu?: boolean;
  project: ProjectPeople; access: Access; csrf: string; read: () => Promise<void>; changed: () => void;
}) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const inside = access.people.filter(person => person.admin || project.members.includes(person.id));
  const label = `Who can open ${project.title || project.project}`;
  const named = `${label}: ${project.limited ? inside.map(person => person.name).join(', ') : 'Everyone'}`;
  return <div className="project-people-cell">
    <button ref={button} type="button" className="project-people" aria-label={menu ? `People: ${named}` : named} title={named} aria-haspopup="dialog" aria-expanded={open}
      onClick={event => {
        event.stopPropagation();
        if (!open) void read(); // What limiting needs can change while the page is open.
        setOpen(!open);
      }}>
      {menu ? 'People' : project.limited ? <>
        <Icon name="lock"/>
        <span className="face-stack">
          {inside.slice(0, shownFaces).map(person => <Face key={person.id} name={person.name} captioned/>)}
          {inside.length > shownFaces && <span className="ticket-face">+{inside.length - shownFaces}</span>}
        </span>
      </> : <Icon name="people"/>}
    </button>
    {open && <CardPopover label={label} anchor={() => button.current} returnFocus={() => button.current} onClose={() => setOpen(false)}>
      <PeopleChoice project={project} access={access} csrf={csrf} read={read} close={() => setOpen(false)} changed={changed}/>
    </CardPopover>}
  </div>;
}

// A choice starts from the revision that was on screen when the admin first changed something.
type Choice = Pick<ProjectPeople, 'limited' | 'members' | 'revision'>;

function PeopleChoice({ project, access, csrf, read, close, changed }: {
  project: ProjectPeople; access: Access; csrf: string; read: () => Promise<void>; close: () => void; changed: () => void;
}) {
  const [choice, setChoice] = useState<Choice>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const { offered, reason } = access.limiting;
  const shown = choice ?? project;
  // Without a limit to offer, people can only be taken out, so nobody else is listed.
  const people = access.people.filter(person => person.admin || (offered && !person.off) || project.members.includes(person.id));

  function toggle(person: Person) {
    if (person.admin) return;
    const members = !shown.limited ? [person.id]
      : shown.members.includes(person.id) ? shown.members.filter(id => id !== person.id) : [...shown.members, person.id];
    setChoice({ limited: true, members, revision: shown.revision });
  }
  async function save() {
    if (saving) return;
    if (!choice) return close();
    setSaving(true);
    setError('');
    try {
      await api(`/v1/projects/${encodeURIComponent(project.project)}/access`, {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...choice, members: choice.limited ? choice.members : [] }),
      }, csrf);
      await read();
      changed();
      close();
    } catch (caught) {
      const { status } = caught as ApiError;
      if (status === 409) {
        await read();
        setChoice(undefined);
      }
      setError(status === 409 ? 'This changed meanwhile.' : 'Not saved. Try again.');
      setSaving(false);
    }
  }

  const help = !offered && <a className="project-people-reason" href={guide} target="_blank" rel="noopener noreferrer">{reasons[reason ?? 'no_worker']}</a>;
  const failure = error && <p className="project-people-error">{error}</p>;
  if (!offered && !project.limited) return <>{failure}{help}</>;
  return <>
    <div role="group" aria-label="People" className="assignee-menu people-choice" onKeyDown={event => moveFocus(event, '[role="checkbox"]')}>
      <button type="button" role="checkbox" aria-checked={!shown.limited} className="assignee-option" data-autofocus
        onClick={() => setChoice({ limited: !shown.limited, members: shown.members, revision: shown.revision })}>
        <span className="ticket-face"><Icon name="people"/></span><span className="assignee-option-name">Everyone</span>{!shown.limited && <Icon name="check"/>}
      </button>
      <hr/>
      {people.map(person => {
        const ticked = person.admin || shown.limited && shown.members.includes(person.id);
        return <button key={person.id} type="button" role="checkbox" aria-checked={!!ticked} aria-disabled={person.admin || undefined} className="assignee-option" onClick={() => toggle(person)}>
          <Face name={person.name} captioned/><span className="assignee-option-name">{person.name}</span>{ticked && <Icon name="check"/>}
        </button>;
      })}
    </div>
    {help}
    <div className="project-people-foot">
      {failure}
      <button type="button" className="secondary" onClick={close}>Cancel</button>
      <button type="button" disabled={saving} onClick={() => void save()}>Save</button>
    </div>
  </>;
}
