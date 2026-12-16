import { useEffect, useRef, useState, type ReactNode } from 'react';
import { InstallApp } from './install-app';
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

export function AppShell({ pages, current, theme, passwordLogin, signInOff, onNewRequest, onSignOut }: Props) {
  const phone = useNarrowScreen(phoneLayout);
  const drawer = useRef<HTMLDialogElement>(null);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (!phone) setOpen(false);
  }, [phone]);
  const close = () => drawer.current?.close();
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
      <div className="sidebar-footer">
        <InstallApp place="sidebar" />
        {!signInOff && passwordLogin && <a href="#account" aria-current={current === 'account' ? 'page' : undefined} onClick={close}>Account</a>}
        <label>Theme {theme}</label>
        {signInOff ? (
          <span className="sign-in-off" title="Factory can be opened only from this computer, so it does not ask for a password.">Sign-in is off on this computer</span>
        ) : <button className="quiet" onClick={onSignOut}>Sign out</button>}
      </div>
    </aside>
  );
  if (!phone) return sidebar;
  return <>
    <header className="phone-bar">
      <IconButton icon="menu" label="Menu" aria-expanded={open} aria-controls="page-menu" onClick={event => {
        event.currentTarget.focus();
        drawer.current?.showModal();
        setOpen(true);
      }} />
      <strong>{title}</strong>
      <button id="new-request" aria-haspopup="dialog" className="shell-icon phone-new" aria-label="New request" onClick={onNewRequest}><Icon name="plus" /><span aria-hidden="true">New</span></button>
    </header>
    <dialog id="page-menu" className="menu-drawer" aria-label="Menu" ref={drawer} onClose={() => setOpen(false)} onClick={event => {
      if (event.target === event.currentTarget) close();
    }}>{sidebar}</dialog>
  </>;
}
