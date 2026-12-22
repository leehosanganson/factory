import { useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from 'react';
import type { EditorMenu } from './menu';

const labels = { insert: 'Insert', page: 'Pages' };
const gap = 4;
// A cut-off last row shows that the list goes on.
const tallest = 340;

// EditorMenuList draws the open menu at the cursor: under the line, or above it when there is more room there. Focus
// stays in the text, which names the chosen row for a screen reader.
export function EditorMenuList({ menu, container }: { menu: EditorMenu; container: RefObject<HTMLElement | null> }) {
  const shown = useSyncExternalStore(menu.subscribe, menu.current);
  const list = useRef<HTMLUListElement>(null);
  const [place, setPlace] = useState<{ top: number; left: number; maxHeight: number } | null>(null);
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
      const at = view.coordsAtPos(Math.min(shown.from, view.state.doc.length));
      if (!box || !rows || !at) return null;
      const viewport = window.visualViewport;
      const top = viewport?.offsetTop ?? 0;
      const bottom = top + (viewport?.height ?? window.innerHeight);
      const under = bottom - at.bottom - 2 * gap;
      // The page tools stay at the top of the screen, above the text.
      const over = at.top - top - 64;
      const height = Math.min(rows.scrollHeight + 2, tallest);
      const above = under < height && over > under;
      const maxHeight = Math.max(96, Math.min(tallest, above ? over : under));
      return {
        top: Math.round(above ? at.top - box.top - gap - Math.min(height, maxHeight) : at.bottom - box.top + gap),
        left: Math.round(Math.max(0, Math.min(at.left - box.left, box.width - rows.offsetWidth))),
        maxHeight: Math.round(maxHeight),
      };
    };
    // The place is read after the editor has scrolled the cursor line into view.
    const measure = () => view.requestMeasure({ key: menu, read: spot, write: (next) => { if (next) setPlace(next); } });
    measure();
    const viewport = window.visualViewport;
    window.addEventListener('resize', measure);
    viewport?.addEventListener('resize', measure);
    return () => {
      window.removeEventListener('resize', measure);
      viewport?.removeEventListener('resize', measure);
    };
  }, [shown, menu, container]);
  const active = shown?.active;
  useLayoutEffect(() => {
    // Only the list scrolls to the chosen row, never the page.
    const rows = list.current;
    const row = active === undefined ? null : rows?.children[active] as HTMLElement | undefined;
    if (!rows || !row) return;
    if (row.offsetTop < rows.scrollTop) rows.scrollTop = row.offsetTop - 4;
    else if (row.offsetTop + row.offsetHeight > rows.scrollTop + rows.clientHeight) rows.scrollTop = row.offsetTop + row.offsetHeight - rows.clientHeight + 4;
  }, [active, place]);
  if (!shown) return null;
  return (
    <ul ref={list} id="page-menu" className="editor-menu" role="listbox" tabIndex={0} aria-label={labels[shown.kind]} style={place ?? { visibility: 'hidden' }}
      onMouseDown={(event) => event.preventDefault()}>
      {shown.options.map((option, index) => (
        <li key={option.id} id={`page-menu-${index}`} role="option" aria-selected={index === shown.active} onClick={() => menu.pick(option)}>
          <span>{option.label}</span>{option.note && <span className="muted">{option.note}</span>}
        </li>
      ))}
    </ul>
  );
}
