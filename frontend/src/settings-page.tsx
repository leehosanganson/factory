import { IconLink } from './icons';
import { Page } from './page';
import { ComputePage } from './compute';
import { GitHubSettings } from './github-settings';
import { GitLinkSettings } from './git-link-settings';
import { FolderSettings } from './folder-settings';
import { IssueIntakeSettings } from './issue-intake-settings';
import { CodeOverview, SettingsOverview, settingsTitle, settingsSection } from './settings';
import { ProjectChecksSettings } from './project-checks';
import { NotificationChoices, type DoneAlerts } from './alerts';
import { Activity } from './activity';
import type { SignedIn } from './use-session';
import type { Sources } from './use-sources';
import type { Runs } from './use-runs';

type Props = { auth: SignedIn; hash: string; notice: string; sources: Sources; alerts: DoneAlerts; runs: Runs };

// SettingsPage shows Settings or the one section its address names.
export function SettingsPage({ auth: { session, checkSession }, hash, notice, sources: { projectSource, settingsAttempt, retrySettings }, alerts, runs: { jobs, detail, refreshJobs, inspect, closeDetail } }: Props) {
  if (session.role === 'operator' && /^#settings\/compute(?:\/|$)/.test(hash)) return <ComputePage key={hash} hash={hash} csrf={session.csrf || ''}/>;
  const section = settingsSection(hash);
  const csrf = session.csrf || '';
  // A submitter reaches Notifications from the Inbox and has no other settings, so its back link returns there.
  const back = session.role === 'submitter'
    ? <IconLink className="settings-back" icon="back" label="Back to Inbox" href="#inbox-title" />
    : section?.startsWith('code/') ? <IconLink className="settings-back" icon="back" label="Back to Code" href="#settings/code" />
    : <IconLink className="settings-back" icon="back" label="Back to Settings" href="#settings" />;
  const notificationsSection = section === 'notifications';
  return <Page id="settings" key={csrf} className={'settings-page' + (notificationsSection ? ' notifications-page' : '')}
    label={notificationsSection ? 'Notifications' : undefined} title={section ? settingsTitle(section) : 'Settings'} back={section && back}>
    {!section && <SettingsOverview key={settingsAttempt} retry={retrySettings} session={session} source={projectSource} alertsOn={alerts.enabled} browserStatus={alerts.browserStatus} showSetup={hash === '#setup'} />}
    {section === 'activity' && <>
      {notice && <div className="notice error" data-message="error">{notice}</div>}
      <Activity csrf={csrf} detail={detail} jobs={jobs} onOpen={inspect} onCloseDetail={closeDetail} refreshJobs={refreshJobs}/>
    </>}
    {section === 'code' && <CodeOverview retry={retrySettings} session={session} source={projectSource} changed={checkSession}/>}
    {section === 'code/link' && <GitLinkSettings csrf={csrf} onProjectsChanged={checkSession} />}
    {section === 'code/folder' && <FolderSettings csrf={csrf} onProjectsChanged={checkSession} />}
    {section === 'code/github' && <GitHubSettings csrf={csrf} onRepositoriesChanged={checkSession} />}
    {(section === 'issues' || section === 'code/github') && <IssueIntakeSettings csrf={csrf} monitorOnly={section === 'code/github'} />}
    {notificationsSection && <NotificationChoices alerts={alerts} csrf={csrf} operator={session.role === 'operator'} />}
    {section === 'checks' && <ProjectChecksSettings csrf={csrf} projects={session.repositories ?? []} notebooks={projectSource?.notebooks} />}
  </Page>;
}
