import { useLayoutEffect, useRef, type PointerEvent as Press } from 'react';
import { longPress, swallowClick } from './board-move';
import { carrying } from './layer';

// tap answers a touch held in one place, whose click the hold has taken.
// Keep a drag only for the order and permissions the person saw, not across a live edit.
export function useTaskMove(version: string, move: (from: number, to: number) => void, tap?: (index: number) => void) {
  const cancel = useRef<(() => void) | undefined>(undefined);
  useLayoutEffect(() => () => cancel.current?.(), [version]);
  return (event: Press, from: number) => {
    if (!event.isPrimary || event.button !== 0) return;
    const row = event.currentTarget.closest<HTMLElement>('[data-task-index]')!;
    const list = row.closest<HTMLElement>('.ticket-tasks')!;
    const touch = event.pointerType !== 'mouse';
    const { clientX: x, clientY: y, pointerId } = event;
    cancel.current?.();
    function hold() {
      const controller = new AbortController();
      const { signal } = controller;
      const box = row.getBoundingClientRect();
      let scroll = list.parentElement;
      while (scroll && !/auto|scroll/.test(getComputedStyle(scroll).overflowY)) scroll = scroll.parentElement;
      let copy: HTMLElement | undefined;
      let target: HTMLElement | undefined;
      let frame = 0;
      let px = x, py = y;
      function follow() {
        const bounds = scroll?.getBoundingClientRect();
        const top = Math.max(0, bounds?.top ?? 0), bottom = Math.min(innerHeight, bounds?.bottom ?? innerHeight);
        const step = py < top + 56 ? -8 : py > bottom - 56 ? 8 : 0;
        if (step) (scroll ?? window).scrollBy(0, step);
        locate();
        frame = requestAnimationFrame(follow);
      }
      function locate() {
        const hit = document.elementFromPoint(px, py)?.closest<HTMLElement>('[data-task-index]');
        const next = hit && hit !== row && list.contains(hit) ? hit : undefined;
        if (target === next) return;
        target?.removeAttribute('data-drop');
        target = next;
        if (target) target.dataset.drop = Number(target.dataset.taskIndex) > from ? 'below' : 'above';
      }
      function end() {
        controller.abort();
        cancelAnimationFrame(frame);
        carrying();
        cancel.current = undefined;
        row.classList.remove('task-held');
        target?.removeAttribute('data-drop');
        copy?.remove();
      }
      cancel.current = end;
      carrying(end);
      if (touch) list.addEventListener('touchmove', e => { if (e.cancelable) e.preventDefault(); }, { passive: false, signal });
      window.addEventListener('pointermove', e => {
        if (e.pointerId !== pointerId) return;
        px = e.clientX; py = e.clientY;
        if (!copy) {
          if (Math.hypot(px - x, py - y) < (touch ? 10 : 6)) return;
          copy = row.cloneNode(true) as HTMLElement;
          copy.removeAttribute('data-task-index');
          copy.inert = true;
          copy.classList.add('task-lift');
          copy.style.width = `${box.width}px`;
          copy.popover = 'manual';
          list.append(copy);
          copy.showPopover();
          row.classList.add('task-held');
          frame = requestAnimationFrame(follow);
        }
        copy.style.translate = `${box.left + px - x}px ${box.top + py - y}px`;
        locate();
      }, { signal });
      window.addEventListener('pointerup', e => {
        if (e.pointerId !== pointerId) return;
        end();
        if (copy) swallowClick(pointerId, false);
        else if (touch) tap?.(from);
        if (target) move(from, Number(target.dataset.taskIndex));
      }, { signal });
      window.addEventListener('pointercancel', end, { signal });
      window.addEventListener('blur', end, { signal });
    }
    if (touch) cancel.current = longPress(event, hold);
    else hold();
  };
}
