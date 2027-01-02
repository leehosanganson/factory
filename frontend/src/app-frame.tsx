import type { ReactNode } from 'react';
import { ConfirmHost } from './layer';
import { ToastSlot, UndoShortcut } from './actions';
import { PageNotices } from './page';
import { NewProject } from './project-edit';
import { confirmLeave } from './notebook-page';
import { AppShell } from './app-shell';
import type { Route } from './route';
import { chooseTheme, ThemeSwitch } from './theme';
import type { SignedIn } from './use-session';
import type { ProjectDirectory } from './project-directory';
import { navigationPage, shellPages } from './shown-page';

type Props = {
  auth: SignedIn; directory: ProjectDirectory; current: Route; unread: number;
  // setupNotice says what a setup step did. pageLayout is false on a screen without the shared page layout.
  setupNotice: string; pageLayout: boolean;
  // newProject is the directory's session while New project is open.
  newProject: string; setNewProject: (session: string) => void;
  onNewRequest: () => void; onSignOut: () => void; children: ReactNode;
};

// AppFrame is the one frame of every signed-in page, so navigation and styling stay consistent.
export function AppFrame({ auth: { session, checkSession }, directory, current, unread, setupNotice, pageLayout, newProject, setNewProject, onNewRequest, onSignOut, children }: Props) {
  const setupMessage = setupNotice && <p className="notice success" data-message="note">{setupNotice}</p>;
  return (
    <div className="workbench">
      <AppShell
        role={session.role ?? ''}
        pages={shellPages(session.role)}
        projects={directory.links}
        activeProject={directory.current?.href}
        unread={unread}
        current={navigationPage(current, session.role)}
        theme={<ThemeSwitch />}
        onSwitchTheme={() => chooseTheme(getComputedStyle(document.documentElement).colorScheme === 'dark' ? 'light' : 'dark')}
        passwordLogin={session.password_login}
        signInOff={session.sign_in_off}
        onNewRequest={onNewRequest}
        onNewProject={directory.editable ? () => setNewProject(directory.session) : undefined}
        onSignOut={() => { void confirmLeave().then((ok) => { if (ok) onSignOut(); }); }}
      />
      <main>
        {/* A page's setup result sits in its message slot; the screens without the shared layout show it above them. */}
        {!pageLayout && setupMessage}
        {/* Screens without the page layout show the action toast here; a page's own message slot takes it first. */}
        <div className="page-messages frame-messages"><ToastSlot rank={0} /></div>
        <PageNotices.Provider value={setupMessage}>{children}</PageNotices.Provider>
      </main>
      {newProject === directory.session && directory.editable && <NewProject directory={directory} csrf={session.csrf ?? ''} changed={checkSession} onClose={() => setNewProject('')}/>}
      <ConfirmHost />
      <UndoShortcut />
    </div>
  );
}
