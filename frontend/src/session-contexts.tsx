import { changeRequest, ChangeRequestContext } from './change-request';
import { useMemo, type ReactNode } from 'react';
import { AdminInvites } from './assignee-picker';
import type { Session } from './request-review';
import { AgentMarks, AgentNames } from './face';
import { AgentRoles } from './mentions';
import { agentMarks } from './face-initials';
import { ProjectUser } from './repository-field';
import { MyName } from './turn';
import { ProjectSourceContext, type ProjectSource } from './project-source';
import { FolderNames, FolderProjectsContext } from './folder-names';
import { LimitedProjectsContext } from './project-lock';
import type { Person } from './thread-owner';
import type { ProjectDirectory } from './project-directory';
import { noFolders } from './use-session';

type Props = { session: Session; directory: ProjectDirectory; people: Person[]; projectSource?: ProjectSource; children: ReactNode };

// SessionContexts gives every page what the session says about names, agents and projects.
export function SessionContexts({ session, directory, people, projectSource, children }: Props) {
  const roles = useMemo(() => new Map((session.agents ?? []).map(agent => [agent.name, agent.role ?? ''])), [session.agents]);
  const marks = useMemo(() => agentMarks(session.agents ?? []), [session.agents]);
  const agentNames = useMemo(() => new Map((session.agents ?? []).map(agent => [agent.name, agent.label])), [session.agents]);
  const cr = changeRequest(session.provider);
  const folderNames = session.folder_projects ?? noFolders;
  return (
    <ChangeRequestContext.Provider value={cr}>
    <AgentRoles.Provider value={roles}><AgentMarks.Provider value={marks}><AgentNames.Provider value={agentNames}>
    <ProjectUser.Provider value={session.principal_id}>
    <MyName.Provider value={people.find(({ id }) => id === session.principal_id)?.name}>
    <AdminInvites.Provider value={session.role === 'submitter' && session.can_invite === false}>
    <FolderProjectsContext.Provider value={folderNames}>
    <FolderNames.Provider value={directory.nameOf}>
    <LimitedProjectsContext.Provider value={session.limited_projects ?? noFolders}>
    <ProjectSourceContext.Provider value={session.role === 'operator' ? projectSource : null}>
      {children}
    </ProjectSourceContext.Provider>
    </LimitedProjectsContext.Provider>
    </FolderNames.Provider>
    </FolderProjectsContext.Provider>
    </AdminInvites.Provider>
    </MyName.Provider>
    </ProjectUser.Provider>
    </AgentNames.Provider></AgentMarks.Provider></AgentRoles.Provider>
    </ChangeRequestContext.Provider>
  );
}
