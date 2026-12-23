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

// Makers draws who made a version: a face and a name each, with a tick between an agent and the people who approved its
// changes. most cuts a long row to that many names and counts the rest. Screen readers hear the full sentences instead.
export function Makers({ who, makers = [], most = Infinity }: { who: string; makers?: Maker[]; most?: number }) {
  const { people, groups } = makerGroups(makers.length ? makers : [{ name: who }]);
  const all = [
    ...people.map((name) => ({ name, agent: false, approved: false })),
    ...groups.flatMap(({ agents, by }) => [
      ...agents.map((name) => ({ name, agent: true, approved: false })),
      ...by.map((name, i) => ({ name, agent: false, approved: i === 0 })),
    ]),
  ];
  // One name over the limit takes no more room than its count would.
  const shown = all.length > most + 1 ? all.slice(0, most) : all;
  return <span className="makers">
    <span className="sr-only">{makerWords(who, makers).join(' ')}</span>
    <span className="maker-row" aria-hidden="true">
      {shown.map(({ name, agent, approved }, i) => <Fragment key={i}>
        {approved && <span className="maker-approved"><Icon name="check"/></span>}
        <span className="maker"><MakerFace name={name} agent={agent}/><span className="maker-name">{name === 'you' ? 'You' : name}</span></span>
      </Fragment>)}
      {shown.length < all.length && <span className="maker-more">+{all.length - shown.length}</span>}
    </span>
  </span>;
}
