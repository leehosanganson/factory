import { useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';

type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string; last_failure?: string; last_failure_at?: string };

const destinations: Record<string, string> = { slack: 'your Slack channel', discord: 'your Discord channel', ntfy: 'the ntfy app on your phone' };

async function call(csrf: string, body?: Record<string, string>): Promise<Status> {
  const response = await fetch('/ui/api/v1/phone-alerts', body ? { method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body) } : { credentials: 'same-origin', cache: 'no-store' });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data?.error?.message || `Request failed (${response.status}).`);
  return data as Status;
}

// PhoneAlerts lets an operator save a link (an ntfy topic, or a Slack or
// Discord webhook) that Factory posts to when their requests finish, so the
// message arrives even when no Factory tab is open.
export function PhoneAlerts({ csrf }: { csrf: string }) {
  const [status, setStatus] = useState<Status | null>(null);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [error, setError] = useState('');
  const field = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    let live = true;
    call(csrf).then((value) => { if (live) setStatus(value); }).catch(() => { /* hidden when unavailable */ });
    return () => { live = false; };
  }, [csrf]);

  useEffect(() => { if (open) field.current?.focus(); }, [open]);

  if (!status?.available) return null;

  async function act(body: Record<string, string>, done: (value: Status) => string, failedPrefix = '') {
    setBusy(true); setError(''); setNote('');
    try {
      const value = await call(csrf, body);
      setStatus(value);
      setNote(done(value));
      return true;
    } catch (failure) {
      setError(failedPrefix + (failure as Error).message);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const url = String(new FormData(event.currentTarget).get('url') || '').trim();
    if (!await act({ action: 'save', url, origin: window.location.origin }, () => '')) return;
    setOpen(false);
    await act({ action: 'test' }, () => 'Saved. A test alert was sent. Check your phone or chat.', 'Saved, but the test alert was not sent: ');
  }

  const where = status.configured ? destinations[status.service ?? ''] ?? 'the alert link you saved' : '';

  return <div className="phone-alerts">
    {status.configured && !open && <>
      <p className="muted">Phone alerts are on: when one of your requests finishes, Factory sends a message to {where}, even when no Factory tab is open.</p>
      <div className="phone-alerts-links">
        <button className="quiet" type="button" disabled={busy} onClick={() => void act({ action: 'test' }, () => 'A test alert was sent. Check your phone or chat.', 'The test alert was not sent: ')}>Send a test</button>
        <button className="quiet" type="button" disabled={busy} onClick={() => { setOpen(true); setNote(''); setError(''); }}>Change link</button>
        <button className="quiet phone-alerts-off" type="button" disabled={busy} onClick={() => void act({ action: 'remove' }, () => 'Phone alerts are off.')}>Turn off</button>
      </div>
    </>}
    {status.configured && !open && status.last_failure && <p className="phone-alerts-failure">The last alert was not sent{status.last_failure_at ? ` (${new Date(status.last_failure_at).toLocaleString()})` : ''}: {status.last_failure} Check the link, then use Send a test.</p>}
    {!status.configured && !open && <p className="notify-app-row"><button className="quiet notify-app" type="button" onClick={() => { setOpen(true); setNote(''); setError(''); }}>Use a phone app instead</button> <span className="muted">(ntfy, Slack or Discord)</span></p>}
    {open && <form className="phone-alerts-form" onSubmit={(event) => void save(event)} aria-labelledby="phone-alerts-title">
      <h2 id="phone-alerts-title">Send alerts to your phone or chat</h2>
      <p>Factory sends a short message when one of your requests finishes or stops with a problem. It works even when no Factory tab is open.</p>
      <p><a href="https://ntfy.sh" target="_blank" rel="noreferrer">ntfy</a> is a free app that shows Factory's messages on your phone. Setup takes three steps:</p>
      <ol>
        <li>Install the free ntfy app on your phone from the App Store or Google Play.</li>
        <li>Open the app, tap the + button, and subscribe to a new topic. Give it a name that is hard to guess, like a password, and write the name down.</li>
        <li>Paste the link below. It is <code>https://ntfy.sh/</code> followed by that name.</li>
      </ol>
      <p className="phone-alerts-privacy"><strong>Keep the link private.</strong> Anyone who knows it can read the messages, and each message includes the request's title. Factory stores the link encrypted and does not show it again.</p>
      <label htmlFor="phone-alert-link">Alert link</label>
      <input ref={field} id="phone-alert-link" name="url" type="url" required maxLength={2048} placeholder="https://ntfy.sh/your-topic-name" autoComplete="off" spellCheck={false}/>
      <p className="muted phone-alerts-hint">Your team uses Slack or Discord? Paste the link the chat gives you for incoming messages (its "webhook" link) instead.</p>
      <div className="phone-alerts-actions"><button type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save and send a test'}</button><button className="secondary" type="button" disabled={busy} onClick={() => { setOpen(false); setError(''); }}>Cancel</button></div>
    </form>}
    {note && <p className="phone-alerts-note" role="status">{note}</p>}
    {error && <p className="phone-alerts-failure" role="alert">{error}</p>}
  </div>;
}
