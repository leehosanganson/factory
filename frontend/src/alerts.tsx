import { ListError } from './page';
import { useEffect, useRef, useState } from 'react';
import { Icon, IconButton } from './icons';
import { isAppleDevice, isHandheld, phoneWay } from './phone-address';
import { PhoneAlertsChoices, PhoneAlertsSaved, PhoneAlertsSetup, PhoneAlertsSetupCode, usePhoneAlerts } from './phone-alerts';
import { QrCode } from './qr-code';
import { threadLabel, type Thread } from './thread-card';
import { answerPending, requestStatus } from './status';
import { useAnnounce } from './announcer';

const storageKey = 'factory.alerts';
const baseTitle = document.title;
const tabChoices = { needs_you: 'Needs you', review: 'Ready to review', failed: 'Failed' };
const tabKey = 'factory.alerts.tab-muted';
function mutedInTab() {
  try { return localStorage.getItem(tabKey)?.split(',').filter(Boolean) ?? []; } catch { return []; }
}
// Statuses that mean the person should come back and look.
const alertWords: Record<string, { title: string; body: string }> = {
  review: { title: 'is ready to review', body: 'Check the result before you use it.' },
  failed: { title: 'failed', body: 'Open Factory to see what went wrong.' },
  needs_you: { title: 'needs your attention', body: 'Open Factory to see what it needs.' },
  // The question itself is never shown in an alert; the person reads it in Factory.
  needs_answer: { title: 'needs your answer', body: 'Open Factory to read the question and reply.' },
};

type Permission = NotificationPermission | 'unsupported';

function permission(): Permission {
  return 'Notification' in window ? window.Notification.permission : 'unsupported';
}

function storedOn() {
  try { return window.localStorage.getItem(storageKey) === 'on'; } catch { return false; }
}

// Push lets the browser show a notification while no Factory tab is open.
type Push = 'unsupported' | 'off' | 'on' | 'failed';
const pushApi = '/ui/api/v1/browser-push';

function pushSupported() {
  return window.isSecureContext && 'serviceWorker' in navigator && 'PushManager' in window;
}

// iPhone and iPad offer notifications only to sites added to the Home Screen.
function appleDevice() {
  return isAppleDevice(navigator.userAgent, navigator.platform, navigator.maxTouchPoints);
}

// openedAsApp is Factory opened as an installed app: from the Home Screen on an
// iPhone or iPad, or in its own window elsewhere.
export function openedAsApp() {
  return Boolean((navigator as Navigator & { standalone?: boolean }).standalone) || window.matchMedia('(display-mode: standalone)').matches;
}

// addsToHomeScreen is an iPhone or iPad tab: it has no install prompt, so Factory is
// added from the Share menu instead.
export function addsToHomeScreen() {
  return appleDevice() && !openedAsApp();
}

export function needsHomeScreen() {
  return addsToHomeScreen() && !pushSupported();
}

// A phone or tablet is the device the person is holding, so it needs one card, not a card about a phone.
function handheld() {
  return isHandheld(navigator.userAgent, navigator.platform, navigator.maxTouchPoints);
}

function keyBytes(key: string) {
  const padded = (key + '='.repeat((4 - key.length % 4) % 4)).replace(/-/g, '+').replace(/_/g, '/');
  return Uint8Array.from(atob(padded), (c) => c.charCodeAt(0));
}

function sameKey(subscription: PushSubscription, key: Uint8Array) {
  const current = subscription.options.applicationServerKey;
  if (!current) return false;
  const bytes = new Uint8Array(current);
  return bytes.length === key.length && bytes.every((value, i) => value === key[i]);
}

async function pushCall(csrf: string, body?: Record<string, unknown>) {
  const response = await fetch(pushApi, body ? { method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body) } : { credentials: 'same-origin', cache: 'no-store' });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data?.error?.message || `Request failed (${response.status}).`);
  return data as { available?: boolean; public_key?: string };
}

// activeRegistration registers the service worker and waits until it runs.
// It does not use navigator.serviceWorker.ready, which never settles on a
// page outside /ui/, such as the dashboard served at /.
async function activeRegistration() {
  const registration = await navigator.serviceWorker.register('/ui/sw.js', { scope: '/ui/' });
  const pending = registration.installing || registration.waiting;
  if (!registration.active && pending) {
    await new Promise<void>((resolve) => {
      const check = () => { if (pending.state === 'activated') resolve(); };
      pending.addEventListener('statechange', check);
      check();
    });
  }
  return registration;
}

// subscribePush registers Factory's service worker and gives the server this
// browser's push address. Doing it again is safe: the server keeps its place.
async function subscribePush(csrf: string) {
  const status = await pushCall(csrf);
  if (!status.available || !status.public_key) return false;
  const key = keyBytes(status.public_key);
  const registration = await activeRegistration();
  let subscription = await registration.pushManager.getSubscription();
  if (subscription && !sameKey(subscription, key)) {
    await subscription.unsubscribe();
    subscription = null;
  }
  subscription ??= await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  await pushCall(csrf, { action: 'subscribe', subscription: subscription.toJSON(), origin: window.location.origin });
  return true;
}

async function currentSubscription() {
  const registration = await navigator.serviceWorker.getRegistration('/ui/');
  return registration ? registration.pushManager.getSubscription() : null;
}

export type DoneAlerts = ReturnType<typeof useDoneAlerts>;

// useDoneAlerts tells the person when a request needs attention or review.
// The tab title counts unseen changes while the page is hidden, and a browser
// notification is shown when the person turned alerts on and the browser allows them.
export function useDoneAlerts(threads: Thread[], onOpen: (id: string) => void, csrf: string) {
  const [enabled, setEnabled] = useState(storedOn);
  const [muted, setMuted] = useState(mutedInTab);
  function toggleTabAlert(key: string) {
    const next = muted.includes(key) ? muted.filter(value => value !== key) : [...muted, key];
    setMuted(next);
    try { localStorage.setItem(tabKey, next.join(',')); } catch { /* Use this tab only. */ }
  }
  const [allowed, setAllowed] = useState<Permission>(permission);
  const [push, setPush] = useState<Push>(() => pushSupported() ? 'off' : 'unsupported');
  const [pushNote, setPushNote] = useState('');
  const seen = useRef<Map<string, string> | null>(null);
  const unseen = useRef(0);
  const open = useRef(onOpen);
  open.current = onOpen;

  useEffect(() => {
    const clear = () => { if (!document.hidden) { unseen.current = 0; document.title = baseTitle; } };
    document.addEventListener('visibilitychange', clear);
    window.addEventListener('focus', clear);
    return () => { document.removeEventListener('visibilitychange', clear); window.removeEventListener('focus', clear); document.title = baseTitle; };
  }, []);

  async function startPush() {
    if (!pushSupported() || !csrf) return;
    try {
      setPush(await subscribePush(csrf) ? 'on' : 'unsupported');
      setPushNote('');
    } catch (failure) {
      setPush('failed');
      setPushNote((failure as Error).message);
    }
  }

  // A browser that turned alerts on earlier renews its push address on each
  // visit, so the server still has it after a restart or a key change.
  useEffect(() => {
    if (enabled && permission() === 'granted') void startPush();
    // Renews once per visit (and per sign-in); turning alerts on starts push from its own handler.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [csrf]);

  useEffect(() => {
    const previous = seen.current;
    const next = new Map(threads.map((thread) => [thread.id, requestStatus(thread).key]));
    seen.current = next;
    // The first list only records where things stand; nothing has changed yet.
    if (!previous) return;
    for (const thread of threads) {
      const before = previous.get(thread.id);
      const key = next.get(thread.id)!;
      const words = alertWords[answerPending(thread) ? 'needs_answer' : key];
      // Only the requests this person created or is assigned; others' requests are not theirs to follow.
      if (!thread.mine || !before || before === key || !words || muted.includes(key)) continue;
      if (document.hidden) {
        unseen.current += 1;
        document.title = `(${unseen.current}) ${baseTitle}`;
      }
      // Push follows run-based notices (jobs/notifications.go), including failed runs with status done.
      const sentByPush = thread.status === 'done' || thread.status === 'needs_answer';
      if (enabled && permission() === 'granted' && document.hidden && !(push === 'on' && sentByPush)) {
        // Some browsers allow notifications only from a service worker and throw here; the page must keep working.
        try {
          const note = new window.Notification(`"${threadLabel(thread)}" ${words.title}`, { body: words.body, tag: thread.id });
          note.onclick = () => { window.focus(); open.current(thread.id); note.close(); };
        } catch { /* the tab title still shows the change */ }
      }
    }
  }, [threads, enabled, push, muted]);

  async function turnOn() {
    if (!('Notification' in window)) return;
    const result = window.Notification.permission === 'default' ? await window.Notification.requestPermission() : window.Notification.permission;
    setAllowed(result);
    if (result !== 'granted') return;
    try { window.localStorage.setItem(storageKey, 'on'); } catch { /* the setting lasts for this page only */ }
    setEnabled(true);
    await startPush();
  }

  async function turnOff() {
    try { window.localStorage.removeItem(storageKey); } catch { /* nothing stored */ }
    setEnabled(false);
    setPushNote('');
    if (push === 'unsupported') return;
    setPush('off');
    // The browser drops its push address first, so nothing more arrives even
    // when the server cannot be told. The server forgets an address that the
    // push service reports as gone the next time it sends.
    let subscription: PushSubscription | null = null;
    try {
      subscription = await currentSubscription();
      if (!subscription) return;
      await subscription.unsubscribe();
    } catch { /* the address is already gone */ }
    if (!subscription) return;
    try { await pushCall(csrf, { action: 'unsubscribe', endpoint: subscription.endpoint }); } catch { /* see above */ }
  }

  async function sendTest() {
    setPushNote('');
    try {
      const subscription = await currentSubscription();
      if (!subscription) throw new Error('Turn notifications off, then on again.');
      await pushCall(csrf, { action: 'test', endpoint: subscription.endpoint });
      setPushNote('A test notification was sent to this browser.');
    } catch (failure) {
      setPushNote(`The test notification was not sent: ${(failure as Error).message}`);
    }
  }

  const browserStatus = !window.isSecureContext ? 'Needs a secure address' : allowed === 'denied' ? 'Blocked by this browser'
    : allowed === 'unsupported' ? 'Not supported in this browser'
    : enabled && allowed === 'granted' ? 'On in this browser' : 'Off in this browser';
  return { browserStatus, muted, toggleTabAlert, enabled: enabled && allowed === 'granted', allowed, push, pushNote, turnOn, turnOff, sendTest };
}

const homeScreenHint = 'On iPhone or iPad, add Factory to your Home Screen first: tap Share, then Add to Home Screen. Open Factory from there and turn notifications on.';
const phoneHelpUrl = 'https://github.com/leehosanganson/factory/blob/main/docs/features/rest-web-ui.md#notifications-on-your-phone';

function AlertsControl({ alerts }: { alerts: ReturnType<typeof useDoneAlerts> }) {
  useAnnounce(alerts.enabled && alerts.push === 'on' && alerts.pushNote);
  useAnnounce(alerts.enabled && alerts.push === 'failed' && `Notifications when Factory is closed could not be turned on: ${alerts.pushNote}`, 'assertive');
  // The callers say why an unsupported browser cannot show notifications, so there is no control to show.
  if (alerts.allowed === 'unsupported') return null;
  if (alerts.enabled && alerts.push === 'on') return <section className="alerts-control alerts-panel" aria-label="Notifications">
    <strong className="alerts-title">Notifications</strong>
    <p>Notifications are on for this browser: you get one when a ticket finishes, even when Factory is closed.</p>
    <div className="alerts-actions"><button className="secondary" type="button" onClick={() => void alerts.sendTest()}>Send a test</button></div>
    {alerts.pushNote && <p className="alerts-note muted" data-message="note">{alerts.pushNote}</p>}
  </section>;
  if (alerts.enabled) return <section className="alerts-control alerts-panel" aria-label="Notifications">
    <strong className="alerts-title">Notifications</strong>
    <p>You will get a notification when a ticket finishes or needs you, while Factory is open in a tab.{needsHomeScreen() ? ` ${homeScreenHint}` : ''}</p>
    {alerts.push === 'failed' && <p className="alerts-note phone-alerts-failure" data-message="error">Notifications when Factory is closed could not be turned on: {alerts.pushNote}</p>}
  </section>;
  if (alerts.allowed === 'denied') return <p className="alerts-control">Allow notifications for this site in your browser's settings.</p>;
  return null;
}

// Each line names what stops a phone from getting notifications, so the person
// changes the address, the browser, or the Home Screen step, and not something else.
const localLine = 'This address only works on this computer, so a phone cannot reach it for notifications.';
const insecureLine = "This page isn't a secure address, so your phone can't show notifications from it.";
const insecureComputerLine = "This page isn't a secure address, so this browser can't show notifications from it.";
const noPushLine = "This browser can't show notifications.";

type Phone = ReturnType<typeof usePhoneAlerts>;

// phoneOptions says how to reach a phone with the address this page has. The phone
// app is named only where the person can set one up: operators, not members.
function phoneOptions(operator: boolean) {
  return operator
    ? 'To get them on your phone, open Factory at a secure address (starting with https://), or use a phone app instead.'
    : 'To get them on your phone, open Factory at a secure address (starting with https://).';
}

// computerChoice is this computer's browser control. A browser that has the
// Notification API but no push still shows alerts while this tab is open, so it
// keeps the control and says so.
function computerChoice(alerts: ReturnType<typeof useDoneAlerts>) {
  if (!window.isSecureContext) return <p>{insecureComputerLine}</p>;
  if (!('Notification' in window) || alerts.allowed === 'unsupported') return <p>{noPushLine}</p>;
  if (!pushSupported()) return <>
    <AlertsControl alerts={alerts}/>
    <p className="muted">Alerts show only while this tab is open in this browser.</p>
  </>;
  return <AlertsControl alerts={alerts}/>;
}

// handheldBody is the content of the one card on a phone or tablet. It uses the
// same states as the phone card, so the reason shown is the one that applies.
function handheldBody(alerts: ReturnType<typeof useDoneAlerts>) {
  const apple = addsToHomeScreen();
  const way = phoneWay(window.location.hostname, window.isSecureContext, pushSupported(), apple);
  if (way === 'ready' || (way === 'no-push' && 'Notification' in window)) return computerChoice(alerts);
  const text = way === 'local' ? localLine : way === 'insecure' ? insecureLine : way === 'no-push' ? noPushLine : homeScreenHint;
  return <p>{text}</p>;
}

// PhoneChoice says how a phone gets notifications for the address this page was
// opened at. Once a phone link is saved, the card shows the saved panel instead.
function PhoneChoice({ s, operator }: { s: Phone; operator: boolean }) {
  const [copied, setCopied] = useState(false);
  const way = phoneWay(window.location.hostname, window.isSecureContext, pushSupported(), addsToHomeScreen());
  const address = `${window.location.origin}/ui/`;
  const help = <button className="secondary" type="button" onClick={() => { window.open(phoneHelpUrl, '_blank', 'noopener'); }}>How to set this up</button>;
  const actions = <div className="notify-actions">{help}</div>;

  if (s.linked) return <>{s.setupLink && <PhoneAlertsSetupCode s={s} link={s.setupLink}/>}<PhoneAlertsSaved s={s}/></>;
  if (way === 'local' && operator) return <>
    <PhoneAlertsChoices s={s}/>
    <div className="phone-alerts-other">
      <p><strong>Other ways</strong></p>
      <p>{localLine} {phoneOptions(operator)}</p>
      {actions}
    </div>
  </>;
  if (way === 'local') return <>
    <p>{localLine} {phoneOptions(operator)}</p>
    {actions}
  </>;
  if (way === 'insecure') return <>
    <p>{insecureLine} {phoneOptions(operator)}</p>
    {actions}
  </>;
  if (way === 'no-push') return <>
    <p>To get notifications on a phone, open Factory on that phone and use its browser{operator ? ', or use a phone app instead' : ''}.</p>
    {actions}
  </>;

  function copy() {
    void navigator.clipboard?.writeText(address).then(() => setCopied(true), () => { /* the address is on screen to copy by hand */ });
  }

  // The code holds only the page address, never a token: the phone signs in on its own.
  return <>
    <p>Scan this code with your phone's camera to open Factory. Sign in, open the Inbox and press its Notification settings button, then press <strong>Turn on</strong>.</p>
    <QrCode text={address} label="QR code that opens Factory on your phone"/>
    <p>Or open this address on your phone:</p>
    <div className="notify-address"><code>{address}</code><IconButton icon={copied ? 'check' : 'copy'} label={copied ? 'Copied' : 'Copy address'} onClick={copy} /></div>
    {actions}
  </>;
}

// phoneName names where a saved phone alert link sends messages, for the one-line status.
function phoneName(service?: string) {
  if (service === 'slack') return 'Slack';
  if (service === 'discord') return 'Discord';
  if (service === 'ntfy') return 'ntfy app';
  return 'your phone';
}

export function NotificationChoices({ alerts, csrf, operator }: { alerts: ReturnType<typeof useDoneAlerts>; csrf: string; operator: boolean }) {
  const s = usePhoneAlerts(csrf, operator);
  const [open, setOpen] = useState(false);
  const mobile = handheld();
  const way = phoneWay(window.location.hostname, window.isSecureContext, pushSupported(), addsToHomeScreen());
  const canToggle = window.isSecureContext && alerts.allowed !== 'unsupported' && alerts.allowed !== 'denied'
    && (!mobile || way === 'ready' || way === 'no-push');
  const phoneState = !s.checked ? 'Checking…' : s.status?.last_failure ? 'Last alert failed' : s.linked ? 'On · ' + phoneName(s.status?.service) : 'Off';
  const failure = s.failed ? 'Factory could not load phone alerts. Check your connection.' : '';
  useAnnounce(failure, 'assertive');
  return <div className="notify">
    {failure && <ListError message={failure} retry={s.retry}/>}
    <section className="notify-choice" aria-labelledby="notify-computer">
      <div className="notify-row">
        <Icon name="notifications"/><h2 id="notify-computer">{mobile ? 'Browser alerts' : 'On this device'}</h2>
        <span className="muted">{alerts.push === 'failed' ? 'Only while open' : alerts.browserStatus}</span>
        {canToggle && <button className="secondary" onClick={alerts.enabled ? alerts.turnOff : alerts.turnOn}>{alerts.enabled ? 'Turn off' : 'Turn on'}</button>}
      </div>
      {mobile ? handheldBody(alerts) : computerChoice(alerts)}
      <fieldset className="tab-alerts"><legend>Tab alerts</legend>
        {Object.entries(tabChoices).map(([key, label]) => <label key={key}>
          <input type="checkbox" checked={!alerts.muted.includes(key)} onChange={() => alerts.toggleTabAlert(key)}/>{label}
        </label>)}
      </fieldset>
    </section>
    {!failure && (!mobile || s.status?.available) && <section className="notify-choice" aria-labelledby="notify-phone">
      <div className="notify-row">
        <Icon name="send"/><h2 id="notify-phone">On your phone</h2><span className="muted">{phoneState}</span>
        <button className="secondary" aria-expanded={open} disabled={!s.checked} onClick={() => setOpen(!open)}>{open ? 'Hide' : s.linked ? 'Change' : 'Set up'}</button>
      </div>
      {open && <>
        {(!mobile || s.linked) && (!s.open || s.linked) && <PhoneChoice s={s} operator={operator}/>}
        {operator && <div className="notify-fallback"><PhoneAlertsSetup s={s}/></div>}
      </>}
    </section>}
  </div>;
}
