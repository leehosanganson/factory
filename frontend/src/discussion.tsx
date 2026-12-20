import { useEffect, useRef, useState } from 'react';
import { AgentChip, updatedAgo, type Thread } from './thread-card';
import { loadAnswer, loadFollowup, saveAnswer, saveFollowup } from './draft-storage';
import { Markdown } from './markdown';
import { Icon } from './icons';
import type { Job } from './request-review';
import './discussion.css';

type Entry = {
  id: string;
  kind: 'request' | 'question' | 'result' | 'comment' | 'status';
  job_id?: string;
  delivery?: 'none' | 'pending' | 'next_run' | 'delivered' | 'omitted';
  author: string;
  author_name?: string;
  author_kind: 'agent' | 'person';
  body: string;
  created_at: string;
};
export type EntryPage = { entries: Entry[]; has_more: boolean; next_cursor: string };
export type DiscussionProps = {
  readEntries: (id: string, cursor: string, signal: AbortSignal) => Promise<EntryPage>;
  sendComment: (text: string, key: string) => Promise<boolean>;
};

type Props = DiscussionProps & { thread: Thread; threadJobs: Job[]; threadReadOnly: boolean; threadPending: boolean };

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
    async function refresh() {
      const rows: Entry[] = [];
      let cursor = '';
      do {
        const page = await readEntries(thread.id, cursor, controller.signal);
        rows.push(...page.entries);
        cursor = page.has_more ? page.next_cursor : '';
      } while (cursor && !controller.signal.aborted);
      if (!controller.signal.aborted) { setEntries(rows); setFailed(false); }
    }
    void refresh().catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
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
        const job = threadJobs.find(item => item.id === entry.job_id);
        const open = entry.kind === 'question' && answering && latest?.id === entry.job_id;
        const waiting = entry.delivery === 'next_run' || (entry.delivery === 'none' && hasAgent);
        return <li key={entry.id} className={open ? 'discussion-question' : ''} data-kind={entry.kind}>
          <div className="discussion-byline">
            {entry.author_kind === 'person' ? <><span className="comment-avatar" aria-hidden="true">{[...person][0]?.toUpperCase()}</span>{person}</> :
              <AgentChip name={job?.agent || entry.author || thread.agent || 'Agent'} />}
            {open && <strong>Needs your answer</strong>}{time}
          </div>
          {entry.kind === 'result' ? <div className="task-reply"><Markdown source={entry.body} shift={3} breaks />{job?.reply_truncated && <p className="muted">Reply truncated.</p>}</div> :
            <p className="discussion-text">{entry.body}</p>}
          {entry.kind === 'comment' && !entry.job_id && (entry.delivery === 'delivered' || waiting) &&
            <small className="discussion-delivery">{waiting ? 'The agent will see this on its next run' : 'Seen by the agent'}</small>}
        </li>;
      })}
    </ol>
    {failed && <p className="muted">Could not refresh comments. Retrying shortly.</p>}
    <form ref={composer} className="comment-composer" aria-label="Post to discussion" onSubmit={event => { event.preventDefault(); void send(); }}>
      <label className="visually-hidden" htmlFor="thread-comment">{answering ? 'Your answer' : 'Add a comment'}</label>
      <textarea id="thread-comment" placeholder={answering ? 'Answer the question' : 'Add a comment'}
        rows={2} data-kept required value={text} readOnly={threadPending} onChange={event => change(event.currentTarget.value)}
        onKeyDown={event => {
          if (event.key === 'Enter' && (event.metaKey || event.ctrlKey) && !event.nativeEvent.isComposing) {
            event.preventDefault();
            event.currentTarget.form?.requestSubmit();
          }
        }} />
      <button type="submit" className={answering ? undefined : 'secondary'} disabled={threadPending || !text.trim() || tooLong}><Icon name="reply" />{action}</button>
      {tooLong ? <p className="error">Use 4,000 characters or fewer.</p> : kept && text && <p className="draft-kept" role="note"><Icon name="save" />Draft kept</p>}
    </form>
  </>;
}
