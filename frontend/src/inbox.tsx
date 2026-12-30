import { SlidingList } from './sliding';
import { useClockWords } from './card-clock';
import { date, shortAge } from './dates';
import { Face } from './face';
import { useFolderLabel } from './folder-names';
import { Icon, type IconName } from './icons';
import { ListError, LoadingRows, QuietEmpty } from './page';
import { answerPending, personWorking, requestStatus, StateMark } from './status';
import { cardReason, threadLabel, type SelectCard, type Thread } from './thread-card';
import { personTurn, TurnFace } from './turn';

export type Notification = { id: number; thread_id: string; title?: string; status: string; count?: number; created_at: string };

const timed: Record<string, string> = { comment: 'Commented ', assigned: 'Assigned ', needs_answer: 'Asked ' };

// NoticeRow is one ticket's latest notice: read or not, why it is here, the ticket, the agent whose run it is about, who acts next, and when.
function NoticeRow({ item, thread, asked, unread, agent, canAnswer, open }: {
  item: Notification; thread?: Thread; asked: boolean; unread: boolean; agent?: string; canAnswer: boolean; open: SelectCard;
}) {
  const ago = useClockWords(() => shortAge(Date.parse(item.created_at)));
  const folder = useFolderLabel();
  const title = thread ? threadLabel(thread) : item.title || `Ticket from ${date(item.created_at)}`;
  const question = thread ? answerPending(thread) : asked;
  // Someone else's question asks nothing of me, so it does not hide why the notice is here.
  const mustAnswer = question && thread?.mine !== false;
  const answer = canAnswer && mustAnswer && thread && !thread.stopping;
  const comments = !mustAnswer && item.status === 'comment' ? item.count ?? 1 : 0;
  const status = requestStatus(thread ?? (question ? { status: 'needs_answer' } : item));
  // A comment or an assignment does not say who made it, so its row has a mark and no face.
  const event = comments ? { icon: 'reply' as IconName, words: comments > 1 ? `${comments} new comments` : 'New comment', name: ' on ' }
    : !mustAnswer && item.status === 'assigned' ? { icon: 'assign' as IconName, words: 'Assigned to you', name: ': ' } : undefined;
  const words = event?.words ?? status.word;
  // What the row asks for, in the words its card has: the question, why the run failed, or the state.
  const ask = event ? words : question || status.key === 'failed' || (typeof thread?.delivery === 'object' && thread.delivery?.state === 'held') ? (thread ? cardReason(thread) : 'Needs your answer') || words : words;
  const says = ask === words ? undefined : `notice-ask-${item.id}`;
  const action = answer ? 'Answer' : !event && status.key === 'review' && thread?.mine ? 'Review' : 'Open';
  const turn = !event && thread && personTurn(thread);
  const started = thread && personWorking(thread);
  return (
    // The whole row opens the ticket. A click or a key press on the title's button is handled here too.
    <article className="notice-row" data-unread={unread || undefined} data-question={mustAnswer || undefined} onClick={() => open(item.thread_id)}>
      {unread && <span className="notice-unread" role="img" aria-label="Unread" title="Unread"/>}
      <span className="row-mark" data-tone={event ? 'muted' : status.tone} title={words} role={event ? undefined : 'img'} aria-hidden={event ? true : undefined} aria-label={event ? undefined : words}>
        {event ? <Icon name={event.icon}/> : <StateMark state={status.key} still={started}/>}
      </span>
      <button className="notice-title" type="button" aria-label={event ? event.words + event.name + title : title} aria-describedby={says}>
        <span title={title}>{title}</span>
        <span className="notice-ask" data-tone={event ? undefined : status.tone} id={says} title={ask}>{ask}</span>
        {thread?.project && <span className="notice-project">{folder(thread.project).text}</span>}
      </button>
      <button type="button" className="notice-answer secondary" aria-label={`${action}: ${title}`} onClick={(event) => { event.stopPropagation(); open(item.thread_id, answer ? 'answer' : undefined); }}>{action}</button>
      {!event && (agent || turn) && <span className="notice-faces" data-live={status.key === 'working' && !started || undefined}>{agent && <Face name={agent} agent/>}{turn && <TurnFace turn={turn}/>}</span>}
      <time dateTime={item.created_at} title={(timed[item.status] ?? 'Run ended ') + date(item.created_at)}>{ago}</time>
    </article>
  );
}

// InboxList is the newest notice of each ticket, newest first. asked holds the tickets whose last known state is a question.
export function InboxList({ rows, asked, unread, threads, agentOf, error, retry, canAnswer, open }: {
  rows?: Notification[]; asked: (threadID: string) => boolean; unread: (item: Notification) => boolean;
  threads: Thread[]; agentOf: (threadID: string) => string | undefined; error: string; retry: () => void; canAnswer: boolean; open: SelectCard;
}) {
  const groups = { 'Needs you': [] as Notification[], Earlier: [] as Notification[] };
  const byID = new Map(threads.map(thread => [thread.id, thread]));
  for (const item of rows ?? []) {
    const thread = byID.get(item.thread_id);
    const needs = thread ? thread.delivery && typeof thread.delivery === 'object' ? !!personTurn(thread) : thread.mine !== false && ['needs_you', 'review'].includes(requestStatus(thread).key) : asked(item.thread_id);
    groups[needs || item.status === 'assigned' && unread(item) ? 'Needs you' : 'Earlier'].push(item);
  }
  return (
    <div className="notification-list">
      {error && <ListError message={error} retry={retry}/>}
      {!rows ? !error && <LoadingRows/> : rows.length === 0 ? !error && <div className="inbox-clear"><QuietEmpty><p>All caught up</p></QuietEmpty></div>
        : Object.entries(groups).map(([heading, items]) => items.length > 0 && <section key={heading} aria-label={heading}>
          <h2>{heading}</h2><SlidingList as="div" className="notice-stack">{items.map((item) => <NoticeRow key={item.id} item={item} thread={byID.get(item.thread_id)}
          asked={asked(item.thread_id)} unread={unread(item)} agent={agentOf(item.thread_id)} canAnswer={canAnswer} open={open}/>)}</SlidingList></section>)}
    </div>
  );
}
