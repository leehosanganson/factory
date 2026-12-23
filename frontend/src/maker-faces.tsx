import { Fragment } from 'react';
import { Face } from './face';
import { Icon } from './icons';
import { makerGroups, makerWords, noNames, unknownAgent, unknownPerson, type Maker } from './version-makers';

// A name the reader or the server gives no letters for has a plain mark: "you", a removed person, an unnamed agent, and Factory itself.
function MakerFace({ name, agent }: { name: string; agent: boolean }) {
  if (agent ? name !== unknownAgent : !['you', unknownPerson, 'Factory', noNames].includes(name)) return <Face name={name} agent={agent} captioned/>;
  if (name === 'Factory') return <span className="ticket-face maker-factory" aria-hidden="true"/>;
  if (name === noNames) return <span className="ticket-face maker-unnamed" aria-hidden="true"/>;
  return <span className={agent ? 'ticket-face agent-face' : 'ticket-face'} aria-hidden="true"><Icon name={agent ? 'assign' : 'person'}/></span>;
}

type Shown = { name: string; agent?: boolean; approved?: boolean };

// cut keeps the first room names. One name over takes no more room than its count would, so it stays.
const cut = (names: Shown[], room: number) => names.length > room + 1 ? names.slice(0, Math.max(1, room)) : names;

function MakerNames({ names, room }: { names: Shown[]; room: number }) {
  const shown = cut(names, room);
  return <>
    {shown.map(({ name, agent = false, approved }, i) => <Fragment key={i}>
      {approved && <span className="maker-approved"><Icon name="check"/></span>}
      <span className="maker"><MakerFace name={name} agent={agent}/><span className="maker-name">{name === 'you' ? 'You' : name}</span></span>
    </Fragment>)}
    {shown.length < names.length && <span className="maker-more">+{names.length - shown.length}</span>}
  </>;
}

// Makers draws who made a version: a face and a name each, with a tick between an agent and the people who approved its
// changes. most cuts a long row to about that many names and counts the rest, but the people make room first: a count
// after them never hides that an agent took part. Screen readers hear the full sentences instead.
export function Makers({ who, makers = [], most = Infinity }: { who: string; makers?: Maker[]; most?: number }) {
  const { people, groups } = makerGroups(makers.length ? makers : [{ name: who }]);
  const agents = groups.flatMap(({ agents, by }): Shown[] => [
    ...agents.map((name) => ({ name, agent: true })),
    ...by.map((name, i) => ({ name, approved: i === 0 })),
  ]);
  const agentRoom = people.length ? most - 1 : most;
  return <span className="makers">
    <span className="sr-only">{makerWords(who, makers).join(' ')}</span>
    <span className="maker-row" aria-hidden="true">
      <MakerNames names={people.map((name) => ({ name }))} room={Math.max(1, most - cut(agents, agentRoom).length)}/>
      <MakerNames names={agents} room={agentRoom}/>
    </span>
  </span>;
}
