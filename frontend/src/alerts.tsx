import { useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { phoneWay } from './phone-address';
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
  return /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
}

function openedFromHomeScreen() {
  return Boolean((navigator as Navigator & { standalone?: boolean }).standalone);
}

export function needsHomeScreen() {
  return appleDevice() && !openedFromHomeScreen() && !pushSupported();
}

// A phone or tablet is the device the person is holding, so it needs one card, not a card about a phone.
function handheld() {
  return appleDevice() || /Android|Mobi/i.test(navigator.userAgent);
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
        const note = new window.Notification(`"${threadLabel(thread)}" ${words.title}`, { body: words.body, tag: thread.id });
        note.onclick = () => { window.focus(); open.current(thread.id); note.close(); };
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
  if (alerts.allowed === 'unsupported') return needsHomeScreen() ? <p className="alerts-control muted">{homeScreenHint}</p> : null;
  if (alerts.enabled && alerts.push === 'on') return <section className="alerts-control alerts-panel" aria-label="Notifications">
    <strong className="alerts-title">Notifications</strong>
    <p className="muted">Notifications are on for this browser: you get one when a request finishes, even when Factory is closed.</p>
    <div className="alerts-actions"><button className="secondary" type="button" onClick={() => void alerts.sendTest()}>Send a test</button><button className="secondary alerts-off" type="button" onClick={() => void alerts.turnOff()}>Turn off</button></div>
    {alerts.pushNote && <p className="alerts-note muted" role="status">{alerts.pushNote}</p>}
  </section>;
  if (alerts.enabled) return <section className="alerts-control alerts-panel" aria-label="Notifications">
    <strong className="alerts-title">Notifications</strong>
    <p className="muted">You will get a notification when a request finishes or needs you, while Factory is open in a tab.{needsHomeScreen() ? ` ${homeScreenHint}` : ''}</p>
    <div className="alerts-actions"><button className="secondary alerts-off" type="button" onClick={() => void alerts.turnOff()}>Turn off</button></div>
    {alerts.push === 'failed' && <p className="alerts-note phone-alerts-failure" role="alert">Notifications when Factory is closed could not be turned on: {alerts.pushNote}</p>}
  </section>;
  // Explain a block only after the person asks, so the page does not open with a warning.
  if (alerts.allowed === 'denied' && alerts.asked) return <p className="alerts-control muted">This browser blocks notifications from Factory. To get them, allow notifications for this site in the browser's settings.</p>;
  return <p className="alerts-control"><button className="secondary" type="button" onClick={() => void alerts.turnOn()}>Notify me when work finishes</button></p>;
}

// PhoneChoice says how a phone gets notifications, given the address this page
// was opened at. The phone app fallback sits under it, inside the same card.
function PhoneChoice({ fallback }: { fallback: ReactNode }) {
  const [copied, setCopied] = useState(false);
  const apple = appleDevice() && !openedFromHomeScreen();
  const way = phoneWay(window.location.hostname, window.isSecureContext, pushSupported(), apple);
  const address = `${window.location.origin}/ui/`;
  const help = <a href={phoneHelpUrl} target="_blank" rel="noreferrer">How to set this up</a>;

  if (way === 'local') return <>
    <p className="muted">This address only works on this computer. To get notifications on your phone, open Factory from the phone at a secure address your phone trusts, or use a phone app instead. {help}</p>
    {fallback}
  </>;
  if (way === 'insecure') return <>
    <p className="muted">This address cannot send notifications to a phone. To get them on your phone, open Factory from the phone at a secure address your phone trusts, or use a phone app instead. {help}</p>
    {fallback}
  </>;
  if (way === 'no-push') return <>
    <p className="muted">This browser cannot show notifications from Factory, so it cannot turn them on here. To get them on a phone, open Factory on that phone and use the phone's browser, or use a phone app instead. {help}</p>
    {fallback}
  </>;

  function copy() {
    void navigator.clipboard?.writeText(address).then(() => setCopied(true), () => { /* the address is on screen to copy by hand */ });
  }

  return <>
    {apple && <p className="muted">{homeScreenHint}</p>}
    <p>Open this page on your phone, sign in, then press <strong>Notify me when work finishes</strong>.</p>
    <div className="notify-address"><code>{address}</code><button className="secondary notify-copy" type="button" onClick={copy}>{copied ? 'Copied' : 'Copy address'}</button></div>
    {fallback}
    <p className="muted notify-help">{help}</p>
  </>;
}

// computerChoice is this computer's browser control, shared by both layouts.
function computerChoice(alerts: ReturnType<typeof useDoneAlerts>) {
  if (alerts.allowed === 'unsupported' && !needsHomeScreen()) return <p className="muted">This browser does not support notifications from Factory.</p>;
  return <AlertsControl alerts={alerts}/>;
}

// NotificationChoices puts this computer's browser and the phone side by side.
// On a phone or tablet the person is already holding the phone, so there is one
// card for the browser control and, on iPhone and iPad, the Home Screen step.
export function NotificationChoices({ alerts, fallback }: { alerts: ReturnType<typeof useDoneAlerts>; fallback: ReactNode }) {
  if (handheld()) {
    const apple = appleDevice() && !openedFromHomeScreen();
    const needsStep = apple && !pushSupported() && alerts.allowed !== 'unsupported';
    return <div className="notify">
      <section className="notify-choice notify-solo" aria-labelledby="notify-phone-device">
        <h3 id="notify-phone-device">Notifications</h3>
        {computerChoice(alerts)}
        {needsStep && <p className="muted">{homeScreenHint}</p>}
        {fallback}
      </section>
    </div>;
  }
  return <div className="notify">
    <div className="notify-choices">
      <section className="notify-choice" aria-labelledby="notify-computer">
        <h3 id="notify-computer">On this computer</h3>
        {computerChoice(alerts)}
      </section>
      <section className="notify-choice" aria-labelledby="notify-phone">
        <h3 id="notify-phone">On your phone</h3>
        <PhoneChoice fallback={fallback}/>
      </section>
    </div>
  </div>;
}
