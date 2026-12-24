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

function MakerNames({ names }: { names: Shown[] }) {
  return names.map(({ name, agent = false, approved }, i) => <Fragment key={i}>
    {approved && <span className="maker-approved"><Icon name="check"/></span>}
    <span className="maker"><MakerFace name={agent ? name.split(', for ')[0] : name} agent={agent}/><span className="maker-name">{name === 'you' ? 'You' : name}</span></span>
  </Fragment>);
}

// Makers draws who made a version: a face and a name each, with a tick between an agent and the people who approved its
// changes. most shortens a long row to about that many names. Only people who wrote are counted instead of named: an agent
// and who approved it always show. Screen readers hear the full sentences instead.
export function Makers({ who, makers = [], most = Infinity }: { who: string; makers?: Maker[]; most?: number }) {
  const { people, groups } = makerGroups(makers.length ? makers : [{ name: who }]);
  const direct = new Set(makers.filter((maker) => maker.direct).map(({ name }) => name));
  const agents = groups.flatMap(({ agents, by }): Shown[] => [
    ...agents.map((name) => ({ name, agent: true })),
    ...by.map((name, i) => ({ name, approved: i === 0 })),
  ]);
  const room = Math.max(1, most - agents.length);
  // One person over takes no more room than the count would.
  const named = people.length > room + 1 ? people.slice(0, room) : people;
  return <span className="makers">
    <span className="sr-only">{makerWords(who, makers).join(' ')}</span>
    <span className="maker-row" aria-hidden="true">
      <MakerNames names={named.map((name) => ({ name, agent: direct.has(name) }))}/>
      {named.length < people.length && <span className="maker-more">+{people.length - named.length}</span>}
      <MakerNames names={agents}/>
    </span>
  </span>;
}
