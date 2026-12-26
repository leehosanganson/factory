import { useRef, type KeyboardEvent } from 'react';
import { Icon, Tooltip } from './icons';
import { ProjectMark } from './project-look';

// The pictures a project can have, by the keys the server takes. They are drawn like the icons, on 24 units.
const pictures: Record<string, string> = {
  house: 'M3 11.3l7.7-6.7a2 2 0 0 1 2.6 0l7.7 6.7 M5.5 9.3v8.2A2.5 2.5 0 0 0 8 20h8a2.5 2.5 0 0 0 2.5-2.5V9.3 M10 20v-4a2 2 0 0 1 4 0v4',
  shop: 'M6 4h12a1.5 1.5 0 0 1 1.3.8l2.2 4.7h-19l2.2-4.7A1.5 1.5 0 0 1 6 4z M2.5 9.5a3.2 3 0 0 0 6.3 0 3.2 3 0 0 0 6.4 0 3.2 3 0 0 0 6.3 0 M4.5 13v5A2.5 2.5 0 0 0 7 20.5h10a2.5 2.5 0 0 0 2.5-2.5v-5 M9.5 20.5v-3a2.5 2.5 0 0 1 5 0v3',
  bread: 'M5.5 17.5v-4.3C1.5 12.5 2.2 5 7.5 5h9c5.3 0 6 7.5 2 8.2v4.3a2 2 0 0 1-2 2h-9a2 2 0 0 1-2-2z M8.5 9l1.2 3 M13 9l1.2 3',
  pot: 'M5 10.5h14v7a3 3 0 0 1-3 3H8a3 3 0 0 1-3-3z M5 13H2.5 M19 13h2.5 M9.5 7.5q-1.7-2 0-4 M14.5 7.5q-1.7-2 0-4',
  plant: 'M7.4 15h9.2a1 1 0 0 1 1 1.3l-1 3.2a2 2 0 0 1-1.9 1.5H9.3a2 2 0 0 1-1.9-1.5l-1-3.2a1 1 0 0 1 1-1.3z M12 15V9.5 M12 10.5Q5.5 10.5 5 4q7-.2 7 6.5z M12 12.5q0-5.5 7-5.5-.3 5.5-7 5.5z',
  paw: 'M12 12c-2.7 0-5.3 3.2-5.3 5.6 0 3.7 3.3 2 5.3 2s5.3 1.7 5.3-2C17.3 15.2 14.7 12 12 12z M6.2 10.5a1.6 2 0 1 1-3.2 0 1.6 2 0 1 1 3.2 0 M10.7 6a1.6 2.2 0 1 1-3.2 0 1.6 2.2 0 1 1 3.2 0 M16.5 6a1.6 2.2 0 1 1-3.2 0 1.6 2.2 0 1 1 3.2 0 M21 10.5a1.6 2 0 1 1-3.2 0 1.6 2 0 1 1 3.2 0',
  book: 'M5 19V5a2.5 2.5 0 0 1 2.5-2.5h10A1.5 1.5 0 0 1 19 4v16a1.5 1.5 0 0 1-1.5 1.5h-10a2.5 2.5 0 0 1 0-5H19 M9 7h6',
  camera: 'M5.5 7.5h1.2a1.5 1.5 0 0 0 1.2-.7l.9-1.5a1.6 1.6 0 0 1 1.4-.8h3.6a1.6 1.6 0 0 1 1.4.8l.9 1.5a1.5 1.5 0 0 0 1.2.7h1.2A2.5 2.5 0 0 1 21 10v7a2.5 2.5 0 0 1-2.5 2.5h-13A2.5 2.5 0 0 1 3 17v-7a2.5 2.5 0 0 1 2.5-2.5z M16 13a4 4 0 1 1-8 0 4 4 0 1 1 8 0',
  music: 'M9 17.5V5.5l11-2v12 M9 17.5a3 2.5 0 1 1-6 0 3 2.5 0 1 1 6 0 M20 15.5a3 2.5 0 1 1-6 0 3 2.5 0 1 1 6 0',
  brush: 'M20.5 3.5Q13 6 9.5 12.5l2.5 2.5q6.5-3.5 8.5-11.5z M9.5 12.5c-4.5-.5-2 4.5-6.5 6.5 4 2.5 9.5 1.5 9-4',
  tool: 'M20.2 7L16.5 10.7 13.3 7.5 17 3.8a5.5 5.5 0 0 0-7.3 7L3.5 17a2.4 2.4 0 0 0 3.5 3.5l6.2-6.2a5.5 5.5 0 0 0 7-7.3z',
  laptop: 'M7 5h10a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2z M2.5 19.5h19',
  case: 'M5.5 8h13a2.5 2.5 0 0 1 2.5 2.5v7a2.5 2.5 0 0 1-2.5 2.5h-13A2.5 2.5 0 0 1 3 17.5v-7A2.5 2.5 0 0 1 5.5 8z M8.5 8V6.5a2 2 0 0 1 2-2h3a2 2 0 0 1 2 2V8 M3 13.5h7 M14 13.5h7 M11 12h2a1 1 0 0 1 1 1v1a1 1 0 0 1-1 1h-2a1 1 0 0 1-1-1v-1a1 1 0 0 1 1-1z',
  chart: 'M3.5 3.5V17A3.5 3.5 0 0 0 7 20.5h13.5 M8 16.5v-4 M12.5 16.5v-9 M17 16.5v-6.5',
  rocket: 'M12 2.5c4 3 5.5 8 4.5 13.5h-9C6.5 10.5 8 5.5 12 2.5z M14 9.5a2 2 0 1 1-4 0 2 2 0 1 1 4 0 M7.3 12.5L4 16v4l4-2.5 M16.7 12.5L20 16v4l-4-2.5 M12 19v2.5',
  globe: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M3 12h18 M12 3Q4 12 12 21 M12 3q8 9 0 18',
  plane: 'M10.3 9V5a1.7 2.5 0 0 1 3.4 0v4l7.8 5v2.3l-7.8-2.3v4.2l2.5 1.8v1.5L12 20.5l-4.2 1V20l2.5-1.8V14l-7.8 2.3V14z',
};

// projectPictures is the choice: first none, which is the automatic stamp, then every picture.
const projectPictures = ['', ...Object.keys(pictures)];

export type Mark = { id?: string } & ({ notebook: boolean } | { picture: string; name: string });

// A saved picture takes precedence over the automatic stamp.
export function ProjectPictureMark({ mark, size }: { mark: Mark; size?: number }) {
  const name = 'name' in mark ? mark.name : mark.notebook ? 'Notebook' : 'Code';
  return <ProjectMark size={size} id={mark.id ?? name} name={name} path={'picture' in mark ? pictures[mark.picture] : undefined}/>;
}

// EmptyProject is a notebook in front of a code folder, for a project that holds neither yet.
export function EmptyProject() {
  return <svg className="project-drawing" aria-hidden="true" width="132" height="92" viewBox="0 0 132 92" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
    <path d="M52 27a5 5 0 0 1 5-5h16l7 8h38a5 5 0 0 1 5 5v39a5 5 0 0 1-5 5H57a5 5 0 0 1-5-5z M52 39h71 M93 50l-7 8 7 8 M108 50l7 8-7 8"/>
    <g transform="rotate(-7 38 46)"><path className="project-drawing-front" d="M18 13h38a5 5 0 0 1 5 5v56a5 5 0 0 1-5 5H18a4 4 0 0 1-4-4V17a4 4 0 0 1 4-4z"/>
      <path d="M24 13v66 M10 25h8 M10 40h8 M10 55h8 M10 70h8 M33 28h18 M33 38h18 M33 48h10"/></g>
  </svg>;
}

// The server chooses an ID on save. Until then only a chosen outline is known.
export function PictureGlyph({ picture }: { picture: string }) {
  return pictures[picture] ? <svg aria-hidden="true" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><path d={pictures[picture]}/></svg> : <Icon name="picture"/>;
}

// PictureChoice is every picture on one small sheet. Arrow keys move over the rows, Enter and Space choose.
export function PictureChoice({ value, id, onPick }: { value: string; id?: string; onPick: (picture: string) => void }) {
  const box = useRef<HTMLDivElement>(null);
  function move(event: KeyboardEvent) {
    const items = Array.from(box.current!.querySelectorAll<HTMLElement>('button'));
    const row = getComputedStyle(box.current!).gridTemplateColumns.split(' ').length;
    const step = { ArrowRight: 1, ArrowLeft: -1, ArrowDown: row, ArrowUp: -row }[event.key];
    const at = items.indexOf(document.activeElement as HTMLElement);
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1 : step === undefined ? -1 : at + step;
    if (step === undefined && next < 0) return;
    event.preventDefault();
    items[next]?.focus();
  }
  return <div ref={box} className="picture-choice" role="radiogroup" aria-label="Picture" onKeyDown={move}>
    {projectPictures.map(picture => {
      const label = picture ? picture[0].toUpperCase() + picture.slice(1) : 'Automatic';
      return <button key={picture} type="button" role="radio" aria-checked={picture === value} aria-label={label} tabIndex={picture === value ? 0 : -1}
        onClick={() => onPick(picture)}>{id ? <ProjectPictureMark mark={{ id, picture, name: label }}/> : <PictureGlyph picture={picture}/>} <Tooltip label={label}/></button>;
    })}
  </div>;
}
