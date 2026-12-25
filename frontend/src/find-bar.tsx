import { useEffect, useLayoutEffect, useState, useSyncExternalStore } from 'react';
import { useAnnounce } from './announcer';
import type { EditorFind } from './editor/find';
import { IconButton } from './icons';
import { phoneLayout } from './app-shell';

// room is the space the page keeps for the bar, as in styles/notebook-editor.css.
const room = 52;

// FindBar looks for words in the page that is open. words are what it starts with.
export function FindBar({ find, words, onClose }: { find: EditorFind; words: string; onClose: () => void }) {
  const [query, setQuery] = useState(words);
  const { at, total } = useSyncExternalStore(find.subscribe, find.status);
  const count = !query ? '' : total ? `${at} of ${total}` : 'None';
  useAnnounce(count && (total ? count : 'Nothing found'), 'polite', 400);
  useEffect(() => { find.look(query); }, [find, query]);
  // The page makes room under its title for the bar. The text a person was reading stays where it was.
  useLayoutEffect(() => {
    if (window.scrollY > 0) window.scrollBy(0, room);
    return () => window.scrollBy(0, -room);
  }, []);
  const close = () => {
    find.close(!matchMedia(phoneLayout).matches);
    onClose();
  };
  return <search className="find-bar" onKeyDown={(event) => {
    if (event.key !== 'Escape') return;
    event.preventDefault();
    event.stopPropagation();
    close();
  }}>
    <input aria-label="Find in this page" autoComplete="off" spellCheck={false} autoFocus value={query}
      onFocus={(event) => event.target.select()} onChange={(event) => setQuery(event.target.value)}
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
