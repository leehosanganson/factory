import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { useAnnounce } from './announcer';
import type { EditorFind } from './editor/find';
import { IconButton } from './icons';
import { phoneLayout } from './app-shell';

// room is the space the page keeps for the bar, as in styles/notebook-editor.css.
const room = 56;

// Finding is one press of Ctrl+F: the words that were selected then.
export type Finding = { words: string };

// FindBar looks for words in the page that is open. Another finding while it is open brings the cursor back to it.
export function FindBar({ find, finding, onClose }: { find: EditorFind; finding: Finding; onClose: () => void }) {
  const [query, setQuery] = useState(finding.words);
  const field = useRef<HTMLInputElement>(null);
  const closed = useRef(false);
  const { at, total } = useSyncExternalStore(find.subscribe, find.status);
  const count = !query ? '' : total ? `${at} of ${total}` : 'None';
  useAnnounce(count && (total ? count : 'Nothing found'), 'polite', 400);
  useEffect(() => { find.look(query); }, [find, query]);
  useEffect(() => {
    if (finding.words) setQuery(finding.words);
    field.current?.focus();
    field.current?.select();
  }, [finding]);
  // The page makes room under its title for the bar. The text a person was reading stays where it was.
  useLayoutEffect(() => {
    if (window.scrollY > 0) window.scrollBy(0, room);
    return () => { if (closed.current) window.scrollBy(0, -room); };
  }, []);
  const close = () => {
    closed.current = true;
    find.close(!matchMedia(phoneLayout).matches);
    onClose();
  };
  return <search className="find-bar" onKeyDown={(event) => {
    if (event.key !== 'Escape' || event.nativeEvent.isComposing) return;
    event.preventDefault();
    event.stopPropagation();
    close();
  }}>
    <input ref={field} aria-label="Find in this page" autoComplete="off" spellCheck={false} value={query}
      onChange={(event) => setQuery(event.target.value)}
      onKeyDown={(event) => {
        if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
        event.preventDefault();
        find.step(event.shiftKey ? -1 : 1);
      }} />
    <span className="find-count" aria-hidden="true">{count}</span>
    <IconButton icon="chevronUp" label="Previous match" disabled={!total} onClick={() => find.step(-1)} />
    <IconButton icon="chevronDown" label="Next match" disabled={!total} onClick={() => find.step(1)} />
    <IconButton icon="close" label="Close find" onClick={close} />
  </search>;
}
