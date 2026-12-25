import { memo, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type FocusEvent, type PointerEvent } from 'react';
import { useAnnounce } from './announcer';
import { phoneLayout } from './app-shell';
import { layCanvas, wirePath, type CanvasItem, type Place } from './canvas-layout';
import { Icon, IconButton, type IconName } from './icons';
import type { PageInfo, PageList } from './notebook-api';
import { pageHref } from './notebook-links';
import { ListError, LoadingRows } from './page';
import { PageTypeMark } from './page-type-mark';
import { pageTypes, typeOf } from './page-types';
import { useNarrowScreen } from './phone-fold';
import { Picture } from './picture';
import type { Folder, useProjects } from './project-directory';
import { Excerpt, RequestRow } from './project-parts';
import { EmptyProject } from './project-pictures';
import { previewLoad, usePreview, type PreviewCache } from './project-preview';
import { ProjectUser } from './repository-field';
import { type Thread, threadLabel } from './thread-card';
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

type Read = { pages: PageInfo[]; pictures: string[] };

// useNotes reads every page and picture of the project's notebooks. A notebook that cannot be read leaves out only its own.
function useNotes(names: string[], version: number) {
  const key = JSON.stringify(names);
  const [read, setRead] = useState<{ key: string; notes: Map<string, Read>; failed: boolean }>();
  const [pending, setPending] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const list: string[] = JSON.parse(key);
    void Promise.all(list.map((name) => previewLoad<PageList>(`/${encodeURIComponent(name)}/pages?links=true`, signal)
      .then((value): [string, Read] => [name, { pages: value.pages, pictures: (value.pictures ?? []).map(({ file }) => file) }])
      .catch(() => null))).then((all) => {
      if (signal.aborted) return;
      setRead((old) => ({
        key, failed: all.includes(null),
        // What was read before stays when a later read fails.
        notes: new Map([...(old?.key === key ? old.notes : []), ...all.filter((one) => one !== null)]),
      }));
      setPending(false);
    });
    return () => controller.abort();
  }, [key, version, attempt]);
  return { read: read?.key === key ? read : undefined, pending, retry: () => { setPending(true); setAttempt((value) => value + 1); } };
}

type Card = CanvasItem & { title: string; type: string } & (
  { kind: 'page'; folder: string; page: PageInfo } | { kind: 'picture'; folder: string; file: string }
  | { kind: 'request'; thread: Thread } | { kind: 'code' | 'away'; folder: string });

const types: { type: string; icon: IconName; label: string }[] = [
  ...pageTypes.map(({ value, icon, many }) => ({ type: value, icon, label: many })),
  { type: 'ticket', icon: 'checkCircle', label: 'Requests' },
  { type: 'code', icon: 'code', label: 'Code' },
  { type: 'file', icon: 'picture', label: 'Pictures' },
];

// tall is the height of a note's card: a longer note shows more of its words.
const tall = (size = 0) => size < 90 ? 120 : size < 400 ? 148 : 192;

const cardID = (folder: string, file = '') => JSON.stringify([folder, file]);

function cardsOf(folders: Folder[], notes: Map<string, Read>, requests: Thread[]): Card[] {
  const cards: Card[] = [];
  for (const { alias, title, notebook, there } of folders) {
    const found = notes.get(alias);
    if (!there) cards.push({ kind: 'away', type: '', id: cardID(alias), title, folder: alias, w: 220, h: 48, links: [] });
    else if (!notebook) cards.push({ kind: 'code', type: 'code', id: cardID(alias), title, folder: alias, w: 220, h: 48, links: [] });
    for (const page of found?.pages ?? []) cards.push({
      kind: 'page', type: typeOf(page.type).value, id: cardID(alias, page.file), title: page.title || page.file, folder: alias, page,
      w: 240, h: tall(page.size), links: (page.links ?? []).map((file) => cardID(alias, file)),
    });
    for (const file of found?.pictures ?? []) cards.push({ kind: 'picture', type: 'file', id: cardID(alias, file), title: file, folder: alias, file, w: 200, h: 140, links: [] });
  }
  const code = new Set(cards.filter(({ kind }) => kind === 'code').map(({ id }) => id));
  for (const thread of requests) {
    const home = cardID(thread.project ?? '');
    cards.push({ kind: 'request', type: 'ticket', id: 'request/' + thread.id, title: threadLabel(thread), thread, w: 280, h: 56, links: code.has(home) ? [home] : [] });
  }
  return cards;
}

function PageText({ folder, page, title, cache }: { folder: string; page: PageInfo; title: string; cache: PreviewCache }) {
  const { target, text } = usePreview(folder, page, cache);
  return <div ref={target} className="canvas-text">{text !== undefined && <Excerpt text={text} title={title}/>}</div>;
}

type CardProps = { card: Card; place: Place; dim: boolean; linked: string; close: boolean; cache: PreviewCache };
const CanvasCard = memo(function CanvasCard({ card, place, dim, linked, close, cache }: CardProps) {
  const { kind, title } = card;
  return <div className="canvas-card" data-id={card.id} data-kind={kind} data-dim={dim} style={{ left: place.x, top: place.y, width: place.w, height: place.h }}>
    {kind === 'page' ? <>
      <div className="canvas-caption"><PageTypeMark type={card.page.type}/><a href={pageHref(card.folder, card.page.file)}><span className="two-lines">{title}</span></a></div>
      {close && <PageText folder={card.folder} page={card.page} title={title} cache={cache}/>}
    </> : kind === 'picture' ? <Picture address={card.file} alt={title} notebook={card.folder}/>
      : kind === 'request' ? <RequestRow thread={card.thread}/>
      : <div className="canvas-caption"><span className="row-mark"><Icon name={kind === 'code' ? 'code' : 'folder'}/></span>
        {kind === 'code' ? <a href={'#everything?' + new URLSearchParams({ project: card.folder })}>{title}</a> : <><span>{title}</span><span className="canvas-away">Not available</span></>}</div>}
    {linked && <span className="sr-only">Linked to {linked}</span>}
  </div>;
});

type View = { x: number; y: number; z: number };
const least = 0.1;
const most = 2;
const edge = 32;
const under = 72; // the room of the buttons at the bottom

export function ProjectCanvas({ folders, requests, directory }: { folders: Folder[]; requests: Thread[]; directory: Directory }) {
  const { read, pending, retry } = useNotes(folders.filter(({ notebook, there }) => notebook && there).map(({ alias }) => alias), directory.version);
  const failure = 'Some notes could not be loaded.';
  useAnnounce(read?.failed && !pending && failure, 'assertive');
  useAnnounce(!read && 'Loading notes', 'polite', 1000);
  if (!read) return <LoadingRows/>;
  const cards = cardsOf(folders, read.notes, requests);
  return <>
    {read.failed && <ListError message={failure} pending={pending} retry={retry}/>}
    {cards.length ? <Board cards={cards} cache={directory.cache}/>
      : <div className="project-canvas is-empty"><EmptyProject/><span>Nothing here yet.</span></div>}
  </>;
}

function Board({ cards, cache }: { cards: Card[]; cache: PreviewCache }) {
  const phone = useNarrowScreen(phoneLayout);
  const frame = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });
  const [picked, setPicked] = useState<string>();
  const [over, setOver] = useState<string>();
  const [view, setView] = useState<View>();
  const layout = useMemo(() => layCanvas(cards, phone ? 0.7 : 1.7), [cards, phone]);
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

  // around puts the middle of one area in the middle of the screen.
  const around = (area: Place, z: number): View => {
    const at = (screen: number, from: number, length: number, start: number, end: number) => {
      const middle = edge + screen / 2 - (from + length / 2) * z;
      // No empty space beside the cards while there is more of them on the other side.
      return (end - start) * z <= screen ? edge + screen / 2 - (start + end) / 2 * z : Math.max(edge + screen - end * z, Math.min(edge - start * z, middle));
    };
    return { z, x: at(room.w, area.x, area.w, 0, layout.bounds.w), y: at(room.h, area.y, area.h, 0, layout.bounds.h) };
  };
  const room = { w: size.w - 2 * edge, h: size.h - edge - under };
  const fits = around(layout.bounds, Math.max(least, Math.min(1, room.w / layout.bounds.w, room.h / layout.bounds.h)));
  // Until the person moves the canvas it shows everything, or the largest group when everything would be too small to read.
  const now = view ?? (fits.z >= 0.7 ? fits : around(layout.start, 0.8));
  const latest = useRef(now);
  latest.current = now;
  const move = (change: (old: View) => View) => { latest.current = change(latest.current); setView(latest.current); };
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
  function down(event: PointerEvent) {
    if (event.button !== 0) return;
    if (!fingers.current.size) start.current = { x: event.clientX, y: event.clientY };
    fingers.current.set(event.pointerId, { x: event.clientX, y: event.clientY });
  }
  function drag(event: PointerEvent) {
    if (!fingers.current.has(event.pointerId)) return;
    // A card still opens after a small slip. Only a real move takes the pointer, and with it the press.
    if (!dragging && fingers.current.size === 1 && Math.hypot(event.clientX - start.current.x, event.clientY - start.current.y) < 5) return;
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
    const place = layout.places.get(id)!;
    const { x, y, z } = latest.current;
    const left = place.x * z + x, top = place.y * z + y;
    if (z >= 0.5 && left >= 0 && top >= 0 && left + place.w * z <= size.w && top + place.h * z <= size.h) return;
    move(({ z: old }) => {
      const zoom = Math.max(old, 0.7);
      return { z: zoom, x: size.w / 2 - (place.x + place.w / 2) * zoom, y: size.h / 2 - (place.y + place.h / 2) * zoom };
    });
  }

  const close = now.z >= 0.5;
  // The dots move with the cards, about 24 px apart at every size, and step back when the cards are small.
  const dots = 24 * now.z * 2 ** Math.round(Math.log2(1 / now.z));
  const dot = `color-mix(in srgb, var(--dot) ${Math.round(Math.max(40, Math.min(100, now.z * 125)))}%, transparent)`;
  const titles = useMemo(() => new Map(cards.map(({ id, title }) => [id, title])), [cards]);
  const type = types.some((one) => one.type === picked && cards.some((card) => card.type === picked)) ? picked : undefined;
  const lit = (card: Card) => (!type || card.type === type) && (!over || card.id === over || !!near.get(over)?.includes(card.id));
  const shown = types.filter((one) => cards.some((card) => card.type === one.type));
  return <section aria-label="Canvas" className="project-canvas">
    <div ref={frame} className="canvas-frame" data-dragging={dragging} data-far={!close} style={{ backgroundPosition: `${now.x}px ${now.y}px`, backgroundSize: `${dots}px ${dots}px`, backgroundImage: `radial-gradient(circle, ${dot} 1px, transparent 1.5px)` }}
      onPointerDown={down} onPointerMove={drag} onPointerUp={up} onPointerCancel={up} onLostPointerCapture={up} onDragStart={(event) => event.preventDefault()}
      onPointerOver={(event) => { if (event.pointerType === 'mouse' && !dragging) light(event.target); }} onPointerLeave={() => setOver(undefined)}
      onFocus={focus} onBlur={() => setOver(undefined)}>
      <div className="canvas-plane" style={{ transform: `translate(${now.x}px, ${now.y}px) scale(${now.z})`, visibility: size.w ? undefined : 'hidden' }}>
        <svg className="canvas-wires" aria-hidden="true">
          {layout.wires.map((wire) => {
            const { from, to } = wire;
            const { d, x, y, faint } = wirePath(layout.places.get(from)!, layout.places.get(to)!, wire);
            return <g key={from + to} data-faint={faint} data-lit={over === from || over === to} data-dim={!!over && over !== from && over !== to}><path d={d}/><circle cx={x} cy={y} r="3.5"/></g>;
          })}
        </svg>
        {cards.map((card) => <CanvasCard key={card.id} card={card} place={layout.places.get(card.id)!} dim={!lit(card)} close={close} cache={cache}
          linked={(near.get(card.id) ?? []).map((id) => titles.get(id)).join(', ')}/>)}
      </div>
    </div>
    {shown.length > 1 && <div className="canvas-tools canvas-types" role="group" aria-label="Highlight">
      {shown.map((one) => <IconButton key={one.type} icon={one.icon} label={one.label} aria-pressed={type === one.type} onClick={() => setPicked(type === one.type ? undefined : one.type)}/>)}
    </div>}
    <div className="canvas-tools canvas-zoom" role="group" aria-label="Zoom">
      <IconButton icon="minus" label="Zoom out" onClick={() => zoomAt(1 / 1.3, size.w / 2, size.h / 2)}/>
      <IconButton icon="expand" label="Show everything" onClick={() => setView(fits)}/>
      <IconButton icon="plus" label="Zoom in" onClick={() => zoomAt(1.3, size.w / 2, size.h / 2)}/>
    </div>
  </section>;
}
