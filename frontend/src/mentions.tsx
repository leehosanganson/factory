import { createContext, Fragment, useContext, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { useAssetChoices } from './asset-data';
import { AssetAnchor, assetPattern, AssetTitle, matchingAssets, type LinkedAsset } from './asset-links';
import type { DraftLink } from './draft-storage';
import { Icon } from './icons';
import { useLayer } from './layer';

import { userHref } from './route';
import { mentionMatcher, type Mention } from './user-mentions';
export type { Mention } from './user-mentions';

export const AgentRoles = createContext<ReadonlyMap<string, string>>(new Map());

function MentionIcon({ kind }: Mention) {
  return <><Icon name={kind === 'person' ? 'person' : 'code'} /><span className="visually-hidden">{kind === 'person' ? 'Person' : 'Agent'} </span></>;
}

export function mentionsAgent(body: string, choices: Mention[]) {
  if (!body.includes('@')) return false;
  const people = new Set<string>();
  for (const { item } of mentionMatcher(choices)(body.replace(assetPattern, ' '))) {
    if (item.kind === 'agent') return true;
    people.add(item.id);
    if (people.size === 10) break;
  }
  return false;
}

export function commentText(body: string, mentions?: Mention[]) {
  const parts: ReactNode[] = [];
  let end = 0;
  for (const match of body.matchAll(assetPattern)) {
    parts.push(<Fragment key={match.index}>{mentionText(body.slice(end, match.index), mentions)}<AssetAnchor label={match[1]} id={match[2]}/></Fragment>);
    end = match.index + match[0].length;
  }
  return <>{parts}{mentionText(body.slice(end), mentions)}</>;
}

// Only match the identities saved on this comment, never the current directory.
export function mentionText(body: string, mentions?: Mention[]) {
  if (!mentions?.length) return body;
  const parts: ReactNode[] = [];
  let end = 0;
  for (const match of mentionMatcher(mentions)(body)) {
    const { item, start } = match;
    parts.push(body.slice(end, start));
    end = match.end;
    parts.push(<a className="mention" key={start} href={userHref(item.kind, item.id)}>
      <span className="visually-hidden">{item.kind === 'person' ? 'Person' : 'Agent'} </span>@{item.name}
    </a>);
  }
  return [...parts, body.slice(end)];
}

// Anchor the unchanged suffix at the new caret, so repeated titles keep their own IDs.
function moveLinks(links: DraftLink[], before: string, after: string, caret: number) {
  const delta = after.length - before.length;
  let start = 0;
  while (start < caret && before[start] === after[start]) start++;
  const kept: DraftLink[] = [];
  for (const link of links) {
    const end = link.at + link.title.length + 1;
    if (link.at + delta >= caret && after.startsWith('@' + link.title, link.at + delta)) kept.push({ ...link, at: link.at + delta });
    else if (end <= start) kept.push(link);
  }
  return kept;
}

type Props = { placeholder: string; project: string; links: DraftLink[]; value: string; change: (value: string, links: DraftLink[]) => void; choices: Mention[]; answering: boolean; pending: boolean; ready: boolean; optional?: boolean };

// ready says that the button would send what is typed.
export function CommentField({ placeholder, project, links, value, change, choices, answering, pending, ready, optional = false }: Props) {
  const roles = useContext(AgentRoles);
  const input = useRef<HTMLTextAreaElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const id = useId();
  const [caret, setCaret] = useState<number>();
  // Place the caret in the same commit as the inserted mention, so fast typing cannot land before it.
  const placeCaret = useRef<number | undefined>(undefined);
  useLayoutEffect(() => {
    if (placeCaret.current === undefined || !input.current) return;
    input.current.setSelectionRange(placeCaret.current, placeCaret.current);
    placeCaret.current = undefined;
  }, [value]);
  // The box is as tall as its text, up to its greatest height in the style sheet.
  useLayoutEffect(() => {
    const field = input.current;
    if (!field) return;
    field.style.height = 'auto';
    field.style.height = `${field.scrollHeight + field.offsetHeight - field.clientHeight}px`;
  }, [value]);
  const [index, setIndex] = useState(0);
  const token = caret === undefined ? null : value.slice(0, caret).match(/(?<![^\s([{"'])@([^@\n]*)$/u);
  const inPick = token && links.some(link => link.at === token.index);
  const query = inPick ? undefined : token?.[1].toLowerCase();
  const assets = useAssetChoices(project, query);
  const people = query === undefined ? [] : choices.filter(item =>
    item.name.toLowerCase().includes(query) || item.id.toLowerCase().includes(query));
  const visible = query ? people : people.slice(0, 3);
  const matches = query === undefined ? [] : [...visible, ...matchingAssets(assets, query)];
  const open = matches.length > 0;
  const active = index < matches.length ? index : 0;
  const close = () => setCaret(undefined);
  useLayoutEffect(() => {
    const menu = list.current;
    const field = input.current;
    if (!open || !menu || !field) return;
    const viewport = window.visualViewport;
    const sheet = field.closest('.request-peek');
    const fit = () => {
      const top = Math.max(viewport?.offsetTop ?? 0, sheet?.querySelector('.peek-actions')?.getBoundingClientRect().bottom ?? 0);
      const bottom = Math.min((viewport?.offsetTop ?? 0) + (viewport?.height ?? innerHeight), sheet?.getBoundingClientRect().bottom ?? Infinity);
      const box = field.getBoundingClientRect();
      const above = box.top - top - 8;
      const below = bottom - box.bottom - 8;
      const up = above > below;
      const form = field.form!.getBoundingClientRect();
      menu.style.maxHeight = Math.max(0, Math.min(240, up ? above : below)) + 'px';
      menu.style.top = up ? 'auto' : box.bottom - form.top + 4 + 'px';
      menu.style.bottom = up ? form.bottom - box.top + 4 + 'px' : 'auto';
    };
    fit();
    window.addEventListener('scroll', fit, true);
    viewport?.addEventListener('resize', fit);
    viewport?.addEventListener('scroll', fit);
    return () => {
      window.removeEventListener('scroll', fit, true);
      viewport?.removeEventListener('resize', fit);
      viewport?.removeEventListener('scroll', fit);
    };
  }, [open, value]);
  useLayer(list, open, { close, initialFocus: 'none', leaveFocus: () => true });
  useEffect(() => {
    if (!active && list.current) list.current.scrollTop = 0;
    else list.current?.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest' });
  }, [active, open]);

  function pick(item: Mention | LinkedAsset) {
    if (!token || !input.current || caret === undefined) return;
    const asset = 'asset_id' in item;
    const duplicate = !asset && choices.some(other => other !== item && other.name.toLowerCase() === item.name.toLowerCase());
    const prefix = value.slice(0, token.index);
    const name = asset ? item.title : duplicate ? item.id : item.name;
    const before = prefix + '@' + name;
    const rest = value.slice(caret);
    const next = before + (rest.startsWith(' ') ? '' : ' ') + rest;
    const picks = moveLinks(links, value, next, next.length - rest.length);
    if (asset) {
      picks.push({ at: before.length - name.length - 1, title: name, asset_id: item.asset_id });
      picks.sort((a, b) => a.at - b.at);
    }
    change(next, picks);
    placeCaret.current = before.length + 1;
    close();
    input.current.focus();
  }

  return <>
    <div className="comment-input">
      <textarea id="thread-comment" ref={input} placeholder={answering ? undefined : placeholder}
        rows={1} data-kept required={!optional} value={value} readOnly={pending} aria-autocomplete="list"
        aria-controls={open ? id : undefined} aria-activedescendant={open ? `${id}-${active}` : undefined}
        onBlur={close} onClick={close} onChange={event => {
          const { value: next, selectionStart } = event.currentTarget;
          change(next, moveLinks(links, value, next, selectionStart));
          setCaret(event.currentTarget.selectionStart);
          setIndex(0);
        }}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing) return;
          if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
            event.preventDefault();
            close();
            event.currentTarget.form?.requestSubmit();
          } else if (open && !event.shiftKey) {
            if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
              event.preventDefault();
              setIndex((active + (event.key === 'ArrowDown' ? 1 : -1) + matches.length) % matches.length);
            } else if (event.key === 'Enter' || event.key === 'Tab') {
              event.preventDefault();
              pick(matches[active]);
            } else if (['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) close();
          } else if (event.key === 'Enter' && !event.shiftKey && !event.altKey && matchMedia('(pointer: fine)').matches) {
            // A touch keyboard has no Shift+Enter, so there Enter makes the new line.
            event.preventDefault();
            if (ready && value.trim() && !event.repeat) event.currentTarget.form?.requestSubmit();
          }
        }} />
    </div>
    {open && <div className="mention-list" id={id} ref={list} role="listbox" aria-label="Mention">
      {matches.map((item, i) => {
        const asset = 'asset_id' in item;
        const group = i === visible.length ? 'Assets' : i === 0 ? 'Users' : '';
        return <Fragment key={asset ? item.asset_id : item.kind + ':' + item.id}>
          {group && <div className="mention-heading" role="presentation">{group}</div>}
          <div id={id + '-' + i} role="option" aria-selected={i === active}
            onMouseDown={event => event.preventDefault()} onClick={() => pick(item)}>
            {asset ? <AssetTitle asset={item}/> : <><MentionIcon {...item} />{item.name}</>}
            <span className="muted">{asset ? item.asset_id : item.kind === 'agent' && roles.get(item.id) || '@' + item.id}</span>
          </div>
        </Fragment>;
      })}
    </div>}
  </>;
}
