import { createContext, useContext, useRef, useState, type ReactNode } from 'react';
import { IconButton, IconLink } from './icons';
import { useLayer } from './layer';
import { createPortal } from 'react-dom';
import { ToastSlot } from './actions';
import { TicketPeople } from './ticket-presence';

const Header = createContext<HTMLElement | null>(null);

export function TicketPage({ id, children }: { id?: string; children: ReactNode }) {
  const [header, setHeader] = useState<HTMLDivElement | null>(null);
  return <div className="ticket-layout ticket-page">
    <div className="request-top">
      <IconLink className="request-back" icon="back" label="← Board" href="#workbench" />
      <div className="ticket-header" ref={setHeader}/>
      {id && <TicketPeople id={id}/>}
    </div>
    <Header.Provider value={header}>{children}</Header.Provider>
  </div>;
}

export function TicketHeader({ children }: { children: ReactNode }) {
  const header = useContext(Header);
  return header ? createPortal(children, header) : null;
}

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
  const [header, setHeader] = useState<HTMLDivElement | null>(null);
  useLayer(layer, true, {
    close,
    modal: true,
    escapeAnywhere: true,
    initialFocus: () => panel.current?.querySelector<HTMLElement>('h1, h2') ?? panel.current,
    returnFocus: () => document.querySelector<HTMLElement>(`[data-thread-id="${CSS.escape(id)}"]`),
    kept: () => Array.from(panel.current?.querySelectorAll<HTMLTextAreaElement>('textarea[data-kept]') ?? []).some((field) => field.value.trim() !== ''),
  });

  return (
    <div className="peek-layer" ref={layer}>
      {/* A press can make the pop-up shorter, so the second press of a double click may land out here. */}
      <div className="peek-shade" aria-hidden="true" onClick={(event) => { if (event.detail < 2) close(); }}/>
      <div className="request-peek" role="dialog" aria-modal="true" aria-label="Ticket review" tabIndex={-1} ref={panel}>
        {/* Fixed messages must stay outside the size container, including on older Safari. */}
        <div className="page-messages peek-messages"><ToastSlot rank={2} /></div>
        <div className="ticket-layout">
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
            <div className="ticket-header" ref={setHeader}/>
            <TicketPeople id={id} />
            <IconLink icon="expand" label="Open full page" href={`#request/${encodeURIComponent(id)}/page`} />
            <IconButton icon="close" label="Close" onClick={close} />
          </header>
          <Header.Provider value={header}>{children}</Header.Provider>
        </div>
      </div>
    </div>
  );
}
