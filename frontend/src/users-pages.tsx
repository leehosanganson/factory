import type { ReactNode } from 'react';
import { UsersPage } from './users-settings';
import { AgentPage, AgentsGroup, PersonPage } from './agents-page';
import { agentFromHash, decodeRequestID } from './route';
import type { SignedIn } from './use-session';
import type { Schedules } from './use-schedules';
import type { TicketLists } from './use-ticket-lists';
import type { Person } from './thread-owner';

type Props = { auth: SignedIn; hash: string; people: Person[]; teamThreads: TicketLists['teamThreads']; schedules: Schedules['schedules']['rows']; firstRequest: ReactNode };

// UsersPages shows the list of people and agents, or the page of the one its address names.
export function UsersPages({ auth: { session, sessionFailed, checkSession }, hash, people, teamThreads, schedules, firstRequest }: Props) {
  if (hash.startsWith('#users/')) return <PersonPage key={hash} id={decodeRequestID(hash.slice('#users/'.length))} threads={teamThreads}/>;
  const known = { agents: session.agents, threads: teamThreads, operator: session.role === 'operator', csrf: session.csrf || '', failed: sessionFailed, retry: async () => { await checkSession(); } };
  const id = agentFromHash(hash);
  return id ? <AgentPage schedules={schedules} key={id} id={id} {...known}>{firstRequest && <div className="narrow">{firstRequest}</div>}</AgentPage> :
    <UsersPage oidcName={session.sign_in_names?.oidc} key={session.csrf} csrf={known.csrf} self={session.account_name} selfID={session.principal_id} member={!known.operator} canInvite={session.can_invite} signInOff={session.sign_in_off}
      people={people} agentsFailed={sessionFailed} retryAgents={known.retry}>
      <AgentsGroup {...known}/>
    </UsersPage>;
}
