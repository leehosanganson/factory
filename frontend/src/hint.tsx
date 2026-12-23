import { IconButton, type IconName } from './icons';

export function Hint({ id, label, icon = 'info', children }: { id: string; label: string; icon?: IconName; children: string }) {
  return <>
    <IconButton icon={icon} label={label} title={label} popoverTarget={id} aria-describedby={id}/>
    <span className="field-hint" id={id} popover="auto">{children}</span>
  </>;
}
