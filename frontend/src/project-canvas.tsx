import { memo, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type FocusEvent, type KeyboardEvent, type MouseEvent, type PointerEvent, type ReactNode } from 'react';
import { useAnnounce } from './announcer';
import { compactNavigation, touchGrid } from './layout';
import { freePath, placeCanvas, wirePath, type CanvasItem, type CanvasLayout, type Place, type Point, type Wire } from './canvas-layout';
import { createMotion, useShown, type Motion } from './canvas-motion';
import { placeKey, usePlaces, wholePoint, type CanvasHome, type Places } from './canvas-places';
import { Icon, IconButton, type IconName } from './icons';
import type { PageInfo } from './notebook-api';
import { pageHref } from './notebook-links';
import { ListError, LoadingRows } from './page';
import { PageTypeMark } from './page-type-mark';
import { pageTypes, typeOf } from './page-types';
import { useNarrowScreen } from './phone-fold';
import { Picture } from './picture';
import type { Folder, useProjects } from './project-directory';
import { hueStyle } from './project-look';
import { Excerpt, RequestRow } from './project-parts';
import { usePreview, type useProjectPages, type PreviewCache } from './project-preview';
import { ProjectUser } from './repository-field';
import { type Thread, threadLabel } from './thread-card';
import { Updated } from './updated';
import { useAssetLinks } from './use-asset-links';
import { useLatestCallback } from './use-latest-callback';
import './project-canvas.css';

type Directory = ReturnType<typeof useProjects>;

// useProjectView is how this person last looked at a project on this device, for every project. The first time it is lists.
export function useProjectView() {
  const user = useContext(ProjectUser);
  const key = user && 'factory.projects.view.' + user;
  const [view, setView] = useState<'canvas' | 'lists'>(() => {
    try { return key && localStorage.getItem(key) === 'canvas' ? 'canvas' : 'lists'; } catch { return 'lists'; }
  });
  return [view, (next: 'canvas' | 'lists') => {
    setView(next);
    try { if (key) localStorage.setItem(key, next); } catch { /* Storage is optional. */ }
  }] as const;
}

type Lists = ReturnType<typeof useProjectPages>;

// at names the card on the server, which keeps its place.
type Card = CanvasItem & { title: string; type: string; at: string } & (
  { kind: 'page'; folder: string; page: PageInfo } | { kind: 'picture'; folder: string; file: string; updated?: string }
  | { kind: 'request'; thread: Thread } | { kind: 'code' | 'away'; folder: string; updated?: string; updatedBy?: string });

const types: { type: string; icon: IconName; label: string }[] = [
  ...pageTypes.map(({ value, icon, many }) => ({ type: value, icon, label: many })),
  { type: 'ticket', icon: 'checkCircle', label: 'Tickets' },
  { type: 'code', icon: 'code', label: 'Code' },
  { type: 'file', icon: 'picture', label: 'Pictures' },
];

// tall is the height of a note's card: a longer note shows more of its words.
const tall = (size = 0) => size < 90 ? 120 : size < 400 ? 148 : 192;

const cardID = (folder: string, file = '') => JSON.stringify([folder, file]);

function cardsOf(folders: Folder[], notes: Lists['books'], requests: Thread[]): Card[] {
  const cards: Card[] = [];
  for (const { alias, title, notebook, there, updated, updatedBy } of folders) {
    const found = notes.get(alias);
    if (!there) cards.push({ kind: 'away', type: '', id: cardID(alias), at: placeKey(alias), title, folder: alias, w: 220, h: 48, links: [] });
    else if (!notebook) cards.push({ kind: 'code', type: 'code', updated, updatedBy, id: cardID(alias), at: placeKey(alias), title, folder: alias, w: 220, h: 48, links: [] });
    for (const page of found?.pages ?? []) cards.push({
      kind: 'page', type: typeOf(page.type).value, id: cardID(alias, page.file), at: placeKey(alias, 'page:' + page.file), title: page.title || page.file, folder: alias, page,
      w: 240, h: tall(page.size), links: (page.links ?? []).map((file) => cardID(alias, file)),
    });
    for (const { file, updated_at } of found?.pictures ?? []) cards.push({ kind: 'picture', type: 'file', id: cardID(alias, file), at: placeKey(alias, 'picture:' + file), title: file, folder: alias, file, updated: updated_at, w: 200, h: 140, links: [] });
  }
  const code = new Set(cards.filter(({ kind }) => kind === 'code').map(({ id }) => id));
  for (const thread of requests) {
    const home = cardID(thread.project ?? '');
    cards.push({ kind: 'request', type: 'ticket', id: 'request/' + thread.id, at: placeKey(thread.project ?? '', 'request:' + thread.id), title: threadLabel(thread), thread, w: 280, h: 56, links: code.has(home) ? [home] : [] });
  }
  return cards;
}

function PageText({ folder, page, title, cache }: { folder: string; page: PageInfo; title: string; cache: PreviewCache }) {
  const { target, text } = usePreview(folder, page, cache);
  return <div ref={target} className="canvas-text">{text !== undefined && <Excerpt text={text} title={title}/>}</div>;
}

const CardBody = memo(function CardBody({ card, close, cache }: { card: Card; close: boolean; cache: PreviewCache }) {
  const { kind, title } = card;
  return kind === 'page' ? <>
    <div className="canvas-caption"><PageTypeMark type={card.page.type}/><a href={pageHref(card.folder, card.page.file)}><span className="two-lines">{title}</span></a><Updated time={card.page.updated_at}/></div>
    {close && <PageText folder={card.folder} page={card.page} title={title} cache={cache}/>}
  </> : kind === 'picture' ? <><Picture address={card.file} alt={title} notebook={card.folder} updated={card.updated}/><Updated time={card.updated}/></>
    : kind === 'request' ? <RequestRow thread={card.thread}/>
    : <div className="canvas-caption"><span className="row-mark"><Icon name={kind === 'code' ? 'code' : 'folder'}/></span>
      {kind === 'code' ? <a href={'#everything?' + new URLSearchParams({ project: card.folder })}><span>{title}</span></a> : <><span>{title}</span><span className="canvas-away">Not available</span></>}<Updated time={card.updated} by={card.updatedBy}/></div>;
});

const steps: Record<string, [number, number]> = { ArrowUp: [0, -24], ArrowDown: [0, 24], ArrowLeft: [-24, 0], ArrowRight: [24, 0] };
const moveKeys = Object.keys(steps).map((key) => 'Shift+' + key).join(' ');

type CardProps = { card: Card; place: Place; motion: Motion; movable: boolean; lifted: boolean; front: boolean; dim: boolean; linked: string; close: boolean; cache: PreviewCache };
const CanvasCard = memo(function CanvasCard({ card, place, motion, movable, lifted, front, dim, linked, close, cache }: CardProps) {
  const { x, y, w, h } = useShown(motion, card.id, place);
  const box = useRef<HTMLDivElement>(null);
  // The link of a card is drawn by parts that lists use too, so it learns here that these keys move it.
  useEffect(() => {
    const control = box.current!.querySelector('a, button');
    if (movable) control?.setAttribute('aria-keyshortcuts', moveKeys);
    else control?.removeAttribute('aria-keyshortcuts');
  }, [movable, card.kind]);
  return <div ref={box} className="canvas-card" data-id={card.id} data-kind={card.kind} data-dim={dim} data-lifted={lifted} data-front={front} style={{ left: x, top: y, width: w, height: h }}>
    <CardBody card={card} close={close} cache={cache}/>
    {linked && <span className="sr-only">Linked to {linked}</span>}
  </div>;
});

type LineProps = { wire: Wire; places: CanvasLayout['places']; motion: Motion; lit: boolean; dim: boolean };
const Line = memo(function Line({ wire, places, motion, lit, dim }: LineProps) {
  const a = places.get(wire.from)!, b = places.get(wire.to)!;
  const from = useShown(motion, wire.from, a), to = useShown(motion, wire.to, b);
  const { d, x, y, faint } = from === a && to === b ? wirePath(a, b, wire) : freePath(from, to, wire, places);
  return <g data-faint={faint} data-lit={lit} data-dim={dim}><path d={d}/><circle cx={x} cy={y} r="3.5"/></g>;
});

type View = { x: number; y: number; z: number };
const least = 0.1;
const most = 2;
const edge = 32;
const under = 72; // the room of the buttons at the bottom
const readable = 0.7; // from this size on, the words of a note are large enough to read
const zoomKeys: Record<string, number> = { '+': 1.3, '=': 1.3, '-': 1 / 1.3 };

type Props = { lists: Lists; home: CanvasHome; folders: Folder[]; requests: Thread[]; directory: Directory; csrf: string; children: ReactNode };
// The children are what can be started while the canvas is empty.
export function ProjectCanvas({ home, folders, requests, directory, csrf, lists, children }: Props) {
  const put = usePlaces(home, csrf, directory.version);
  const graph = useAssetLinks('links', folders.find(folder => folder.there)?.alias, requests.map(({ id }) => id));
  const ready = put.ready && !lists.loading;
  const failed = [...lists.books].filter(([, book]) => book.error);
  const pending = failed.some(([, book]) => book.pending) || put.pending;
  const failure = failed.length ? 'Some notes could not be loaded.' : put.failed ? 'The places of the cards could not be loaded.' : '';
  const missing = ready && !failure && graph.incomplete && 'Some lines may be missing.';
  useAnnounce(missing);
  useAnnounce(ready && !pending && failure, 'assertive');
  useAnnounce(!ready && 'Loading notes', 'polite', 1000);
  if (!ready) return <LoadingRows/>;
  const cards = cardsOf(folders, lists.books, requests);
  const byID = new Map(graph.assets.map(row => [row.asset_id, row.kind === 'ticket' ? 'request/' + row.id
    : row.kind === 'schedule' ? undefined : cardID(row.project, row.file)]));
  const byCard = new Map(cards.map(card => [card.id, card]));
  for (const row of graph.assets) {
    const card = byCard.get(byID.get(row.asset_id) ?? '');
    if (!card) continue;
    for (const target of row.links ?? []) {
      const id = byID.get(target);
      if (id && byCard.has(id) && !card.links.includes(id)) card.links.push(id);
    }
  }
  return <>
    {missing && <p className="muted canvas-missing" data-message="note">{missing}</p>}
    {failure && <ListError message={failure} pending={pending} retry={() => { for (const alias of lists.books.keys()) void lists.retry(alias); put.retry(); }}/>}
    {cards.length ? <Board id={'project' in home ? home.project : home.folder} cards={cards} cache={directory.cache} put={put}/>
      : <div className="project-canvas is-empty"><span>Nothing here yet.</span><div className="project-starts">{children}</div></div>}
  </>;
}

const nobody: Places = new Map();
const slip = 5; // px that a press may move and still be a click
const pauseMs = 600; // after the last key, the card is saved

// useSteady gives back the same item while it looks the same, and the same list while all of them do. The app renders
// every few seconds, also while a person carries a card, and only what changed is then drawn again.
function useSteady<T extends { id: string }>(items: T[], look: (item: T) => unknown[]): T[] {
  const last = useRef({ given: [] as T[], list: [] as T[], looks: new Map<string, { item: T; is: unknown[] }>() });
  if (items === last.current.given) return last.current.list;
  const looks: typeof last.current.looks = new Map();
  for (const item of items) {
    const is = look(item);
    const old = last.current.looks.get(item.id);
    looks.set(item.id, old?.is.every((one, i) => one === is[i]) ? old : { item, is });
  }
  const list = [...looks.values()].map(({ item }) => item);
  const same = list.length === last.current.list.length && list.every((item, i) => item === last.current.list[i]);
  last.current = { given: items, list: same ? last.current.list : list, looks };
  return last.current.list;
}
// A note that was read again is a new one, so that words that could not be loaded are tried again. The
// time on a card has its own clock.
const lookOf = (card: Card) => [JSON.stringify(card), card.kind === 'page' && card.page];
const boxOf = (item: CanvasItem) => [JSON.stringify(item)];

function Board({ id, cards: given, cache, put }: { id: string; cards: Card[]; cache: PreviewCache; put: ReturnType<typeof usePlaces> }) {
  const narrow = useNarrowScreen(compactNavigation);
  // On a tablet a small cluster fills the width of the page, where a mouse screen shows it at its own size.
  const tablet = useNarrowScreen(touchGrid);
  const frame = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });
  const [picked, setPicked] = useState<string>();
  const [over, setOver] = useState<string>();
  const [view, setView] = useState<View>();
  const [lifted, setLifted] = useState<string>();
  const movable = put.editable;
  const places = movable ? put.places : nobody;
  const cards = useSteady(given, lookOf);
  const items = useSteady(useMemo(() => cards.map(({ id, at, w, h, links }) => ({ id, at, w, h, links })), [cards]), boxOf);
  const layout = useMemo(() => placeCanvas(items, new Map(items.flatMap(({ id, at }) => places.has(at) ? [[id, places.get(at)!]] : [])), narrow ? 0.7 : 1.7), [items, places, narrow]);
  const near = useMemo(() => {
    const map = new Map<string, string[]>();
    for (const { from, to } of layout.wires) for (const [a, b] of [[from, to], [to, from]]) map.set(a, [...(map.get(a) ?? []), b]);
    return map;
  }, [layout]);
  useLayoutEffect(() => {
    const node = frame.current!;
    const measure = () => setSize({ w: node.clientWidth, h: node.clientHeight });
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    measure();
    return () => observer.disconnect();
  }, []);

  const [motion] = useState(createMotion);
  const before = useRef(layout);
  // A card goes to its new place in sight. When the canvas shows everything, the view goes along.
  const settle = useLatestCallback(() => {
    if (motion.settle(before.current.places, layout.places) && frame.current) {
      frame.current.dataset.gliding = '';
      window.setTimeout(stay, 250);
    }
    before.current = layout;
  });
  const stay = () => { if (frame.current) delete frame.current.dataset.gliding; };
  useLayoutEffect(settle, [layout, settle]);
  useEffect(() => () => motion.stop(), [motion]);

  // around puts the middle of one area in the middle of the screen.
  const around = (area: Place, z: number): View => {
    const at = (screen: number, from: number, length: number, start: number, end: number) => {
      const middle = edge + screen / 2 - (from + length / 2) * z;
      // No empty space beside the cards while there is more of them on the other side.
      return (end - start) * z <= screen ? edge + screen / 2 - (start + end) / 2 * z : Math.max(edge + screen - end * z, Math.min(edge - start * z, middle));
    };
    return { z, x: at(room.w, area.x, area.w, bounds.x, bounds.x + bounds.w), y: at(room.h, area.y, area.h, bounds.y, bounds.y + bounds.h) };
  };
  const { bounds } = layout;
  const room = { w: size.w - 2 * edge, h: size.h - edge - under };
  const fits = around(bounds, Math.max(least, Math.min(tablet ? 1.5 : 1, room.w / bounds.w, room.h / bounds.h)));
  // Start on the first note on narrow screens, not the empty centre of a large cluster.
  const first = narrow && cards.find(card => card.kind === 'page');
  const initialArea = first ? layout.places.get(first.id)! : layout.start;
  const now = view ?? (fits.z >= (narrow ? 0.5 : readable) ? fits : around(initialArea, narrow ? 1 : 0.8));
  const latest = useRef(now);
  // A card that somebody else moved does not change what this person looks at.
  // But when it left them with empty space only, the canvas shows what it shows at first.
  const inSight = (all: Map<string, Place>) => [...all.values()].some((one) => {
    const { x, y, z } = view ?? latest.current;
    return one.x * z + x < size.w && (one.x + one.w) * z + x > 0 && one.y * z + y < size.h && (one.y + one.h) * z + y > 0;
  });
  const [known, setKnown] = useState({ places, layout });
  // While a card is in the person's hand this waits.
  if (known.layout !== layout && !lifted && !motion.held()) {
    setKnown({ places, layout });
    if (inSight(known.layout.places) && !inSight(layout.places)) setView(undefined);
    else if (!view && known.places !== places && places.size) setView(latest.current);
  }
  latest.current = now;
  const move = (change: (old: View) => View) => { stay(); latest.current = change(latest.current); setView(latest.current); follow(); };
  const zoomAt = (factor: number, x: number, y: number) => move((old) => {
    const z = Math.max(least, Math.min(most, old.z * factor));
    return { z, x: x - (x - old.x) * z / old.z, y: y - (y - old.y) * z / old.z };
  });

  const wheel = useRef<(event: WheelEvent) => void>(undefined);
  wheel.current = (event) => {
    event.preventDefault();
    const box = frame.current!.getBoundingClientRect();
    const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? size.h : 1;
    if (event.ctrlKey || event.metaKey) zoomAt(Math.exp(-Math.max(-50, Math.min(50, event.deltaY * unit)) * 0.01), event.clientX - box.left, event.clientY - box.top);
    else move((old) => ({ ...old, x: old.x - event.deltaX * unit, y: old.y - event.deltaY * unit }));
  };
  useEffect(() => {
    const node = frame.current!;
    const listen = (event: WheelEvent) => wheel.current!(event);
    node.addEventListener('wheel', listen, { passive: false });
    return () => node.removeEventListener('wheel', listen);
  }, []);

  const fingers = useRef(new Map<number, { x: number; y: number }>());
  const [dragging, setDragging] = useState(false);
  const start = useRef({ x: 0, y: 0 });
  const middle = () => {
    const all = [...fingers.current.values()];
    const x = all.reduce((sum, one) => sum + one.x, 0) / all.length;
    const y = all.reduce((sum, one) => sum + one.y, 0) / all.length;
    return { x, y, spread: Math.hypot(all[0].x - x, all[0].y - y) };
  };

  // press is the card under the pointer. It is carried once the pointer went further than a slip. After Escape it is over,
  // but the pointer stays taken until it is let go, so that opens nothing.
  const press = useRef<{ id: string; pointer: number; from: Point; at: Point; grip: Point; carried?: boolean; over?: boolean }>(undefined);
  const [front, setFront] = useState<string>();
  const pointAt = ({ x, y }: Point): Point => {
    const { left, top } = frame.current!.getBoundingClientRect();
    return { x: (x - left - latest.current.x) / latest.current.z, y: (y - top - latest.current.y) / latest.current.z };
  };
  // follow keeps the card in the person's hand under the pointer.
  function follow() {
    const { id, at, grip } = press.current ?? {};
    const place = id && press.current!.carried && !press.current!.over ? layout.places.get(id) : undefined;
    if (!place) return;
    const { x, y } = pointAt(at!);
    motion.hold(id!, { ...place, x: x - grip!.x, y: y - grip!.y });
  }
  function carry(id: string) {
    setFront(id);
    // The canvas stays as it is now, also when it was still showing everything.
    move((old) => ({ ...old }));
  }
  // letGo saves where the person put a card.
  const letGo = useLatestCallback(() => {
    window.clearTimeout(pause.current);
    const id = motion.held();
    if (!id) return;
    motion.release();
    const from = layout.places.get(id), to = motion.get(id);
    const card = cards.find((one) => one.id === id);
    if (!from || !to || !card || Math.hypot(from.x - to.x, from.y - to.y) < 1) return settle();
    const standing: Places = new Map(cards.map((one) => [one.at, layout.places.get(one.id)!]));
    put.move(card.at, wholePoint(to), standing);
  });
  // putBack leaves it where it was.
  function putBack() {
    motion.release();
    settle();
    setLifted(undefined);
    setDragging(false);
  }
  const pause = useRef<number>(undefined);
  useEffect(() => letGo, [letGo]);
  const escape = useLatestCallback((event: globalThis.KeyboardEvent) => {
    if (event.key !== 'Escape') return;
    event.preventDefault();
    event.stopPropagation();
    press.current!.over = true;
    putBack();
  });
  useEffect(() => {
    if (!lifted) return;
    window.addEventListener('keydown', escape, true);
    return () => window.removeEventListener('keydown', escape, true);
  }, [lifted, escape]);
  // carried moves the card of a press; it answers false for a press on empty space, or with a finger.
  function carried(event: PointerEvent) {
    const own = press.current;
    if (own?.pointer !== event.pointerId) return false;
    // The button was let go where nobody told this page.
    if (!event.buttons) { press.current = undefined; if (own.carried && !own.over) putBack(); return true; }
    own.at = { x: event.clientX, y: event.clientY };
    if (own.over) return true;
    if (!own.carried) {
      if (Math.hypot(own.at.x - own.from.x, own.at.y - own.from.y) <= slip) return true;
      frame.current!.setPointerCapture(event.pointerId);
      own.carried = true;
      setLifted(own.id);
      setDragging(true);
      setOver(undefined);
      motion.hold(own.id, motion.get(own.id) ?? layout.places.get(own.id)!);
      carry(own.id);
    }
    follow();
    return true;
  }
  // The arrow keys move the canvas, and with Shift the card that has the focus.
  function keys(event: KeyboardEvent) {
    // A picture that is open stands outside the canvas.
    if (event.ctrlKey || event.altKey || event.metaKey || press.current || !event.currentTarget.contains(event.target as Node)) return;
    const step = steps[event.key];
    const id = idOf(event.target);
    if (step && event.shiftKey) { if (id && movable) nudge(event, id, step); return; }
    if (step) move((old) => ({ ...old, x: old.x - 3 * step[0], y: old.y - 3 * step[1] }));
    else if (zoomKeys[event.key]) zoomAt(zoomKeys[event.key], size.w / 2, size.h / 2);
    else if (event.key === '0') setView(fits);
    else return;
    event.preventDefault();
  }
  function nudge(event: KeyboardEvent, id: string, step: [number, number]) {
    event.preventDefault();
    const place = motion.held() === id ? motion.get(id)! : layout.places.get(id)!;
    const next = { ...place, x: place.x + step[0], y: place.y + step[1] };
    motion.hold(id, next);
    carry(id);
    // The canvas goes along just far enough to keep the card in sight.
    const into = (from: number, length: number, end: number) => Math.max(edge - from, Math.min(0, end - from - length));
    move(({ x, y, z }) => ({ z, x: x + into(next.x * z + x, next.w * z, size.w - edge), y: y + into(next.y * z + y, next.h * z, size.h - under) }));
    window.clearTimeout(pause.current);
    pause.current = window.setTimeout(letGo, pauseMs);
  }

  function down(event: PointerEvent) {
    // A pen that was lifted where nobody told this page leaves a press behind.
    if (event.button !== 0 || press.current?.carried) return;
    press.current = undefined;
    letGo();
    const id = idOf(event.target);
    if (movable && id && event.pointerType !== 'touch' && !fingers.current.size) {
      const at = { x: event.clientX, y: event.clientY };
      const { x, y } = motion.get(id) ?? layout.places.get(id)!;
      const grip = pointAt(at);
      press.current = { id, pointer: event.pointerId, from: at, at, grip: { x: grip.x - x, y: grip.y - y } };
      return;
    }
    if (!fingers.current.size) start.current = { x: event.clientX, y: event.clientY };
    fingers.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
  }
  function drag(event: PointerEvent) {
    if (carried(event) || !fingers.current.has(event.pointerId)) return;
    // A card still opens after a small slip. Only a real move takes the pointer, and with it the press.
    if (!dragging && fingers.current.size === 1 && Math.hypot(event.clientX - start.current.x, event.clientY - start.current.y) <= slip) return;
    if (!dragging) {
      setDragging(true);
      setOver(undefined);
    }
    if (!frame.current!.hasPointerCapture(event.pointerId)) frame.current!.setPointerCapture(event.pointerId);
    const before = middle();
    fingers.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
    const after = middle();
    move((old) => ({ ...old, x: old.x + after.x - before.x, y: old.y + after.y - before.y }));
    const box = frame.current!.getBoundingClientRect();
    if (fingers.current.size > 1 && before.spread) zoomAt(after.spread / before.spread, after.x - box.left, after.y - box.top);
  }
  function up(event: PointerEvent) {
    if (press.current?.pointer === event.pointerId) {
      const { carried, over } = press.current;
      press.current = undefined;
      if (!carried || over) return;
      if (event.type !== 'pointerup') return putBack();
      setLifted(undefined);
      setDragging(false);
      return letGo();
    }
    fingers.current.delete(event.pointerId);
    if (!fingers.current.size) setDragging(false);
  }

  const idOf = (target: EventTarget) => (target as Element).closest<HTMLElement>('.canvas-card')?.dataset.id;
  // Only a card with links dims the others.
  const light = (target: EventTarget) => { const id = idOf(target); setOver(id && near.has(id) ? id : undefined); };
  // A card reached with the keyboard comes into sight.
  function focus(event: FocusEvent) {
    const id = idOf(event.target);
    if (!id || !event.target.matches(':focus-visible')) return;
    light(event.target);
    const place = motion.get(id) ?? layout.places.get(id)!;
    const { x, y, z } = latest.current;
    const left = place.x * z + x, top = place.y * z + y;
    if (z >= 0.5 && left >= 0 && top >= 0 && left + place.w * z <= size.w && top + place.h * z <= size.h) return;
    move(({ z: old }) => {
      const zoom = Math.max(old, 0.7);
      return { z: zoom, x: size.w / 2 - (place.x + place.w / 2) * zoom, y: size.h / 2 - (place.y + place.h / 2) * zoom };
    });
  }

  function tidy(event: MouseEvent) {
    // The button goes away with the last place, so the focus moves to the one beside it.
    (event.currentTarget.nextElementSibling as HTMLElement).focus();
    const old = latest.current;
    setView(undefined);
    put.tidy(() => setView(old));
  }

  const close = now.z >= readable;
  // The dots move with the cards, about 24 px apart at every size, and step back when the cards are small.
  const dots = 24 * now.z * 2 ** Math.round(Math.log2(1 / now.z));
  const dot = `color-mix(in srgb, var(--dot) ${Math.round(Math.max(40, Math.min(100, now.z * 125)))}%, transparent)`;
  const titles = useMemo(() => new Map(cards.map(({ id, title }) => [id, title])), [cards]);
  const type = types.some((one) => one.type === picked && cards.some((card) => card.type === picked)) ? picked : undefined;
  const lit = (card: Card) => (!type || card.type === type) && (!over || card.id === over || !!near.get(over)?.includes(card.id));
  const shown = types.filter((one) => cards.some((card) => card.type === one.type));
  return <section aria-label="Canvas" className="project-canvas" style={hueStyle(id)} onKeyDown={keys}>
    <div ref={frame} className="canvas-frame" tabIndex={0} role="group" aria-label="Cards" data-dragging={dragging} data-movable={movable} data-far={!close} style={{ backgroundPosition: `${now.x}px ${now.y}px`, backgroundSize: `${dots}px ${dots}px`, backgroundImage: `radial-gradient(circle, ${dot} 1px, transparent 1.5px)` }}
      onPointerDown={down} onPointerMove={drag} onPointerUp={up} onPointerCancel={up} onLostPointerCapture={up} onDragStart={(event) => event.preventDefault()}
      onPointerOver={(event) => { if (event.pointerType === 'mouse' && !dragging) light(event.target); }} onPointerLeave={() => setOver(undefined)}
      onFocus={focus} onBlur={() => { setOver(undefined); if (!press.current?.carried) letGo(); }}>
      <div className="canvas-plane" data-lighting={!!over || !!type} style={{ transform: `translate(${now.x}px, ${now.y}px) scale(${now.z})`, visibility: size.w ? undefined : 'hidden' }}>
        <svg className="canvas-wires" aria-hidden="true">
          {layout.wires.map((wire) => <Line key={wire.from + wire.to} wire={wire} places={layout.places} motion={motion}
            lit={over === wire.from || over === wire.to || lifted === wire.from || lifted === wire.to} dim={!!over && over !== wire.from && over !== wire.to}/>)}
        </svg>
        {cards.map((card) => <CanvasCard key={card.id} card={card} place={layout.places.get(card.id)!} motion={motion} movable={movable} lifted={lifted === card.id} front={front === card.id} dim={!lit(card)} close={close} cache={cache}
          linked={(near.get(card.id) ?? []).map((id) => titles.get(id)).join(', ')}/>)}
      </div>
    </div>
    {shown.length > 1 && <div className="canvas-tools canvas-types" role="group" aria-label="Highlight">
      {shown.map((one) => <IconButton key={one.type} icon={one.icon} label={one.label} aria-pressed={type === one.type} onClick={() => setPicked(type === one.type ? undefined : one.type)}/>)}
    </div>}
    <div className="canvas-tools canvas-zoom" role="group" aria-label="View">
      {cards.some(({ at }) => places.has(at)) && <IconButton icon="tidy" label="Tidy up" className="canvas-tidy" onClick={tidy}/>}
      <IconButton icon="minus" label="Zoom out" onClick={() => zoomAt(1 / 1.3, size.w / 2, size.h / 2)}/>
      <IconButton icon="expand" label="Show everything" onClick={() => setView(fits)}/>
      <IconButton icon="plus" label="Zoom in" onClick={() => zoomAt(1.3, size.w / 2, size.h / 2)}/>
    </div>
  </section>;
}
