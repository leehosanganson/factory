import { Fragment, useEffect, useRef, useState, type ReactNode } from 'react';
import { useFold } from './fold-button';
import { Face } from './face';
import { useAssetResult, useCommandResults, useResultProject } from './command-results';
import { typeOf } from './page-types';
import { useAnnounce } from './announcer';
import { findPages, NotebookError, type PageResult, type PageSearch } from './notebook-api';
import { pageHref } from './notebook-links';
import { InstallApp } from './install-app';
import { Sheet, layerOpen, modalOpen, useLayer, useOutsidePointer, useShortcut } from './layer';
import { compactNavigation } from './layout';
import { useNarrowScreen } from './phone-fold';
import { Icon, IconButton, Tooltip, type IconName } from './icons';
import type { ProjectLink } from './project-directory';
import { useProjectPalette } from './project-look';
import { ProjectPictureMark } from './project-pictures';
import { canvasShortcuts, editorShortcuts, Kbd, shortcuts } from './shortcuts';

// A page is listed at the top of the sidebar, at its foot, or only in the command menu.
export type ShellPage = [key: string, label: string, hash: string, place?: 'foot' | 'commands'];

type Props = {
  role: string;
  pages: ShellPage[];
  projects: ProjectLink[];
  activeProject?: string;
  unread: number;
  current: string;
  theme: ReactNode;
  passwordLogin?: boolean;
  signInOff?: boolean;
  onNewRequest: () => void;
  // onNewProject is left out while this server cannot keep projects.
  onNewProject?: () => void;
  onSwitchTheme: () => void;
  onSignOut: () => void;
};

// pageIcons shows each page by the same picture in the sidebar and in the bar of a phone.
const pageIcons: Record<string, IconName> = {
  everything: 'everything', workbench: 'workbench', inbox: 'inbox', goals: 'goal', calendar: 'calendar', operations: 'clock', harness: 'settings',
};

// The tablet rail and phone bar share these shortcuts and the full menu drawer.
const barPages = ['inbox', 'workbench', 'everything'];

// Every project, in a list that scrolls by itself so that the pages above and the account below stay in place.
// shown is false in a phone's closed menu, where nothing can scroll into sight yet.
function ProjectLinks({ projects, active, shown, onOpen, folded }: { folded: boolean; projects: ProjectLink[]; active?: string; shown: boolean; onOpen: () => void }) {
  const list = useRef<HTMLDivElement>(null);
  const listed = projects.some(({ href }) => href === active);
  useEffect(() => {
    if (shown && listed) list.current?.querySelector('[aria-current]')?.scrollIntoView({ block: 'nearest' });
  }, [active, listed, shown]);
  const [hidden, setHidden] = useState({ above: false, below: false });
  useEffect(() => {
    const element = list.current;
    if (!element) return;
    const measure = () => {
      const above = element.scrollTop > 1, below = element.scrollTop + element.clientHeight < element.scrollHeight - 1;
      setHidden(last => last.above === above && last.below === below ? last : { above, below });
    };
    measure();
    const sizes = new ResizeObserver(measure);
    sizes.observe(element);
    element.addEventListener('scroll', measure, { passive: true });
    return () => { sizes.disconnect(); element.removeEventListener('scroll', measure); };
  }, [projects.length]);
  return <div className="project-nav-list" ref={list} data-above={hidden.above || undefined} data-below={hidden.below || undefined}>
    {projects.map(({ href, name, mark }) => <a key={href} href={href} aria-label={name} title={folded ? undefined : name}
      aria-current={active === href ? 'page' : undefined} onClick={onOpen}><ProjectPictureMark mark={mark}/>{folded ? <Tooltip label={name}/> : <span>{name}</span>}</a>)}
  </div>;
}

function AccountMenu({ pages, current, theme, passwordLogin, signInOff, onSignOut, showHelp, closeDrawer, folded }: Omit<Props, 'role' | 'projects' | 'activeProject' | 'unread' | 'onNewRequest' | 'onNewProject' | 'onSwitchTheme'> & { showHelp: () => void; closeDrawer: () => void; folded: boolean }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const wrapper = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const close = () => setOpen(false);
  useLayer(panel, open, { close, initialFocus: () => panel.current?.querySelector<HTMLElement>('a, button'), returnFocus: () => trigger.current });
  useOutsidePointer(wrapper, open, close);

  return <div className="sidebar-footer" ref={wrapper}>
    {pages.filter(([, , , place]) => place === 'foot').map(([key, label, hash]) => <a key={key} aria-label={label} href={`#${hash}`} aria-current={current === key || (key === 'harness' && (current === 'users' || current === 'agents')) ? 'page' : undefined} onClick={closeDrawer}>
      <span className="nav-icon"><Icon name={pageIcons[key]} /></span>{folded ? <Tooltip label={label}/> : label}
    </a>)}
    <button aria-label="Your account" className="quiet account-trigger" ref={trigger} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)}>
      <span className="nav-icon"><Icon name="person" /></span>{folded ? <Tooltip label="Your account"/> : <>Your account<Icon name="chevronDown" /></>}
    </button>
    {open && <div ref={panel} role="dialog" aria-label="Account menu" className="account-panel"
      onBlur={event => { if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget) && event.relatedTarget !== trigger.current) close(); }}>
      {!signInOff && passwordLogin && <a href="#account" aria-current={current === 'account' ? 'page' : undefined} onClick={() => { close(); closeDrawer(); }}>Account settings</a>}
      <a href="#users" aria-current={current === 'users' || current === 'agents' ? 'page' : undefined} onClick={() => { close(); closeDrawer(); }}>Users</a>
      <button className="quiet" aria-haspopup="dialog" onClick={() => { close(); trigger.current?.focus(); showHelp(); }}>Keyboard shortcuts</button>
      <InstallApp place="sidebar" />
      {theme}
      {signInOff ? (
        <span className="sign-in-off" title="Factory can be opened only from this computer, so it does not ask for a password.">Sign-in is off on this computer</span>
      ) : <button className="quiet" onClick={onSignOut}>Sign out</button>}
    </div>}
  </div>;
}

// highlight marks the words of a search in text.
function highlight(text: string, query: string) {
  const terms = query.split(/\s+/).map(word => word.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  return text.split(new RegExp('(' + terms.join('|') + ')', 'giu')).map((part, i) => i % 2 ? <mark key={i}>{part}</mark> : part);
}

type Command = { href?: string; navigation?: boolean; mark?: ProjectLink['mark']; page?: PageResult; result?: { preview?: string; face?: string; agent?: boolean; kind: string; icon: IconName; project: string; tone?: string; more?: boolean }; name: string; run: () => void };

// An asset's address is a place in the app, or a picture's own file.
const openAddress = (address: string) => { window.location.href = address; };

function CommandMenu({ role, projects, commands, close }: { role: string; projects: ProjectLink[]; commands: Command[]; close: () => void }) {
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useState<string>();
  const term = query.trim();
  const [answer, setAnswer] = useState<PageSearch>();
  const [failure, setFailure] = useState('');
  const tooLong = [...term].length > 200;
  useEffect(() => {
    if (!term || tooLong) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      findPages<PageSearch>('/search?' + new URLSearchParams({ q: term }), controller.signal)
        .then(data => { if (!controller.signal.aborted) setAnswer(data); })
        .catch(error => {
          if (!controller.signal.aborted) setFailure(error instanceof NotebookError && error.code === 'worker_outdated'
            ? error.message : 'Could not search pages. Try again.');
        });
    }, 200);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [term, tooLong]);
  const projectOf = useResultProject(projects);
  // An asset named by its ID comes before everything else, and is not listed a second time.
  const named = useAssetResult(term, projectOf);
  const matches: Command[] = named.found ? [{ result: named.found, href: named.found.href, name: named.found.name, run: () => { openAddress(named.found.href); } }] : [];
  const others = (item: { href: string }) => item.href !== named.found?.href;
  const firstCommand = matches.length;
  matches.push(...commands.filter(item => item.name.toLowerCase().includes(term.toLowerCase())));
  const work = useCommandResults(role, tooLong ? '' : term, projectOf);
  const results = work.results.filter(others);
  const pending = work.pending || named.pending;
  const incomplete = work.incomplete;
  const firstResult = matches.length;
  for (const result of results) {
    matches.push({ result, href: result.href, name: result.name, run: () => { location.hash = result.href; } });
  }
  const firstPage = matches.length;
  const found = (answer?.results ?? []).filter(page => others({ href: pageHref(page.notebook, page.file) }));
  for (const page of found) {
    const href = pageHref(page.notebook, page.file);
    const type = typeOf(page.type);
    const result = { kind: type.name, icon: type.icon, project: projectOf(page.notebook, page.notebook_title) };
    matches.push({ page, result, href, name: page.title, run: () => { location.hash = href; } });
  }
  // Keep the chosen item, even if a slower source inserts matches above it.
  const keyOf = (item: Command) => item.href ?? item.name;
  const index = Math.max(0, matches.findIndex(item => keyOf(item) === selected));
  // The first item shown is a choice too, also when it stays first after a letter: Enter must not open what a slower
  // source puts in its place. An ID being looked up is what the person asked for, so nothing is chosen before it.
  const first = matches[index] && keyOf(matches[index]);
  useEffect(() => { if (first !== undefined && !named.pending) setSelected(first); }, [first, selected, named.pending]);
  useEffect(() => { document.getElementById('command-' + index)?.scrollIntoView({ block: 'nearest' }); }, [index]);
  const searching = !!term && !tooLong && !failure && !answer;
  const gaps = [
    answer?.truncated && (found.length ? 'More pages may match.' : 'No pages found yet. Some pages were not searched.'),
    named.failed && 'The ID could not be looked up.',
    incomplete && 'Some tickets or goals could not be searched.',
  ].filter(Boolean).join(' ');
  const message = tooLong ? 'Use up to 200 characters to search pages.'
    : failure || (searching ? !matches.length && 'Searching pages…'
      : gaps || (answer && !pending && !matches.length && 'No matches'));
  useAnnounce(!searching && message);
  const shown = firstCommand + results.filter(result => !('more' in result)).length;
  useAnnounce(shown > 0 && !pending && (shown === 1 ? '1 result found' : shown + ' results found'));
  useAnnounce(found.length > 0 && (found.length === 1 ? '1 page found' : `${found.length} pages found`));
  useAnnounce(searching && 'Searching pages…', 'polite', 1000);
  function run(item: Command) {
    close();
    item.run();
  }
  const option = (item: Command, i: number) => (
    <div role="option" id={'command-' + i} key={keyOf(item)} data-navigation={item.navigation} data-more={item.result?.more} aria-selected={index === i}
      onMouseMove={() => setSelected(keyOf(item))} onClick={() => run(item)}>
      {item.result ? <>
        <span className="command-mark" data-tone={item.result.tone} role="img" aria-label={item.result.kind} title={item.result.kind}><Icon name={item.result.icon}/></span>
        <div className="command-page">
          <div className="command-title"><span>{item.result.more ? item.name : highlight(item.name, term)}</span> <span className="muted">{item.result.project}</span></div>
          {item.page ? <div className="muted">{highlight(item.page.snippet, term)}</div>
            : item.result.preview && <div className="muted">{item.result.preview.slice(0, 240)}</div>}
        </div>
        {item.result.face && <Face name={item.result.face} agent={item.result.agent}/>}
      </> : <>{item.mark && <ProjectPictureMark mark={item.mark}/>}<span className="command-name">{item.name}</span><Kbd action={item.name} /></>}
    </div>
  );
  return <Sheet open label="Command menu" className="confirm-layer command-menu" onClose={close}>
    <div className="command-search">
      <Icon name="search" />
      <input role="combobox" aria-label="Search Factory" placeholder="Search Factory…" autoComplete="off"
        aria-expanded="true" aria-controls="commands" aria-activedescendant={matches[index] ? 'command-' + index : undefined}
        value={query} onChange={event => {
          if (event.target.value.trim() !== term) { setAnswer(undefined); setFailure(''); }
          setQuery(event.target.value);
          setSelected(undefined);
        }} onKeyDown={event => {
          if (event.nativeEvent.isComposing || !matches.length) return;
          if (event.key === 'Enter') {
            // Closing gives the focus back to the card or link behind, and the same key press must not press that too.
            event.preventDefault();
            run(matches[index]);
          }
          else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault();
            const next = (index + (event.key === 'ArrowDown' ? 1 : -1) + matches.length) % matches.length;
            setSelected(keyOf(matches[next]));
          }
        }} />
      <IconButton icon="close" label="Close search" onClick={close}/>
    </div>
    <div id="commands" role="listbox" aria-label="Commands and pages">
      {named.found && <div role="group" aria-label="Asset">
        <div className="command-pages" aria-hidden="true">Asset</div>{option(matches[0], 0)}
      </div>}
      {['Navigate', 'Actions', 'Projects'].map(group => {
        const rows = matches.slice(firstCommand, firstResult).map((item, i) =>
          (item.navigation ? 'Navigate' : item.mark ? 'Projects' : 'Actions') === group ? option(item, firstCommand + i) : null);
        return rows.some(Boolean) && <div key={group} role="group" aria-label={group}>
          <div className="command-pages" aria-hidden="true">{group}</div>{rows}
        </div>;
      })}
      {results.length > 0 && <div role="group" aria-labelledby="command-work">
        <div id="command-work" className="command-pages">Goals and tickets</div>
        {matches.slice(firstResult, firstPage).map((item, i) => option(item, firstResult + i))}
      </div>}
      {found.length > 0 && <div role="group" aria-labelledby="command-pages">
        <div id="command-pages" className="command-pages">Pages</div>
        {matches.slice(firstPage).map((item, i) => option(item, firstPage + i))}
      </div>}
    </div>
    {message && <p className="muted" data-message="note">{message}</p>}
    <div className="command-keys" aria-hidden="true"><kbd>↑</kbd><kbd>↓</kbd> Move <kbd>Enter</kbd> Open <kbd>Esc</kbd> Close</div>
  </Sheet>;
}

export function AppShell({ role, pages, projects, activeProject, unread, current, theme, passwordLogin, signInOff, onNewRequest, onNewProject, onSignOut, onSwitchTheme }: Props) {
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
    const search = () => setPanel('commands');
    document.addEventListener('factory-search', search);
    document.addEventListener('keydown', command);
    return () => {
      document.removeEventListener('factory-search', search);
      document.removeEventListener('keydown', command);
    };
  }, []);
  const phone = useNarrowScreen(compactNavigation);
  const sidebarFold = useFold('sidebar');
  const folded = !phone && sidebarFold.folded;
  useShortcut('[', () => { if (!phone && !layerOpen()) sidebarFold.toggle(); });
  const commands: Command[] = pages.map(([, name, hash]) => ({ navigation: true, name, run: () => { location.hash = hash; } }));
  commands.push({ name: 'New ticket', run: onNewRequest },
    { name: 'Switch theme', run: onSwitchTheme },
    { name: 'Keyboard shortcuts', run: showHelp });
  if (!phone) commands.push({ name: sidebarFold.label, run: sidebarFold.toggle });
  if (onNewProject) commands.push({ name: 'New project', run: onNewProject });
  if (!signInOff) commands.push({ name: 'Sign out', run: onSignOut });
  for (const { href, name, mark } of projects) commands.push({ href, name, mark, run: () => { location.hash = href; } });
  const panels = <>
    {panel === 'commands' && <CommandMenu role={role} projects={projects} commands={commands} close={dismiss} />}
    {panel === 'help' && <Sheet open className="confirm-layer shortcuts" labelledBy="shortcut-title" onClose={dismiss}>
      <h2 id="shortcut-title">Keyboard shortcuts</h2>
      {Object.keys(shortcuts).filter(action => !phone || action !== 'Fold sidebar').map(action => <p key={action}>{action} <Kbd action={action} /></p>)}
      <h3>Notes</h3>
      {Object.keys(editorShortcuts).map(action => <p key={action}>{action} <Kbd action={action} /></p>)}
      <h3>Project canvas</h3>
      {Object.keys(canvasShortcuts).map(action => <p key={action}>{action} <Kbd action={action} /></p>)}
      <button className="secondary" onClick={dismiss}>Close</button>
    </Sheet>}
  </>;
  useProjectPalette(projects.map(({ mark }) => mark.id));
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (!phone) setOpen(false);
  }, [phone]);
  const close = () => setOpen(false);
  function badge(key: string) {
    const count = key === 'inbox' ? unread : 0;
    return count > 0 && <span className="count-badge" aria-hidden="true" data-count={count} />;
  }
  // The keys keep these controls, and so the focus, when folding changes their order.
  const home = <a key="home" className="brand" href="/ui" aria-label="Factory home">Factory</a>;
  const search = <IconButton key="search" icon="search" label="Search Factory" onClick={() => setPanel('commands')}/>;
  const sidebar = (
    <aside className="sidebar" data-folded={folded || undefined} aria-label="Workspace navigation">
      <div className="sidebar-heading">{phone ? [home, <IconButton key="close" icon="close" label="Close menu" onClick={close} />] : folded ? [sidebarFold.button, search] : [home, search, sidebarFold.button]}</div>
      <div className="sidebar-scroll">
        {!phone && <button id="new-request" aria-label="New ticket" className="new-request page-create" aria-haspopup="dialog" onClick={onNewRequest}><span className="nav-icon"><Icon name="plus" /></span>{folded ? <Tooltip label="New ticket"/> : 'New ticket'}</button>}
        <nav aria-label="Pages">
          {pages.filter(([, , , place]) => !place).map(([key, label, hash]) => (
            <a key={key} href={`#${hash}`} aria-current={current === key ? 'page' : undefined}
              aria-label={label} aria-description={key === 'inbox' && unread ? `${unread} unread` : undefined} onClick={close}>
              <span className="nav-icon"><Icon name={pageIcons[key]} /></span>{folded ? <Tooltip label={label}/> : label}{badge(key)}
            </a>
          ))}
        </nav>
        {(onNewProject || projects.length > 1) && <nav aria-label="Projects" className="project-nav">
          <div className="project-nav-head"><span aria-hidden="true">Projects</span>
            {onNewProject && <IconButton icon="plus" label="New project" aria-haspopup="dialog" onClick={() => { close(); onNewProject(); }} />}</div>
          <ProjectLinks folded={folded} projects={projects} active={activeProject} shown={!phone || open} onOpen={close} />
        </nav>}
      </div>
      <AccountMenu folded={folded} {...{ pages, current, theme, passwordLogin, signInOff, onSignOut }} showHelp={showHelp} closeDrawer={close} />
    </aside>
  );
  // The empty place keeps the panels third in both layouts, so words typed in the menu survive turning a phone or tablet.
  if (!phone) return <>{sidebar}{null}{panels}</>;
  return <>
    <nav className="phone-bar" aria-label="Quick navigation">
      <IconButton className="rail-search" icon="search" label="Search Factory" onClick={() => setPanel('commands')}/>
      {pages.filter(([key]) => barPages.includes(key)).map(([key, label, hash]) => <Fragment key={key}>
        {key === 'everything' && <button id="new-request" aria-haspopup="dialog" aria-label="New ticket" onClick={onNewRequest}><Icon name="plus" /><Tooltip label="New ticket" /></button>}
        <a href={`#${hash}`} aria-label={label} aria-current={current === key ? 'page' : undefined} aria-description={key === 'inbox' && unread ? `${unread} unread` : undefined}>
          <span className="phone-icon"><Icon name={pageIcons[key]} />{badge(key)}</span><Tooltip label={label} />
        </a>
      </Fragment>)}
      <button aria-label="More" aria-expanded={open} aria-controls="page-menu" aria-current={!barPages.includes(current) ? 'page' : undefined} onClick={() => setOpen(true)}><Icon name="menu" /><Tooltip label="More" /></button>
    </nav>
    <Sheet id="page-menu" className="menu-drawer" label="Menu" open={open} onClose={close}
      initialFocus={() => document.querySelector<HTMLElement>('#page-menu a')}>{sidebar}</Sheet>
    {panels}
  </>;
}
