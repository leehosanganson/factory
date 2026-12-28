import { Fragment, useState, type ReactNode } from 'react';
import { viewerZone } from './dates';
import { Hint } from './hint';
import { Icon } from './icons';
import { clockWords, cronFromPlan, dayNames, dayWords, everyView, everyWords, monthlyView, nextRun, otherZone, pad, planFrom, sameZone, simpleView, wallTime, week, zoneClock, type Plan, type Repeat } from './schedule-rules';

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
    <div className="segments" role="radiogroup" aria-label="How often" id={`${id}-repeat`}>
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
