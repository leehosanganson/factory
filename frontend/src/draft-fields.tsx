import { useRef, useState } from 'react';
import { CardPopover } from './card-popover';
import { addDays, localDay } from './calendar-days';
import type { TicketDetails } from './draft-storage';
import { priorityName } from './ticket-fields';
import { LabelPicker, PriorityMenu } from './ticket-marks';
import { dueDayWords } from './thread-due-date';

export function DraftFields({ labels, details, change }: {
  labels?: string[];
  details: TicketDetails;
  change: (details: TicketDetails) => void;
}) {
  const [open, setOpen] = useState('');
  const anchor = useRef<HTMLButtonElement>(null);
  const today = localDay(new Date());
  const tomorrow = addDays(today, 1);
  const due = details.due_date;
  const current = details.labels ?? [];
  const close = () => setOpen('');
  function date(due_date: string) {
    change({ ...details, due_date });
    close();
  }
  function chip(name: string, value?: string) {
    return <button className="secondary draft-chip" type="button" aria-expanded={open === name} data-set={!!value}
      aria-label={value ? `${name}: ${value}` : name} onClick={event => {
        anchor.current = event.currentTarget;
        setOpen(open === name ? '' : name);
      }}>{value || name}</button>;
  }
  return <>
    {chip('Due', due === today ? 'Today' : due === tomorrow ? 'Tomorrow' : due ? dueDayWords(due) : '')}
    {labels && chip('Priority', priorityName(details.priority))}
    {labels && chip('Labels', current.join(', '))}
    {open && <CardPopover label={open} anchor={() => anchor.current} returnFocus={() => anchor.current} onClose={close}>
      {open === 'Priority' && <PriorityMenu value={details.priority} onPick={priority => { change({ ...details, priority }); close(); }}/>}
      {open === 'Labels' && <LabelPicker known={labels ?? []} value={current} onChange={labels => change({ ...details, labels })}/>}
      {open === 'Due' && <div className="draft-dates">
        <button type="button" className="secondary" aria-pressed={due === today} onClick={() => date(today)}>Today</button>
        <button type="button" className="secondary" aria-pressed={due === tomorrow} onClick={() => date(tomorrow)}>Tomorrow</button>
        <input type="date" aria-label="Due date" value={due || ''} onChange={event => change({ ...details, due_date: event.currentTarget.value })}/>
        {due && <button type="button" className="quiet" onClick={() => date('')}>Clear</button>}
      </div>}
    </CardPopover>}
  </>;
}
