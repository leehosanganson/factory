import { useChangeRequest } from './change-request';
import { Details } from './details';
import { FolderName, useFolderLabel } from './folder-names';
import { Face } from './face';
import { Icon, IconButton, IconLink } from './icons';
import { Fragment, useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { requestStatus, statuses, type RequestFields, type Status, type StatusKey } from './status';
import { threadLabel } from './thread-card';
import { personTurn, TurnFace } from './turn';
import { notebookPageHref, notebookResultHref } from './notebook-links';
import { announce, useAnnounce } from './announcer';
import { ListError, LoadingRows, Page, QuietEmpty } from './page';
import { MenuButton } from './layer';
import { useNarrowScreen } from './phone-fold';
import { phoneLayout } from './app-shell';
import { leftNoteSaved } from './live/leaving';

// DigestItem is one request in the server's weekly digest. Title, project, pull_request, notebook and review_job_id appear only for the signed-in owner.
// A hand-off to a notebook has notebook set instead of project, and review_job_id when its changes wait for the operator's review.
// can_open says the reader may open the request; an older server leaves it out, and the title stays text.
// Owner fields are the request's owner label, shown to the same viewers the board shows it to; an unassigned request has none.
// mine is true for a request the reader sent or is assigned, and left out otherwise.
export type DigestItem = RequestFields & { id: string; mine?: boolean; created_at: string; finished_at?: string; title?: string; can_open?: boolean; project?: string; needs_answer?: boolean; pull_request?: { url: string; number: number }; notebook?: string; review_job_id?: string; owner?: string; owner_name?: string; owner_mine?: boolean };
// DigestReminder is a dated line from a notebook page. Overdue is true when its date is before the viewed week, which is the current week.
export type DigestReminder = { notebook: string; notebook_title: string; page: string; page_title: string; line: number; text: string; date: string; time?: string; overdue?: boolean };
export type Digest = {
  truncated: boolean;
  week_start: string;
  week_end: string;
  previous_week_start: string;
  next_week_start: string;
  current_week_start: string;
  timezone: string;
  counts: { review?: number; stopped?: number; finished: number; needs_attention: number; in_progress: number; waiting: number };
  finished: DigestItem[];
  review?: DigestItem[];
  stopped?: DigestItem[];
  needs_attention: DigestItem[];
  in_progress: DigestItem[];
  waiting: DigestItem[];
  due_goals?: { id: string; name: string; due_date: string; overdue: boolean }[];
  reminders?: DigestReminder[];
  reminders_truncated?: boolean;
  // The answer did not wait for the notebooks, so the dated lines and the review links are still to come.
  notebooks_skipped?: boolean;
};

// dayFrom reads a YYYY-MM-DD week day as a local calendar day, so the label matches the viewer's zone.
function dayFrom(value: string) {
  const [year, month, day] = value.split('-').map(Number);
  return new Date(year, month - 1, day);
}

// reminderDay names a reminder's date as "Fri 18 Dec", whatever the viewer's language.
function reminderDay(value: string) {
  return dayFrom(value).toLocaleDateString('en-GB', { weekday: 'short', day: 'numeric', month: 'short' });
}

// lastDates holds the days of a week's dated lines when they were last read, so the rows that wait for them again take the same room.
const lastDates = new Map<string, string[]>();

// forgetDatedLines runs on sign-out, because the next person may open other notebooks.
export function forgetDatedLines() {
  lastDates.clear();
}

// waitingItems are the rows that keep the place of dated lines which are still to come. On a first visit their number is a guess.
function waitingItems(digest: Digest) {
  const dates = lastDates.get(digest.week_start) ?? [digest.week_start, digest.week_start];
  return dates.map((date, index) => ({ key: `waiting-${index}`, date, waiting: true as const }));
}

function comingItems(digest: Digest) {
  const notes = (digest.reminders ?? []).map((note) => ({
    key: [note.notebook, note.page, note.line].join('/'), title: note.text, date: note.date, when: reminderWhen(note),
    source: note.notebook_title + ', ' + note.page_title, overdue: note.overdue, href: notebookPageHref(note.notebook, note.page), goal: false,
  }));
  const goals = (digest.due_goals ?? []).map((goal) => ({
    key: goal.id, title: goal.name, date: goal.due_date, when: reminderDay(goal.due_date),
    source: 'Goal', overdue: goal.overdue, href: '#goal/' + encodeURIComponent(goal.id), goal: true,
  }));
  return [...notes, ...goals].sort((a, b) => a.date.localeCompare(b.date));
}

// reminderWhen is a reminder's day, with its time when the line has one: "Fri 18 Dec, 14:30".
function reminderWhen(reminder: DigestReminder) {
  return reminder.time ? `${reminderDay(reminder.date)}, ${reminder.time}` : reminderDay(reminder.date);
}

const dayWords: Intl.DateTimeFormatOptions = { day: 'numeric', month: 'short', year: 'numeric' };

// finishedWords formats a finish time as a day in the viewer's own zone.
function finishedWords(value: string) {
  return new Date(value).toLocaleDateString(undefined, dayWords);
}

// weekLabel names the week as "Mon 7 Dec 2026 to Sun 13 Dec 2026"; the server's week_end is exclusive, so the last day is the day before it.
export function weekLabel(digest: Pick<Digest, 'week_start' | 'week_end'>, compact = false) {
  const first = dayFrom(digest.week_start);
  const end = dayFrom(digest.week_end);
  const last = new Date(end.getFullYear(), end.getMonth(), end.getDate() - 1);
  if (compact) return new Intl.DateTimeFormat(undefined, dayWords).formatRange(first, last);
  return `${first.toLocaleDateString(undefined, { weekday: 'short', ...dayWords })} to ${last.toLocaleDateString(undefined, { weekday: 'short', ...dayWords })}`;
}

type Lane = keyof Digest['counts'];
// lanes is the one order of the groups, the counts and the copied text: what needs the reader first, finished work last.
// Each has its count words, its heading and the status its heading already says.
const lanes: [key: Lane, label: string, heading: string, status: StatusKey][] = [
  ['needs_attention', 'need attention', 'Needs attention', 'needs_you'],
  ['review', statuses.review.word.toLowerCase(), statuses.review.word, 'review'],
  ['in_progress', 'in progress', 'In progress', 'working'],
  ['waiting', 'waiting to start', 'Waiting to start', 'queued'],
  ['stopped', statuses.stopped.word.toLowerCase(), statuses.stopped.word, 'stopped'],
  ['finished', 'finished', 'Finished', 'done'],
];

// itemStatus is the word for a request's state, the tone it has on every other screen, and whether the word says more than the heading of its own group.
// An older server sends no state, so the group says what the row alone cannot. mine is true when a question waits for the
// reader; the copied text leaves it out, because other people read it.
function itemStatus(item: DigestItem, laneStatus: StatusKey, mine = false) {
  const status = requestStatus(item).key;
  if (item.needs_answer) return { word: mine ? 'Needs your answer' : 'Waiting for an answer', tone: statuses.needs_you.tone, saysMore: true };
  if (item.stopping) return { word: 'Stopping', tone: statuses.stopped.tone, saysMore: true };
  const key = item.state || status === 'failed' ? status : laneStatus;
  return { word: statuses[key].word, tone: statuses[key].tone, saysMore: key !== laneStatus };
}

// weekPhrase is how the page refers to the viewed week in sentences: "this week" or "that week".
function weekPhrase(digest: Digest) {
  return digest.week_start === digest.current_week_start ? 'this week' : 'that week';
}

// Older servers report only four groups.
function countedLanes(counts: Digest['counts']) {
  return lanes.filter(([key]) => counts[key] !== undefined);
}

function laneCount(key: string, label: string, count: number) {
  return `${count} ${key === 'needs_attention' && count === 1 ? 'needs attention' : label}`;
}

export function countSentence(counts: Digest['counts']) {
  return countedLanes(counts).map(([key, label]) => laneCount(key, label, counts[key] ?? 0)).join(', ');
}

const truncatedNote = 'Only the most recent tickets were checked, so older ones may be missing from this week.';
const remindersTruncatedNote = 'More dated notes exist than this list shows.';

// ownerSuffix adds "Owner: <name>" to a line of the copy text, and nothing for an unassigned request.
function ownerSuffix(item: DigestItem) {
  return item.owner ? ` · Owner: ${item.owner_name || item.owner}` : '';
}

// digestText is the plain-text summary for "Copy as text", with titles and pull request links, for chat or email.
// It has the groups and order the page shows, by state or by owner.
export function digestText(digest: Digest, cr: ReturnType<typeof useChangeRequest>, byOwner: boolean, folderLabel: ReturnType<typeof useFolderLabel>) {
  const phrase = weekPhrase(digest);
  const lines = [`Factory: what got done, ${weekLabel(digest)}`, countSentence(digest.counts), ''];
  if (digest.truncated) lines.push(truncatedNote, '');
  const comingUp = () => {
    const items = comingItems(digest);
    if (!items.length) return;
    lines.push('Coming up');
    for (const reminder of items) {
      const overdue = reminder.overdue ? ` · Overdue since ${reminderDay(reminder.date)}` : '';
      lines.push(`- ${reminder.title} · ${reminder.when} · ${reminder.source}${overdue}`);
    }
    if (digest.reminders_truncated) lines.push(remindersTruncatedNote);
    lines.push('');
  };
  const result = (item: DigestItem, laneStatus: StatusKey) => {
    const parts = [threadLabel(item)];
    const status = itemStatus(item, laneStatus);
    if (byOwner || status.saysMore) parts.push(status.word);
    if (item.notebook) parts.push(`notes in ${folderLabel(item.notebook).text}`);
    else if (item.project) parts.push(`project ${folderLabel(item.project).text}`);
    if (item.review_job_id && laneStatus !== 'review') parts.push('waiting for your review');
    if (item.finished_at) parts.push(`finished ${finishedWords(item.finished_at)}`);
    if (item.pull_request) parts.push(`${cr.label(item.pull_request.number)} ${item.pull_request.url}`);
    return parts.join(' · ') + (byOwner ? '' : ownerSuffix(item));
  };
  if (byOwner) {
    for (const group of digestOwnerGroups(digest)) lines.push(group.name, ...group.entries.map(({ item, laneStatus }) => `- ${result(item, laneStatus)}`), '');
    comingUp();
    return lines.join('\n').trimEnd() + '\n';
  }
  for (const [key, , heading, status] of lanes) {
    // Dated notes follow the work that needs the reader.
    if (key === 'in_progress') comingUp();
    const items = digest[key];
    // Older servers report only four groups.
    if (!items) continue;
    lines.push(heading);
    if (!items.length) lines.push(`- Nothing ${phrase}`);
    for (const item of items) lines.push(`- ${result(item, status)}`);
    lines.push('');
  }
  return lines.join('\n').trimEnd() + '\n';
}

function Line({ title, href, meta }: { title: string; href?: string; meta: ReactNode[] }) {
  const words = <span className="digest-title two-lines" title={title}>{title}</span>;
  return <>
    {href ? <a className="digest-open" href={href}>{words}</a> : words}
    {meta.some(Boolean) && <Details className="digest-meta" items={meta}/>}
  </>;
}

// Regroup by owner: groups whose work needs attention first. Within each half, people go by name and unassigned requests come last. Rows keep the page's order.
function digestOwnerGroups(digest: Digest) {
  const entries = lanes.flatMap(([key, , , status]) => (digest[key] ?? []).map(item => ({ item, laneStatus: status, attention: key === 'needs_attention' })));
  const groups = new Map<string, { name: string; attention: boolean; entries: { item: DigestItem; laneStatus: StatusKey }[] }>();
  for (const entry of entries) {
    const key = entry.item.owner ?? '';
    const group = groups.get(key) ?? { name: entry.item.owner_name || entry.item.owner || 'No owner', attention: false, entries: [] };
    group.attention ||= entry.attention;
    group.entries.push(entry);
    groups.set(key, group);
  }
  return [...groups.entries()]
    .sort(([a, x], [b, y]) => Number(y.attention) - Number(x.attention) || Number(!a) - Number(!b) || x.name.localeCompare(y.name))
    .map(([key, group]) => ({ key, ...group }));
}

// DigestBar draws the week as one line, a part for each state as wide as its share. The groups below show the same numbers.
function DigestBar({ counts }: { counts: Digest['counts'] }) {
  return <p className="digest-counts">{countedLanes(counts).filter(([key]) => counts[key]).map(([key, label, , status], index) => {
    const words = laneCount(key, label, counts[key] ?? 0);
    return <span key={key} data-lane={key} className="row-mark" data-tone={statuses[status].tone} title={words} style={{ flexGrow: counts[key] }}>
      <span className="digest-key" aria-hidden="true" data-count={counts[key]}><Icon name={statuses[status].icon}/></span>
      <span className="visually-hidden">{index > 0 && ', '}{words}</span>
    </span>;
  })}</p>;
}

// DigestGroup is one headed list: a group of work, or the work of one owner. mark is its status icon or its owner's face. It has no count while rows are missing, and is busy while they are on their way.
function DigestGroup({ id, heading, mark, tone, count, busy, children }: { id: string; heading: string; mark: ReactNode; tone?: Status['tone']; count?: number; busy?: boolean; children: ReactNode }) {
  return <section className="digest-group" aria-labelledby={id} aria-busy={busy || undefined}>
    <h2 id={id} tabIndex={-1}><span className="row-mark" data-tone={tone}>{mark}</span><span className="two-lines" title={heading}>{heading}</span> {count !== undefined && <span className="digest-count">{count}</span>}</h2>
    {children}
  </section>;
}

async function readDigest(params: URLSearchParams, signal: AbortSignal) {
  const response = await fetch(`/ui/api/v1/digest?${params}`, { credentials: 'same-origin', cache: 'no-store', signal });
  if (!response.ok) throw new Error(String(response.status));
  const answer = await response.json() as Digest;
  signal.throwIfAborted();
  return answer;
}

const comingUpID = 'digest-coming-up';

export function WeeklyDigest({ timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' }: { timeZone?: string }) {
  const cr = useChangeRequest();
  const folderLabel = useFolderLabel();
  const phone = useNarrowScreen(phoneLayout);
  // weekStart is null for the current week; otherwise the YYYY-MM-DD the viewer picked with the week controls.
  const [weekStart, setWeekStartState] = useState<string | null>(null);
  const [moved, setMoved] = useState(false);
  const setWeekStart = (week: string | null) => { setMoved(true); setWeekStartState(week); };
  const [digest, setDigest] = useState<Digest | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);
  const [copied, setCopied] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [groupByOwner, setGroupByOwner] = useState(false);
  // linesFailedFor is the answer whose dated lines did not load.
  const [linesFailedFor, setLinesFailedFor] = useState<Digest | null>(null);
  const [linesAttempt, setLinesAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    // The requests of the week come first. The effect below asks for what only the notebooks know.
    const params = new URLSearchParams({ tz: timeZone, notebooks: 'skip' });
    if (weekStart) params.set('week_start', weekStart);
    setLoading(true);
    setCopied('');
    readDigest(params, controller.signal)
      .then((first) => {
        setDigest(first);
        setError('');
      })
      .catch((failure: unknown) => {
        if (controller.signal.aborted) return;
        // A 404 here does not mean the account lacks access: the digest handler never answers 404 for the account, only for a missing request or a refused route.
        setError(failure instanceof Error && failure.message === '404' ? 'Factory could not find this week\'s summary. If it keeps happening, reload the page.' : 'Factory could not load this week\'s summary.');
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [weekStart, timeZone, attempt]);

  // The dated lines and the review links of the shown week follow. Moving to another week drops them, and when they fail the rest stays.
  useEffect(() => {
    if (loading || !digest?.notebooks_skipped) return;
    const controller = new AbortController();
    // The dated lines come from the saved notes, so a note just left is saved first.
    leftNoteSaved()
      .then(() => readDigest(new URLSearchParams({ tz: timeZone, week_start: digest.week_start }), controller.signal))
      .then((whole) => {
        lastDates.set(whole.week_start, (whole.reminders ?? []).map((note) => note.date));
        // After a retry the heading has the focus, and it goes away when nothing is coming up.
        if (document.activeElement?.id === comingUpID && !comingItems(whole).length) document.getElementById('digest-title')?.focus({ preventScroll: true });
        setDigest({ ...whole, notebooks_skipped: false });
      })
      .catch(() => { if (!controller.signal.aborted) setLinesFailedFor(digest); });
    return () => controller.abort();
  }, [digest, loading, timeZone, linesAttempt]);

  function retryLines() {
    // The button gives way to the rows that wait, so the focus moves to their heading.
    document.getElementById(comingUpID)?.focus({ preventScroll: true });
    setLinesFailedFor(null);
    setLinesAttempt((value) => value + 1);
  }

  const empty = !!digest && lanes.every(([key]) => !digest.counts[key]);
  const byOwner = groupByOwner && !empty;
  const missing = !!digest?.notebooks_skipped;
  const linesFailed = missing && linesFailedFor === digest;
  const waiting = missing && !linesFailed;
  // The copied text has the dated lines, so it waits for them.
  const copyLabel = missing ? 'Copy as text needs the dated notes' : 'Copy as text';

  async function copyText() {
    if (!digest || missing) return;
    try {
      await navigator.clipboard.writeText(digestText(digest, cr, byOwner, folderLabel));
      setCopied('Copied. Paste it into chat or email.');
      announce('Copied');
    } catch {
      setCopied('Copy did not work here. Select the text in the list and copy it.');
      announce('Copy did not work here. Select the text in the list and copy it.', 'assertive');
    }
  }

  useAnnounce(loading && !digest && 'Loading this week', 'polite', 1000);
  useAnnounce(error, 'assertive');
  useAnnounce(linesFailed && 'The dated notes did not load. Load them again under Coming up.', linesAttempt ? 'assertive' : 'polite');
  // After the person moves to another week, the new week's name is read once it loads.
  useAnnounce(moved && digest && !loading ? weekLabel(digest, true) : '');
  const result = (item: DigestItem, laneStatus: StatusKey) => {
    // The digest does not say who sent another person's request, so one without an owner has no face.
    const turn = item.owner || item.mine ? personTurn(item) : undefined;
    const { word, tone, saysMore } = itemStatus(item, laneStatus, turn?.mine);
    return <><Line title={threadLabel(item)} href={item.can_open ? `#request/${encodeURIComponent(item.id)}` : undefined} meta={[
      (byOwner || saysMore) && <span className="digest-status" data-tone={tone}>{word}</span>,
      !byOwner && item.owner && <span className="two-lines" title={item.owner_name || item.owner}>{item.owner_name || item.owner}</span>,
      item.notebook && `Notes in ${folderLabel(item.notebook).text}`,
      !item.notebook && item.project && <FolderName label={folderLabel(item.project)}/>,
      item.review_job_id && item.notebook && <a href={notebookResultHref(item.notebook, item.review_job_id)}>Review changes</a>,
      item.finished_at && <span className="digest-date">{!byOwner && 'Finished '}{finishedWords(item.finished_at)}</span>,
      item.pull_request && <a href={item.pull_request.url} target="_blank" rel="noopener noreferrer">{cr.label(item.pull_request.number)}</a>,
    ]} />{turn && <TurnFace turn={turn}/>}</>;
  };
  const notes = digest ? comingItems(digest) : [];
  const items = digest && waiting ? [...waitingItems(digest), ...notes].sort((a, b) => a.date.localeCompare(b.date)) : notes;
  const comingUp = digest && (linesFailed || items.length > 0) && <DigestGroup id={comingUpID} heading="Coming up" mark={<Icon name="clock"/>} count={missing ? undefined : items.length} busy={waiting}>
    <ul className="digest-list">{linesFailed && <li data-lines-failed><Icon name="warning"/><IconButton icon="refresh" label="Load the dated notes again" onClick={retryLines}/></li>}{items.map((item) => 'waiting' in item ? <li key={item.key} data-waiting aria-hidden="true"><span className="digest-title"/><span className="digest-meta"/></li> : <li key={item.key} data-reminder>
      <Line title={item.title} meta={[
        item.when, item.source,
        item.overdue && <span className={item.goal ? 'digest-tag goal-overdue' : 'digest-tag'}>Overdue</span>,
      ]} />
      <IconLink icon="external" label={item.goal ? 'Open goal' : 'Open page'} href={item.href}/>
    </li>)}</ul>
    {digest.reminders_truncated && <p className="muted">{remindersTruncatedNote}</p>}
  </DigestGroup>;
  const viewingCurrent = !!digest && digest.week_start === digest.current_week_start;
  // Next week is offered only up to the current week; a later week has nothing yet to show.
  const nextIsFuture = !!digest && digest.next_week_start > digest.current_week_start;
  return <Page id="digest" back={<IconLink icon="back" label="Back to the Board" href="#workbench" />} className="digest-panel" label="Weekly summary" title={<span className="digest-week">{digest ? weekLabel(digest, true) : 'This week'}</span>}
    tools={<>
      <IconButton icon="previous" label="Previous week" title="Previous week" disabled={!digest} onClick={() => digest && setWeekStart(digest.previous_week_start)} />
      <IconButton icon="next" label="Next week" title="Next week" disabled={!digest || nextIsFuture} onClick={() => digest && setWeekStart(digest.next_week_start)} />
      {digest && !viewingCurrent && <IconButton icon="digest" label="This week" title="This week" onClick={() => setWeekStart(null)}/>}
      {/* On a phone the title row keeps room for the week: grouping and copying fold behind one menu. */}
      {digest && (phone ? <MenuButton label="More week actions" className="page-more" menuClassName="page-more-menu">
        {!empty && <button type="button" aria-pressed={groupByOwner} onClick={() => setGroupByOwner(!groupByOwner)}>Group by owner</button>}
        <button type="button" aria-disabled={missing} aria-label={copyLabel} title={missing ? copyLabel : undefined} onClick={() => void copyText()}>Copy as text</button>
      </MenuButton> : <>
        {!empty && <IconButton icon="person" label="Group by owner" title="Group by owner" aria-pressed={groupByOwner} onClick={() => setGroupByOwner(!groupByOwner)}/>}
        <IconButton icon="copy" label={copyLabel} aria-disabled={missing} onClick={() => void copyText()}/>
      </>)}
    </>}
    messages={<>
      {copied && <p className="digest-copied" data-message="note">{copied}</p>}
      {error && <ListError message={error} pending={loading} retry={() => setAttempt((value) => value + 1)}/>}
    </>}>
    {loading && !digest && <LoadingRows/>}
    {digest && <>
      {digest.truncated && <p className="muted">{truncatedNote}</p>}
      {empty && comingUp}
      {!empty && <DigestBar counts={digest.counts}/>}
      {empty ? <QuietEmpty>{digest.truncated
        ? <><h2>Nothing found among the most recent tickets</h2><p className="muted">Older tickets were not checked, so one may still belong to {weekPhrase(digest)}. Use Previous week to look back.</p></>
        : <h2>{`No tickets ${weekPhrase(digest)}`}</h2>}</QuietEmpty> : <>
        {byOwner ? <>{digestOwnerGroups(digest).map((group, index) => <DigestGroup key={group.key} id={`digest-owner-${index}`} heading={group.name} mark={group.key ? <Face name={group.name} captioned/> : <Icon name="assign"/>} count={group.entries.length}>
          <ul className="digest-list">{group.entries.map(({ item, laneStatus }) => <li key={item.id} data-digest-id={item.id}>{result(item, laneStatus)}</li>)}</ul>
        </DigestGroup>)}{comingUp}</> : lanes.map(([key, , heading, status]) => {
          const items = digest[key] ?? [];
          return <Fragment key={key}>
            {/* Dated notes follow the work that needs the reader. */}
            {key === 'in_progress' && comingUp}
            {items.length > 0 && <DigestGroup id={`digest-${heading.toLowerCase().replace(/\s+/g, '-')}`} heading={heading} mark={<Icon name={statuses[status].icon}/>} tone={statuses[status].tone} count={items.length}>
              <ul className="digest-list">{items.map((item) => <li key={item.id} data-digest-id={item.id}>{result(item, status)}</li>)}</ul>
            </DigestGroup>}
          </Fragment>;
        })}
      </>}
    </>}
  </Page>;
}
