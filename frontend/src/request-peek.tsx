import { createContext, useContext, useRef, useState, type ReactNode } from 'react';
import { useFold } from './fold-button';
import { IconButton, IconLink } from './icons';
import { useLayer } from './layer';
import { pull } from './motion';
import { createPortal } from 'react-dom';
import { ToastSlot } from './actions';
import { TicketPeople } from './ticket-presence';

const Header = createContext<HTMLElement | null>(null);
const OpenColumn = createContext(() => {});
// useOpenColumn opens the right column of the ticket when it is folded.
export const useOpenColumn = () => useContext(OpenColumn);

export function TicketPage({ id, children }: { id?: string; children: ReactNode }) {
  const [header, setHeader] = useState<HTMLDivElement | null>(null);
  const column = useFold('ticket');
  return <div className="ticket-layout ticket-page" data-folded={column.folded || undefined}>
    <div className="request-top">
      <IconLink className="request-back" icon="back" label="← Board" href="#workbench" />
      <div className="ticket-header" ref={setHeader}/>
      {id && <TicketPeople id={id}/>}
      {column.button}
    </div>
    <OpenColumn.Provider value={column.open}><Header.Provider value={header}>{children}</Header.Provider></OpenColumn.Provider>
  </div>;
}

export function TicketHeader({ children }: { children: ReactNode }) {
  const header = useContext(Header);
  return header ? createPortal(children, header) : null;
}

export function RequestPeek({ id, close: leave, children }: { id: string; close: () => void; children: ReactNode }) {
  const column = useFold('ticket');
  // Closing goes back in history, so a second Escape before the sheet unmounts must not go back again.
  const closing = useRef(false);
  const close = () => {
    if (closing.current) return;
    closing.current = true;
    leave();
  };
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
      <div className="peek-shade" data-shade aria-hidden="true" onClick={(event) => { if (event.detail < 2) close(); }}/>
      <div className="request-peek" data-panel role="dialog" aria-modal="true" aria-label="Ticket review" tabIndex={-1} ref={panel}>
        {/* Fixed messages must stay outside the size container, including on older Safari. */}
        <div className="page-messages peek-messages"><ToastSlot rank={2} /></div>
        <div className="ticket-layout" data-folded={column.folded || undefined}>
          <header className="peek-actions">
            <span className="peek-handle" aria-hidden="true"
              onPointerDown={event => pull(event, panel.current!, { close, up: () => { window.location.hash = '#request/' + encodeURIComponent(id) + '/page'; } })}/>
            <div className="ticket-header" ref={setHeader}/>
            <TicketPeople id={id} />
            <IconLink icon="expand" label="Open full page" href={`#request/${encodeURIComponent(id)}/page`} />
            <IconButton icon="close" label="Close" onClick={close} />
            {column.button}
          </header>
          <OpenColumn.Provider value={column.open}><Header.Provider value={header}>{children}</Header.Provider></OpenColumn.Provider>
        </div>
      </div>
    </div>
  );
}
