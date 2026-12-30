export const date = (value: string) => new Date(value).toLocaleString();
export const shortDate = (value: string) => new Date(value).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });

// viewerZone is the time zone this browser is set to; zoneName is a zone's short name, such as New York.
export const viewerZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
export const zoneName = (zone: string) => zone.split('/').at(-1)!.replaceAll('_', ' ');

// ageOf is the one rule for how old a time reads everywhere: minutes, hours, days, then after a month the day, and for an
// earlier year the month. A time ahead of this computer's clock is now.
function ageOf(time: number, now: number): { count: number; unit: 'min' | 'hour' | 'day' } | string {
  const minutes = Math.floor((now - time) / 60_000);
  if (minutes < 1) return { count: 0, unit: 'min' };
  if (minutes < 60) return { count: minutes, unit: 'min' };
  if (minutes < 24 * 60) return { count: Math.floor(minutes / 60), unit: 'hour' };
  const days = Math.floor(minutes / (24 * 60));
  if (days < 30) return { count: days, unit: 'day' };
  const thisYear = new Date(time).getFullYear() === new Date(now).getFullYear();
  return new Date(time).toLocaleDateString(undefined, { month: 'short', ...(thisYear ? { day: 'numeric' } : { year: 'numeric' }) });
}

// shortAge is the age for a list or a card: now, 5m, 3h, 2d, then the date.
export function shortAge(time: number, now = Date.now()) {
  if (!Number.isFinite(time)) return '';
  const age = ageOf(time, now);
  return typeof age === 'string' ? age : age.count ? age.count + age.unit[0] : 'now';
}

// updatedAgo is the same age inside a text: Just now, 5m ago, then the date.
export function updatedAgo(date: Date, now = Date.now()) {
  const age = shortAge(date.getTime(), now);
  return age === 'now' ? 'Just now' : /^\d+[mhd]$/.test(age) ? age + ' ago' : age;
}

// longAge is the same age in full words, for the line of an open asset: just now, 3 min ago, 1 hour ago, then the date.
export function longAge(time: number, now = Date.now()) {
  const age = ageOf(time, now);
  if (typeof age === 'string') return age;
  return age.count ? `${age.count} ${age.unit}${age.unit !== 'min' && age.count > 1 ? 's' : ''} ago` : 'just now';
}
