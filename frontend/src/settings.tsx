import { useEffect, useState } from 'react';
import { serviceLabel, type Snapshot } from './harness-settings';
import { practiceProject } from './first-request';
import { Icon } from './icons';
import { presetChoices, projectChecksPath, type ProjectCheckPreset } from './project-checks';
import { readJSON, type ProjectSource } from './project-source';
import { plural, type Session } from './request-review';
import { SetupChecklist, setupNeeds, useTeam } from './setup-checklist';

const sections = {
  'ai-model': 'AI model',
  code: 'Code',
  teammates: 'Teammates',
  checks: 'Project checks',
  issues: 'Issue intake',
  notifications: 'Notifications',
} as const;
type Section = keyof typeof sections;

export function settingsSection(hash: string): Section | undefined {
  if (hash === '#harness' || hash === '#ai-model') return 'ai-model';
  if (hash === '#github' || hash === '#add-project') return 'code';
  if (/^#settings\/code\/(github-new-token|github-token|github-repository)$/.test(hash)) return 'code';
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
    void readJSON<T>(path, controller.signal).catch(() => null).then(value => {
      if (!controller.signal.aborted) setResult(value ?? null);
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

type Props = { session: Session; source?: ProjectSource; alertsOn: boolean; showSetup: boolean };

export function SettingsOverview({ session, source, alertsOn, showSetup }: Props) {
  const { csrf = '', repositories = [], folder_projects: folders = [], execution_ready: ready } = session;
  const team = useTeam(csrf);
  const model = useStatus<Snapshot>('/ui/api/v1/harness');
  const intake = useStatus<{ sources?: { enabled: boolean }[] }>('/ui/api/v1/intake');
  const enabled = intake?.sources?.filter(item => item.enabled).length ?? 0;
  const projects = repositories.filter(name => !source?.notebooks?.includes(name));
  const known = !folders.length || source?.notebooks !== undefined;
  const own = projects.filter(name => name !== practiceProject);
  // Avoid a request per project on the overview.
  const check = useStatus<{ preset: ProjectCheckPreset }>(known && projects.length === 1 ? projectChecksPath(projects[0]) : undefined);
  const choice = presetChoices.find(option => option.value === check?.preset);
  const unknown = source ? 'Review projects' : 'Checking…';
  const github = source?.github;
  const count = source?.githubAliases.length ?? 0;
  const login = source?.login ? ` as ${source.login}` : '';
  return <>
    <section className="settings-group" aria-labelledby="team-settings">
      <h2 id="team-settings">Workspace</h2>
      <ul className="settings-list">
        <Row section="ai-model" tone={model === undefined ? 'idle' : model?.execution_ready ? 'ok' : 'todo'} status={modelStatus(model)}/>
        {team.state !== 'hidden' && <Row section="teammates" status={team.state === 'known' ? team.teammates || team.invites ? `${team.teammates} active · ${plural(team.invites, 'invite')} pending` : 'Invite a teammate' : team.state === 'checking' ? 'Checking…' : 'Status unavailable'}/>}
        <Row section="notifications" tone={alertsOn ? 'ok' : 'idle'} status={alertsOn ? 'On in this browser' : 'Off in this browser'}/>
      </ul>
    </section>
    <section className="settings-group" aria-labelledby="code-settings">
      <h2 id="code-settings">Projects</h2>
      <ul className="settings-list">
        <Row section="code" status={!known ? unknown : own.length ? plural(own.length, 'project') : 'Add a project'} tone={known && !own.length ? 'action' : 'idle'}/>
        {source && github !== 'unavailable' && <Row section="code" href="#github" label="GitHub" tone={github === 'connected' ? 'ok' : 'action'} status={github === 'connected' ? `Connected${login} · ${count} ${count === 1 ? 'repository' : 'repositories'}` : 'Connect GitHub'}/>}
        <Row section="checks" status={!known ? unknown : projects.length ? plural(projects.length, 'project') + (choice ? ` · ${choice.title}` : '') : 'No projects yet'}/>
        {intake && source && github !== 'unavailable' && <Row section="issues" tone={enabled ? 'ok' : 'idle'} status={github !== 'connected' ? 'Needs GitHub' : enabled ? `On for ${plural(enabled, 'project')}` : 'Off'}/>}
      </ul>
    </section>
    {(showSetup || setupNeeds(ready, repositories).length > 0) && <SetupChecklist expanded={showSetup} notebooks={source?.notebooks} csrf={csrf} team={team} executionReady={ready} repositories={repositories} folders={folders} github={github} alertsOn={alertsOn}/>}
  </>;
}
