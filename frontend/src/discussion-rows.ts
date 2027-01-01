// The rules for which rows a ticket's discussion has, in which order, and how many are folded away.
// Nothing here touches the page, so unit/discussion-rows.test.ts checks it without a browser.
import type { Mention } from './user-mentions';

export type Entry = {
  client_id?: string;
  id: string;
  kind: 'request' | 'question' | 'result' | 'agent_reply' | 'comment' | 'steer_note' | 'status';
  job_id?: string;
  stop?: boolean;
  delivery?: 'none' | 'pending' | 'next_run' | 'delivered' | 'omitted';
  live_state?: 'waiting' | 'live' | 'uncertain';
  author: string;
  author_name?: string;
  // via is the connected agent that wrote this for the author.
  via?: string;
  author_kind: 'agent' | 'person';
  body: string;
  mentions?: Mention[];
  reply_state?: 'pending' | 'done' | 'failed';
  reply_to?: string;
  requested_by?: string;
  requested_by_name?: string;
  skipped_replies?: { agent: string; reason: string }[];
  created_at: string;
};
export type Run = { id: string; updated_at: string; reply?: string; awaiting_answer?: unknown };

export const filters = ['All', 'Comments', 'Results'] as const;
export type Filter = typeof filters[number];

const isEntry = (row: Entry | Run): row is Entry => 'kind' in row;

export function rowKey(row: Entry | Run) {
  return isEntry(row) ? 'entry:' + (row.client_id ?? row.id) : 'job:' + row.id;
}

function category(row: Entry | Run) {
  if (!isEntry(row) || row.kind === 'result' || row.kind === 'question') return 'Results';
  return row.kind === 'status' ? 'Events' : 'Comments';
}

type Rows<R extends Run> = {
  entries: Entry[];
  runs: R[];
  assets?: { kind: string; job_id?: string }[];
  // The ticket's description, shown above the discussion.
  request?: Entry;
  // The agent waits for an answer, so the latest run stands in its own place.
  answering: boolean;
  readOnly: boolean;
  // The run that offers something to do, such as Approve or Stop.
  actionable?: R;
};

// discussionRows gives the rows, oldest first, and runs with a reply, question or returned file result.
export function discussionRows<R extends Run>({ entries, runs, assets = [], request, answering, readOnly, actionable }: Rows<R>) {
  const latest = runs.at(-1);
  const rows: (Entry | R)[] = [];
  const byID = new Map(runs.map(run => [run.id, run]));
  const placed = new Set<R>();
  // The server stamps a run's reply and question together. Keep its place even if only the run has arrived.
  for (const entry of entries) {
    if (entry === request) continue;
    const run = entry.job_id && byID.get(entry.job_id);
    if (run && (entry.kind === 'result' || entry.kind === 'question')) {
      if (!placed.has(run) && !(answering && run === latest)) rows.push(run);
      placed.add(run);
    } else rows.push(entry);
  }
  const fileJobs = new Set(assets.filter(row => row.kind === 'file' || row.kind === 'refusal').map(row => row.job_id));
  for (const run of runs) {
    if (placed.has(run) || (answering && run === latest)) continue;
    if (fileJobs.has(run.id)) placed.add(run);
    else if (!readOnly && run !== latest && !run.reply && !run.awaiting_answer && run !== actionable) continue;
    const next = rows.findIndex(row => Date.parse(isEntry(row) ? row.created_at : row.updated_at) > Date.parse(run.updated_at));
    rows.splice(next < 0 ? rows.length : next, 0, run);
  }
  return { rows, placed };
}

// filterRows applies the chosen filter. Without both comments and results there is nothing to choose, so all rows show.
export function filterRows<R extends Run>(rows: (Entry | R)[], selected: Filter) {
  const messages = rows.filter(row => category(row) !== 'Events');
  const mixed = messages.some(row => category(row) === 'Comments') && messages.some(row => category(row) === 'Results');
  const filter = mixed ? selected : 'All';
  return { messages: messages.length, mixed, filter, history: filter === 'All' ? rows : messages.filter(row => category(row) === filter) };
}

type Fold<R extends Run> = { placed: Set<R>; readOnly: boolean; actionable?: R; boundary?: string; firstUnsent?: Entry };

// earlierRows counts the oldest rows to fold away; 0 folds nothing. The last four messages stay open, and so do the
// actionable run, unsent comments and `boundary`, the first open row while someone reads.
export function earlierRows<R extends Run>(history: (Entry | R)[], { placed, readOnly, actionable, boundary, firstUnsent }: Fold<R>) {
  const fourth = history.filter(row => isEntry(row) ? row.kind !== 'status' : placed.has(row) || !readOnly && (row.reply || row.awaiting_answer)).at(-4);
  if (!fourth) return 0;
  const open = [fourth, actionable, firstUnsent, history.find(row => rowKey(row) === boundary)].map(row => row ? history.indexOf(row) : -1).filter(at => at >= 0);
  const earlier = Math.min(...open);
  return earlier >= 3 ? earlier : 0;
}
