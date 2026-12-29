import { Component, createRef, type ReactNode } from 'react';
import { heldByFinger } from './board-move';
import { seen, slideFrom, type Places } from './motion';

type Props = { count: number; children: ReactNode; attention: number; hidden: number };
type Before = { places: Places; width: number; anchors: { card: Element; top: number }[] };

// Read where the cards are before React changes them: a layout effect alone sees only the new places. A card that moved
// slides from its old place, also while a held card makes the others give way (board-move.tsx).
export class BoardLanes extends Component<Props> {
  private track = createRef<HTMLDivElement>();

  private cards = () => Array.from(this.track.current!.querySelectorAll<HTMLElement>('[data-thread-id]'), (button) => [button.dataset.threadId!, button.closest('article')!] as const);

  componentDidMount() {
    // Only a listener that was there before the touch, and that may refuse, keeps the page still under a lifted card.
    this.track.current!.addEventListener('touchmove', (event) => { if (heldByFinger() && event.cancelable) event.preventDefault(); }, { passive: false });
  }

  getSnapshotBeforeUpdate(previous: Props): Before {
    const anchors: Before['anchors'] = [];
    // The browser may already have compensated for some of the shift, so remember the card under the reader.
    if (window.scrollY && (previous.attention !== this.props.attention || previous.hidden !== this.props.hidden)) {
      const header = document.querySelector('.page-head')?.getBoundingClientRect().bottom ?? 0;
      for (const card of document.querySelectorAll('.ticket-lanes article')) {
        const { top, left, right } = card.getBoundingClientRect();
        if (top >= header && top < window.innerHeight && right > 0 && left < window.innerWidth) anchors.push({ card, top });
      }
    }
    return { places: seen(this.cards()), width: this.track.current!.clientWidth, anchors };
  }

  componentDidUpdate(previous: Props, _state: unknown, { places, width, anchors }: Before) {
    const anchor = anchors.find(({ card }) => card.isConnected);
    if (anchor) window.scrollBy(0, anchor.card.getBoundingClientRect().top - anchor.top);
    // Switching layouts is not a card move.
    const same = previous.count === this.props.count && this.track.current!.clientWidth === width;
    slideFrom(same ? places : new Map(), this.cards());
  }

  render() {
    return <div ref={this.track} className="ticket-lanes">{this.props.children}</div>;
  }
}
