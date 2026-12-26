import { useLayoutEffect, useRef, type ReactNode } from 'react';

export function BoardLanes({ count, children }: { count: number; children: ReactNode }) {
  const track = useRef<HTMLDivElement>(null);
  const previousLayout = useRef('');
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
    const layout = [origin.width, count].join(':');
    if (previousLayout.current !== layout) previous.current.clear();
    previousLayout.current = layout;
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
  }, [children, count]);

  return <div ref={track} className="ticket-lanes" data-count={count}>{children}</div>;
}
