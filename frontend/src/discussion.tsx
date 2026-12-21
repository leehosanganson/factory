import { useEffect, useRef, useState } from 'react';
import { AgentChip, updatedAgo, type Thread } from './thread-card';
import { loadAnswer, loadFollowup, saveAnswer, saveFollowup } from './draft-storage';
import { Markdown } from './markdown';
import { Icon } from './icons';
import type { Job } from './request-review';
import { CommentField, mentionText, type Mention } from './mentions';
import './discussion.css';

type Entry = {
  id: string;
  kind: 'request' | 'question' | 'result' | 'agent_reply' | 'comment' | 'status';
  job_id?: string;
  delivery?: 'none' | 'pending' | 'next_run' | 'delivered' | 'omitted';
  author: string;
  author_name?: string;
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
export type EntryPage = { mention_choices?: Mention[]; entries: Entry[]; has_more: boolean; next_cursor: string };
export type DiscussionProps = {
  readEntries: (id: string, cursor: string, signal: AbortSignal) => Promise<EntryPage>;
  sendComment: (text: string, key: string) => Promise<boolean>;
};

type Props = DiscussionProps & { thread: Thread; threadJobs: Job[]; threadReadOnly: boolean; threadPending: boolean };

function skippedNote(entry: Entry) {
  const skip = entry.skipped_replies?.[0];
  if (!skip) return null;
  const name = entry.mentions?.find(item => item.kind === 'agent' && item.id === skip.agent)?.name || skip.agent;
  switch (skip.reason) {
    case 'pending': return name + ' is already replying.';
    case 'ticket_limit': case 'person_limit': case 'comment_limit': return 'Reply limit reached; try later.';
    case 'not_ready': return name + " can't reply right now.";
    default: return name + " couldn't reply.";
  }
}

// Keep the owner's current reply and question available if the discussion read fails.
function jobMessages(jobs: Job[]): Entry[] {
  const rows: Entry[] = [];
  for (const job of jobs) {
    const base = { job_id: job.id, author: job.agent || '', author_kind: 'agent' as const, created_at: job.updated_at };
    if (job.reply) rows.push({ ...base, id: job.id + ':result', kind: 'result', body: job.reply });
    if (job.awaiting_answer) rows.push({ ...base, id: job.id + ':question', kind: 'question', body: job.awaiting_answer.question });
  }
  return rows;
}

export function Discussion({ thread, threadJobs, threadReadOnly, threadPending, readEntries, sendComment }: Props) {
  const [entries, setEntries] = useState<Entry[]>();
  const [choices, setChoices] = useState<Mention[]>([]);
  const [failed, setFailed] = useState(false);
  const [text, setText] = useState(() => loadFollowup(thread.id) || loadAnswer(thread.id));
  const [kept] = useState(!!text);
  const attempt = useRef<{ text: string; key: string } | undefined>(undefined);
  const composer = useRef<HTMLFormElement>(null);
  const latest = threadJobs.at(-1);
  const canStart = !threadReadOnly && thread.mine !== false && !thread.completed_at && !!latest && !threadJobs.some(job => ['running', 'queued'].includes(job.status));
  const hasAgent = !!(thread.agent || thread.assigned_agent || latest?.agent);
  const answering = canStart && !!latest?.awaiting_answer;
  const action = answering ? 'Answer' : canStart ? 'Send back' : 'Comment';
  const tooLong = [...text.trim()].length > 4000;

  // Each successful detail refresh supplies a fresh jobs array, including on quiet polls.
  useEffect(() => {
    const controller = new AbortController();
    let timer: number | undefined;
    let pending = false;
    async function refresh() {
      const rows: Entry[] = [];
      let cursor = '';
      do {
        const page = await readEntries(thread.id, cursor, controller.signal);
        if (!cursor && !controller.signal.aborted) setChoices(page.mention_choices ?? []);
        rows.push(...page.entries);
        cursor = page.has_more ? page.next_cursor : '';
      } while (cursor && !controller.signal.aborted);
      if (controller.signal.aborted) return;
      setEntries(rows);
      setFailed(false);
      pending = rows.some(row => row.reply_state === 'pending');
      if (pending) timer = window.setTimeout(load, 3000);
    }
    // A failed read keeps polling while a reply is pending, so a network blip does not strand "Replying…".
    function load() {
      void refresh().catch(() => {
        if (controller.signal.aborted) return;
        setFailed(true);
        if (pending) timer = window.setTimeout(load, 3000);
      });
    }
    load();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [thread.id, threadJobs, readEntries]);

  useEffect(() => {
    const viewport = window.visualViewport;
    const sheet = composer.current?.closest<HTMLElement>('.request-peek');
    if (!viewport || !sheet) return;
    const fit = () => {
      sheet.style.height = viewport.height + 'px';
      sheet.style.top = viewport.offsetTop + 'px';
    };
    fit();
    viewport.addEventListener('resize', fit);
    viewport.addEventListener('scroll', fit);
    return () => {
      viewport.removeEventListener('resize', fit);
      viewport.removeEventListener('scroll', fit);
      sheet.style.height = sheet.style.top = '';
    };
  }, []);

  function change(value: string) {
    setText(value);
    saveFollowup(thread.id, value);
    saveAnswer(thread.id, '');
  }
  async function send() {
    const body = text.trim();
    if (!body || tooLong || threadPending) return;
    if (attempt.current?.text !== body) attempt.current = { text: body, key: crypto.randomUUID() };
    if (await sendComment(body, attempt.current.key)) {
      attempt.current = undefined;
      change('');
    }
  }

  return <>
    <ol className="ticket-discussion" aria-label="Discussion">
      {(entries ?? (threadReadOnly ? [] : jobMessages(threadJobs))).map(entry => {
        const date = new Date(entry.created_at);
        const person = entry.author_name || entry.author;
        const time = <time dateTime={entry.created_at} title={date.toLocaleString()}>{updatedAgo(date)}</time>;
        if (entry.kind === 'status') return <li key={entry.id} className="discussion-event">{entry.body}{time}</li>;
        const reply = entry.kind === 'agent_reply';
        const note = skippedNote(entry);
        const job = threadJobs.find(item => item.id === entry.job_id);
        const open = entry.kind === 'question' && answering && latest?.id === entry.job_id;
        const waiting = entry.delivery === 'next_run' || (entry.delivery === 'none' && hasAgent);
        return <li key={entry.id} className={open ? 'discussion-question' : ''} data-kind={entry.kind}>
          <div className="discussion-byline">
            {reply ? <><span className="comment-avatar agent" aria-hidden="true"><Icon name="code" /></span>{person}</> : entry.author_kind === 'person' ? <><span className="comment-avatar" aria-hidden="true">{[...person][0]?.toUpperCase()}</span>{person}</> :
              <AgentChip name={job?.agent || entry.author || thread.agent || 'Agent'} />}
            {open && <strong>Needs your answer</strong>}{time}
          </div>
          {reply && <small className="discussion-delivery">Asked by {entry.requested_by_name || entry.requested_by}</small>}
          {reply && entry.reply_state !== 'done' ?
            <p className="discussion-text muted">{entry.reply_state === 'pending' ? 'Replying…' : `Couldn't reply. Mention ${person} again to retry.`}</p> :
            reply || entry.kind === 'result' ? <div className="task-reply"><Markdown source={entry.body} shift={3} breaks />{job?.reply_truncated && <p className="muted">Reply truncated.</p>}</div> :
            <p className="discussion-text">{mentionText(entry.body, entry.mentions)}</p>}
          {note && <small className="discussion-delivery">{note}</small>}
          {entry.kind === 'comment' && !entry.job_id && (entry.delivery === 'delivered' || waiting) &&
            <small className="discussion-delivery">{waiting ? 'The agent will see this on its next run' : 'Seen by the agent'}</small>}
        </li>;
      })}
    </ol>
    {failed && <p className="muted">Could not refresh comments. Retrying shortly.</p>}
    <form ref={composer} className="comment-composer" aria-label="Post to discussion" onSubmit={event => { event.preventDefault(); void send(); }}>
      <label className="visually-hidden" htmlFor="thread-comment">{answering ? 'Your answer' : 'Add a comment'}</label>
      <CommentField value={text} change={change} choices={choices} answering={answering} pending={threadPending} />
      <button type="submit" className={answering ? undefined : 'secondary'} disabled={threadPending || !text.trim() || tooLong}><Icon name="reply" />{action}</button>
      {tooLong ? <p className="error">Use 4,000 characters or fewer.</p> : kept && text && <p className="draft-kept" role="note"><Icon name="save" />Draft kept</p>}
    </form>
  </>;
}
