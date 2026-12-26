import { useRef, useState } from 'react';
import { CardPopover, moveFocus } from './card-popover';
import { Icon, IconButton } from './icons';
import { pageTypes, typeOf, type PageType } from './page-types';

// PageTypeMark is the picture of a page's type beside its title.
export function PageTypeMark({ type }: { type?: string }) {
  const { value, name, icon } = typeOf(type);
  return <span className="row-mark" data-type={value} role="img" aria-label={name} title={name}><Icon name={icon} /></span>;
}

// PageTypeFilter narrows a list to one type. A list whose pages all have the same type has nothing to choose.
export function PageTypeFilter({ types, value, onPick }: { types: (string | undefined)[]; value: PageType | null; onPick: (value: PageType | null) => void }) {
  const shown = pageTypes.filter((type) => types.some((each) => typeOf(each) === type));
  if (shown.length < 2) return null;
  return <div className={`every-kinds page-types${value ? ' filtered' : ''}`} role="group" aria-label="Type">
    {[{ value: null, many: 'All' }, ...shown].map((option) => <button key={option.many} type="button" aria-pressed={option.value === value} onClick={() => onPick(option.value)}>{option.many}</button>)}
  </div>;
}

// PageTypeButton shows the type of an open or a new page and opens the menu that changes it.
export function PageTypeButton({ type, disabled, onPick, showName }: { type: PageType; disabled: boolean; onPick: (type: PageType) => void; showName?: boolean }) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const { name, icon } = typeOf(type);
  return <>
    {showName ? <button type="button" ref={button} className="page-type" aria-label={`Type: ${name}`} disabled={disabled} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)}>{name}</button>
      : <IconButton ref={button} icon={icon} label={`Type: ${name}`} className="page-type" data-type={type} disabled={disabled} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)} />}
    {open && <CardPopover label="Type" anchor={() => button.current} returnFocus={() => button.current} onClose={() => setOpen(false)}>
      <div role="menu" aria-label="Type" className="assignee-menu" onKeyDown={(event) => moveFocus(event, '[role="menuitemradio"]')}>
        {pageTypes.map((row) => <button key={row.value} type="button" role="menuitemradio" aria-checked={row.value === type} className="assignee-option"
          onClick={() => { setOpen(false); if (row.value !== type) onPick(row.value); }}>
          <Icon name={row.icon} /><span className="assignee-option-name">{row.name}</span>{row.value === type && <Icon name="check" />}
        </button>)}
      </div>
    </CardPopover>}
  </>;
}
