import { Children, isValidElement, useContext, useEffect, useImperativeHandle, useRef, useState, type ComponentPropsWithRef, type KeyboardEvent } from 'react';
import { useAnnounce } from './announcer';
import { phoneLayout } from './app-shell';
import { Icon } from './icons';
import { Sheet, useLayer, useOutsidePointer } from './layer';
import { useNarrowScreen } from './phone-fold';
import { FolderName, useFolderLabel, type FolderLabel } from './folder-names';
import { LimitedProjectsContext, ProjectLock } from './project-lock';
import { ProjectMark, type Mark } from './project-pictures';

const noMatchText = 'No projects found.';

// Look is how a choice is drawn where its text alone is not enough: a picture before it, or "Project / Folder".
export type Look = { mark?: Mark; label?: FolderLabel };
// projects is set when the choices are folders by alias, so one in a project says which and a limited one shows its lock.
type Props = ComponentPropsWithRef<'select'> & { listboxLabel: string; searchable?: boolean; projects?: boolean; triggerLabel?: string; look?: (value: string) => Look | undefined };

// Keep a native field for form data, validation, resets and change listeners.
export function Select({ listboxLabel: label, searchable, projects, triggerLabel, look, id, ref, onChange, ...props }: Props) {
  const phone = useNarrowScreen(phoneLayout);
  const wrapper = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const field = useRef<HTMLSelectElement>(null);
  useImperativeHandle(ref, () => field.current!, []);
  const [choice, setChoice] = useState(props.defaultValue);
  useEffect(() => {
    const form = field.current?.form;
    const reset = () => setChoice(props.defaultValue);
    form?.addEventListener('reset', reset);
    return () => form?.removeEventListener('reset', reset);
  }, [props.defaultValue]);
  const list = useRef<HTMLDivElement>(null);
  const search = useRef({ prefix: '', time: 0 });
  const [open, setOpen] = useState(false);
  const [above, setAbove] = useState(false);
  const options = Children.toArray(props.children).flatMap(child =>
    isValidElement<ComponentPropsWithRef<'option'>>(child) ? [child.props] : []);
  const selected = options.find(option => option.value === (props.value ?? choice)) ?? options[0];
  const enabled = options.filter(option => !option.disabled);
  const canSearch = searchable && enabled.length > 7;
  const limited = useContext(LimitedProjectsContext);
  const locked = projects && !!selected && limited.includes(String(selected.value));
  const [query, setQuery] = useState('');
  const folderLabel = useFolderLabel();
  const lookOf = ({ value }: { value?: unknown }): Look | undefined => look ? look(String(value)) : projects && value ? { label: folderLabel(String(value)) } : undefined;
  const draw = (option: ComponentPropsWithRef<'option'>, valueID?: string) => {
    const { mark, label } = lookOf(option) ?? {};
    return <>{mark && <ProjectMark mark={mark}/>}<span className="assignee-option-name" id={valueID}>{label?.project ? <FolderName label={label}/> : option.children}</span></>;
  };
  // A folder in a project is also found by its own name and its alias.
  const wordsOf = (option: ComponentPropsWithRef<'option'>) => {
    const label = lookOf(option)?.label;
    return [Children.toArray(option.children).join(''), ...(label?.project ? [label.folder, label.alias] : [])].map(word => word.toLowerCase());
  };
  const choices = enabled.filter(option => !canSearch || wordsOf(option).some(word => word.includes(query.trim().toLowerCase())));
  const noMatch = open && !choices.length;
  useAnnounce(noMatch && noMatchText);
  const close = () => setOpen(false);
  // A phone opens its keyboard over the list when the search has focus, so there the list has it first.
  const active = () => (phone ? null : list.current?.querySelector('input')) ?? list.current?.querySelector<HTMLElement>('[aria-selected="true"]') ?? list.current?.querySelector<HTMLElement>('[role="option"]');
  const restore = () => trigger.current;
  useLayer(list, open && !phone, { close, initialFocus: active, returnFocus: restore });
  useOutsidePointer(wrapper, open && !phone, close);

  function show() {
    const button = trigger.current!;
    const bounds = button.getBoundingClientRect();
    const dialog = button.closest('dialog')?.getBoundingClientRect();
    setAbove(bounds.top - (dialog?.top ?? 0) > (dialog?.bottom ?? window.innerHeight) - bounds.bottom);
    setQuery('');
    search.current.prefix = '';
    setOpen(true);
  }

  function pick(index: number) {
    if (!choices[index]) return;
    const select = field.current!;
    select.value = String(choices[index].value);
    close();
    trigger.current?.focus({ preventScroll: true });
    select.dispatchEvent(new Event('change', { bubbles: true }));
  }

  function move(event: KeyboardEvent) {
    const items = Array.from(list.current!.querySelectorAll<HTMLElement>('[role="option"]'));
    const index = items.indexOf(document.activeElement as HTMLElement);
    if (event.key === 'ArrowUp' && index === 0 && canSearch) {
      event.preventDefault();
      list.current!.querySelector('input')?.focus();
      return;
    }
    let next: number;
    if (event.key === 'ArrowDown') next = Math.min(index + 1, items.length - 1);
    else if (event.key === 'ArrowUp') next = Math.max(index - 1, 0);
    else if (event.key === 'Home') next = 0;
    else if (event.key === 'End') next = items.length - 1;
    else if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      pick(index);
      return;
    } else if (event.key.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey) {
      const prefix = (event.timeStamp - search.current.time < 600 ? search.current.prefix : '') + event.key.toLowerCase();
      search.current = { prefix, time: event.timeStamp };
      next = choices.findIndex(option => wordsOf(option).some(word => word.startsWith(prefix)));
    } else return;
    event.preventDefault();
    items[next]?.focus();
  }

  const rows = <div ref={list} className="assignee-menu select-list"
    onBlur={event => { if (!phone && !event.currentTarget.contains(event.relatedTarget)) close(); }}>
    {canSearch && <input type="search" placeholder="Find a project" aria-label="Find a project" value={query}
      onChange={event => setQuery(event.target.value)} onKeyDown={event => {
        if (event.key === 'ArrowDown') move(event);
        if (event.key === 'Enter') { event.preventDefault(); if (query.trim()) pick(0); }
      }}/>}
    {noMatch && <p className="muted">{noMatchText}</p>}
    <div id={`${id}-list`} role="listbox" aria-label={label} onKeyDown={move}>
    {choices.map((option, index) => <div role="option" key={String(option.value)} className="assignee-option" tabIndex={-1}
      aria-selected={option === selected} onFocus={event => event.currentTarget.scrollIntoView({ block: 'nearest' })} onClick={() => pick(index)}>
      {draw(option)}{projects && <ProjectLock name={String(option.value)}/>}{option === selected && <Icon name="check" />}
    </div>)}
    </div>
  </div>;
  return <div ref={wrapper} className={`select-picker${above ? ' above' : ''}`}>
    <select {...props} ref={field} hidden onChange={event => { if (props.value === undefined) setChoice(event.target.value); onChange?.(event); }} onInvalid={event => { event.preventDefault(); trigger.current?.focus(); show(); }} />
    <button type="button" className="secondary select-trigger" ref={trigger} id={id} aria-label={triggerLabel} disabled={props.disabled || !enabled.length}
      aria-haspopup={phone ? 'dialog' : 'listbox'} aria-expanded={open} aria-controls={open ? `${id}-list` : undefined}
      aria-describedby={[`${id}-value`, locked && `${id}-lock`, props['aria-describedby']].filter(Boolean).join(' ')} onMouseDown={event => { if (open) event.preventDefault(); }} onClick={open ? close : show} onKeyDown={event => {
        if (event.key === 'ArrowUp' || event.key === 'ArrowDown') { event.preventDefault(); show(); }
      }}>
      {draw(selected ?? {}, `${id}-value`)}{locked && <ProjectLock id={`${id}-lock`} name={String(selected.value)}/>}<Icon name="chevronDown" />
    </button>
    {open && !phone && rows}
    {open && phone && <Sheet open className="assignee-sheet" label={label} onClose={close} initialFocus={active} returnFocus={restore}>
      <h2>{label}</h2>{rows}
    </Sheet>}
  </div>;
}
