import { useState } from 'react';
import type { ReactNode } from 'react';
import { announce } from './announcer';

type NameProps = { name: string; csrf: string; saved: (name: string) => void };

// AccountName lets the signed-in person change the name other people see for them.
export function AccountName(props: NameProps) {
  return <NameForm {...props} id="account-name" className="account-section github-settings" label={<label htmlFor="account-name">Your name</label>} path="/ui/api/v1/account/name" action="Save name" done="Name saved." failure="Your name was not saved. Try again."/>;
}

// NameForm is one name with its own save button. The server says what is wrong with a name.
export function NameForm({ name, csrf, saved, id, collapsed, className, label, path, action, done, failure }: NameProps & { id: string; collapsed?: boolean; className?: string; label: ReactNode; path: string; action: string; done: string; failure: string }) {
  const [value, setValue] = useState(name);
  // A name saved in another tab replaces the one here, unless the person is typing a new one.
  const [known, setKnown] = useState(name);
  if (known !== name) {
    setKnown(name);
    if (value === known) setValue(name);
  }
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function save() {
    setBusy(true);
    setError('');
    try {
      const response = await fetch(path, {
        method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify({ name: value }),
      });
      if (!response.ok) {
        const reply = await response.json().catch(() => null) as { error?: { message?: string } } | null;
        const message = reply?.error?.message || failure;
        setError(message);
        announce(message, 'assertive');
        return;
      }
      const result: { name: string } = await response.json();
      saved(result.name);
      setValue(result.name);
      announce(done);
    } catch {
      setError(failure);
      announce(failure, 'assertive');
    } finally {
      setBusy(false);
    }
  }
  const message = error && <p id={`${id}-error`} className="entry-field-error" data-message="error">{error}</p>;
  if (collapsed) return message || null;
  return <form className={`${className ? `${className} ` : ''}account-name`} onSubmit={event => { event.preventDefault(); void save(); }}>
    {label}
    <div className="account-name-row"><input id={id} value={value} onChange={event => setValue(event.target.value)} disabled={busy} aria-invalid={!!error} aria-describedby={error ? `${id}-error` : undefined}/>
      <button type="submit" aria-busy={busy || undefined} disabled={busy || value.trim() === name}>{busy ? 'Saving…' : action}</button></div>
    {message}
  </form>;
}
