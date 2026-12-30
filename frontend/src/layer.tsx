import { useCallback, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type ReactNode, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import { IconButton, type IconName } from './icons';
import { announce, placeAnnouncer } from './announcer';
import { enter, leave, pull } from './motion';

// Every sheet, dialog, menu and confirm opens through this layer stack, so keyboard and screen-reader
// users get the same rules everywhere:
// - A modal layer makes the rest of the page inert, keeps Tab inside, and puts focus in it when it opens.
// - Escape closes only the top layer. Closing returns focus to the control that opened the layer, or a
//   fallback when that control is gone; focus never falls to the page body.
// - A layer whose typed text is kept says "Draft kept" when it closes.
// - Letter shortcuts are off while a modal layer is open.
// - A layer whose CSS sets `--away` moves in and out; closing never waits for that (motion.ts).
type Layer = {
  element: RefObject<HTMLElement | null>;
  options: RefObject<LayerOptions>;
  opener: HTMLElement | null;
  modal: boolean;
  inerted: HTMLElement[];
};

export type LayerOptions = {
  close: () => void;
  // modal makes the rest of the page inert and keeps Tab inside. A non-modal layer (a menu, or the
  // docked review panel) leaves the page usable.
  modal?: boolean;
  // escapeAnywhere lets Escape close a non-modal layer from anywhere on the page except a text field
  // outside it; otherwise only while focus is inside it or on its opener.
  escapeAnywhere?: boolean;
  // initialFocus is where focus goes on open: 'field' (the first field, else the title), 'none' (stay on
  // the opener, as menus do), or an element to focus.
  initialFocus?: 'field' | 'none' | (() => HTMLElement | null | undefined);
  // returnFocus, when it finds an element, is used instead of the opener.
  returnFocus?: () => HTMLElement | null | undefined;
  // kept says whether typed text was kept when the layer closes, so the person hears "Draft kept".
  kept?: () => boolean;
  // leaveFocus, when it says true at close, leaves focus where the person put it, as after a click
  // outside a menu.
  leaveFocus?: () => boolean;
};

const layers: Layer[] = [];

const tabbable = 'a[href], button, input:not([type="hidden"]), select, textarea, summary, iframe, [contenteditable]:not([contenteditable="false"]), [tabindex]';
const fields = 'input:not([type="hidden"]):not([type="button"]):not([type="submit"]):not([type="checkbox"]):not([type="radio"]), textarea, select, [contenteditable]:not([contenteditable="false"])';

function shown(element: HTMLElement) {
  if (!element.getClientRects().length || element.closest('[inert]')) return false;
  // Safari before 17.4 has no checkVisibility.
  return 'checkVisibility' in element ? element.checkVisibility({ visibilityProperty: true }) : getComputedStyle(element).visibility === 'visible';
}

function focusable(root: HTMLElement) {
  return Array.from(root.querySelectorAll<HTMLElement>(tabbable)).filter((element) => element.tabIndex >= 0 && !(element as HTMLButtonElement).disabled && shown(element));
}

function titleOf(root: HTMLElement) {
  const id = root.getAttribute('aria-labelledby');
  return (id && document.getElementById(id)) || root.querySelector<HTMLElement>('h1, h2, h3');
}

function focusElement(element: HTMLElement) {
  if (element.tabIndex < 0 && !element.hasAttribute('tabindex')) element.setAttribute('tabindex', '-1');
  element.focus({ preventScroll: true });
}

function firstTarget(root: HTMLElement) {
  return Array.from(root.querySelectorAll<HTMLElement>(fields)).find((element) => !(element as HTMLInputElement).disabled && shown(element)) ?? titleOf(root) ?? root;
}

// The rest of the page becomes inert: every sibling of the layer and of each of its ancestors. Elements
// marked data-layer-keep, such as the announcer, stay reachable for screen readers.
function inertOutside(element: HTMLElement) {
  const changed: HTMLElement[] = [];
  for (let node: HTMLElement | null = element; node && node.parentElement; node = node.parentElement) {
    for (const sibling of Array.from(node.parentElement.children)) {
      if (sibling === node || !(sibling instanceof HTMLElement) || sibling.inert || sibling.hasAttribute('data-layer-keep') || sibling instanceof HTMLScriptElement) continue;
      sibling.inert = true;
      changed.push(sibling);
    }
    if (node.parentElement === document.body) break;
  }
  return changed;
}

function isTyping(target: EventTarget | null) {
  return target instanceof HTMLElement && (target.isContentEditable || target.matches('input, textarea, select'));
}

// carrying says that a hand holds something inside a layer. Escape then puts that back and leaves the layer open.
let putBack: (() => void) | undefined;
export function carrying(cancel?: () => void) {
  putBack = cancel;
}

function onKeyDown(event: KeyboardEvent) {
  if (putBack && event.key === 'Escape') {
    event.preventDefault();
    event.stopPropagation();
    putBack();
    return;
  }
  if (!layers.length) return;
  if (event.key === 'Escape' && !event.isComposing && !event.defaultPrevented) {
    const active = document.activeElement;
    for (let index = layers.length - 1; index >= 0; index--) {
      const layer = layers[index];
      const element = layer.element.current;
      const inside = !active || active === document.body || active === layer.opener || !!element?.contains(active);
      const anywhere = layer.options.current.escapeAnywhere && !isTyping(active);
      if (layer.modal || anywhere || inside) {
        event.preventDefault();
        event.stopPropagation();
        layer.options.current.close();
        return;
      }
    }
    return;
  }
  if (event.key !== 'Tab') return;
  const element = [...layers].reverse().find((layer) => layer.modal)?.element.current;
  if (!element) return;
  const items = focusable(element);
  const active = document.activeElement as HTMLElement | null;
  if (!items.length) {
    event.preventDefault();
    focusElement(element);
    return;
  }
  const first = items[0];
  const last = items[items.length - 1];
  const outside = !active || !element.contains(active);
  if (event.shiftKey && (outside || active === first || active === element || !items.includes(active!) && active === titleOf(element))) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && (outside || active === last)) {
    event.preventDefault();
    first.focus();
  }
}

if (typeof window !== 'undefined') window.addEventListener('keydown', onKeyDown, true);

// speakOnTop puts the announcer where screen readers can hear it now.
function speakOnTop() {
  const dialog = [...layers].reverse().find(({ element }) => element.current instanceof HTMLDialogElement && element.current.open)?.element.current;
  placeAnnouncer(dialog ?? document.body);
}

export const layerOpen = () => layers.length > 0;
export const modalOpen = () => layers.some((layer) => layer.modal);

function initialTarget(node: HTMLElement, start: LayerOptions['initialFocus']) {
  if (start === 'none') return firstTarget(node);
  return (start && start !== 'field' ? start() : null) ?? firstTarget(node);
}

// useLayer registers element as a layer while open is true. Pass the same options object shape each
// render; the latest close and kept callbacks are used.
export function useLayer(element: RefObject<HTMLElement | null>, open: boolean, options: LayerOptions) {
  const latest = useRef(options);
  useLayoutEffect(() => {
    latest.current = options;
  });
  const entry = useRef<Layer | null>(null);
  const modal = !!options.modal;

  useLayoutEffect(() => {
    const node = element.current;
    if (!open || !node) return;
    const active = document.activeElement;
    const layer: Layer = { element, options: latest, opener: active instanceof HTMLElement && active !== document.body ? active : null, modal: false, inerted: [] };
    layers.push(layer);
    entry.current = layer;
    if (node instanceof HTMLDialogElement) {
      if (!node.open) node.showModal();
      speakOnTop();
    }
    const parent = node.parentElement;
    enter(node);
    if (latest.current.initialFocus !== 'none') focusElement(initialTarget(node, latest.current.initialFocus));
    return () => {
      const index = layers.indexOf(layer);
      if (index >= 0) layers.splice(index, 1);
      // Before leave, whose copy of the dialog must not hold the regions a second time.
      if (node instanceof HTMLDialogElement) speakOnTop();
      entry.current = null;
      for (const sibling of layer.inerted) sibling.inert = false;
      layer.inerted = [];
      const kept = latest.current.kept?.() ?? false;
      const active = document.activeElement as HTMLElement | null;
      const lost = !active || active === document.body || !active.isConnected || node.contains(active);
      leave(node, parent);
      if (node instanceof HTMLDialogElement && node.open) node.close();
      if (kept) announce('Draft kept');
      const restore = () => {
        const usable = (candidate: HTMLElement | null | undefined): candidate is HTMLElement => !!candidate && candidate.isConnected && !node.contains(candidate) && shown(candidate);
        const parent = layers[layers.length - 1]?.element.current;
        const target = [latest.current.returnFocus?.(), layer.opener, parent && firstTarget(parent), document.querySelector<HTMLElement>('main h1'), document.querySelector<HTMLElement>('h1')].find(usable);
        if (target) focusElement(target);
      };
      if (latest.current.leaveFocus?.()) return;
      if (lost) restore();
      // A layer removed with the control that held focus leaves focus on the body once React removes it.
      queueMicrotask(() => {
        const now = document.activeElement;
        if (!now || now === document.body || !now.isConnected) restore();
      });
    };
  // The layer is opened and closed only by open; element is a stable ref.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useLayoutEffect(() => {
    const layer = entry.current;
    const node = element.current;
    if (!open || !layer || !node) return;
    layer.modal = modal;
    if (modal) {
      layer.inerted = inertOutside(node);
      // A layer that turns modal while open, such as the review when the window narrows, takes focus
      // from the page it just made inert.
      const active = document.activeElement;
      if (!active || !node.contains(active)) focusElement(initialTarget(node, latest.current.initialFocus));
    }
    return () => {
      for (const sibling of layer.inerted) sibling.inert = false;
      layer.inerted = [];
      layer.modal = false;
    };
  }, [open, modal, element]);
}

export function useOutsidePointer(wrapper: RefObject<HTMLElement | null>, open: boolean, close: () => void) {
  useEffect(() => {
    if (!open) return;
    function outside(event: PointerEvent) {
      if (!wrapper.current?.contains(event.target as Node)) close();
    }
    document.addEventListener('pointerdown', outside, true);
    return () => document.removeEventListener('pointerdown', outside, true);
  }, [wrapper, open, close]);
}

// useShortcut runs action when the single letter key is pressed, except in modal layers other than within,
// while focus is in a text field, or with a modifier key held.
export function useShortcut(key: string, action: () => void, within?: string) {
  const latest = useRef(action);
  useLayoutEffect(() => {
    latest.current = action;
  });
  useEffect(() => {
    function onKey(event: KeyboardEvent) {
      if (event.key.toLowerCase() !== key || event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey || event.isComposing || event.repeat) return;
      if (modalOpen() && !(within && layers.at(-1)?.element.current?.matches(within))) return;
      if (isTyping(event.target) || isTyping(document.activeElement)) return;
      event.preventDefault();
      latest.current();
    }
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [key, within]);
}

// Sheet is a modal dialog: the composer, the phone menu and confirms. Escape, the backdrop and Cancel
// close it through onClose.
export function Sheet({ open, onClose, className, label, labelledBy, describedBy, id, initialFocus, returnFocus, kept, children }: {
  open: boolean;
  onClose: () => void;
  className?: string;
  label?: string;
  labelledBy?: string;
  describedBy?: string;
  id?: string;
  initialFocus?: LayerOptions['initialFocus'];
  returnFocus?: LayerOptions['returnFocus'];
  kept?: () => boolean;
  children: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const shouldBeOpen = useRef(open);
  useLayoutEffect(() => {
    shouldBeOpen.current = open;
  });
  useLayer(dialog, open, { close: onClose, modal: true, initialFocus, returnFocus, kept });
  return <dialog id={id} ref={dialog} className={className} aria-modal="true" aria-label={label} aria-labelledby={labelledBy} aria-describedby={describedBy}
    onCancel={(event) => {
      event.preventDefault();
      onClose();
    }}
    onClose={(event) => {
      // A queued close event can arrive after this same dialog has opened again.
      if (!open || event.currentTarget.open) return;
      onClose();
      // The Back button of a phone can close a dialog without asking. When onClose kept it, show it again,
      // because the page behind it is still inert.
      requestAnimationFrame(() => {
        if (shouldBeOpen.current && dialog.current?.isConnected && !dialog.current.open) dialog.current.showModal();
      });
    }}
    onClick={(event) => {
      if (event.target !== event.currentTarget) return;
      const box = event.currentTarget.getBoundingClientRect();
      const outside = event.clientX < box.left || event.clientX > box.right || event.clientY < box.top || event.clientY > box.bottom;
      if (outside) onClose();
    }}>
    {/* On a phone a bottom sheet has a handle at its top edge: pulled down, the sheet follows and closes. */}
    <span className="sheet-handle" aria-hidden="true" onPointerDown={(event) => pull(event, dialog.current!, { close: onClose })}/>
    {children}
  </dialog>;
}

export type ConfirmOptions = { title: string; body: string; action: string; danger?: boolean };
type Pending = ConfirmOptions & { resolve: (ok: boolean) => void };
let showConfirm: ((request: Pending) => void) | null = null;

// confirmLayer asks one question in a modal confirm and resolves true when the action is chosen. Cancel,
// Escape and the backdrop resolve false. It resolves after the confirm has closed and focus has returned.
export function confirmLayer(options: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    if (showConfirm) showConfirm({ ...options, resolve });
    else resolve(false);
  });
}

// ConfirmHost shows the confirms that confirmLayer asks for. Mount it once in the signed-in frame.
export function ConfirmHost() {
  const [request, setRequest] = useState<Pending | null>(null);
  const current = useRef<Pending | null>(null);
  useEffect(() => {
    showConfirm = (next) => {
      current.current?.resolve(false);
      current.current = next;
      setRequest(next);
    };
    return () => {
      showConfirm = null;
      current.current?.resolve(false);
      current.current = null;
    };
  }, []);
  if (!request) return null;
  return createPortal(<ConfirmSheet key={request.title + request.body} request={request} done={() => {
    if (current.current === request) current.current = null;
    setRequest((shown) => shown === request ? null : shown);
  }}/>, document.body);
}

function ConfirmSheet({ request, done }: { request: Pending; done: () => void }) {
  const answer = useRef(false);
  const cancel = useRef<HTMLButtonElement>(null);
  const action = useRef<HTMLButtonElement>(null);
  const finish = (ok: boolean) => {
    answer.current = ok;
    done();
  };
  return <Sheet open onClose={() => finish(false)} className="confirm-layer" labelledBy="confirm-layer-title" describedBy="confirm-layer-body"
    initialFocus={() => request.danger ? cancel.current : action.current}>
    <AfterClose run={() => request.resolve(answer.current)}/>
    <h2 id="confirm-layer-title">{request.title}</h2>
    <p id="confirm-layer-body">{request.body}</p>
    <div className="confirm-layer-actions">
      <button ref={cancel} type="button" className="secondary" onClick={() => finish(false)}>Cancel</button>
      <button ref={action} type="button" className={request.danger ? 'danger' : undefined} onClick={() => finish(true)}>{request.action}</button>
    </div>
  </Sheet>;
}

// AfterClose runs once its layer has closed and returned focus: child layout effects are cleaned up
// after their parent's, so this answers the caller only when the page is usable again.
function AfterClose({ run }: { run: () => void }) {
  const latest = useRef(run);
  useLayoutEffect(() => {
    latest.current = run;
  });
  useLayoutEffect(() => () => latest.current(), []);
  return null;
}

// Keep the choice and its handler from when the menu opened, not from a later refresh.
export function useMenuOpening<T>() {
  const [opening, begin] = useState<T>();
  const close = useCallback(() => begin(undefined), []);
  return { opening, begin, close };
}

// MenuButton is a small popover menu: the trigger toggles it, arrow keys move between its items, and
// Escape or choosing an item closes it and puts focus back on the trigger. Tabbing or clicking away closes
// it without moving focus.
export function MenuButton({ label, icon = 'more', text, className, menuClassName, disabled, captureOnOpen, children }: {
  label: string;
  icon?: IconName;
  text?: string;
  className?: string;
  menuClassName?: string;
  disabled?: boolean;
  captureOnOpen?: boolean;
  children: ReactNode;
}) {
  const { opening, begin, close: dismiss } = useMenuOpening<{ items?: ReactNode }>();
  const open = !!opening;
  const show = () => begin({ items: captureOnOpen ? children : undefined });
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const wrapper = useRef<HTMLDivElement>(null);
  // clickedAway is set by a press outside the menu, which closes it and leaves focus where the person
  // clicked instead of pulling it back to the trigger.
  const clickedAway = useRef(false);
  const close = () => {
    dismiss();
    trigger.current?.focus();
  };
  useLayer(menu, open, { close, initialFocus: 'none', leaveFocus: () => clickedAway.current });
  useEffect(() => {
    if (!open) return;
    clickedAway.current = false;
    function onPointerDown(event: PointerEvent) {
      if (wrapper.current?.contains(event.target as Node)) return;
      clickedAway.current = true;
      dismiss();
    }
    document.addEventListener('pointerdown', onPointerDown, true);
    return () => document.removeEventListener('pointerdown', onPointerDown, true);
  }, [open, dismiss]);
  function move(event: ReactKeyboardEvent, from: HTMLElement | null) {
    const root = menu.current;
    if (!root || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
    const items = focusable(root);
    if (!items.length) return;
    event.preventDefault();
    const index = from ? items.indexOf(from) : -1;
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1
      : event.key === 'ArrowDown' ? (index + 1) % items.length : (index <= 0 ? items.length - 1 : index - 1);
    items[next].focus();
  }
  const triggerProps = {
    ref: trigger, disabled, 'aria-expanded': open,
    onClick: () => open ? dismiss() : show(),
    onKeyDown: (event: ReactKeyboardEvent) => {
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
      if (!open) {
        event.preventDefault();
        show();
        requestAnimationFrame(() => menu.current && focusable(menu.current)[event.key === 'ArrowUp' ? focusable(menu.current).length - 1 : 0]?.focus());
        return;
      }
      move(event, null);
    },
  };
  return <div className={className} ref={wrapper} onBlur={(event) => {
    if (open && !event.currentTarget.contains(event.relatedTarget)) dismiss();
  }}>
    {text ? <button type="button" className="page-create" aria-label={label} {...triggerProps}>{text}</button>
      : <IconButton icon={icon} label={label} title={label} {...triggerProps}/>}
    {open && <div ref={menu} className={menuClassName}
      onKeyDown={(event) => move(event, document.activeElement as HTMLElement)}
      onClick={(event) => { if ((event.target as HTMLElement).closest('button, a')) close(); }}>{opening.items ?? children}</div>}
  </div>;
}
