import { Fragment, useState, type ReactNode } from 'react';
import { viewerZone, zoneName } from './dates';
import { Hint } from './hint';
import { Icon } from './icons';

// A schedule keeps five-field cron and the time zone whose clock it is read on. These helpers draw that cron as a plain
// repeat, and turn a plain repeat back into cron.

type Repeat = 'days' | 'hourly' | 'custom';
type Plan = { repeat: Repeat; time: string; days: number[]; cron: string; zone: string };

const dayNames = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
// A week is drawn from Monday, so the weekend stands together at its end.
const week = [1, 2, 3, 4, 5, 6, 0];
const weekdays = [1, 2, 3, 4, 5];
const simpleCron = /^(\d{1,2}) (\d{1,2}|\*) \* \* (\*|[0-6](?:-[0-6])?(?:,[0-6](?:-[0-6])?)*)$/;
const monthlyCron = /^(\d{1,2}) (\d{1,2}) (\d{1,2}) \* \*$/;
const dayLength = 86_400_000;
const pad = (value: number) => String(value).padStart(2, '0');
const clockWords = (hour: number, minute: number) => new Date(Date.UTC(2000, 0, 1, hour, minute)).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', timeZone: 'UTC' });

const zoneClocks = new Map<string, Intl.DateTimeFormat | null>();
// zoneClock is null for a zone this browser does not know; the server may know newer ones.
function zoneClock(zone: string) {
  if (!zoneClocks.has(zone)) {
    try { zoneClocks.set(zone, new Intl.DateTimeFormat('en-US', { timeZone: zone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric' })); }
    catch { zoneClocks.set(zone, null); }
  }
  return zoneClocks.get(zone) ?? null;
}

// wallTime is what a zone's clock and calendar show at a moment, kept in the UTC fields of a Date.
function wallTime(clock: Intl.DateTimeFormat, at: Date) {
  const part = Object.fromEntries(clock.formatToParts(at).map(({ type, value }) => [type, Number(value)]));
  return new Date(Date.UTC(part.year, part.month - 1, part.day, part.hour, part.minute, part.second));
}

// momentOf is when a zone's clock shows a time, as the server runs it: a time that comes twice is the first of the two,
// and a time the clock skips is the first moment after it.
function momentOf(clock: Intl.DateTimeFormat, wall: Date) {
  const offset = (at: number) => wallTime(clock, new Date(at)).getTime() - at;
  const [before, after] = [-dayLength, dayLength].map((away) => offset(wall.getTime() + away));
  for (const shift of [before, after]) if (offset(wall.getTime() - shift) === shift) return new Date(wall.getTime() - shift);
  let at = wall.getTime() - after;
  while (offset(at) !== after) at += 60_000;
  return new Date(at);
}

const sameZone = (one: string, other: string) => one === other || (zoneClock(one)?.resolvedOptions().timeZone ?? one) === (zoneClock(other)?.resolvedOptions().timeZone ?? other);

// otherZone names a schedule's zone where it is not the reader's own, and is empty where it is.
export const otherZone = (zone: string) => sameZone(zone, viewerZone()) ? '' : zoneName(zone);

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

// simpleView reads a cron that runs every hour, or once on some days of the week; null means the cron is not simple.
function simpleView(cron: string) {
  const match = simpleCron.exec(cron.trim());
  if (!match) return null;
  const [minute, hour] = [Number(match[1]), Number(match[2])];
  if (minute > 59) return null;
  // An hourly cron limited to some days has no plain reading here; keep it custom.
  if (match[2] === '*') return match[3] === '*' ? { hourly: true as const, minute } : null;
  const days = cronDays(match[3]);
  // null is every day.
  return hour > 23 || !days ? null : { hourly: false as const, hour, minute, days: days.length === 7 ? null : days };
}

// monthlyView reads one time on one day of every month. A day that some months lack has no plain reading.
function monthlyView(cron: string) {
  const [, minute, hour, day] = (monthlyCron.exec(cron.trim()) ?? []).map(Number);
  return !day || day > 28 || hour > 23 || minute > 59 ? null : { hour, minute, day };
}

function daysWords(days: number[] | null) {
  if (!days) return 'Every day';
  if (days.join() === weekdays.join()) return 'Every weekday';
  const names = week.filter((day) => days.includes(day)).map((day) => dayNames[day]);
  return `Every ${names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names[0]}`;
}

// everyView reads "every N minutes", all the time or limited to weekdays or some hours, and is null for anything else.
function everyView(cron: string) {
  const match = /^\*(?:\/(\d{1,2}))? (?:\*|(\d{1,2})-(\d{1,2})) \* \* (?:\*|([0-6])-([0-6]))$/.exec(cron.trim());
  if (!match) return null;
  const [step, first, last, firstDay, lastDay] = [match[1] ?? 1, match[2] ?? 0, match[3] ?? 23, match[4] ?? 0, match[5] ?? 6].map(Number);
  if (step < 1 || step > 30 || 60 % step || last > 23 || first > last) return null;
  const hours = first === 0 && last === 23 ? undefined : [clockWords(first, 0), clockWords(last, 60 - step)];
  if (firstDay === 0 && lastDay === 6) return { step, days: null, hours };
  return firstDay === 1 && lastDay === 5 ? { step, days: weekdays, hours } : null;
}

function everyWords(cron: string) {
  const view = everyView(cron);
  if (!view) return '';
  const every = `${view.step === 1 ? 'every minute' : `every ${view.step} minutes`}${view.hours ? ` from ${view.hours.join(' to ')}` : ''}`;
  return view.days ? `Every weekday, ${every}` : `E${every.slice(1)}`;
}

// plainCron says whether the schedule sheet can draw this cron; anything else is custom timing there.
export const plainCron = (cron: string) => !!simpleView(cron);

// customTiming names a cron that has no plain reading.
export const customTiming = 'Custom timing';

// describeCron says when a cron runs, on the clock of the schedule's zone.
export function describeCron(cron: string) {
  const view = simpleView(cron);
  const monthly = monthlyView(cron);
  if (monthly) return `Every month on day ${monthly.day} at ${clockWords(monthly.hour, monthly.minute)}`;
  if (!view) return everyWords(cron) || customTiming;
  if (view.hourly) return view.minute === 0 ? 'Every hour, on the hour' : `Every hour, at ${view.minute} minutes past`;
  return `${daysWords(view.days)} at ${clockWords(view.hour, view.minute)}`;
}

// describeSchedule adds the zone's name where the clock is not the reader's own.
export function describeSchedule({ cron, zone }: { cron: string; zone: string }) {
  const other = otherZone(zone);
  // Use the offset at the next annual run, not today's. Keep the saved clock intact for editing.
  const annual = /^(\d{1,2}) (\d{1,2}) (\d{1,2}) (\d{1,2}) \*$/.exec(cron.trim());
  if (annual) {
    const [, minute, hour, day, month] = annual.map(Number);
    const clock = zoneClock(zone);
    if (clock && minute < 60 && hour < 24 && day > 0 && month > 0 && month <= 12) {
      const now = new Date();
      const year = wallTime(clock, now).getUTCFullYear();
      for (const y of [year, year + 1]) {
        const wall = new Date(Date.UTC(y, month - 1, day, hour, minute));
        if (wall.getUTCMonth() !== month - 1 || (month === 2 && day === 29)) break;
        const at = momentOf(clock, wall);
        if (at >= now) return `Every year, ${at.toLocaleDateString([], { month: 'short', day: 'numeric' })} at ${clockWords(at.getHours(), at.getMinutes())}`;
      }
    }
  }
  return `${describeCron(cron)}${other && ` (${other})`}`;
}

// nextRun finds when a simple cron runs next; null means the page cannot tell, as for custom timing.
function nextRun(cron: string, zone: string, now: Date) {
  const view = simpleView(cron);
  const clock = zoneClock(zone);
  if (!view || !clock) return null;
  const today = wallTime(clock, now);
  for (let ahead = 0; ahead <= 8; ahead++) {
    const [days, hour] = view.hourly ? [0, today.getUTCHours() + ahead] : [ahead, view.hour];
    const wall = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() + days, hour, view.minute));
    if (!view.hourly && view.days && !view.days.includes(wall.getUTCDay())) continue;
    const at = momentOf(clock, wall);
    if (at > now) return at;
  }
  return null;
}

// dayWords names a coming day: today, tomorrow, or its short date. Both are wall times of one zone.
function dayWords(at: Date, now: Date) {
  const days = Math.floor(at.getTime() / dayLength) - Math.floor(now.getTime() / dayLength);
  return days === 0 ? 'today' : days === 1 ? 'tomorrow' : at.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric', timeZone: 'UTC' });
}

// nextWords says when a schedule runs next: the server's own time for it, or the page's reckoning when the server sent
// none or that time has passed. Custom timing cannot be reckoned here, so its run stays named for the minute in which it
// is being started. The hour is left out when the repeat already names it.
export function nextWords(cron: string, zone: string, sent?: string, now = new Date()) {
  const stored = sent ? new Date(sent) : null;
  const at = stored && stored > now ? stored : nextRun(cron, zone, now) ?? stored;
  const clock = zoneClock(zone);
  if (!at || !clock || now.getTime() - at.getTime() > 60_000) return '';
  const wall = wallTime(clock, at);
  const time = clockWords(wall.getUTCHours(), wall.getUTCMinutes());
  const view = simpleView(cron);
  if (view?.hourly) return `next at ${time}`;
  return `next ${dayWords(wall, wallTime(clock, now))}${view && clockWords(view.hour, view.minute) === time ? '' : ` at ${time}`}`;
}

function cronOnDays(hour: number, minute: number, picked: number[]) {
  const at = `${minute} ${hour} * *`;
  if (picked.length === 7) return `${at} *`;
  const days = [...picked].sort((a, b) => a - b);
  const [first, last] = [days[0], days[days.length - 1]];
  return `${at} ${days.length > 1 && last - first === days.length - 1 ? `${first}-${last}` : days.join()}`;
}

// inViewerZone moves a UTC cron to the reader's own clock, as that clock stands today; null means it cannot be moved.
function inViewerZone(cron: string, now: Date) {
  const view = simpleView(cron) ?? monthlyView(cron);
  const clock = zoneClock(viewerZone());
  if (!view || !clock) return null;
  const stored = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), 'hour' in view ? view.hour : 0, view.minute));
  const wall = wallTime(clock, stored);
  const [hour, minute] = [wall.getUTCHours(), wall.getUTCMinutes()];
  if ('hourly' in view && view.hourly) return `${minute} * * * *`;
  const shift = Math.floor(wall.getTime() / dayLength) - Math.floor(stored.getTime() / dayLength);
  if ('day' in view) {
    const moved = `${minute} ${hour} ${view.day + shift} * *`;
    return monthlyView(moved) && moved;
  }
  return cronOnDays(hour, minute, (view.days ?? week).map((day) => (day + shift + 7) % 7));
}

// onReaderClock is a saved schedule as its reader sees it. Schedules made before they kept a zone are in UTC, so where
// their cron can be moved it reads on the reader's own clock. Any other schedule keeps the clock it was made on.
export function onReaderClock({ cron, time_zone: zone = 'UTC' }: { cron: string; time_zone?: string }, now = new Date()) {
  const moved = sameZone(zone, 'UTC') && otherZone(zone) ? inViewerZone(cron, now) : null;
  return moved ? { cron: moved, zone: viewerZone() } : { cron, zone };
}

// planFrom is what the sheet opens with: the schedule as its row shows it.
function planFrom(saved: { cron?: string; time_zone?: string } | undefined, now: Date): Plan {
  const plan = { repeat: 'days' as Repeat, time: '09:00', days: weekdays, cron: '', zone: viewerZone() };
  if (!saved?.cron) return plan;
  const { cron, zone } = onReaderClock({ cron: saved.cron, time_zone: saved.time_zone }, now);
  const view = simpleView(cron);
  if (!view || (view.hourly && view.minute)) return { ...plan, repeat: 'custom', cron, zone };
  if (view.hourly) return { ...plan, repeat: 'hourly', cron, zone };
  return { repeat: 'days', time: `${pad(view.hour)}:${pad(view.minute)}`, days: view.days ?? week, cron, zone };
}

function cronFromPlan(plan: Plan) {
  if (plan.repeat === 'custom') return plan.cron.trim();
  if (plan.repeat === 'hourly') return '0 * * * *';
  const [hour, minute] = (plan.time || '09:00').split(':').map(Number);
  return cronOnDays(hour, minute, plan.days);
}

// Fact is one piece of a row's quiet line. A tone colours words that already say what is wrong, and
// an href is the ticket they are about.
export type Fact = string | { words: string; tone: 'warn' | 'bad'; href?: string };

// Facts is a row's one quiet line. Each fact stays whole and carries the separator before it, which is real text for
// copying and screen readers; the styles hide it where a line starts.
export function Facts({ facts }: { facts: Fact[] }) {
  return <p className="schedule-facts">{facts.map((fact, index) => <Fragment key={index}>{index > 0 && ' '}<bdi>{index > 0 && <i>· </i>}{typeof fact === 'string' ? <span>{fact}</span> : <span data-tone={fact.tone}>{fact.href ? <a href={fact.href} title="Open ticket">{fact.words}</a> : fact.words}</span>}</bdi></Fragment>)}</p>;
}

// Monday first; null means every day.
function DayMarks({ days }: { days: number[] | null }) {
  return <span className="day-marks" aria-hidden="true">{week.map((day) => <i key={day} data-on={!days || days.includes(day) || undefined}>{dayNames[day][0]}</i>)}</span>;
}

// ScheduleWhen is the picture of when a schedule runs: its days, then its time, and the zone's name where it is
// not the reader's own. A day of the month gets a calendar leaf, and timing with no plain reading is a calendar with its
// next run. An open ticket holds further runs until it closes.
export function ScheduleWhen({ cron, zone, next, timing, waiting }: { cron: string; zone: string; next: string; timing: string; waiting: boolean }) {
  const view = simpleView(cron);
  const every = view ? null : everyView(cron);
  const monthly = monthlyView(cron);
  const other = otherZone(zone);
  const named = other && <> <small>{other}</small></>;
  const annual = timing.startsWith('Every year,');
  const upcoming = monthly && next.endsWith(' at ' + clockWords(monthly.hour, monthly.minute)) ? next.replace(/ at .+$/, '') : next;
  const words = [timing, waiting ? 'waiting for ticket to close' : next].filter(Boolean).join(', ');
  return <span className="schedule-when" role="img" aria-label={words} title={words}>
    {view?.hourly ? <><DayMarks days={null}/><span>Hourly{view.minute > 0 && ` :${pad(view.minute)}`}{named}</span></>
      : view ? <><DayMarks days={view.days}/><span>{clockWords(view.hour, view.minute)}{named}</span></>
        : every ? <><DayMarks days={every.days}/><span>Every {every.step} min{every.hours && <><br/>{every.hours.join('–')}</>}{named}</span></>
          : monthly ? <><span className="month-mark"><b>{monthly.day}</b>Monthly</span><span>{clockWords(monthly.hour, monthly.minute)}{named}</span></>
            : <span className="custom-mark"><Icon name="digest"/><span>{annual || !next ? timing : <>{next.replace(/^next (.)/, (_, first: string) => first.toUpperCase())}{named}</>}</span></span>}
    {waiting && <span className="schedule-next">Waiting on ticket</span>}
    {next && (view || every || monthly) && <span className="schedule-next">{upcoming.replace(/^next (at )?/, 'Next: ')}</span>}
  </span>;
}

// SchedulePicker draws when a schedule runs, as days to press and a time, and submits the form fields "cron" and
// "time_zone". Hourly and Custom take the place of the days.
export function SchedulePicker({ id, saved, run, children }: { id: string; saved?: { cron?: string; time_zone?: string }; run: 'First' | 'Next' | 'Paused'; children: ReactNode }) {
  const [plan, setPlan] = useState<Plan>(() => planFrom(saved, new Date()));
  const now = new Date();
  const cron = cronFromPlan(plan);
  const update = (change: Partial<Plan>) => setPlan((current) => ({ ...current, ...change, cron: change.repeat === 'custom' && current.repeat !== 'custom' ? cronFromPlan(current) : change.cron ?? current.cron }));
  // Custom cron kept in UTC gives way to a plain repeat, which is chosen on the reader's own clock.
  const choose = (repeat: Repeat) => update({ repeat, ...(plan.repeat === 'custom' && repeat !== 'custom' && sameZone(plan.zone, 'UTC') ? { zone: viewerZone() } : {}) });
  // The last pressed day stays pressed, so there is always a day to run on.
  const press = (day: number) => {
    const days = plan.days.includes(day) ? plan.days.filter((item) => item !== day) : [...plan.days, day];
    if (days.length) update({ days });
  };
  const next = run === 'Paused' ? null : nextRun(cron, plan.zone, now);
  const clock = zoneClock(plan.zone);
  const wall = next && clock && wallTime(clock, next);
  const day = wall && dayWords(wall, wallTime(clock, now)).replace(/^./, (first) => first.toUpperCase());
  // The time is said only where the form does not already show it.
  const time = wall && (plan.repeat !== 'days' || plan.time !== `${pad(wall.getUTCHours())}:${pad(wall.getUTCMinutes())}`) ? clockWords(wall.getUTCHours(), wall.getUTCMinutes()) : '';
  const said = plan.repeat === 'custom' && everyWords(cron);
  const other = otherZone(plan.zone);
  return <div className="schedule-picker">
    <div className="schedule-kind" role="radiogroup" aria-label="How often" id={`${id}-repeat`}>
      {([['days', 'Days'], ['hourly', 'Hourly'], ['custom', 'Custom']] as const).map(([value, label]) => <label key={value}>
        <input type="radio" name={`${id}-kind`} value={value} checked={plan.repeat === value} onChange={() => choose(value)}/>{label}
      </label>)}
    </div>
    <div className="schedule-times">
      {plan.repeat === 'days' && <>
        <div className="day-picks" role="group" aria-label="Days">
          {week.map((item) => <button key={item} type="button" aria-label={dayNames[item]} title={dayNames[item]} aria-pressed={plan.days.includes(item)} onClick={() => press(item)}>{dayNames[item][0]}</button>)}
        </div>
        <label className="visually-hidden" htmlFor={`${id}-time`}>Time</label>
        <input id={`${id}-time`} type="time" required aria-describedby={other ? `${id}-clock` : undefined} value={plan.time} onChange={(event) => update({ time: event.target.value })}/>
      </>}
      {plan.repeat === 'custom' && <>
        <label className="visually-hidden" htmlFor={`${id}-cron`}>Cron</label>
        <input id={`${id}-cron`} name="cron" maxLength={128} required autoComplete="off" placeholder="0 9 * * 1-5" aria-describedby={`${id}-cron-help${other ? ` ${id}-clock` : ''}`} value={plan.cron} onChange={(event) => update({ cron: event.target.value })}/>
      </>}
      {other && <span className="muted" id={`${id}-clock`}>{other}</span>}
      {plan.repeat === 'custom' && <Hint id={`${id}-cron-help`} label="About cron">In order: minute, hour, day, month, weekday.</Hint>}
      {(next || said || run === 'Paused') && <p className="schedule-preview">
        <Hint icon="clock" id={`${id}-zone`} label="Time zone">{plan.zone}</Hint>
        <span>{run === 'Paused' ? 'Paused' : <>{said && `${said}${next ? ', ' : ''}`}{next && <><span className="visually-hidden">{run} run </span><time dateTime={next.toISOString()}>{day}{time && `, ${time}`}</time></>}</>}</span>
      </p>}
    </div>
    {plan.repeat !== 'custom' && <input type="hidden" name="cron" value={cron}/>}
    <input type="hidden" name="time_zone" value={plan.zone}/>
    {children}
  </div>;
}
