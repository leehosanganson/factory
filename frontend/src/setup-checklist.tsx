import { gitLabSetup, useChangeRequest } from './change-request';
import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { practiceProject } from './first-request';
import { Icon } from './icons';
import { usePhoneAlerts } from './phone-alerts';
import type { GitHubReady } from './project-source';
import { repositoryLabel } from './repository-field';
import { StartChoice, useNotebookList } from './start-choice';
import { useAnnounceChange } from './announcer';

// ownProjects lists the projects other than the empty practice project. Notebook folders count, as on the first-run card.
const ownProjects = (repositories: string[]) => repositories.filter((name) => name !== practiceProject);

const joinWords = (words: string[]) => words.length < 2 ? words.join('') : `${words.slice(0, -1).join(', ')} and ${words[words.length - 1]}`;

// setupNeeds names the required setup steps that are not done: an AI model, without which requests cannot start, and
// a project or notebook for the work. An unknown readiness is not named, so the page does not ask for a step that may be done.
export function setupNeeds(executionReady: boolean | undefined, repositories: string[]): string[] {
  const needs: string[] = [];
  if (executionReady === false) needs.push('an AI model');
  if (!ownProjects(repositories).length) needs.push('a project or notebook');
  return needs;
}

// GetStarted is the operator's first steps on Requests, in order: an AI model, one practice request when Factory can
// already work, then a project or notebook. Every step has the same row. The list goes away once nothing is needed and no
// practice request is offered; until then its steps stay in place, so a finished step never clears a half-written request.
export function GetStarted({ executionReady, repositories, practice }: { executionReady?: boolean; repositories: string[]; practice?: ReactNode }) {
  const own = ownProjects(repositories).length > 0;
  const notebooks = useNotebookList(!own);
  const needs = setupNeeds(executionReady, [...repositories, ...(notebooks ?? []).map((notebook) => notebook.name)]);
  // A step finishing in the background is read once; the first summary on load is not.
  useAnnounceChange(!own && notebooks === undefined ? '' : needs.length ? `Still needed: ${joinWords(needs)}.` : 'Setup is done.');
  if (!needs.length && !practice) return null;
  const model = needs.includes('an AI model');
  const place = needs.includes('a project or notebook');
  return <section className="setup-summary" aria-labelledby="get-started-title">
    <div className="setup-summary-head">
      <h2 id="get-started-title">Get started</h2>
      <a href="#setup">See all setup steps</a>
    </div>
    {needs.length > 0 && <span className="sr-only" data-message="note">Still needed: {joinWords(needs)}.</span>}
    <ol>
      <li>
        <StepMark done={executionReady === true}/>
        <div className="setup-text">
          <span className={executionReady ? 'done' : model ? 'next' : ''}>AI model</span>
          {model && <p>Agents need one to do the work.</p>}
        </div>
        {model && <a className="setup-primary" href="#settings/ai-model">Choose an AI model</a>}
      </li>
      {practice && <li className="setup-practice"><StepMark/>{practice}</li>}
      <li>
        <StepMark done={!place}/>
        <div className="setup-text">
          <span className={!place ? 'done' : executionReady && !practice ? 'next' : ''}>Project or notebook</span>
          {place && <p>Agents write in notebooks and change code in projects.</p>}
        </div>
        {place && <StartChoice notebooks={notebooks}/>}
      </li>
    </ol>
  </section>;
}

// SetupReminder sits above a request form while no request can start.
export function SetupReminder() {
  return <div className="setup-summary setup-reminder">
    <p data-message="note">Requests cannot start until you choose an AI model.</p>
    <a className="setup-primary" href="#settings/ai-model">Choose an AI model</a>
  </div>;
}

function StepMark({ done = false }: { done?: boolean }) {
  return <span className={done ? 'setup-step-mark is-done' : 'setup-step-mark'} aria-hidden="true">{done && <Icon name="check"/>}</span>;
}

type Team = { state: 'checking' | 'hidden' | 'failed' } | { state: 'known'; teammates: number; invites: number };

// useTeam counts the enabled teammates and the invites not used yet. A server without teammate accounts has no such
// route, so the step is left out, as the Teammate accounts card is. It reads again when the window gets focus.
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
        const body = await response.json() as { teammates?: { enabled?: boolean }[] };
        const invitesResponse = await read('/ui/api/v1/invites');
        const invites = invitesResponse.ok ? ((await invitesResponse.json()) as { invites?: unknown[] }).invites?.length ?? 0 : 0;
        setTeam({ state: 'known', teammates: (body.teammates ?? []).filter((teammate) => teammate.enabled).length, invites });
      } catch {
        if (!controller.signal.aborted) setTeam({ state: 'failed' });
      }
    })();
    return () => controller.abort();
  }, [csrf, attempt]);
  return team;
}

type StepState = 'done' | 'todo' | 'checking' | 'off';
type Step = { key: string; name: string; required: boolean; state: StepState; detail: string; href?: string; link?: string };
const stateWords: Record<StepState, string> = { done: 'Done', todo: 'Not done', checking: 'Checking', off: 'Not available' };

// projectsLine names up to three of the operator's projects, so the step says what is connected.
function projectsLine(projects: string[], folders: string[]) {
  const shown = projects.slice(0, 3).map((name) => repositoryLabel(name, folders));
  const more = projects.length - shown.length;
  return `Connected: ${joinWords(more ? [...shown, `${more} more`] : shown)}.`;
}

// githubStep reads the GitHub state the dashboard already loads for its project notes. undefined is still loading.
function githubStep(state?: GitHubReady): Pick<Step, 'state' | 'detail'> {
  if (state === 'connected') return { state: 'done', detail: 'Connected. Finished work opens a pull request.' };
  if (state === 'not_connected') return { state: 'todo', detail: 'Not connected. Without GitHub, finished work comes back as a zip download. Connect it to get pull requests.' };
  if (state === 'unavailable') return { state: 'off', detail: 'Not turned on in this copy of Factory. Finished work comes back as a zip download.' };
  return { state: 'checking', detail: 'Checking GitHub.' };
}

function teamStep(team: Team): Pick<Step, 'state' | 'detail'> {
  if (team.state !== 'known') return team.state === 'failed' ? { state: 'todo', detail: 'Factory could not check teammates. Reload the page to try again.' } : { state: 'checking', detail: 'Checking teammates.' };
  if (team.teammates) return { state: 'done', detail: `${team.teammates === 1 ? '1 teammate' : `${team.teammates} teammates`} can sign in and send requests.` };
  const waiting = team.invites ? ` ${team.invites === 1 ? '1 invite is' : `${team.invites} invites are`} not used yet.` : '';
  return { state: 'todo', detail: `No teammates yet.${waiting} Invite people so they can send requests too.` };
}

// SetupChecklist shows the operator, at the top of Settings, each setup step with a plain done or not done state and a
// link to its control. While a required step is not done, the list is open. When every required step is done, it folds to
// one line that opens it again. github is the operator's GitHub state, and alertsOn is true when this browser shows Factory's notifications.
export function SetupChecklist({ csrf, team, executionReady, repositories, folders, github, alertsOn }: { csrf: string; team: Team; executionReady?: boolean; repositories: string[]; folders: string[]; github?: GitHubReady; alertsOn: boolean }) {
  const cr = useChangeRequest();
  const phone = usePhoneAlerts(csrf, true);
  const projects = ownProjects(repositories);
  const steps: Step[] = [
    {
      key: 'ai-model', name: 'AI model', required: true, href: '#ai-model', link: executionReady === false ? 'Choose an AI model' : 'AI model settings',
      ...(executionReady === undefined ? { state: 'checking', detail: 'Checking the AI model.' }
        : executionReady ? { state: 'done', detail: 'Ready. Requests can start.' }
          : { state: 'todo', detail: 'Requests cannot start until you choose and test an AI model.' }),
    },
    {
      key: 'projects', name: 'Your projects', required: true, href: '#add-project', link: projects.length ? 'Project settings' : 'Add a project',
      ...(projects.length ? { state: 'done', detail: projectsLine(projects, folders) }
        : { state: 'todo', detail: 'Only the empty practice project is set up. Add a project to work on your own code.' }),
    },
    cr.gitlab ? { key: 'gitlab', name: 'GitLab', required: false, state: 'done', detail: gitLabSetup }
      : { key: 'github', name: 'GitHub', required: false, href: '#github', link: github === 'not_connected' ? 'Connect GitHub' : 'GitHub settings', ...githubStep(github) },
    ...(team.state === 'hidden' ? [] : [{ key: 'teammates', name: 'Teammates', required: false, href: '#teammates', link: team.state === 'known' && !team.teammates ? 'Invite teammates' : 'Teammate settings', ...teamStep(team) }]),
    {
      key: 'alerts', name: 'Phone alerts', required: false, href: '#settings/notifications', link: phone.checked && !phone.linked && !alertsOn ? 'Set up alerts' : 'Notification settings',
      ...(phone.linked ? { state: 'done', detail: 'On. Alerts go to your phone when work finishes or needs your answer.' }
        : alertsOn ? { state: 'done', detail: 'On in this browser. You can also send alerts to your phone.' }
          : !phone.checked ? { state: 'checking', detail: 'Checking your alerts.' }
            : { state: 'todo', detail: 'Off. Get an alert when work finishes or needs your answer. Each person sets their own alerts.' }),
    },
  ];
  const requiredDone = steps.every((step) => !step.required || step.state === 'done');
  const done = steps.filter((step) => step.state === 'done').length;
  const [open, setOpen] = useState(!requiredDone);
  useEffect(() => { setOpen(!requiredDone); }, [requiredDone]);
  return <section id="setup-checklist" className="panel narrow setup-checklist" aria-labelledby="setup-checklist-title">
    <details open={open} onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>
        <span id="setup-checklist-title" className="setup-checklist-title">Set up Factory</span>
        <span className="setup-checklist-count">{done} of {steps.length} done{requiredDone && done < steps.length ? '. Required steps done' : ''}</span>
        <span className="setup-checklist-toggle" aria-hidden="true">{open ? 'Hide steps' : 'Show steps'}</span>
      </summary>
      <ol className="setup-steps">
        {steps.map((step) => <li key={step.key} className={`setup-step is-${step.state} ${step.required ? 'is-required' : 'is-optional'}`}>
          <StepMark done={step.state === 'done'}/>
          <div className="setup-step-body">
            <p className="setup-step-head">
              <strong className="setup-step-name">{step.name}</strong>
              <span className="setup-step-need">{step.required ? 'Required' : 'Optional'}</span>
              <span className="sr-only setup-step-status">{stateWords[step.state]}</span>
            </p>
            <p className="muted setup-step-detail">{step.detail}</p>
          </div>
          {step.href && <a className="setup-step-link" href={step.href}>{step.link}</a>}
        </li>)}
      </ol>
    </details>
  </section>;
}
