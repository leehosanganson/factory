import { useEffect, useRef, useState, type ReactNode } from 'react';
import { InstallApp } from './install-app';
import { Sheet, modalOpen, useLayer, useOutsidePointer, useShortcut } from './layer';
import { useNarrowScreen } from './phone-fold';
import { Icon, IconButton, type IconName, type PageIcon } from './icons';
import { editorShortcuts, Kbd, shortcuts } from './shortcuts';

export type ShellPage = [key: PageIcon, label: string, hash?: string];

type Props = {
  pages: ShellPage[];
  current: string;
  theme: ReactNode;
  passwordLogin?: boolean;
  signInOff?: boolean;
  onNewRequest: () => void;
  onSwitchTheme: () => void;
  onSignOut: () => void;
};

export const phoneLayout = '(width < 941px)';

function AccountMenu({ current, theme, passwordLogin, signInOff, onSignOut, showHelp, closeDrawer }: Omit<Props, 'pages' | 'onNewRequest' | 'onSwitchTheme'> & { showHelp: () => void; closeDrawer: () => void }) {
  const [open, setOpen] = useState(false);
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
      <button className="quiet" aria-haspopup="dialog" onClick={() => { close(); trigger.current?.focus(); showHelp(); }}><Icon name="keyboard" />Keyboard shortcuts</button>
      <InstallApp place="sidebar" />
      {theme}
      {signInOff ? (
        <span className="sign-in-off" title="Factory can be opened only from this computer, so it does not ask for a password.">Sign-in is off on this computer</span>
      ) : <button className="quiet" onClick={onSignOut}><Icon name="signOut" />Sign out</button>}
    </div>}
  </div>;
}

type Command = { navigation?: boolean; name: string; icon: IconName; run: () => void };

function CommandMenu({ commands, close }: { commands: Command[]; close: () => void }) {
  const [query, setQuery] = useState('');
  const [index, setIndex] = useState(0);
  const matches = commands.filter(item => item.name.toLowerCase().includes(query.trim().toLowerCase()));
  function run(item: Command) {
    close();
    item.run();
  }
  return <Sheet open label="Command menu" className="confirm-layer command-menu" onClose={close}>
    <div className="command-search">
      <Icon name="search" />
      <input role="combobox" aria-label="Search commands" placeholder="Search commands…" autoComplete="off"
        aria-expanded="true" aria-controls="commands" aria-activedescendant={matches[index] ? 'command-' + index : undefined}
        value={query} onChange={event => { setQuery(event.target.value); setIndex(0); }} onKeyDown={event => {
          if (event.nativeEvent.isComposing || !matches.length) return;
          if (event.key === 'Enter') run(matches[index]);
          else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault();
            const next = (index + (event.key === 'ArrowDown' ? 1 : -1) + matches.length) % matches.length;
            setIndex(next);
            document.getElementById('command-' + next)?.scrollIntoView({ block: 'nearest' });
          }
        }} />
    </div>
    <div id="commands" role="listbox" aria-label="Commands">
      {matches.map((item, i) => <div role="option" id={'command-' + i} key={item.name} data-navigation={item.navigation} aria-selected={index === i}
        onMouseMove={() => setIndex(i)} onClick={() => run(item)}>
        <Icon name={item.icon} />{item.name}<Kbd action={item.name} />
      </div>)}
    </div>
    {!matches.length && <p>No matching commands</p>}
  </Sheet>;
}

export function AppShell({ pages, current, theme, passwordLogin, signInOff, onNewRequest, onSignOut, onSwitchTheme }: Props) {
  const [panel, setPanel] = useState<'commands' | 'help' | null>(null);
  const dismiss = () => setPanel(null);
  const showHelp = () => setPanel('help');
  useShortcut('?', showHelp);
  useEffect(() => {
    function command(event: KeyboardEvent) {
      if (!(event.ctrlKey || event.metaKey) || event.shiftKey || event.altKey || event.key.toLowerCase() !== 'k' || event.defaultPrevented || event.isComposing || modalOpen()) return;
      event.preventDefault();
      setPanel('commands');
    }
    document.addEventListener('keydown', command);
    return () => document.removeEventListener('keydown', command);
  }, []);
  const commands: Command[] = pages.map(([icon, name, hash]) => ({ navigation: true, icon, name, run: () => { location.hash = hash ?? icon; } }));
  commands.push({ name: 'New request', icon: 'plus', run: onNewRequest },
    { name: 'Switch theme', icon: 'moon', run: onSwitchTheme },
    { name: 'Keyboard shortcuts', icon: 'keyboard', run: showHelp });
  if (!signInOff) commands.push({ name: 'Sign out', icon: 'signOut', run: onSignOut });
  const panels = <>
    {panel === 'commands' && <CommandMenu commands={commands} close={dismiss} />}
    {panel === 'help' && <Sheet open className="confirm-layer shortcuts" labelledBy="shortcut-title" onClose={dismiss}>
      <h2 id="shortcut-title">Keyboard shortcuts</h2>
      {Object.keys(shortcuts).map(action => <p key={action}>{action} <Kbd action={action} /></p>)}
      <h3>Notebook editor</h3>
      {Object.keys(editorShortcuts).map(action => <p key={action}>{action} <Kbd action={action} /></p>)}
      <button className="secondary" onClick={dismiss}>Close</button>
    </Sheet>}
  </>;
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
      <AccountMenu {...{ current, theme, passwordLogin, signInOff, onSignOut }} showHelp={showHelp} closeDrawer={close} />
    </aside>
  );
  if (!phone) return <>{sidebar}{panels}</>;
  return <>
    <header className="phone-bar">
      <IconButton icon="menu" label="Menu" aria-expanded={open} aria-controls="page-menu" onClick={() => setOpen(true)} />
      <strong>{title}</strong>
      <button id="new-request" aria-haspopup="dialog" className="shell-icon phone-new" aria-label="New request" onClick={onNewRequest}><Icon name="plus" /><span aria-hidden="true">New</span></button>
    </header>
    <Sheet id="page-menu" className="menu-drawer" label="Menu" open={open} onClose={close}
      initialFocus={() => document.querySelector<HTMLElement>('#page-menu a')}>{sidebar}</Sheet>
    {panels}
  </>;
}
