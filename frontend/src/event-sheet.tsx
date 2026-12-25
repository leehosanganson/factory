import { useRef, useState, type FormEvent } from 'react';
import { runAction } from './actions';
import { useAnnounce } from './announcer';
import { api, idempotency, type ApiError } from './api';
import { longDay, shortWeekday, weekday } from './calendar-days';
import type { CalendarEvent, Occurrence, Repeat } from './calendar-event';
import { complete, fieldsOf, follow, moveEvent, oneDay, otherDays, rebase, withClock, withoutClock, type Clock, type EventFields, type Shift } from './calendar-layout';
import { FolderName, useFolderLabel } from './folder-names';
import { Icon, IconButton } from './icons';
import { confirmLayer, Sheet } from './layer';
import { useProjectOptions } from './repository-field';
import { Select } from './select';

export const viewerZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
export const saveEvent = (event: Pick<CalendarEvent, 'id' | 'revision'>, fields: EventFields, csrf: string) => sendEvent('PUT', `/${encodeURIComponent(event.id)}`, { ...fields, revision: event.revision }, csrf);
function sendEvent(method: string, path: string, body: object, csrf: string, key?: string) {
  return reached(api<CalendarEvent>(`/v1/events${path}`, {
    method, headers: { 'Content-Type': 'application/json', ...(key && { 'Idempotency-Key': key }) }, body: JSON.stringify(body),
  }, csrf));
}
// reached says in words that no answer came.
export const reached = <T,>(answer: Promise<T>) => answer.catch((error: unknown) => {
  throw error instanceof TypeError ? new Error('Could not reach Factory. Check your connection, then try again.') : error;
});

// EventDraft is what the sheet opens with: fields for a new event, or an event on one of its days. moved is how far it
// was dragged before.
export type EventDraft = { fields: EventFields } | { shown: Occurrence; moved?: Shift };

const ordinal = (day: number) => `${day}${day % 10 === 1 && day !== 11 ? 'st' : day % 10 === 2 && day !== 12 ? 'nd' : day % 10 === 3 && day !== 13 ? 'rd' : 'th'}`;
function repeatWords(start: string, chosen?: Repeat): [Repeat, string][] {
  const day = start.slice(0, 10), valid = /^\d{4}-\d{2}-\d{2}$/.test(day);
  return [['', 'Never'], ['day', 'Every day'], ...(!valid || weekday(day) < 5 || chosen === 'weekday' ? [['weekday', 'Monday to Friday'] as [Repeat, string]] : []),
    ['week', valid ? `Every ${longDay(day).split(' ')[0]}` : 'Every week'], ['month', valid ? `Monthly on the ${ordinal(Number(day.slice(8)))}` : 'Every month'], ['year', 'Every year']];
}

// EventSheet tells saved about the event as it is now, or about nothing after it was deleted.
export function EventSheet({ draft, close, saved, returnFocus, csrf, repositories }: { draft: EventDraft; close: () => void; saved: (event?: CalendarEvent) => void; returnFocus: () => HTMLElement | null; csrf: string; repositories: string[] }) {
  const [shown, setShown] = useState('shown' in draft ? draft.shown : undefined);
  const event = shown?.event, repeats = !!event?.repeat;
  const [whole, setWhole] = useState(false);
  // stored is what the server has for the day that is open, or for all days.
  const stored = ({ event, occurrence }: Occurrence, all: boolean) => event.repeat && !all ? oneDay(event, occurrence) : fieldsOf(event);
  const [fields, setFields] = useState(() => {
    if (!shown) return (draft as { fields: EventFields }).fields;
    return 'moved' in draft && draft.moved ? moveEvent(stored(shown, false), draft.moved) : stored(shown, false);
  });
  const [touched, setTouched] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState('');
  const [gone, setGone] = useState(false);
  const clock = useRef<Clock>({ start: '09:00', end: '10:00', midnight: false, time_zone: viewerZone() });
  const sent = useRef({ body: '', key: '' });
  const title = useRef<HTMLInputElement>(null);
  const folderLabel = useFolderLabel();
  const { options } = useProjectOptions(fields.repository && !repositories.includes(fields.repository) ? [fields.repository, ...repositories] : repositories);
  const wrong = gone ? 'Somebody deleted this event.' : error;
  useAnnounce(wrong, 'assertive');

  const change = (more: Partial<EventFields>) => { setFields((last) => ({ ...last, ...more })); setTouched(true); setError(''); };
  function choose(all: boolean) {
    if (all === whole) return;
    setWhole(all); setFields(otherDays(stored(shown!, whole), fields, stored(shown!, all))); setError('');
  }
  function setAllDay(all: boolean) {
    if (!all) { change(withClock(fields, clock.current)); return; }
    const [without, last] = withoutClock(fields);
    clock.current = last; change(without);
  }
  const setStart = (start: string) => {
    // A date field that is being typed is empty for a moment.
    change(complete(fields) && complete({ start, end: fields.end }) ? follow(fields, start) : { start });
  };

  async function leave() {
    if (pending) return;
    if (touched && !await confirmLayer({ title: event ? 'Discard your changes?' : 'Discard this event?', body: fields.title.trim() || 'It is not saved.', action: 'Discard', danger: true })) return;
    close();
  }
  async function failed(failure: unknown) {
    const missing = (failure as ApiError).status === 404;
    if (event && (missing || (failure as ApiError).code === 'conflict')) {
      // The form goes on from the event as it is now, with what this person wrote on top. One day of a series can be
      // missing while the event is still there.
      try {
        const now = await reached(api<CalendarEvent>(`/v1/events/${encodeURIComponent(event.id)}`));
        const all = whole || !repeats, next = { ...shown!, event: now, ...((!repeats || !now.repeat) && { occurrence: now.start.slice(0, 10) }) };
        setShown(next); setWhole(all); setFields((written) => rebase(stored(shown!, whole), written, stored(next, all)));
        setError(missing && now.repeat && !all ? `This event no longer takes place on ${longDay(next.occurrence)}. Choose All days to change the others.`
          : `Somebody changed this event since you opened it. ${touched || 'moved' in draft ? 'What you wrote is kept. ' : ''}Look at it, then try again.`);
        return;
      } catch (error) { failure = error; }
    }
    const { status, message } = failure as ApiError;
    setGone(!!event && status === 404);
    setError(message || 'The event was not saved. Try again.');
  }
  async function submit(submitted: FormEvent<HTMLFormElement>) {
    submitted.preventDefault();
    if (pending) return;
    if (fields.all_day ? fields.end < fields.start : fields.end <= fields.start) { setError('The end must be after the start.'); return; }
    if (fields.repeat === 'weekday' && weekday(fields.start.slice(0, 10)) > 4) { setError('An event from Monday to Friday must start on one of those days.'); return; }
    const body: EventFields = { ...fields, title: fields.title.trim(), repeat_until: fields.repeat ? fields.repeat_until : '' };
    setPending(true); setError('');
    const outcome = await runAction({
      label: event ? 'Event saved.' : 'Event added.', inlineFailure: true,
      run: () => {
        if (!event) {
          // The same words sent again after a lost answer make no second event.
          const text = JSON.stringify(body);
          if (sent.current.body !== text) sent.current = { body: text, key: idempotency() };
          return sendEvent('POST', '', body, csrf, sent.current.key);
        }
        if (!repeats || whole) return saveEvent(event, body, csrf);
        return sendEvent('PUT', `/${encodeURIComponent(event.id)}/occurrences/${shown!.occurrence}`, { ...body, revision: event.revision }, csrf);
      },
    });
    if (!outcome.ok) { await failed(outcome.error); setPending(false); return; }
    saved(outcome.value); close();
  }
  async function remove() {
    if (!event || pending) return;
    const one = repeats && !whole;
    if (!await confirmLayer({ title: 'Delete this event?', body: one ? `${event.title}, only ${longDay(shown!.occurrence)}` : repeats ? `${event.title}, all its days` : event.title, action: 'Delete', danger: true })) return;
    setPending(true); setError('');
    const outcome = await runAction({
      label: 'Event deleted.', inlineFailure: true,
      run: () => reached(api<null>(`/v1/events/${encodeURIComponent(event.id)}${one ? `/occurrences/${shown!.occurrence}` : ''}?revision=${event.revision}`, { method: 'DELETE' }, csrf)),
    });
    if (!outcome.ok) { await failed(outcome.error); setPending(false); return; }
    saved(); close();
  }

  const [startDay, startTime = ''] = fields.start.split('T'), [endDay, endTime = ''] = fields.end.split('T');
  const join = (day: string, time: string) => fields.all_day ? day : `${day}T${time}`;
  const readOnly = event && !event.can_edit;
  const otherZone = fields.time_zone && fields.time_zone !== viewerZone();
  return <Sheet open onClose={() => void leave()} className="request-composer event-sheet" labelledBy="event-sheet-title" initialFocus={() => readOnly ? null : title.current} returnFocus={returnFocus}>
    <h2 id="event-sheet-title">{readOnly ? event.title : event ? 'Event' : 'New event'}</h2>
    {readOnly ? <div className="event-facts">
      <p><Icon name="clock"/><span>{eventTime(oneDay(event, shown!.occurrence))}{event.repeat && <> · {repeatWords(event.start).find(([value]) => value === event.repeat)?.[1]}</>}{otherZone && <> ({zoneWords(fields.time_zone!)})</>}</span></p>
      {event.place && <p><Icon name="pin"/><span>{event.place}</span></p>}
      <p><Icon name="people"/><span>{event.repository ? <FolderName label={folderLabel(event.repository)}/> : 'Everyone'}</span></p>
      {event.notes && <p className="event-notes">{event.notes}</p>}
      <p className="muted">Added by {event.created_by.name}</p>
      <div className="composer-actions"><button type="button" className="secondary" onClick={close}>Close</button></div>
    </div> : <form autoComplete="off" onSubmit={(submitted) => void submit(submitted)}>
      {repeats && <div className="board-scope event-scope" role="group" aria-label="Which days to change">
        <button type="button" aria-pressed={!whole} disabled={pending} onClick={() => choose(false)}>Only {shortWeekday(shown!.occurrence)} {Number(shown!.occurrence.slice(8))}</button>
        <button type="button" aria-pressed={whole} disabled={pending} onClick={() => choose(true)}>All days</button>
      </div>}
      <label htmlFor="event-title">Title</label>
      <input id="event-title" ref={title} required maxLength={200} value={fields.title} onChange={(typed) => change({ title: typed.target.value })}/>
      <label className="event-all-day"><input type="checkbox" checked={fields.all_day} onChange={(typed) => setAllDay(typed.target.checked)}/> All day</label>
      <div className="event-times" data-all-day={fields.all_day || undefined}>
        <label htmlFor="event-start">Starts</label>
        <input id="event-start" type="date" required value={startDay} onChange={(typed) => setStart(join(typed.target.value, startTime))}/>
        {!fields.all_day && <input type="time" required aria-label="Start time" value={startTime} onChange={(typed) => setStart(join(startDay, typed.target.value))}/>}
        <label htmlFor="event-end">Ends</label>
        <input id="event-end" type="date" required min={startDay} value={endDay} onChange={(typed) => change({ end: join(typed.target.value, endTime) })}/>
        {!fields.all_day && <input type="time" required aria-label="End time" value={endTime} onChange={(typed) => change({ end: join(endDay, typed.target.value) })}/>}
      </div>
      {otherZone && <p className="muted">{zoneWords(fields.time_zone!)} time</p>}
      {(!repeats || whole) && <div className="event-pair">
        <div><label htmlFor="event-repeat">Repeats</label>
          <Select listboxLabel="Repeats" id="event-repeat" value={fields.repeat} onChange={(typed) => change({ repeat: typed.target.value as Repeat })}>
            {repeatWords(fields.start, fields.repeat).map(([value, words]) => <option key={value} value={value}>{words}</option>)}
          </Select></div>
        {fields.repeat && <div><label htmlFor="event-until">Until (optional)</label>
          <input id="event-until" type="date" min={startDay} value={fields.repeat_until} onChange={(typed) => change({ repeat_until: typed.target.value })}/></div>}
      </div>}
      <label htmlFor="event-shared">Shared with</label>
      <Select searchable projects listboxLabel="Shared with" id="event-shared" value={fields.repository} onChange={(typed) => change({ repository: typed.target.value })}>
        <option value="">Everyone</option>{options}
      </Select>
      <label htmlFor="event-place">Place (optional)</label>
      <input id="event-place" maxLength={200} value={fields.place} onChange={(typed) => change({ place: typed.target.value })}/>
      <label htmlFor="event-notes">Notes (optional)</label>
      <textarea id="event-notes" rows={3} maxLength={4000} value={fields.notes} onChange={(typed) => change({ notes: typed.target.value })}/>
      {wrong && <p className="error" data-message="error">{wrong}</p>}
      <div className="composer-actions">
        {event && <IconButton icon="trash" label="Delete event" className="danger-icon event-delete" disabled={pending || gone} onClick={() => void remove()}/>}
        <button type="button" className="secondary" disabled={pending} onClick={() => void leave()}>Cancel</button>
        <button type="submit" disabled={pending || gone}>{pending ? 'Saving…' : event ? 'Save' : 'Add event'}</button>
      </div>
    </form>}
  </Sheet>;
}

const zoneWords = (zone: string) => zone.split('/').at(-1)!.replaceAll('_', ' ');
function eventTime({ all_day, start, end }: EventFields) {
  const [startDay, startTime] = start.split('T'), [endDay, endTime] = end.split('T');
  if (startDay === endDay) return longDay(startDay) + (all_day ? '' : `, ${startTime} – ${endTime}`);
  return all_day ? `${longDay(startDay)} – ${longDay(endDay)}` : `${longDay(startDay)}, ${startTime} – ${longDay(endDay)}, ${endTime}`;
}
