import { useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from 'react';
import { AssetTitle } from '../asset-links';
import { Icon, type IconName } from '../icons';
import type { EditorMenu } from './menu';

const insertIcons: Record<string, IconName> = {
  h1: 'heading', h2: 'heading', h3: 'heading', bullet: 'bulletList', numbered: 'numberList', checklist: 'checklist',
  quote: 'bubble', code: 'code', table: 'workbench', divider: 'minus', date: 'calendar', picture: 'picture', page: 'link',
};
const labels = { insert: 'Insert', page: 'Pages', asset: 'Assets' };
const gap = 4;
const tallest = 340;
// The list's own padding and border, and the chevron's strip under a list that scrolls, as in styles/notebook-editor.css.
const frame = 10;
const strip = 20;

// EditorMenuList draws the open menu at the cursor: under the line, or above it when there is more room there. It shows
// whole rows only, with a chevron when there are more. Focus stays in the text, which names the chosen row for a screen
// reader. The list can take focus because it scrolls, but Tab never reaches it: Tab picks, and leaving the text closes it.
export function EditorMenuList({ menu, container }: { menu: EditorMenu; container: RefObject<HTMLElement | null> }) {
  const shown = useSyncExternalStore(menu.subscribe, menu.current);
  const list = useRef<HTMLUListElement>(null);
  const [place, setPlace] = useState<{ top: number; left: number; height: number; more: boolean } | null>(null);
  const [atEnd, setAtEnd] = useState(false);
  useLayoutEffect(() => {
    if (!shown) {
      setPlace(null);
      return;
    }
    const view = menu.editor();
    if (!view) return;
    const spot = () => {
      const box = container.current?.getBoundingClientRect();
      const rows = list.current;
      const row = rows?.firstElementChild as HTMLElement | null | undefined;
      const at = view.coordsAtPos(Math.min(shown.from, view.state.doc.length));
      if (!box || !rows || !row || !at) return null;
      const viewport = window.visualViewport;
      const top = viewport?.offsetTop ?? 0;
      const bottom = top + (viewport?.height ?? window.innerHeight);
      const under = bottom - at.bottom - 2 * gap;
      // The page tools stay at the top of the screen, above the text.
      const over = at.top - top - 64;
      const whole = shown.options.length * row.offsetHeight + frame;
      const above = under < Math.min(whole, tallest) && over > under;
      const room = Math.min(tallest, above ? over : under);
      const more = whole > room;
      const height = more ? Math.max(1, Math.floor((room - frame - strip) / row.offsetHeight)) * row.offsetHeight : whole - frame;
      const outer = height + frame + (more ? strip : 0);
      return {
        top: Math.round(above ? at.top - box.top - gap - outer : at.bottom - box.top + gap),
        left: Math.round(Math.max(0, Math.min(at.left - box.left, box.width - rows.parentElement!.offsetWidth))),
        height, more,
      };
    };
    // The place is read after the editor has scrolled the cursor line into view.
    const measure = () => view.requestMeasure({ key: menu, read: spot, write: (next) => { if (next) setPlace(next); } });
    measure();
    // A picture that loads while the menu is open moves the line it belongs to.
    const moved = new ResizeObserver(measure);
    moved.observe(view.contentDOM);
    const viewport = window.visualViewport;
    window.addEventListener('resize', measure);
    viewport?.addEventListener('resize', measure);
    return () => {
      moved.disconnect();
      window.removeEventListener('resize', measure);
      viewport?.removeEventListener('resize', measure);
    };
  }, [shown, menu, container]);
  const active = shown?.active;
  const readEnd = () => {
    const rows = list.current;
    if (rows) setAtEnd(rows.scrollTop + rows.clientHeight >= rows.scrollHeight - 1);
  };
  useLayoutEffect(() => {
    // Only the list scrolls to the chosen row, never the page.
    const rows = list.current;
    const row = active === undefined ? null : rows?.children[active] as HTMLElement | undefined;
    if (!rows || !row) return;
    if (row.offsetTop < rows.scrollTop) rows.scrollTop = row.offsetTop;
    else if (row.offsetTop + row.offsetHeight > rows.scrollTop + rows.clientHeight) rows.scrollTop = row.offsetTop + row.offsetHeight - rows.clientHeight;
    readEnd();
  }, [active, place]);
  if (!shown) return null;
  return (
    <div className="editor-menu" data-menu={shown.kind} style={place ? { top: place.top, left: place.left } : { visibility: 'hidden' }} onMouseDown={(event) => event.preventDefault()}>
      <ul ref={list} id="page-menu" role="listbox" tabIndex={0} aria-label={labels[shown.kind]} style={place ? { height: place.height } : undefined} onScroll={readEnd}>
        {shown.options.map((option, index) => (
          <li key={option.id} id={`page-menu-${index}`} role="option" aria-selected={index === shown.active}
            // A mouse that rests while the list moves under it does not choose.
            onPointerMove={(event) => { if (event.pointerType === 'mouse' && (event.movementX || event.movementY)) menu.point(index); }} onClick={() => menu.pick(option)}>
            {option.asset ? <AssetTitle asset={option.asset}/> : shown.kind === 'page' ? <span title={option.label}>{option.label}</span> :
              <span className="insert-choice"><Icon name={insertIcons[option.id] ?? 'assign'} /><span>{option.label}</span></span>}
            {option.note && <span className="muted">{option.note}</span>}
          </li>
        ))}
      </ul>
      {place?.more && <div className="editor-menu-more" data-end={atEnd || undefined} aria-hidden="true"><Icon name="chevronDown" /></div>}
    </div>
  );
}
