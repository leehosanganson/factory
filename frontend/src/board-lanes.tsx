import { Component, useLayoutEffect, useRef, type ReactNode } from 'react';

type Props = { count: number; children: ReactNode; attention: number; hidden: number };

// Read the card under the reader before React inserts or removes questions. A layout effect alone
// sees only the new positions. The browser may already have compensated for some of the shift.
export class BoardLanes extends Component<Props> {
  getSnapshotBeforeUpdate(previous: Props) {
    if (!window.scrollY || (previous.attention === this.props.attention && previous.hidden === this.props.hidden)) return null;
    const header = document.querySelector('.page-head')?.getBoundingClientRect().bottom ?? 0;
    const anchors: { card: Element; top: number }[] = [];
    for (const card of document.querySelectorAll('.ticket-lanes article')) {
      const { top, left, right } = card.getBoundingClientRect();
      if (top >= header && top < window.innerHeight && right > 0 && left < window.innerWidth) anchors.push({ card, top });
    }
    return anchors;
  }

  componentDidUpdate(_previous: Props, _state: unknown, snapshot: ReturnType<BoardLanes['getSnapshotBeforeUpdate']>) {
    const anchor = snapshot?.find(({ card }) => card.isConnected);
    if (anchor) window.scrollBy(0, anchor.card.getBoundingClientRect().top - anchor.top);
  }

  render() {
    return <LaneTrack {...this.props}/>;
  }
}

function LaneTrack({ count, children, attention, hidden }: Props) {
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
    const layout = [origin.width, count, attention, hidden].join(':');
    if (previousLayout.current !== layout) previous.current.clear();
    previousLayout.current = layout;
    for (const button of lanes.querySelectorAll<HTMLElement>('[data-thread-id]')) {
      const id = button.dataset.threadId!;
      const card = button.closest('article')!;
      const rect = card.getBoundingClientRect();
      rect.x += lanes.scrollLeft - origin.x;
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
  }, [children, count, attention, hidden]);

  return <div ref={track} className="ticket-lanes">{children}</div>;
}
