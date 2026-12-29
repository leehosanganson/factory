import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react';
import { runAction } from './actions';
import { announce, useAnnounce } from './announcer';
import { api } from './api';
import { addDays, addMonths, clockWords, daysBetween, localDay, localMinutes, longDay, monthDays, monthWords, shortMonth, shortWeekday, weekDays, weekWords } from './calendar-days';
import type { CalendarEvent } from './calendar-event';
import { eventKey, itemsOf, spoken, type CalendarAnswer, type Item } from './calendar-items';
import { fieldsOf, fitWeek, moveEvent, onDay, placeDay, placeWeek, shifted, timeWords, whenOn, wholeDays, type Shift } from './calendar-layout';
import { onCalendarNews } from './calendar-news';
import { viewerZone } from './dates';
import { EventSheet, reached, saveEvent, type EventDraft } from './event-sheet';
import { useFolderLabel } from './folder-names';
import { Icon, IconButton } from './icons';
import { Sheet, useLayer } from './layer';
import { caught, glide, Tracker } from './motion';
import { swallowClick } from './board-move';
import { ListError, LoadingRows, Page, QuietEmpty } from './page';
import { touchGrid } from './layout';
import { useNarrowScreen } from './phone-fold';
import { hueStyle } from './project-look';
import { Select } from './select';
import { requestStatus } from './status';
import './calendar.css';

type View = 'month' | 'week';
const viewKey = 'factory.calendar.view';
const savedView = (): View => { try { return localStorage.getItem(viewKey) === 'week' ? 'week' : 'month'; } catch { return 'month'; } };
// lastDay is where this person left the calendar, for the way back from a request.
let lastDay = '';

const newsWaitMs = 300, checkMs = 60_000;
const none: CalendarAnswer = { events: [], tickets: [], runs: [], truncated: false };

// useCalendar reads a range, and reads it again when something in it may have changed.
function useCalendar(from: string, to: string) {
  const known = useRef(new Map<string, CalendarAnswer>());
  const key = `${from}/${to}`, latest = useRef(key);
  const [seen, setSeen] = useState<{ key: string; answer: CalendarAnswer }>();
  const [failed, setFailed] = useState(false);
  const [pending, setPending] = useState(false);
  const asked = useRef(0), newest = useRef<Promise<void>>(undefined);
  useLayoutEffect(() => { latest.current = key; });
  // load ends when the calendar shows what the server had after it was called.
  const load = useCallback(() => newest.current = (async () => {
    const turn = ++asked.current, wanted = latest.current, [first, last] = wanted.split('/');
    setPending(true);
    try {
      const answer = await api<CalendarAnswer>(`/v1/calendar?from=${first}&to=${last}&time_zone=${encodeURIComponent(viewerZone())}`);
      if (turn !== asked.current) return newest.current;
      known.current.set(wanted, answer);
      setSeen({ key: wanted, answer }); setFailed(false);
    } catch {
      if (turn !== asked.current) return newest.current;
      setFailed(true);
    }
    setPending(false);
  })(), []);
  useEffect(() => { void load(); }, [key, load]);
  useEffect(() => {
    let wait: number | undefined;
    const soon = () => { window.clearTimeout(wait); wait = window.setTimeout(() => void load(), newsWaitMs); };
    const stop = onCalendarNews(soon);
    const timer = window.setInterval(() => { if (!document.hidden) void load(); }, checkMs);
    window.addEventListener('focus', soon);
    return () => { stop(); window.clearTimeout(wait); window.clearInterval(timer); window.removeEventListener('focus', soon); };
  }, [load]);
  const answer = seen?.key === key ? seen.answer : known.current.get(key);
  return { answer, failed, pending, load };
}

const canMove = (item: Item, operator: boolean) => item.kind === 'event' ? item.shown.event.can_edit
  : item.kind === 'ticket' && (operator || item.thread.mine !== false || item.thread.owner_mine === true);

const timed = (item: Item) => item.kind === 'run' && item.count > 1 ? `${item.count}×` : item.start === undefined ? '' : clockWords(item.start);

type Moving = { item: Item; shift: Shift; keys?: boolean };
type Handlers = {
  open: (item: Item) => void; anchor?: string; today: string; operator: boolean; moving?: Moving;
  press: (event: PointerEvent, item: Item) => void; key: (event: KeyboardEvent, item: Item) => void; clicked: () => boolean;
};

function overdue(item: Item, today: string) {
  return item.kind === 'ticket' && !!item.thread.due_date && item.to < today && !['done', 'stopped'].includes(requestStatus(item.thread).key);
}

// Thing is one item wherever it stands: a bar in a week, a block among the hours, or a line in a list.
function Thing({ item, className, tall, style, handlers, children }: { item: Item; className: string; tall?: boolean; style?: CSSProperties; handlers?: Handlers; children: ReactNode }) {
  const { open, operator = false, moving, press, key, clicked } = handlers ?? {};
  const movable = !!press && canMove(item, operator);
  const status = item.kind === 'ticket' ? requestStatus(item.thread) : undefined;
  const folderLabel = useFolderLabel();
  const folder = folderLabel(item.repository), project = item.repository && folder.text;
  const id = folder.project?.id ?? item.repository;
  const late = overdue(item, handlers!.today);
  const name = [spoken(item), status?.word, late && 'Overdue', project].filter(Boolean).join(', ');
  const props = {
    className: `calendar-item ${className}`, style: project ? { ...style, ...hueStyle(id) } : style,
    'data-late': late || undefined, 'data-anchor': handlers?.anchor === item.key || undefined,
    title: name, 'aria-label': name, 'data-item': item.key, 'data-kind': item.kind, 'data-tone': status?.tone, 'data-tall': tall || undefined,
    'data-done': status?.key === 'done' || undefined, 'data-moving': moving?.item.key === item.key || undefined,
    ...(movable && { onPointerDown: (event: PointerEvent) => press(event, item), onKeyDown: (event: KeyboardEvent) => key!(event, item), 'aria-keyshortcuts': 'Shift+ArrowLeft Shift+ArrowRight Shift+ArrowUp Shift+ArrowDown' }),
  };
  const mark = item.kind === 'event' && !className.includes('calendar-block') && <span className="calendar-stamp" aria-hidden="true"/>;
  if (item.kind === 'event') return <button type="button" {...props} onClick={() => { if (!clicked?.()) open!(item); }}>{mark}{children}
    {movable && (item.start === undefined || className === 'calendar-block') && style?.borderEndEndRadius !== 0 && <span aria-hidden="true" className="calendar-resize"/>}
  </button>;
  const href = item.kind === 'ticket' ? `#request/${encodeURIComponent(item.thread.id)}` : operator ? '#operations' : undefined;
  if (href) return <a {...props} href={href} draggable={false} onClick={(event) => { if (clicked?.()) event.preventDefault(); }}>{mark}{children}</a>;
  return <span role="note" {...props}>{mark}{children}</span>;
}

function Words({ item, time = timed(item) }: { item: Item; time?: string }) {
  return <>{item.kind === 'ticket' && <Icon name={requestStatus(item.thread).icon}/>}{item.kind === 'run' && <Icon name="clock"/>}
    {time && <span className="calendar-time">{time}</span>}<span className="calendar-name">{item.title}</span></>;
}


// MonthView shows whole weeks. Everything stands in one list, so that a thing keeps its focus when it moves to another week.
function MonthView({ day, today, items, handlers, add, more }: { day: string; today: string; items: Item[]; handlers: Handlers; add: (day: string) => void; more: (day: string) => void }) {
  const touch = useNarrowScreen(touchGrid);
  const headHeight = touch ? 46 : 32, laneHeight = touch ? 30 : 26;
  const days = useMemo(() => monthDays(day), [day]), weeks = days.length / 7;
  const grid = useRef<HTMLDivElement>(null);
  const [lanes, setLanes] = useState(3);
  useLayoutEffect(() => {
    const measure = () => setLanes(Math.max(1, Math.floor((grid.current!.clientHeight / weeks - headHeight - 2) / laneHeight)));
    const sizes = new ResizeObserver(measure);
    sizes.observe(grid.current!); measure();
    return () => sizes.disconnect();
  }, [weeks, days, headHeight, laneHeight]);
  const carried = handlers.moving?.item.key;
  const rows = useMemo(() => Array.from({ length: weeks }, (_, index) => {
    const parts = placeWeek(items, days[index * 7]), fitted = fitWeek(parts, lanes, undefined, touch);
    // What is being carried stays in sight, also over a day that is full.
    const lost = carried && parts.some(({ item }) => item.key === carried) && !fitted.shown.some(({ item }) => item.key === carried);
    return lost ? fitWeek(placeWeek(items, days[index * 7], carried), lanes, carried, touch) : fitted;
  }), [items, days, weeks, lanes, carried, touch]);
  return <div className="calendar-month">
    <div className="calendar-weekdays" aria-hidden="true">{days.slice(0, 7).map((one) => <span key={one}>{shortWeekday(one)}</span>)}</div>
    <div className="calendar-weeks" key={days[0]} ref={grid} style={{ '--weeks': weeks } as CSSProperties}>
      {days.map((one, index) => {
        const column = index % 7, hidden = rows[Math.floor(index / 7)].hidden[column];
        return <div key={one} className="calendar-cell" data-day={one} data-past={one < today || undefined} data-today={one === today || undefined} data-outside={one.slice(0, 7) !== day.slice(0, 7) || undefined} data-weekend={column > 4 || undefined}
          onClick={(event) => { if (event.target === event.currentTarget && !handlers.clicked()) add(one); }}>
          <button type="button" className="calendar-date" aria-label={`${longDay(one)}${one === today ? ', today' : ''}`} aria-current={one === today ? 'date' : undefined} onClick={() => more(one)}>
            {Number(one.slice(8))}{one.endsWith('-01') && ` ${shortMonth(one)}`}</button>
          {hidden > 0 && <button type="button" className="calendar-more" aria-label={`${hidden} more on ${longDay(one)}`} style={{ top: touch ? 0 : headHeight + (lanes - 1) * laneHeight }} onClick={() => more(one)}>+{hidden}</button>}
        </div>;
      })}
      {rows.flatMap(({ shown, hidden }, week) => shown.map(({ item, column, days: length, lane, before, after }) => <Thing key={`${item.key}:${before ? week : ''}`} item={item} handlers={handlers}
        tall={!wholeDays(item) && length === 1 && lane + 1 < lanes && !hidden[column] && !shown.some((part) => part.lane === lane + 1 && part.column <= column && part.column + part.days > column)}
        className={`calendar-bar${wholeDays(item) || length > 1 || before || after ? ' is-whole' : ''}`}
        style={{ top: `calc(${week} * 100% / ${weeks} + ${headHeight + lane * laneHeight}px)`, left: `calc(${column} * 100% / 7 + ${before ? 0 : 3}px)`, width: `calc(${length} * 100% / 7 - ${(before ? 0 : 3) + (after ? 0 : 4)}px)`, ...edges(before, after) }}>
        <Words item={item} time={before ? '' : timed(item)}/></Thing>))}
    </div>
  </div>;
}
const edges = (before: boolean, after: boolean): CSSProperties => ({ ...(before && { borderStartStartRadius: 0, borderEndStartRadius: 0 }), ...(after && { borderStartEndRadius: 0, borderEndEndRadius: 0 }) });

const stripInset = 8;
function useMinute() {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => { const timer = window.setInterval(() => setNow(new Date()), 60_000); return () => window.clearInterval(timer); }, []);
  return now;
}

function WeekView({ day, now, items, handlers, add, more, hourHeight }: { hourHeight: number; day: string; now: Date; items: Item[]; handlers: Handlers; add: (day: string, minutes?: number) => void; more: (day: string) => void }) {
  const days = useMemo(() => weekDays(day), [day]), today = localDay(now);
  const whole = useMemo(() => placeWeek(items.filter(wholeDays), days[0]), [items, days]);
  const slots = useMemo(() => days.map((one) => placeDay(items.filter((item) => !wholeDays(item)), one)), [items, days]);
  const lines = Math.max(1, ...whole.map(({ lane }) => lane + 1));
  const stripLane = useNarrowScreen(touchGrid) ? 46 : 30;
  const hours = useRef<HTMLDivElement>(null);
  // The day opens at its working hours; the hours before stay a short way up.
  useLayoutEffect(() => { hours.current!.scrollTop = 7.5 * hourHeight; }, [hourHeight]);
  return <div className="calendar-week" style={{ '--hour-height': hourHeight + 'px' } as CSSProperties}>
    <div className="calendar-week-head">
      <span/>
      {days.map((one) => <button key={one} type="button" className="calendar-week-day" data-day={one} data-past={one < today || undefined} aria-label={`${longDay(one)}${one === today ? ', today' : ''}`} aria-current={one === today ? 'date' : undefined} onClick={() => more(one)}><span>{shortWeekday(one)}</span><b>{Number(one.slice(8))}</b></button>)}
    </div>
    <div className="calendar-all-day">
      <span className="calendar-hour">All day</span>
      <div className="calendar-strip" style={{ height: Math.min(lines, 6) * stripLane + 2 * stripInset }}>
        <div className="calendar-strip-lines" style={{ height: lines * stripLane + 2 * stripInset }}>
          {days.map((one) => <div key={one} className="calendar-cell" data-day={one} data-past={one < today || undefined} data-today={one === today || undefined} onClick={(event) => { if (event.target === event.currentTarget && !handlers.clicked()) add(one); }}/>)}
          {whole.map(({ item, column, days: length, lane, before, after }) => <Thing key={item.key} item={item} handlers={handlers} className="calendar-bar is-whole"
            style={{ top: stripInset + lane * stripLane, left: `calc(${column} * 100% / 7 + ${before ? 0 : 3}px)`, width: `calc(${length} * 100% / 7 - ${(before ? 0 : 3) + (after ? 0 : 4)}px)`, ...edges(before, after) }}><Words item={item}/></Thing>)}
        </div>
      </div>
    </div>
    <div className="calendar-hours" ref={hours} tabIndex={0} role="region" aria-label="Hours">
      <div className="calendar-hour-names" aria-hidden="true">{Array.from({ length: 23 }, (_, index) => <span key={index} className="calendar-hour" style={{ top: (index + 1) * hourHeight }}>{clockWords((index + 1) * 60)}</span>)}</div>
      {days.map((one, index) => <div key={one} className="calendar-column calendar-cell" data-day={one} data-past={one < today || undefined} data-today={one === today || undefined} style={{ height: 24 * hourHeight }}
        onClick={(event) => { if (event.target === event.currentTarget && !handlers.clicked()) add(one, Math.floor((event.clientY - event.currentTarget.getBoundingClientRect().top) / hourHeight * 2) * 30); }}>
        {slots[index].map(({ item, top, bottom, side, sides }) => <Thing key={item.key} item={item} handlers={handlers} className="calendar-block" tall={bottom - top >= 75}
          style={{ top: top / 60 * hourHeight + 1, height: (bottom - top) / 60 * hourHeight - 2, left: `calc(${side} * (100% - 6px) / ${sides} + 2px)`, width: `calc((100% - 6px) / ${sides} - 2px)` }}>
          {item.kind === 'run' && <Icon name="clock"/>}<span className="calendar-name">{item.title}</span>{bottom - top >= 45 && <span className="calendar-time">{sides > 1 ? clockWords(item.start!) : timeWords(item)}</span>}</Thing>)}
        {one === today && <span className="calendar-now" aria-hidden="true" style={{ top: localMinutes(now) / 60 * hourHeight }}/>}
      </div>)}
    </div>
  </div>;
}

// DayItems is one day as lines, for the list on a phone and for a day that holds more than its square shows.
function DayItems({ day, items, handlers }: { day: string; items: Item[]; handlers: Handlers }) {
  const folderLabel = useFolderLabel();
  const lines = items.map((item) => {
    const when = whenOn(item, day), late = overdue(item, handlers.today);
    const meta = [item.repository && folderLabel(item.repository).text, !['Due', 'All day'].includes(when) && when];
    return <li key={item.key}>
      <Thing item={item} className="calendar-line" handlers={{ ...handlers, press: undefined!, clicked: () => false }}>
        <span className="calendar-entry"><Words item={item} time=""/>
          <span className="calendar-folder">{meta.filter(Boolean).join(' · ')}{late && <strong> Overdue</strong>}</span>
        </span>
      </Thing>
    </li>;
  });
  const split = items.findIndex((item) => item.start !== undefined);
  if (!split) return <ul className="calendar-lines">{lines}</ul>;
  return <><h3 className="calendar-group">All day</h3><ul className="calendar-lines">{split < 0 ? lines : lines.slice(0, split)}</ul>
    {split > 0 && <ul className="calendar-lines">{lines.slice(split)}</ul>}</>;
}

function PocketMonth({ days, day, items, today, select }: { days: string[]; day: string; items: Item[]; today: string; select: (day: string) => void }) {
  const label = useFolderLabel();
  return <div className="pocket-month" key={days[0]}>
    {days.slice(0, 7).map(one => <span key={one}>{shortWeekday(one)}</span>)}
    {days.map(one => {
      const entries = onDay(items, one);
      return <button type="button" key={one} data-outside={day.slice(0, 7) !== one.slice(0, 7) || undefined}
        aria-current={one === today ? 'date' : undefined} aria-pressed={one === day}
        aria-label={longDay(one) + (entries.length ? ', ' + entries.length + ' planned' : '')} onClick={() => select(one)}>
        {Number(one.slice(8))}<span>{entries.slice(0, 4).map(item => <i key={item.key} data-late={overdue(item, today) || undefined}
          style={item.repository ? hueStyle(label(item.repository).project?.id ?? item.repository) : undefined}/>)}</span>
      </button>;
    })}
  </div>;
}
const kinds = [['event', 'Events'], ['ticket', 'Tickets'], ['run', 'Schedules']] as const;

export function CalendarPage({ csrf, operator, repositories }: { csrf: string; operator: boolean; repositories: string[] }) {
  const phone = useNarrowScreen();
  // Half an hour, the shortest block, needs 44px plus a gap on touch screens.
  const hourHeight = useNarrowScreen(touchGrid) ? 92 : 48;
  const now = useMinute(), today = localDay(now);
  const [view, setView] = useState(savedView);
  const [day, setDay] = useState(() => lastDay || today);
  useEffect(() => { lastDay = day; }, [day]);
  const shownView = phone ? 'list' : view;
  const days = useMemo(() => shownView === 'week' ? weekDays(day) : monthDays(day), [shownView, day]);
  const { answer, failed, pending, load } = useCalendar(days[0], addDays(days.at(-1)!, 1));
  const [project, setProject] = useState('');
  const [off, setOff] = useState<string[]>([]);
  const [draft, setDraft] = useState<EventDraft>();
  const [listed, setListed] = useState<string>();
  const [moving, setMoving] = useState<Moving>();
  // held is where things were put down, until the server's answer has them there.
  const [held, setHeld] = useState<Moving[]>([]);
  // carry is the thing under the mouse and where the mouse holds it; landing is where it was let go.
  const carry = useRef<{ key: string; x: number; y: number }>(undefined);
  const landing = useRef<{ key: string; left: number; top: number; speed: { x: number; y: number } }>(undefined);
  const thing = (key: string) => surface.current?.querySelector<HTMLElement>(`[data-item=${JSON.stringify(key)}]`);
  const land = (key: string, speed = { x: 0, y: 0 }) => {
    const one = thing(key);
    if (!one) return;
    const { left, top } = one.getBoundingClientRect();
    one.style.transform = '';
    landing.current = { key, left, top, speed };
  };
  function follow() {
    const one = carry.current && thing(carry.current.key);
    if (!one) return;
    caught(one);
    one.style.transform = '';
    const { left, top } = one.getBoundingClientRect();
    one.style.transform = `translate(${carry.current!.x - left}px, ${carry.current!.y - top}px)`;
  }
  // The place in the grid changes in steps, and the thing itself stays under the mouse; let go, it slides into its place.
  useLayoutEffect(() => {
    follow();
    const from = landing.current, one = from && thing(from.key);
    landing.current = undefined;
    if (!from || !one) return;
    const { left, top } = one.getBoundingClientRect();
    if (left !== from.left || top !== from.top) glide(one, { x: from.left - left, y: from.top - top }, { speed: from.speed });
  });
  const isHeld = (item: Item) => held.some((one) => one.item.key === item.key);
  const surface = useRef<HTMLDivElement>(null);

  const read = useMemo(() => itemsOf(answer ?? none), [answer]);
  const items = useMemo(() => {
    const moved = moving ? [moving, ...held] : held;
    return read.filter((item) => (!project || item.repository === project) && !off.includes(item.kind)).map((item) => {
      const away = moved.find((one) => one.item.key === item.key);
      return away ? shifted(away.item, away.shift) : item;
    });
  }, [read, project, off, moving, held]);

  useAnnounce(failed && 'Factory could not load the calendar.', 'assertive');
  useAnnounce(!failed && !answer && 'Loading the calendar', 'polite', 1000);

  // home is where the focus belongs after a change: on the thing, or on its day when the thing is not drawn there. It
  // holds until the person presses a key or a button. The page's heading takes a focus that would be lost.
  const home = useRef<{ key?: string; day: string; at?: Element }>(undefined);
  const atHome = ({ key, day }: { key?: string; day: string }) => (key && surface.current?.querySelector<HTMLElement>(`[data-item=${JSON.stringify(key)}]`))
    || surface.current?.querySelector<HTMLElement>(`[data-day="${day}"] .calendar-date, .calendar-week-day[data-day="${day}"], h2[data-day="${day}"]`) || null;
  useLayoutEffect(() => {
    const at = document.activeElement;
    if (!home.current || (at !== document.body && at !== home.current.at)) return;
    const target = atHome(home.current) ?? (at === document.body ? document.querySelector<HTMLElement>('main h1') : null) ?? at;
    if (target !== at) (target as HTMLElement).focus({ preventScroll: target.tagName === 'H1' });
    home.current.at = target;
  });
  useEffect(() => {
    const leave = () => { home.current = undefined; };
    window.addEventListener('keydown', leave, true); window.addEventListener('pointerdown', leave, true);
    return () => { window.removeEventListener('keydown', leave, true); window.removeEventListener('pointerdown', leave, true); };
  }, []);

  async function put(moved: Moving) {
    const { item, shift, keys } = moved;
    if (item.kind === 'run' || (!shift.days && !shift.minutes)) return;
    if (item.kind === 'event' && item.shown.event.repeat) { setDraft({ shown: item.shown, moved: shift }); return; }
    setHeld((all) => [...all, moved]);
    if (keys) home.current = { key: item.key, day: shifted(item, shift).from };
    const label = shift.resize ? 'Event resized.' : `Moved to ${longDay(shifted(item, shift).from)}.`;
    if (item.kind === 'event') {
      const { event } = item.shown;
      await runAction<CalendarEvent>({ label, run: () => saveEvent(event, moveEvent(fieldsOf(event), shift), csrf), undo: async (value) => { await saveEvent(value, fieldsOf(event), csrf); await load(); } });
    } else {
      const { id, start_date = '', due_date = '' } = item.thread;
      const write = (days: number) => reached(api(`/v1/threads/${encodeURIComponent(id)}/due-date`, { method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ start_date: start_date && addDays(start_date, days), due_date: due_date && addDays(due_date, days) }) }, csrf));
      await runAction<unknown>({ label, run: () => write(shift.days), undo: async () => { await write(0); await load(); } });
    }
    await load();
    land(item.key);
    setHeld((all) => all.filter((one) => one !== moved));
  }

  // A press that moved something is not also a click on what lies below.
  const justMoved = useRef(false);
  const drag = useRef<() => void>(undefined);
  useEffect(() => () => drag.current?.(), []);
  function press(event: PointerEvent, item: Item) {
    justMoved.current = false;
    if (event.button || event.pointerType === 'touch' || isHeld(item)) return;
    const dayAt = (x: number, y: number) => document.elementsFromPoint(x, y).find((one) => one instanceof HTMLElement && one.dataset.day && surface.current?.contains(one)) as HTMLElement | undefined;
    const from = dayAt(event.clientX, event.clientY)?.dataset.day;
    if (!from) return;
    const { clientX, clientY, pointerId } = event, hours = (event.currentTarget as HTMLElement).closest<HTMLElement>('.calendar-hours'), scrolled = hours?.scrollTop ?? 0;
    const resize = (event.target as Element).classList.contains('calendar-resize');
    const box = (event.currentTarget as HTMLElement).getBoundingClientRect(), hand = new Tracker();
    let now: Moving | undefined;
    const move = (at: globalThis.PointerEvent) => {
      if (at.pointerId !== pointerId || (!now && Math.hypot(at.clientX - clientX, at.clientY - clientY) < 5)) return;
      const cell = dayAt(at.clientX, at.clientY)?.dataset.day;
      const minutes = hours ? Math.round((at.clientY - clientY + hours.scrollTop - scrolled) / hourHeight * 4) * 15 : 0;
      let days = cell ? daysBetween(from, cell) : now?.shift.days ?? 0;
      if (resize && hours) days = 0;
      if (resize && (daysBetween(item.from, item.to) + days) * 1440 + (item.end ?? 15) - (item.start ?? 0) + minutes < 15) return;
      hand.add(at.clientX, at.clientY, at.timeStamp);
      if (!resize) carry.current = { key: item.key, x: box.left + at.clientX - clientX, y: box.top + at.clientY - clientY };
      if (now && now.shift.days === days && now.shift.minutes === minutes) return follow();
      now = { item, shift: { days, minutes, resize } };
      setMoving(now);
    };
    const end = (keep: boolean, at?: number) => {
      stop.abort(); drag.current = undefined;
      if (!now) return;
      justMoved.current = true;
      window.setTimeout(() => { justMoved.current = false; });
      if (!resize) land(item.key, hand.speed(at));
      carry.current = undefined;
      setMoving(undefined);
      if (keep) void put(now);
      // The thing glides back under the button that is still down, so letting go would open it.
      else swallowClick(true);
    };
    const stop = new AbortController(), { signal } = stop;
    window.addEventListener('pointermove', move, { signal });
    window.addEventListener('pointerup', (at) => { if (at.pointerId === pointerId) end(true, at.timeStamp); }, { signal });
    window.addEventListener('pointercancel', (at) => { if (at.pointerId === pointerId) end(false); }, { signal });
    window.addEventListener('blur', () => end(false), { signal });
    window.addEventListener('keydown', (typed) => { if (typed.key === 'Escape' && now) { typed.preventDefault(); typed.stopPropagation(); end(false); } }, { signal, capture: true });
    drag.current = () => { stop.abort(); carry.current = undefined; };
  }

  // Shift and the arrow keys carry a thing; letting go of Shift puts it down.
  const carried = useRef<Moving>(undefined);
  function key(event: KeyboardEvent, item: Item) {
    if (event.key === 'Escape' && carried.current) { event.preventDefault(); event.stopPropagation(); carried.current = undefined; setMoving(undefined); return; }
    if (!event.shiftKey || isHeld(item)) return;
    const among = !!(event.currentTarget as HTMLElement).closest('.calendar-hours'), week = shownView === 'week';
    const step: Shift | undefined = { ArrowLeft: { days: -1, minutes: 0 }, ArrowRight: { days: 1, minutes: 0 }, ArrowUp: among ? { days: 0, minutes: -15 } : week ? undefined : { days: -7, minutes: 0 }, ArrowDown: among ? { days: 0, minutes: 15 } : week ? undefined : { days: 7, minutes: 0 } }[event.key];
    if (!step) return;
    event.preventDefault();
    const last = carried.current, before = last?.item.key === item.key ? last : { item: read.find((one) => one.key === item.key) ?? item, shift: { days: 0, minutes: 0 } };
    const next = { item: before.item, keys: true, shift: { days: before.shift.days + step.days, minutes: before.shift.minutes + step.minutes } };
    const at = shifted(next.item, next.shift);
    // A thing cannot be carried out of sight.
    if (at.to < days[0] || at.from > days.at(-1)!) return;
    carried.current = next; setMoving(next);
    announce([longDay(at.from), at.start !== undefined && clockWords(at.start)].filter(Boolean).join(', '));
  }
  const drop = useRef<() => void>(undefined);
  useLayoutEffect(() => {
    drop.current = () => { const last = carried.current; carried.current = undefined; if (last) { setMoving(undefined); void put(last); } };
    // Moving to another day can make the thing anew, which loses its focus.
    if (moving?.keys) {
      const one = surface.current?.querySelector<HTMLElement>(`[data-item=${JSON.stringify(moving.item.key)}]`);
      if (one && document.activeElement !== one) one.focus();
    }
  });
  const carrying = !!moving?.keys;
  useEffect(() => {
    if (!carrying) return;
    const up = (event: globalThis.KeyboardEvent) => { if (event.key === 'Shift') drop.current?.(); };
    const leave = () => drop.current?.();
    window.addEventListener('keyup', up); window.addEventListener('blur', leave); window.addEventListener('pointerdown', leave);
    return () => { window.removeEventListener('keyup', up); window.removeEventListener('blur', leave); window.removeEventListener('pointerdown', leave); };
  }, [carrying]);

  const handlers: Handlers = {
    anchor: draft && 'shown' in draft ? eventKey(draft.shown) : undefined, operator, moving, today, press, key, clicked: () => justMoved.current,
    open: (item) => { if (item.kind === 'event') setDraft({ shown: item.shown }); },
  };
  function add(on = day, minutes?: number) {
    const start = `${on}T${clockWords(minutes ?? 9 * 60)}`;
    const fields = { title: '', repeat: '' as const, repeat_until: '', repository: project, place: '', notes: '' };
    // A square of the month stands for the whole day; an hour of the week for that hour.
    if (minutes === undefined) setDraft({ fields: { ...fields, all_day: true, start: on, end: on } });
    else setDraft({ fields: { ...moveEvent({ all_day: false, start, end: start }, { days: 0, minutes: 0 }), ...fields, end: moveEvent({ all_day: false, start, end: start }, { days: 0, minutes: 60 }).end, time_zone: viewerZone() } });
  }
  const step = (by: number) => setDay((last) => shownView === 'week' ? addDays(last, 7 * by) : addMonths(last, by));
  function choose(next: View) { setView(next); try { localStorage.setItem(viewKey, next); } catch { /* Storage is optional. */ } }

  const filters = useRef<HTMLDivElement>(null);
  const [filtersOpen, setFiltersOpen] = useState(false);
  useLayer(filters, filtersOpen, { close: () => filters.current?.hidePopover(), initialFocus: 'none' });
  const folderLabel = useFolderLabel();
  const filtered = !!project || off.length > 0;
  const words = shownView === 'week' ? weekWords(day) : phone ? `${shortMonth(day)} ${day.slice(0, 4)}` : monthWords(day), unit = shownView === 'week' ? 'week' : 'month';
  const month = day.slice(0, 7);
  const listDays = shownView === 'list' ? days.filter((one) => one.startsWith(month) && onDay(items, one).length) : [];
  const [agenda, setAgenda] = useState(false);
  const shownDays = agenda ? listDays : [day];
  return <Page id="calendar" className="calendar-page" title={<><span className="visually-hidden">Calendar, </span>{words}</>}
    tools={<>
      <span className="calendar-steps"><IconButton icon="previous" label={`Previous ${unit}`} onClick={() => step(-1)}/><button type="button" className="secondary" onClick={() => { setDay(today); setAgenda(false); }}>Today</button><IconButton icon="next" label={`Next ${unit}`} onClick={() => step(1)}/></span>
      {!phone && <div className="segments board-scope" role="group" aria-label="Calendar view">
        <button type="button" aria-pressed={view === 'month'} onClick={() => choose('month')}>Month</button>
        <button type="button" aria-pressed={view === 'week'} onClick={() => choose('week')}>Week</button>
      </div>}
      <IconButton icon="filter" label="Filter the calendar" popoverTarget="calendar-filters" className={filtered ? 'filtered' : ''} aria-describedby={filtered ? 'calendar-filters-on' : undefined}/>
      {filtered && <span id="calendar-filters-on" className="visually-hidden">Filters on</span>}
      <div id="calendar-filters" className="goal-filters" popover="auto" ref={filters} onToggle={(event) => setFiltersOpen(event.newState === 'open')}>
        {kinds.map(([kind, name]) => <label key={kind} className="goal-toggle"><input type="checkbox" checked={!off.includes(kind)} onChange={(event) => setOff(event.target.checked ? off.filter((one) => one !== kind) : [...off, kind])}/> {name}</label>)}
        <label htmlFor="calendar-filter">Project</label>
        <Select projects listboxLabel="Project" id="calendar-filter" value={project} onChange={(event) => setProject(event.target.value)}>
          <option value="">All projects</option>{repositories.map((name) => <option key={name} value={name}>{folderLabel(name).text}</option>)}
        </Select>
      </div>
      <button type="button" className="page-create" aria-label="New event" onClick={() => add()}>{phone ? 'New' : 'New event'}</button>
    </>}
    messages={<>
      {failed && <ListError message="Factory could not load the calendar." pending={pending} retry={() => void load()}/>}
      {(answer?.truncated || answer?.runs.some(({ more }) => more)) && <p className="notice" data-message="note">This {unit} holds too much to show all of it.</p>}
    </>}>
    <div className="calendar-surface" ref={surface} data-loading={!answer || undefined} data-moving={!!moving || undefined}>
      {shownView === 'month' && <MonthView day={day} today={today} items={items} handlers={handlers} add={add} more={setListed}/>}
      {shownView === 'week' && <WeekView hourHeight={hourHeight} day={day} now={now} items={items} handlers={handlers} add={add} more={setListed}/>}
      {shownView === 'list' && !answer && !failed && <LoadingRows/>}
      {shownView === 'list' && answer && <>
        {!agenda && <PocketMonth days={days} day={day} items={items} today={today} select={setDay}/>}
        <button type="button" className="secondary agenda-toggle" onClick={() => setAgenda(!agenda)}>{agenda ? 'Month' : 'Agenda'}</button>
      </>}
      {shownView === 'list' && answer && shownDays.map((one) => <section key={one} className="calendar-list-day" data-past={one < today || undefined}>
        <h2 aria-label={longDay(one)} data-day={one} tabIndex={-1} aria-current={one === today ? 'date' : undefined}><b>{Number(one.slice(8))}</b> {longDay(one).split(' ')[0]}</h2>{listDays.includes(one) ? <DayItems day={one} items={onDay(items, one)} handlers={handlers}/> : <p className="muted">Nothing on this day.</p>}</section>)}
      {shownView === 'list' && answer && agenda && !listDays.length && <QuietEmpty>Nothing this month.</QuietEmpty>}
    </div>
    {listed && <Sheet open onClose={() => setListed(undefined)} className="request-composer calendar-day-sheet" labelledBy="calendar-day-title">
      <header><h2 id="calendar-day-title">{longDay(listed)}</h2><IconButton icon="close" label="Close" onClick={() => setListed(undefined)}/></header>
      {onDay(items, listed).length ? <DayItems day={listed} items={onDay(items, listed)} handlers={{ ...handlers, open: (item) => { setListed(undefined); handlers.open(item); } }}/> : <p className="muted">Nothing on this day.</p>}
      <div className="calendar-day-actions"><button type="button" onClick={() => { const on = listed; setListed(undefined); add(on); }}>New event</button></div>
    </Sheet>}
    {draft && <EventSheet draft={draft} csrf={csrf} repositories={repositories} close={() => setDraft(undefined)}
      saved={(event) => {
        // A series that moved takes the day that was open along.
        const shown = 'shown' in draft ? draft.shown : undefined, first = event?.start.slice(0, 10);
        const day = !shown ? first! : !event ? shown.occurrence : shown.event.id === event.id ? addDays(shown.occurrence, daysBetween(shown.event.start.slice(0, 10), first!)) : first!;
        home.current = { key: event && eventKey({ event, occurrence: day }), day };
        void load();
      }}
      returnFocus={() => {
        const to = home.current ?? ('shown' in draft ? { key: eventKey(draft.shown), day: draft.shown.occurrence } : undefined), target = to ? atHome(to) : null;
        if (home.current) home.current.at = target ?? undefined;
        return target;
      }}/>}
  </Page>;
}
