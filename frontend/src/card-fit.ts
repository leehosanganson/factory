import { useEffect, useLayoutEffect, useRef, type RefObject } from 'react';
import { updatedAgo, type Thread } from './thread-card';
import { dueWords } from './thread-due-date';
import { requestStatus } from './status';

// A card's details stay on one line at every width. When they do not fit, whole items are left out, the least useful
// first, and named in the card's tooltip; the sheet shows them all. A project name is shown whole or not at all, so it
// is never cut to something two projects share. board-kanban.css hides what data-drop names.
const steps = (dated: boolean) => ['ago', ...(dated ? ['time'] : []), 'weekday', 'label', ...(dated ? [] : ['time']), 'status', 'project', 'labels', 'day', 'count'];

function droppedWords(dropped: string[], thread: Thread, project?: string) {
  const has = (step: string) => dropped.includes(step);
  const labels = thread.labels ?? [];
  const due = dueWords(thread.due_date, thread.status === 'done');
  return [
    has('status') && requestStatus(thread).word,
    has('project') && project && `Project: ${project}`,
    (has('count') || has('labels') || has('label')) && labels.length > (has('count') || has('labels') ? 0 : 1) && `Labels: ${labels.join(', ')}`,
    has('weekday') && due?.text,
    has('time') && `Updated ${updatedAgo(new Date(thread.updated_at)).toLowerCase()}`,
  ].filter(Boolean).join(' · ');
}

// fits is measured from the items themselves, so an open Assignee list hanging from the row does not count.
function fits(row: HTMLElement) {
  const edge = row.getBoundingClientRect().right + 0.5;
  return Array.from(row.children).every((item) => item.getBoundingClientRect().right <= edge);
}

// useCardFit fits the details row after every render, and again when the card's width or the page's fonts change.
export function useCardFit(card: RefObject<HTMLElement | null>, thread: Thread, project: string | undefined) {
  const refit = useRef(() => {});
  useLayoutEffect(() => {
    refit.current = () => {
      const row = card.current?.querySelector<HTMLElement>('.ticket-label');
      const button = card.current?.querySelector<HTMLElement>('.ticket-open');
      if (!row || !button || !row.clientWidth) return;
      const dropped: string[] = [];
      row.dataset.drop = '';
      for (const step of steps(!!thread.due_date)) {
        if (fits(row)) break;
        dropped.push(step);
        row.dataset.drop = dropped.join(' ');
      }
      // Leaving out a wide item can make room again for one dropped before it, but not for the updated time beside a due date.
      for (const step of [...dropped].reverse()) {
        if (step === 'time' && thread.due_date) continue;
        const rest = dropped.filter((other) => other !== step);
        row.dataset.drop = rest.join(' ');
        if (fits(row)) dropped.splice(dropped.indexOf(step), 1);
      }
      row.dataset.drop = dropped.join(' ');
      const words = droppedWords(dropped, thread, project);
      if (words) button.title = words;
      else button.removeAttribute('title');
    };
    refit.current();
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
