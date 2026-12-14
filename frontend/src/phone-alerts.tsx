import { useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { QrCode } from './qr-code';
import { isPrivateHost } from './phone-address';

type Status = { available: boolean; configured: boolean; service?: string; host?: string; saved_at?: string; last_failure?: string; last_failure_at?: string };

async function call(csrf: string, body?: Record<string, string>): Promise<Status> {
  const response = await fetch('/ui/api/v1/phone-alerts', body ? { method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body) } : { credentials: 'same-origin', cache: 'no-store' });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data?.error?.message || `Request failed (${response.status}).`);
  return data as Status;
}

// newAlertLink makes an ntfy link with a random topic on the given server: 18 bytes
// (144 bits) in base64url, so no one can guess it. The browser makes it, and the server stores it.
function newAlertLink(base: string) {
  const bytes = new Uint8Array(18);
  crypto.getRandomValues(bytes);
  const token = btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  return `${base}/factory-${token}`;
}

const ownServerProblem = 'Enter the address of your ntfy server. It starts with https://, like https://ntfy.example.com.';

// ownServerBase checks the address an operator types for their own ntfy server. It must be
// an http or https address with a host name and nothing after it. The server checks the
// saved link again.
export function ownServerBase(raw: string): { base?: string; problem?: string } {
  const text = raw.trim();
  let parsed: URL;
  try {
    parsed = new URL(text);
  } catch {
    return { problem: ownServerProblem };
  }
  if ((parsed.protocol !== 'https:' && parsed.protocol !== 'http:') || !parsed.hostname) return { problem: ownServerProblem };
  if (text.includes('?') || text.includes('#') || parsed.username || parsed.password || (parsed.pathname !== '/' && parsed.pathname !== '')) {
    return { problem: 'Enter only the server address, like https://ntfy.example.com. Leave out anything after the address.' };
  }
  const host = parsed.hostname.toLowerCase().replace(/\.$/, '');
  return { base: `${parsed.protocol}//${host}${parsed.port ? `:${parsed.port}` : ''}` };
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

  // oneTap saves a new random ntfy link on ntfy.sh, or on the given server, and sends the
  // test, so the person only scans the code.
  async function oneTap(base = 'https://ntfy.sh') {
    const url = newAlertLink(base);
    moveTo.current = 'saved';
    if (!await act({ action: 'save', url, origin: window.location.origin }, () => '')) {
      moveTo.current = null;
      return;
    }
    setSetupLink(url);
    await act({ action: 'test' }, () => 'Saved. A test alert was sent. Check your phone or chat.', 'Saved, but the test alert was not sent: ');
  }

  // saveLink saves a link the person typed or pasted, then sends the test alert.
  async function saveLink(url: string) {
    setSetupLink('');
    moveTo.current = 'saved';
    if (!await act({ action: 'save', url, origin: window.location.origin }, () => '')) {
      moveTo.current = null;
      return;
    }
    setOpen(false);
    await act({ action: 'test' }, () => 'Saved. A test alert was sent. Check your phone or chat.', 'Saved, but the test alert was not sent: ');
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    await saveLink(String(new FormData(event.currentTarget).get('url') || '').trim());
  }

  async function turnOff() {
    setSetupLink('');
    moveTo.current = 'setup';
    if (!await act({ action: 'remove' }, () => 'Phone alerts are off.')) moveTo.current = null;
  }

  function begin() { setOpen(true); setNote(''); setError(''); }
  function cancel() { setOpen(false); setError(''); }

  return { status, linked: Boolean(status?.configured), open, busy, note, error, setupLink, hideSetupLink: () => setSetupLink(''), field, savedPanel, setupButton, act, oneTap, save, saveLink, turnOff, begin, cancel };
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
    <p>Install the free ntfy app on your phone. Scan this code with your phone's camera, or copy the link, then add it in the app. A test message is waiting.</p>
    <QrCode text={link} label="QR code for the ntfy app"/>
    <div className="notify-address"><code>{link}</code><button className="secondary notify-copy" type="button" onClick={copy}>{copied ? 'Copied' : 'Copy'}</button></div>
    <div className="notify-actions"><button className="secondary" type="button" onClick={s.hideSetupLink}>Hide code</button></div>
  </div>;
}

// chatLinkIsWebhook reports whether a link is a Slack or Discord webhook, matching the
// server: a Slack link is on hooks.slack.com, and a Discord link is on discord.com or
// discordapp.com under /api/webhooks/. Other links are saved as ntfy links, so the
// hint does not block them.
export function chatLinkIsWebhook(raw: string): boolean {
  let parsed: URL;
  try {
    parsed = new URL(raw.trim());
  } catch {
    return false;
  }
  const host = parsed.hostname.toLowerCase().replace(/\.$/, '');
  if (host === 'hooks.slack.com') return true;
  return (host === 'discord.com' || host === 'discordapp.com') && parsed.pathname.startsWith('/api/webhooks/');
}

const chatLinkHint = 'This is not a Slack or Discord link. Slack links start with https://hooks.slack.com/ and Discord links start with https://discord.com/api/webhooks/. Factory saves any other https link as a private alert link for the ntfy app.';
const chatLinkMissing = 'Paste the link Slack or Discord gave you. It starts with https://hooks.slack.com/ or https://discord.com/api/webhooks/.';

// PhoneAlertsChat is the Slack or Discord option, shown beside the one-tap button. It
// takes a webhook link, which names each request or notebook in the chat channel.
export function PhoneAlertsChat({ s }: { s: PhoneAlertsState }) {
  const [open, setOpen] = useState(false);
  const [link, setLink] = useState('');
  const [problem, setProblem] = useState('');
  const field = useRef<HTMLInputElement | null>(null);
  const button = useRef<HTMLButtonElement | null>(null);
  const returnFocus = useRef(false);
  useEffect(() => {
    if (!open && returnFocus.current) {
      returnFocus.current = false;
      button.current?.focus();
    }
  }, [open]);
  if (!open) return <button className="secondary" type="button" ref={button} disabled={s.busy} onClick={() => setOpen(true)}>Use Slack or Discord</button>;
  function cancel() {
    returnFocus.current = true;
    setProblem('');
    setOpen(false);
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const url = link.trim();
    if (!url) {
      setProblem(chatLinkMissing);
      field.current?.focus();
      return;
    }
    setProblem('');
    void s.saveLink(url);
  }
  const hint = link.trim() && !chatLinkIsWebhook(link) ? chatLinkHint : '';
  return <form className="phone-alerts-form phone-alerts-chat" onSubmit={submit} aria-labelledby="chat-alerts-title">
    <h3 id="chat-alerts-title">Send alerts to Slack or Discord</h3>
    <p>Works anywhere you use Slack or Discord, and each message names the request or notebook.</p>
    <ol>
      <li><strong>Slack:</strong> In Slack, add the Incoming Webhooks app to a channel, then copy its Webhook URL (the address that lets Factory post messages to that channel). It starts with https://hooks.slack.com/.</li>
      <li><strong>Discord:</strong> In Discord, open the channel's settings, choose Integrations, then Webhooks, create one and press Copy Webhook URL (the address that lets Factory post messages to that channel). It starts with https://discord.com/api/webhooks/.</li>
    </ol>
    <p className="phone-alerts-privacy">Keep the link private. Anyone who has it can post to that channel. Factory stores it encrypted and does not show it again.</p>
    <label htmlFor="chat-webhook-link">Slack or Discord link</label>
    <input ref={field} id="chat-webhook-link" name="url" type="text" inputMode="url" value={link} onChange={(event) => setLink(event.currentTarget.value)} maxLength={2048} placeholder="https://hooks.slack.com/services/…" autoComplete="off" spellCheck={false} aria-describedby="chat-webhook-hint" autoFocus/>
    <p className="muted phone-alerts-hint" id="chat-webhook-hint" aria-live="polite">{hint}</p>
    {problem && <p className="phone-alerts-failure" role="alert">{problem}</p>}
    <div className="phone-alerts-actions"><button type="submit" disabled={s.busy}>{s.busy ? 'Saving…' : 'Save and send a test'}</button><button className="secondary" type="button" disabled={s.busy} onClick={cancel}>Cancel</button></div>
  </form>;
}

// PhoneAlertsOwnServer is the operator's own ntfy server option, shown beside the one-tap
// button. It makes a random topic on that server and saves it, as the one-tap setup does.
export function PhoneAlertsOwnServer({ s }: { s: PhoneAlertsState }) {
  const [open, setOpen] = useState(false);
  const [server, setServer] = useState('');
  const [problem, setProblem] = useState('');
  const field = useRef<HTMLInputElement | null>(null);
  if (!open) return <button className="secondary" type="button" disabled={s.busy} onClick={() => setOpen(true)}>Use my own ntfy server</button>;
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const checked = ownServerBase(server);
    if (!checked.base) {
      setProblem(checked.problem || ownServerProblem);
      field.current?.focus();
      return;
    }
    setProblem('');
    void s.oneTap(checked.base);
  }
  return <form className="phone-alerts-form phone-alerts-own" onSubmit={submit} aria-labelledby="own-ntfy-title">
    <h3 id="own-ntfy-title">Use my own ntfy server</h3>
    <p>Your own ntfy server is one you or your IT team run, instead of the public ntfy.sh service. Most people do not need one.</p>
    <p className="phone-alerts-privacy">Messages go through your server, not ntfy.sh. Anyone who knows the link can read the messages.</p>
    <label htmlFor="own-ntfy-server">Server address</label>
    <input ref={field} id="own-ntfy-server" name="server" type="text" inputMode="url" value={server} onChange={(event) => setServer(event.currentTarget.value)} placeholder="https://ntfy.example.com" autoComplete="off" spellCheck={false} maxLength={512} autoFocus/>
    {problem && <p className="phone-alerts-failure" role="alert">{problem}</p>}
    <div className="phone-alerts-actions"><button type="submit" disabled={s.busy}>{s.busy ? 'Saving…' : 'Save and send a test'}</button><button className="secondary" type="button" disabled={s.busy} onClick={() => { setOpen(false); setProblem(''); }}>Cancel</button></div>
  </form>;
}

// ownServerPrivacy names the operator's own ntfy server by its name. A bare IP address means
// nothing to a person reading on a phone, so it is described as a server on their network
// instead. A private or local address also needs the phone on the same network, so that
// sentence is added for it.
function ownServerPrivacy(host: string) {
  let name = host;
  try {
    name = new URL(`http://${host}`).hostname;
  } catch {
    // Keep the address as written; the private check then works on that text.
  }
  const numeric = /^\d{1,3}(\.\d{1,3}){3}$/.test(name) || name.includes(':');
  const line = numeric ? 'Messages go through your own ntfy server on your network, not the public ntfy.sh service. Keep the link private.'
    : `Messages go through your own ntfy server (${host}), not the public ntfy.sh service. Keep the link private.`;
  return isPrivateHost(name) ? `${line} Your phone must be on the same network as this server, or reach it another way, to get alerts.` : line;
}

// PhoneAlertsSaved is the saved panel, shown inside the phone card once a link is set.
// The privacy line follows the host that was saved, so it never names ntfy.sh for another server.
export function PhoneAlertsSaved({ s }: { s: PhoneAlertsState }) {
  const { status, busy, act, begin, turnOff, note, error, savedPanel } = s;
  if (!status?.configured) return null;
  const host = (status.host || '').toLowerCase().replace(/\.$/, '');
  const privacy = status.service === 'ntfy' && host === 'ntfy.sh' ? 'Alerts reach your phone anywhere it has internet. They go through the free public ntfy.sh service, so only someone with this link can read them, and they never name your request or notebook: they only say that work finished or needs your answer. For alerts that name the request, choose Change link and paste a Slack or Discord link.'
    : status.service === 'ntfy' && host ? ownServerPrivacy(host)
    : status.service === 'slack' ? 'Messages go through Slack. Keep the link private.'
    : status.service === 'discord' ? 'Messages go through Discord. Keep the link private.'
    : '';
  return <div className="phone-alerts phone-alerts-saved" ref={savedPanel} tabIndex={-1}>
    <p>Phone alerts are on: when one of your requests finishes, Factory sends a message to your phone or chat app, even when no Factory tab is open.</p>
    <div className="phone-alerts-links">
      <button type="button" disabled={busy} onClick={() => void act({ action: 'test' }, () => 'A test alert was sent. Check your phone or chat.', 'The test alert was not sent: ')}>Send a test</button>
      <button className="secondary" type="button" disabled={busy} onClick={begin}>Change link</button>
      <button className="secondary phone-alerts-off" type="button" disabled={busy} onClick={() => void turnOff()}>Turn off</button>
    </div>
    {privacy && <p className={`phone-alerts-privacy${status.service === 'ntfy' && host === 'ntfy.sh' ? ' calm' : ''}`}>{privacy}</p>}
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
      <p className="phone-alerts-privacy"><strong>Keep the link private.</strong> Anyone who knows it can read the messages, and each message includes the request's title, except on ntfy.sh, where messages only say that work finished or needs your answer. Factory stores the link encrypted and does not show it again.</p>
      <label htmlFor="phone-alert-link">Alert link</label>
      <input ref={field} id="phone-alert-link" name="url" type="url" required maxLength={2048} placeholder="https://ntfy.sh/your-topic-name" autoComplete="off" spellCheck={false}/>
      <p className="muted phone-alerts-hint">Your team uses Slack or Discord? Paste the link the chat gives you for incoming messages (Slack and Discord call it a "webhook" link) instead.</p>
      <div className="phone-alerts-actions"><button type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save and send a test'}</button><button className="secondary" type="button" disabled={busy} onClick={cancel}>Cancel</button></div>
    </form>
    {!status.configured && note && <p className="phone-alerts-note" role="status">{note}</p>}
    {!status.configured && error && <p className="phone-alerts-failure" role="alert">{error}</p>}
  </div>;
}
