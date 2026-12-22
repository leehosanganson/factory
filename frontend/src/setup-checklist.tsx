import { gitLabSetup, useChangeRequest } from './change-request';
import { useEffect, useState } from 'react';
import { practiceProject } from './first-request';
import { usePhoneAlerts } from './phone-alerts';
import type { GitHubReady } from './project-source';
import { repositoryLabel } from './repository-field';
import { useAnnounceChange } from './announcer';


// ownProjects lists the projects other than the empty practice project. Notebook folders count, as on the first-run card.
const ownProjects = (repositories: string[]) => repositories.filter((name) => name !== practiceProject);

const joinWords = (words: string[]) => words.length < 2 ? words.join('') : `${words.slice(0, -1).join(', ')} and ${words[words.length - 1]}`;

// setupNeeds names the required setup steps that are not done: an AI model, without which requests cannot start, and
// a project of the operator's own. An unknown readiness is not named, so the page does not ask for a step that may be done.
export function setupNeeds(executionReady: boolean | undefined, repositories: string[]): string[] {
  const needs: string[] = [];
  if (executionReady === false) needs.push('an AI model');
  if (!ownProjects(repositories).length) needs.push('your own project');
  return needs;
}

export function SetupSummary({ needs, checking = false }: { needs: string[]; checking?: boolean }) {
  // A step finishing in the background is read once; the first summary on load is not.
  useAnnounceChange(needs.length ? `Still needed: ${joinWords(needs)}.` : 'Setup is done.');
  if (!needs.length) return null;
  const model = needs.includes('an AI model');
  const project = needs.includes('your own project');
  return <div className="setup-summary">
    <a href="#setup" aria-label="See all setup steps" title="See all setup steps">
      <span className={checking ? '' : model ? 'next' : 'done'}>AI model</span>
      <span className={!project ? 'done' : model || checking ? '' : 'next'}>Project</span>
    </a>
    <span className="sr-only" data-message="note">Still needed: {joinWords(needs)}.</span>
    {model && <a className="setup-primary" href="#settings/ai-model">Choose an AI model</a>}
  </div>;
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

// Open unfinished steps for #setup, but keep the Settings directory compact.
export function SetupChecklist({ csrf, team, executionReady, repositories, folders, github, alertsOn, expanded, notebooks }: { expanded: boolean; notebooks?: string[]; csrf: string; team: Team; executionReady?: boolean; repositories: string[]; folders: string[]; github?: GitHubReady; alertsOn: boolean }) {
  const cr = useChangeRequest();
  const phone = usePhoneAlerts(csrf, true);
  const projects = ownProjects(repositories);
  const notebookOnly = projects.length > 0 && projects.every(name => notebooks?.includes(name));
  const steps: Step[] = [
    {
      key: 'ai-model', name: 'AI model', required: true, href: '#ai-model', link: 'Go to AI model settings',
      ...(executionReady === undefined ? { state: 'checking', detail: 'Checking the AI model.' }
        : executionReady ? { state: 'done', detail: 'Ready. Requests can start.' }
          : { state: 'todo', detail: 'Requests cannot start until you choose and test an AI model.' }),
    },
    {
      key: 'projects', name: notebookOnly ? 'Notebooks' : 'Your projects', required: true, href: notebookOnly ? '#notebooks' : '#add-project', link: notebookOnly ? 'Open notebooks' : 'Go to project settings',
      ...(projects.length ? { state: 'done', detail: projectsLine(notebookOnly ? projects : projects.filter(name => !notebooks?.includes(name)), folders) }
        : { state: 'todo', detail: 'Only the empty practice project is set up. Add a project to work on your own code.' }),
    },
    cr.gitlab ? { key: 'gitlab', name: 'GitLab', required: false, state: 'done', detail: gitLabSetup }
      : { key: 'github', name: 'GitHub', required: false, href: '#github', link: 'Go to GitHub settings', ...githubStep(github) },
    ...(team.state === 'hidden' ? [] : [{ key: 'teammates', name: 'Teammates', required: false, href: '#teammates', link: 'Go to teammate settings', ...teamStep(team) }]),
    {
      key: 'alerts', name: 'Phone alerts', required: false, href: '#settings/notifications', link: 'Go to Notification settings',
      ...(phone.linked ? { state: 'done', detail: 'On. Alerts go to your phone when work finishes or needs your answer.' }
        : alertsOn ? { state: 'done', detail: 'On in this browser. You can also send alerts to your phone.' }
          : !phone.checked ? { state: 'checking', detail: 'Checking your alerts.' }
            : { state: 'todo', detail: 'Off. Get an alert when work finishes or needs your answer. Each person sets their own alerts.' }),
    },
  ];
  const requiredDone = steps.every((step) => !step.required || step.state === 'done');
  const done = steps.filter((step) => step.state === 'done').length;
  const [open, setOpen] = useState(expanded && !requiredDone);
  useEffect(() => { setOpen(expanded && !requiredDone); }, [expanded, requiredDone]);
  return <section id="setup-checklist" className="panel narrow setup-checklist" aria-labelledby="setup-checklist-title">
    <details open={open} onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>
        <span id="setup-checklist-title" className="setup-checklist-title">Set up Factory</span>
        <span className="setup-checklist-count">{done} of {steps.length} done{requiredDone && done < steps.length ? '. Required steps done' : ''}</span>
        <span className="setup-checklist-toggle" aria-hidden="true">{open ? 'Hide steps' : 'Show steps'}</span>
      </summary>
      {!requiredDone && <p className="muted setup-checklist-note">Finish the required steps first. The optional steps can wait.</p>}
      <ol className="setup-steps">
        {steps.map((step) => <li key={step.key} className={`setup-step is-${step.state} ${step.required ? 'is-required' : 'is-optional'}`}>
          <span className="setup-step-mark" aria-hidden="true">{step.state === 'done' ? '✓' : ''}</span>
          <div className="setup-step-body">
            <p className="setup-step-head">
              <strong className="setup-step-name">{step.name}</strong>
              <span className="setup-step-need">{step.required ? 'Required' : 'Optional'}</span>
              <span className="setup-step-status">{stateWords[step.state]}</span>
            </p>
            <p className="muted setup-step-detail">{step.detail}</p>
            {step.href && <a className="setup-step-link" href={step.href}>{step.link}</a>}
          </div>
        </li>)}
      </ol>
    </details>
  </section>;
}
