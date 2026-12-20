import type { ComponentPropsWithRef } from 'react';
import { Icon } from './icons';

export function Select(props: ComponentPropsWithRef<'select'>) {
  return <span className="select-field">
    <select {...props} />
    <Icon name="chevronDown" />
  </span>;
}
