import { Select } from './select';
import { Fragment, useState, type ReactNode } from 'react';

// The server stores five-field cron in UTC. These helpers let people choose a plain repeat in
// their own time and read stored cron back in their own time. Conversions use today's UTC
// offset, so after a daylight-saving change a stored time moves by an hour in local time.

type Repeat = 'weekdays' | 'daily' | 'weekly' | 'hourly' | 'custom';
type Plan = { repeat: Repeat; time: string; day: number; cron: string };

const dayNames = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const simpleCron = /^(\d{1,2}) (\d{1,2}|\*) \* \* (\*|[0-6](?:-[0-6])?)$/;
const pad = (value: number) => String(value).padStart(2, '0');
const dayShift = (local: Date) => Math.round((Date.UTC(local.getUTCFullYear(), local.getUTCMonth(), local.getUTCDate()) - Date.UTC(local.getFullYear(), local.getMonth(), local.getDate())) / 86400000);
const clockWords = (date: Date) => date.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });

// zoneWords names the reader's own zone, for the one line in the schedule sheet that says when it runs.
function zoneWords() {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  return zone ? `your time (${zone === 'Etc/UTC' ? 'UTC' : zone})` : 'your time';
}

function observesDaylightSaving(now: Date) {
  const year = now.getFullYear();
  return new Date(year, 0, 1).getTimezoneOffset() !== new Date(year, 6, 1).getTimezoneOffset();
}

// localView reads a simple UTC cron as local words; null means the cron is not simple.
function localView(cron: string, now: Date) {
  const match = simpleCron.exec(cron.trim());
  if (!match) return null;
  const minute = Number(match[1]);
  if (minute > 59) return null;
  if (match[2] === '*') {
    // An hourly cron limited to some days has no plain reading here; keep it custom.
    if (match[3] !== '*') return null;
    const local = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), 0, minute));
    return { hourly: true as const, minute: local.getMinutes() };
  }
  const hour = Number(match[2]);
  if (hour > 23) return null;
  const local = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), hour, minute));
  const shift = -dayShift(local);
  let days: number[] | null = null;
  if (match[3] !== '*') {
    const [first, last = first] = match[3].split('-').map(Number);
    if (last < first) return null;
    days = [];
    for (let day = first; day <= last; day++) days.push((day + shift + 7) % 7);
  }
  return { hourly: false as const, local, days };
}

function daysWords(days: number[] | null) {
  if (!days) return 'Every day';
  const sorted = [...days].sort((a, b) => a - b);
  if (sorted.join() === '1,2,3,4,5') return 'Every weekday';
  if (sorted.length === 1) return `Every ${dayNames[sorted[0]]}`;
  return `Every ${sorted.map((day) => dayNames[day]).join(', ')}`;
}

// everyWords reads "every N minutes", all the time or limited to weekdays or some hours, and is empty for anything else.
// The limits are UTC hours and days, so they are named only where they are whole hours and days for the reader too.
function everyWords(cron: string, now: Date) {
  const match = /^\*(?:\/(\d{1,2}))? (?:\*|(\d{1,2})-(\d{1,2})) \* \* (?:\*|([0-6])-([0-6]))$/.exec(cron.trim());
  if (!match) return '';
  const [step, first, last, firstDay, lastDay] = [match[1] ?? 1, match[2] ?? 0, match[3] ?? 23, match[4] ?? 0, match[5] ?? 6].map(Number);
  if (step < 1 || step > 30 || 60 % step || last > 23 || first > last || firstDay > lastDay) return '';
  const every = step === 1 ? 'every minute' : `every ${step} minutes`;
  const allDay = first === 0 && last === 23;
  const allDays = firstDay === 0 && lastDay === 6;
  if (allDay && allDays) return `E${every.slice(1)}`;
  if (now.getTimezoneOffset() % 60) return '';
  const at = (hour: number, minute: number) => new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), hour, minute));
  const [from, to] = [at(first, 0), at(last, 60 - step)];
  const hours = allDay ? '' : ` from ${clockWords(from)} to ${clockWords(to)}`;
  if (allDays) return `E${every.slice(1)}${hours}`;
  // Hours that go past the reader's midnight belong to two of their days, so the days have no plain name.
  if (from.getDate() !== to.getDate()) return '';
  const weekdays = firstDay - dayShift(from) === 1 && lastDay - dayShift(from) === 5;
  return weekdays ? `Every weekday, ${every}${hours}` : '';
}

// plainCron says whether the schedule sentence can say this cron; anything else is custom timing there.
export const plainCron = (cron: string, now = new Date()) => !!localView(cron, now);

// describeCron says when a stored UTC cron runs, in the reader's own time.
export function describeCron(cron: string, now = new Date()) {
  const view = localView(cron, now);
  if (!view) return everyWords(cron, now) || 'Custom timing';
  if (view.hourly) return view.minute === 0 ? 'Every hour, on the hour' : `Every hour, at ${view.minute} minutes past`;
  return `${daysWords(view.days)} at ${clockWords(view.local)}`;
}

// nextRun finds when a simple UTC cron runs next; null means the page cannot tell, as for custom timing.
export function nextRun(cron: string, now = new Date()) {
  if (!localView(cron, now)) return null;
  const [minute, hour, , , days] = cron.trim().split(' ');
  const [first, last = first] = days === '*' ? [0, 6] : days.split('-').map(Number);
  for (let ahead = 0; ahead <= 8 * 24; ahead++) {
    const at = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), now.getUTCHours() + ahead, Number(minute)));
    if (at > now && (hour === '*' || at.getUTCHours() === Number(hour)) && at.getUTCDay() >= first && at.getUTCDay() <= last) return at;
  }
  return null;
}

// dayWords names a coming day: today, tomorrow, or its short date.
function dayWords(at: Date, now: Date) {
  const midnight = (value: Date) => new Date(value.getFullYear(), value.getMonth(), value.getDate()).getTime();
  const days = Math.round((midnight(at) - midnight(now)) / 86400000);
  return days === 0 ? 'today' : days === 1 ? 'tomorrow' : at.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' });
}

// nextWords says when a schedule runs next: the server's own time for it, or the page's reckoning when the server sent
// none or that time has passed. Custom timing cannot be reckoned here, so its run stays named for the minute in which it
// is being started. The hour is left out when the repeat already names it.
export function nextWords(cron: string, sent?: string, now = new Date()) {
  const stored = sent ? new Date(sent) : null;
  const at = stored && stored > now ? stored : nextRun(cron, now) ?? stored;
  if (!at || now.getTime() - at.getTime() > 60_000) return '';
  const view = localView(cron, now);
  if (view?.hourly) return `next at ${clockWords(at)}`;
  const named = view && clockWords(view.local) === clockWords(at);
  return `next ${dayWords(at, now)}${named ? '' : ` at ${clockWords(at)}`}`;
}

function planFromCron(cron: string, now: Date): Plan {
  const view = localView(cron, now);
  const custom = { repeat: 'custom' as const, time: '09:00', day: 1, cron };
  if (!view) return custom;
  if (view.hourly) return view.minute === 0 ? { ...custom, repeat: 'hourly' } : custom;
  const time = `${pad(view.local.getHours())}:${pad(view.local.getMinutes())}`;
  const days = view.days?.slice().sort((a, b) => a - b).join();
  if (days === undefined) return { ...custom, repeat: 'daily', time };
  if (days === '1,2,3,4,5') return { ...custom, repeat: 'weekdays', time };
  if (view.days!.length === 1) return { ...custom, repeat: 'weekly', time, day: view.days![0] };
  return custom;
}

export function cronFromPlan(plan: Plan, now = new Date()) {
  if (plan.repeat === 'custom') return plan.cron.trim();
  const [hour, minute] = (plan.time || '09:00').split(':').map(Number);
  const local = new Date(now.getFullYear(), now.getMonth(), now.getDate(), plan.repeat === 'hourly' ? 0 : hour, plan.repeat === 'hourly' ? 0 : minute);
  if (plan.repeat === 'hourly') return `${local.getUTCMinutes()} * * * *`;
  const shift = dayShift(local);
  const at = `${local.getUTCMinutes()} ${local.getUTCHours()}`;
  if (plan.repeat === 'daily') return `${at} * * *`;
  if (plan.repeat === 'weekdays') return `${at} * * ${1 + shift}-${5 + shift}`;
  return `${at} * * ${(plan.day + shift + 7) % 7}`;
}

// Fact is one piece of a row's quiet line. A tone colours words that already say what is wrong.
export type Fact = string | { words: string; tone: 'warn' | 'bad' };

// Facts is a row's one quiet line. Each fact stays whole and carries the separator before it, which is real text for
// copying and screen readers; the styles hide it where a line starts.
export function Facts({ facts }: { facts: Fact[] }) {
  return <p className="schedule-facts">{facts.map((fact, index) => <Fragment key={index}>{index > 0 && ' '}<bdi>{index > 0 && <i>· </i>}{typeof fact === 'string' ? <span>{fact}</span> : <span data-tone={fact.tone}>{fact.words}</span>}</bdi></Fragment>)}</p>;
}

// WhenPart is one choice in the schedule sentence: a small joining word on screen, and the choice's own name for
// screen readers.
function WhenPart({ word, label, id, children }: { word: string; label: string; id: string; children: ReactNode }) {
  return <span className="when-part"><span aria-hidden="true">{word}</span><label className="visually-hidden" htmlFor={id}>{label}</label>{children}</span>;
}

// SchedulePicker reads as a sentence, such as "Repeats every week on Monday at 09:00 in website", and submits the UTC
// cron as the form field "cron". project is the sentence's last part.
export function SchedulePicker({ id, initialCron, run, project }: { id: string; initialCron?: string; run: 'First' | 'Next' | 'Paused'; project: ReactNode }) {
  const [plan, setPlan] = useState<Plan>(() => initialCron ? planFromCron(initialCron, new Date()) : { repeat: 'weekdays', time: '09:00', day: 1, cron: '' });
  const now = new Date();
  const cron = cronFromPlan(plan);
  const update = (change: Partial<Plan>) => setPlan((current) => ({ ...current, ...change, cron: change.repeat === 'custom' && current.repeat !== 'custom' ? cronFromPlan(current) : change.cron ?? current.cron }));
  const timed = ['weekdays', 'daily', 'weekly'].includes(plan.repeat);
  const next = nextRun(cron, now);
  return <div className="schedule-picker">
    <div className="schedule-sentence">
      <WhenPart word="Repeats" label="How often" id={`${id}-repeat`}>
        <Select listboxLabel="How often" id={`${id}-repeat`} value={plan.repeat} onChange={(event) => update({ repeat: event.target.value as Repeat })}>
          <option value="weekdays">every weekday</option>
          <option value="daily">every day</option>
          <option value="weekly">every week</option>
          <option value="hourly">every hour</option>
          <option value="custom">custom</option>
        </Select>
      </WhenPart>
      {plan.repeat === 'weekly' && <WhenPart word="on" label="Day" id={`${id}-day`}>
        <Select listboxLabel="Day" id={`${id}-day`} value={plan.day} onChange={(event) => update({ day: Number(event.target.value) })}>{dayNames.map((name, day) => <option key={name} value={day}>{name}</option>)}</Select>
      </WhenPart>}
      {timed && <WhenPart word="at" label="Time" id={`${id}-time`}>
        <input id={`${id}-time`} type="time" required value={plan.time} onChange={(event) => update({ time: event.target.value })}/>
      </WhenPart>}
      {plan.repeat === 'custom' && <WhenPart word="cron (UTC)" label="Cron (UTC)" id={`${id}-cron`}>
        <input id={`${id}-cron`} name="cron" maxLength={128} required autoComplete="off" placeholder="0 9 * * 1-5" aria-describedby={`${id}-cron-help`} value={plan.cron} onChange={(event) => update({ cron: event.target.value })}/>
      </WhenPart>}
      {project}
    </div>
    {plan.repeat !== 'custom' && <input type="hidden" name="cron" value={cron}/>}
    {plan.repeat === 'custom' && <p className="muted" id={`${id}-cron-help`}>In order: minute, hour, day, month, weekday.</p>}
    {run === 'Paused' ? <p className="muted schedule-preview">Paused, so nothing runs until you resume it.{timed && ` The time is ${zoneWords()}.`}</p> : next && <p className="muted schedule-preview">
      {plan.repeat === 'custom' && `${describeCron(cron, now)}. `}{run} run {dayWords(next, now)} at {clockWords(next)}, {zoneWords()}.
      {timed && observesDaylightSaving(now) ? ' After a daylight-saving change it runs an hour earlier or later.' : ''}
    </p>}
  </div>;
}
