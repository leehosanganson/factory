import { Fragment, useState, type ReactNode } from 'react';
import { Hint } from './hint';
import { Icon } from './icons';

// The server stores five-field cron in UTC. These helpers let people choose a plain repeat in
// their own time and read stored cron back in their own time. Conversions use today's UTC
// offset, so after a daylight-saving change a stored time moves by an hour in local time.

type Repeat = 'days' | 'hourly' | 'custom';
type Plan = { repeat: Repeat; time: string; days: number[]; cron: string };

const dayNames = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
// A week is drawn from Monday, so the weekend stands together at its end.
const week = [1, 2, 3, 4, 5, 6, 0];
const weekdays = [1, 2, 3, 4, 5];
const simpleCron = /^(\d{1,2}) (\d{1,2}|\*) \* \* (\*|[0-6](?:-[0-6])?(?:,[0-6](?:-[0-6])?)*)$/;
const monthlyCron = /^(\d{1,2}) (\d{1,2}) (\d{1,2}) \* \*$/;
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

// cronDays lists the days of a cron day field in order, such as 1,3-5; null means a range that runs backwards.
function cronDays(field: string) {
  if (field === '*') return [0, 1, 2, 3, 4, 5, 6];
  const days = new Set<number>();
  for (const part of field.split(',')) {
    const [first, last = first] = part.split('-').map(Number);
    if (last < first) return null;
    for (let day = first; day <= last; day++) days.add(day);
  }
  return [...days].sort((a, b) => a - b);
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
  const stored = cronDays(match[3]);
  if (!stored) return null;
  // null is every day.
  return { hourly: false as const, local, days: stored.length === 7 ? null : stored.map((day) => (day + shift + 7) % 7).sort((a, b) => a - b) };
}

// monthlyView reads one UTC time on one day of every month. Days that some months lack, and times that fall on another
// date for the reader, have no plain reading, because the reader's own date would then change from month to month.
function monthlyView(cron: string, now: Date) {
  const [, minute, hour, day] = (monthlyCron.exec(cron.trim()) ?? []).map(Number);
  if (!day || day > 28 || hour > 23 || minute > 59) return null;
  const local = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), hour, minute));
  return dayShift(local) ? null : { local, day };
}

function daysWords(days: number[] | null) {
  if (!days) return 'Every day';
  if (days.join() === weekdays.join()) return 'Every weekday';
  const names = week.filter((day) => days.includes(day)).map((day) => dayNames[day]);
  return `Every ${names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names[0]}`;
}

// everyView reads "every N minutes", all the time or limited to weekdays or some hours, and is null for anything else.
// The limits are UTC hours and days, so they are named only where they are whole hours and days for the reader too.
function everyView(cron: string, now: Date) {
  const match = /^\*(?:\/(\d{1,2}))? (?:\*|(\d{1,2})-(\d{1,2})) \* \* (?:\*|([0-6])-([0-6]))$/.exec(cron.trim());
  if (!match) return null;
  const [step, first, last, firstDay, lastDay] = [match[1] ?? 1, match[2] ?? 0, match[3] ?? 23, match[4] ?? 0, match[5] ?? 6].map(Number);
  if (step < 1 || step > 30 || 60 % step || last > 23 || first > last || firstDay > lastDay) return null;
  const allDay = first === 0 && last === 23;
  const allDays = firstDay === 0 && lastDay === 6;
  if (allDay && allDays) return { step, days: null };
  if (now.getTimezoneOffset() % 60) return null;
  const at = (hour: number, minute: number) => new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), hour, minute));
  const [from, to] = [at(first, 0), at(last, 60 - step)];
  const hours = allDay ? undefined : [from, to].map(clockWords);
  if (allDays) return { step, days: null, hours };
  // Hours that go past the reader's midnight belong to two of their days, so the days have no plain name.
  if (from.getDate() !== to.getDate()) return null;
  return firstDay - dayShift(from) === 1 && lastDay - dayShift(from) === 5 ? { step, days: weekdays, hours } : null;
}

function everyWords(cron: string, now: Date) {
  const view = everyView(cron, now);
  if (!view) return '';
  const every = `${view.step === 1 ? 'every minute' : `every ${view.step} minutes`}${view.hours ? ` from ${view.hours.join(' to ')}` : ''}`;
  return view.days ? `Every weekday, ${every}` : `E${every.slice(1)}`;
}

// plainCron says whether the schedule sheet can draw this cron; anything else is custom timing there.
export const plainCron = (cron: string, now = new Date()) => !!localView(cron, now);

// customTiming names a cron that has no plain reading.
export const customTiming = 'Custom timing';

// describeCron says when a stored UTC cron runs, in the reader's own time.
export function describeCron(cron: string, now = new Date()) {
  const view = localView(cron, now);
  const monthly = monthlyView(cron, now);
  if (monthly) return `Every month on day ${monthly.day} at ${clockWords(monthly.local)}`;
  if (!view) return everyWords(cron, now) || customTiming;
  if (view.hourly) return view.minute === 0 ? 'Every hour, on the hour' : `Every hour, at ${view.minute} minutes past`;
  return `${daysWords(view.days)} at ${clockWords(view.local)}`;
}

// nextRun finds when a simple UTC cron runs next; null means the page cannot tell, as for custom timing.
export function nextRun(cron: string, now = new Date()) {
  if (!localView(cron, now)) return null;
  const [minute, hour, , , days] = cron.trim().split(' ');
  const runs = cronDays(days) ?? [];
  for (let ahead = 0; ahead <= 8 * 24; ahead++) {
    const at = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), now.getUTCHours() + ahead, Number(minute)));
    if (at > now && (hour === '*' || at.getUTCHours() === Number(hour)) && runs.includes(at.getUTCDay())) return at;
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
  const custom = { repeat: 'custom' as const, time: '09:00', days: weekdays, cron };
  if (!view) return custom;
  if (view.hourly) return view.minute === 0 ? { ...custom, repeat: 'hourly' } : custom;
  return { ...custom, repeat: 'days', time: `${pad(view.local.getHours())}:${pad(view.local.getMinutes())}`, days: view.days ?? week };
}

function cronFromPlan(plan: Plan, now = new Date()) {
  if (plan.repeat === 'custom') return plan.cron.trim();
  const [hour, minute] = (plan.time || '09:00').split(':').map(Number);
  const local = new Date(now.getFullYear(), now.getMonth(), now.getDate(), plan.repeat === 'hourly' ? 0 : hour, plan.repeat === 'hourly' ? 0 : minute);
  if (plan.repeat === 'hourly') return `${local.getUTCMinutes()} * * * *`;
  const at = `${local.getUTCMinutes()} ${local.getUTCHours()} * *`;
  if (plan.days.length === 7) return `${at} *`;
  const shift = dayShift(local);
  const days = plan.days.map((day) => (day + shift + 7) % 7).sort((a, b) => a - b);
  const [first, last] = [days[0], days[days.length - 1]];
  return `${at} ${days.length > 1 && last - first === days.length - 1 ? `${first}-${last}` : days.join()}`;
}

// Fact is one piece of a row's quiet line. A tone colours words that already say what is wrong.
export type Fact = string | { words: string; tone: 'warn' | 'bad' };

// Facts is a row's one quiet line. Each fact stays whole and carries the separator before it, which is real text for
// copying and screen readers; the styles hide it where a line starts.
export function Facts({ facts }: { facts: Fact[] }) {
  return <p className="schedule-facts">{facts.map((fact, index) => <Fragment key={index}>{index > 0 && ' '}<bdi>{index > 0 && <i>· </i>}{typeof fact === 'string' ? <span>{fact}</span> : <span data-tone={fact.tone}>{fact.words}</span>}</bdi></Fragment>)}</p>;
}

// DayMarks draws the days a schedule runs as a week of dots from Monday; null is every day.
export function DayMarks({ days }: { days: number[] | null }) {
  return <span className="day-marks">{week.map((day) => <i key={day} data-on={!days || days.includes(day) || undefined}/>)}</span>;
}

// DayLetters names the columns of the dots once, above the rows.
export function DayLetters() {
  return <span className="day-letters" aria-hidden="true">{week.map((day) => <i key={day}>{dayNames[day][0]}</i>)}</span>;
}

// ScheduleWhen is the picture of when a schedule runs: its days as dots, then its time. A day of the month gets a
// calendar leaf, and timing with no plain reading is a calendar with its next run. label says the same in words.
export function ScheduleWhen({ cron, next, label }: { cron: string; next: string; label: string }) {
  const now = new Date();
  const view = localView(cron, now);
  const every = view ? null : everyView(cron, now);
  const monthly = monthlyView(cron, now);
  return <span className="schedule-when" role="img" aria-label={label} title={label}>
    {view?.hourly ? <><DayMarks days={null}/><span>Hourly{view.minute > 0 && ` :${pad(view.minute)}`}</span></>
      : view ? <><DayMarks days={view.days}/><span>{clockWords(view.local)}</span></>
        : every ? <><DayMarks days={every.days}/><span>Every {every.step} min{every.hours && <><br/>{every.hours.join('–')}</>}</span></>
          : monthly ? <><span className="month-mark"><b>{monthly.day}</b>Monthly</span><span>{clockWords(monthly.local)}</span></>
            : <span className="custom-mark"><Icon name="digest"/>{next.replace(/^next (.)/, (_, first: string) => first.toUpperCase())}</span>}
  </span>;
}

// SchedulePicker draws when a schedule runs, as days to press and a time, and submits the UTC cron as the form field
// "cron". Hourly and Custom take the place of the days.
export function SchedulePicker({ id, initialCron, run, children }: { id: string; initialCron?: string; run: 'First' | 'Next' | 'Paused'; children: ReactNode }) {
  const [plan, setPlan] = useState<Plan>(() => initialCron ? planFromCron(initialCron, new Date()) : { repeat: 'days', time: '09:00', days: weekdays, cron: '' });
  const now = new Date();
  const cron = cronFromPlan(plan);
  const update = (change: Partial<Plan>) => setPlan((current) => ({ ...current, ...change, cron: change.repeat === 'custom' && current.repeat !== 'custom' ? cronFromPlan(current) : change.cron ?? current.cron }));
  // The last pressed day stays pressed, so there is always a day to run on.
  const press = (day: number) => {
    const days = plan.days.includes(day) ? plan.days.filter((item) => item !== day) : [...plan.days, day];
    if (days.length) update({ days });
  };
  const next = run === 'Paused' ? null : nextRun(cron, now);
  const day = next && dayWords(next, now).replace(/^./, (first) => first.toUpperCase());
  // The time is said only where the form does not already show it.
  const time = next && (plan.repeat !== 'days' || plan.time !== `${pad(next.getHours())}:${pad(next.getMinutes())}`) ? clockWords(next) : '';
  const said = plan.repeat === 'custom' && everyWords(cron, now);
  return <div className="schedule-picker">
    <div className="schedule-kind" role="radiogroup" aria-label="How often" id={`${id}-repeat`}>
      {([['days', 'Days'], ['hourly', 'Hourly'], ['custom', 'Custom']] as const).map(([value, label]) => <label key={value}>
        <input type="radio" name={`${id}-kind`} value={value} checked={plan.repeat === value} onChange={() => update({ repeat: value })}/>{label}
      </label>)}
    </div>
    <div className="schedule-times">
      {plan.repeat === 'days' && <>
        <div className="day-picks" role="group" aria-label="Days">
          {week.map((item) => <button key={item} type="button" aria-label={dayNames[item]} title={dayNames[item]} aria-pressed={plan.days.includes(item)} onClick={() => press(item)}>{dayNames[item][0]}</button>)}
        </div>
        <label className="visually-hidden" htmlFor={`${id}-time`}>Time</label>
        <input id={`${id}-time`} type="time" required value={plan.time} onChange={(event) => update({ time: event.target.value })}/>
      </>}
      {plan.repeat === 'custom' && <>
        <label className="visually-hidden" htmlFor={`${id}-cron`}>Cron (UTC)</label>
        <input id={`${id}-cron`} name="cron" maxLength={128} required autoComplete="off" placeholder="0 9 * * 1-5" aria-describedby={`${id}-cron-help`} value={plan.cron} onChange={(event) => update({ cron: event.target.value })}/>
        <span className="muted" aria-hidden="true">UTC</span>
        <Hint id={`${id}-cron-help`} label="About cron">In order: minute, hour, day, month, weekday.</Hint>
      </>}
      {(next || said || run === 'Paused') && <p className="schedule-preview">
        <Hint icon="clock" id={`${id}-zone`} label="Time zone">{`In ${zoneWords()}.${plan.repeat === 'days' && observesDaylightSaving(now) ? ' After a daylight-saving change it runs an hour earlier or later.' : ''}`}</Hint>
        <span>{run === 'Paused' ? 'Paused' : <>{said && `${said}${next ? ', ' : ''}`}{next && <><span className="visually-hidden">{run} run </span><time dateTime={next.toISOString()}>{day}{time && `, ${time}`}</time></>}</>}</span>
      </p>}
    </div>
    {plan.repeat !== 'custom' && <input type="hidden" name="cron" value={cron}/>}
    {children}
  </div>;
}
