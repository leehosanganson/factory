import { useEffect, useState } from 'react';
import { Icon } from './icons';
import type { FormEvent } from 'react';
import { runAction } from './actions';

// DueFields is the due date a request carries. An unset date is omitted, so it reads as undefined.
export type DueFields = { due_date?: string };

// localDay is the calendar day on the viewer's clock, as YYYY-MM-DD. Comparing these strings orders days correctly.
function localDay(now: Date) {
  const month = String(now.getMonth() + 1).padStart(2, '0');
  const day = String(now.getDate()).padStart(2, '0');
  return `${now.getFullYear()}-${month}-${day}`;
}

// dueDayWords writes a YYYY-MM-DD day as "Mon 15 Dec". The day is built from its parts, so no time zone shifts it.
export function dueDayWords(day: string, showYear = false) {
  const [year, month, date] = day.split('-').map(Number);
  return new Date(year, month - 1, date).toLocaleDateString('en-GB', { weekday: 'short', day: 'numeric', month: 'short', ...(showYear && { year: 'numeric' }) });
}

// dueWords is the card text for a due date: "Overdue · Mon 15 Dec" on a request past its day that no one has finished, "Due today" on the day, otherwise "Due Mon 15 Dec". A Done request never reads as overdue.
export function dueWords(due: string | undefined, done: boolean, now: Date = new Date(), showYear = false): { text: string; overdue: boolean } | null {
  if (!due) return null;
  const today = localDay(now);
  if (!done && due < today) return { text: `Overdue · ${dueDayWords(due, showYear)}`, overdue: true };
  if (!done && due === today) return { text: 'Due today', overdue: false };
  return { text: `Due ${dueDayWords(due, showYear)}`, overdue: false };
}

// DueFilter is the board's due date filter: any request, overdue ones, ones due from today through the next 7 days, or ones with no due date.
export type DueFilter = 'any' | 'overdue' | 'week' | 'none';

// matchesDueFilter keeps a request for the board's due filter. Overdue uses the same rule as the card wording, so a Done request is never overdue.
export function matchesDueFilter(due: string | undefined, done: boolean, filter: DueFilter, now: Date = new Date()) {
  if (filter === 'any') return true;
  if (filter === 'none') return !due;
  if (filter === 'overdue') return dueWords(due, done, now)?.overdue === true;
  if (!due) return false;
  const weekOut = new Date(now);
  weekOut.setDate(weekOut.getDate() + 7);
  return due >= localDay(now) && due <= localDay(weekOut);
}

// compareDue orders requests by due date, soonest first, with undated requests last. Equal dates compare as 0, so a stable sort keeps their order.
export function compareDue(a: string | undefined, b: string | undefined) {
  if (a === b) return 0;
  if (!a) return 1;
  if (!b) return -1;
  return a < b ? -1 : 1;
}

// DueParts marks the parts of the due words that a narrow card may leave out: the weekday first, then the word
// Due or, on an overdue card, the day itself, so the word Overdue always stays.
function DueParts({ text }: { text: string }) {
  const parts = /^(.*?)( · )?([^\d\s·]+ )(\d.*)$/.exec(text);
  if (!parts) return <>{text}</>;
  const [, lead, dot, weekday, day] = parts;
  if (!dot) return <><span className="due-word">{lead}</span><span className="due-weekday">{weekday}</span>{day}</>;
  return <>{lead}<span className="due-day">{dot}<span className="due-weekday">{weekday}</span>{day}</span></>;
}

// DueLine shows a due date on a card or row; mark puts a calendar before it, or a warning once it is overdue. It renders nothing when no date is set.
export function DueLine({ due, done, showYear, mark }: { due?: string; done: boolean; showYear?: boolean; mark?: boolean }) {
  const words = dueWords(due, done, new Date(), showYear);
  if (!words) return null;
  return <span className={`ticket-meta ticket-due${words.overdue ? ' is-overdue' : ''}`}>{mark && <Icon name={words.overdue ? 'warning' : 'digest'}/>}<DueParts text={words.text}/></span>;
}

// DueSummary is the request page's due line: the day, with an overdue warning on a request past it that is not Done.
export function DueSummary({ due, done }: { due?: string; done: boolean }) {
  if (!due) return <>None set</>;
  const words = dueWords(due, done);
  return <>{dueDayWords(due)}{words?.overdue && <strong className="ticket-due is-overdue"> · Overdue</strong>}</>;
}

// writeDueDate saves a request's due date ('' clears it) and shows the saved date. A refusal throws with the reason to show.
async function writeDueDate(threadID: string, due: string, csrf: string, changed: (fields: DueFields) => void) {
  let response: Response;
  try {
    response = await fetch(`/ui/api/v1/threads/${encodeURIComponent(threadID)}/due-date`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
      credentials: 'same-origin',
      cache: 'no-store',
      body: JSON.stringify({ due_date: due || null }),
    });
  } catch {
    throw new Error('The due date was not saved. Check your connection, then try again.');
  }
  if (!response.ok) throw new Error('The due date was not saved. Try again.');
  const saved = await response.json() as DueFields;
  changed({ due_date: saved.due_date });
}

export function DueDateInput({ id, value, disabled, changed }: { id: string; value: string; disabled: boolean; changed: (day: string) => void }) {
  return <span className="date-field"><Icon name="digest" /><input id={id} type="date" value={value} disabled={disabled} onChange={(event) => changed(event.currentTarget.value)} /></span>;
}

// ThreadDueDateControl sets or clears a request's due date. Only its submitter, the owner or an operator may change it; everyone else sees the date read-only.
// showLabel false leaves out the "Due date:" line, for a page that already shows it in a summary line.
export function ThreadDueDateControl({ threadID, due, done, canChange, csrf, changed, showLabel = true }: {
  threadID: string;
  due?: string;
  done: boolean;
  canChange: boolean;
  csrf: string;
  changed: (fields: DueFields) => void;
  showLabel?: boolean;
}) {
  const current = due ?? '';
  const [choice, setChoice] = useState(current);
  const [pending, setPending] = useState(false);
  // saved hides the reason to turn Save on just after a save, until the choice changes.
  const [saved, setSaved] = useState(false);
  const unchanged = choice === current;
  const showReason = unchanged && !pending && !saved;
  useEffect(() => { setChoice(current); }, [current]);
  useEffect(() => { setSaved(false); }, [threadID]);
  if (!canChange) {
    return due && showLabel ? <p className="thread-due">Due date: <DueSummary due={due} done={done} /></p> : null;
  }
  async function send(next: string) {
    setPending(true);
    setSaved(false);
    const previous = current;
    const outcome = await runAction({
      label: next ? 'Due date saved.' : 'Due date cleared.',
      run: () => writeDueDate(threadID, next, csrf, changed),
      // Undo writes the previous date back, even after the sheet has closed.
      undo: () => writeDueDate(threadID, previous, csrf, changed),
      target: `thread:${threadID}`,
    });
    setPending(false);
    if (outcome.ok) setSaved(true);
  }
  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    void send(choice);
  }
  return (
   <form className="thread-owner thread-owner-form thread-due" onSubmit={save}>
      {showLabel && <p>Due date: <DueSummary due={due} done={done} /></p>}
      <label htmlFor="thread-due-input">Due date</label>
      <DueDateInput id="thread-due-input" value={choice} disabled={pending} changed={(day) => { setChoice(day); setSaved(false); }}/>
      <div className="thread-owner-actions">
        <button type="submit" className="secondary" disabled={pending || unchanged} aria-describedby={showReason ? 'thread-due-save-reason' : undefined}>{pending ? 'Saving…' : 'Save due date'}</button>
        {current && <button type="button" className="secondary" disabled={pending} onClick={() => void send('')}>Clear due date</button>}
        {showReason && <span className="muted disabled-reason" id="thread-due-save-reason">Pick a different date to turn on Save.</span>}
      </div>
    </form>
  );
}
