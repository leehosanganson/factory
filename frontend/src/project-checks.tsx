import { ListError } from './page';
import { Hint } from './hint';
import { useEffect, useId, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { repositoryLabel } from './repository-field';
import { announce, useAnnounce } from './announcer';

// The project check presets a person can choose. The names are fixed on the server too.
export type ProjectCheckPreset = 'automatic' | 'website' | 'none';

// Limitation sentences that mean "not checked, and the owner can say how to check it".
export const noProjectChecksLimitation = 'Factory found no tests or checks to run in this project.';
export const noWebPagesLimitation = 'Factory found no web pages (.html files) in this project.';
export const chosenNoChecksLimitation = 'You chose to check this project yourself.';

export const presetChoices: { value: ProjectCheckPreset; title: string; detail: string }[] = [
  { value: 'automatic', title: 'Automatic', detail: 'Run the project\'s own tests and checks; if it has none but has web pages, check the pages and links instead.' },
  { value: 'website', title: "Check the website's pages and links", detail: 'Make sure every page opens and every link to a file in the project points to a file that exists.' },
  { value: 'none', title: "I'll check it myself", detail: 'Factory runs no checks for this project. Results say that you chose this.' },
];

// The URL of one project's preset. The project name is always encoded.
export function projectChecksPath(project: string) {
  return `/ui/api/v1/projects/${encodeURIComponent(project)}/checks`;
}

class ProjectChecksFailure extends Error {}

async function projectChecksCall(csrf: string, method: 'GET' | 'PUT', project: string, body?: { preset: ProjectCheckPreset }): Promise<ProjectCheckPreset> {
  const headers: Record<string, string> = {};
  if (body) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(projectChecksPath(project), { method, headers, credentials: 'same-origin', cache: 'no-store', body: body ? JSON.stringify(body) : undefined });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) throw new ProjectChecksFailure(value.error?.message || 'Factory could not save that choice. Try again.');
  return value.preset as ProjectCheckPreset;
}

// ProjectChecksForm shows the three choices as radio buttons and saves the one picked.
// It applies to future requests only. Nothing is run again.
export function ProjectChecksForm({ project, csrf, onCancel, cancelLabel = 'Cancel', savedMessage = 'Saved. Factory will use this for future requests in this project. This result stays as it is.' }: { project: string; csrf: string; onCancel?: () => void; cancelLabel?: string; savedMessage?: string }) {
  const groupID = useId();
  const [loaded, setLoaded] = useState<ProjectCheckPreset | null>(null);
  const [choice, setChoice] = useState<ProjectCheckPreset>('automatic');
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [reading, setReading] = useState(false);
  useEffect(() => {
    let active = true;
    setReading(true);
    projectChecksCall(csrf, 'GET', project)
      .then((preset) => {
        if (!active) return;
        setLoaded(preset);
        setChoice(preset);
        setFailed(false);
      })
      .catch(() => {
        if (active) setFailed(true);
      })
      .finally(() => {
        if (active) setReading(false);
      });
    return () => {
      active = false;
    };
  }, [csrf, project, attempt]);
  function retryLoad() {
    setAttempt((value) => value + 1);
  }
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy(true);
    setFailed(false);
    setMessage('');
    try {
      const saved = await projectChecksCall(csrf, 'PUT', project, { preset: choice });
      setLoaded(saved);
      setMessage(savedMessage);
      announce(savedMessage);
    } catch (cause) {
      const problem = cause instanceof ProjectChecksFailure ? cause.message : 'Factory could not save that choice. Try again.';
      setFailed(true);
      setMessage(problem);
      announce(problem, 'assertive');
    } finally {
      setBusy(false);
    }
  }
  useAnnounce(failed && loaded === null && 'Factory could not read the current choice.', 'assertive');
  return (
    <form className="project-checks-form" onSubmit={(event) => void save(event)}>
      <fieldset className="project-checks-choices" disabled={busy}>
        <legend>How should Factory check this project?</legend>
        {presetChoices.map((option) => (
          <div className="label-hint" key={option.value}>
            <label className="project-checks-choice">
              <input type="radio" aria-describedby={`${groupID}-${option.value}`} name={`${groupID}-preset`} value={option.value} checked={choice === option.value} onChange={() => setChoice(option.value)} />
              <strong>{option.title}</strong>
            </label>
            <Hint id={`${groupID}-${option.value}`} label={`About ${option.title}`}>{option.detail}</Hint>
          </div>
        ))}
      </fieldset>
      {failed && loaded === null && <p className="notice" data-message="note">Factory could not read the current choice. <button type="button" className="secondary" onClick={retryLoad} disabled={reading}>Try again</button></p>}
      <div className="project-checks-actions">
        <button type="submit" className="project-checks-save" disabled={busy || loaded === null}>{busy ? 'Saving…' : 'Save'}</button>
        {onCancel && <button type="button" className="secondary project-checks-cancel" disabled={busy} onClick={onCancel}>{cancelLabel}</button>}
      </div>
      <p className={failed ? 'notice error' : 'project-checks-status'} data-message={failed ? 'error' : 'note'}>{message}</p>
    </form>
  );
}

// ProjectSetupChecks offers the check choice right after a project is added or first set up,
// so its first request can be checked. Automatic is the default, and nothing is saved until Save.
// Done closes the offer; the project then keeps whatever choice it has, Automatic if none.
export function ProjectSetupChecks({ project, csrf, onDone }: { project: string; csrf: string; onDone: () => void }) {
  const headingID = useId();
  const headingRef = useRef<HTMLHeadingElement>(null);
  // Moves focus to the offer when it appears, so keyboard and screen-reader users notice it.
  useEffect(() => { headingRef.current?.focus(); }, []);
  return (
    <section className="project-setup-checks" aria-labelledby={headingID}>
      <h3 id={headingID} ref={headingRef} tabIndex={-1}>Check {project} before its first request</h3>
      <p className="muted">Factory checks each finished request. Automatic runs the project's own tests, or checks the pages and links of a website that has none. You can skip this and change it later under How Factory checks projects.</p>
      <ProjectChecksForm project={project} csrf={csrf} onCancel={onDone} cancelLabel="Done" savedMessage="Saved. Factory will check this project's requests this way." />
    </section>
  );
}

// ProjectChecksPanel is the same form on a finished result that was not checked. The ticket's More menu opens it, for
// the operator only. Focus starts on the current choice.
export function ProjectChecksPanel({ project, csrf, onClose }: { project: string; csrf: string; onClose: () => void }) {
  const panel = useRef<HTMLDivElement>(null);
  useEffect(() => { panel.current?.querySelector<HTMLInputElement>('input[type="radio"]:checked')?.focus(); }, []);
  return <div ref={panel} className="project-checks-panel"><ProjectChecksForm project={project} csrf={csrf} onCancel={onClose} cancelLabel="Close" /></div>;
}

// ProjectChecksChoice is the Change control beside one project in Settings.
export function ProjectChecksChoice({ project, csrf, label, hideWhenOpen = false }: { project: string; csrf: string; label: string; hideWhenOpen?: boolean }) {
  const [open, setOpen] = useState(false);
  const panelID = useId();
  const toggleRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const returnFocus = useRef(false);
  const openedByToggle = useRef(false);
  useEffect(() => {
    if (open && openedByToggle.current) {
      // Opening the form moves focus to its selected radio, or the first one, so keyboard users can start choosing.
      openedByToggle.current = false;
      const target = panelRef.current?.querySelector<HTMLInputElement>('input[type="radio"]:checked') ?? panelRef.current?.querySelector<HTMLInputElement>('input[type="radio"]');
      target?.focus();
    }
    // After Cancel closes the form, the toggle is back in the page, so focus returns to it.
    if (!open && returnFocus.current) {
      returnFocus.current = false;
      toggleRef.current?.focus();
    }
  }, [open]);
  function cancel() {
    returnFocus.current = true;
    setOpen(false);
  }
  return (
    <div className="project-checks-choice-wrap">
      {!(open && hideWhenOpen) && <button ref={toggleRef} type="button" className="secondary project-checks-open" aria-expanded={open} aria-controls={panelID} onClick={() => { openedByToggle.current = !open; setOpen(!open); }} aria-label={label}>{hideWhenOpen ? 'Change' : label}</button>}
      {open && <div ref={panelRef} className="project-checks-panel" id={panelID}><ProjectChecksForm project={project} csrf={csrf} onCancel={hideWhenOpen ? cancel : undefined} /></div>}
    </div>
  );
}

// ProjectChecksSettings lists the projects an operator can see and sets each one's check preset.
export function ProjectChecksSettings({ csrf, projects, folders = [], notebooks }: { csrf: string; projects: string[]; folders?: string[]; notebooks?: string[] }) {
  const [presets, setPresets] = useState<Record<string, ProjectCheckPreset | null>>({});
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let active = true;
    if (!projects.length) return;
    setPresets({});
    for (const project of projects) {
      void projectChecksCall(csrf, 'GET', project).catch(() => null).then(value => {
        if (active) setPresets(current => ({ ...current, [project]: value }));
      });
    }
    return () => { active = false; };
  }, [csrf, projects, attempt]);
  const message = Object.values(presets).includes(null) ? 'Factory could not load project checks. Check your connection.' : '';
  useAnnounce(message, 'assertive');
  return (
    <section className="panel narrow project-checks-settings" aria-labelledby="settings-title">
      {message && <ListError message={message} retry={() => setAttempt(value => value + 1)}/>}
      {projects.length > 0 && <p className="muted">Factory checks each finished request. Automatic runs the project’s own tests, or checks a website’s pages and links if it has none.</p>}
      {projects.every(name => notebooks?.includes(name)) && <p>No projects yet. <a href="#settings/code">Add a project</a></p>}
      <ul className="project-checks-list">
        {projects.map((project) => {
          const preset = presets[project];
          const title = presetChoices.find(option => option.value === preset)?.title ?? preset;
          const name = notebooks?.includes(project) ? `Notebook: ${project}` : repositoryLabel(project, folders);
          return (
            <li key={project}>
              <span className="project-checks-name">{name}</span>
              <span className="muted project-checks-current">{preset === null ? 'Status unavailable' : preset ? 'Currently: ' + title : 'Reading the current choice…'}</span>
              <ProjectChecksChoice project={project} csrf={csrf} label={`Change how Factory checks ${name}`} hideWhenOpen />
            </li>
          );
        })}
      </ul>
    </section>
  );
}
