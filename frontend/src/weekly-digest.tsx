import { useChangeRequest } from './change-request';
import { IconButton, IconLink } from './icons';
import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { requestStatus, statuses, type RequestFields } from './status';
import { threadLabel } from './thread-card';
import { notebookPageHref, notebookResultHref } from './notebook-links';
import { announce, useAnnounce } from './announcer';
import { Page } from './page';
import { MenuButton } from './layer';
import { useNarrowScreen } from './phone-fold';
import { phoneLayout } from './app-shell';

// DigestItem is one request in the server's weekly digest. Title, project, pull_request, notebook and review_job_id appear only for the signed-in owner.
// A hand-off to a notebook has notebook set instead of project, and review_job_id when its changes wait for the operator's review.
// Owner fields are the request's owner label, shown to the same viewers the board shows it to; an unassigned request has none.
export type DigestItem = RequestFields & { id: string; created_at: string; finished_at?: string; title?: string; project?: string; needs_answer?: boolean; pull_request?: { url: string; number: number }; notebook?: string; review_job_id?: string; owner?: string; owner_name?: string; owner_mine?: boolean };
// DigestReminder is a dated line from one of the operator's notebooks. Overdue is true when its date is before the viewed week, which is the current week.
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
  reminders?: DigestReminder[];
  reminders_truncated?: boolean;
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

const lanes = [
  ['finished', 'finished'],
  ['needs_attention', 'need you'],
  ['review', statuses.review.word.toLowerCase()],
  ['in_progress', 'in progress'],
  ['waiting', 'waiting to start'],
  ['stopped', statuses.stopped.word.toLowerCase()],
] as const;

// weekPhrase is how the page refers to the viewed week in sentences: "this week" or "that week".
function weekPhrase(digest: Digest) {
  return digest.week_start === digest.current_week_start ? 'this week' : 'that week';
}

// Older servers report only four groups.
function countedLanes(counts: Digest['counts']) {
  return lanes.filter(([key]) => counts[key] !== undefined);
}

function laneCount(key: string, label: string, count: number) {
  return `${count} ${key === 'needs_attention' && count === 1 ? 'needs you' : label}`;
}

export function countSentence(counts: Digest['counts']) {
  return countedLanes(counts).map(([key, label]) => laneCount(key, label, counts[key] ?? 0)).join(', ');
}

const truncatedNote = 'Only the most recent requests were checked, so older ones may be missing from this week.';
const remindersTruncatedNote = 'More dated notes exist than this list shows.';

// ownerSuffix adds "Owner: <name>" to a line of the copy text, and nothing for an unassigned request.
function ownerSuffix(item: DigestItem) {
  return item.owner ? ` · Owner: ${item.owner_name || item.owner}` : '';
}

// digestText is the plain-text summary for "Copy as text", with titles and pull request links, for chat or email.
export function digestText(digest: Digest, cr: ReturnType<typeof useChangeRequest>) {
  const phrase = weekPhrase(digest);
  const lines = [`Factory: what got done, ${weekLabel(digest)}`, countSentence(digest.counts), ''];
  if (digest.truncated) lines.push(truncatedNote, '');
  if (digest.reminders?.length) {
    lines.push('Coming up');
    for (const reminder of digest.reminders) {
      const overdue = reminder.overdue ? ` · Overdue since ${reminderDay(reminder.date)}` : '';
      lines.push(`- ${reminder.text} · ${reminderWhen(reminder)} · ${reminder.notebook_title}, ${reminder.page_title}${overdue}`);
    }
    if (digest.reminders_truncated) lines.push(remindersTruncatedNote);
    lines.push('');
  }
  const section = (heading: string, items: DigestItem[], describe: (item: DigestItem) => string) => {
    lines.push(heading);
    if (!items.length) lines.push(`- Nothing ${phrase}`);
    for (const item of items) lines.push(`- ${describe(item)}`);
    lines.push('');
  };
  const result = (item: DigestItem) => {
    const parts = [threadLabel(item)];
    if (item.notebook) parts.push(`notebook ${item.notebook}`);
    else if (item.project) parts.push(`project ${item.project}`);
    if (item.review_job_id) parts.push('waiting for your review');
    if (item.finished_at) parts.push(`finished ${finishedWords(item.finished_at)}`);
    if (item.pull_request) parts.push(`${cr.label(item.pull_request.number)} ${item.pull_request.url}`);
    return parts.join(' · ') + ownerSuffix(item);
  };
  section('Finished', digest.finished, result);
  section('Needs attention', digest.needs_attention, (item) => `${threadLabel(item)}${item.notebook ? ` · notebook ${item.notebook}` : ''} · ${requestStatus(item).key === 'failed' ? statuses.failed.word : item.needs_answer ? 'needs your answer' : 'needs your attention'}${ownerSuffix(item)}`);
  if (digest.review) section(statuses.review.word, digest.review, result);
  section('In progress', digest.in_progress, (item) => `${threadLabel(item)}${item.notebook ? ` · notebook ${item.notebook}` : ''}${ownerSuffix(item)}`);
  section('Waiting to start', digest.waiting, (item) => `${threadLabel(item)}${ownerSuffix(item)}`);
  if (digest.stopped) section(statuses.stopped.word, digest.stopped, (item) => threadLabel(item) + ownerSuffix(item));
  return lines.join('\n').trimEnd() + '\n';
}

// Line shows a request's title on its own line and its metadata, separated by dots, on the line below.
function Line({ title, meta }: { title: string; meta: ReactNode[] }) {
  const parts = meta.filter(Boolean);
  return <>
    <span className="digest-title">{title}</span>
    {parts.length > 0 && <span className="digest-meta">{parts.map((part, index) => <span key={index} className={typeof part === 'string' ? undefined : 'digest-keep'}>{index > 0 && <>{' '}<span aria-hidden="true">{'· '}</span></>}{part}</span>)}</span>}
  </>;
}

// Regroup by owner, with unassigned requests last.
function digestOwnerGroups(digest: Digest) {
  const entries = lanes.flatMap(([key]) => (digest[key] ?? []).map(item => ({
    // An older server sends no state, so its group says what the row alone cannot.
    item, status: requestStatus({ queued: key === 'waiting', completed_at: key === 'finished' ? item.finished_at ?? item.created_at : undefined, ...item }).word,
  })));
  const groups = new Map<string, { name: string; entries: { item: DigestItem; status: string }[] }>();
  for (const entry of entries) {
    const key = entry.item.owner ?? '';
    const group = groups.get(key) ?? { name: entry.item.owner_name || entry.item.owner || 'No owner', entries: [] };
    group.entries.push(entry);
    groups.set(key, group);
  }
  return [...groups.entries()]
    .sort(([a, x], [b, y]) => (a === '' ? 1 : b === '' ? -1 : x.name.localeCompare(y.name)))
    .map(([key, group]) => ({ key, ...group }));
}

function DigestRows({ items, heading, describe }: { items: DigestItem[]; heading: string; describe: (item: DigestItem) => ReactNode }) {
  if (!items.length) return null;
  const id = `digest-${heading.toLowerCase().replace(/\s+/g, '-')}`;
  return <section className="digest-group" aria-labelledby={id}>
    <h2 id={id}>{heading} <span className="digest-count">{items.length}</span></h2>
    <ul className="digest-list">{items.map((item) => <li key={item.id} data-digest-id={item.id}>{describe(item)}</li>)}</ul>
  </section>;
}

export function WeeklyDigest({ timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' }: { timeZone?: string }) {
  const cr = useChangeRequest();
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

  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ tz: timeZone });
    if (weekStart) params.set('week_start', weekStart);
    setLoading(true);
    fetch(`/ui/api/v1/digest?${params}`, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) throw new Error(String(response.status));
        setDigest(await response.json() as Digest);
        setError('');
      })
      .catch((failure: unknown) => {
        if (controller.signal.aborted) return;
        // A 404 here does not mean the account lacks access: the digest handler never answers 404 for the account, only for a missing request or a refused route.
        setError(failure instanceof Error && failure.message === '404' ? 'Factory could not find this week\'s summary. Try again. If it keeps happening, reload the page.' : 'Factory could not load this week\'s summary. Try again.');
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [weekStart, timeZone, attempt]);

  async function copyText() {
    if (!digest) return;
    try {
      await navigator.clipboard.writeText(digestText(digest, cr));
      setCopied('Copied. Paste it into chat or email.');
      announce('Copied');
    } catch {
      setCopied('Copy did not work here. Select the text in the list and copy it.');
      announce('Copy did not work here. Select the text in the list and copy it.', 'assertive');
    }
  }

  useAnnounce(loading && !digest && 'Loading this week', 'polite', 1000);
  useAnnounce(error, 'assertive');
  // After the person moves to another week, the new week's name is read once it loads.
  useAnnounce(moved && digest && !loading ? weekLabel(digest, true) : '');
  const empty = !!digest && lanes.every(([key]) => !digest.counts[key]);
  const result = (item: DigestItem) => <Line title={threadLabel(item)} meta={[
    item.notebook && `Notebook ${item.notebook}`,
    !item.notebook && item.project && `Project ${item.project}`,
    item.review_job_id && item.notebook && <>Waiting for your review: <a href={notebookResultHref(item.notebook, item.review_job_id)}>Review changes</a></>,
    item.finished_at && <span className="digest-date">Finished {finishedWords(item.finished_at)}</span>,
    item.pull_request && <a href={item.pull_request.url} target="_blank" rel="noopener noreferrer">{cr.label(item.pull_request.number)}</a>,
  ]} />;
  const viewingCurrent = !!digest && digest.week_start === digest.current_week_start;
  // Next week is offered only up to the current week; a later week has nothing yet to show.
  const nextIsFuture = !!digest && digest.next_week_start > digest.current_week_start;
  return <Page id="digest" className="digest-panel" label="Weekly summary" title={<span className="digest-week">{digest ? weekLabel(digest, true) : 'This week'}</span>}
    count={digest && <span className="digest-counts">
      {countedLanes(digest.counts).map(([key, label]) => <span key={key} data-lane={key}>{laneCount(key, label, digest.counts[key] ?? 0)}</span>)}
    </span>}
    tools={<>
      <IconButton icon="previous" label="Previous week" title="Previous week" disabled={!digest} onClick={() => digest && setWeekStart(digest.previous_week_start)} />
      <IconButton icon="next" label="Next week" title="Next week" disabled={!digest || nextIsFuture} onClick={() => digest && setWeekStart(digest.next_week_start)} />
      {digest && !viewingCurrent && <IconButton icon="digest" label="This week" title="This week" onClick={() => setWeekStart(null)}/>}
      {/* On a phone the title row keeps room for the week: grouping and copying fold behind one menu. */}
      {digest && (phone ? <MenuButton label="More week actions" className="page-more" menuClassName="page-more-menu">
        {!empty && <button type="button" aria-pressed={groupByOwner} onClick={() => setGroupByOwner(!groupByOwner)}>Group by owner</button>}
        <button type="button" onClick={() => void copyText()}>Copy as text</button>
      </MenuButton> : <>
        {!empty && <IconButton icon="person" label="Group by owner" title="Group by owner" aria-pressed={groupByOwner} onClick={() => setGroupByOwner(!groupByOwner)}/>}
        <IconButton icon="copy" label="Copy as text" title="Copy as text" onClick={() => void copyText()}/>
      </>)}
    </>}
    messages={<>
      {copied && <p className="digest-copied" data-message="note">{copied}</p>}
      {loading && !digest && <p className="muted" data-message="note">Loading this week…</p>}
      {error && <p className="error" data-message="error">{error} <button type="button" className="secondary" disabled={loading} onClick={() => setAttempt((value) => value + 1)}>Try again</button></p>}
    </>}>
    {digest && <>
      {digest.truncated && <p className="muted">{truncatedNote}</p>}
      {!!digest.reminders?.length && <section className="digest-group" aria-labelledby="digest-coming-up">
        <h2 id="digest-coming-up">Coming up <span className="digest-count">{digest.reminders.length}</span></h2>
        <ul className="digest-list">{digest.reminders.map((reminder) => <li key={`${reminder.notebook}/${reminder.page}/${reminder.line}`} data-reminder>
          <Line title={reminder.text} meta={[
            reminderWhen(reminder),
            `${reminder.notebook_title}, ${reminder.page_title}`,
            reminder.overdue && <span className="digest-tag" key="overdue">Overdue</span>,
          ]} />
          <IconLink icon="external" label="Open page" title="Open page" href={notebookPageHref(reminder.notebook, reminder.page)}/>
        </li>)}</ul>
        {digest.reminders_truncated && <p className="muted">{remindersTruncatedNote}</p>}
      </section>}

      {empty ? <div className="digest-empty">{digest.truncated
        ? <><h2>Nothing found among the most recent requests</h2><p className="muted">Older requests were not checked, so one may still belong to {weekPhrase(digest)}. Use Previous week to look back.</p></>
        : <h2>{`No requests ${weekPhrase(digest)}`}</h2>}</div> : <>
        {groupByOwner ? digestOwnerGroups(digest).map((group, index) => <section className="digest-group" key={group.key || 'none'} aria-labelledby={`digest-owner-${index}`}>
          <h2 id={`digest-owner-${index}`}>{group.name} <span className="digest-count">{group.entries.length}</span></h2>
          <ul className="digest-list">{group.entries.map(({ item, status }) => <li key={`${status}-${item.id}`} data-digest-id={item.id}><Line title={threadLabel(item)} meta={[status]}/></li>)}</ul>
        </section>) : <>
        <DigestRows items={digest.finished} heading="Finished" describe={result}/>
        <DigestRows items={digest.needs_attention} heading="Needs attention" describe={(item) => <Line title={threadLabel(item)} meta={[item.notebook && `Notebook ${item.notebook}`, requestStatus(item).key === 'failed' ? statuses.failed.word : item.needs_answer ? 'Needs your answer' : 'Needs your attention']} />}/>
        <DigestRows items={digest.review ?? []} heading={statuses.review.word} describe={result}/>
        <DigestRows items={digest.in_progress} heading="In progress" describe={(item) => <Line title={threadLabel(item)} meta={[item.notebook && `Notebook ${item.notebook}`, requestStatus(item).word]} />}/>
        <DigestRows items={digest.waiting} heading="Waiting to start" describe={(item) => <Line title={threadLabel(item)} meta={[requestStatus({ queued: true, ...item }).word]} />}/>
        <DigestRows items={digest.stopped ?? []} heading={statuses.stopped.word} describe={(item) => <Line title={threadLabel(item)} meta={[]}/>}/>
        </>}
      </>}
    </>}
  </Page>;
}
