import { useEffect, useRef, type ComponentProps } from 'react';
import { Kbd } from './shortcuts';

const pages = {
  workbench: 'M3 4h18v16H3z M9 4v16 M15 4v16',
  notebooks: 'M5 3h14v18H5z M9 3v18',
  goals: 'M21 12a9 9 0 1 1-9-9 M17 12a5 5 0 1 1-5-5 M12 12l9-9 M17 3v4h4',
  digest: 'M3 5h18v15H3z M3 10h18 M8 3v4 M16 3v4',
  operations: 'M3 5l2 2 3-4 M11 5h10 M3 12h3 M11 12h10 M3 19h3 M11 19h10',
  harness: 'M3 6h4m4 0h10 M3 18h10m4 0h4 M11 6a2 2 0 1 1-4 0 2 2 0 1 1 4 0 M17 18a2 2 0 1 1-4 0 2 2 0 1 1 4 0',
  notifications: 'M18 9a6 6 0 0 0-12 0c0 5-2 6-2 8h16c0-2-2-3-2-8 M10 20a2.5 2.5 0 0 0 4 0',
  inbox: 'M3 13l3-9h12l3 9v7H3z M3 13h6l1 3h4l1-3h6',
};

export type PageIcon = keyof typeof pages;

const icons = {
  ...pages,
  info: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 11v5 M12 8v.3',
  warning: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 8v5 M12 16v.3',
  clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 7v5l3 2',
  progress: 'M21 12a9 9 0 1 1-9-9',
  todo: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0',
  person: 'M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M4 21a8 7 0 0 1 16 0',
  bubble: 'M4 4h16v12H9l-5 4z',
  code: 'M8 6l-6 6 6 6 M16 6l6 6-6 6 M14 3l-4 18',
  service: 'M7 19a5 5 0 0 1-1-10 7 7 0 0 1 13 2 4 4 0 0 1-1 8z',
  server: 'M3 4h18v6H3z M3 14h18v6H3z M6 7h2 M6 17h2',
  edit: 'M4 16L17 3l4 4L8 20l-5 1z M14 6l4 4',
  trash: 'M3 6h18 M9 6V3h6v3 M5 6l1 15h12l1-15 M10 10v7 M14 10v7',
  copy: 'M9 9h12v12H9z M15 6V3H3v12h3',
  undo: 'M9 14L4 9l5-5 M4 9h11a5 5 0 0 1 0 10h-4',
  history: 'M3 10a9 9 0 1 1 2 8 M3 4v6h6 M12 7v5l4 2',
  back: 'M21 12H3l7-7 M3 12l7 7',
  previous: 'M15 5l-7 7 7 7',
  next: 'M9 5l7 7-7 7',
  sun: 'M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M12 2v2 M12 20v2 M2 12h2 M20 12h2 M5 5l1.5 1.5 M17.5 17.5L19 19 M5 19l1.5-1.5 M17.5 6.5L19 5',
  moon: 'M21 14A9 9 0 0 1 10 3a9 9 0 1 0 11 11Z',
  monitor: 'M4 4h16q2 0 2 2v9q0 2-2 2H4q-2 0-2-2V6q0-2 2-2Z M12 17v4 M8 21h8',
  keyboard: 'M4 5h16q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V7q0-2 2-2Z M6 9h.1 M10 9h.1 M14 9h.1 M18 9h.1 M6 12h.1 M10 12h.1 M14 12h.1 M18 12h.1 M8 15h8',
  signOut: 'M10 3H4v18h6 M9 12h12 M16 7l5 5-5 5',
  chevronDown: 'M6 9l6 6 6-6',
  more: 'M4 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0 M11 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0 M18 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0',
  download: 'M12 3v12 M7 10l5 5 5-5 M4 16v5h16v-5',
  repeat: 'M3 11V8a2 2 0 0 1 2-2h15l-3-3 M20 6l-3 3 M21 13v3a2 2 0 0 1-2 2H4l3 3 M4 18l3-3',
  checkCircle: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M8 12l3 3 5-6',
  print: 'M6 8V3h12v5 M6 17H3V8h18v9h-3 M6 14h12v7H6z M17 11h1',
  external: 'M14 3h7v7 M21 3L10 14 M10 5H4v15h15v-6',
  reply: 'M9 5l-6 6 6 6 M3 11h10q8 0 8 8',
  send: 'M4 12L20 4l-5 16-3-7z M12 13l8-9',
  check: 'M4 12l5 5L20 6',
  question: 'M4 4h16v13H9l-5 4z M8 9h8 M8 12h5',
  eye: 'M2 12Q12-3 22 12Q12 27 2 12z M15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
  failed: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M9 9l6 6 M15 9l-6 6',
  folder: 'M3 5h7l2 3h9v11H3z',
  stop: 'M5 5h14v14H5z',
  start: 'M7 4.5v15L19.5 12z',
  save: 'M4 3h12l5 5v13H4z M8 3v6h8V3 M8 21v-8h9v8',
  assign: 'M12 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M2 20a6 6 0 0 1 12 0 M15 10h7 M18.5 6.5v7',
  menu: 'M4 6h16 M4 12h16 M4 18h16',
  plus: 'M4 12h16 M12 4v16',
  refresh: 'M20 10a8 8 0 1 0-1 6 M20 4v6h-6',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0ZM16 16l5 5',
  filter: 'M3 6h18 M6 12h12 M9 18h6',
  expand: 'M14 4h6v6 M20 4l-7 7 M10 20H4v-6 M4 20l7-7',
  close: 'M5 5l14 14 M5 19L19 5',
  heading: 'M6 4v16 M18 4v16 M6 12h12',
  bold: 'M7 4h6a4 4 0 0 1 0 8H7z M7 12h7a4 4 0 0 1 0 8H7z',
  italic: 'M10 4h8 M6 20h8 M14 4l-4 16',
  bulletList: 'M9 6h12 M9 12h12 M9 18h12 M4 6h.1 M4 12h.1 M4 18h.1',
  numberList: 'M10 6h11 M10 12h11 M10 18h11 M3 5l2-1v6 M3 15q3-2 3 0 0 1-3 4h3',
  checklist: 'M12 6h9 M12 12h9 M12 18h9 M3 6l2 2 3-4 M3 16l2 2 3-4',
  link: 'M10 14a4 4 0 0 0 6 0l4-4a4 4 0 0 0-6-6l-1 1 M14 10a4 4 0 0 0-6 0l-4 4a4 4 0 0 0 6 6l1-1',
  moveUp: 'M12 20V4 M5 11l7-7 7 7',
  moveDown: 'M12 4v16 M5 13l7 7 7-7',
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
    function hide() {
      clearTimeout(timer);
      if (tip.matches(':popover-open')) tip.hidePopover();
      window.removeEventListener('keydown', dismiss, true);
      window.removeEventListener('scroll', hide, true);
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
    }
    function hover(event: PointerEvent) {
      if (event.pointerType === 'mouse' && matchMedia('(hover: hover) and (pointer: fine)').matches) timer = window.setTimeout(show, 400);
    }
    function focus() {
      clearTimeout(timer);
      if (control.matches(':focus-visible')) show();
    }
    control.addEventListener('pointerenter', hover);
    control.addEventListener('focus', focus);
    control.addEventListener('pointerleave', hide);
    control.addEventListener('blur', hide);
    control.addEventListener('click', hide);
    return () => {
      hide();
      control.removeEventListener('pointerenter', hover);
      control.removeEventListener('focus', focus);
      control.removeEventListener('pointerleave', hide);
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
