import { useEffect, useRef, useState, type ReactNode } from 'react';
import { InstallApp } from './install-app';
import { Sheet, useLayer, useOutsidePointer } from './layer';
import { useNarrowScreen } from './phone-fold';

import { Icon, IconButton, type PageIcon } from './icons';

export type ShellPage = [key: PageIcon, label: string, hash?: string];

type Props = {
  pages: ShellPage[];
  current: string;
  theme: ReactNode;
  passwordLogin?: boolean;
  signInOff?: boolean;
  onNewRequest: () => void;
  onSignOut: () => void;
};

export const phoneLayout = '(width < 941px)';

function AccountMenu({ current, theme, passwordLogin, signInOff, onSignOut, closeDrawer }: Omit<Props, 'pages' | 'onNewRequest'> & { closeDrawer: () => void }) {
  const [open, setOpen] = useState(false);
  const [shortcuts, setShortcuts] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const wrapper = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const close = () => setOpen(false);
  useLayer(panel, open, { close, initialFocus: () => panel.current?.querySelector<HTMLElement>('a, button'), returnFocus: () => trigger.current });
  useOutsidePointer(wrapper, open, close);

  return <div className="sidebar-footer" ref={wrapper}>
    <button className="quiet account-trigger" ref={trigger} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)}>
      <span><Icon name="person" /></span>Your account<Icon name="chevronDown" />
    </button>
    {open && <div ref={panel} role="dialog" aria-label="Account menu" className="account-panel"
      onBlur={event => { if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget) && event.relatedTarget !== trigger.current) close(); }}>
      {!signInOff && passwordLogin && <a href="#account" aria-current={current === 'account' ? 'page' : undefined} onClick={() => { close(); closeDrawer(); }}><Icon name="person" />Account settings</a>}
      <button className="quiet" aria-haspopup="dialog" onClick={() => { close(); setShortcuts(true); }}><Icon name="keyboard" />Keyboard shortcuts</button>
      <InstallApp place="sidebar" />
      {theme}
      {signInOff ? (
        <span className="sign-in-off" title="Factory can be opened only from this computer, so it does not ask for a password.">Sign-in is off on this computer</span>
      ) : <button className="quiet" onClick={onSignOut}><Icon name="signOut" />Sign out</button>}
    </div>}
    {shortcuts && <Sheet open className="confirm-layer shortcuts" labelledBy="shortcut-title" onClose={() => setShortcuts(false)} returnFocus={() => trigger.current}>
      <h2 id="shortcut-title">Keyboard shortcuts</h2>
      <p>New request <kbd>C</kbd></p>
      <p>Undo last action <kbd>Z</kbd></p>
      <p>Close a panel <kbd>Esc</kbd></p>
      <h3>Notebook editor</h3>
      <p>Save <kbd>Ctrl / ⌘ S</kbd></p>
      <p>Bold <kbd>Ctrl / ⌘ B</kbd></p>
      <p>Italic <kbd>Ctrl / ⌘ I</kbd></p>
      <p>Instruct in a live session <kbd>Ctrl / ⌘ Shift Enter</kbd></p>
      <button className="secondary" onClick={() => setShortcuts(false)}>Close</button>
    </Sheet>}
  </div>;
}

export function AppShell({ pages, current, theme, passwordLogin, signInOff, onNewRequest, onSignOut }: Props) {
  const phone = useNarrowScreen(phoneLayout);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (!phone) setOpen(false);
  }, [phone]);
  const close = () => setOpen(false);
  const title = pages.find(([key]) => key === current)?.[1] ?? 'Your account';
  const sidebar = (
    <aside className="sidebar" aria-label="Workspace navigation">
      <div className="sidebar-heading">
        <a className="brand" href="/ui" aria-label="Factory home">Factory</a>
        {phone && <IconButton icon="close" label="Close menu" onClick={close} />}
      </div>
      {!phone && <button id="new-request" className="new-request" aria-haspopup="dialog" onClick={onNewRequest}><Icon name="plus" />New request</button>}
      <nav aria-label="Pages">
        {pages.map(([key, label, hash]) => (
          <a key={key} href={`#${hash ?? key}`} aria-current={current === key ? 'page' : undefined} onClick={close}>
            <Icon name={key} />{label}
          </a>
        ))}
      </nav>
      <AccountMenu {...{ current, theme, passwordLogin, signInOff, onSignOut }} closeDrawer={close} />
    </aside>
  );
  if (!phone) return sidebar;
  return <>
    <header className="phone-bar">
      <IconButton icon="menu" label="Menu" aria-expanded={open} aria-controls="page-menu" onClick={() => setOpen(true)} />
      <strong>{title}</strong>
      <button id="new-request" aria-haspopup="dialog" className="shell-icon phone-new" aria-label="New request" onClick={onNewRequest}><Icon name="plus" /><span aria-hidden="true">New</span></button>
    </header>
    <Sheet id="page-menu" className="menu-drawer" label="Menu" open={open} onClose={close}
      initialFocus={() => document.querySelector<HTMLElement>('#page-menu a')}>{sidebar}</Sheet>
  </>;
}
