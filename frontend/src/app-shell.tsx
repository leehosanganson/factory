import { useEffect, useRef, useState, type ReactNode } from 'react';
import { InstallApp } from './install-app';
import { useNarrowScreen } from './phone-fold';

const icons = {
  workbench: 'M3 4h18v16H3z M9 4v16 M15 4v16',
  notebooks: 'M5 3h14v18H5z M9 3v18',
  goals: 'M21 12a9 9 0 1 1-9-9 M17 12a5 5 0 1 1-5-5 M12 12l9-9 M17 3v4h4',
  digest: 'M3 5h18v15H3z M3 10h18 M8 3v4 M16 3v4',
  operations: 'M3 5l2 2 3-4 M11 5h10 M3 12h3 M11 12h10 M3 19h3 M11 19h10',
  harness: 'M3 6h4m4 0h10 M3 18h10m4 0h4 M11 6a2 2 0 1 1-4 0 2 2 0 1 1 4 0 M17 18a2 2 0 1 1-4 0 2 2 0 1 1 4 0',
  notifications: 'M18 9a6 6 0 0 0-12 0c0 5-2 6-2 8h16c0-2-2-3-2-8 M10 20a2.5 2.5 0 0 0 4 0',
  inbox: 'M3 13l3-9h12l3 9v7H3z M3 13h6l1 3h4l1-3h6',
  menu: 'M4 6h16 M4 12h16 M4 18h16',
  plus: 'M4 12h16 M12 4v16',
  refresh: 'M20 10a8 8 0 1 0-1 6 M20 4v6h-6',
  filter: 'M3 6h18 M6 12h12 M9 18h6',
  expand: 'M14 4h6v6 M20 4l-7 7 M10 20H4v-6 M4 20l7-7',
  close: 'M5 5l14 14 M5 19L19 5',
};

export function Icon({ name }: { name: keyof typeof icons }) {
  return <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round"><path d={icons[name]} /></svg>;
}

export type ShellPage = [key: Exclude<keyof typeof icons, 'expand' | 'menu' | 'plus' | 'close' | 'refresh' | 'filter'>, label: string, hash?: string];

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
        {phone && <button className="shell-icon" aria-label="Close menu" onClick={close}><Icon name="close" /></button>}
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
      <button className="shell-icon" aria-label="Menu" aria-expanded={open} aria-controls="page-menu" onClick={event => {
        event.currentTarget.focus();
        drawer.current?.showModal();
        setOpen(true);
      }}><Icon name="menu" /></button>
      <strong>{title}</strong>
      <button id="new-request" aria-haspopup="dialog" className="shell-icon phone-new" aria-label="New request" onClick={onNewRequest}><Icon name="plus" /><span aria-hidden="true">New</span></button>
    </header>
    <dialog id="page-menu" className="menu-drawer" aria-label="Menu" ref={drawer} onClose={() => setOpen(false)} onClick={event => {
      if (event.target === event.currentTarget) close();
    }}>{sidebar}</dialog>
  </>;
}
