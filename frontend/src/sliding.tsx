import { Component, createRef, type HTMLAttributes } from 'react';
import { seen, slideFrom, type Places } from './motion';

type Props = HTMLAttributes<HTMLElement> & { as?: 'ul' | 'div' };
type Before = { places: Places; left: number; top: number; width: number };

// SlidingList is a list whose rows slide when their order or number changes: a row that leaves closes its gap, and a new
// one makes room. A list that moves as a whole does not slide its rows.
export class SlidingList extends Component<Props> {
  private list = createRef<HTMLElement>();

  // A row that a hand holds is moved by that hand.
  private rows = () => Array.from(this.list.current!.children).filter((row) => !row.hasAttribute('data-held')).map((row) => [row, row] as const);

  getSnapshotBeforeUpdate(): Before {
    const { left, top, width } = this.list.current!.getBoundingClientRect();
    return { places: seen(this.rows()), left, top, width };
  }

  componentDidUpdate(_props: Props, _state: unknown, before: Before) {
    const { left, top, width } = this.list.current!.getBoundingClientRect();
    for (const place of before.places.values()) {
      place.x += left - before.left;
      place.y += top - before.top;
    }
    slideFrom(width === before.width ? before.places : new Map(), this.rows());
  }

  render() {
    const { as: Tag = 'ul', ...rest } = this.props;
    return <Tag {...rest} ref={this.list as never}/>;
  }
}
