import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';

// phoneQuery matches the stylesheet's phone layout, where the board and the request review stack in one column.
const phoneQuery = '(max-width: 760px)';

// useNarrowScreen is true while the window is phone width, and follows the window as it is resized or turned.
export function useNarrowScreen(media = phoneQuery) {
  const [narrow, setNarrow] = useState(() => window.matchMedia(media).matches);
  useEffect(() => {
    const query = window.matchMedia(media);
    const update = () => setNarrow(query.matches);
    update();
    query.addEventListener('change', update);
    return () => query.removeEventListener('change', update);
  }, [media]);
  return narrow;
}

// PhoneFold folds its content away under summary on a phone until the summary is pressed. On a wider screen it
// stays open and the stylesheet hides the summary, so the content shows as it always has. fold false keeps it open
// at every width, for content with nothing to change. It renders the same elements at every width, so turning or
// resizing the window keeps what was typed and any status shown inside it.
export function PhoneFold({ className, summary, fold = true, children }: { className: string; summary: ReactNode; fold?: boolean; children: ReactNode }) {
  const narrow = useNarrowScreen();
  const [opened, setOpened] = useState(false);
  return (
    <details
      className={`phone-fold ${className}`}
      open={!narrow || !fold || opened}
      onToggle={(event) => { if (narrow && fold) setOpened(event.currentTarget.open); }}
    >
      <summary hidden={!fold}>{summary}</summary>
      {children}
    </details>
  );
}

// Mobile browsers may shrink only the visual viewport when the keyboard opens.
export function useKeyboardInset(open: boolean) {
  useEffect(() => {
    const viewport = window.visualViewport;
    if (!open || !viewport) return;
    const style = document.documentElement.style;
    function update() {
      const inset = window.innerHeight - viewport!.height - viewport!.offsetTop;
      style.setProperty('--keyboard-inset', Math.max(0, inset) + 'px');
    }
    update();
    viewport.addEventListener('resize', update);
    viewport.addEventListener('scroll', update);
    return () => {
      viewport.removeEventListener('resize', update);
      viewport.removeEventListener('scroll', update);
      style.removeProperty('--keyboard-inset');
    };
  }, [open]);
}
