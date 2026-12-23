import { useState } from 'react';
import { announce } from './announcer';

// AccountName lets the signed-in person change the name other people see for them.
export function AccountName({ name, csrf, saved }: { name: string; csrf: string; saved: (name: string) => void }) {
  const [value, setValue] = useState(name);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function save() {
    setBusy(true);
    setError('');
    try {
      const response = await fetch('/ui/api/v1/account/name', {
        method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify({ name: value }),
      });
      if (!response.ok) {
        const reply = await response.json().catch(() => null) as { error?: { message?: string } } | null;
        const message = reply?.error?.message || 'Your name was not saved. Try again.';
        setError(message);
        announce(message, 'assertive');
        return;
      }
      const result: { name: string } = await response.json();
      saved(result.name);
      setValue(result.name);
      announce('Name saved.');
    } catch {
      const message = 'Your name was not saved. Try again.';
      setError(message);
      announce(message, 'assertive');
    } finally {
      setBusy(false);
    }
  }
  return <form className="account-section github-settings account-name" onSubmit={event => { event.preventDefault(); void save(); }}>
    <label htmlFor="account-name">Your name</label>
    <div className="account-name-row"><input id="account-name" value={value} onChange={event => setValue(event.target.value)} disabled={busy} aria-invalid={!!error} aria-describedby={error ? 'name-error' : undefined}/>
      <button type="submit" disabled={busy || value.trim() === name}>{busy ? 'Saving…' : 'Save name'}</button></div>
    {error && <p id="name-error" className="entry-field-error" data-message="error">{error}</p>}
  </form>;
}
