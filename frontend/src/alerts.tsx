import { useEffect, useRef, useState } from 'react';
import { isAppleDevice, isHandheld, phoneWay } from './phone-address';
import { PhoneAlertsChat, PhoneAlertsOwnServer, PhoneAlertsSaved, PhoneAlertsSetup, PhoneAlertsSetupCode, usePhoneAlerts } from './phone-alerts';
import { threadLabel } from './thread-board';
import type { Thread } from './thread-board';

const storageKey = 'factory.alerts';
const baseTitle = document.title;
// Statuses that mean the person should come back and look.
const alertWords: Record<string, { title: string; body: string }> = {
  done: { title: 'is finished', body: 'Check the result before you use it.' },
  need_attention: { title: 'needs your attention', body: 'Open Factory to see what it needs.' },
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

function openedFromHomeScreen() {
  return Boolean((navigator as Navigator & { standalone?: boolean }).standalone);
}

export function needsHomeScreen() {
  return appleDevice() && !openedFromHomeScreen() && !pushSupported();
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

// useDoneAlerts tells the person when a request moves to Finished or Needs attention.
// The tab title counts unseen changes while the page is hidden, and a browser
// notification is shown when the person turned alerts on and the browser allows them.
export function useDoneAlerts(threads: Thread[], onOpen: (id: string) => void, csrf: string) {
  const [enabled, setEnabled] = useState(storedOn);
  const [allowed, setAllowed] = useState<Permission>(permission);
  const [asked, setAsked] = useState(false);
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
  }, [csrf]);

  useEffect(() => {
    const previous = seen.current;
    const next = new Map(threads.map((thread) => [thread.id, thread.status]));
    seen.current = next;
    // The first list only records where things stand; nothing has changed yet.
    if (!previous) return;
    for (const thread of threads) {
      const before = previous.get(thread.id);
      const words = alertWords[thread.status];
      // Only the owner's own requests carry a title; others' requests are not theirs to follow.
      if (!thread.title || !before || before === thread.status || !words) continue;
      if (document.hidden) {
        unseen.current += 1;
        document.title = `(${unseen.current}) ${baseTitle}`;
      }
      // With push on, the Controller already sends these to this browser, so a local notification would duplicate them.
      const sentByPush = thread.status === 'done' || thread.status === 'needs_answer';
      if (enabled && permission() === 'granted' && document.hidden && !(push === 'on' && sentByPush)) {
        // Some browsers allow notifications only from a service worker and throw here; the page must keep working.
        try {
          const note = new window.Notification(`"${threadLabel(thread)}" ${words.title}`, { body: words.body, tag: thread.id });
          note.onclick = () => { window.focus(); open.current(thread.id); note.close(); };
        } catch { /* the tab title still shows the change */ }
      }
    }
  }, [threads, enabled, push]);

  async function turnOn() {
    if (!('Notification' in window)) return;
    const result = window.Notification.permission === 'default' ? await window.Notification.requestPermission() : window.Notification.permission;
    setAllowed(result);
    setAsked(true);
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

  return { enabled: enabled && allowed === 'granted', allowed, asked, push, pushNote, turnOn, turnOff, sendTest };
}

const homeScreenHint = 'On iPhone or iPad, add Factory to your Home Screen first: tap Share, then Add to Home Screen. Open Factory from there and turn notifications on.';
const phoneHelpUrl = 'https://github.com/leehosanganson/factory/blob/main/docs/features/rest-web-ui.md#notifications-on-your-phone';

export function AlertsControl({ alerts }: { alerts: ReturnType<typeof useDoneAlerts> }) {
  // The callers say why an unsupported browser cannot show notifications, so there is no control to show.
  if (alerts.allowed === 'unsupported') return null;
  if (alerts.enabled && alerts.push === 'on') return <section className="alerts-control alerts-panel" aria-label="Notifications">
    <strong className="alerts-title">Notifications</strong>
    <p>Notifications are on for this browser: you get one when a request finishes, even when Factory is closed.</p>
    <div className="alerts-actions"><button className="secondary" type="button" onClick={() => void alerts.sendTest()}>Send a test</button><button className="secondary alerts-off" type="button" onClick={() => void alerts.turnOff()}>Turn off</button></div>
    {alerts.pushNote && <p className="alerts-note muted" role="status">{alerts.pushNote}</p>}
  </section>;
  if (alerts.enabled) return <section className="alerts-control alerts-panel" aria-label="Notifications">
    <strong className="alerts-title">Notifications</strong>
    <p>You will get a notification when a request finishes or needs you, while Factory is open in a tab.{needsHomeScreen() ? ` ${homeScreenHint}` : ''}</p>
    <div className="alerts-actions"><button className="secondary alerts-off" type="button" onClick={() => void alerts.turnOff()}>Turn off</button></div>
    {alerts.push === 'failed' && <p className="alerts-note phone-alerts-failure" role="alert">Notifications when Factory is closed could not be turned on: {alerts.pushNote}</p>}
  </section>;
  // Explain a block only after the person asks, so the page does not open with a warning.
  if (alerts.allowed === 'denied' && alerts.asked) return <p className="alerts-control">This browser blocks notifications from Factory. To get them, allow notifications for this site in the browser's settings.</p>;
  return <p className="alerts-control"><button type="button" onClick={() => void alerts.turnOn()}>Notify me when work finishes</button></p>;
}

// Each line names what stops a phone from getting notifications, so the person
// changes the address, the browser, or the Home Screen step, and not something else.
const localLine = 'This address only works on this computer, so a phone cannot reach it for notifications.';
const insecureLine = "This page isn't a secure address, so your phone can't show notifications from it.";
const insecureComputerLine = "This page isn't a secure address, so this browser can't show notifications from it.";
const noPushLine = "This browser can't show notifications.";

type Phone = ReturnType<typeof usePhoneAlerts>;

// phoneOptions says how to reach a phone with the address this page has. The phone
// app is named only where the person can set one up: operators, not teammates.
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
function handheldBody(alerts: ReturnType<typeof useDoneAlerts>, s: Phone) {
  const apple = appleDevice() && !openedFromHomeScreen();
  const way = phoneWay(window.location.hostname, window.isSecureContext, pushSupported(), apple);
  const saved = s.linked ? <PhoneAlertsSaved s={s}/> : null;
  if (way === 'ready' || (way === 'no-push' && 'Notification' in window)) return <>{computerChoice(alerts)}{saved}</>;
  if (saved) return saved;
  const text = way === 'local' ? localLine : way === 'insecure' ? insecureLine : way === 'no-push' ? noPushLine : homeScreenHint;
  return <p>{text}</p>;
}

// PhoneChoice says how a phone gets notifications for the address this page was
// opened at. Once a phone link is saved, the card shows the saved panel instead.
function PhoneChoice({ s, operator }: { s: Phone; operator: boolean }) {
  const [copied, setCopied] = useState(false);
  const way = phoneWay(window.location.hostname, window.isSecureContext, pushSupported(), appleDevice() && !openedFromHomeScreen());
  const address = `${window.location.origin}/ui/`;
  const help = <button className="secondary" type="button" onClick={() => { window.open(phoneHelpUrl, '_blank', 'noopener'); }}>How to set this up</button>;
  const actions = <div className="notify-actions">{help}</div>;

  if (s.linked) return <>{s.setupLink && <PhoneAlertsSetupCode s={s} link={s.setupLink}/>}<PhoneAlertsSaved s={s}/></>;
  if (way === 'local' && operator) return <>
    <p>Get alerts on your phone in one step. Factory makes a private alert link, saves it, and shows a code to scan with the free ntfy app.</p>
    <p className="phone-alerts-privacy calm">Alerts reach your phone anywhere it has internet. They go through the free public ntfy.sh service, so only someone with the link can read them, and they never name your request or notebook: they only say that work finished or needs your answer. For alerts that name the request, choose Use Slack or Discord.</p>
    <div className="notify-actions"><button type="button" disabled={s.busy} onClick={() => void s.oneTap()}>Get alerts on my phone</button><PhoneAlertsOwnServer s={s}/><PhoneAlertsChat s={s}/></div>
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

  return <>
    <p>Open this page on your phone, sign in, then press <strong>Notify me when work finishes</strong>.</p>
    <div className="notify-address"><code>{address}</code><button className="secondary notify-copy" type="button" onClick={copy}>{copied ? 'Copied' : 'Copy address'}</button></div>
    {actions}
  </>;
}

// NotificationChoices puts this computer's browser and the phone side by side, with
// the phone app setup in a full-width row below them, on phones and computers alike.
export function NotificationChoices({ alerts, csrf, operator }: { alerts: ReturnType<typeof useDoneAlerts>; csrf: string; operator: boolean }) {
  const s = usePhoneAlerts(csrf, operator);
  const row = operator ? <div className="notify-fallback"><PhoneAlertsSetup s={s}/></div> : null;
  if (handheld()) return <div className="notify">
    <section className="notify-choice notify-solo" aria-labelledby="notify-phone-device">
      <h3 id="notify-phone-device">Notifications</h3>
      {handheldBody(alerts, s)}
    </section>
    {row}
  </div>;
  return <div className="notify">
    <div className="notify-choices">
      <section className="notify-choice" aria-labelledby="notify-computer">
        <h3 id="notify-computer">On this computer</h3>
        {computerChoice(alerts)}
      </section>
      <section className="notify-choice" aria-labelledby="notify-phone">
        <h3 id="notify-phone">On your phone</h3>
        <PhoneChoice s={s} operator={operator}/>
      </section>
    </div>
    {row}
  </div>;
}
