import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import type { StatusKey } from './status';

export function BoardLanes({ slider, groups, count, children }: {
  slider: boolean; groups: { id: string; word: string; state: StatusKey; size: number }[]; count: number; children: ReactNode;
}) {
  const track = useRef<HTMLDivElement>(null);
  const strip = useRef<HTMLDivElement>(null);
  const [index, setIndex] = useState(0);
  const previousLayout = useRef({ width: 0, slider });
  const previous = useRef(new Map<string, DOMRect>());
  useLayoutEffect(() => {
    const lanes = track.current!;
    if (matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.classList.contains('is-moving-card')) {
      previous.current.clear();
      return;
    }
    const next = new Map<string, DOMRect>();
    const origin = lanes.getBoundingClientRect();
    // Switching layouts is not a card move.
    if (previousLayout.current.width !== origin.width || previousLayout.current.slider !== slider) previous.current.clear();
    previousLayout.current = { width: origin.width, slider };
    for (const button of lanes.querySelectorAll<HTMLElement>('[data-thread-id]')) {
      const id = button.dataset.threadId!;
      const card = button.closest('article')!;
      const rect = card.getBoundingClientRect();
      rect.x -= origin.x;
      rect.y -= origin.y;
      next.set(id, rect);
      const old = previous.current.get(id);
      if (!previous.current.size || card.getAnimations().length) continue;
      const dx = old ? old.x - rect.x : 0;
      const dy = old ? old.y - rect.y : -10;
      if (dx || dy) card.animate([{ transform: `translate(${dx}px, ${dy}px)`, opacity: old ? 1 : 0 }, { transform: 'none', opacity: 1 }],
        { duration: 180, easing: 'cubic-bezier(.2,.8,.2,1)' });
    }
    previous.current = next;
  }, [children, slider]);

  useLayoutEffect(() => {
    const lanes = track.current!;
    Array.from(lanes.children).forEach((lane, i) => lane.toggleAttribute('data-active', slider && i === Math.min(index, count - 1)));
  }, [index, count, slider, groups]);

  function follow() {
    const lanes = track.current!;
    const first = lanes.children[0] as HTMLElement;
    const second = lanes.children[1] as HTMLElement;
    if (!second) return;
    const at = Math.round(lanes.scrollLeft / (second.offsetLeft - first.offsetLeft));
    setIndex(at);
    const bar = strip.current;
    const tab = bar?.children[at] as HTMLElement;
    if (bar && tab) bar.scrollLeft = tab.offsetLeft - (bar.clientWidth - tab.offsetWidth) / 2;
  }
  return <>
    {slider && <div className="lane-strip" role="group" aria-label="Ticket lanes" ref={strip}>
      {groups.map(({ id, word, size }, i) => <button type="button" key={id} aria-pressed={i === Math.min(index, count - 1)} onClick={() => {
        const lanes = track.current!;
        const target = lanes.children[i] as HTMLElement;
        lanes.scrollLeft = target.offsetLeft - (lanes.children[0] as HTMLElement).offsetLeft;
      }}>{word}<span>{size}</span></button>)}
    </div>}
    <div ref={track} className={slider ? 'ticket-lanes lane-slider' : 'ticket-lanes'} data-count={count} onScroll={slider ? follow : undefined}>{children}</div>
  </>;
}
