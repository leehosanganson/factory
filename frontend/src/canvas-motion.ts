import { useSyncExternalStore } from 'react';
import type { Place } from './canvas-layout';

const glideMs = 200;
type Glide = { from: Place; to: Place; start: number };

// createMotion holds the places of the cards that move now: the one in a person's hand, and those on the way to a new
// place. Only they and their lines render again for each step.
export function createMotion() {
  const at = new Map<string, Place>();
  const glides = new Map<string, Glide>();
  const listeners = new Set<() => void>();
  let held: string | undefined;
  let frame = 0;
  const tell = () => listeners.forEach((listener) => listener());
  function step(now: number) {
    for (const [id, { from, to, start }] of glides) {
      const left = 1 - Math.max(0, Math.min(1, (now - start) / glideMs));
      if (left) at.set(id, { ...to, x: to.x + (from.x - to.x) * left ** 3, y: to.y + (from.y - to.y) * left ** 3 });
      else drop(id);
    }
    frame = glides.size ? requestAnimationFrame(step) : 0;
    tell();
  }
  const drop = (id: string) => { at.delete(id); glides.delete(id); };
  return {
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    get: (id: string) => at.get(id),
    held: () => held,
    hold(id: string, place: Place) {
      held = id;
      glides.delete(id);
      at.set(id, place);
      tell();
    },
    // release leaves the card where the person put it, until settle.
    release() { held = undefined; },
    // settle lets every card that is not held go from where it was seen to its place, and says whether one glides there.
    settle(before: Map<string, Place>, places: Map<string, Place>) {
      const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
      for (const id of at.keys()) if (id !== held && !places.has(id)) drop(id);
      for (const [id, to] of places) {
        const from = at.get(id) ?? before.get(id);
        if (id === held || !from) continue;
        const known = glides.get(id);
        if (known?.to.x === to.x && known.to.y === to.y) continue;
        if (still || Math.hypot(from.x - to.x, from.y - to.y) < 1) { drop(id); continue; }
        at.set(id, from);
        glides.set(id, { from, to, start: performance.now() });
      }
      if (glides.size) frame ||= requestAnimationFrame(step);
      tell();
      return glides.size > 0;
    },
    stop() {
      cancelAnimationFrame(frame);
      frame = 0;
    },
  };
}
export type Motion = ReturnType<typeof createMotion>;

// useShown is where a card is seen now.
export const useShown = (motion: Motion, id: string, place: Place) => useSyncExternalStore(motion.subscribe, () => motion.get(id) ?? place);
