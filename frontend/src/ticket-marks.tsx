import { useId, useRef, useState } from 'react';
import { Icon, IconButton } from './icons';
import { CardPopover, moveFocus } from './card-popover';
import type { ThreadAssign } from './assignee-picker';
import type { Thread } from './thread-card';
import { priorities, priorityName, type Priority } from './board-order';
import { maxLabelLength, maxLabels, movable, sameLabel, saveLabels, savePriority, useTicketFields } from './ticket-fields';
import './board-kanban.css';

// Each priority has its own shape, so it never depends on colour: a filled diamond with a mark, a filled triangle
// pointing up, a level bar, and an open triangle pointing down. The urgent mark is cut wide enough to read at 16px.
const shapes: Record<Priority, { path: string; filled: boolean }> = {
  urgent: { path: 'M9.9 1.4a3 3 0 0 1 4.2 0l8.5 8.5a3 3 0 0 1 0 4.2l-8.5 8.5a3 3 0 0 1-4.2 0l-8.5-8.5a3 3 0 0 1 0-4.2z M10.4 6.6v5.8a1.6 1.6 0 0 0 3.2 0V6.6a1.6 1.6 0 0 0-3.2 0z M10.3 17.3a1.7 1.7 0 1 0 3.4 0 1.7 1.7 0 1 0-3.4 0z', filled: true },
  high: { path: 'M9.8 4.6a2.5 2.5 0 0 1 4.4 0l7 12.2a2.5 2.5 0 0 1-2.2 3.7H5a2.5 2.5 0 0 1-2.2-3.7z', filled: true },
  medium: { path: 'M5.5 9.5h13a2.5 2.5 0 0 1 0 5h-13a2.5 2.5 0 0 1 0-5z', filled: true },
  low: { path: 'M5.9 5.5h12.2a1.8 1.8 0 0 1 1.5 2.7l-6.1 9.9a1.8 1.8 0 0 1-3 0L4.4 8.2a1.8 1.8 0 0 1 1.5-2.7z', filled: false },
};

export function PriorityMark({ value }: { value?: Priority }) {
  // With no priority it is the High mark left empty.
  if (!value) return <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinejoin="round"><path d={shapes.high.path}/></svg>;
  const { path, filled } = shapes[value];
  return <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill={filled ? 'currentColor' : 'none'} fillRule="evenodd" stroke={filled ? 'none' : 'currentColor'} strokeWidth="2" strokeLinejoin="round"><path d={path}/></svg>;
}

// CardPriority is the mark on a card; its words are the accessible name and tooltip.
export function CardPriority({ value }: { value?: Priority }) {
  const name = priorityName(value);
  return name ? <span className="ticket-priority" role="img" aria-label={`${name} priority`} title={`${name} priority`} data-priority={value}><PriorityMark value={value}/></span> : null;
}

// CardLabels shows at most two labels, then how many more there are. When a card is narrow, card-fit.ts hides the second
// label and the count takes its place, then all of them: a count alone would say nothing.
export function CardLabels({ labels }: { labels?: string[] }) {
  if (!labels?.length) return null;
  const more = (shown: number) => labels.length > shown && <span className="label-more" data-shown={shown} title={labels.slice(shown).join(', ')}>
    <span aria-hidden="true">+{labels.length - shown}</span><span className="visually-hidden">{labels.slice(shown).join(', ')}</span>
  </span>;
  return <span className="ticket-labels" role="group" aria-label="Labels">
    {labels.slice(0, 2).map((label) => <span className="label-chip" key={label}>{label}</span>)}
    {labels.length > 1 && more(1)}
    {more(2)}
  </span>;
}

export function PriorityMenu({ value, onPick }: { value?: Priority; onPick: (value: Priority | undefined) => void }) {
  const rows: { value?: Priority; name: string }[] = [{ name: 'No priority' }, ...priorities];
  return <div role="menu" aria-label="Priority" className="assignee-menu" onKeyDown={(event) => moveFocus(event, '[role="menuitemradio"]')}>
    {rows.map((row) => <button key={row.name} type="button" role="menuitemradio" aria-checked={row.value === value} className="assignee-option" onClick={() => onPick(row.value)}>
      <PriorityMark value={row.value}/><span className="assignee-option-name">{row.name}</span>{row.value === value && <Icon name="check"/>}
    </button>)}
  </div>;
}

// clean turns typed text into a label: control characters and extra spaces go, and it is cut to the longest allowed.
const clean = (text: string) => Array.from(text.replace(/[\p{Cc}\s]+/gu, ' ').trim()).slice(0, maxLabelLength).join('').trim();

// LabelPicker adds and removes labels: a field that filters the labels already on the board and creates a new one from
// the typed text. It stays open, so several labels take one visit.
export function LabelPicker({ value, known, onChange }: { value: string[]; known: string[]; onChange: (labels: string[]) => void }) {
  const id = useId();
  const [text, setText] = useState('');
  const [active, setActive] = useState(0);
  const typed = clean(text);
  const names = [...value, ...known.filter((name) => !value.some((own) => sameLabel(own, name)))];
  const has = (name: string) => value.some((own) => sameLabel(own, name));
  const matches = names.filter((name) => name.toLowerCase().includes(typed.toLowerCase()));
  const create = typed && !names.some((name) => sameLabel(name, typed)) ? typed : '';
  const full = value.length >= maxLabels;
  const options = [...matches.map((name) => ({ name, on: has(name), create: false })), ...(create ? [{ name: create, on: false, create: true }] : [])];
  const index = Math.min(active, options.length - 1);
  function toggle(option: { name: string; on: boolean }) {
    if (!option.on && full) return;
    onChange(option.on ? value.filter((name) => !sameLabel(name, option.name)) : [...value, option.name]);
    setText('');
    setActive(0);
  }
  return <div className="label-picker">
    <div className="command-search"><Icon name="search"/><input type="text" role="combobox" data-autofocus aria-label="Find or create a label" placeholder="Find or create a label" autoComplete="off" value={text}
      aria-expanded="true" aria-controls={`${id}-list`} aria-activedescendant={options.length ? `${id}-${index}` : undefined} aria-describedby={full ? `${id}-full` : undefined}
      onChange={(event) => { setText(event.target.value); setActive(0); }}
      onKeyDown={(event) => {
        if (event.nativeEvent.isComposing || !options.length) return;
        if (event.key === 'ArrowDown') setActive((index + 1) % options.length);
        else if (event.key === 'ArrowUp') setActive((index || options.length) - 1);
        else if (event.key === 'Enter') toggle(options[index]);
        else return;
        event.preventDefault();
      }}/></div>
    {full && <p id={`${id}-full`} className="muted label-full">{maxLabels} labels at most</p>}
    <div role="listbox" aria-multiselectable="true" aria-label="Labels" id={`${id}-list`} className="assignee-menu">
      {options.map((option, at) => <div key={option.create ? '\n' : option.name} id={`${id}-${at}`} role="option" aria-selected={option.on} aria-disabled={!option.on && full}
        className="assignee-option" data-active={at === index} ref={(element) => { if (at === index && active) element?.scrollIntoView({ block: 'nearest' }); }}
        onPointerDown={(event) => { if (event.pointerType === 'mouse') event.preventDefault(); }} onClick={() => toggle(option)}>
        <span className="assignee-option-name">{option.create ? `Create “${option.name}”` : option.name}</span>{option.on && <Icon name="check"/>}
      </div>)}
    </div>
  </div>;
}

// TicketMarks is the ticket sheet's line for priority and labels. Older servers keep neither, so it is left out there.
export function TicketMarks({ thread: saved, assign, canEdit, expanded }: { expanded?: boolean; thread: Thread; assign: ThreadAssign; canEdit: boolean }) {
  const thread = useTicketFields()(saved);
  const [open, setOpen] = useState<'priority' | 'labels' | null>(null);
  const [keepPriority, setKeepPriority] = useState(false);
  const priority = useRef<HTMLButtonElement>(null);
  const labels = useRef<HTMLButtonElement>(null);
  const name = priorityName(thread.priority);
  if (!movable(saved)) return null;
  if (!canEdit && !name && !thread.labels?.length) return null;
  if (!canEdit) return <div className="ticket-marks"><CardPriority value={thread.priority}/>{thread.labels?.map((label) => <span className="mark-chip" key={label}>{label}</span>)}</div>;
  const close = () => setOpen(null);
  const button = open === 'priority' ? priority : labels;
  return <div className="ticket-marks">
    {(name || expanded || keepPriority) && <button ref={priority} data-mark="priority" type="button" className="mark-chip mark-priority" data-priority={thread.priority} aria-haspopup="menu" aria-expanded={open === 'priority'} aria-label={name ? `${name} priority` : 'Set priority'} title={name ? `${name} priority` : 'Set priority'} onClick={() => setOpen(open === 'priority' ? null : 'priority')}>{name || 'Priority'}</button>}
    {/* A label opens the same list as the button beside it, so it is as easy to press on a phone. */}
    {thread.labels?.map((label) => <button key={label} type="button" className="mark-chip mark-label" aria-haspopup="dialog" onClick={() => setOpen('labels')}>{label}</button>)}
    {(expanded || !!thread.labels?.length || open === 'labels') && <IconButton ref={labels} data-mark="labels" icon="tag" label="Edit labels" aria-haspopup="dialog" aria-expanded={open === 'labels'} onClick={() => setOpen(open === 'labels' ? null : 'labels')}/>}
    {open && <CardPopover key={open} label={open === 'priority' ? 'Priority' : 'Labels'} anchor={() => button.current} returnFocus={() => button.current} onClose={close}>
      {open === 'priority'
        ? <PriorityMenu value={thread.priority} onPick={(value) => { setKeepPriority(!value); close(); if (value !== thread.priority) void savePriority(thread, value, assign); }}/>
        : <LabelPicker value={thread.labels ?? []} known={assign.labels ?? []} onChange={(value) => void saveLabels(thread, value, assign)}/>}
    </CardPopover>}
  </div>;
}
