import { useCallback, useEffect, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import { foldChoice } from './folding';
import { hideTips, IconButton } from './icons';
import { seen, slideFrom } from './motion';

const choices = { sidebar: foldChoice('sidebar'), ticket: foldChoice('ticket') };
const blocks = '.ticket-body > h2, .ticket-body > .updated-line, .ticket-story, .ticket-talk';
// The first line of a field or of some words.
const topOf = (place: Element | Range) => place.getClientRects()[0]?.top;

// Anchor to the field being edited, even at the top. After scrolling, fall back to the first whole line
// below the bar. The browser anchors to whole paragraphs, and not at all while the pop-up is open.
function readingPlace(root: Element, top: number, scrolled: boolean): Element | Range | undefined {
  const field = document.activeElement;
  if (field?.matches('input, textarea, [contenteditable]') && field.closest(blocks) && root.contains(field)) {
    const box = field.getBoundingClientRect();
    if (box.top >= top && box.top < innerHeight) return field;
  }
  if (!scrolled) return;
  const words = document.createRange();
  for (const block of root.querySelectorAll(blocks)) {
    if (block.getBoundingClientRect().bottom <= top) continue;
    const texts = document.createTreeWalker(block, NodeFilter.SHOW_TEXT);
    for (let text = texts.nextNode(); text; text = texts.nextNode()) {
      words.selectNodeContents(text);
      if (!words.getClientRects().length || words.getBoundingClientRect().bottom <= top) continue;
      // From a letter to the end, because a space where a line breaks may have no place of its own.
      const from = (at: number) => { words.setStart(text!, at); return topOf(words); };
      let low = 0, high = text.textContent!.length;
      while (low < high) {
        const middle = (low + high) >> 1;
        if ((from(middle) ?? top) >= top) high = middle; else low = middle + 1;
      }
      const line = from(low);
      if (line !== undefined) return line < innerHeight ? words : undefined;
    }
  }
}

export function useFold(part: keyof typeof choices) {
  const [folded, setFolded] = useState(choices[part].read);
  const toggle = useRef<HTMLButtonElement>(null);
  const sidebar = part === 'sidebar';
  const name = sidebar ? 'sidebar' : 'ticket column';

  // Keep focus in the ticket bar rather than scrolling back to a field that moved under the title.
  function keepFocus(focused: Element | null, folding = false) {
    const button = toggle.current;
    if (!button || !focused?.isConnected || !(focused === button || focused.closest('.ticket-side'))) return;
    const bar = button.parentElement!;
    if (focused.checkVisibility()) {
      if (!folding) return;
      const box = focused.getBoundingClientRect();
      if (box.bottom > bar.getBoundingClientRect().bottom && box.top < innerHeight) return;
    }
    const target = button.checkVisibility() ? button : bar.querySelector('a');
    target?.focus({ preventScroll: true });
  }

  const show = useCallback((next: boolean) => {
    const root = toggle.current?.closest(sidebar ? '.workbench' : '.ticket-layout');
    if (!root) return setFolded(next);
    const sheet = root.closest('.request-peek');
    const scrolled = (sheet?.scrollTop ?? window.scrollY) > 0;
    const place = readingPlace(root, root.querySelector('.request-top, .peek-actions')?.getBoundingClientRect().bottom ?? 0, scrolled);
    const top = place && topOf(place);
    const focused = document.activeElement;

    const moving = root.querySelectorAll(`${blocks}, .ticket-choice, .ticket-facts, main:not(:has(.ticket-layout)) > *, .sidebar .nav-icon, .project-nav-list a`);
    const rows = Array.from(moving, node => [node, node] as const);
    const before = seen(rows);
    flushSync(() => setFolded(next));
    hideTips();
    if (place && top !== undefined) {
      (sheet ?? window).scrollBy(0, (topOf(place) ?? top) - top);
      // A vertical transform would undo the scroll correction until the movement finishes.
      const node = place instanceof Range ? place.startContainer.parentElement! : place;
      const block = node.closest(blocks)!;
      const from = before.get(block);
      if (from) from.y = block.getBoundingClientRect().top;
    }
    if (!sidebar) keepFocus(focused, true);
    // Folding takes the link home away.
    else if (!focused?.isConnected) toggle.current?.focus({ preventScroll: true });
    slideFrom(before, rows);
  }, [sidebar]);

  const choose = useCallback((next: boolean) => {
    show(next);
    choices[part].save(next);
  }, [part, show]);
  const open = useCallback(() => choose(false), [choose]);

  // Another tab changed the choice.
  useEffect(() => {
    const follow = (event: StorageEvent) => { if (event.key === null || event.key === choices[part].key) show(choices[part].read()); };
    window.addEventListener('storage', follow);
    return () => window.removeEventListener('storage', follow);
  }, [part, show]);
  // A wider window, or a folded sidebar, can give the ticket room for two columns and so hide a folded one.
  useEffect(() => {
    const layout = toggle.current?.closest('.ticket-layout');
    if (!layout) return;
    // A browser may take the focus from a hidden field before it tells anyone, so the field is remembered.
    let last: Element | null = null;
    const enter = (event: Event) => { last = event.target as Element; };
    const leave = () => { if (last?.checkVisibility()) last = null; };
    const widths = new ResizeObserver(() => {
      if (document.activeElement === last || document.activeElement === document.body) keepFocus(last);
    });
    layout.addEventListener('focusin', enter);
    layout.addEventListener('focusout', leave);
    widths.observe(layout);
    return () => {
      layout.removeEventListener('focusin', enter);
      layout.removeEventListener('focusout', leave);
      widths.disconnect();
    };
  }, []);

  const label = `${folded ? 'Open' : 'Fold'} ${name}`;
  const button = <IconButton key="fold" ref={toggle} className={`fold-button ${sidebar ? 'fold-sidebar' : 'fold-ticket'}`} icon={sidebar ? 'panelLeft' : 'panelRight'}
    label={label} aria-keyshortcuts={sidebar ? '[' : undefined} aria-expanded={!folded} onMouseDown={event => event.preventDefault()} onClick={event => {
      if (document.activeElement === document.body) event.currentTarget.focus({ preventScroll: true });
      choose(!folded);
    }}/>;
  return { folded, label, button, open, toggle: () => choose(!folded) };
}
