import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent, type PointerEvent as ReactPointerEvent } from 'react';
import { notify } from './actions';
import { modalOpen } from './layer';
import type { BoardLane } from './board-order';

const manualOnly = 'Sort by Manual to reorder cards.';
const startDistance = 6;
const longPressMs = 500;
const edge = 72;
const inCard = '.card-tools, .undo-chip, .assignee-picker, .card-popover, a, input, textarea';

// The reason a card cannot be dropped on a lane. Only an agent, a person's review or an existing button moves work
// between lanes. A drag never approves, merges, stops a run or completes anything.
const refusals: Record<BoardLane, string> = {
  todo: 'Started work cannot go back to Todo.',
  attention: 'A card moves to Needs you when the work needs you.',
  finished: 'A card moves to Ready to review when its work is finished.',
  work: 'Send the card back to start more work.',
  failed: 'Only a failed run moves here.',
  done: 'Open the card to approve or complete it.',
  stopped: 'Open the card to stop its work.',
};
const refuseLane = (lane: BoardLane) => notify(refusals[lane]);

// shifts says how far each card in the lane moves to open a gap where the dragged card would land; the dragged card's own
// shift is that gap.
type Point = { x: number; y: number };
export type Drag = { id: string; from: BoardLane; over?: BoardLane; index?: number; shifts?: Record<string, Point> };
type Options = {
  manual: boolean;
  // A card may still change lanes when the lane order is automatic.
  blocked: (id: string) => string | undefined;
  // spots are the places in the card's own lane it may go to, as the first and last index; index n is under card n-1.
  spots: (id: string, lane: BoardLane) => [number, number];
  onStart: () => void;
  onEnd: () => void;
  onReorder: (id: string, lane: BoardLane, index: number) => void;
  onAssign: (id: string) => void;
  onTodo: (id: string) => boolean;
  onStep: (id: string, lane: BoardLane, step: -1 | 1) => void;
  onMenu: (id: string) => void;
};

const laneOf = (element: Element | null | undefined) => element?.closest<HTMLElement>('[data-lane]')?.dataset.lane as BoardLane | undefined;
const cardsIn = (lane: BoardLane) => Array.from(document.querySelectorAll<HTMLElement>(`.ticket-board [data-lane="${lane}"] .request-card`));
const idOf = (card: Element) => card.querySelector<HTMLElement>('.ticket-open')?.dataset.threadId;

// places are where the cards sit without their shifts, so an opening gap never moves the gap the pointer is over.
function places(cards: HTMLElement[]) {
  const parent = cards[0]?.offsetParent?.getBoundingClientRect();
  return cards.map((card) => ({ left: (parent?.left ?? 0) + card.offsetLeft, top: (parent?.top ?? 0) + card.offsetTop, width: card.offsetWidth, height: card.offsetHeight }));
}

// shiftsFor lays the lane out as it would be after the drop. Cards side by side trade places; stacked cards keep their
// own heights.
function shiftsFor(cards: HTMLElement[], at: number, index: number) {
  const boxes = places(cards);
  const order = cards.map((_, i) => i).filter((i) => i !== at);
  order.splice(index > at ? index - 1 : index, 0, at);
  const sideways = isSideways(cards);
  const gap = boxes[1].top - boxes[0].top - boxes[0].height;
  const shifts: Record<string, Point> = {};
  let top = boxes[0].top;
  order.forEach((i, to) => {
    const shift = sideways ? { x: boxes[to].left - boxes[i].left, y: boxes[to].top - boxes[i].top } : { x: 0, y: top - boxes[i].top };
    top += boxes[i].height + gap;
    const id = idOf(cards[i]);
    if (id && (shift.x || shift.y)) shifts[id] = shift;
  });
  return shifts;
}

// slotAt is the gap between cards nearest the pointer: 0 is above the first card. The Run failed group sets cards side
// by side, so there the pointer's side of a card counts.
export function slotAt(cards: HTMLElement[], x: number, y: number) {
  const boxes = places(cards);
  const sideways = isSideways(cards);
  const next = boxes.findIndex((box) => sideways ? y < box.top || (y <= box.top + box.height && x < box.left + box.width / 2) : y < box.top + box.height / 2);
  return next < 0 ? cards.length : next;
}
const isSideways = (cards: HTMLElement[]) => cards.length > 1 && cards[0].offsetTop === cards[1].offsetTop;

// useBoardMove moves cards with the mouse (drag), the keyboard (Shift with the arrow keys on a card) and touch (a long
// press opens the card's menu, which has the same moves, so swipes and scrolling keep working).
export function useBoardMove(enabled: boolean, options: Options) {
  const [drag, setDrag] = useState<Drag | null>(null);
  const latest = useRef(options);
  useLayoutEffect(() => {
    latest.current = options;
  });
  const stop = useRef<(() => void) | null>(null);
  useEffect(() => () => stop.current?.(), []);
  const touched = useRef(false);

  function mouseDown(event: ReactPointerEvent, card: HTMLElement, id: string) {
    const from = laneOf(card);
    if (!from) return;
    const start = { x: event.clientX, y: event.clientY };
    const box = card.getBoundingClientRect();
    let now: Drag | null = null;
    let ghost: HTMLElement | undefined;
    let point = start;
    let frame = 0;
    const show = (next: Drag | null) => {
      if (next?.over === now?.over && next?.index === now?.index && !!next === !!now) return;
      now = next;
      setDrag(next);
    };
    const locate = () => {
      const over = laneOf(document.elementFromPoint(point.x, point.y));
      let index: number | undefined;
      let shifts: Drag['shifts'];
      if (over === from && latest.current.manual) {
        const cards = cardsIn(from);
        const at = cards.indexOf(card);
        const [first, last] = latest.current.spots(id, from);
        const slot = Math.max(first, Math.min(last, slotAt(cards, point.x, point.y)));
        // The gaps right above and below the card are where it already is.
        if (slot !== at && slot !== at + 1) {
          index = slot;
          shifts = shiftsFor(cards, at, slot);
        }
      }
      show({ id, from, over, index, shifts });
    };
    const track = card.closest('.ticket-board')?.querySelector('.ticket-lanes');
    const follow = () => {
      if (!ghost) return;
      const up = point.y < edge ? -1 : point.y > window.innerHeight - edge ? 1 : 0;
      if (up) window.scrollBy(0, up * 10);
      let sideways = 0;
      if (track && track.scrollWidth > track.clientWidth) {
        const bounds = track.getBoundingClientRect();
        sideways = point.x < bounds.left + edge ? -1 : point.x > bounds.right - edge ? 1 : 0;
        if (sideways) track.scrollBy(sideways * 10, 0);
      }
      if (up || sideways) locate();
      frame = requestAnimationFrame(follow);
    };
    const begin = () => {
      const reason = latest.current.blocked(id);
      if (reason) {
        end();
        swallowClick(true);
        notify(reason);
        return false;
      }
      latest.current.onStart();
      // The pressed title would keep the card's tools open over the lane.
      (document.activeElement as HTMLElement | null)?.blur();
      ghost = card.cloneNode(true) as HTMLElement;
      ghost.classList.add('card-ghost');
      ghost.inert = true;
      ghost.setAttribute('aria-hidden', 'true');
      for (const element of [ghost, ...ghost.querySelectorAll('[id], [data-thread-id]')]) {
        element.removeAttribute('id');
        element.removeAttribute('data-thread-id');
      }
      ghost.style.maxWidth = `${Math.min(box.width * .8, 240)}px`;
      card.closest('.workbench')?.append(ghost);
      document.documentElement.classList.add('is-moving-card');
      frame = requestAnimationFrame(follow);
      return true;
    };
    const move = (next: PointerEvent) => {
      if (next.pointerId !== event.pointerId) return;
      point = { x: next.clientX, y: next.clientY };
      if (!ghost && (Math.hypot(point.x - start.x, point.y - start.y) < startDistance || !begin())) return;
      locate();
      // The copy shows the title only and hangs under the pointer, inside the card's own lane while the pointer is there,
      // so the place it would land and the cards beside it stay readable.
      const edgeX = now?.over === from ? box.right : window.innerWidth;
      ghost!.style.transform = `translate(${Math.min(point.x + 12, edgeX - ghost!.offsetWidth - 4)}px, ${point.y + 16}px)`;
    };
    const end = () => {
      const moved = !!ghost;
      stop.current = null;
      cancelAnimationFrame(frame);
      ghost?.remove();
      ghost = undefined;
      document.documentElement.classList.remove('is-moving-card');
      window.removeEventListener('pointermove', move);
      window.removeEventListener('pointerup', up);
      window.removeEventListener('pointercancel', end);
      window.removeEventListener('blur', end);
      window.removeEventListener('keydown', key, true);
      show(null);
      if (moved) {
        latest.current.onEnd();
        // Wait for React to make the original card visible again before restoring focus.
        requestAnimationFrame(() => {
          if (document.activeElement !== document.body || !card.isConnected) return;
          card.querySelector<HTMLElement>('.ticket-open')?.focus({ preventScroll: true });
          card.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        });
      }
    };
    const up = () => {
      const dropped = now;
      const moved = !!ghost;
      end();
      if (!moved) return;
      swallowClick(false);
      if (!dropped?.over) return;
      if (dropped.over === from) {
        if (!latest.current.manual) return notify(manualOnly);
        if (dropped.index !== undefined) latest.current.onReorder(id, from, dropped.index);
      } else if (from === 'todo' && dropped.over === 'work') latest.current.onAssign(id);
      else if (from !== 'work' || dropped.over !== 'todo' || !latest.current.onTodo(id)) refuseLane(dropped.over);
    };
    const key = (next: KeyboardEvent) => {
      if (next.key !== 'Escape' || !ghost) return;
      next.preventDefault();
      next.stopPropagation();
      end();
      swallowClick(true);
    };
    stop.current?.();
    stop.current = end;
    window.addEventListener('pointermove', move);
    window.addEventListener('pointerup', up);
    window.addEventListener('pointercancel', end);
    window.addEventListener('blur', end);
    window.addEventListener('keydown', key, true);
  }

  const handlers = enabled ? {
    onPointerDown: (event: ReactPointerEvent) => {
      const target = event.target as Element;
      const card = target.closest<HTMLElement>('.request-card');
      const id = card && idOf(card);
      touched.current = event.pointerType !== 'mouse';
      if (!id || event.button !== 0 || !event.isPrimary || target.closest(inCard)) return;
      if (event.pointerType === 'mouse') mouseDown(event, card, id);
      else {
        stop.current?.();
        stop.current = longPress(event, () => latest.current.onMenu(id));
      }
    },
    // A long press opens the card's own menu, not the browser's.
    onContextMenu: (event: ReactMouseEvent) => { if (touched.current && (event.target as Element).closest('.request-card')) event.preventDefault(); },
    onKeyDown: (event: ReactKeyboardEvent) => {
      const button = event.target as HTMLElement;
      const id = button.dataset.threadId;
      if (!id || !button.matches('.ticket-open') || !event.shiftKey || event.altKey || event.ctrlKey || event.metaKey || !event.key.startsWith('Arrow') || modalOpen()) return;
      const lane = laneOf(button)!;
      event.preventDefault();
      const reason = latest.current.blocked(id);
      if (reason) return notify(reason);
      if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
        if (!latest.current.manual) return notify(manualOnly);
        return latest.current.onStep(id, lane, event.key === 'ArrowUp' ? -1 : 1);
      }
      if (event.key === 'ArrowRight' && lane === 'todo') return latest.current.onAssign(id);
      if (event.key === 'ArrowLeft' && lane === 'work' && latest.current.onTodo(id)) return;
      const lanes = Array.from(document.querySelectorAll<HTMLElement>('.ticket-board [data-lane]'), laneOf);
      const next = lanes[lanes.indexOf(lane) + (event.key === 'ArrowRight' ? 1 : -1)];
      if (next) refuseLane(next);
    },
  } : {};
  return { drag, handlers };
}

export function longPress(event: ReactPointerEvent, open: () => void) {
  const start = { x: event.clientX, y: event.clientY };
  const timer = window.setTimeout(() => {
    end();
    swallowClick(true);
    open();
  }, longPressMs);
  const move = (next: PointerEvent) => { if (Math.hypot(next.clientX - start.x, next.clientY - start.y) > 10) end(); };
  const end = () => {
    window.clearTimeout(timer);
    window.removeEventListener('pointermove', move);
    window.removeEventListener('pointerup', end);
    window.removeEventListener('pointercancel', end);
    window.removeEventListener('scroll', end, true);
  };
  window.addEventListener('pointermove', move);
  window.addEventListener('pointerup', end);
  window.addEventListener('pointercancel', end);
  window.addEventListener('scroll', end, true);
  return end;
}

// swallowClick drops the click a drag or long press ends with, so it does not open the card. down says the button or
// finger is still pressed, so that click comes only after it lifts. A lifted finger also sends a mouse press, which would
// move focus to the card and close the menu that just opened.
export function swallowClick(down: boolean) {
  const drop = (event: Event) => {
    // Opening the Assignee list after a drop clicks its button from code.
    if (!event.isTrusted) return;
    event.preventDefault();
    event.stopPropagation();
  };
  const events = ['mousedown', 'click'];
  for (const name of events) window.addEventListener(name, drop, true);
  const stop = () => { for (const name of events) window.removeEventListener(name, drop, true); };
  const done = () => {
    window.setTimeout(stop, 50);
    // A new press is a new click, however soon it comes.
    window.addEventListener('pointerdown', stop, { capture: true, once: true });
  };
  if (!down) return done();
  window.addEventListener('pointerup', done, { capture: true, once: true });
  window.addEventListener('pointercancel', done, { capture: true, once: true });
}
