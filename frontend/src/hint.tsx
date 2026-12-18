import { IconButton } from './icons';

export function Hint({ id, label, children }: { id: string; label: string; children: string }) {
  return <>
    <IconButton icon="info" label={label} title={label} popoverTarget={id} aria-describedby={id}/>
    <span className="field-hint" id={id} popover="auto">{children}</span>
  </>;
}
