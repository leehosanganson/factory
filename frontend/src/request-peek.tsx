import { useRef, type ReactNode } from 'react';
import { IconButton, IconLink } from './icons';
import { useLayer } from './layer';
import { useNarrowScreen } from './phone-fold';
import { ToastSlot } from './actions';
import { TicketPeople } from './ticket-presence';

// dockedLayout matches the stylesheet's wide screen, where the review sits beside the narrowed board.
const dockedLayout = '(min-width: 1200px)';

// RequestPeek is the request review sheet. Below 1200px it is a modal layer over the board; on a wide
// screen it stays docked beside the board as a non-modal panel, and Escape closes it unless focus is in a
// text field outside it. Either way Escape, Close and a drag down close it, focus returns to the request's
// card, and an unsent answer or follow-up is kept. When the window narrows past 1200px the panel turns
// modal and takes focus from the board it makes inert.
export function RequestPeek({ id, close: leave, children }: { id: string; close: () => void; children: ReactNode }) {
  // Closing goes back in history, so a second Escape before the sheet unmounts must not go back again.
  const closing = useRef(false);
  const close = () => {
    if (closing.current) return;
    closing.current = true;
    leave();
  };
  const drag = useRef<{ id: number; y: number } | null>(null);
  const layer = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const docked = useNarrowScreen(dockedLayout);
  useLayer(layer, true, {
    close,
    modal: !docked,
    escapeAnywhere: true,
    initialFocus: () => panel.current?.querySelector<HTMLElement>('h1, h2') ?? panel.current,
    returnFocus: () => document.querySelector<HTMLElement>(`[data-thread-id="${CSS.escape(id)}"]`),
    kept: () => Array.from(panel.current?.querySelectorAll<HTMLTextAreaElement>('textarea[data-kept]') ?? []).some((field) => field.value.trim() !== ''),
  });

  return (
    <div className="peek-layer" ref={layer}>
      {!docked && <div className="peek-shade" aria-hidden="true" onClick={close}/>}
      <div className="request-peek" role="dialog" aria-modal={docked ? undefined : 'true'} aria-label="Request review" tabIndex={-1} ref={panel}>
        <header className="peek-actions">
          <span className="peek-handle" aria-hidden="true"
            onPointerDown={event => {
              drag.current = { id: event.pointerId, y: event.clientY };
              try { event.currentTarget.setPointerCapture(event.pointerId); } catch { /* best-effort: throws when the pointer is no longer active */ }
            }}
            onPointerCancel={() => { drag.current = null; }}
            onPointerUp={event => {
              const from = drag.current;
              drag.current = null;
              if (!from || from.id !== event.pointerId) return;
              const distance = event.clientY - from.y;
              if (distance >= 60) close();
              if (distance <= -16) window.location.hash = '#request/' + encodeURIComponent(id) + '/page';
            }}/>
          <TicketPeople id={id} />
          <IconLink icon="expand" label="Open full page" href={`#request/${encodeURIComponent(id)}/page`} />
          <IconButton icon="close" label="Close" onClick={close} />
        </header>
        {/* While the sheet is modal the board behind it is inert, so action results show at the top of the sheet. */}
        {!docked && <div className="page-messages peek-messages"><ToastSlot rank={2} /></div>}
        {children}
      </div>
    </div>
  );
}
