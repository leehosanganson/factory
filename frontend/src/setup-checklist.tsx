import { gitLabSetup, useChangeRequest } from './change-request';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { practiceProject } from './first-request';
import { Icon } from './icons';
import { usePhoneAlerts } from './phone-alerts';
import { ModelStep } from './model-step';
import { chooseModel } from './route';
import type { GitHubReady } from './project-source';
import { plural } from './request-review';
import { StartChoice, useNotebookList } from './start-choice';
import { useAnnounceChange } from './announcer';

// ownProjects lists the projects other than the empty practice project. Notebook folders count, as on the first-run card.
const ownProjects = (repositories: string[]) => repositories.filter((name) => name !== practiceProject);

const joinWords = (words: string[]) => words.length < 2 ? words.join('') : `${words.slice(0, -1).join(', ')} and ${words[words.length - 1]}`;

// setupNeeds names the required setup steps that are not done: an AI model, without which requests cannot start, and
// a project for the work. An unknown readiness is not named, so the page does not ask for a step that may be done.
export function setupNeeds(executionReady: boolean | undefined, repositories: string[]): string[] {
  const needs: string[] = [];
  if (executionReady === false) needs.push('an AI model');
  if (!ownProjects(repositories).length) needs.push('a project');
  return needs;
}

// GetStarted is the operator's first steps on Requests, in order: an AI model, then a project. Where this server keeps
// projects, newProject opens the form that makes one, and made says that there is one. A server that cannot keep them offers
// one practice request instead, and the places for work it does have. The list goes away once nothing is needed and no practice
// request is offered; until then its steps stay in place, so a finished step never clears a half-written request.
export function GetStarted({ executionReady, repositories, practice, csrf, onModelReady, made, newProject }: { executionReady?: boolean; repositories: string[]; practice?: ReactNode; csrf: string; onModelReady: () => void; made: boolean; newProject?: () => void }) {
  const own = made || ownProjects(repositories).length > 0;
  const notebooks = useNotebookList(!own && !newProject);
  const needs = setupNeeds(executionReady, made ? ['made'] : [...repositories, ...(notebooks ?? []).map((notebook) => notebook.name)]);
  // A step finishing in the background is read once; the first summary on load is not.
  useAnnounceChange(!own && !newProject && notebooks === undefined ? '' : needs.length ? `Still needed: ${joinWords(needs)}.` : 'Setup is done.');
  const model = needs.includes('an AI model');
  const place = needs.includes('a project');
  const projectNext = place && executionReady === true && !practice;
  const modelFocused = useRef(false);
  const projectButton = useRef<HTMLButtonElement>(null);
  // A readiness update can remove the focused model control. Leave anyone who moved on alone.
  useLayoutEffect(() => {
    if (projectNext && modelFocused.current && document.activeElement === document.body) projectButton.current?.focus();
    modelFocused.current = false;
  }, [projectNext]);
  if (!needs.length && !practice) return null;
  return <section className="setup-summary" aria-labelledby="get-started-title">
    <div className="setup-summary-head">
      <h2 id="get-started-title">Get started</h2>
      <a href="#setup">See all setup steps</a>
    </div>
    {needs.length > 0 && <span className="sr-only" data-message="note">Still needed: {joinWords(needs)}.</span>}
    <ol>
      <li aria-current={model ? 'step' : undefined} onFocus={() => { modelFocused.current = true; }} onBlur={() => { modelFocused.current = false; }}>
        <StepMark done={executionReady === true}/>
        <div className="setup-text">
          <span className={executionReady ? 'done' : model ? 'next' : ''}>AI model</span>
        </div>
        {model && <ModelStep csrf={csrf} onReady={onModelReady}/>}
      </li>
      {practice && <li className="setup-practice"><StepMark/>{practice}</li>}
      <li aria-current={projectNext ? 'step' : undefined}>
        <StepMark done={!place}/>
        <div className="setup-text">
          <span className={!place ? 'done' : projectNext ? 'next' : ''}>Project</span>
        </div>
        {place && (newProject ? <button ref={projectButton} type="button" className={projectNext ? 'setup-primary' : 'start-choice-card'} aria-haspopup="dialog" onClick={newProject}>New project</button> : <StartChoice notebooks={notebooks}/>)}
      </li>
    </ol>
  </section>;
}

// SetupReminder sits above a request form while no request can start.
export function SetupReminder() {
  return <div className="setup-summary setup-reminder">
    <p data-message="note">Tickets cannot start until you choose an AI model.</p>
    <a className="setup-primary" href={chooseModel}>Choose an AI model</a>
  </div>;
}

function StepMark({ done = false }: { done?: boolean }) {
  return <span className={done ? 'setup-step-mark is-done' : 'setup-step-mark'} aria-hidden="true">{done && <Icon name="check"/>}</span>;
}

type Team = { state: 'checking' | 'hidden' | 'failed' } | { state: 'known'; teammates: number; names: string[]; invites: number };

// useTeam counts and names the enabled teammates and the invites not used yet. A server without teammate accounts has no such
// route, so the step is left out, as are the account controls. It reads again when the window gets focus.
export function useTeam(csrf: string): Team {
  const [team, setTeam] = useState<Team>({ state: 'checking' });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const again = () => setAttempt((value) => value + 1);
    window.addEventListener('focus', again);
    return () => window.removeEventListener('focus', again);
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    const read = (path: string) => fetch(path, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
    void (async () => {
      try {
        const response = await read('/ui/api/v1/teammates');
        if (response.status === 404) { setTeam({ state: 'hidden' }); return; }
        if (!response.ok) throw new Error('teammates');
        const body = await response.json() as { teammates?: { name?: string; enabled?: boolean }[] };
        const invitesResponse = await read('/ui/api/v1/invites');
        if (!invitesResponse.ok && invitesResponse.status !== 404) throw new Error('invites');
        const invites = invitesResponse.ok ? ((await invitesResponse.json()) as { invites?: unknown[] }).invites?.length ?? 0 : 0;
        const active = (body.teammates ?? []).filter((teammate) => teammate.enabled);
        setTeam({ state: 'known', teammates: active.length, names: active.map((teammate) => teammate.name ?? ''), invites });
      } catch {
        if (!controller.signal.aborted) setTeam({ state: 'failed' });
      }
    })();
    return () => controller.abort();
  }, [csrf, attempt]);
  return team;
}

type StepState = 'done' | 'todo' | 'checking' | 'off' | 'unknown';
type Step = { key: string; name: string; required: boolean; state: StepState; detail: string; href?: string; link?: string };
const stateWords: Record<StepState, string> = { done: 'Done', todo: 'Not done', checking: 'Checking', off: 'Not available', unknown: 'Not known' };
// failedStep is a step whose state could not be read, so it counts as neither done nor not done.
const failedStep: Pick<Step, 'state' | 'detail'> = { state: 'unknown', detail: 'Status unavailable' };

// githubStep reads the GitHub state the dashboard already loads for its project notes. undefined is still loading.
function githubStep(state?: GitHubReady): Pick<Step, 'state' | 'detail'> {
  if (state === 'connected') return { state: 'done', detail: 'Pull requests' };
  if (state === 'not_connected') return { state: 'todo', detail: 'Zip downloads only' };
  if (state === 'unavailable') return { state: 'off', detail: 'Not turned on in this copy of Factory. Finished work comes back as a zip download.' };
  return { state: 'checking', detail: 'Checking GitHub.' };
}

function teamStep(team: Team): Pick<Step, 'state' | 'detail'> {
  if (team.state !== 'known') return team.state === 'failed' ? failedStep : { state: 'checking', detail: 'Checking teammates.' };
  if (team.teammates) return { state: 'done', detail: `${team.teammates === 1 ? '1 teammate' : `${team.teammates} teammates`}` };
  const waiting = team.invites ? ` ${team.invites === 1 ? '1 invite is' : `${team.invites} invites are`} not used yet.` : '';
  return { state: 'todo', detail: `No teammates yet${waiting}` };
}

// Open unfinished steps for #setup, but keep the Settings directory compact.
export function SetupChecklist({ csrf, team, modelFailed, executionReady, repositories, folders, github, alertsOn, expanded, notebooks, loading, githubFailed }: { loading: boolean; githubFailed?: boolean; expanded: boolean; notebooks?: string[]; csrf: string; team: Team; modelFailed: boolean; executionReady?: boolean; repositories: string[]; folders: string[]; github?: GitHubReady; alertsOn: boolean }) {
  const cr = useChangeRequest();
  const phone = usePhoneAlerts(csrf, true);
  const projects = ownProjects(repositories);
  const notebookOnly = projects.length > 0 && projects.every(name => notebooks?.includes(name));
  const steps: Step[] = [
    {
      key: 'ai-model', name: 'AI model', required: true, href: chooseModel, link: 'Choose an AI model',
      ...(modelFailed ? failedStep : executionReady === undefined ? { state: 'checking', detail: 'Checking the AI model.' }
        : executionReady ? { state: 'done', detail: 'Ready' }
          : { state: 'todo', detail: 'Needed to start tickets' }),
    },
    {
      key: 'projects', name: loading ? 'Checking…' : notebookOnly ? 'Notes' : 'Your projects', required: true, href: notebookOnly ? '#everything?kind=notebook' : '#add-project', link: notebookOnly ? 'Open notes' : 'Go to project settings',
      ...(loading ? { state: 'checking', detail: '' } : folders.length && !notebooks ? failedStep
        : projects.length ? { state: 'done', detail: notebookOnly ? plural(projects.length, 'project') : plural(projects.filter(name => !notebooks?.includes(name)).length, 'project') }
        : { state: 'todo', detail: 'Practice only' }),
    },
    cr.gitlab ? { key: 'gitlab', name: 'GitLab', required: false, state: 'done', detail: gitLabSetup }
      : { key: 'github', name: 'GitHub', required: false, href: '#github', link: 'Go to GitHub settings', ...(githubFailed ? failedStep : githubStep(github)) },
    ...(team.state === 'hidden' ? [] : [{ key: 'teammates', name: 'Teammates', required: false, href: '#teammates', link: 'Go to Teammates', ...teamStep(team) }]),
    {
      key: 'alerts', name: 'Phone alerts', required: false, href: '#settings/notifications', link: 'Go to Notification settings',
      ...(phone.failed ? failedStep : phone.linked ? { state: 'done', detail: 'On' }
        : alertsOn ? { state: 'done', detail: 'Browser only' }
          : !phone.checked ? { state: 'checking', detail: 'Checking your alerts.' }
            : { state: 'todo', detail: 'Off' }),
    },
  ];
  const requiredDone = steps.every((step) => !step.required || step.state === 'done');
  const done = steps.filter((step) => step.state === 'done').length;
  const unknown = steps.some((step) => step.state === 'unknown');
  const [open, setOpen] = useState(expanded && !requiredDone);
  useEffect(() => { setOpen(expanded && !requiredDone); }, [expanded, requiredDone]);
  return <section id="setup-checklist" className="panel narrow setup-checklist" aria-labelledby="setup-checklist-title">
    <details open={open} onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>
        <h2 id="setup-checklist-title" tabIndex={-1} className="setup-checklist-title">Set up Factory</h2>
        <span className={unknown ? 'setup-checklist-count is-unknown' : 'setup-checklist-count'}>{unknown ? 'Status unavailable' : `${done} of ${steps.length} done${requiredDone && done < steps.length ? '. Required steps done' : ''}`}</span>
      </summary>
      <ol className="setup-steps">
        {steps.map((step) => <li key={step.key} className={`setup-step is-${step.state} ${step.required ? 'is-required' : 'is-optional'}`}>
          <strong className="setup-step-name">{step.name}</strong>
          <span className="setup-step-need">{step.required ? 'Required' : 'Optional'}</span>
          <span className="sr-only setup-step-status">{stateWords[step.state]}</span>
          <span className="muted setup-step-detail" title={step.detail}>{step.detail}</span>
          {step.href && step.state !== 'checking' && <a className="setup-step-link" aria-label={`${step.state === 'done' || step.state === 'unknown' ? 'View' : 'Set up'}: ${step.link}`} href={step.href}>{step.state === 'done' || step.state === 'unknown' ? 'View' : 'Set up'}</a>}
        </li>)}
      </ol>
    </details>
  </section>;
}
