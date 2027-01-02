import { EarlierProof } from './ticket-steps';
import { DiscussionList } from './discussion-list';
import { narrowDiscussion, shortHeight } from './layout';
import { requestStatus } from './status';
import { ProjectSourceContext } from './project-source';
import { useContext, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { forgetComment, ticketWrites, type CommentDraft, type CommentWrite } from './ticket-writes';
import type { ThreadAssign } from './assignee-picker';
import { Face } from './face';
import { userHref } from './route';
import { updatedAgo } from './dates';
import { PagePicture } from './picture';
import { AgentChip, type Thread } from './thread-card';
import { type DraftLink, oldestFirst, saveOrder, loadFollowup, saveAnswer, saveFollowup } from './draft-storage';
import { FileContributors } from './ticket-asset-lists';
import { ReturnedFiles } from './returned-files';
import { useLinkedAssets } from './asset-data';
import { assetLink, AssetLinks } from './asset-links';
import { ReplyNotes } from './reply-notes';
import { Markdown } from './markdown';
import { SavedMentions, TicketLinks } from './reply-text';
import type { Job } from './request-review';
import { CommentField, mentionsAgent, type Mention } from './mentions';
import { announce, useAnnounce } from './announcer';
import { Icon, type IconName } from './icons';
import { canSendBack, clearSentNotes, messageWithNotes, NotesToSend, useLineNotes } from './line-notes';
import { noteTyping, TicketTyping } from './ticket-presence';
import { discussionRows, earlierRows, filterRows, filters, rowKey, type Entry, type Filter } from './discussion-rows';
import './discussion.css';

export type EntryPage = { steerable_job_id?: string; steerable_now?: boolean; mention_choices?: Mention[]; unavailable_agents?: Mention[]; entries: Entry[]; has_more: boolean; next_cursor: string };
export type DiscussionProps = {
  issueNotice?: string;
  readEntries: (id: string, cursor: string, signal: AbortSignal) => Promise<EntryPage>;
  sendComment: (comment: CommentDraft | CommentWrite) => boolean;
};

// scrollBy uses layout pixels, but the opening sheet slides on phones and scales on desktop.
function rowTop(row: Element) {
  const top = row.getBoundingClientRect().top;
  const sheet = row.closest('.request-peek');
  if (!sheet) return top;
  const { transform } = getComputedStyle(sheet);
  const scale = transform === 'none' ? 1 : new DOMMatrix(transform).m22;
  return (top - sheet.getBoundingClientRect().top) / scale;
}

// ViaByline names a connected agent and the person it acted for.
export function ViaByline({ agent, person }: { agent: string; person?: string }) {
  return <><Face className="comment-avatar agent" name={agent} agent captioned/>{agent}{person && `, for ${person}`}</>;
}

type Props = DiscussionProps & { taskTurn?: boolean; asking?: string; assign: ThreadAssign; heading: React.ReactNode; side: React.ReactNode; todo?: React.ReactNode; actionable?: Job; run?: (job: Job) => React.ReactNode; agent?: string; details: React.ReactNode; answering: boolean; decision?: (tools: { earlier?: () => void; showResult: () => void; pending: string; feedback: { body: string; sent: () => void }; sendBack?: () => void }) => React.ReactNode; thread: Thread; threadJobs: Job[]; threadReadOnly: boolean; threadPending: boolean; noteJobs?: Job[] };

function skippedNote(entry: Entry) {
  const skip = entry.skipped_replies?.[0];
  if (!skip) return null;
  const name = entry.mentions?.find(item => item.kind === 'agent' && item.id === skip.agent)?.name || skip.agent;
  switch (skip.reason) {
    case 'pending': return name + ' is already replying.';
    case 'review_required': return 'Start the latest GitHub issue before asking for a reply.';
    case 'ticket_limit': case 'person_limit': case 'comment_limit': return 'Reply limit reached; try later.';
    case 'not_ready': return name + " can't reply right now.";
    default: return name + " couldn't reply.";
  }
}

// steerWords says what happened to a steer note. Stop instructions keep their own words.
function steerWords(entry: Entry) {
  if (entry.stop) return entry.delivery === 'pending' ? 'Starts when the agent has stopped.' : entry.delivery === 'delivered' ? seenWords : 'Not started. Saved for the next run.';
  switch (entry.live_state) {
    case 'waiting': return waitingWords;
    case 'live': return seenWords;
    case 'uncertain': return entry.delivery === 'delivered' ? 'The agent may have missed this. The next run got it too.' : 'The agent may have missed this. It also goes to the next run.';
  }
  return entry.delivery === 'delivered' ? seenWords : nextRunWords;
}

const seenWords = 'Seen by the agent';
const nextRunWords = 'The agent will see this on its next run';
const waitingWords = 'Waiting for the agent to read this';
// Who has read a comment is a mark beside its time. Anything that did not go as expected stays in words.
const deliveryMarks: Record<string, IconName> = { [seenWords]: 'eye', [nextRunWords]: 'clock', [waitingWords]: 'progress' };
function deliveryWords(entry: Entry, hasAgent: boolean) {
  if (entry.job_id) return undefined;
  if (entry.kind === 'steer_note') return steerWords(entry);
  if (entry.kind !== 'comment') return undefined;
  if (entry.delivery === 'next_run' || (entry.delivery === 'none' && hasAgent)) return nextRunWords;
  return entry.delivery === 'delivered' ? seenWords : undefined;
}

// requestWords is what a request says beyond the ticket's title, which already stands at the top of the page.
function fileJob(entry: Entry) {
  return entry.kind === 'agent_reply' ? entry.id.replace(/^reply:/, '') : entry.job_id;
}

function requestWords(body: string, title: string) {
  const said = body.trim();
  const name = title.trim();
  if (said === name) return '';
  return said.startsWith(name + '\n') ? said.slice(name.length).trim() : body;
}

// The discussion can include a reply even when the run only carries its public fields.
function RunMessage({ ticket, job, agent, publicOnly, entries, verdict }: { ticket: string; verdict?: string; job: Job; agent?: string; publicOnly: boolean; entries: Entry[] }) {
  const result = entries.find(row => row.kind === 'result' && row.job_id === job.id);
  const question = entries.find(row => row.kind === 'question' && row.job_id === job.id);
  const reply = verdict ? verdict === 'good' ? 'Check passed.' : 'Needs changes' : result?.body ?? (publicOnly ? undefined : job.reply);
  const asked = question?.body ?? (publicOnly ? undefined : job.awaiting_answer?.question);
  const author = result ?? question;
  return <>
    <div className="discussion-byline">
      {publicOnly && !author?.author_name ? <><Face name="Run" agent captioned/>Run</> : <AgentChip link={!publicOnly} id={author?.author || job.agent_name} name={author?.author_name || job.agent || agent || 'Any agent'} />}
      {reply && job.status === 'failed' && job.delivery?.state !== 'sending' && <span className="muted">Reply from a failed run</span>}
      <EntryTime created={author?.created_at ?? job.updated_at} />
    </div>
    {reply && <div className="task-reply"><Markdown source={reply} shift={3} breaks />{!publicOnly && job.reply_truncated && <p className="muted">Reply truncated.</p>}</div>}
    {job.proof?.map((file, index) => {
      const src = `/ui/api/v1/threads/${encodeURIComponent(ticket)}/proof/${encodeURIComponent(file.key)}`;
      const label = file.caption || file.name;
      return <div key={file.key} className="task-reply">
        {file.requirement && file.requirement !== job.proof?.[index - 1]?.requirement && <p><strong>{file.requirement}</strong></p>}
        {file.reason ? <p>{file.name}: {file.reason}</p> : file.media_type?.startsWith('image/')
          ? <PagePicture src={src} alt={label} />
          : <p><a href={src} download>{label}</a></p>}
      </div>;
    })}
    {asked && <div className="discussion-text" data-kind="question"><SavedMentions value={question?.mentions}><Markdown source={asked.replaceAll('\u2028', '\n')} shift={3} breaks /></SavedMentions></div>}
  </>;
}

function EntryTime({ created }: { created: string }) {
  const date = new Date(created);
  return <time dateTime={created} title={date.toLocaleString()}>{updatedAgo(date)}</time>;
}

function Sending({ starting }: { starting: boolean }) {
  const [slow, setSlow] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setSlow(true), 1000);
    return () => window.clearTimeout(timer);
  }, []);
  return <span className="muted" data-message="note">{starting && 'Starting…'}{slow && (starting ? ' Sending…' : 'Sending…')}</span>;
}

export function Discussion({ taskTurn, asking, issueNotice, assign, heading, side, todo, actionable, run, agent, details, answering, decision, thread, threadJobs, threadReadOnly, threadPending, noteJobs = [], readEntries, sendComment }: Props) {
  const [entries, setEntries] = useState<Entry[]>();
  const [choices, setChoices] = useState<Mention[]>([]);
  const [unavailable, setUnavailable] = useState<Mention[]>([]);
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  // Back remounts the ticket before its comments arrive. Restore the place once the saved row exists again.
  const back = window.history.state?.discussion?.id === thread.id ? window.history.state.discussion : undefined;
  const [boundary, setBoundary] = useState<string | undefined>(() => back?.boundary);
  const [expanded, setExpanded] = useState(() => !!back?.expanded);
  const [oldest, setOldest] = useState<boolean>(() => back?.oldest ?? oldestFirst());
  const [selected, setSelected] = useState<Filter>(() => back?.filter ?? 'All');
  useLayoutEffect(() => {
    const saved = window.history.state?.discussion;
    if (!entries || !saved || saved.id !== thread.id) return;
    const row = document.querySelector('.ticket-discussion > [data-row="' + CSS.escape(saved.row) + '"]');
    if (row) {
      const link = row.querySelectorAll('a')[saved.index];
      if (link?.hash === saved.hash) link.focus({ preventScroll: true });
      (row.closest('.request-peek') ?? window).scrollBy(0, rowTop(row) - saved.top);
    }
    window.history.replaceState({ ...window.history.state, discussion: undefined }, '');
  }, [entries, thread.id]);
  useAnnounce(failed ? 'Could not refresh comments.' : '');
  const [{ text, links }, setDraft] = useState(() => loadFollowup(thread.id));
  const [kept] = useState(!!text);
  const [steerable, setSteerable] = useState<string>();
  const [steerableNow, setSteerableNow] = useState(false);
  const [readNow, setReadNow] = useState<'now' | 'next'>('next');
  const [fallback, setFallback] = useState('');
  const liveSeen = useRef(new Map<string, string>());
  const writes = useSyncExternalStore(ticketWrites.subscribe, ticketWrites.snapshot);
  const composer = useRef<HTMLFormElement>(null);
  const latest = threadJobs.at(-1);
  const earlierResult = actionable && actionable !== latest ? actionable : undefined;
  const target = useRef<HTMLLIElement>(null);
  const [jump, setJump] = useState(false);
  useLayoutEffect(() => {
    if (!jump) return;
    // A change to notes stands below the agent's reply.
    const place = target.current?.querySelector<HTMLElement>('.review') ?? target.current;
    place?.focus({ preventScroll: true });
    place?.scrollIntoView({ block: 'start' });
    setJump(false);
  }, [jump]);
  function showResult() {
    setSelected('All');
    setBoundary(undefined);
    setJump(true);
  }
  const submitter = !threadReadOnly && thread.mine !== false && requestStatus(thread).key !== 'done';
  const running = submitter && threadJobs.some(job => job.id === steerable && job.status === 'running') ? steerable : undefined;
  // Only "Interrupt" sends a steer note. "Later" is an ordinary comment, which the next run reads.
  const canReadNow = !!running && steerableNow;
  const steerJob = canReadNow && readNow === 'now' ? running : undefined;
  const linked = links.reduceRight((body, link) => body.slice(0, link.at) + assetLink(link) + body.slice(link.at + link.title.length + 1), text);
  const eligible = canSendBack(thread, threadJobs, threadReadOnly);
  // A running job can finish before the server receives an ordinary comment.
  const ordinary = !answering && !steerJob;
  const replyOnly = ordinary && mentionsAgent(linked, [...choices, ...unavailable]);
  const canStart = !taskTurn && eligible && !replyOnly;
  const hasAgent = thread.step_turn ? thread.step_turn === 'agent' : !!(thread.agent || thread.assigned_agent || latest?.agent);
  // Keep focus in the field when a question is settled.
  const held = composer.current?.contains(document.activeElement) ? document.activeElement as HTMLElement : undefined;
  useLayoutEffect(() => {
    if (held?.isConnected && document.activeElement === document.body) held.focus({ preventScroll: true });
  }, [answering, held]);
  const action = steerJob ? 'Send now' : answering ? 'Answer' : canStart ? 'Send back' : 'Comment';
  // Notes on lines go only with Send back, together with the typed text as one message.
  const notes = useLineNotes(thread.id);
  const going = canStart ? notes : [];
  const message = messageWithNotes(linked, going, noteJobs);
  const feedback = {
    body: thread.review?.send_back ? messageWithNotes(linked, notes, noteJobs) : '',
    sent() {
      clearSentNotes(thread.id, notes);
      if (loadFollowup(thread.id).text === text) change('');
      if (selected === 'Results') { setSelected('All'); setBoundary(undefined); }
    },
  };
  const tooLong = [...message].length > 4000;
  const tooLarge = steerJob && new TextEncoder().encode(message).length > 8192;
  const ready = !threadPending && !(ordinary && !entries && linked.includes('@')) && !!message && !tooLong && !tooLarge;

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
          setUnavailable(page.unavailable_agents ?? []);
          setSteerable(page.steerable_job_id);
          setSteerableNow(!!page.steerable_now);
        }
        rows.push(...page.entries);
        cursor = page.has_more ? page.next_cursor : '';
      } while (cursor && !controller.signal.aborted);
      if (controller.signal.aborted) return;
      // A poll can beat the POST response, or be the only confirmation after a lost response.
      for (const write of ticketWrites.snapshot()) {
        if (write.id !== thread.id || !('key' in write)) continue;
        if (!rows.some(entry => entry.client_id === write.key || entry.id === write.saved?.id)) continue;
        if (!write.saved && !write.reason) announce(write.steerJob ? 'Note saved.' : 'Comment added.');
        forgetComment(write);
      }
      setEntries(rows);
      setFailed(false);
      // Announce only a change this screen saw, not the first read of a note.
      const seen = new Map<string, string>();
      for (const row of rows) {
        if (row.kind !== 'steer_note' || !row.live_state) continue;
        seen.set(row.id, row.live_state);
        const before = liveSeen.current.get(row.id);
        if (before === 'waiting' && row.live_state === 'live') announce('The agent has your note.');
        if (before === 'waiting' && row.live_state === 'uncertain') announce('The agent may have missed this. It also goes to the next run.');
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
  }, [thread.id, threadJobs, readEntries, retry]);

  useEffect(() => {
    const viewport = window.visualViewport;
    const surface = composer.current?.closest<HTMLElement>('.request-peek, .ticket-page');
    if (!viewport || !surface) return;
    const sheet = surface.matches('.request-peek');
    const fit = () => {
      // A software keyboard can shrink only the visible viewport, leaving media queries unchanged.
      const covered = Math.max(0, window.innerHeight - viewport.height - viewport.offsetTop);
      surface.toggleAttribute('data-short', viewport.height < shortHeight);
      surface.style.setProperty('--visible-height', viewport.height + 'px');
      if (sheet) {
        const fitSheet = covered > 0 || window.matchMedia(narrowDiscussion).matches;
        surface.style.height = fitSheet ? viewport.height + 'px' : '';
        surface.style.top = fitSheet ? viewport.offsetTop + 'px' : '';
      } else {
        surface.style.setProperty('--covered-bottom', covered + 'px');
        surface.style.paddingBottom = covered ? covered + 'px' : '';
      }
    };
    const resize = () => {
      fit();
      const field = document.activeElement;
      if (field instanceof HTMLTextAreaElement && surface.contains(field)) {
        field.scrollIntoView({ block: 'nearest' });
        // The decision row stands on the keyboard. A field in the column beside it is not covered.
        const box = field.getBoundingClientRect();
        const row = surface.querySelector('.ticket-choice')?.getBoundingClientRect();
        const end = Math.min(viewport.offsetTop + viewport.height, row && row.left < box.right && row.right > box.left ? row.top : Infinity);
        if (!sheet && box.bottom > end) window.scrollBy(0, box.bottom - end + 8);
      }
    };
    fit();
    viewport.addEventListener('resize', resize);
    viewport.addEventListener('scroll', fit);
    return () => {
      viewport.removeEventListener('resize', resize);
      viewport.removeEventListener('scroll', fit);
      surface.removeAttribute('data-short');
      surface.style.removeProperty('--visible-height');
      surface.style.removeProperty('--covered-bottom');
      surface.style.height = surface.style.top = surface.style.paddingBottom = '';
    };
  }, []);

  // If the run ends or can no longer read notes while "Interrupt" is chosen, the text stays and the choice falls back to "Later".
  useEffect(() => {
    if (readNow === 'now' && !canReadNow) {
      const words = running ? "The agent can't read it now. It will read it later." : 'The run ended. This will go to the next run.';
      setReadNow('next');
      setFallback(words);
      announce(words);
    }
  }, [readNow, canReadNow, running]);
  function change(value: string, picks: DraftLink[] = []) {
    setDraft({ text: value, links: picks });
    noteTyping(value);
    saveFollowup(thread.id, value, picks);
    saveAnswer(thread.id, '');
  }
  function send() {
    if (!ready) return;
    const starting = !ordinary || canStart || replyOnly || (!!thread.github_issue && submitter && thread.step_turn !== 'person' && thread.step_turn !== 'nobody' && (!!threadJobs.length || !!thread.assigned_agent));
    if (!sendComment({ body: message, starting, replyOnly, steerJob, noteCount: going.length })) return;
    if (selected === 'Results') { setSelected('All'); setBoundary(undefined); }
    setReadNow('next');
    setFallback('');
    clearSentNotes(thread.id, going);
    change('');
  }

  const rows = [...(entries ?? [])];
  const local: CommentWrite[] = [];
  for (const write of writes) {
    if (write.id !== thread.id || !('key' in write) || write.author !== (assign.self ?? '')) continue;
    if (write.saved) {
      // An older server may have returned this entry without a client ID before the retry.
      if (!rows.some(entry => entry.id === write.saved?.id)) rows.push(write.saved);
    } else local.push(write);
  }
  // Only confirmed entries have server times. Keep the timeline's order for ties.
  if (rows.length > (entries?.length ?? 0)) rows.sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at));
  const firstJob = threadJobs[0];
  const project = thread.project ?? firstJob?.specification?.repository ?? '';
  const needsFiles = (body = '') => body.includes('pages/') || /!\[[^\]\n]*\]\((?!#asset\/|https?:)/i.test(body);
  const noteReplies = [
    ...(needsFiles(thread.task) || needsFiles(firstJob?.specification?.task) ? [thread.id] : []),
    ...rows.filter(row => needsFiles(row.body)).map(row => row.id),
    ...threadJobs.filter(job => needsFiles(job.reply)).map(job => job.id),
  ];
  const initial = rows.find(entry => entry.kind === 'request' && (!entry.job_id || entry.job_id === firstJob?.id));
  const author = firstJob?.submitter_name || firstJob?.submitted_by;
  const request: Entry | undefined = initial ?? (thread.via || (!threadReadOnly && author) ? {
    id: 'origin', kind: 'request', job_id: firstJob?.id, author: author || '', author_kind: 'person', created_at: thread.created_at,
    body: threadReadOnly ? '' : thread.task || firstJob?.specification?.task || '',
  } : undefined);
  const question = answering && latest && <div className="discussion-question">
    <RunMessage ticket={thread.id} job={latest} verdict={thread.steps?.find(step => step.job_id === latest.id)?.report?.answer} entries={rows} agent={agent} publicOnly={false} />
    <ReturnedFiles rows={thread.assets} job={latest.id}/>
    {run?.(latest)}
  </div>;
  // The first run of a ticket a connected agent filed starts with the agent's words, whoever started the run.
  const filed = (entry: Entry) => !!thread.via && entry.kind === 'request' && entry.job_id === threadJobs[0]?.id;
  const jobs = new Map(threadJobs.map(job => [job.id, job]));
  const { rows: timeline, placed } = discussionRows({ entries: rows, runs: threadJobs, assets: thread.assets, request, answering, readOnly: threadReadOnly, actionable });
  // Append after placing runs, even if the first discussion read is still pending.
  const sending = new Map<Entry, CommentWrite>();
  for (const write of local) {
    const entry: Entry = {
      id: write.key, client_id: write.key, kind: write.steerJob ? 'steer_note' : 'comment',
      author_kind: 'person', author: write.author, author_name: assign.people.find(person => person.id === write.author)?.name || 'You',
      body: write.body, created_at: thread.created_at, mentions: choices,
    };
    rows.push(entry);
    timeline.push(entry);
    sending.set(entry, write);
  }
  function runRow(job: Job) {
    const step = thread.steps?.find(step => step.job_id === job.id);
    const liveStep = (job.status === 'running' || job.status === 'queued') && step;
    const empty = (liveStep || taskTurn && (job.status === 'running' || job.status === 'queued')) && !job.reply?.trim() && !job.awaiting_answer && !rows.some(row => row.job_id === job.id && (row.kind === 'result' || row.kind === 'question') && row.body.trim());
    const content = run?.(job);
    if (empty && !content) return null;
    const classes = threadReadOnly ? ' thread-job teammate-job' : content ? ' thread-job current-attempt' : '';
    return <li key={rowKey(job)} id={job === earlierResult ? 'earlier-result' : undefined} ref={job === actionable ? target : undefined} tabIndex={job === earlierResult ? -1 : undefined} data-row={rowKey(job)} className={'thread-block' + classes} data-kind="result" data-status={job.status}>
      {!empty && <RunMessage ticket={thread.id} job={job} verdict={step?.report?.answer} entries={rows} publicOnly={threadReadOnly} agent={job === latest ? agent : undefined}/>}
      {step && <EarlierProof thread={thread} step={step}/>}
      <ReturnedFiles rows={thread.assets} job={job.id}/>
      {content}
    </li>;
  }
  const { messages, mixed, filter, history } = filterRows(timeline, selected);
  useEffect(() => {
    if (entries && selected !== filter) {
      setBoundary(undefined);
      setSelected(filter);
      announce('All');
    }
  }, [entries, selected, filter]);
  const lastStep = thread.steps?.at(-1);
  const priorCheck = lastStep?.report && lastStep.round > 1 ? thread.steps?.at(-3) : undefined;
  const foldRound = priorCheck && !sending.size ? history.findIndex(row => !('kind' in row) && row.id === priorCheck.job_id) + 1 : 0;
  const earlier = Math.max(foldRound, earlierRows(history, { placed, readOnly: threadReadOnly, actionable, boundary, firstUnsent: sending.keys().next().value }));
  function messageRow(entry: Entry, content?: React.ReactNode) {
    const person = entry.author_name || entry.author;
    const write = sending.get(entry);
    const comment = write?.reason && `comment ${write.sequence}: ${write.body.length > 60 ? write.body.slice(0, 60) + '…' : write.body}`;
    const time = !write ? <EntryTime created={entry.created_at} /> : write.reason ?
      <span className="comment-refused" data-message="error">Not sent</span> : <Sending starting={write.starting}/>;
    if (entry.kind === 'status') return <li key={rowKey(entry)} data-row={rowKey(entry)} className="discussion-event">{entry.body}{time}</li>;
    const reply = entry.kind === 'agent_reply';
    const note = skippedNote(entry);
    const job = entry.job_id ? jobs.get(entry.job_id) : undefined;
    const delivery = !write && deliveryWords(entry, hasAgent);
    const steer = entry.kind === 'steer_note' ? ' steer-state' : '';
    const mark = delivery && deliveryMarks[delivery];
    const body = entry.kind === 'request' ? requestWords(entry.body, thread.title ?? '') : entry.body;
    // A hand-off can repeat just the title. The first request stays: it names who made the ticket and can hold its buttons. Files and pictures are Markdown in the remaining body.
    if (entry.kind === 'request' && entry.id !== request?.id && !body.trim()) return null;
    const byline = reply ? <><Face className="comment-avatar agent" name={person} agent captioned/>{person}</> :
      entry.author_kind === 'person' ? <><Face className="comment-avatar" name={person} captioned/>{person}</> :
      <AgentChip name={job?.agent || entry.author_name || 'Any agent'} />;
    return <li key={content ? 'todo' : rowKey(entry)} data-row={rowKey(entry)} className="thread-block" data-kind={entry.kind} data-send={write && (write.reason ? 'failed' : 'pending')}>
      <div className="discussion-byline">
        {entry.via ? <ViaByline agent={entry.via} person={person}/> : filed(entry) ? <ViaByline agent={thread.via!} person={thread.via_for}/> :
          entry.author && entry.author !== 'automatic' && entry.id !== 'origin' ? <a href={userHref(entry.author_kind, entry.author)}>{byline}</a> : byline}
        {entry.kind === 'result' && job?.status === 'failed' && job.delivery?.state !== 'sending' && <span className="muted">Reply from a failed run</span>}{time}
        {mark && <span className={'delivery-mark' + steer} role="img" aria-label={delivery} title={delivery}><Icon name={mark}/></span>}
      </div>
      {reply && <small className="discussion-delivery reply-to"><Icon name="reply"/><span className="visually-hidden">Reply to </span>{entry.requested_by_name || entry.requested_by}</small>}
      {reply && entry.reply_state !== 'done' ?
        <p className="discussion-text muted">{entry.reply_state === 'pending' ? 'Replying…' : `Couldn't reply. Mention ${person} again to retry.`}</p> :
        reply || entry.kind === 'result' ? <div className="task-reply"><Markdown source={entry.body} shift={3} breaks />{job?.reply_truncated && <p className="muted">Reply truncated.</p>}</div> :
        body && <div className="discussion-text"><SavedMentions value={entry.mentions}><Markdown source={body} shift={3} breaks /></SavedMentions></div>}
      {(reply || entry.kind === 'result') && <ReturnedFiles rows={thread.assets} job={fileJob(entry)}/>}
      {delivery && !mark && <small className={'discussion-delivery' + steer} data-unsure={entry.live_state === 'uncertain' || undefined}>{delivery}</small>}
      {write?.reason && <div className="comment-retry">
        <span className="muted">{write.reason}</span>
        <button type="button" className="quiet" aria-label={`Discard ${comment}`} onClick={() => { forgetComment(write); composer.current?.querySelector('textarea')?.focus(); }}>Discard</button>
        <button type="button" className="secondary" aria-label={`Try again, ${comment}`} disabled={threadPending} onClick={() => {
          if (sendComment(write)) composer.current?.querySelector('textarea')?.focus();
        }}>Try again</button>
      </div>}
      {note && <small className="discussion-delivery">{note}</small>}
      {content}
    </li>;
  }
  const start = expanded ? 0 : earlier;
  const firstKey = !expanded && history[start] ? rowKey(history[start]) : undefined;
  const visible = history.slice(start).map(entry => 'kind' in entry ? messageRow(entry) : runRow(entry)).filter(row => row !== null);
  if (earlier > 0) visible.unshift(<li key="fold" className="discussion-history">
    <button type="button" className="quiet" aria-expanded={expanded} onClick={() => { setBoundary(undefined); setExpanded(!expanded); }}>
      {expanded ? 'Show recent' : `Show ${earlier} earlier`}
    </button>
  </li>);
  if (!oldest) visible.reverse();
  const list = <DiscussionList assets={thread.assets} rows={visible} ready={!!entries} view={[oldest, filter, expanded].join(':')}
    onReading={reading => setBoundary(reading ? firstKey : undefined)} onClickCapture={event => {
    const link = event.target instanceof Element && event.target.closest('a');
    if (!link || !/^#(users|agents)\//.test(link.hash)) return;
    const row = link.closest<HTMLElement>('[data-row]');
    if (!row) return;
    const index = Array.from(row.querySelectorAll('a')).indexOf(link);
    const top = rowTop(row);
    const discussion = { id: thread.id, expanded, oldest, filter, boundary: firstKey, row: row.dataset.row, index, top, hash: link.hash };
    window.history.replaceState({ ...window.history.state, discussion }, '');
  }}/>;
  const readNote = readNow === 'now' ? 'The agent pauses, reads this note and carries on with its work kept.' : 'The agent keeps working and reads this when it next starts.';
  const prompt = taskTurn && answering ? 'Your answer' : canStart && latest?.status === 'failed' ? 'Send back to the agent' : 'Add a comment';
  const noteCount = going.length ? `${going.length} ${going.length === 1 ? 'note' : 'notes'}` : '';
  const pending = [text.trim() && 'Draft', noteCount].filter(Boolean).join(' + ');
  function sendBack() {
    if (ready) void send();
    else composer.current?.querySelector('textarea')?.focus();
  }
  const form = <form key="composer" ref={composer} className="comment-composer" data-answering={answering || undefined} data-notes={!!going.length || undefined} aria-label="Post to discussion" onSubmit={event => { event.preventDefault(); void send(); }}>
    <TicketTyping id={thread.id} />
    <label className="visually-hidden" htmlFor="thread-comment">{answering ? 'Your answer' : prompt}</label>
    <CommentField placeholder={answering && !taskTurn ? undefined : prompt} project={project} links={links} value={text} change={change} choices={choices} pending={threadPending} ready={ready} optional={!!going.length} />
    {answering && !taskTurn || (decision && !thread.steps?.length && !going.length && !replyOnly)
      ? <button type="submit" className="answer-button" aria-label={answering ? action : 'Send changes'} title={action} disabled={!ready}><Icon name="send"/></button>
      : <button type="submit" className="secondary" disabled={!ready}>{going.length ? `${action} with ${noteCount}` : action}</button>}
    {running && canReadNow && <div className="read-choice">
      <div role="radiogroup" aria-label="When the agent reads it" aria-describedby="read-choice-note" title={readNote} className="segments read-choice-options">
        {([['now', 'Interrupt'], ['next', 'Later']] as const).map(([value, label]) => (
          <label key={value}>
            <input type="radio" name="read-choice" value={value} checked={readNow === value} disabled={threadPending}
              onChange={() => { setReadNow(value); setFallback(''); }} />
            {label}
          </label>
        ))}
      </div>
      <span id="read-choice-note" className="visually-hidden">{readNote}</span>
    </div>}
    {running && !canReadNow && !fallback && <p className="muted read-choice-note">The agent reads this later</p>}
    {fallback && readNow === 'next' && <p className="muted read-choice-note">{fallback}</p>}
    {!threadReadOnly && <NotesToSend threadID={thread.id} notes={notes} jobs={noteJobs} going={!!going.length || !!thread.review?.send_back} closed={requestStatus(thread).key === 'done'} length={[...feedback.body || message].length} />}
    {(tooLong && !going.length) || tooLarge ? <p className="error">{tooLong && !going.length ? 'Use 4,000 characters or fewer.' : 'This note is too long. Shorten it.'}</p> : kept && text && <p className="draft-kept" role="note">Draft kept</p>}
  </form>;

  const composerBlock = <div key="composer" className={answering ? 'thread-block answer-block' : 'composer-slot'}>
    {question}
    {form}
  </div>;
  const assets = useLinkedAssets([thread.task, request?.body, ...rows.map(row => row.body), ...threadJobs.map(job => job.reply)].join('\n'));
  // The file list identifies the run, but only the discussion names the agent who replied.
  const contributors = new Map<string, string>();
  for (const job of threadJobs) if (job.agent) contributors.set(job.id, job.agent);
  for (const entry of rows) {
    if (entry.kind !== 'agent_reply' && entry.kind !== 'result') continue;
    const id = fileJob(entry);
    if (id) contributors.set(id, entry.author_name || entry.author);
  }
  const pull = thread.pull_request ?? firstJob?.pull_request;
  const source = useContext(ProjectSourceContext);
  const repository = source?.githubRepositories.get(project);
  const url = repository ? 'https://github.com/' + repository : source?.linkURLs[project];
  const repo = /^https:\/\/github\.com\/[\w.-]+\/[\w.-]+(?=\/pull\/\d+)/.exec(pull?.url ?? '')?.[0]
    ?? /^(https:\/\/github\.com\/[\w.-]+\/[\w.-]+?)(?:\.git)?\/?$/i.exec(url ?? '')?.[1];
  const orderLabel = oldest ? 'Oldest first. Switch to newest first' : 'Newest first. Switch to oldest first';
  const showRequest = request && (thread.via || request.via || requestWords(request.body, thread.title ?? ''));
  return <AssetLinks value={assets}><TicketLinks value={{ repo }}><ReplyNotes project={project} replies={noteReplies}><div className="ticket-body">
    {heading}
    {(thread.github_issue || showRequest || todo) && <ol className="ticket-story">
      {thread.github_issue && <li className="thread-block issue-report" tabIndex={-1}>
        {issueNotice ? <span className="muted" data-message="note">{issueNotice}</span> : !thread.github_issue.version ? <strong>Last saved report. Read the full issue on GitHub.</strong> : thread.github_issue.changed && <span className="muted">Issue changed</span>}
        <Markdown source={thread.github_issue.body} shift={3} breaks/>
        <a href={thread.github_issue.url} target="_blank" rel="noopener noreferrer">Edit on GitHub</a>
      </li>}
      {thread.github_issue && !todo ? null : request ? messageRow(todo ? { ...request, body: '' } : request, todo) : <li key="todo" className="thread-block" data-kind="request">{todo}</li>}
      {taskTurn && answering && <li>{asking && <p className="muted">{asking}</p>}{composerBlock}</li>}
    </ol>}
    <FileContributors value={contributors}>{side}</FileContributors>
    <div className="ticket-talk">
      {threadReadOnly && <p className="teammate-callout" role="note"><strong>Read only.</strong> You can comment, but only the submitter can send work back.</p>}
      {!(taskTurn && answering) && composerBlock}
      {messages >= 2 && <div className="discussion-tools" onMouseDown={event => {
        if (composer.current?.contains(document.activeElement)) event.preventDefault();
      }}>
        {mixed && <div className="segments" role="group" aria-label="Filter discussion">
          {filters.map(kind => <button key={kind} type="button" aria-pressed={filter === kind} onClick={() => {
            if (kind !== filter) { setBoundary(undefined); setSelected(kind); announce(kind); }
          }}>{kind}</button>)}
        </div>}
        <button type="button" className="quiet" aria-label={orderLabel} title={orderLabel} onClick={() => {
          setBoundary(undefined);
          setOldest(!oldest);
          saveOrder(!oldest);
          announce(oldest ? 'Newest first' : 'Oldest first');
        }}>{oldest ? 'Oldest first' : 'Newest first'}</button>
      </div>}
      {list}
      {failed && <div className="discussion-error">Could not refresh comments.
        <button type="button" className="secondary" onClick={() => { setFailed(false); setRetry(retry + 1); }}>Retry</button>
      </div>}
      {details}
    </div>
  </div>{decision?.({ earlier: earlierResult ? showResult : undefined, showResult, pending, feedback, sendBack: canStart ? sendBack : undefined })}</ReplyNotes></TicketLinks></AssetLinks>;
}
