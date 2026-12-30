import { useEffect, useLayoutEffect, useRef, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react';
import { phoneLayout } from './layout';
import { Sheet, useLayer } from './layer';
import { useNarrowScreen } from './phone-fold';

// moveFocus is arrow, Home and End movement between a menu's items.
export function moveFocus(event: ReactKeyboardEvent, selector: string) {
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
  const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(selector));
  if (!items.length) return;
  event.preventDefault();
  const index = items.indexOf(document.activeElement as HTMLElement);
  const next = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1
    : event.key === 'ArrowDown' ? (index + 1) % items.length : (index <= 0 ? items.length - 1 : index - 1);
  items[next].focus();
}

type Props = {
  label: string;
  // anchor finds the control or card the popover belongs to; it is asked again whenever the page scrolls or changes.
  anchor: () => HTMLElement | null;
  returnFocus?: () => HTMLElement | null;
  onClose: () => void;
  children: ReactNode;
};

// firstItem is the field, else the chosen item, else the first one.
const firstItem = (root: HTMLElement | null) => root?.querySelector<HTMLElement>('[data-autofocus], [aria-checked="true"]') ?? root?.querySelector<HTMLElement>('button, a');

// CardPopover is one small menu for a ticket: under its card or control on a computer, a bottom sheet on a phone.
export function CardPopover(props: Props) {
  const phone = useNarrowScreen(phoneLayout);
  const body = useRef<HTMLDivElement>(null);
  if (!phone && !props.anchor()?.closest('.backlog-sheet')) return <Floating {...props}/>;
  return <Sheet open onClose={props.onClose} className="assignee-sheet card-sheet" label={props.label} returnFocus={props.returnFocus}
    initialFocus={() => firstItem(body.current)}>
    <h2>{props.label}</h2>
    <div ref={body}>{props.children}</div>
  </Sheet>;
}

function Floating({ label, anchor, returnFocus, onClose, children }: Props) {
  const box = useRef<HTMLDivElement>(null);
  const clickedAway = useRef(false);
  // A press on the button that opened the menu is left to that button, which closes it.
  const onOpener = useRef(false);
  const latest = useRef({ anchor, onClose });
  useLayoutEffect(() => {
    latest.current = { anchor, onClose };
  });
  useLayoutEffect(() => {
    const node = box.current!;
    function place() {
      const from = latest.current.anchor()?.getBoundingClientRect();
      if (!from) return;
      const { offsetWidth: width, offsetHeight: height } = node;
      const below = from.bottom + 4 + height <= window.innerHeight - 8;
      node.style.left = `${Math.max(8, Math.min(from.left, document.documentElement.clientWidth - width - 8))}px`;
      node.style.top = `${Math.max(8, below ? from.bottom + 4 : from.top - height - 4)}px`;
    }
    node.showPopover();
    place();
    const sizes = new ResizeObserver(place);
    sizes.observe(node);
    window.addEventListener('scroll', place, true);
    window.addEventListener('resize', place);
    return () => {
      sizes.disconnect();
      window.removeEventListener('scroll', place, true);
      window.removeEventListener('resize', place);
    };
  }, []);
  useLayer(box, true, { close: onClose, returnFocus, leaveFocus: () => clickedAway.current, initialFocus: () => firstItem(box.current) });
  useEffect(() => {
    function outside(event: PointerEvent) {
      const opener = latest.current.anchor();
      onOpener.current = opener instanceof HTMLButtonElement && opener.contains(event.target as Node);
      if (onOpener.current || box.current?.contains(event.target as Node)) return;
      clickedAway.current = true;
      latest.current.onClose();
    }
    document.addEventListener('pointerdown', outside, true);
    return () => document.removeEventListener('pointerdown', outside, true);
  }, []);
  return <div ref={box} popover="manual" className="card-popover" aria-label={label} role="group"
    onBlur={(event) => {
      // Leaving the browser window also blurs; only a move to another control on the page closes the menu.
      if (onOpener.current && event.relatedTarget === anchor()) return;
      if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) { clickedAway.current = true; onClose(); }
    }}>{children}</div>;
}
