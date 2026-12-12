import { useState } from 'react';
import { HarnessSettings } from './harness-settings';

// DraftSetup shows under the drafts while their Send is blocked by AI model setup. An operator finishes setup here,
// with the same settings form, so the drafts stay on screen. A submitter cannot change settings, so reads a sentence.
export function DraftSetup({ role, csrf, onReady }: { role?: 'operator' | 'submitter'; csrf: string; onReady: () => void }) {
  const [open, setOpen] = useState(false);
  if (role !== 'operator') return <p className="muted" role="status">Your operator needs to finish AI model setup before requests can be sent. Your drafts stay as they are until then.</p>;
  return <div className="draft-setup">
    <p className="muted" role="status">AI model setup is not finished. Finish it here, then send your drafts. They stay as they are.</p>
    <div className="actions"><button type="button" className="secondary" aria-expanded={open} aria-controls="draft-setup-panel" onClick={() => setOpen((value) => !value)}>{open ? 'Hide AI model setup' : 'Finish AI model setup here'}</button></div>
    {open && <div id="draft-setup-panel"><HarnessSettings csrf={csrf} onReady={onReady}/></div>}
  </div>;
}
