import { Select } from './select';
import { useState } from 'react';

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

// zoneWords names the reader's own zone once, for the time label and each run description:
// "your time zone: <name>". A browser set to UTC reads "your time zone: UTC", so UTC is not
// mistaken for the server's storage zone.
export function zoneWords() {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (!zone) return 'your time zone';
  return `your time zone: ${zone === 'Etc/UTC' ? 'UTC' : zone}`;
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
  if (sorted.join() === '1,2,3,4,5') return 'Every weekday (Monday to Friday)';
  if (sorted.length === 1) return `Every ${dayNames[sorted[0]]}`;
  return `Every ${sorted.map((day) => dayNames[day]).join(', ')}`;
}

// describeCron says when a stored UTC cron runs, in the reader's own time.
export function describeCron(cron: string, now = new Date()) {
  const view = localView(cron, now);
  if (!view) return 'Custom timing';
  if (view.hourly) return view.minute === 0 ? 'Every hour, on the hour' : `Every hour, at ${view.minute} minutes past`;
  return `${daysWords(view.days)} at ${clockWords(view.local)} (${zoneWords()})`;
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

// SchedulePicker renders plain repeat choices and submits the UTC cron as the form field "cron".
export function SchedulePicker({ id, initialCron }: { id: string; initialCron?: string }) {
  const [plan, setPlan] = useState<Plan>(() => initialCron ? planFromCron(initialCron, new Date()) : { repeat: 'weekdays', time: '09:00', day: 1, cron: '' });
  const cron = cronFromPlan(plan);
  const update = (change: Partial<Plan>) => setPlan((current) => ({ ...current, ...change, cron: change.repeat === 'custom' && current.repeat !== 'custom' ? cronFromPlan(current) : change.cron ?? current.cron }));
  return <div className="schedule-picker">
    <label htmlFor={`${id}-repeat`}>How often</label>
    <Select listboxLabel="How often" id={`${id}-repeat`} value={plan.repeat} onChange={(event) => update({ repeat: event.target.value as Repeat })}>
      <option value="weekdays">Every weekday (Monday to Friday)</option>
      <option value="daily">Every day</option>
      <option value="weekly">Once a week</option>
      <option value="hourly">Every hour</option>
      <option value="custom">Custom (cron, UTC)</option>
    </Select>
    {plan.repeat === 'weekly' && <><label htmlFor={`${id}-day`}>Day</label>
      <Select listboxLabel="Day" id={`${id}-day`} value={plan.day} onChange={(event) => update({ day: Number(event.target.value) })}>{dayNames.map((name, day) => <option key={name} value={day}>{name}</option>)}</Select></>}
    {['weekdays', 'daily', 'weekly'].includes(plan.repeat) && <><label htmlFor={`${id}-time`}>{`Time (${zoneWords()})`}</label>
      <input id={`${id}-time`} type="time" required value={plan.time} onChange={(event) => update({ time: event.target.value })}/></>}
    {plan.repeat === 'custom'
      ? <><label htmlFor={`${id}-cron`}>Cron (UTC)</label><input id={`${id}-cron`} name="cron" maxLength={128} required autoComplete="off" placeholder="0 9 * * 1-5" value={plan.cron} onChange={(event) => update({ cron: event.target.value })}/><span className="muted">Five fields in UTC (world time). Runs at most once a minute.</span></>
      : <input type="hidden" name="cron" value={cron}/>}
    {cron && <p className="muted schedule-preview">Runs: {describeCron(cron)}.{['weekdays', 'daily', 'weekly'].includes(plan.repeat) && observesDaylightSaving(new Date()) ? ' Factory keeps schedule times in UTC (world time), so after a daylight-saving change this runs an hour earlier or later in your time.' : ''}</p>}
  </div>;
}
