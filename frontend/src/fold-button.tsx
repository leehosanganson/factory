import { useState } from 'react';
import { flushSync } from 'react-dom';
import { foldChoice } from './folding';
import { IconButton } from './icons';
import { seen, slideFrom } from './motion';

const choices = { sidebar: foldChoice('sidebar'), ticket: foldChoice('ticket') };

export function useFold(part: keyof typeof choices) {
  const [folded, setFolded] = useState(choices[part].read);
  const sidebar = part === 'sidebar';
  const name = sidebar ? 'sidebar' : 'ticket column';
  function change(button: HTMLElement) {
    const root = button.closest(sidebar ? '.workbench' : '.ticket-layout')!;
    const side = root.querySelector(sidebar ? '.sidebar' : '.ticket-side');
    if (side?.contains(document.activeElement) || document.activeElement === document.body) button.focus({ preventScroll: true });
    // The first message may still be below the sticky bar, before DiscussionList starts anchoring it.
    const sheet = button.closest('.request-peek');
    const top = root.querySelector('.request-top, .peek-actions')?.getBoundingClientRect().bottom ?? 0;
    const list = root.querySelector('.ticket-discussion');
    const row = list && (sheet?.scrollTop ?? window.scrollY) > 0 &&
      Array.from(list.children).find(item => item.getBoundingClientRect().bottom > top);
    const anchor = row && row.getBoundingClientRect().top;

    const moving = root.querySelectorAll('.ticket-body > h2, .ticket-story, .ticket-talk, .ticket-choice, .ticket-facts, main:not(:has(.ticket-layout)) > *, .sidebar .nav-icon, .project-nav-list a');
    const rows = Array.from(moving, node => [node, node] as const);
    const before = seen(rows);
    flushSync(() => setFolded(!folded));
    if (row && typeof anchor === 'number' && anchor < innerHeight) {
      (sheet ?? window).scrollBy(0, row.getBoundingClientRect().top - anchor);
      // A vertical transform would undo the scroll correction until the movement finishes.
      const talk = row.closest('.ticket-talk')!;
      const place = before.get(talk);
      if (place) place.y = talk.getBoundingClientRect().top;
    }
    slideFrom(before, rows);
    choices[part].save(!folded);
  }
  const button = <IconButton className={sidebar ? 'fold-sidebar' : 'fold-ticket'} icon={sidebar ? 'panelLeft' : 'panelRight'}
    label={`${folded ? 'Open' : 'Fold'} ${name}`} onMouseDown={event => event.preventDefault()} onClick={event => change(event.currentTarget)}/>;
  return { folded, button };
}
