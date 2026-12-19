import { useState } from 'react';
import { HarnessSettings } from './harness-settings';

// setupBlockedReason is the plain reason a send is blocked while AI model setup is not finished. Every place that
// blocks a send says it the same way.
export const setupBlockedReason = 'AI model setup is not finished, so this request cannot be sent yet.';

// DraftSetup shows where a send is blocked by AI model setup. An operator finishes setup here, with the same settings
// form, so what they typed stays on screen. The reason is said once, on each draft. A submitter cannot change settings,
// so reads a sentence instead. kept says where the unsent text stays; the board's drafts are the default.
export function DraftSetup({ role, csrf, onReady, kept }: { role?: 'operator' | 'submitter'; csrf: string; onReady: () => void; kept?: string }) {
  const [open, setOpen] = useState(false);
  if (role !== 'operator') return <p className="muted draft-setup-note" data-message="note">Your operator needs to finish AI model setup before requests can be sent. {kept ?? 'Your drafts stay as they are until then.'}</p>;
  return <div className="draft-setup">
    <div className="draft-setup-bar">
      <button type="button" className="secondary" aria-expanded={open} aria-controls="draft-setup-panel" onClick={() => setOpen((value) => !value)}>{open ? 'Hide AI model setup' : 'Finish AI model setup here'}</button>
      <p className="muted">{kept ?? 'Your drafts stay as they are.'}</p>
    </div>
    {open && <div id="draft-setup-panel" className="panel draft-setup-card"><HarnessSettings csrf={csrf} onReady={onReady} embedded/></div>}
  </div>;
}
