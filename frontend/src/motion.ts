// How things move in Factory. docs/ux/taste.md has the rules; every movement of an element goes through this file, so all
// of them can be turned round where they are, stop for reduced motion and cost no layout work while they run.
// View Transitions are not used: they hold back input and drawing while they take their pictures, and a second one jumps
// to the end of the first.

// The same easing and lengths as --ease, --menu, --rise and --open in styles/base.css.
export const ease = 'cubic-bezier(.2, .8, .2, 1)';
export const lengths = { menu: 140, rise: 180, open: 200 };

const reduced = matchMedia('(prefers-reduced-motion: reduce)');
// A hidden tab draws nothing, so a movement there would only wait for the reader to come back.
export const moves = () => !reduced.matches && !document.hidden;

const running = new Map<Element, { animation: Animation; done?: () => void }>();
function end(element: Element, animation: Animation) {
  const now = running.get(element);
  if (now?.animation !== animation) return;
  running.delete(element);
  now.done?.();
}
// Events of an animation wait for the next frame, which a hidden tab does not draw, so everything ends here by hand.
function stopAll() {
  if (moves()) return;
  for (const [element, { animation }] of [...running]) {
    animation.finish();
    end(element, animation);
  }
}
reduced.addEventListener('change', stopAll);
document.addEventListener('visibilitychange', stopAll);

function play(element: Element, frames: Keyframe[], options: KeyframeAnimationOptions, done?: () => void) {
  halt(element);
  const animation = element.animate(frames, options);
  running.set(element, { animation, done });
  animation.onfinish = () => end(element, animation);
}
function halt(element: Element) {
  const now = running.get(element);
  running.delete(element);
  now?.animation.cancel();
}

export type Offset = { x: number; y: number };

// caught stops an element for the hand that takes hold of it, and says how far from its own place that was.
export function caught(element: Element): Offset {
  const { transform } = getComputedStyle(element);
  halt(element);
  if (transform === 'none') return { x: 0, y: 0 };
  const { m41: x, m42: y } = new DOMMatrix(transform);
  return { x, y };
}

// settling is the way from an offset to rest in a critically damped spring: it keeps the speed of the hand (in pixels per
// millisecond) and neither bounces nor ends with a jump. The numbers are what is left of the offset, a frame apart.
const stiffness = 1 / 32;
const frame = 1000 / 60;
export function settling(from: number, speed: number): number[] {
  const left: number[] = [];
  for (let at = 0; at < 320; at += frame) {
    const now = (from + (speed + stiffness * from) * at) * Math.exp(-stiffness * at);
    if (at > 100 && Math.abs(now) < .5) break;
    left.push(now);
  }
  return [...left, 0];
}

// glide moves an element from an offset to its own place. With a speed it goes on the way the hand threw it.
// `fade` lets it appear on the way, or be gone at the end.
export function glide(element: Element, from: Offset, { speed, fade, done }: { speed?: Offset; fade?: 'in' | 'out'; done?: () => void } = {}) {
  halt(element);
  if (!moves()) return done?.();
  if (!speed) {
    play(element, [{ transform: `translate(${from.x}px, ${from.y}px)`, ...fade === 'in' && { opacity: 0 } }, { transform: 'none' }], { duration: lengths.rise, easing: ease }, done);
    return;
  }
  const x = settling(from.x, speed.x), y = settling(from.y, speed.y);
  const steps = Math.max(x.length, y.length);
  play(element, Array.from({ length: steps }, (_, i) => ({ transform: `translate(${x[i] ?? 0}px, ${y[i] ?? 0}px)`, ...fade === 'out' && { opacity: Math.min(1, 2 - 2 * i / (steps - 1)) } })), { duration: (steps - 1) * frame }, done);
}

// Places are where a list of rows was seen, by a name that outlives the element: a card that changes lanes is made anew.
export type Places = Map<unknown, Offset>;
export function seen<Key>(rows: Iterable<readonly [Key, Element]>): Places {
  const places: Places = new Map();
  for (const [key, element] of rows) {
    const { left, top } = element.getBoundingClientRect();
    places.set(key, { x: left, y: top });
  }
  return places;
}

// slideFrom moves rows from where they were seen to where they are now. A row that was not there fades in. Only rows in
// sight at either end move, and a long list that arrives at once does not. Without old places the rows stand still.
const manyNew = 8;
export function slideFrom<Key>(before: Places, rows: Iterable<readonly [Key, Element]>) {
  const all = [...rows];
  for (const [, element] of all) halt(element);
  if (!before.size || !moves()) return;
  const height = window.innerHeight;
  const many = all.filter(([key]) => !before.has(key)).length > manyNew;
  // Read every place first: a movement started in between would make the next read work out the layout again.
  const steps = all.map(([key, element]) => ({ element, old: before.get(key), now: element.getBoundingClientRect() }));
  for (const { element, old, now } of steps) {
    if (!old && many) continue;
    const from = old ? { x: old.x - now.left, y: old.y - now.top } : { x: 0, y: -10 };
    if (Math.abs(from.x) < .5 && Math.abs(from.y) < .5) continue;
    const visible = (top: number) => top < height && top + now.height > 0;
    if (visible(now.top) || visible(now.top + from.y)) glide(element, from, { fade: old ? undefined : 'in' });
  }
}

// appear brings a new page in over the old one's place: it is there at once, and only its last bit of ink fades in.
export function appear(element: Element) {
  if (moves()) play(element, [{ opacity: .4 }, { opacity: 1 }], { duration: lengths.menu, easing: ease });
}

// Tracker remembers the last moments of a pointer, so a flick counts and a hand that stopped first throws nothing.
// It takes the time of each event itself: a busy page handles an event later than it happened.
export class Tracker {
  private points: { at: number; x: number; y: number }[] = [];
  add(x: number, y: number, at: number) {
    this.points = [...this.points.filter((point) => at - point.at < 80), { at, x, y }];
  }
  speed(at = performance.now()): Offset {
    const recent = this.points.filter((point) => at - point.at < 80);
    const [first, last] = [recent[0], recent.at(-1)];
    if (!first || !last || last.at - first.at < 8) return { x: 0, y: 0 };
    return { x: (last.x - first.x) / (last.at - first.at), y: (last.y - first.y) / (last.at - first.at) };
  }
}

// --- Layers ---
// A layer says in CSS where it comes from: `--away` is its transform when it is gone and `--away-fade` its opacity. A menu
// also gives a `transform-origin` at its button. Without `--away` a layer does not move.
type Way = { transform: string; opacity: number; duration: number };
const panelOf = (layer: HTMLElement) => layer.querySelector<HTMLElement>(':scope > [data-panel]') ?? layer;
function wayOf(panel: HTMLElement): Way | undefined {
  const style = getComputedStyle(panel);
  const transform = style.getPropertyValue('--away').trim();
  if (!transform) return;
  return { transform, opacity: Number(style.getPropertyValue('--away-fade') || 1), duration: transform.startsWith('translate') ? lengths.open : lengths.menu };
}
const shown = (panel: HTMLElement) => { const { transform, opacity } = getComputedStyle(panel); return { transform, opacity: Number(opacity) }; };

// thrown is the speed a layer was let go with, until it leaves.
const thrown = new WeakMap<Element, { speed: number }>();
const kindOf = (layer: HTMLElement) => layer.classList[0] ?? '';
type Copy = { panel: HTMLElement; shade: Element | null; drop: () => void };
const copies = new Map<string, Copy>();

// enter opens a layer. One that is still leaving turns round where it is.
export function enter(layer: HTMLElement) {
  const panel = panelOf(layer);
  if (thrown.delete(panel)) panel.style.transform = '';
  const last = copies.get(kindOf(layer));
  const from = last && shown(last.panel);
  const dim = last?.shade ? getComputedStyle(last.shade).opacity : 0;
  last?.drop();
  if (!moves()) return;
  const way = wayOf(panel);
  if (!way) return;
  play(panel, [from ?? { transform: way.transform, opacity: way.opacity }, { transform: 'none', opacity: 1 }], { duration: way.duration, easing: ease });
  const back = layer.querySelector(':scope > [data-shade]');
  if (back) play(back, [{ opacity: dim }, { opacity: 1 }], { duration: way.duration, easing: ease });
}

// leave shows a closed layer going away. The layer itself is gone at once, so focus, keys and the page never wait: what
// moves is a copy that nobody can reach. A layer that React has already taken out is shown again in its parent.
export function leave(layer: HTMLElement, parent: Element | null) {
  if (!moves() || !parent?.isConnected) return;
  const panel = panelOf(layer);
  const shade = layer.querySelector(':scope > [data-shade]');
  const dim = shade && layer.isConnected ? getComputedStyle(shade).opacity : 1;
  const entering = running.get(panel)?.animation;
  const modal = layer instanceof HTMLDialogElement && layer.open;
  const box = panel.getBoundingClientRect();
  const scrolled = [panel, ...panel.querySelectorAll('*')].map((element, index) => [index, element.scrollTop, element.scrollLeft] as const).filter(([, top, left]) => top || left);
  const copy = layer.cloneNode(true) as HTMLElement;
  copy.inert = true;
  copy.hidden = false;
  copy.setAttribute('aria-hidden', 'true');
  copy.classList.add('is-leaving');
  for (const element of [copy, ...copy.querySelectorAll('[id], [name], [autofocus], [aria-label]')]) for (const name of ['id', 'name', 'autofocus', 'aria-label']) element.removeAttribute(name);
  // A toast goes on outside the layer, so the copy does not show it a second time.
  for (const element of copy.querySelectorAll('iframe, video, audio, .action-toast')) element.remove();
  const gone = panelOf(copy);
  gone.style.transform = '';
  parent.append(copy);
  const way = wayOf(gone);
  if (!way) return copy.remove();
  if (copy.popover) {
    copy.popover = 'manual';
    copy.showPopover();
  }
  let from: { transform: string; opacity: number };
  if (layer.isConnected) from = shown(panel);
  else {
    // Out of the page the layer has no place of its own any more, so the copy finds it in the same opening movement.
    const again = entering && gone.animate((entering.effect as KeyframeEffect).getKeyframes(), entering.effect!.getTiming());
    if (again) again.currentTime = entering.currentTime;
    from = shown(gone);
    again?.cancel();
  }
  let back = copy.querySelector(':scope > [data-shade]');
  if (modal) {
    const cover = document.createElement('div');
    cover.className = 'leaving-shade';
    cover.style.background = getComputedStyle(layer, '::backdrop').backgroundColor;
    copy.before(cover);
    back = cover;
    // Only a real dialog stands in the middle of the window by itself.
    const moved = from.transform === 'none' ? { m41: 0, m42: 0 } : new DOMMatrix(from.transform);
    Object.assign(copy.style, { position: 'fixed', inset: 'auto', left: '0', top: '0', width: `${panel.offsetWidth}px`, height: `${panel.offsetHeight}px`, maxWidth: 'none', maxHeight: 'none', margin: '0' });
    const at = gone.getBoundingClientRect();
    copy.style.left = `${box.left - moved.m41 - at.left}px`;
    copy.style.top = `${box.top - moved.m42 - at.top}px`;
  }
  const elements = [gone, ...gone.querySelectorAll('*')];
  for (const [index, top, left] of scrolled) elements[index]?.scrollTo({ top, left, behavior: 'instant' });
  const kind = kindOf(layer);
  copies.get(kind)?.drop();
  const drop = () => {
    copy.remove();
    if (modal) back?.remove();
    if (copies.get(kind)?.drop === drop) copies.delete(kind);
  };
  copies.set(kind, { panel: gone, shade: back, drop });
  // A thrown sheet goes at least as fast as the hand.
  const speed = thrown.get(panel)?.speed ?? 0;
  const transform = thrown.has(panel) ? 'translateY(100%)' : way.transform;
  const duration = speed > 0 ? Math.max(80, Math.min(way.duration, (window.innerHeight - box.top) / speed)) : way.duration;
  if (back) play(back, [{ opacity: dim }, { opacity: 0 }], { duration, easing: ease });
  play(gone, [from, { transform, opacity: way.opacity }], { duration, easing: ease }, drop);
}

// closesBy says whether a sheet pulled down this far and let go at this speed closes: far enough, or thrown down.
export const closesBy = (down: number, speed: number) => (down >= 60 && speed > -.1) || (down > 12 && speed > .4);

type Press = { button: number; timeStamp: number; pointerId: number; clientX: number; clientY: number; currentTarget: Element };
// pull lets a finger on a handle hold its sheet: the sheet stays under the finger, and on release closes or goes back.
export function pull(event: Press, panel: HTMLElement, { close, up }: { close: () => void; up?: () => void }) {
  if (event.button !== 0) return;
  const handle = event.currentTarget as HTMLElement;
  const { pointerId } = event;
  // A sheet caught on its way is held where it is.
  thrown.delete(panel);
  const offset = caught(panel).y;
  let down = offset;
  const start = event.clientY;
  const hand = new Tracker();
  hand.add(0, event.clientY, event.timeStamp);
  const shade = panel.parentElement?.querySelector<HTMLElement>(':scope > [data-shade]');
  const show = () => {
    panel.style.transform = down > 0 ? `translateY(${down}px)` : '';
    if (shade) shade.style.opacity = down > 0 ? String(1 - down / panel.offsetHeight) : '';
  };
  show();
  try { handle.setPointerCapture(pointerId); } catch { /* best-effort: throws when the pointer is no longer active */ }
  const stop = new AbortController(), { signal } = stop;
  const rest = (speed: number) => {
    const from = Math.max(0, down);
    down = 0;
    show();
    if (from) glide(panel, { x: 0, y: from }, { speed: { x: 0, y: speed } });
  };
  handle.addEventListener('pointermove', (next) => {
    if (next.pointerId !== pointerId) return;
    down = offset + next.clientY - start;
    hand.add(0, next.clientY, next.timeStamp);
    show();
  }, { signal });
  handle.addEventListener('pointerup', (next) => {
    if (next.pointerId !== pointerId) return;
    stop.abort();
    const travel = next.clientY - start;
    down = offset + travel;
    const speed = hand.speed(next.timeStamp).y;
    if (closesBy(travel, speed)) {
      const release = { speed };
      thrown.set(panel, release);
      close();
      // Only undo this pull, never a later one.
      const settle = () => {
        if (thrown.get(panel) !== release || !panel.isConnected || (panel instanceof HTMLDialogElement && !panel.open)) return;
        thrown.delete(panel);
        rest(0);
      };
      // A dialog can stay open to ask about unsaved words, and says so at once. Any other sheet closes through the
      // browser's history, which can take many frames.
      if (panel instanceof HTMLDialogElement) requestAnimationFrame(settle);
      else setTimeout(settle, 1000);
      return;
    }
    const lifted = travel <= -16;
    rest(speed);
    if (lifted) up?.();
  }, { signal });
  for (const name of ['pointercancel', 'lostpointercapture'] as const) handle.addEventListener(name, (next) => {
    if (next.pointerId !== pointerId) return;
    stop.abort();
    rest(0);
  }, { signal });
}
