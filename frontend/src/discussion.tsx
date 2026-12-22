import { requestStatus } from './status';
import { useEffect, useRef, useState } from 'react';
import { Face } from './face';
import { AgentChip, updatedAgo, type Thread } from './thread-card';
import { loadAnswer, loadFollowup, saveAnswer, saveFollowup } from './draft-storage';
import { Markdown } from './markdown';
import type { Job } from './request-review';
import { CommentField, mentionText, type Mention } from './mentions';
import { useAnnounce } from './announcer';
import { canSendBack, clearSentNotes, messageWithNotes, NotesToSend, useLineNotes } from './line-notes';
import './discussion.css';

type Entry = {
  id: string;
  kind: 'request' | 'question' | 'result' | 'agent_reply' | 'comment' | 'steer_note' | 'status';
  job_id?: string;
  stop?: boolean;
  delivery?: 'none' | 'pending' | 'next_run' | 'delivered' | 'omitted';
  live_state?: 'waiting' | 'live' | 'uncertain';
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
export type EntryPage = { steerable_job_id?: string; steerable_now?: boolean; mention_choices?: Mention[]; entries: Entry[]; has_more: boolean; next_cursor: string };
export type DiscussionProps = {
  readEntries: (id: string, cursor: string, signal: AbortSignal) => Promise<EntryPage>;
  sendComment: (text: string, key: string, steerJob?: string, stop?: boolean) => Promise<boolean>;
};

type Props = DiscussionProps & { thread: Thread; threadJobs: Job[]; threadReadOnly: boolean; threadPending: boolean; noteJobs?: Job[] };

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

// steerWords says what happened to a steer note. Stop instructions keep their own words.
function steerWords(entry: Entry) {
  if (entry.stop) return entry.delivery === 'pending' ? 'Starts when the agent has stopped.' : entry.delivery === 'delivered' ? 'Seen by the agent' : 'Not started. Saved for the next run.';
  switch (entry.live_state) {
    case 'waiting': return 'Waiting for the agent to read this';
    case 'live': return 'Seen by the agent';
    case 'uncertain': return entry.delivery === 'delivered' ? 'The agent may have missed this. The next run got it too.' : 'The agent may have missed this. It also goes to the next run.';
  }
  return entry.delivery === 'delivered' ? 'Seen by the agent' : 'The agent will see this on its next run';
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

export function Discussion({ thread, threadJobs, threadReadOnly, threadPending, noteJobs = [], readEntries, sendComment }: Props) {
  const [entries, setEntries] = useState<Entry[]>();
  const [choices, setChoices] = useState<Mention[]>([]);
  const [failed, setFailed] = useState(false);
  const [text, setText] = useState(() => loadFollowup(thread.id) || loadAnswer(thread.id));
  const [kept] = useState(!!text);
  const [steerable, setSteerable] = useState<string>();
  const [steerableNow, setSteerableNow] = useState(false);
  const [readNow, setReadNow] = useState<'now' | 'next'>('next');
  const [fallback, setFallback] = useState('');
  const [notice, setNotice] = useState('');
  const liveSeen = useRef(new Map<string, string>());
  const attempt = useRef<{ text: string; key: string; steerJob?: string } | undefined>(undefined);
  const composer = useRef<HTMLFormElement>(null);
  const latest = threadJobs.at(-1);
  const submitter = !threadReadOnly && thread.mine !== false && requestStatus(thread).key !== 'done';
  const running = submitter && threadJobs.some(job => job.id === steerable && job.status === 'running') ? steerable : undefined;
  // Only "Now" sends a steer note. "Next run" is an ordinary comment, which the next run reads too.
  const canReadNow = !!running && steerableNow;
  const steerJob = canReadNow && readNow === 'now' ? running : undefined;
  const canStart = submitter && !steerJob && !!latest && !threadJobs.some(job => ['running', 'queued'].includes(job.status));
  const hasAgent = !!(thread.agent || thread.assigned_agent || latest?.agent);
  const answering = canStart && !!latest?.awaiting_answer;
  const action = steerJob ? 'Send now' : answering ? 'Answer' : canStart ? 'Send back' : 'Comment';
  // Notes on lines go only with Send back, together with the typed text as one message.
  const notes = useLineNotes(thread.id);
  const going = canSendBack(thread, threadJobs, threadReadOnly) ? notes : [];
  const message = messageWithNotes(text, going, noteJobs);
  const tooLong = [...message].length > 4000;
  const tooLarge = steerJob && new TextEncoder().encode(message).length > 8192;
  useAnnounce(notice);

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
        if (!cursor && !controller.signal.aborted) {
          setChoices(page.mention_choices ?? []);
          setSteerable(page.steerable_job_id);
          setSteerableNow(!!page.steerable_now);
        }
        rows.push(...page.entries);
        cursor = page.has_more ? page.next_cursor : '';
      } while (cursor && !controller.signal.aborted);
      if (controller.signal.aborted) return;
      setEntries(rows);
      setFailed(false);
      // Announce only a change this screen saw, not the first read of a note.
      const seen = new Map<string, string>();
      for (const row of rows) {
        if (row.kind !== 'steer_note' || !row.live_state) continue;
        seen.set(row.id, row.live_state);
        const before = liveSeen.current.get(row.id);
        if (before === 'waiting' && row.live_state === 'live') setNotice('The agent has your note.');
        if (before === 'waiting' && row.live_state === 'uncertain') setNotice('The agent may have missed this. It also goes to the next run.');
      }
      liveSeen.current = seen;
      pending = rows.some(row => row.reply_state === 'pending' || row.live_state === 'waiting');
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

  // If the run ends or can no longer read notes while "Now" is chosen, the text stays and the choice falls back to "Next run".
  useEffect(() => {
    if (readNow === 'now' && !canReadNow) {
      const words = running ? "The agent can't read it now. It will go to the next run." : 'The run ended. This will go to the next run.';
      setReadNow('next');
      setFallback(words);
      setNotice(words);
    }
  }, [readNow, canReadNow, running]);
  function change(value: string) {
    setText(value);
    saveFollowup(thread.id, value);
    saveAnswer(thread.id, '');
  }
  async function send() {
    const body = message;
    if (!body || tooLong || tooLarge || threadPending) return;
    if (attempt.current?.text !== body || attempt.current.steerJob !== steerJob) attempt.current = { text: body, key: crypto.randomUUID(), steerJob };
    if (await sendComment(body, attempt.current.key, steerJob)) {
      setReadNow('next');
      setFallback('');
      attempt.current = undefined;
      clearSentNotes(thread.id, going);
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
            {reply ? <><Face className="comment-avatar agent" name={person} agent captioned/>{person}</> : entry.author_kind === 'person' ? <><Face className="comment-avatar" name={person} captioned/>{person}</> :
              <AgentChip name={job?.agent || entry.author_name || 'Any agent'} />}
            {open && <strong>Needs your answer</strong>}
            {entry.kind === 'result' && job?.status === 'failed' && <span className="muted">Reply from a failed run</span>}{time}
          </div>
          {reply && <small className="discussion-delivery">Asked by {entry.requested_by_name || entry.requested_by}</small>}
          {reply && entry.reply_state !== 'done' ?
            <p className="discussion-text muted">{entry.reply_state === 'pending' ? 'Replying…' : `Couldn't reply. Mention ${person} again to retry.`}</p> :
            reply || entry.kind === 'result' ? <div className="task-reply"><Markdown source={entry.body} shift={3} breaks />{job?.reply_truncated && <p className="muted">Reply truncated.</p>}</div> :
            <p className="discussion-text">{mentionText(entry.body, entry.mentions)}</p>}
          {entry.kind === 'steer_note' && !entry.job_id && <small className="discussion-delivery steer-state" data-unsure={entry.live_state === 'uncertain' || undefined}>{steerWords(entry)}</small>}
          {note && <small className="discussion-delivery">{note}</small>}
          {entry.kind === 'comment' && !entry.job_id && (entry.delivery === 'delivered' || waiting) &&
            <small className="discussion-delivery">{waiting ? 'The agent will see this on its next run' : 'Seen by the agent'}</small>}
        </li>;
      })}
    </ol>
    {failed && <p className="muted">Could not refresh comments. Retrying shortly.</p>}
    <form ref={composer} className="comment-composer" aria-label="Post to discussion" onSubmit={event => { event.preventDefault(); void send(); }}>
      <label className="visually-hidden" htmlFor="thread-comment">{answering ? 'Your answer' : 'Add a comment'}</label>
      <CommentField value={text} change={change} choices={choices} answering={answering} pending={threadPending} optional={!!going.length} />
      <button type="submit" className={answering ? undefined : 'secondary'} disabled={threadPending || !message || tooLong || !!tooLarge}>{going.length ? `${action} with ${going.length} ${going.length === 1 ? 'note' : 'notes'}` : action}</button>
      {running && canReadNow && <div className="read-choice">
        <span id="read-choice-label" className="read-choice-label">Agent reads it</span>
        <div role="radiogroup" aria-labelledby="read-choice-label" className="read-choice-options">
          {([['now', 'Now'], ['next', 'Next run']] as const).map(([value, label]) => (
            <label key={value}>
              <input type="radio" name="read-choice" value={value} checked={readNow === value} disabled={threadPending}
                onChange={() => { setReadNow(value); setFallback(''); }} />
              {label}
            </label>
          ))}
        </div>
        {(readNow === 'now' || !fallback) && <p className="muted read-choice-note">{readNow === 'now' ? 'The agent pauses, reads this note and carries on with its work kept.' : 'The agent keeps working and reads this when it next starts.'}</p>}
      </div>}
      {running && !canReadNow && !fallback && <p className="muted read-choice-note">The agent sees this on its next run.</p>}
      {fallback && readNow === 'next' && <p className="muted read-choice-note">{fallback}</p>}
      {!threadReadOnly && <NotesToSend threadID={thread.id} notes={notes} jobs={noteJobs} going={!!going.length} closed={requestStatus(thread).key === 'done'} length={[...message].length} />}
      {(tooLong && !going.length) || tooLarge ? <p className="error">{tooLong && !going.length ? 'Use 4,000 characters or fewer.' : 'This note is too long. Shorten it.'}</p> : kept && text && <p className="draft-kept" role="note">Draft kept</p>}
    </form>
  </>;
}
