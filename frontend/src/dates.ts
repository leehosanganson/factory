export const date = (value: string) => new Date(value).toLocaleString();
export const shortDate = (value: string) => new Date(value).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });

// viewerZone is the time zone this browser is set to; zoneName is a zone's short name, such as New York.
export const viewerZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
export const zoneName = (zone: string) => zone.split('/').at(-1)!.replaceAll('_', ' ');

// shortAgo is a time for a narrow column: 5m or 3h, then the weekday within a week, then the date.
export function shortAgo(value: string, now = new Date()): string {
  const time = new Date(value);
  const minutes = Math.floor((now.getTime() - time.getTime()) / 60_000);
  if (Number.isNaN(minutes)) return '';
  if (minutes < 1) return 'now';
  if (minutes < 60) return minutes + 'm';
  if (minutes < 24 * 60) return Math.floor(minutes / 60) + 'h';
  if (minutes < 7 * 24 * 60) return time.toLocaleDateString(undefined, { weekday: 'short' });
  return time.toLocaleDateString(undefined, { year: time.getFullYear() === now.getFullYear() ? undefined : 'numeric', month: 'short', day: 'numeric' });
}
