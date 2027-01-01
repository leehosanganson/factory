import { useEffect, useRef, type ComponentProps } from 'react';
import { Kbd } from './shortcuts';

export const icons = {
  panelLeft: 'M6 4h12a3 3 0 0 1 3 3v10a3 3 0 0 1-3 3H6a3 3 0 0 1-3-3V7a3 3 0 0 1 3-3ZM9 4v16',
  panelRight: 'M6 4h12a3 3 0 0 1 3 3v10a3 3 0 0 1-3 3H6a3 3 0 0 1-3-3V7a3 3 0 0 1 3-3ZM15 4v16',
  cards: 'M8 7h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2ZM3 15V6a3 3 0 0 1 3-3h9M6 14h14',
  addRow: 'M5.75 3h12.5a2.75 2.75 0 0 1 2.75 2.75v2.5a2.75 2.75 0 0 1 -2.75 2.75h-12.5a2.75 2.75 0 0 1 -2.75-2.75v-2.5a2.75 2.75 0 0 1 2.75-2.75z M12 15v6 M9 18h6',
  removeRow: 'M5.75 3h12.5a2.75 2.75 0 0 1 2.75 2.75v2.5a2.75 2.75 0 0 1 -2.75 2.75h-12.5a2.75 2.75 0 0 1 -2.75-2.75v-2.5a2.75 2.75 0 0 1 2.75-2.75z M9 18h6',
  addColumn: 'M5.75 3h2.5a2.75 2.75 0 0 1 2.75 2.75v12.5a2.75 2.75 0 0 1 -2.75 2.75h-2.5a2.75 2.75 0 0 1 -2.75-2.75v-12.5a2.75 2.75 0 0 1 2.75-2.75z M15 12h6 M18 9v6',
  removeColumn: 'M5.75 3h2.5a2.75 2.75 0 0 1 2.75 2.75v12.5a2.75 2.75 0 0 1 -2.75 2.75h-2.5a2.75 2.75 0 0 1 -2.75-2.75v-12.5a2.75 2.75 0 0 1 2.75-2.75z M15 12h6',
  inbox: 'M7.6 4h8.8a2.5 2.5 0 0 1 2.3 1.6l2.1 6.2a3 3 0 0 1 .2 1V16.5a3.5 3.5 0 0 1-3.5 3.5h-11A3.5 3.5 0 0 1 3 16.5v-3.7a3 3 0 0 1 .2-1l2.1-6.2A2.5 2.5 0 0 1 7.6 4z M3.2 13h3.9a1.5 1.5 0 0 1 1.4.9l.3.7a1.5 1.5 0 0 0 1.4.9h3.6a1.5 1.5 0 0 0 1.4-.9l.3-.7a1.5 1.5 0 0 1 1.4-.9h3.9',
  everything: 'M5.9 3.5h2.45a2.4 2.4 0 0 1 2.4 2.4v2.45a2.4 2.4 0 0 1 -2.4 2.4h-2.45a2.4 2.4 0 0 1 -2.4-2.4v-2.45a2.4 2.4 0 0 1 2.4-2.4z M15.65 3.5h2.45a2.4 2.4 0 0 1 2.4 2.4v2.45a2.4 2.4 0 0 1 -2.4 2.4h-2.45a2.4 2.4 0 0 1 -2.4-2.4v-2.45a2.4 2.4 0 0 1 2.4-2.4z M5.9 13.25h2.45a2.4 2.4 0 0 1 2.4 2.4v2.45a2.4 2.4 0 0 1 -2.4 2.4h-2.45a2.4 2.4 0 0 1 -2.4-2.4v-2.45a2.4 2.4 0 0 1 2.4-2.4z M15.65 13.25h2.45a2.4 2.4 0 0 1 2.4 2.4v2.45a2.4 2.4 0 0 1 -2.4 2.4h-2.45a2.4 2.4 0 0 1 -2.4-2.4v-2.45a2.4 2.4 0 0 1 2.4-2.4z',
  settings: 'M4 7h8 M17 7h3 M4 17h3 M12 17h8 M17 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M12 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0',
  menu: 'M4 6h16 M4 12h16 M4 18h16',
  workbench: 'M7 4h10a4 4 0 0 1 4 4v8a4 4 0 0 1 -4 4h-10a4 4 0 0 1 -4-4v-8a4 4 0 0 1 4-4z M9 4v16 M15 4v16',
  calendar: 'M7 4.5h10a4 4 0 0 1 4 4v8a4 4 0 0 1 -4 4h-10a4 4 0 0 1 -4-4v-8a4 4 0 0 1 4-4z M3 9.8h18 M8 2.8v3.4 M16 2.8v3.4 M8 14.8h.01 M12 14.8h.01 M16 14.8h.01',
  digest: 'M7 4.5h10a4 4 0 0 1 4 4v8a4 4 0 0 1 -4 4h-10a4 4 0 0 1 -4-4v-8a4 4 0 0 1 4-4z M3 9.8h18 M8 2.8v3.4 M16 2.8v3.4',
  notifications: 'M12 3a6 6 0 0 0-6 6c0 3.1-.8 4.8-1.7 6-.9 1.2-.1 2.5 1.2 2.5h13c1.3 0 2.1-1.3 1.2-2.5-.9-1.2-1.7-2.9-1.7-6a6 6 0 0 0-6-6z M9.8 20.5a2.7 2.7 0 0 0 4.4 0',
  info: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 11.2v4.8 M12 8v.01',
  warning: 'M10 4.6 3 17a2.2 2.2 0 0 0 1.9 3.3h14.2A2.2 2.2 0 0 0 21 17L14 4.6a2.3 2.3 0 0 0-4 0z M12 9.5v4.3 M12 17v.01',
  history: 'M3.5 5v4.5H8 M3.9 9.5A8.5 8.5 0 1 1 3.6 13.5 M12 7.5V12l3 2',
  clock: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M12 7v5l3.2 2',
  progress: 'M21 12a9 9 0 1 1-9-9',
  todo: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0',
  agent: 'M8 7.5h8a4 4 0 0 1 4 4v4a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4v-4a4 4 0 0 1 4-4z M12 7.5V4 M9.25 12.75v1.5 M14.75 12.75v1.5',
  person: 'M15.75 7.25a3.75 3.75 0 1 1-7.5 0 3.75 3.75 0 1 1 7.5 0 M4.5 19c0-2.8 3.4-4.7 7.5-4.7s7.5 1.9 7.5 4.7c0 1-.7 1.5-1.6 1.5H6.1c-.9 0-1.6-.5-1.6-1.5z',
  marginNote: 'M3 6h9 M3 12h9 M3 18h9 M17.75 5h1.5a1.75 1.75 0 0 1 1.75 1.75v10.5a1.75 1.75 0 0 1 -1.75 1.75h-1.5a1.75 1.75 0 0 1 -1.75-1.75v-10.5a1.75 1.75 0 0 1 1.75-1.75z',
  bubble: 'M7.5 4h9A4.5 4.5 0 0 1 21 8.5v4a4.5 4.5 0 0 1-4.5 4.5h-5l-4.4 3.5a.7.7 0 0 1-1.1-.5v-3.3a4.5 4.5 0 0 1-3-4.2v-4A4.5 4.5 0 0 1 7.5 4z',
  code: 'M7.5 7l-4.3 4.3a1 1 0 0 0 0 1.4L7.5 17 M16.5 7l4.3 4.3a1 1 0 0 1 0 1.4L16.5 17 M13.7 5l-3.4 14',
  edit: 'M4.8 15.4 15.8 4.4a2.2 2.2 0 0 1 3.1 0l.7.7a2.2 2.2 0 0 1 0 3.1l-11 11a2 2 0 0 1-.9.5l-3.1.9a.9.9 0 0 1-1.1-1.1l.8-3.2a2 2 0 0 1 .5-.9z M13.7 6.5l3.8 3.8',
  trash: 'M4 6.5h16 M9 6.5V5a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v1.5 M5.8 6.5l.8 11.7a3 3 0 0 0 3 2.8h4.8a3 3 0 0 0 3-2.8l.8-11.7 M10 11v5.5 M14 11v5.5',
  copy: 'M12 8.5h5.5a3.5 3.5 0 0 1 3.5 3.5v5.5a3.5 3.5 0 0 1 -3.5 3.5h-5.5a3.5 3.5 0 0 1 -3.5-3.5v-5.5a3.5 3.5 0 0 1 3.5-3.5z M5.5 15.5A2.5 2.5 0 0 1 3 13V6.5A3.5 3.5 0 0 1 6.5 3H13a2.5 2.5 0 0 1 2.5 2.5',
  back: 'M20.5 12h-17 M10 5.5l-5.8 5.8a1 1 0 0 0 0 1.4l5.8 5.8',
  previous: 'M15 5.5l-5.8 5.8a1 1 0 0 0 0 1.4l5.8 5.8',
  next: 'M9 5.5l5.8 5.8a1 1 0 0 1 0 1.4L9 18.5',
  sun: 'M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M12 2v2 M12 20v2 M2 12h2 M20 12h2 M5 5l1.5 1.5 M17.5 17.5L19 19 M5 19l1.5-1.5 M17.5 6.5L19 5',
  moon: 'M20 14.6A8.6 8.6 0 0 1 9.4 4a.8.8 0 0 0-1.1-.9 9.4 9.4 0 1 0 12.6 12.6.8.8 0 0 0-.9-1.1z',
  monitor: 'M6 4h12a3.5 3.5 0 0 1 3.5 3.5v6a3.5 3.5 0 0 1 -3.5 3.5h-12a3.5 3.5 0 0 1 -3.5-3.5v-6a3.5 3.5 0 0 1 3.5-3.5z M12 17v3.5 M8.5 20.5h7',
  chevronDown: 'M6 9.5l5.3 5.3a1 1 0 0 0 1.4 0L18 9.5',
  chevronUp: 'M6 14.5l5.3-5.3a1 1 0 0 1 1.4 0l5.3 5.3',
  more: 'M4 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0 M11 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0 M18 12a1 1 0 1 0 2 0 1 1 0 1 0-2 0',
  download: 'M12 3.5v11 M7.5 10.5l3.8 3.8a1 1 0 0 0 1.4 0l3.8-3.8 M4 16.5v.5a3.5 3.5 0 0 0 3.5 3.5h9A3.5 3.5 0 0 0 20 17v-.5',
  checkCircle: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M8 12.3l2.7 2.7 5.3-5.8',
  external: 'M14.5 3.5H19A1.5 1.5 0 0 1 20.5 5v4.5 M20 4l-9 9 M10 5H7.5A3.5 3.5 0 0 0 4 8.5v8A3.5 3.5 0 0 0 7.5 20h8a3.5 3.5 0 0 0 3.5-3.5V14',
  reply: 'M8.5 5.5l-4.8 4.8a1 1 0 0 0 0 1.4l4.8 4.8 M3.5 11H13a7.5 7.5 0 0 1 7.5 7.5',
  send: 'M19.2 3.6 4.4 9.1c-1.2.4-1.2 2-.1 2.5l5.2 2.2a1.5 1.5 0 0 1 .7.7l2.2 5.2c.5 1.1 2.1 1.1 2.5-.1l5.5-14.8a.95.95 0 0 0-1.2-1.2z M10 14l3.7-3.7',
  check: 'M4.5 12.5l4.2 4.2a1 1 0 0 0 1.4 0L19.5 7',
  eye: 'M2.6 10.9C4.6 7.7 8 5.5 12 5.5s7.4 2.2 9.4 5.4a2 2 0 0 1 0 2.2c-2 3.2-5.4 5.4-9.4 5.4s-7.4-2.2-9.4-5.4a2 2 0 0 1 0-2.2z M15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
  eyeOff: 'M2.6 10.9C4.6 7.7 8 5.5 12 5.5s7.4 2.2 9.4 5.4a2 2 0 0 1 0 2.2c-2 3.2-5.4 5.4-9.4 5.4s-7.4-2.2-9.4-5.4a2 2 0 0 1 0-2.2z M15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M4.5 19.5l15-15',
  failed: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M9 9l6 6 M15 9l-6 6',
  folder: 'M3 7.5A3.5 3.5 0 0 1 6.5 4h2.1a3 3 0 0 1 2.1.9l.8.8a3 3 0 0 0 2.1.8h3.9A3.5 3.5 0 0 1 21 10v6.5a3.5 3.5 0 0 1-3.5 3.5h-11A3.5 3.5 0 0 1 3 16.5z',
  stop: 'M9 5h6a4 4 0 0 1 4 4v6a4 4 0 0 1 -4 4h-6a4 4 0 0 1 -4-4v-6a4 4 0 0 1 4-4z',
  save: 'M7 3.5h8a3 3 0 0 1 2.1.9l2.5 2.5a3 3 0 0 1 .9 2.1v8a3.5 3.5 0 0 1-3.5 3.5H7A3.5 3.5 0 0 1 3.5 17V7A3.5 3.5 0 0 1 7 3.5z M8 3.5V7a1.5 1.5 0 0 0 1.5 1.5h4A1.5 1.5 0 0 0 15 7V3.5 M8 20.5V15a1.5 1.5 0 0 1 1.5-1.5h5A1.5 1.5 0 0 1 16 15v5.5',
  tag: 'M6.5 3.5h4.3a3.5 3.5 0 0 1 2.5 1l6.7 6.7a3 3 0 0 1 0 4.3L15.5 20a3 3 0 0 1-4.3 0l-6.7-6.7a3.5 3.5 0 0 1-1-2.5V6.5a3 3 0 0 1 3-3z M8.2 8.2v.01',
  assign: 'M12.25 7.75a3.25 3.25 0 1 1-6.5 0 3.25 3.25 0 1 1 6.5 0 M2.5 18.6c0-2.5 2.9-4.2 6.5-4.2s6.5 1.7 6.5 4.2c0 .9-.6 1.4-1.4 1.4H3.9c-.8 0-1.4-.5-1.4-1.4z M19 6.5v6 M16 9.5h6',
  refresh: 'M20 10a8.2 8.2 0 1 0 .1 3.5 M20.2 4.5V9a1 1 0 0 1-1 1h-4.5',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0z M16 16l4.7 4.7',
  filter: 'M3 6h18 M6 12h12 M9 18h6',
  plus: 'M4.5 12h15 M12 4.5v15',
  expand: 'M14.5 4H18a2 2 0 0 1 2 2v3.5 M19.5 4.5l-6 6 M9.5 20H6a2 2 0 0 1-2-2v-3.5 M4.5 19.5l6-6',
  close: 'M6 6l12 12 M6 18L18 6',
  heading: 'M6 4v16 M18 4v16 M6 12h12',
  bold: 'M7 4h6a4 4 0 0 1 0 8H7z M7 12h7a4 4 0 0 1 0 8H7z',
  italic: 'M10 4h8 M6 20h8 M14 4l-4 16',
  canvas: 'M5.2 4h4.1a2.2 2.2 0 0 1 2.2 2.2v1.6a2.2 2.2 0 0 1 -2.2 2.2h-4.1a2.2 2.2 0 0 1 -2.2-2.2v-1.6a2.2 2.2 0 0 1 2.2-2.2z M14.7 14h4.1a2.2 2.2 0 0 1 2.2 2.2v1.6a2.2 2.2 0 0 1 -2.2 2.2h-4.1a2.2 2.2 0 0 1 -2.2-2.2v-1.6a2.2 2.2 0 0 1 2.2-2.2z M7 10v4a3 3 0 0 0 3 3h2.5',
  tidy: 'M5 9h2a2 2 0 0 1 2 2v2a2 2 0 0 1 -2 2h-2a2 2 0 0 1 -2-2v-2a2 2 0 0 1 2-2z M17 3h2a2 2 0 0 1 2 2v2a2 2 0 0 1 -2 2h-2a2 2 0 0 1 -2-2v-2a2 2 0 0 1 2-2z M17 15h2a2 2 0 0 1 2 2v2a2 2 0 0 1 -2 2h-2a2 2 0 0 1 -2-2v-2a2 2 0 0 1 2-2z M9 12h3 M15 6h-1a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h1',
  minus: 'M4 12h16',
  bulletList: 'M9 6h12 M9 12h12 M9 18h12 M4 6h.1 M4 12h.1 M4 18h.1',
  numberList: 'M10 6h11 M10 12h11 M10 18h11 M3 5l2-1v6 M3 15q3-2 3 0 0 1-3 4h3',
  checklist: 'M12 6h9 M12 12h9 M12 18h9 M3 6l2 2 3-4 M3 16l2 2 3-4',
  link: 'M10 14a4 4 0 0 0 6 0l4-4a4 4 0 0 0-6-6l-1 1 M14 10a4 4 0 0 0-6 0l-4 4a4 4 0 0 0 6 6l1-1',
  moveUp: 'M12 20V4.5 M5.5 10.5l5.8-5.8a1 1 0 0 1 1.4 0l5.8 5.8',
  moveDown: 'M12 4v15.5 M5.5 13.5l5.8 5.8a1 1 0 0 0 1.4 0l5.8-5.8',
  arrow: 'M4 12h15.5 M13.5 5.5l5.8 5.8a1 1 0 0 1 0 1.4l-5.8 5.8',
  merge: 'M9 5.5a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M9 18.5a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M20 14a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M6.5 8v8 M6.5 8c0 4 3.5 6 8.5 6',
  shield: 'M11 3.3a3 3 0 0 1 2 0l5 1.8a3 3 0 0 1 2 2.8V12c0 4.5-3 7.4-6.9 9.1a2.7 2.7 0 0 1-2.2 0C7 19.4 4 16.5 4 12V7.9a3 3 0 0 1 2-2.8z M8.5 12l2.5 2.5 4.5-5',
  shieldOff: 'M11 3.3a3 3 0 0 1 2 0l5 1.8a3 3 0 0 1 2 2.8V12c0 4.5-3 7.4-6.9 9.1a2.7 2.7 0 0 1-2.2 0C7 19.4 4 16.5 4 12V7.9a3 3 0 0 1 2-2.8z M4 20.5l16-17',
  goal: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0',
  picture: 'M7 4h10a4 4 0 0 1 4 4v8a4 4 0 0 1 -4 4h-10a4 4 0 0 1 -4-4v-8a4 4 0 0 1 4-4z M3.3 15.7l3-3a2 2 0 0 1 2.9 0l7.2 7.2 M13.5 17l1.6-1.6a2 2 0 0 1 2.8 0l2.7 2.7 M16.3 8.8a1.3 1.3 0 1 1-2.6 0 1.3 1.3 0 1 1 2.6 0',
  page: 'M13.2 3H8.5A3.5 3.5 0 0 0 5 6.5v11A3.5 3.5 0 0 0 8.5 21h7a3.5 3.5 0 0 0 3.5-3.5V8.8a2 2 0 0 0-.6-1.4l-3.8-3.8a2 2 0 0 0-1.4-.6z M13.5 3.2V7A1.5 1.5 0 0 0 15 8.5h3.8 M8.8 12.8h6.4 M8.8 16.5h6.4',
  decision: 'M13.2 3H8.5A3.5 3.5 0 0 0 5 6.5v11A3.5 3.5 0 0 0 8.5 21h7a3.5 3.5 0 0 0 3.5-3.5V8.8a2 2 0 0 0-.6-1.4l-3.8-3.8a2 2 0 0 0-1.4-.6z M13.5 3.2V7A1.5 1.5 0 0 0 15 8.5h3.8 M8.8 14.5l2.2 2.2 4.2-4.7',
  research: 'M10.5 21h-2A3.5 3.5 0 0 1 5 17.5v-11A3.5 3.5 0 0 1 8.5 3h4.7a2 2 0 0 1 1.4.6l3.8 3.8a2 2 0 0 1 .6 1.4V10 M13.5 3.2V7A1.5 1.5 0 0 0 15 8.5h3.8 M18.5 16a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M17.8 18.3l2.7 2.7',
  pageNew: 'M13.2 3H8.5A3.5 3.5 0 0 0 5 6.5v11A3.5 3.5 0 0 0 8.5 21h7a3.5 3.5 0 0 0 3.5-3.5V8.8a2 2 0 0 0-.6-1.4l-3.8-3.8a2 2 0 0 0-1.4-.6z M13.5 3.2V7A1.5 1.5 0 0 0 15 8.5h3.8 M12 11.8v6 M9 14.8h6',
  book: 'M12 6.5A2.5 2.5 0 0 0 9.5 4H5.5a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h4a2.5 2.5 0 0 1 2.5 2.5 2.5 2.5 0 0 1 2.5-2.5h4a2 2 0 0 0 2-2V6a2 2 0 0 0-2-2h-4A2.5 2.5 0 0 0 12 6.5z M12 6.5v14',
  pageChanged: 'M10.5 21h-2A3.5 3.5 0 0 1 5 17.5v-11A3.5 3.5 0 0 1 8.5 3h4.7a2 2 0 0 1 1.4.6l3.8 3.8a2 2 0 0 1 .6 1.4V11 M13.5 3.2V7A1.5 1.5 0 0 0 15 8.5h3.8 M13.6 20.9l.6-2.4 4.9-4.9a1.3 1.3 0 0 1 1.9 1.9l-4.9 4.9z',
  pageRemoved: 'M13.2 3H8.5A3.5 3.5 0 0 0 5 6.5v11A3.5 3.5 0 0 0 8.5 21h7a3.5 3.5 0 0 0 3.5-3.5V8.8a2 2 0 0 0-.6-1.4l-3.8-3.8a2 2 0 0 0-1.4-.6z M13.5 3.2V7A1.5 1.5 0 0 0 15 8.5h3.8 M9 14.8h6',
  bookmark: 'M9 3h6a3 3 0 0 1 3 3v13.2a1 1 0 0 1-1.6.8L12 16.6 7.6 20a1 1 0 0 1-1.6-.8V6a3 3 0 0 1 3-3z',
  pause: 'M8 5v14 M16 5v14',
  lock: 'M8 10.5h8a3.5 3.5 0 0 1 3.5 3.5v3.5a3.5 3.5 0 0 1 -3.5 3.5h-8a3.5 3.5 0 0 1 -3.5-3.5v-3.5a3.5 3.5 0 0 1 3.5-3.5z M8 10.5v-3a4 4 0 0 1 8 0v3',
  people: 'M12.25 7.75a3.25 3.25 0 1 1-6.5 0 3.25 3.25 0 1 1 6.5 0 M2.5 18.6c0-2.5 2.9-4.2 6.5-4.2s6.5 1.7 6.5 4.2c0 .9-.6 1.4-1.4 1.4H3.9c-.8 0-1.4-.5-1.4-1.4z M15.6 4.8a3.25 3.25 0 0 1 0 5.9 M18 14.6c2.1.6 3.5 1.9 3.5 3.8 0 .8-.5 1.4-1.4 1.6',
  pin: 'M9 3h6a1 1 0 0 1 1 1.1l-.6 5a2 2 0 0 0 .5 1.6l1.7 1.9a1 1 0 0 1-.7 1.6H7.1a1 1 0 0 1-.7-1.6l1.7-1.9a2 2 0 0 0 .5-1.6L8 4.1A1 1 0 0 1 9 3z M12 14.2V21',
  key: 'M12 15.5a5 5 0 1 1-10 0 5 5 0 1 1 10 0 M10.5 12L20 2.5 M16 6.5l3.5 3.5',
  pullRequest: 'M9 6a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M21 18a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M6 9v12 M13 6h1.5A3.5 3.5 0 0 1 18 9.5V15',
};

export function Icon({ name, className }: { name: keyof typeof icons; className?: string }) {
  return <svg className={className} aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><path d={icons[name]} /></svg>;
}

export type IconName = keyof typeof icons;
type Action = { icon: IconName; label: string };

// A finger has no pointer to rest on a control, so a tap never opens a tooltip, not even when focus comes back to the control
// after a dialog closes. Only the keyboard shows one on focus.
let touching = false;
if (typeof window !== 'undefined') {
  window.addEventListener('pointerdown', (event) => { touching = event.pointerType !== 'mouse'; }, true);
  window.addEventListener('keydown', () => { touching = false; }, true);
}

// hideTips closes an open tip whose control has just moved.
export function hideTips() {
  for (const tip of document.querySelectorAll<HTMLElement>('.icon-hint:popover-open')) tip.hidePopover();
}

export function Tooltip({ label, detail }: { label: string; detail?: string }) {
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
      if (touching || !tip.isConnected || control.matches('[aria-expanded="true"]:not(.fold-button)')) return;
      tip.showPopover();
      const box = control.getBoundingClientRect();
      // Beside the strip of a folded sidebar, because above or below it would cover the next icon.
      const beside = control.closest('.sidebar[data-folded]') && !control.closest('.account-panel');
      const left = beside ? box.right + 8 : box.left + (box.width - tip.offsetWidth) / 2;
      const top = beside ? box.top + (box.height - tip.offsetHeight) / 2
        : box.bottom + tip.offsetHeight + 8 > innerHeight ? box.top - tip.offsetHeight - 6 : box.bottom + 6;
      tip.style.left = Math.max(6, Math.min(left, document.documentElement.clientWidth - tip.offsetWidth - 6)) + 'px';
      tip.style.top = Math.max(6, Math.min(top, innerHeight - tip.offsetHeight - 6)) + 'px';
      window.addEventListener('keydown', dismiss, true);
      window.addEventListener('scroll', hide, true);
      window.addEventListener('resize', hide);
    }
    // Waits for a real move: a control that slides under a still mouse is not being pointed at.
    function hover(event: PointerEvent) {
      if (event.pointerType !== 'mouse') return;
      touching = false;
      if (moved) return;
      moved = true;
      timer = window.setTimeout(show, 400);
    }
    function leave() {
      moved = false;
      hide();
    }
    function focus() {
      clearTimeout(timer);
      if (detail || control.matches(':focus-visible')) show();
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
  }, [detail]);
  return <span ref={ref} popover="manual" className="icon-hint" role="tooltip">{label}{detail ? <strong>{detail}</strong> : <Kbd action={label} />}</span>;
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
