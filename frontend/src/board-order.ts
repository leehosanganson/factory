import { compareDue } from './due-dates.ts';
import { answerPending, requestStatus, type RequestFields, type StatusKey } from './ticket-status.ts';

// Priority is a ticket's urgency; a ticket without one leaves the field out.
export type Priority = 'urgent' | 'high' | 'medium' | 'low';

// Ticket holds the fields that decide a card's lane and its place there.
export type Ticket = RequestFields & { id: string; mine?: boolean; due_date?: string; priority?: Priority; position?: number };

// BoardLane also identifies the separate backlog list for ordering and drag targets.
export type BoardLane = 'backlog' | 'failed' | 'todo' | 'attention' | 'finished' | 'work' | 'done' | 'stopped';

const lanes: Record<StatusKey, BoardLane> = {
  todo: 'todo', needs_you: 'attention', review: 'finished', working: 'work', queued: 'work', failed: 'failed', stopped: 'stopped', done: 'done',
};

export function threadLane(thread: Ticket): BoardLane {
  const key = requestStatus(thread).key;
  if (key === 'todo' && thread.backlog) return 'backlog';
  return key === 'failed' && thread.mine === false ? 'done' : lanes[key];
}

export const priorities: { value: Priority; name: string }[] = [
  { value: 'urgent', name: 'Urgent' },
  { value: 'high', name: 'High' },
  { value: 'medium', name: 'Medium' },
  { value: 'low', name: 'Low' },
];
export const priorityName = (value: Priority | undefined) => priorities.find((priority) => priority.value === value)?.name;
const priorityRank = (value: Priority | undefined) => {
  const rank = priorities.findIndex((priority) => priority.value === value);
  return rank < 0 ? priorities.length : rank;
};
export const comparePriority = (a: Priority | undefined, b: Priority | undefined) => priorityRank(a) - priorityRank(b);
// comparePosition puts the highest position first. A row without one was just created, so it goes on top.
export const comparePosition = (a: number | undefined, b: number | undefined) => a === b ? 0 : a === undefined ? -1 : b === undefined ? 1 : b - a;

// Others never see the owner's question, so skip those rows in the jump count.
export const ownQuestion = (thread: Ticket) => thread.mine !== false && answerPending(thread);
const attentionRank = (thread: Ticket) => ownQuestion(thread) ? 0 : 1;

export type SortOrder = 'newest' | 'due' | 'priority';

// laneOrder is one lane from top to bottom. The viewer's own questions stay on top of Needs you. placed says that cards
// keep the place a person gave them.
export function laneOrder<T extends Ticket>(threads: T[], lane: BoardLane, sort: SortOrder, placed: boolean) {
  return threads.filter((thread) => threadLane(thread) === lane).sort((a, b) => {
    const question = lane === 'attention' ? attentionRank(a) - attentionRank(b) : 0;
    const chosen = sort === 'due' ? compareDue(a.due_date, b.due_date) : sort === 'priority' ? comparePriority(a.priority, b.priority) : 0;
    return question || chosen || (placed ? comparePosition(a.position, b.position) : 0);
  });
}

// gapsFor gives the first and last gap a card may move to, where 0 is above the first card. Questions stay at the top of
// Needs you, so a card there moves only among its own kind.
export function gapsFor(rows: Ticket[], id: string, lane: BoardLane): [number, number] {
  const own = rows.find((row) => row.id === id);
  if (!own || lane !== 'attention') return [0, rows.length];
  const kind = rows.filter((row) => attentionRank(row) === attentionRank(own));
  return [rows.indexOf(kind[0]), rows.indexOf(kind[kind.length - 1]) + 1];
}

// cardMove is what a card gets as neighbours in the gap at index, which neighbours it leaves, and its new place counted
// from 0. It is undefined where the card may not go or already is.
export function cardMove<T extends Ticket>(rows: T[], id: string, lane: BoardLane, index: number) {
  const [first, last] = gapsFor(rows, id, lane);
  const at = rows.findIndex((row) => row.id === id);
  if (at < 0 || index < first || index > last || index === at || index === at + 1) return undefined;
  const rest = rows.filter((row) => row.id !== id);
  const to = index > at ? index - 1 : index;
  return {
    thread: rows[at],
    to: { above: to > first ? rest[to - 1] : undefined, below: to < last - 1 ? rest[to] : undefined },
    from: { above: at > first ? rows[at - 1] : undefined, below: at < last - 1 ? rows[at + 1] : undefined },
    place: to,
  };
}
