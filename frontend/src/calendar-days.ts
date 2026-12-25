// Days are written YYYY-MM-DD, so comparing them as text orders them. Counting is done in UTC, where every day has 24
// hours: no time zone or summer time can shift a day.
const dayMs = 86_400_000;
const pad = (value: number) => String(value).padStart(2, '0');
const utc = (day: string) => Date.parse(`${day}T00:00:00Z`);

export const addDays = (day: string, count: number) => new Date(utc(day) + count * dayMs).toISOString().slice(0, 10);
export const daysBetween = (from: string, to: string) => Math.round((utc(to) - utc(from)) / dayMs);
// weekday is 0 on a Monday and 6 on a Sunday.
export const weekday = (day: string) => (new Date(utc(day)).getUTCDay() + 6) % 7;
export const weekStart = (day: string) => addDays(day, -weekday(day));
export const monthStart = (day: string) => day.slice(0, 8) + '01';

// addMonths goes to the same day of another month, or to its last day when it is shorter.
export function addMonths(day: string, count: number) {
  const [year, month, date] = day.split('-').map(Number);
  const last = new Date(Date.UTC(year, month + count, 0)).getUTCDate();
  return new Date(Date.UTC(year, month - 1 + count, Math.min(date, last))).toISOString().slice(0, 10);
}

// localDay and localMinutes read an instant on the viewer's clock.
export const localDay = (at: Date) => `${at.getFullYear()}-${pad(at.getMonth() + 1)}-${pad(at.getDate())}`;
export const localMinutes = (at: Date) => at.getHours() * 60 + at.getMinutes();

// monthDays are the whole weeks that show a month.
export function monthDays(day: string) {
  const first = weekStart(monthStart(day));
  const weeks = Math.ceil(daysBetween(first, addMonths(monthStart(day), 1)) / 7);
  return Array.from({ length: weeks * 7 }, (_, index) => addDays(first, index));
}
export const weekDays = (day: string) => Array.from({ length: 7 }, (_, index) => addDays(weekStart(day), index));

const words = (day: string, options: Intl.DateTimeFormatOptions) => new Date(utc(day)).toLocaleDateString('en-GB', { ...options, timeZone: 'UTC' });
export const monthWords = (day: string) => words(day, { month: 'long', year: 'numeric' });
export const longDay = (day: string) => words(day, { weekday: 'long', day: 'numeric', month: 'long' });
export const shortWeekday = (day: string) => words(day, { weekday: 'short' });
export const shortMonth = (day: string) => words(day, { month: 'short' });

// clockWords writes minutes since midnight as 09:30.
export const clockWords = (minutes: number) => `${pad(Math.floor(minutes / 60) % 24)}:${pad(minutes % 60)}`;
export const minutesOf = (clock: string) => Number(clock.slice(0, 2)) * 60 + Number(clock.slice(3, 5));

// weekWords names a week by its month, or by both when it lies in two.
export function weekWords(day: string) {
  const first = weekStart(day), last = addDays(first, 6);
  if (first.slice(0, 7) === last.slice(0, 7)) return monthWords(first);
  const year = first.slice(0, 4) === last.slice(0, 4) ? '' : ` ${first.slice(0, 4)}`;
  return `${shortMonth(first)}${year} – ${shortMonth(last)} ${last.slice(0, 4)}`;
}

// moveTime moves a wall-clock time (YYYY-MM-DDTHH:MM) by days and minutes.
export function moveTime(time: string, days: number, minutes = 0) {
  return new Date(Date.parse(`${time}:00Z`) + days * dayMs + minutes * 60_000).toISOString().slice(0, 16);
}
export const minutesBetween = (from: string, to: string) => Math.round((Date.parse(`${to}:00Z`) - Date.parse(`${from}:00Z`)) / 60_000);
