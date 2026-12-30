import { useId, useState } from 'react';
import { useClockWords } from './card-clock';
import { date, longAge, shortAge } from './dates';
import { Tooltip } from './icons';
import './updated.css';

// When an asset last changed. Lists and cards show Updated, an open asset shows UpdatedLine. Both take their words from
// one clock. A time that is missing or cannot be read shows nothing. by is who made that change, when Factory knows it.
const full = (time: string, by?: string) => date(time) + (by ? ` by ${by}` : '');

export function Updated({ time, by, className }: { time?: string; by?: string; className?: string }) {
  const stamp = Date.parse(time ?? '');
  const words = useClockWords(() => shortAge(stamp));
  return words ? <time className={className} dateTime={time} title={full(time!, by)}>{words}</time> : null;
}

// Resting on the line or focusing it shows the exact time in a tooltip. Pressing it puts that time in the line, which also
// works with a finger. Nothing here is a live region, so the clock never interrupts a screen reader.
export function UpdatedLine({ time, by }: { time?: string; by?: string }) {
  const [exact, setExact] = useState(false);
  const id = useId();
  const stamp = Date.parse(time ?? '');
  const age = useClockWords(() => Number.isFinite(stamp) ? longAge(stamp) : '');
  if (!age) return null;
  return <div className="updated-line">
    <button type="button" aria-describedby={id} onClick={() => setExact(!exact)}>
      <time dateTime={time}>{`Updated ${exact ? date(time!) : age}`}</time>{by && ` by ${by}`}
      {!exact && <Tooltip label={date(time!)}/>}
    </button>
    <span id={id} hidden>{date(time!)}</span>
  </div>;
}
