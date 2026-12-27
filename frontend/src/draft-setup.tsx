import { useState } from 'react';
import { AgentStep } from './model-step';

// setupBlockedReason is the plain reason a send is blocked while agent setup is not finished. Every place that
// blocks a send says it the same way.
export const setupBlockedReason = 'Agent setup is not finished, so this ticket cannot be sent yet.';

// Keep unsent text in place while the admin activates a program. Older servers still use the inline form.
export function DraftSetup({ role, csrf, onReady, kept }: { role?: 'operator' | 'submitter'; csrf: string; onReady: () => void; kept?: string }) {
  const [open, setOpen] = useState(false);
  if (role !== 'operator') return <p className="muted draft-setup-note" data-message="note">The admin needs to finish agent setup before tickets can be sent. {kept ?? 'Your drafts stay as they are until then.'}</p>;
  return <div className="draft-setup">
    <div className="draft-setup-bar">
      <button type="button" className="secondary" aria-expanded={open} aria-controls="draft-setup-panel" onClick={() => setOpen((value) => !value)}>{open ? 'Hide agent setup' : 'Finish agent setup here'}</button>
      <p className="muted">{kept ?? 'Your drafts stay as they are.'}</p>
    </div>
    {open && <div id="draft-setup-panel" className="panel draft-setup-card"><AgentStep embedded csrf={csrf} onReady={onReady}/></div>}
  </div>;
}
