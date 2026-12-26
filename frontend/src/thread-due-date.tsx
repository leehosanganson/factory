import { useEffect, useRef, useState, type FocusEvent, type InputHTMLAttributes, type KeyboardEvent } from 'react';
import { useAnnounce } from './announcer';
import { Icon } from './icons';
import { runAction } from './actions';
import { localDay } from './calendar-days';

// DateFields are the first and last day a request carries. An unset date is omitted, so it reads as undefined.
export type DateFields = { start_date?: string; due_date?: string };

// Build local calendar days without a time zone shift.
export function dueDayWords(day: string, showYear = false, weekday = true) {
  const [year, month, date] = day.split('-').map(Number);
  const value = new Date(year, month - 1, date);
  const prefix = weekday ? value.toLocaleDateString(undefined, { weekday: 'short' }) + ' ' : '';
  return prefix + value.toLocaleDateString(undefined, { day: 'numeric', month: 'short', ...(showYear && { year: 'numeric' }) });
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
  const parts = /^(Due |Overdue)( · )?(\S+ )(.+)$/.exec(text);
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

// DateSummary is the request page's line of dates, with a warning on a request past its due date that is not Done.
export function DateSummary({ start, due, done }: { start?: string; due?: string; done: boolean }) {
  if (!start && !due) return <>None set</>;
  if (!due) return <>From {dueDayWords(start!)}</>;
  const words = dueWords(due, done);
  return <>{start && start !== due && `${dueDayWords(start)} – `}{dueDayWords(due)}{words?.overdue && <strong className="ticket-due is-overdue"> · Overdue</strong>}</>;
}

// writeDates saves a request's dates ('' clears one) and shows the saved dates. A refusal throws with the reason to show.
async function writeDates(threadID: string, dates: Required<DateFields>, csrf: string, changed: (fields: DateFields) => void) {
  let response: Response;
  try {
    response = await fetch(`/ui/api/v1/threads/${encodeURIComponent(threadID)}/due-date`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
      credentials: 'same-origin',
      cache: 'no-store',
      body: JSON.stringify({ start_date: dates.start_date || null, due_date: dates.due_date || null }),
    });
  } catch {
    throw new Error('The dates were not saved. Check your connection, then try again.');
  }
  if (!response.ok) throw new Error('The dates were not saved. Try again.');
  const saved = await response.json() as DateFields;
  changed({ start_date: saved.start_date, due_date: saved.due_date });
}

export function DueDateInput({ id, value, disabled, readOnly, changed, min, max, typed }: { id: string; value: string; disabled?: boolean; readOnly?: boolean; changed: (day: string) => void; min?: string; max?: string; typed?: InputHTMLAttributes<HTMLInputElement> }) {
  return <span className="date-field"><Icon name="digest" /><input id={id} type="date" value={value} min={min} max={max} disabled={disabled} readOnly={readOnly} {...typed} onChange={(event) => changed(event.currentTarget.value)} /></span>;
}

// ThreadDatesControl sets or clears a request's start and due date. Only its submitter, the owner or an operator may change them; everyone else sees them in the summary line.
export function ThreadDatesControl({ threadID, start = '', due = '', canChange, csrf, changed }: {
  threadID: string;
  start?: string;
  due?: string;
  canChange: boolean;
  csrf: string;
  changed: (fields: DateFields) => void;
}) {
  const [choice, setChoice] = useState({ start_date: start, due_date: due });
  const [pending, setPending] = useState(false);
  // A browser reports half a typed date as a whole one: the first digit of 2026 reads as the year 2.
  const typing = useRef(false);
  // A date that changed elsewhere shows at once, and leaves the other as it was picked here.
  useEffect(() => { setChoice((last) => ({ ...last, start_date: start })); }, [start, threadID]);
  useEffect(() => { setChoice((last) => ({ ...last, due_date: due })); }, [due, threadID]);
  const wrongOrder = choice.due_date && choice.start_date > choice.due_date && 'Start must be on or before the due date.';
  useAnnounce(canChange && wrongOrder, 'assertive');
  if (!canChange) return null;
  async function send(next: Required<DateFields>) {
    if (pending) return;
    typing.current = false;
    setChoice(next);
    if (next.start_date && next.due_date && next.start_date > next.due_date) return;
    if (next.start_date === start && next.due_date === due) return;
    setPending(true);
    const previous = { start_date: start, due_date: due };
    const outcome = await runAction({
      label: next.start_date || next.due_date ? 'Dates saved.' : 'Dates cleared.',
      run: () => writeDates(threadID, next, csrf, changed),
      // Undo writes the previous dates back, even after the sheet has closed.
      undo: () => writeDates(threadID, previous, csrf, changed),
      target: `thread:${threadID}`,
    });
    setPending(false);
    if (!outcome.ok) setChoice(previous);
  }
  // A picked day saves at once; a typed one waits for Enter or for the person to leave the field.
  function pick(field: keyof DateFields, day: string) {
    const next = { ...choice, [field]: day };
    if (typing.current) setChoice(next); else void send(next);
  }
  function finish(input: HTMLInputElement) {
    if (!typing.current) return;
    const whole = !input.validity.badInput && (!input.value || input.value >= '1000');
    if (whole) return void send(choice);
    typing.current = false;
    setChoice({ start_date: start, due_date: due });
  }
  const typed = {
    onPointerDown: () => { typing.current = false; },
    onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === 'Enter') { event.preventDefault(); finish(event.currentTarget); }
      else if (/^(\d|Backspace|Delete|Arrow(Up|Down))$/.test(event.key)) typing.current = true;
    },
    onBlur: (event: FocusEvent<HTMLInputElement>) => {
      // The buttons below save the dates themselves.
      if (!(event.relatedTarget as Element | null)?.closest('.thread-owner-actions')) finish(event.currentTarget);
    },
  };
  function quickDate(offset: number) {
    const day = new Date();
    day.setDate(day.getDate() + offset);
    const value = localDay(day);
    return <button type="button" className="secondary" disabled={pending || choice.start_date > value} onClick={() => void send({ ...choice, due_date: value })}>{offset ? 'Tomorrow' : 'Today'}</button>;
  }
  return (
    <div className="thread-owner thread-due">
      <div className="thread-dates">
        <div><label htmlFor="thread-start-input">Start date</label>
          <DueDateInput id="thread-start-input" value={choice.start_date} max={choice.due_date || undefined} readOnly={pending} typed={typed} changed={(day) => pick('start_date', day)}/></div>
        <div><label htmlFor="thread-due-input">Due date</label>
          <DueDateInput id="thread-due-input" value={choice.due_date} min={choice.start_date || undefined} readOnly={pending} typed={typed} changed={(day) => pick('due_date', day)}/></div>
      </div>
      <div className="thread-owner-actions">
        {quickDate(0)}{quickDate(1)}
        {(start || due) && <button type="button" className="secondary" disabled={pending} onClick={() => void send({ start_date: '', due_date: '' })}>Clear dates</button>}
        {wrongOrder && <span className="error">{wrongOrder}</span>}
      </div>
    </div>
  );
}
