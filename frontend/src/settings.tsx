import { useEffect, useState, type ReactNode } from 'react';
import { useCompute } from './compute';
import { Face } from './face';
import type { Snapshot } from './harness-settings';
import { practiceProject } from './first-request';
import { Breakable, ListError } from './page';
import { useAnnounce } from './announcer';
import { Icon } from './icons';
import { presetChoices, projectChecksPath, type ProjectCheckPreset } from './project-checks';
import { folderStateWords, type FolderView } from './folder-settings';
import { ProjectPeopleButton, useProjectAccess, type ProjectPeople } from './project-people';
import type { ProjectSource } from './project-source';
import { plural, type Session } from './request-review';
import { SetupChecklist, setupNeeds, useTeam } from './setup-checklist';
import { unknownPerson } from './version-makers';

const sections = {
  'ai-model': 'Users',
  code: 'Code',
  'code/link': 'Public link',
  'code/folder': 'Projects folder',
  'code/github': 'GitHub',
  users: 'Users',
  compute: 'Compute',
  checks: 'Project checks',
  issues: 'Issue intake',
  notifications: 'Notifications',
  activity: 'Activity',
} as const;
type Section = keyof typeof sections;

export function settingsSection(hash: string): Section | undefined {
  if (hash === '#harness' || hash === '#ai-model') return 'ai-model';
  if (hash === '#add-project') return 'code';
  if (hash === '#github' || /^#settings\/code\/(github-new-token|github-token|github-repository)$/.test(hash)) return 'code/github';
  // Notifications was its own page before it became a Settings section, so its old addresses still open it.
  if (hash === '#notifications' || hash === '#alerts') return 'notifications';
  return (Object.keys(sections) as Section[]).find(key => hash === `#settings/${key}`);
}

// notificationSettings is the address of the Notifications section. Each person sets their own notifications there.
export const notificationSettings = '#settings/notifications';

export const settingsTitle = (section: Section) => sections[section];

const identities = {
  compute: 'monitor', 'ai-model': 'agent', users: 'people', notifications: 'notifications',
  code: 'code', 'code/github': 'pullRequest', 'code/folder': 'folder', 'code/link': 'link',
  checks: 'checklist', issues: 'tag', activity: 'history',
} as const;

// A row that is on ends in a mark; one that waits for the person, or failed, ends in tinted words.
type Tone = 'ok' | 'todo' | 'failed' | 'idle' | 'action';

function Row({ section, status, label, href = `#settings/${section}`, tone = 'idle' }: { section: Section; href?: string; status?: ReactNode; label?: string; tone?: Tone }) {
  return <li><span className="setting-identity"><Icon name={identities[section]}/></span><a href={href}>
    <strong>{label ?? sections[section]}</strong><span className="setting-state" data-tone={tone}>{status}{tone === 'ok' && <span className="setting-mark" role="img" aria-label="On"><Icon name="checkCircle"/></span>}</span><Icon name="next"/>
  </a></li>;
}

// TeamFaces shows who is on the team, then the invites nobody has used yet as one dashed face.
function TeamFaces({ names, invites }: { names: string[]; invites: number }) {
  const shown = names.slice(0, 4);
  return <span className="team-faces" role="img" aria-label={[`${names.length} active`, invites && `${plural(invites, 'invite')} pending`].filter(Boolean).join(', ')}>
    {shown.map((name, index) => <Face key={index} name={name || unknownPerson} captioned/>)}
    {names.length > shown.length && <span className="ticket-face">+{names.length - shown.length}</span>}
    {invites > 0 && <span className="ticket-face is-invited">+{invites}</span>}
  </span>;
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

function agentStatus(snapshot: Snapshot | undefined | null): { status: string; tone?: Tone } {
  if (snapshot === undefined) return { status: 'Checking…' };
  if (!snapshot) return { status: 'Status unavailable' };
  const settings = snapshot.agents?.find(agent => agent.ready)?.settings ?? snapshot.settings;
  if (snapshot.execution_ready) return { status: '', tone: 'ok' };
  if (snapshot.worker_online && settings?.status === 'failed') return { status: 'Agent check failed', tone: 'failed' };
  return { tone: 'todo', status: !snapshot.worker_online ? 'Helper offline' : settings?.status === 'pending' ? 'Checking agent…' : 'Set up agent' };
}

export function CodeOverview({ session, source, retry, changed }: { session: Session; source?: ProjectSource; retry: () => void; changed: () => void }) {
  const { csrf = '', repositories = [] } = session;
  const { access, failed, read } = useProjectAccess(csrf, repositories.join('\n'));
  const folders = useStatus<FolderView>('/ui/api/v1/folder/projects');
  // A project that cannot take work now is only in the list of who can open what.
  const notReady = access?.projects.filter(item => !item.notebook && !repositories.includes(item.project)).map(item => item.project) ?? [];
  const notebooks = access?.projects.filter(item => item.notebook) ?? [];
  const isNotebook = (name: string) => source?.notebooks?.includes(name) || notebooks.some(item => item.project === name);
  const projects = [...repositories.filter(name => !isNotebook(name)), ...notReady];
  // Its folder says why. One that no Worker reports is offline.
  const whyNotReady = (name: string) => {
    if (folders === undefined) return 'Checking…';
    if (!folders) return 'Status unavailable';
    const state = folders.projects.find(item => item.name === name)?.state;
    return state ? folderStateWords(state) : 'Offline';
  };
  const failure = source?.githubFailed ? 'Factory could not load your GitHub settings. Check your connection.' : failed ? 'Factory could not load who can open your projects. Check your connection.' : '';
  const people = (item?: ProjectPeople) => access && item && <ProjectPeopleButton project={item} access={access} csrf={csrf} read={read} changed={changed}/>;
  useAnnounce(failure, 'assertive');
  return <div id="add-project">
    {failure && <ListError message={failure} retry={() => { retry(); void read(); }}/>}
    {source && projects.length > 0 && <section className="settings-group">
      <h2>Projects</h2>
      <ul className="project-directory">
        {projects.map(name => {
          const folder = session.folder_projects?.includes(name);
          const github = source.githubAliases.includes(name);
          const origin = name === practiceProject ? 'Practice' : folder ? 'Projects folder' : github ? 'GitHub' : source.linkURLs[name] ? 'Public link' : notReady.includes(name) ? whyNotReady(name) : 'Server';
          const unknown = origin === 'Server' && (!source.linksKnown || source.githubFailed);
          return <li key={name}><strong title={name}><Breakable name={name}/></strong><span className="muted">{unknown ? 'Status unavailable' : origin}</span>
            {github && source.github !== 'connected' && <span>Disconnected</span>}
            {people(access?.projects.find(item => item.project === name))}</li>;
        })}
      </ul>
    </section>}
    {notebooks.length > 0 && <section className="settings-group">
      <h2>Notes</h2>
      <ul className="project-directory">
        {notebooks.map(item => <li key={item.project}><strong title={item.title || item.project}><Breakable name={item.title || item.project}/></strong>{people(item)}</li>)}
      </ul>
    </section>}
    <section className="settings-group">
      <h2>Add a project</h2>
      <ul className="settings-list">
        <Row section="code/github" status={failure ? 'Status unavailable' : source?.github === 'unavailable' ? 'Not available on this server' : 'Opens pull requests'}/>
        <Row section="code/folder" label="Folder on your server" status="Approval first"/>
        <Row section="code/link" status="Download the result"/>
      </ul>
    </section>
  </div>;
}

type Props = { retry: () => void; session: Session; source?: ProjectSource; alertsOn: boolean; browserStatus: string; showSetup: boolean };

export function SettingsOverview({ retry, session, source, alertsOn, browserStatus, showSetup }: Props) {
  const { csrf = '', repositories = [], folder_projects: folders = [], execution_ready: ready } = session;
  const team = useTeam(csrf);
  const { rows: compute, failed: computeFailed } = useCompute(true);
  const harness = useStatus<Snapshot>('/ui/api/v1/harness');
  const intake = useStatus<{ sources?: { enabled: boolean }[] }>('/ui/api/v1/intake');
  const intakeFailed = intake === null && source && source.github !== 'unavailable';
  const enabled = intake?.sources?.filter(item => item.enabled).length ?? 0;
  const projects = repositories.filter(name => !source?.notebooks?.includes(name));
  const known = source && (!folders.length || source.notebooks !== undefined);
  const own = projects.filter(name => name !== practiceProject);
  const notebookOnly = !own.length && !!source?.notebooks?.length;
  // Avoid a request per project on the overview.
  const check = useStatus<{ preset: ProjectCheckPreset }>(known && projects.length === 1 ? projectChecksPath(projects[0]) : undefined);
  const agent = agentStatus(harness);
  const failed = source?.githubFailed || (source && !known) || harness === null || team.state === 'failed' || intakeFailed || check === null;
  const message = failed ? 'Factory could not load some settings. Check your connection.' : '';
  useAnnounce(message, 'assertive');
  const choice = presetChoices.find(option => option.value === check?.preset);
  const unknown = source ? 'Status unavailable' : 'Checking…';
  const github = source?.github;
  const count = source?.githubAliases.length ?? 0;
  return <>
    {failed && <ListError message={message} retry={retry}/>}
    {session.account_name && <div className="settings-profile">
      <Face name={session.account_name} captioned/>
      <div><strong>{session.account_name}</strong><span>{session.sign_in_off ? 'Sign-in off' : 'Operator'}</span></div>
      {session.password_login && !session.sign_in_off && <a href="#account">Account</a>}
    </div>}
    {(showSetup || setupNeeds(harness?.execution_ready ?? ready, repositories).length > 0) && <SetupChecklist expanded={showSetup} loading={!source} githubFailed={source?.githubFailed} notebooks={source?.notebooks} csrf={csrf} team={team} agentFailed={harness === null} executionReady={harness?.execution_ready ?? ready} repositories={repositories} folders={folders} github={github} alertsOn={alertsOn}/>}
    <section className="settings-group" aria-labelledby="team-settings">
      <h2 id="team-settings">Workspace</h2>
      <ul className="settings-list">
        <Row section="users" href="#users" tone={agent.tone} status={<>
          {agent.status}
          {team.state === 'known' && (team.members > 0 || team.invites > 0) && <TeamFaces names={team.names} invites={team.invites}/>}
        </>}/>
        {(compute || computeFailed) && <Row section="compute" status={compute ? compute.filter(row => row.online).length + ' online' : 'Status unavailable'}/>}
        <Row section="activity" status="Sessions and runs"/>
        <Row section="notifications" tone={alertsOn ? 'ok' : 'idle'} status={alertsOn ? '' : browserStatus === 'Off in this browser' ? 'Off' : browserStatus}/>
      </ul>
    </section>
    <section className="settings-group" aria-labelledby="code-settings">
      <h2 id="code-settings">Projects</h2>
      <ul className="settings-list">
        <Row section="code" status={!known ? unknown : own.length ? plural(own.length, 'project') : notebookOnly ? 'Notes only' : 'Add a project'} tone={known && !own.length && !notebookOnly ? 'action' : 'idle'}/>
        {source?.githubFailed ? <Row section="code/github" href="#github" status="Status unavailable"/> : source && github !== 'unavailable' && <Row section="code/github" href="#github" tone={github === 'connected' ? 'ok' : 'action'} status={github === 'connected' ? `${count} ${count === 1 ? 'repository' : 'repositories'}` : 'Connect'}/>}
        <Row section="checks" status={!known ? unknown : projects.length ? choice?.title ?? plural(projects.length, 'project') : notebookOnly ? 'Notes only' : 'No projects yet'}/>
        {source?.githubFailed || intakeFailed ? <Row section="issues" status="Status unavailable"/> : intake && source && github !== 'unavailable' && <Row section="issues" tone={github === 'connected' && enabled ? 'ok' : 'idle'} status={github !== 'connected' ? 'Needs GitHub' : enabled ? plural(enabled, 'project') : 'Off'}/>}
      </ul>
    </section>
  </>;
}
