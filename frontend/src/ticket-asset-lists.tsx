import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { announce, useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { useAssetLinks } from './use-asset-links';
import { useAssetChoices } from './asset-data';
import { assetHref, AssetTitle, matchingAssets, type LinkedAsset } from './asset-links';
import { assetFolded, saveAssetFold } from './draft-storage';
import { Face } from './face';
import { Icon, IconButton } from './icons';
import { useLayer } from './layer';
import { changeAsset, assetLines, type TicketAsset } from './ticket-assets';
import type { Thread } from './thread-card';
import './ticket-asset-lists.css';

function AssetSearch({ project, excluded, pick, close }: {
  project: string; excluded: Set<string | undefined>; pick: (row: LinkedAsset) => void; close: () => void;
}) {
  const id = useId();
  const panel = useRef<HTMLDivElement>(null);
  useLayer(panel, true, { close, initialFocus: 'field', leaveFocus: () => true });
  const [query, setQuery] = useState('');
  const [index, setIndex] = useState(0);
  const choices = useAssetChoices(project, query);
  const matches = matchingAssets(choices.filter(row => !excluded.has(row.asset_id)), query.trim());
  const current = matches[index] ?? matches[0];
  const active = current && id + current.asset_id;
  useEffect(() => { panel.current?.scrollIntoView({ block: 'nearest' }); }, []);
  useEffect(() => {
    if (active) document.getElementById(active)?.scrollIntoView({ block: 'nearest' });
  }, [active]);
  return <div className="ticket-search" ref={panel}>
    <input type="search" aria-label="Find asset" placeholder="Find by name or ID" value={query}
      aria-controls={id} aria-activedescendant={active} onChange={event => { setQuery(event.target.value); setIndex(0); }}
      onKeyDown={event => {
        if (event.nativeEvent.isComposing) return;
        if (!['ArrowDown', 'ArrowUp', 'Enter'].includes(event.key)) return;
        event.preventDefault();
        event.stopPropagation();
        if (current && event.key === 'Enter') pick(current);
        else if (current) setIndex((index + (event.key === 'ArrowDown' ? 1 : -1) + matches.length) % matches.length);
      }}/>
    <IconButton icon="close" label="Close search" onClick={close}/>
    <div id={id} role="listbox" aria-label="Assets" className="mention-list">
      {matches.map(row => <div key={row.asset_id} role="option" id={id + row.asset_id} aria-selected={row === current} onClick={() => pick(row)}>
        <AssetTitle asset={row}/><span className="muted">{row.asset_id}</span>
      </div>)}
    </div>
    {!matches.length && query && <span className="muted">No matches</span>}
  </div>;
}

type ReviewProgress = { url: string; text: string; conflict?: string };

function ProgressLine({ text, conflict }: ReviewProgress) {
  if (!conflict) return <span className="muted">{text}</span>;
  const letters = Array.from(conflict);
  const tail = letters.length > 12 ? letters.slice(-9).join('') : '';
  return <span className="muted" title={conflict}>
    <span className="visually-hidden">{text}</span>
    <span aria-hidden="true" className="progress-start">{tail ? text.slice(0, -tail.length) : text}</span>
    <span aria-hidden="true">{tail}</span>
  </span>;
}

function AssetSection({ heading, progress, id, open, expanded, result: { lines, more, total }, toggle, show, triggerButton, remove, busy }: {
  heading: string; progress?: ReviewProgress; id: string; open: boolean; expanded: boolean; result: ReturnType<typeof assetLines>;
  toggle: () => void; show: () => void; triggerButton?: React.ReactNode; remove?: (row: TicketAsset) => void; busy?: boolean;
}) {
  return !!lines.length && <section data-incoming={heading === 'Linked from' || undefined} className="ticket-asset-lists" aria-label={heading}>
    <div className="asset-heading"><h3>
      <button type="button" className="rows-toggle" aria-expanded={open} aria-controls={id} onClick={toggle}>
        {heading}<small>{total}</small><Icon name="next"/>
      </button>
    </h3>{triggerButton}</div>
    <div id={id} hidden={!open}>
      <ul>{lines.map(({ key, title, asset, href, icon, row }) => <li key={key} className={progress && progress.url === href ? 'updating-pull' : undefined}>
        <a href={asset ? assetHref(asset) : href} title={asset ? title + ' · ' + asset.asset_id : title} download={icon === 'download' || undefined}
          target={icon === 'pullRequest' ? '_blank' : undefined} rel={icon === 'pullRequest' ? 'noopener noreferrer' : undefined}>
          {asset ? <AssetTitle asset={asset}/> : <span className="asset-title"><span role="img" aria-label={icon === 'pullRequest' ? 'GitHub' : 'ZIP'}><Icon name={icon}/></span><span>{title}</span></span>}
          <small>{asset ? <span className="ticket-id">{asset.asset_id}</span> : row.state && row.state[0].toUpperCase() + row.state.slice(1)}</small>
          <span>{row.by && <Face name={row.by.name || row.by.id} agent={row.by.kind === 'agent'}/>}</span>
        </a>
        {progress && progress.url === href && <ProgressLine {...progress}/>}
        {remove && asset && row.removable && <IconButton icon="close" label={`Remove ${title} from ticket`} disabled={busy} onClick={() => remove(row)}/>}
      </li>)}</ul>
      {!!more && <button type="button" className="quiet" aria-expanded={expanded} onClick={show}>{expanded ? 'Show fewer' : `Show ${more} more`}</button>}
    </div>
  </section>;
}

export function LinkedFrom({ id }: { id?: string }) {
  const { assets, incomplete } = useAssetLinks('linked_from', id);
  return <Incoming assets={assets} incomplete={incomplete}/>;
}

export function Incoming({ assets, incomplete }: { assets: LinkedAsset[]; incomplete: boolean }) {
  const section = useId();
  const [open, setOpen] = useState(true);
  const [expanded, setExpanded] = useState(false);
  const rows = assets.map(asset => ({ ...asset, at: '', removable: false }));
  const missing = incomplete ? 'Some links may be missing.' : '';
  useAnnounce(missing);
  return <>
    <AssetSection heading="Linked from" id={section} open={open} expanded={expanded} result={assetLines(rows, expanded)}
      toggle={() => setOpen(!open)} show={() => setExpanded(!expanded)}/>
    {missing && <p className="muted">{missing}</p>}
  </>;
}

export function useTicketAssets(thread: Thread, project: string, editable: boolean, csrf: string, changed: (ticket: string) => Promise<boolean>, progress?: ReviewProgress) {
  const idPrefix = useId();
  const [folded, setFolded] = useState(() => ({ changed: assetFolded('changed'), mentioned: assetFolded('mentioned') }));
  const [showAll, setShowAll] = useState({ changed: false, mentioned: false });
  const [search, setSearch] = useState(false);
  // The change stays on top of the list until a read that started after it arrives.
  const [pending, setPending] = useState<{ id: string; added?: TicketAsset }>();
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);
  const [undo, setUndo] = useState<TicketAsset>();
  const [error, setError] = useState('');
  const trigger = useRef<HTMLButtonElement>(null);
  const undoButton = useRef<HTMLButtonElement>(null);
  const rows = pending ? changeAsset(thread.assets, pending.id, pending.added) : thread.assets ?? [];
  const changedRows = assetLines(rows, showAll.changed);
  const mentionedRows = assetLines(rows, showAll.mentioned, 'mentioned');
  useAnnounce(error, 'assertive');
  useEffect(() => {
    if (!undo) return;
    if (trigger.current === document.activeElement) undoButton.current?.focus();
    const timer = window.setTimeout(() => {
      if (undoButton.current === document.activeElement) trigger.current?.focus({ preventScroll: true });
      setUndo(undefined);
    }, 8000);
    return () => window.clearTimeout(timer);
  }, [undo]);
  // Every read brings a new list, also an empty one.
  useEffect(() => { if (!saving.current) setPending(undefined); }, [thread.assets]);
  function close() {
    refocus.current = true;
    setSearch(false);
    trigger.current?.focus({ preventScroll: true });
  }
  async function change(row: TicketAsset, add: boolean) {
    const id = row.asset_id;
    if (!editable || busy || !id || (add && rows.some(item => item.asset_id === id))) return;
    close();
    if (add) setFolded(current => ({ ...current, [row.group ?? 'mentioned']: false }));
    setError('');
    setUndo(undefined);
    setPending({ id, added: add ? row : undefined });
    setBusy(saving.current = true);
    try {
      await api(`/v1/threads/${encodeURIComponent(thread.id)}/assets/${encodeURIComponent(id)}`,
        { method: add ? 'PUT' : 'DELETE', signal: AbortSignal.timeout(15000) }, csrf);
      const late = new Promise<boolean>(done => { window.setTimeout(done, 10000, false); });
      if (await Promise.race([changed(thread.id), late])) setPending(undefined);
      if (!add) setUndo(row);
      announce(add ? 'Asset added.' : 'Asset removed. Undo available.');
    } catch (err) {
      const next = (err as ApiError).status === 404 ? 'Check access.' : 'Try again.';
      setError(`Could not ${add ? 'add' : 'remove'} asset. ${next}`);
      setPending(undefined);
      // The server may have saved it although the answer got lost.
      void changed(thread.id);
    } finally {
      setBusy(saving.current = false);
    }
  }
  const hasMentioned = !!mentionedRows.lines.length;
  // The button stands beside the list's name once there is one, so an add or a remove can move it.
  const refocus = useRef(false);
  useLayoutEffect(() => {
    if (refocus.current && document.activeElement === document.body) trigger.current?.focus({ preventScroll: true });
    refocus.current = false;
  }, [hasMentioned]);
  const triggerButton = editable && project && <IconButton ref={trigger} className="add-asset" icon="link" label="Add asset" aria-expanded={search}
    aria-disabled={busy} onClick={() => { if (!busy) setSearch(!search); }}/>;
  const section = <>
    {(['changed', 'mentioned'] as const).map(group => {
      const result = group === 'changed' ? changedRows : mentionedRows;
      const heading = group === 'changed' ? 'Changed' : 'Mentioned';
      const expanded = showAll[group];
      const id = idPrefix + group;
      const open = !folded[group];
      return <AssetSection key={group} progress={group === 'changed' ? progress : undefined} heading={heading} id={id} open={open} expanded={expanded} result={result}
        toggle={() => { setFolded({ ...folded, [group]: open }); saveAssetFold(group, open); }}
        show={() => setShowAll({ ...showAll, [group]: !expanded })} triggerButton={group === 'mentioned' && triggerButton}
        busy={busy} remove={editable ? row => void change(row, false) : undefined}/>;
    })}
    <LinkedFrom key={thread.asset_id} id={thread.asset_id}/>
    {editable && search && <AssetSearch project={project} excluded={new Set([thread.asset_id, ...rows.map(row => row.asset_id)])}
      close={close} pick={row => void change({ ...row, group: 'mentioned', at: '', removable: true }, true)}/>}
    {editable && undo && !rows.some(row => row.asset_id === undo.asset_id) && <div className="ticket-undo" data-message="note">Asset removed.<button ref={undoButton} className="quiet" type="button" onClick={() => void change(undo, true)}>Undo</button></div>}
    {error && <div className="discussion-error" data-message="error">{error}</div>}
  </>;
  return { section, trigger: !hasMentioned && triggerButton, lines: folded.changed ? [] : changedRows.lines };
}
