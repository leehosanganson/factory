import { useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { QrCode } from './qr-code';

type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string; last_failure?: string; last_failure_at?: string };

async function call(csrf: string, body?: Record<string, string>): Promise<Status> {
  const response = await fetch('/ui/api/v1/phone-alerts', body ? { method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body) } : { credentials: 'same-origin', cache: 'no-store' });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data?.error?.message || `Request failed (${response.status}).`);
  return data as Status;
}

// newAlertLink makes a public ntfy link with a random topic: 18 bytes (144 bits) in
// base64url, so no one can guess it. The browser makes it, and the server stores it.
function newAlertLink() {
  const bytes = new Uint8Array(18);
  crypto.getRandomValues(bytes);
  const token = btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  return `https://ntfy.sh/factory-${token}`;
}

// usePhoneAlerts holds an operator's phone alert link (an ntfy topic, or a Slack or
// Discord webhook) that Factory posts to when their requests finish, so the message
// arrives even when no Factory tab is open. The saved panel sits in the phone card
// and the setup form sits below the cards, so the state is shared here.
export function usePhoneAlerts(csrf: string, enabled: boolean) {
  const [status, setStatus] = useState<Status | null>(null);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [error, setError] = useState('');
  // setupLink is the link made by the one-tap setup, kept in memory only so its code
  // shows right after setup. It is never stored in the browser or shown again.
  const [setupLink, setSetupLink] = useState('');
  const field = useRef<HTMLInputElement | null>(null);
  const savedPanel = useRef<HTMLDivElement | null>(null);
  const setupButton = useRef<HTMLButtonElement | null>(null);
  const moveTo = useRef<'saved' | 'setup' | null>(null);

  useEffect(() => {
    if (!enabled) return;
    let live = true;
    call(csrf).then((value) => { if (live) setStatus(value); }).catch(() => { /* hidden when unavailable */ });
    return () => { live = false; };
  }, [csrf, enabled]);

  useEffect(() => { if (open) field.current?.focus(); }, [open]);

  // Focus follows the person's action: Save moves it to the saved panel, Turn off to the setup button.
  useEffect(() => {
    const target = moveTo.current;
    moveTo.current = null;
    if (target === 'saved') savedPanel.current?.focus();
    if (target === 'setup') setupButton.current?.focus();
  }, [status?.configured]);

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

  // oneTap saves a new random ntfy link and sends the test, so the person only scans the code.
  async function oneTap() {
    const url = newAlertLink();
    moveTo.current = 'saved';
    if (!await act({ action: 'save', url, origin: window.location.origin }, () => '')) {
      moveTo.current = null;
      return;
    }
    setSetupLink(url);
    await act({ action: 'test' }, () => 'Saved. A test alert was sent. Check your phone or chat.', 'Saved, but the test alert was not sent: ');
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const url = String(new FormData(event.currentTarget).get('url') || '').trim();
    setSetupLink('');
    moveTo.current = 'saved';
    if (!await act({ action: 'save', url, origin: window.location.origin }, () => '')) {
      moveTo.current = null;
      return;
    }
    setOpen(false);
    await act({ action: 'test' }, () => 'Saved. A test alert was sent. Check your phone or chat.', 'Saved, but the test alert was not sent: ');
  }

  async function turnOff() {
    setSetupLink('');
    moveTo.current = 'setup';
    if (!await act({ action: 'remove' }, () => 'Phone alerts are off.')) moveTo.current = null;
  }

  function begin() { setOpen(true); setNote(''); setError(''); }
  function cancel() { setOpen(false); setError(''); }

  return { status, linked: Boolean(status?.configured), open, busy, note, error, setupLink, hideSetupLink: () => setSetupLink(''), field, savedPanel, setupButton, act, oneTap, save, turnOff, begin, cancel };
}

export type PhoneAlertsState = ReturnType<typeof usePhoneAlerts>;

// PhoneAlertsSetupCode shows the code right after the one-tap setup, so a phone can
// subscribe by scanning it. It disappears on reload, Turn off, or Hide code.
export function PhoneAlertsSetupCode({ s, link }: { s: PhoneAlertsState; link: string }) {
  const [copied, setCopied] = useState(false);
  function copy() {
    void navigator.clipboard?.writeText(link).then(() => setCopied(true), () => { /* the link is on screen to copy by hand */ });
  }
  return <div className="phone-alerts phone-alerts-code">
    <p>Install the free ntfy app on your phone. Scan this code with your phone's camera, or copy the link, then subscribe to it in the app. A test message is waiting.</p>
    <QrCode text={link} label="QR code for the ntfy app"/>
    <div className="notify-address"><code>{link}</code><button className="secondary notify-copy" type="button" onClick={copy}>{copied ? 'Copied' : 'Copy'}</button></div>
    <div className="notify-actions"><button className="secondary" type="button" onClick={s.hideSetupLink}>Hide code</button></div>
  </div>;
}

// PhoneAlertsSaved is the saved panel, shown inside the phone card once a link is set.
export function PhoneAlertsSaved({ s }: { s: PhoneAlertsState }) {
  const { status, busy, act, begin, turnOff, note, error, savedPanel } = s;
  if (!status?.configured) return null;
  return <div className="phone-alerts phone-alerts-saved" ref={savedPanel} tabIndex={-1}>
    <p>Phone alerts are on: when one of your requests finishes, Factory sends a message to your phone or chat app, even when no Factory tab is open.</p>
    <div className="phone-alerts-links">
      <button className="secondary" type="button" disabled={busy} onClick={() => void act({ action: 'test' }, () => 'A test alert was sent. Check your phone or chat.', 'The test alert was not sent: ')}>Send a test</button>
      <button className="secondary" type="button" disabled={busy} onClick={begin}>Change link</button>
      <button className="secondary phone-alerts-off" type="button" disabled={busy} onClick={() => void turnOff()}>Turn off</button>
    </div>
    {status.last_failure && !s.open && <p className="phone-alerts-failure">The last alert was not sent{status.last_failure_at ? ` (${new Date(status.last_failure_at).toLocaleString()})` : ''}: {status.last_failure} Check the link, then use Send a test.</p>}
    {note && <p className="phone-alerts-note" role="status">{note}</p>}
    {error && <p className="phone-alerts-failure" role="alert">{error}</p>}
  </div>;
}

// PhoneAlertsSetup is the phone app fallback and its form, shown in the row under the cards.
export function PhoneAlertsSetup({ s }: { s: PhoneAlertsState }) {
  const { status, open, busy, note, error, field, setupButton, save, begin, cancel } = s;
  if (!status?.available) return null;
  if (status.configured && !open) return null;
  if (!open) return <div className="phone-alerts phone-alerts-fallback">
    <button className="secondary notify-app" type="button" ref={setupButton} onClick={begin}>Use a phone app instead</button>
    <p className="notify-app-helper">Works with ntfy, Slack or Discord.</p>
    {note && <p className="phone-alerts-note" role="status">{note}</p>}
    {error && <p className="phone-alerts-failure" role="alert">{error}</p>}
  </div>;
  return <div className="phone-alerts">
    <form className="phone-alerts-form" onSubmit={(event) => void save(event)} aria-labelledby="phone-alerts-title">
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
      <div className="phone-alerts-actions"><button type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save and send a test'}</button><button className="secondary" type="button" disabled={busy} onClick={cancel}>Cancel</button></div>
    </form>
    {!status.configured && note && <p className="phone-alerts-note" role="status">{note}</p>}
    {!status.configured && error && <p className="phone-alerts-failure" role="alert">{error}</p>}
  </div>;
}
