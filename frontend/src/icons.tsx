import { useEffect, useRef, type ComponentProps } from 'react';
import { Kbd } from './shortcuts';

const icons = {
  addRow: 'M3 3h18v8H3z M12 14v8 M8 18h8',
  removeRow: 'M3 3h18v8H3z M8 18h8',
  addColumn: 'M3 3h8v18H3z M14 12h8 M18 8v8',
  removeColumn: 'M3 3h8v18H3z M14 12h8',
  inbox: 'M6 4h12l3 9v7H3v-7z M3 13h5l1.5 3h5l1.5-3h5',
  everything: 'M4 4h7v7H4z M13 4h7v7h-7z M4 13h7v7H4z M13 13h7v7h-7z',
  settings: 'M4 7h8 M17 7h3 M4 17h3 M12 17h8 M17 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M12 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0',
  menu: 'M4 6h16 M4 12h16 M4 18h16',
  workbench: 'M3 4h18v16H3z M9 4v16 M15 4v16',
  calendar: 'M3 5h18v15H3z M3 10h18 M8 3v4 M16 3v4 M8 14.5h.01 M12 14.5h.01 M16 14.5h.01',
  digest: 'M3 5h18v15H3z M3 10h18 M8 3v4 M16 3v4',
  notifications: 'M18 9a6 6 0 0 0-12 0c0 5-2 6-2 8h16c0-2-2-3-2-8 M10 20a2.5 2.5 0 0 0 4 0',
  info: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 11v5 M12 8v.3',
  warning: 'M12 4 2.8 20h18.4Z M12 10v4.5 M12 17v.3',
  history: 'M3 5v5h5 M3.5 10a8.5 8.5 0 1 1 1 6 M12 7v5l3 2',
  clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 7v5l3 2',
  progress: 'M21 12a9 9 0 1 1-9-9',
  todo: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0',
  person: 'M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M4 21a8 7 0 0 1 16 0',
  marginNote: 'M3 6h9 M3 12h9 M3 18h9 M16 5h5v14h-5z',
  bubble: 'M4 4h16v12H9l-5 4z',
  code: 'M8 6l-6 6 6 6 M16 6l6 6-6 6 M14 3l-4 18',
  edit: 'M4 16L17 3l4 4L8 20l-5 1z M14 6l4 4',
  trash: 'M3 6h18 M9 6V3h6v3 M5 6l1 15h12l1-15 M10 10v7 M14 10v7',
  copy: 'M9 9h12v12H9z M15 6V3H3v12h3',
  back: 'M21 12H3l7-7 M3 12l7 7',
  previous: 'M15 5l-7 7 7 7',
  next: 'M9 5l7 7-7 7',
  sun: 'M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M12 2v2 M12 20v2 M2 12h2 M20 12h2 M5 5l1.5 1.5 M17.5 17.5L19 19 M5 19l1.5-1.5 M17.5 6.5L19 5',
  moon: 'M21 14A9 9 0 0 1 10 3a9 9 0 1 0 11 11Z',
  monitor: 'M4 4h16q2 0 2 2v9q0 2-2 2H4q-2 0-2-2V6q0-2 2-2Z M12 17v4 M8 21h8',
  chevronDown: 'M6 9l6 6 6-6',
  chevronUp: 'M6 15l6-6 6 6',
  more: 'M4 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0 M11 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0 M18 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0',
  download: 'M12 3v12 M7 10l5 5 5-5 M4 16v5h16v-5',
  checkCircle: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M8 12l3 3 5-6',
  external: 'M14 3h7v7 M21 3L10 14 M10 5H4v15h15v-6',
  reply: 'M9 5l-6 6 6 6 M3 11h10q8 0 8 8',
  send: 'M4 12L20 4l-5 16-3-7z M12 13l8-9',
  check: 'M4 12l5 5L20 6',
  eye: 'M2 12Q12-3 22 12Q12 27 2 12z M15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
  eyeOff: 'M2 12Q12-3 22 12Q12 27 2 12z M15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M4 20L20 4',
  failed: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M9 9l6 6 M15 9l-6 6',
  folder: 'M3 5h7l2 3h9v11H3z',
  stop: 'M5 5h14v14H5z',
  save: 'M4 3h12l5 5v13H4z M8 3v6h8V3 M8 21v-8h9v8',
  tag: 'M3 4h9l9 9-8 8-10-10z M7.5 8.5v.1',
  assign: 'M12 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M2 20a6 6 0 0 1 12 0 M15 10h7 M18.5 6.5v7',
  refresh: 'M20 10a8 8 0 1 0-1 6 M20 4v6h-6',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0ZM16 16l5 5',
  filter: 'M3 6h18 M6 12h12 M9 18h6',
  plus: 'M4 12h16 M12 4v16',
  expand: 'M14 4h6v6 M20 4l-7 7 M10 20H4v-6 M4 20l7-7',
  close: 'M5 5l14 14 M5 19L19 5',
  heading: 'M6 4v16 M18 4v16 M6 12h12',
  bold: 'M7 4h6a4 4 0 0 1 0 8H7z M7 12h7a4 4 0 0 1 0 8H7z',
  italic: 'M10 4h8 M6 20h8 M14 4l-4 16',
  canvas: 'M3 4h8v6H3z M13 14h8v6h-8z M7 10v7h6',
  tidy: 'M3 9h6v6H3z M15 3h6v6h-6z M15 15h6v6h-6z M9 12h3 M15 6h-3v12h3',
  minus: 'M4 12h16',
  bulletList: 'M9 6h12 M9 12h12 M9 18h12 M4 6h.1 M4 12h.1 M4 18h.1',
  numberList: 'M10 6h11 M10 12h11 M10 18h11 M3 5l2-1v6 M3 15q3-2 3 0 0 1-3 4h3',
  checklist: 'M12 6h9 M12 12h9 M12 18h9 M3 6l2 2 3-4 M3 16l2 2 3-4',
  link: 'M10 14a4 4 0 0 0 6 0l4-4a4 4 0 0 0-6-6l-1 1 M14 10a4 4 0 0 0-6 0l-4 4a4 4 0 0 0 6 6l1-1',
  moveUp: 'M12 20V4 M5 11l7-7 7 7',
  moveDown: 'M12 4v16 M5 13l7 7 7-7',
  arrow: 'M4 12h16 M14 6l6 6-6 6',
  merge: 'M9 5.5a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M9 18.5a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M20 14a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M6.5 8v8 M6.5 8q0 6 8.5 6',
  shield: 'M12 3l8 3v6c0 4.5-3.2 7.8-8 9.5C7.2 19.8 4 16.5 4 12V6z M8.5 12l2.5 2.5 4.5-5',
  shieldOff: 'M12 3l8 3v6c0 4.5-3.2 7.8-8 9.5C7.2 19.8 4 16.5 4 12V6z M3 21L21 3',
  goal: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0',
  picture: 'M3 4h18v16H3z M3 16l5-5 4 4 4-5 5 6 M13 8a1 1 0 1 1-2 0 1 1 0 1 1 2 0',
  page: 'M14 3H5v18h14V8z M14 3v5h5 M8.5 12.5h7 M8.5 16.5h7',
  decision: 'M14 3H5v18h14V8z M14 3v5h5 M8.5 14.5l2.5 2.5 4.5-5',
  research: 'M11 21H5V3h9l5 5v2 M14 3v5h5 M18.5 16a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M17.7 18.2l3 3',
  pageNew: 'M14 3H5v18h14V8z M14 3v5h5 M12 11.5v6 M9 14.5h6',
  book: 'M4 4h6a2 2 0 0 1 2 2v14a2 2 0 0 0-2-2H4z M20 4h-6a2 2 0 0 0-2 2v14a2 2 0 0 1 2-2h6z',
  pageChanged: 'M12 21H5V3h9l5 5v3 M14 3v5h5 M14 21l.8-3 5-5 2.2 2.2-5 5z',
  pageRemoved: 'M14 3H5v18h14V8z M14 3v5h5 M9 14.5h6',
  bookmark: 'M6 3h12v18l-6-5-6 5z',
  pause: 'M8 5v14 M16 5v14',
  lock: 'M5 11h14v10H5z M8 11V7.5a4 4 0 0 1 8 0V11',
  people: 'M12.5 8a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0 M2.5 20a6.5 6.5 0 0 1 13 0 M15.5 4.8a3.5 3.5 0 0 1 0 6.4 M18 14.2a6.5 6.5 0 0 1 3.5 5.8',
  pin: 'M8.5 3h7l-1 7 3.5 4H6l3.5-4z M12 14v7',
  key: 'M12 15.5a5 5 0 1 1-10 0 5 5 0 1 1 10 0 M10.5 12L20 2.5 M16 6.5l3.5 3.5',
  pullRequest: 'M9 6a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M21 18a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M6 9v12 M13 6h3q2 0 2 2v7',
};

export function Icon({ name }: { name: keyof typeof icons }) {
  return <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><path d={icons[name]} /></svg>;
}

export type IconName = keyof typeof icons;
type Action = { icon: IconName; label: string };

export function Tooltip({ label }: { label: string }) {
  const ref = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    const tip = ref.current!;
    const control = tip.parentElement!;
    let timer: number;
    let moved = false;
    function hide() {
      clearTimeout(timer);
      if (tip.matches(':popover-open')) tip.hidePopover();
      window.removeEventListener('keydown', dismiss, true);
      window.removeEventListener('scroll', hide, true);
      window.removeEventListener('resize', hide);
    }
    function dismiss(event: KeyboardEvent) {
      if (event.key === 'Escape') hide();
    }
    function show() {
      if (!tip.isConnected || control.matches('[aria-expanded="true"]')) return;
      tip.showPopover();
      const box = control.getBoundingClientRect();
      const center = box.left + (box.width - tip.offsetWidth) / 2;
      tip.style.left = Math.max(6, Math.min(center, document.documentElement.clientWidth - tip.offsetWidth - 6)) + 'px';
      tip.style.top = (box.bottom + tip.offsetHeight + 8 > innerHeight ? box.top - tip.offsetHeight - 6 : box.bottom + 6) + 'px';
      window.addEventListener('keydown', dismiss, true);
      window.addEventListener('scroll', hide, true);
      window.addEventListener('resize', hide);
    }
    // Waits for a real move: a control that slides under a still mouse is not being pointed at.
    function hover(event: PointerEvent) {
      if (moved) return;
      moved = true;
      if (event.pointerType === 'mouse' && matchMedia('(hover: hover) and (pointer: fine)').matches) timer = window.setTimeout(show, 400);
    }
    function leave() {
      moved = false;
      hide();
    }
    function focus() {
      clearTimeout(timer);
      if (control.matches(':focus-visible')) show();
    }
    control.addEventListener('pointermove', hover);
    control.addEventListener('focus', focus);
    control.addEventListener('pointerleave', leave);
    control.addEventListener('blur', hide);
    control.addEventListener('click', hide);
    return () => {
      hide();
      control.removeEventListener('pointermove', hover);
      control.removeEventListener('focus', focus);
      control.removeEventListener('pointerleave', leave);
      control.removeEventListener('blur', hide);
      control.removeEventListener('click', hide);
    };
  }, []);
  return <span ref={ref} popover="manual" className="icon-hint" role="tooltip">{label}<Kbd action={label} /></span>;
}

function ActionIcon({ icon, label }: Action) {
  return <><Icon name={icon} /><Tooltip label={label} /></>;
}

export function IconButton({ icon, label, children, ...props }: Action & ComponentProps<'button'>) {
  return <button {...props} type="button" title={props.title === label ? undefined : props.title} aria-label={label} className={`icon-action ${props.className ?? ''}`.trim()}><ActionIcon icon={icon} label={label} />{children}</button>;
}

export function IconLink({ icon, label, ...props }: Action & ComponentProps<'a'>) {
  return <a {...props} title={props.title === label ? undefined : props.title} aria-label={label} className={`icon-action ${props.className ?? ''}`.trim()}><ActionIcon icon={icon} label={label} /></a>;
}
