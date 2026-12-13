import { useState } from 'react';
import { HarnessSettings } from './harness-settings';

// DraftSetup shows above the drafts while their Send is blocked by AI model setup. An operator finishes setup here,
// with the same settings form, so the drafts stay on screen. The reason is said once, on each draft. A submitter
// cannot change settings, so reads a sentence instead.
export function DraftSetup({ role, csrf, onReady }: { role?: 'operator' | 'submitter'; csrf: string; onReady: () => void }) {
  const [open, setOpen] = useState(false);
  if (role !== 'operator') return <p className="muted draft-setup-note" role="status">Your operator needs to finish AI model setup before requests can be sent. Your drafts stay as they are until then.</p>;
  return <div className="draft-setup">
    <div className="draft-setup-bar">
      <button type="button" className="secondary" aria-expanded={open} aria-controls="draft-setup-panel" onClick={() => setOpen((value) => !value)}>{open ? 'Hide AI model setup' : 'Finish AI model setup here'}</button>
      <p className="muted">Your drafts stay as they are.</p>
    </div>
    {open && <div id="draft-setup-panel" className="panel draft-setup-card"><HarnessSettings csrf={csrf} onReady={onReady} embedded/></div>}
  </div>;
}
