import { Component, createRef, type ReactElement, type MouseEventHandler } from 'react';

type Props = {
  rows: ReactElement[];
  ready: boolean;
  view: string;
  onClickCapture: MouseEventHandler;
};

// React takes this snapshot before it moves any nodes. It includes partially finished
// transforms, and the reader's actual position after scrolling or opening files.
export class DiscussionList extends Component<Props> {
  private list = createRef<HTMLOListElement>();

  getSnapshotBeforeUpdate(previous: Props) {
    const { rows, view } = this.props;
    if (!previous.ready || (previous.rows.length === rows.length && previous.rows.every((row, i) => row.key === rows[i].key))) return null;
    const list = this.list.current!;
    const sheet = list.closest('.request-peek');
    const top = sheet?.querySelector('.peek-actions')?.getBoundingClientRect().bottom ?? 0;
    const reading = view === previous.view && list.getBoundingClientRect().top < top;
    const before = new Map(Array.from(list.children, row => [row, row.getBoundingClientRect()] as const));
    return { before, reading, top, sheet, width: list.clientWidth };
  }

  componentDidUpdate(_previous: Props, _state: unknown, snapshot: ReturnType<DiscussionList['getSnapshotBeforeUpdate']>) {
    if (!snapshot) return;
    const { before, reading, top, sheet, width } = snapshot;
    const list = this.list.current!;
    const rows = Array.from(list.children);
    for (const row of rows) for (const animation of row.getAnimations()) animation.cancel();
    if (list.clientWidth !== width) return;
    if (reading) {
      for (const [row, rect] of before) {
        if (rect.bottom <= top || !list.contains(row)) continue;
        (sheet ?? window).scrollBy(0, row.getBoundingClientRect().top - rect.top);
        break;
      }
      return;
    }
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    const moves = rows.map(row => ({ row, old: before.get(row), top: row.getBoundingClientRect().top }));
    for (const { row, old, top } of moves) {
      const dy = old ? old.top - top : -10;
      if (dy) row.animate([{ transform: `translateY(${dy}px)`, opacity: old ? 1 : 0 }, { transform: 'none', opacity: 1 }],
        { duration: 200, easing: 'cubic-bezier(.2,.8,.2,1)' });
    }
  }

  render() {
    return <ol ref={this.list} className="ticket-discussion" aria-label="Discussion" onClickCapture={this.props.onClickCapture}>{this.props.rows}</ol>;
  }
}
