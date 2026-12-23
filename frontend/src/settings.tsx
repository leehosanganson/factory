import { useEffect, useState } from 'react';
import { serviceLabel, type Snapshot } from './harness-settings';
import { practiceProject } from './first-request';
import { Breakable, ListError } from './page';
import { useAnnounce } from './announcer';
import { Icon } from './icons';
import { presetChoices, projectChecksPath, type ProjectCheckPreset } from './project-checks';
import type { ProjectSource } from './project-source';
import { plural, type Session } from './request-review';
import { SetupChecklist, setupNeeds, useTeam } from './setup-checklist';

const sections = {
  'ai-model': 'AI model',
  code: 'Code',
  'code/link': 'Public link',
  'code/folder': 'Projects folder',
  'code/github': 'GitHub',
  teammates: 'Teammates',
  checks: 'Project checks',
  issues: 'Issue intake',
  notifications: 'Notifications',
} as const;
type Section = keyof typeof sections;

export function settingsSection(hash: string): Section | undefined {
  if (hash === '#harness' || hash === '#ai-model') return 'ai-model';
  if (hash === '#add-project') return 'code';
  if (hash === '#github' || /^#settings\/code\/(github-new-token|github-token|github-repository)$/.test(hash)) return 'code/github';
  if (hash === '#teammates') return 'teammates';
  // Notifications was its own page before it became a Settings section, so its old addresses still open it.
  if (hash === '#notifications' || hash === '#alerts') return 'notifications';
  return (Object.keys(sections) as Section[]).find(key => hash === `#settings/${key}`);
}

// notificationSettings is the address of the Notifications section. Each person sets their own notifications there.
export const notificationSettings = '#settings/notifications';

export const settingsTitle = (section: Section) => sections[section];

function Row({ section, status, label, href = `#settings/${section}`, tone = 'idle' }: { section: Section; href?: string; status: string; label?: string; tone?: 'ok' | 'todo' | 'idle' | 'action' }) {
  return <li><a href={href}>
    <strong>{label ?? sections[section]}</strong><span className="setting-state" data-tone={tone}>{status}</span><Icon name="next"/>
  </a></li>;
}

function useStatus<T>(path: string | undefined) {
  const [result, setResult] = useState<T | null>();
  useEffect(() => {
    setResult(undefined);
    if (!path) return;
    const controller = new AbortController();
    void fetch(path, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal }).then(async response => {
      if (response.ok) return await response.json() as T;
      if (path.endsWith('/intake') && (response.status === 404 || (response.status === 503 && (await response.json()).error?.code === 'durable_store_required'))) return undefined;
      return null;
    }).catch(() => null).then(value => {
      if (!controller.signal.aborted) setResult(value);
    });
    return () => controller.abort();
  }, [path]);
  return result;
}

function modelStatus(snapshot: Snapshot | undefined | null) {
  if (snapshot === undefined) return 'Checking…';
  if (!snapshot) return 'Status unavailable';
  const settings = snapshot.agents?.find(agent => agent.ready)?.settings ?? snapshot.settings;
  if (snapshot.execution_ready) return settings?.model ? `Ready · ${serviceLabel(settings.provider)} / ${settings.model}` : 'Ready';
  if (!snapshot.worker_online) return 'Helper offline';
  if (!settings?.model) return 'Choose an AI model';
  if (settings.confirmed) return 'Confirmed · Helper not ready';
  if (settings.status === 'failed') return 'Model test failed';
  if (settings.status === 'pending') return 'Testing model…';
  return settings.status === 'passed' ? 'Confirm the model' : 'Test the model';
}

export function CodeOverview({ session, source, retry }: { session: Session; source?: ProjectSource; retry: () => void }) {
  const projects = session.repositories?.filter(name => !source?.notebooks?.includes(name)) ?? [];
  const failure = source?.githubFailed ? 'Factory could not load your GitHub settings. Check your connection.' : '';
  useAnnounce(failure, 'assertive');
  return <div id="add-project">
    {failure && <ListError message={failure} retry={retry}/>}
    {source && projects.length > 0 && <section className="settings-group">
      <h2>Projects</h2>
      <ul className="project-directory">
        {projects.map(name => {
          const folder = session.folder_projects?.includes(name);
          const github = source.githubAliases.includes(name);
          const origin = name === practiceProject ? 'Practice' : folder ? 'Projects folder' : github ? 'GitHub' : source.linkURLs[name] ? 'Public link' : 'Server';
          const unknown = origin === 'Server' && (!source.linksKnown || source.githubFailed);
          return <li key={name}><strong title={name}><Breakable name={name}/></strong><span className="muted">{unknown ? 'Status unavailable' : origin}</span>
            {github && source.github !== 'connected' && <span>Disconnected</span>}</li>;
        })}
      </ul>
    </section>}
    <section className="settings-group">
      <h2>Add a project</h2>
      {source && !projects.length && <p>A project gives agents a copy of your code to work on.</p>}
      <ul className="settings-list">
        <Row section="code/github" status={failure ? 'Status unavailable' : source?.github === 'unavailable' ? 'Not available on this server' : 'Connect your account. Review changes on GitHub.'}/>
        <Row section="code/folder" label="Folder on your server" status="Use code already on your server. Approve changes before they’re saved."/>
        <Row section="code/link" status="Copy code from a web address. Download the result as a zip."/>
      </ul>
    </section>
  </div>;
}

type Props = { retry: () => void; session: Session; source?: ProjectSource; alertsOn: boolean; browserStatus: string; showSetup: boolean };

export function SettingsOverview({ retry, session, source, alertsOn, browserStatus, showSetup }: Props) {
  const { csrf = '', repositories = [], folder_projects: folders = [], execution_ready: ready } = session;
  const team = useTeam(csrf);
  const model = useStatus<Snapshot>('/ui/api/v1/harness');
  const intake = useStatus<{ sources?: { enabled: boolean }[] }>('/ui/api/v1/intake');
  const intakeFailed = intake === null && source && source.github !== 'unavailable';
  const enabled = intake?.sources?.filter(item => item.enabled).length ?? 0;
  const projects = repositories.filter(name => !source?.notebooks?.includes(name));
  const known = source && (!folders.length || source.notebooks !== undefined);
  const own = projects.filter(name => name !== practiceProject);
  const notebookOnly = !own.length && !!source?.notebooks?.length;
  // Avoid a request per project on the overview.
  const check = useStatus<{ preset: ProjectCheckPreset }>(known && projects.length === 1 ? projectChecksPath(projects[0]) : undefined);
  const failed = source?.githubFailed || (source && !known) || model === null || team.state === 'failed' || intakeFailed || check === null;
  const message = failed ? 'Factory could not load some settings. Check your connection.' : '';
  useAnnounce(message, 'assertive');
  const choice = presetChoices.find(option => option.value === check?.preset);
  const unknown = source ? 'Status unavailable' : 'Checking…';
  const github = source?.github;
  const count = source?.githubAliases.length ?? 0;
  const login = source?.login ? ` as ${source.login}` : '';
  return <>
    {failed && <ListError message={message} retry={retry}/>}
    <section className="settings-group" aria-labelledby="team-settings">
      <h2 id="team-settings">Workspace</h2>
      <ul className="settings-list">
        <Row section="ai-model" tone={!model ? 'idle' : model.execution_ready ? 'ok' : 'todo'} status={modelStatus(model)}/>
        {team.state !== 'hidden' && <Row section="teammates" status={team.state === 'known' ? team.teammates || team.invites ? `${team.teammates} active · ${plural(team.invites, 'invite')} pending` : 'Invite a teammate' : team.state === 'checking' ? 'Checking…' : 'Status unavailable'}/>}
        <Row section="notifications" tone={alertsOn ? 'ok' : 'idle'} status={browserStatus}/>
      </ul>
    </section>
    <section className="settings-group" aria-labelledby="code-settings">
      <h2 id="code-settings">Projects</h2>
      <ul className="settings-list">
        <Row section="code" status={!known ? unknown : own.length ? plural(own.length, 'project') : notebookOnly ? 'Notebooks only' : 'Add a project'} tone={known && !own.length && !notebookOnly ? 'action' : 'idle'}/>
        {source?.githubFailed ? <Row section="code/github" href="#github" status="Status unavailable"/> : source && github !== 'unavailable' && <Row section="code" href="#github" label="GitHub" tone={github === 'connected' ? 'ok' : 'action'} status={github === 'connected' ? `Connected${login} · ${count} ${count === 1 ? 'repository' : 'repositories'}` : 'Connect GitHub'}/>}
        <Row section="checks" status={!known ? unknown : projects.length ? plural(projects.length, 'project') + (choice ? ` · ${choice.title}` : '') : notebookOnly ? 'Notebooks only' : 'No projects yet'}/>
        {source?.githubFailed || intakeFailed ? <Row section="issues" status="Status unavailable"/> : intake && source && github !== 'unavailable' && <Row section="issues" tone={enabled ? 'ok' : 'idle'} status={github !== 'connected' ? 'Needs GitHub' : enabled ? `On for ${plural(enabled, 'project')}` : 'Off'}/>}
      </ul>
    </section>
    {(showSetup || setupNeeds(model?.execution_ready ?? ready, repositories).length > 0) && <SetupChecklist expanded={showSetup} loading={!source} githubFailed={source?.githubFailed} notebooks={source?.notebooks} csrf={csrf} team={team} modelFailed={model === null} executionReady={model?.execution_ready ?? ready} repositories={repositories} folders={folders} github={github} alertsOn={alertsOn}/>}
  </>;
}
