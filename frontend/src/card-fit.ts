import { requestStatus } from './status';
import { useEffect, useLayoutEffect, useRef, type RefObject } from 'react';
import { threadLabel, updatedAgo, type Thread } from './thread-card';
import { dueDayWords, dueWords } from './thread-due-date';

// A card's details stay on one line at every width. When they do not fit, whole items are left out, the least useful
// first, and named in the card's tooltip; the sheet shows them all. board-kanban.css and board.css hide what data-drop names. A lane card with a date
// never shows the updated time, because two times side by side read as one; everywhere else it goes nearly last, so cards
// side by side all show it. Last, a status pill gives up its fill and padding, and then the due date goes.
const steps = (dueFirst: boolean) => ['weekday', 'project', 'label', 'labels', 'start', 'mark', ...(dueFirst ? [] : ['time']), 'day', 'pill', 'due'];

function droppedWords(dropped: string[], thread: Thread, project?: string) {
  const has = (step: string) => dropped.includes(step);
  const labels = thread.labels ?? [];
  const done = requestStatus(thread).key === 'done';
  const due = dueWords(thread.due_date, done);
  return [
    has('project') && project && `Project: ${project}`,
    (has('labels') || has('label')) && labels.length > (has('labels') ? 0 : 1) && `Labels: ${labels.join(', ')}`,
    (has('start') || due?.overdue || done) && thread.start_date && thread.start_date !== thread.due_date && 'From ' + dueDayWords(thread.start_date),
    (has('weekday') || has('day') || has('due')) && due?.text,
    has('time') && `Updated ${updatedAgo(new Date(thread.updated_at)).toLowerCase()}`,
  ].filter(Boolean).join(' · ');
}

// fits is measured from the items themselves, so an open Assignee list hanging from the row does not count.
function fits(row: HTMLElement) {
  const edge = row.getBoundingClientRect().right + 0.5;
  return Array.from(row.children).every((item) => item.getBoundingClientRect().right <= edge);
}

// useCardFit fits the details row when what it shows changed, and again when the card's width or the page's fonts change.
export function useCardFit(card: RefObject<HTMLElement | null>, thread: Thread) {
  const refit = useRef(() => {});
  const fitted = useRef('');
  useLayoutEffect(() => {
    refit.current = () => {
      const row = card.current?.querySelector<HTMLElement>('.ticket-label');
      const button = card.current?.querySelector<HTMLElement>('.ticket-open');
      if (!row || !button || !row.clientWidth) return;
      fitted.current = threadLabel(thread) + row.innerHTML;
      const dueFirst = !!(thread.start_date || thread.due_date) && !row.closest('.ticket-rows');
      // A narrow lane uses the same short date even when one card has room for the weekday.
      const dropped: string[] = dueFirst ? ['time'] : [];
      if (dueFirst && row.clientWidth < 216) dropped.push('weekday');
      const fixed = dropped.length;
      row.dataset.drop = dropped.join(' ');
      for (const step of steps(dueFirst)) {
        if (fits(row)) break;
        if (dropped.includes(step)) continue;
        dropped.push(step);
        row.dataset.drop = dropped.join(' ');
      }
      // Leaving out a wide item can make room again for one dropped before it, but never for what was left out from the start.
      for (const step of dropped.slice(fixed).reverse()) {
        if ((step === 'project' && dropped.includes('mark')) || (step === 'start' && dropped.includes('due') && thread.due_date)) continue;
        const rest = dropped.filter((other) => other !== step);
        row.dataset.drop = rest.join(' ');
        if (fits(row)) dropped.splice(dropped.indexOf(step), 1);
      }
      row.dataset.drop = dropped.join(' ');
      // The whole title is a tip on the words only: on the button, a screen reader would read the title twice.
      const words = droppedWords(dropped, thread, row.querySelector('.ticket-project')?.textContent ?? undefined);
      button.title = words;
      button.querySelector('span')!.title = [threadLabel(thread), words].filter(Boolean).join(' · ');
    };
    // Measuring forces the browser to lay the page out, so a render that changed nothing in the row skips it.
    if (threadLabel(thread) + card.current?.querySelector('.ticket-label')?.innerHTML !== fitted.current) refit.current();
  });
  useEffect(() => {
    const node = card.current!;
    let width = node.clientWidth;
    const again = () => refit.current();
    const sizes = new ResizeObserver(() => {
      if (node.clientWidth === width) return;
      width = node.clientWidth;
      again();
    });
    sizes.observe(node);
    document.fonts.addEventListener('loadingdone', again);
    return () => {
      sizes.disconnect();
      document.fonts.removeEventListener('loadingdone', again);
    };
  }, [card]);
}
