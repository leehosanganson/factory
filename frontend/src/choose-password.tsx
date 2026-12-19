import { useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { useAnnounce } from './announcer';

// Server codes for a password change, turned into plain sentences; unknown codes keep the server's message.
const friendly: Record<string, string> = {
  wrong_password: 'The starting password is not right. Check the copy you were given.',
  same_password: 'Choose a password that is different from the starting password.',
  invalid_password: 'Use a new password of at least 16 characters.',
  changed_elsewhere: 'Your password was changed somewhere else. Sign out, then sign in again.',
  unavailable: 'Factory could not save the new password. Try again.',
};
const failure = 'Factory could not change the password. Try again.';
const minimumBytes = 16;
const maximumBytes = 1024;

// ChoosePasswordPage is the only screen a teammate sees until they choose their own password.
export function ChoosePasswordPage({ csrf, onChanged, onSignOut }: { csrf: string; onChanged: () => void; onSignOut: () => void }) {
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const currentField = useRef<HTMLInputElement>(null);
  const nextField = useRef<HTMLInputElement>(null);
  const confirmField = useRef<HTMLInputElement>(null);

  // fail shows the sentence and moves focus to the field the teammate needs to fix.
  function fail(message: string, field: HTMLInputElement | null) {
    setError(message);
    field?.focus();
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const bytes = new TextEncoder().encode(next).length;
    if (bytes < minimumBytes) { fail('Use a new password of at least 16 characters.', nextField.current); return; }
    if (bytes > maximumBytes) { fail('Use a new password of at most 1024 bytes.', nextField.current); return; }
    if (next !== confirm) { fail('The new passwords do not match. Type the same new password in both boxes.', confirmField.current); return; }
    if (next === current) { fail(friendly.same_password, nextField.current); return; }
    setError('');
    setBusy(true);
    try {
      const response = await fetch('/ui/api/v1/account/password', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        credentials: 'same-origin',
        cache: 'no-store',
        body: JSON.stringify({ current_password: current, new_password: next }),
      });
      if (response.ok) { onChanged(); return; }
      const value = await response.json().catch(() => ({}));
      const code: string = value.error?.code || '';
      const message = friendly[code] || value.error?.message || failure;
      if (code === 'changed_elsewhere') {
        setCurrent('');
        setNext('');
        setConfirm('');
        fail(message, currentField.current);
      } else if (code === 'wrong_password') {
        fail(message, currentField.current);
      } else if (code === 'invalid_password' || code === 'same_password') {
        fail(message, nextField.current);
      } else {
        setError(message);
      }
    } catch {
      setError('Could not reach Factory. Check your connection, then try again.');
    } finally {
      setBusy(false);
    }
  }

  useAnnounce(error, 'assertive');
  return (
    <>
      <header className="topbar">
        <div className="brand-group">
          <a className="brand" href="/ui">Factory</a>
          <span>Choose your password</span>
        </div>
      </header>
      <main>
        <section className="panel narrow" aria-labelledby="choose-password-title">
          <p className="eyebrow">FACTORY ACCESS</p>
          <h1 id="choose-password-title">Choose your password</h1>
          <p className="muted">Factory gave you a starting password. Choose your own password before you use Factory. Nothing else is available until you do.</p>
          <form onSubmit={submit} noValidate>
            <label htmlFor="starting-password">Starting password</label>
            <input id="starting-password" name="current_password" type="password" autoComplete="current-password" maxLength={1024} value={current} onChange={(event) => setCurrent(event.target.value)} readOnly={busy} ref={currentField}/>
            <label htmlFor="new-password">New password</label>
            <input id="new-password" name="new_password" type="password" autoComplete="new-password" maxLength={1024} value={next} onChange={(event) => setNext(event.target.value)} readOnly={busy} aria-describedby="new-password-hint" ref={nextField}/>
            <label htmlFor="confirm-password">Confirm new password</label>
            <input id="confirm-password" name="confirm_password" type="password" autoComplete="new-password" maxLength={1024} value={confirm} onChange={(event) => setConfirm(event.target.value)} readOnly={busy} ref={confirmField}/>
            <p className="muted choose-password-hint" id="new-password-hint">At least 16 characters. A few unrelated words make a strong password.</p>
            <button type="submit" className="choose-password-save" aria-disabled={busy}>{busy ? 'Saving...' : 'Save password and continue'}</button>
          </form>
          {error && <p className="error" data-message="error">{error}</p>}
          <div className="choose-password-signout"><button type="button" className="link-button" onClick={onSignOut}>Sign out</button></div>
        </section>
      </main>
    </>
  );
}
