import { useEffect, useState } from 'react';
import { serviceLabel, type Snapshot } from './harness-settings';
import { Icon } from './icons';
import { presetChoices, projectChecksPath, type ProjectCheckPreset } from './project-checks';
import { readJSON, type ProjectSource } from './project-source';
import { plural, type Session } from './request-review';
import { SetupChecklist, setupNeeds, useTeam } from './setup-checklist';

const sections = {
  'ai-model': ['AI model', 'service'],
  code: ['Code', 'code'],
  teammates: ['Teammates', 'assign'],
  checks: ['Project checks', 'checkCircle'],
  issues: ['Issue intake', 'inbox'],
} as const;
type Section = keyof typeof sections;

export function settingsSection(hash: string): Section | undefined {
  if (hash === '#harness' || hash === '#ai-model') return 'ai-model';
  if (hash === '#github' || hash === '#add-project') return 'code';
  if (/^#settings\/code\/(github-new-token|github-token|github-repository)$/.test(hash)) return 'code';
  if (hash === '#teammates') return 'teammates';
  return (Object.keys(sections) as Section[]).find(key => hash === `#settings/${key}`);
}

export function SettingsSectionHeader({ section }: { section: Section }) {
  return <header>
    <a className="settings-back" href="#settings"><Icon name="back"/>Back to Settings</a>
    <h1 className="sr-only">{sections[section][0]}</h1>
  </header>;
}

function Row({ section, status, label }: { section: Section; status: string; label?: string }) {
  const [name, icon] = sections[section];
  return <li><a href={`#settings/${section}`}>
    <Icon name={icon}/><strong>{label ?? name}</strong><span className="muted">{status}</span><Icon name="next"/>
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

function CodeRow({ source, folders }: { source?: ProjectSource; folders: string[] }) {
  if (!source) return <Row section="code" status="Checking…"/>;
  const count = source.githubAliases.length;
  const links = Object.keys(source.linkURLs).length;
  if (source.github === 'connected') {
    const login = source.login ? ` as ${source.login}` : '';
    return <Row section="code" label="Code (GitHub)" status={`Connected${login} · ${count} ${count === 1 ? 'repository' : 'repositories'}`}/>;
  }
  if (folders.length) return <Row section="code" status={`Projects folder · ${plural(folders.length, 'project')}`}/>;
  if (links) return <Row section="code" status={`Git links · ${plural(links, 'project')}`}/>;
  return <Row section="code" label={source.github === 'not_connected' ? 'Code (GitHub)' : 'Code'} status="Not connected"/>;
}

type Props = { session: Session; source?: ProjectSource; alertsOn: boolean; showSetup: boolean };

export function SettingsOverview({ session, source, alertsOn, showSetup }: Props) {
  const { csrf = '', repositories = [], folder_projects: folders = [], execution_ready: ready } = session;
  const team = useTeam(csrf);
  const model = useStatus<Snapshot>('/ui/api/v1/harness');
  const intake = useStatus<{ sources?: { enabled: boolean }[] }>('/ui/api/v1/intake');
  const enabled = intake?.sources?.filter(item => item.enabled).length ?? 0;
  // Avoid a request per project on the overview. The section lists all individual choices.
  const check = useStatus<{ preset: ProjectCheckPreset }>(repositories.length === 1 ? projectChecksPath(repositories[0]) : undefined);
  const choice = presetChoices.find(option => option.value === check?.preset);
  return <>
    <header className="welcome"><div><h1>Settings</h1><p className="muted">Choose the AI model, connect your code, and invite your team.</p></div></header>
    <ul className="settings-list">
      <Row section="ai-model" status={modelStatus(model)}/>
      <CodeRow source={source} folders={folders}/>
      {team.state !== 'hidden' && <Row section="teammates" status={team.state === 'known' ? `${team.teammates} active · ${plural(team.invites, 'invite')} pending` : team.state === 'checking' ? 'Checking…' : 'Status unavailable'}/>}
      <Row section="checks" status={plural(repositories.length, 'project') + (choice ? ` · ${choice.title}` : '')}/>
      {intake && source && source.github !== 'unavailable' && <Row section="issues" status={source.github !== 'connected' ? 'Connect GitHub first' : enabled ? `On for ${plural(enabled, 'project')}` : 'Off'}/>}
    </ul>
    {(showSetup || setupNeeds(ready, repositories).length > 0) && <SetupChecklist csrf={csrf} team={team} executionReady={ready} repositories={repositories} folders={folders} github={source?.github} alertsOn={alertsOn}/>}
  </>;
}
