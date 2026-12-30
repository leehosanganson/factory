import { Component, createRef, type ReactElement, type MouseEventHandler } from 'react';
import { glide, seen, slideFrom } from './motion';

type Props = {
  assets?: import('./ticket-assets').TicketAsset[];
  rows: ReactElement[];
  ready: boolean;
  view: string;
  onReading: (reading: boolean) => void;
  onClickCapture: MouseEventHandler;
};

export class DiscussionList extends Component<Props> {
  private list = createRef<HTMLOListElement>();
  private sheet: Element | null = null;
  private anchor?: { row: Element; top: number };
  private observer = new ResizeObserver(() => this.restore());

  componentDidMount() {
    const list = this.list.current!;
    this.sheet = list.closest('.request-peek');
    (this.sheet ?? window).addEventListener('scroll', this.remember);
    this.observer.observe(list);
  }

  componentWillUnmount() {
    (this.sheet ?? window).removeEventListener('scroll', this.remember);
    this.observer.disconnect();
  }

  // On a phone the sheet slides in, so a place is measured from the sheet and not from the window.
  private top = (row: Element) => row.getBoundingClientRect().top - (this.sheet?.getBoundingClientRect().top ?? 0);

  private remember = () => {
    const list = this.list.current!;
    // The sheet's own header covers the top of the list, but on a phone it scrolls away with it.
    const top = this.sheet ? Math.max(this.sheet.getBoundingClientRect().top, this.sheet.querySelector('.peek-actions')?.getBoundingClientRect().bottom ?? 0) : 0;
    const rect = list.getBoundingClientRect();
    const reading = this.props.ready && rect.top < top && rect.bottom > top;
    const row = reading && Array.from(list.children).find(child => child.getBoundingClientRect().bottom > top);
    if (!!row !== !!this.anchor) this.props.onReading(!!row);
    this.anchor = row ? { row, top: this.top(row) } : undefined;
  };

  // Measure the remaining shift, not the change in height. The browser may have
  // anchored already, or the reader may have opened a file in this very row.
  private restore() {
    const anchor = this.anchor;
    if (anchor?.row.isConnected) {
      const shift = this.top(anchor.row) - anchor.top;
      if (shift) (this.sheet ?? window).scrollBy(0, shift);
    }
    this.remember();
  }

  getSnapshotBeforeUpdate(previous: Props) {
    const { rows, view } = this.props;
    const field = document.activeElement;
    if (previous.assets !== this.props.assets && field?.closest('.comment-composer') && this.list.current?.closest('.thread-result')?.contains(field)) {
      return { field, top: field.getBoundingClientRect().top };
    }
    if (this.anchor && view === previous.view && previous.assets !== this.props.assets) return 'reading' as const;
    if (!previous.ready || (previous.rows.length === rows.length && previous.rows.every((row, i) => row.key === rows[i].key))) return null;
    if (this.anchor && view === previous.view) return 'reading' as const;
    const list = this.list.current!;
    const before = seen(Array.from(list.children, row => [row, row] as const));
    return { before, width: list.clientWidth };
  }

  componentDidUpdate(_previous: Props, _state: unknown, snapshot: ReturnType<DiscussionList['getSnapshotBeforeUpdate']>) {
    if (!snapshot) return;
    if (typeof snapshot === 'object' && snapshot.field) {
      if (snapshot.field.isConnected) (this.sheet ?? window).scrollBy(0, snapshot.field.getBoundingClientRect().top - snapshot.top);
      return;
    }
    const list = this.list.current!;
    const rows = Array.from(list.children);
    const still = () => slideFrom(new Map(), rows.map(row => [row, row]));
    if (snapshot === 'reading') { still(); return this.restore(); }
    this.anchor = undefined;
    this.remember();
    const { before, width } = snapshot;
    if (list.clientWidth !== width) return still();
    if (!before.size && rows.length === 1 && rows[0].matches('[data-send="pending"]')) {
      return glide(rows[0], { x: 0, y: -10 }, { fade: 'in' });
    }
    slideFrom(before, rows.map(row => [row, row]));
  }

  render() {
    return <ol ref={this.list} className="ticket-discussion" aria-label="Discussion" onClickCapture={this.props.onClickCapture}>{this.props.rows}</ol>;
  }
}
