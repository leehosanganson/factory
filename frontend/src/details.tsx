import { Fragment, type ReactNode } from 'react';

// Comma is not visible: on screen a gap separates the details of a row, but a screen reader and copied text need a mark.
export function Comma() {
  return <><span className="visually-hidden">,</span>{' '}</>;
}

// Details shows short facts beside each other. Each one wraps as a unit.
export function Details({ items, className = '' }: { items: ReactNode[]; className?: string }) {
  return <span className={`row-details ${className}`.trim()}>{items.filter(Boolean).map((item, index) => <Fragment key={index}>
    {index > 0 && <Comma/>}<span className="row-detail">{item}</span>
  </Fragment>)}</span>;
}
