import { useEffect, useRef, type ReactNode } from 'react';
import { IconButton, IconLink } from './icons';

export function RequestPeek({ id, close, children }: { id: string; close: () => void; children: ReactNode }) {
  const panel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    panel.current?.focus({ preventScroll: true });
  }, []);

  return (
    <div className="request-peek" role="dialog" aria-label="Request review" tabIndex={-1} ref={panel}
      onKeyDown={(event) => {
        if (event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing) return;
        const fields = event.currentTarget.querySelectorAll<HTMLTextAreaElement | HTMLInputElement>('textarea, input[type="text"], input:not([type])');
        if (Array.from(fields).some(field => field.value)) return;
        event.preventDefault();
        close();
      }}>
      <header className="peek-actions">
        <IconLink icon="expand" label="Open full page" href={`#request/${encodeURIComponent(id)}/page`} />
        <IconButton icon="close" label="Close" onClick={close} />
      </header>
      {children}
    </div>
  );
}
