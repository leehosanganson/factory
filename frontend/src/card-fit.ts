import { requestStatus } from './status';
import { useEffect, useLayoutEffect, useRef, type RefObject } from 'react';
import { longAge } from './dates';
import { threadLabel, type Thread } from './thread-card';
import { dueDayWords, dueWords } from './due-dates';

// Leave out whole items, never part of the project name.
const steps = ['weekday', 'project', 'label', 'labels', 'start', 'warning', 'mark', 'time', 'day', 'pill', 'due'];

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
    has('time') && `Updated ${longAge(Date.parse(thread.updated_at))}`,
  ].filter(Boolean).join(' · ');
}

// fits is measured from the items themselves, so an open Assignee list hanging from the row does not count.
function fits(row: HTMLElement) {
  const bounds = row.getBoundingClientRect();
  return Array.from(row.children).every((item) => {
    const box = item.getBoundingClientRect();
    return !box.width || (box.left >= bounds.left - 0.5 && box.right <= bounds.right + 0.5);
  });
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
      // A lane's card has no age, so its only date is the due date: it needs neither a calendar nor the weekday.
      const always = card.current!.closest('.ticket-lanes') ? ['weekday', 'calendar'] : [];
      const dropped: string[] = [...always];
      row.dataset.drop = dropped.join(' ');
      for (const step of steps) {
        if (fits(row)) break;
        if (dropped.includes(step)) continue;
        dropped.push(step);
        row.dataset.drop = dropped.join(' ');
      }
      // Leaving out a wide item can make room again for one dropped before it.
      for (const step of dropped.slice().reverse()) {
        if (always.includes(step) || (step === 'project' && dropped.includes('mark')) || (step === 'start' && dropped.includes('due') && thread.due_date)) continue;
        const rest = dropped.filter((other) => other !== step);
        row.dataset.drop = rest.join(' ');
        if (fits(row)) dropped.splice(dropped.indexOf(step), 1);
      }
      row.dataset.drop = dropped.join(' ');
      // The whole title is a tip on the words only: on the button, a screen reader would read the title twice.
      const project = row.querySelector<HTMLElement>('.ticket-project');
      const words = droppedWords(dropped, thread, project?.textContent ?? undefined);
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
