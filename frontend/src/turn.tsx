import { createContext, useContext } from 'react';
import { Face } from './face';
import { Icon } from './icons';
import { requestStatus, type RequestFields } from './status';
import type { Thread } from './thread-card';
import { canActOn } from './work-copy';
import './styles/turn.css';

// MyName is the signed-in person's name, for requests that wait for them as the sender and so carry no owner name.
export const MyName = createContext<string | undefined>(undefined);

// Turn is the person who must act next; owner is true when that is the request's owner. Without mine or a name, the row
// does not say who sent the request.
export type Turn = { mine: boolean; owner: boolean; name?: string; tone: string };

// personTurn works out from a request's own row which person must act next, and gives nothing while an agent works, when
// the request is over, or when a Todo ticket belongs to nobody. A question waits for everyone who holds the request, so a
// holder sees themselves; other results wait for the owner, or for the sender when there is no owner. The board files
// someone else's failed run under Done (threadLane), where nobody has to act, so it waits for nobody here either.
// The server says only what this viewer may do about undelivered work, so that waits for them or for nobody.
export function personTurn(thread: RequestFields & Pick<Thread, 'mine' | 'owner' | 'owner_name' | 'owner_mine'>): Turn | undefined {
  if (thread.backlog) return undefined;
  const { key, tone } = requestStatus(thread);
  if (key !== 'needs_you' && key !== 'review' && key !== 'failed' && !(key === 'todo' && thread.owner)) return undefined;
  if (key === 'failed' && thread.mine === false) return undefined;
  const delivery = typeof thread.delivery === 'object' && thread.delivery;
  if (delivery && !canActOn(delivery)) return undefined;
  const mine = thread.mine === true || !!thread.owner_mine || !!delivery;
  const owner = !!thread.owner && (!!thread.owner_mine || !(key === 'needs_you' && mine));
  return owner ? { mine: !!thread.owner_mine, owner, name: thread.owner_name || thread.owner, tone } : { mine, owner, tone };
}

// TurnFace is the face of the person who must act next: ringed in the status colour, including your own turn.
export function TurnFace({ turn }: { turn: Turn }) {
  const myName = useContext(MyName);
  const name = turn.name ?? (turn.mine ? myName : undefined);
  const words = `Waiting for ${turn.mine ? 'you' : name ?? 'whoever sent it'}`;
  return <span className="turn-face" data-turn={turn.tone} data-mine={turn.mine || undefined} role="img" aria-label={words} title={words}>
    {name ? <Face name={name} captioned/> : <span className="ticket-face"><Icon name="person"/></span>}
  </span>;
}
