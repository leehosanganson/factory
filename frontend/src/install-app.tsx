import { Icon } from './icons';
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { addsToHomeScreen, openedAsApp } from './alerts';
import { useLayer } from './layer';

// InstallOffer is the beforeinstallprompt event a browser fires when it can install
// Factory. TypeScript's DOM types do not include it.
type InstallOffer = Event & { prompt: () => Promise<unknown>; userChoice: Promise<{ outcome: 'accepted' | 'dismissed' }> };

// The browser can fire its offer before the page has drawn, so it is kept from the
// moment this module loads, and the controls drawn later read it from here.
let offer: InstallOffer | null = null;
const listeners = new Set<() => void>();

function setOffer(next: InstallOffer | null) {
  offer = next;
  for (const listener of listeners) listener();
}

window.addEventListener('beforeinstallprompt', (event) => {
  // Factory shows its own control instead of the browser's install banner.
  event.preventDefault();
  setOffer(event as InstallOffer);
});
window.addEventListener('appinstalled', () => setOffer(null));

// The service worker shows a "can't reach Factory" page when the server cannot be
// reached, so it is registered on every visit, not only when notifications are
// turned on. Browsers allow it only on a secure page.
if (window.isSecureContext && 'serviceWorker' in navigator) {
  window.addEventListener('load', () => { navigator.serviceWorker.register('/ui/sw.js', { scope: '/ui/' }).catch(() => {}); });
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

const homeScreenLine = 'To install, tap Share, then Add to Home Screen.';

// InstallApp offers to install Factory where the browser can, and on an iPhone or
// iPad says how to add it to the Home Screen. It shows nothing in the installed app.
// The sign-in screen shows the line itself; the signed-in sidebar keeps it behind
// the "Install app" label so the bar stays short.
export function InstallApp({ place }: { place: 'sign-in' | 'sidebar' }) {
  const current = useSyncExternalStore(subscribe, () => offer);
  const [asking, setAsking] = useState(false);
  if (openedAsApp()) return null;
  if (current) {
    const install = async () => {
      setAsking(true);
      try {
        await current.prompt();
        await current.userChoice;
      } catch {
        // An offer that was already used cannot ask again.
      } finally {
        setAsking(false);
        // Each offer asks once; the browser sends a new one if it may ask again.
        if (offer === current) setOffer(null);
      }
    };
    return <button className={place === 'sidebar' ? 'quiet install-app' : 'secondary install-app'} type="button" disabled={asking} onClick={() => void install()}>{place === 'sidebar' ? <><Icon name="download" />Install app</> : 'Install Factory'}</button>;
  }
  if (!addsToHomeScreen()) return null;
  if (place === 'sign-in') return <p className="install-app-line muted">{homeScreenLine}</p>;
  return <HomeScreenMenu />;
}

// HomeScreenMenu keeps the Home Screen line above "Install app" in the sidebar. It is a
// non-modal layer: "Got it" and Escape close it and return focus to the label (Escape closes only
// this line, never the menu drawer around it); a tap elsewhere closes it and leaves focus where the
// person tapped.
function HomeScreenMenu() {
  const menu = useRef<HTMLDetailsElement>(null);
  const summary = useRef<HTMLElement>(null);
  const [open, setOpen] = useState(false);
  const close = (refocus: boolean) => {
    if (menu.current) menu.current.open = false;
    setOpen(false);
    if (refocus) summary.current?.focus();
  };
  useLayer(menu, open, { close: () => close(true), initialFocus: 'none', returnFocus: () => summary.current });
  useEffect(() => {
    if (!open) return;
    const onPointer = (event: PointerEvent) => {
      if (!menu.current || menu.current.contains(event.target as Node)) return;
      menu.current.open = false;
      setOpen(false);
    };
    document.addEventListener('pointerdown', onPointer);
    return () => document.removeEventListener('pointerdown', onPointer);
  }, [open]);
  // The click registers the layer at once; the toggle event that follows is late, and keeps state in step.
  return <details ref={menu} className="install-app-menu" onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary ref={summary} onClick={() => setOpen(!menu.current?.open)}><Icon name="download" />Install app</summary>
    <div className="install-app-pop">
      <p>{homeScreenLine}</p>
      <button className="secondary" type="button" onClick={() => close(true)}>Got it</button>
    </div>
  </details>;
}
