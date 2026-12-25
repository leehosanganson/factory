import { useEffect, useMemo, useSyncExternalStore } from 'react';
import { notify, runAction, sameSession } from './actions';
import { api } from './api';
import type { Point } from './canvas-layout';

// Where people put the cards of a project's canvas. The server keeps the places; this tab shows its own changes at once.

// CanvasHome is a project somebody made, or a folder that stands on its own.
export type CanvasHome = { project: string } | { folder: string };
export type Places = Map<string, Point>;
type Answer = { editable?: boolean; places?: ({ folder: string; item: string } & Point)[] };
// moved is where this person put cards. rest is where the others stood then; it counts only for a card without a place.
type Change = { moved: Places; rest: Places } | 'tidy';

// placeKey names one card of a folder: item is the folder itself, a page, a picture or a request.
export const placeKey = (folder: string, item = '') => JSON.stringify([folder, item]);
const read = (answer: Answer | null): Places => new Map((answer?.places ?? []).filter(({ x, y }) => Number.isFinite(x) && Number.isFinite(y))
  .map(({ folder, item, x, y }) => [placeKey(folder, item), { x, y }]));
const write = (places: [string, Point][]) => places.map(([key, { x, y }]) => {
  const [folder, item] = JSON.parse(key) as [string, string];
  return { folder, item, x, y };
});

const farthest = 1_000_000;
const whole = (value: number) => Math.max(-farthest, Math.min(farthest, Math.round(value)));
export const wholePoint = ({ x, y }: Point): Point => ({ x: whole(x), y: whole(y) });

const most = 2000;
// messagesOf is what the server is told of a change. A message holds at most 2,000 places, so an Undo of more takes several.
function messagesOf(moved: Places, rest: Places, known: Places) {
  const all = write([...moved]);
  const others = write([...rest].filter(([key]) => !moved.has(key) && !known.has(key)));
  return Array.from({ length: Math.ceil(all.length / most) }, (_, i) => {
    const part = all.slice(i * most, (i + 1) * most);
    return { moved: part, rest: i ? [] : others.slice(0, most - part.length) };
  });
}

function apply(places: Places, change: Change): Places {
  return change === 'tidy' ? new Map() : new Map([...change.rest, ...places, ...change.moved]);
}
const same = (a: Places, b: Places) => a.size === b.size && [...a].every(([key, { x, y }]) => b.get(key)?.x === x && b.get(key)?.y === y);

const open = new Set<{ home: string; load: () => void }>();
// heardCanvas reads the places of an open canvas again: the one that data names, or any when something may have been missed.
export function heardCanvas(data?: string) {
  let home: string | undefined;
  try {
    const { project, folder } = JSON.parse(data!) as { project?: string; folder?: string };
    home = JSON.stringify(project === undefined ? { folder } : { project });
  } catch { /* It may be any. */ }
  for (const canvas of open) if (!home || canvas.home === home) canvas.load();
}

type Seen = { places: Places; ready: boolean; editable: boolean; failed: boolean; pending: boolean };

function createPlaces(home: string, csrf: string) {
  const { project, folder } = JSON.parse(home) as { project?: string; folder?: string };
  const path = (project === undefined ? '/v1/project-folders/' + encodeURIComponent(folder!) : '/v1/project-groups/' + encodeURIComponent(project)) + '/canvas';
  const call = (method: string, body?: object) => api<Answer | null>(path, {
    method, headers: body && { 'Content-Type': 'application/json' }, body: body && JSON.stringify(body), signal: AbortSignal.timeout(15000),
  }, csrf);
  const listeners = new Set<() => void>();
  let seen: Seen = { places: new Map(), ready: false, editable: false, failed: false, pending: false };
  let server: Places = new Map();
  let waiting: Change[] = [];
  // done are the saved changes that an answer still on its way may not know.
  let done: { change: Change; at: number }[] = [];
  let clock = 0;
  let queue: Promise<unknown> = Promise.resolve();
  let reading = false, again = false;
  function show(more: Partial<Seen> = {}) {
    const places = waiting.reduce(apply, server);
    seen = { ...seen, ...more, places: same(seen.places, places) ? seen.places : places };
    for (const listener of listeners) listener();
  }

  async function load() {
    again = reading;
    if (reading) return;
    reading = true;
    do {
      again = false;
      const began = clock;
      try {
        const answer = await call('GET');
        done = done.filter(({ at }) => at > began);
        server = done.reduce((places, { change }) => apply(places, change), read(answer));
        show({ ready: true, editable: answer?.editable === true, failed: false, pending: again });
      } catch {
        show({ ready: true, failed: true, pending: again });
      }
    } while (again && listeners.size);
    reading = false;
  }

  // save shows a change at once and sends it after the ones before it. When it fails, what it changed goes back.
  function save(change: Change): Promise<Answer | null> {
    waiting = [...waiting, change];
    show();
    const sent = queue.then(async () => {
      try {
        let answer: Answer | null = null;
        if (change === 'tidy') answer = await call('DELETE');
        else for (const message of messagesOf(change.moved, change.rest, server)) await call('PUT', message);
        server = apply(server, change);
        done.push({ change, at: ++clock });
        return answer;
      } finally {
        waiting = waiting.filter((one) => one !== change);
        show();
      }
    });
    // A page that was opened again meanwhile has places of its own.
    queue = sent.then(() => { if (!listeners.size) heardCanvas(home); }, () => undefined);
    return sent;
  }

  async function attempt(action: Parameters<typeof runAction<Answer | null>>[0], failure: string, retry: () => void) {
    const signedIn = sameSession();
    const { ok } = await runAction({ ...action, inlineFailure: true });
    if (!ok && signedIn()) notify(failure, 'error', undefined, { text: 'Try again', run: retry });
  }

  // move puts one card at a new place. standing is where every card of the canvas is, before that.
  function move(key: string, to: Point, standing: Places) {
    const last = waiting.at(-1);
    const rest: Places = new Map();
    for (const [other, place] of standing) if (!server.has(other) || waiting.includes('tidy')) {
      // A card whose own move is not saved yet stands where it was, in case that fails.
      rest.set(other, (last !== 'tidy' && last?.rest.get(other)) || wholePoint(place));
    }
    const moved = new Map([[key, wholePoint(to)]]);
    const before = new Map([[key, wholePoint(standing.get(key)!)]]);
    void attempt({
      label: 'Moved', quiet: true, run: () => save({ moved, rest }),
      // When somebody tidied up since, the others go along: one card alone would draw the whole canvas anew.
      undo: () => save({ moved: before, rest: seen.places.size ? new Map() : new Map([...standing].map(([other, place]) => [other, wholePoint(place)])) }),
    }, 'The card was not moved.', () => move(key, to, standing));
  }

  // tidy takes every place away. undone is told when the person wants them back.
  function tidy(undone: () => void) {
    void attempt({
      label: 'Tidied up', run: () => save('tidy'), undo: (answer) => { undone(); return save({ moved: read(answer), rest: new Map() }); },
    }, 'The cards were not tidied up.', () => tidy(undone));
  }

  return {
    home, load, move, tidy, seen: () => seen,
    retry() { show({ pending: true }); void load(); },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
  };
}

// usePlaces reads the places of one canvas, and again each time version changes or somebody moved a card.
export function usePlaces(home: CanvasHome, csrf: string, version: number) {
  const key = JSON.stringify(home);
  const store = useMemo(() => createPlaces(key, csrf), [key, csrf]);
  const seen = useSyncExternalStore(store.subscribe, store.seen);
  useEffect(() => { void store.load(); }, [store, version]);
  useEffect(() => {
    open.add(store);
    return () => { open.delete(store); };
  }, [store]);
  const { move, tidy, retry } = store;
  return { ...seen, move, tidy, retry };
}
