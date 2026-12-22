import { useState } from 'react';
import { announce } from './announcer';

export function AdminName({ name, csrf, saved }: { name: string; csrf: string; saved: (name: string) => void }) {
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
      if (response.status === 400) {
        const message = 'Enter your name, up to 80 characters.';
        setError(message);
        announce(message, 'assertive');
        return;
      }
      if (!response.ok) throw new Error();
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
  return <form className="panel narrow github-settings admin-name" onSubmit={event => { event.preventDefault(); void save(); }}>
    <label htmlFor="admin-name">Your name</label>
    <input id="admin-name" value={value} onChange={event => setValue(event.target.value)} disabled={busy} aria-invalid={!!error} aria-describedby={error ? 'name-error' : undefined}/>
    {error && <p id="name-error" data-message="error">{error}</p>}
    <button type="submit" disabled={busy || value.trim() === name}>{busy ? 'Saving…' : 'Save name'}</button>
  </form>;
}
