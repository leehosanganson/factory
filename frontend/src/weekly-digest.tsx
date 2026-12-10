import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { threadLabel } from './thread-board';

// DigestItem is one request in the server's weekly digest. Title, project and pull_request appear only for the signed-in owner.
export type DigestItem = { id: string; status: string; created_at: string; finished_at?: string; title?: string; project?: string; needs_answer?: boolean; pull_request?: { url: string; number: number } };
export type Digest = {
  truncated: boolean;
  week_start: string;
  week_end: string;
  previous_week_start: string;
  next_week_start: string;
  timezone: string;
  counts: { finished: number; needs_attention: number; in_progress: number; waiting: number };
  finished: DigestItem[];
  needs_attention: DigestItem[];
  in_progress: DigestItem[];
  waiting: DigestItem[];
};

// dayFrom reads a YYYY-MM-DD week day as a local calendar day, so the label matches the viewer's zone.
function dayFrom(value: string) {
  const [year, month, day] = value.split('-').map(Number);
  return new Date(year, month - 1, day);
}

const dayWords: Intl.DateTimeFormatOptions = { day: 'numeric', month: 'short', year: 'numeric' };

// finishedWords formats a finish time as a day in the viewer's own zone.
function finishedWords(value: string) {
  return new Date(value).toLocaleDateString(undefined, dayWords);
}

// weekLabel names the week as "Mon 7 Dec 2026 to Sun 13 Dec 2026"; the server's week_end is exclusive, so the last day is the day before it.
export function weekLabel(digest: Pick<Digest, 'week_start' | 'week_end'>) {
  const first = dayFrom(digest.week_start);
  const end = dayFrom(digest.week_end);
  const last = new Date(end.getFullYear(), end.getMonth(), end.getDate() - 1);
  return `${first.toLocaleDateString(undefined, { weekday: 'short', ...dayWords })} to ${last.toLocaleDateString(undefined, { weekday: 'short', ...dayWords })}`;
}

// countSentence states the counts in plain words, leaving out a zero waiting count.
export function countSentence(counts: Digest['counts']) {
  const parts = [`${counts.finished} finished`, `${counts.needs_attention} need you`, `${counts.in_progress} in progress`];
  if (counts.waiting > 0) parts.push(`${counts.waiting} waiting to start`);
  return parts.join(', ');
}

const truncatedNote = 'Only the most recent requests were checked, so older ones may be missing from this week.';

// digestText is the plain-text summary for "Copy as text", with titles and pull request links, for chat or email.
export function digestText(digest: Digest) {
  const lines = [`Factory: what got done, ${weekLabel(digest)}`, countSentence(digest.counts), ''];
  if (digest.truncated) lines.push(truncatedNote, '');
  const section = (heading: string, items: DigestItem[], describe: (item: DigestItem) => string) => {
    lines.push(heading);
    if (!items.length) lines.push('- Nothing this week');
    for (const item of items) lines.push(`- ${describe(item)}`);
    lines.push('');
  };
  section('Finished', digest.finished, (item) => {
    const parts = [threadLabel(item)];
    if (item.project) parts.push(`project ${item.project}`);
    if (item.finished_at) parts.push(`finished ${finishedWords(item.finished_at)}`);
    if (item.pull_request) parts.push(`pull request #${item.pull_request.number} ${item.pull_request.url}`);
    return parts.join(' · ');
  });
  section('Needs attention', digest.needs_attention, (item) => `${threadLabel(item)} · ${item.needs_answer ? 'needs your answer' : 'needs your attention'}`);
  section('In progress', digest.in_progress, (item) => threadLabel(item));
  section('Waiting to start', digest.waiting, (item) => threadLabel(item));
  return lines.join('\n').trimEnd() + '\n';
}

function DigestRows({ items, heading, empty, describe }: { items: DigestItem[]; heading: string; empty: string; describe: (item: DigestItem) => ReactNode }) {
  const id = `digest-${heading.toLowerCase().replace(/\s+/g, '-')}`;
  return <section className="digest-group" aria-labelledby={id}>
    <h2 id={id}>{heading} <span className="digest-count">{items.length}</span></h2>
    {items.length ? <ul className="digest-list">{items.map((item) => <li key={item.id} data-digest-id={item.id}>{describe(item)}</li>)}</ul> : <p className="muted">{empty}</p>}
  </section>;
}

export function WeeklyDigest({ timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC' }: { timeZone?: string }) {
  // weekStart is null for the current week; otherwise the YYYY-MM-DD the viewer picked with the week controls.
  const [weekStart, setWeekStart] = useState<string | null>(null);
  const [digest, setDigest] = useState<Digest | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);
  const [copied, setCopied] = useState('');
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ tz: timeZone });
    if (weekStart) params.set('week_start', weekStart);
    setLoading(true);
    setError('');
    fetch(`/ui/api/v1/digest?${params}`, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) throw new Error(String(response.status));
        setDigest(await response.json() as Digest);
      })
      .catch((failure: unknown) => {
        if (controller.signal.aborted) return;
        setError(failure instanceof Error && failure.message === '404' ? 'This view is not available for your account.' : 'Could not load this week. Try again.');
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [weekStart, timeZone, attempt]);

  async function copyText() {
    if (!digest) return;
    try {
      await navigator.clipboard.writeText(digestText(digest));
      setCopied('Copied. Paste it into chat or email.');
    } catch {
      setCopied('Copy did not work here. Select the text in the list and copy it.');
    }
  }

  const empty = !!digest && digest.counts.finished + digest.counts.needs_attention + digest.counts.in_progress + digest.counts.waiting === 0;
  return <section className="panel digest-panel" aria-labelledby="digest-title">
    <div className="digest-header">
      <div>
        <p className="review-kicker">This week</p>
        <h1 id="digest-title">What got done</h1>
        {digest && <p className="digest-week" role="status">{weekLabel(digest)}</p>}
      </div>
      <div className="digest-actions">
        <button type="button" className="secondary" disabled={!digest} onClick={() => digest && setWeekStart(digest.previous_week_start)}>Previous week</button>
        <button type="button" className="secondary" disabled={weekStart === null} onClick={() => setWeekStart(null)}>This week</button>
        <button type="button" className="secondary" disabled={!digest || weekStart === null} onClick={() => digest && setWeekStart(digest.next_week_start)}>Next week</button>
        <button type="button" disabled={!digest} onClick={() => void copyText()}>Copy as text</button>
      </div>
    </div>
    {copied && <p className="muted" role="status">{copied}</p>}
    {loading && !digest && <p className="muted" role="status">Loading this week…</p>}
    {error && <p className="error" role="alert">{error} <button type="button" className="secondary" onClick={() => setAttempt((value) => value + 1)}>Try again</button></p>}
    {digest && <>
      <p className="digest-counts" aria-live="polite">{countSentence(digest.counts)}</p>
      {digest.truncated && <p className="muted">{truncatedNote}</p>}
      {empty ? <div className="digest-empty"><h2>Nothing happened in this week</h2><p className="muted">No requests finished, need you, or are in progress in this week. Use Previous week to look back.</p></div> : <>
        <DigestRows items={digest.finished} heading="Finished" empty="Nothing finished this week." describe={(item) => <>
          <strong>{threadLabel(item)}</strong>
          {item.project && <span className="digest-meta"> · Project {item.project}</span>}
          {item.finished_at && <span className="digest-meta"> · Finished {finishedWords(item.finished_at)}</span>}
          {item.pull_request && <span className="digest-meta"> · <a href={item.pull_request.url} target="_blank" rel="noopener noreferrer">Pull request #{item.pull_request.number}</a></span>}
        </>}/>
        <DigestRows items={digest.needs_attention} heading="Needs attention" empty="Nothing needs you this week." describe={(item) => <><strong>{threadLabel(item)}</strong><span className="digest-meta"> · {item.needs_answer ? 'Needs your answer' : 'Needs your attention'}</span></>}/>
        <DigestRows items={digest.in_progress} heading="In progress" empty="Nothing is being worked on." describe={(item) => <><strong>{threadLabel(item)}</strong><span className="digest-meta"> · Working</span></>}/>
        <DigestRows items={digest.waiting} heading="Waiting to start" empty="Nothing is waiting to start." describe={(item) => <><strong>{threadLabel(item)}</strong><span className="digest-meta"> · Waiting to start</span></>}/>
      </>}
    </>}
  </section>;
}
