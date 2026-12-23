import { useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { useAnnounce } from './announcer';
import { EntryPage, PasswordField, passwordProblem, unreachable } from './entry-page';

// Server codes for a password change, turned into plain sentences; unknown codes keep the server's message.
const friendly: Record<string, string> = {
  wrong_password: 'The starting password is not right. Check the copy you were given.',
  same_password: 'Choose a password that is different from the starting password.',
  invalid_password: 'Use a new password of at least 16 characters.',
  changed_elsewhere: 'Your password was changed somewhere else. Sign out, then sign in again.',
  unavailable: 'Factory could not save the new password. Try again.',
};
const failure = 'Factory could not change the password. Try again.';
type Field = 'current' | 'next' | 'form';

// ChoosePasswordPage is the only screen a teammate sees until they choose their own password.
export function ChoosePasswordPage({ csrf, onChanged, onSignOut }: { csrf: string; onChanged: () => void; onSignOut: () => void }) {
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [error, setError] = useState<{ field: Field; message: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const currentField = useRef<HTMLInputElement>(null);
  const nextField = useRef<HTMLInputElement>(null);

  // fail shows the sentence at the field the teammate needs to fix and moves focus there.
  function fail(message: string, field: Field) {
    setError({ field, message });
    ({ current: currentField.current, next: nextField.current, form: null })[field]?.focus();
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    if (!current) { fail('Enter the starting password you signed in with.', 'current'); return; }
    const problem = passwordProblem(next, 'new password');
    if (problem) { fail(problem, 'next'); return; }
    if (next === current) { fail(friendly.same_password, 'next'); return; }
    setError(null);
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
        fail(message, 'current');
      } else if (code === 'wrong_password') {
        fail(message, 'current');
      } else if (code === 'invalid_password' || code === 'same_password') {
        fail(message, 'next');
      } else {
        fail(message, 'form');
      }
    } catch {
      fail(unreachable, 'form');
    } finally {
      setBusy(false);
    }
  }

  useAnnounce(error?.message, 'assertive');
  const change = (field: Field, set: (value: string) => void) => (value: string) => { set(value); if (error?.field === field) setError(null); };
  const errorAt = (field: Field) => error?.field === field ? error.message : undefined;
  return <EntryPage titleID="choose-password-title" title="Choose your password">
    <p className="entry-lead">Someone else has seen your starting password. Choose your own to continue.</p>
    <form onSubmit={submit} noValidate>
      <PasswordField id="starting-password" name="current_password" label="Starting password" value={current} onChange={change('current', setCurrent)} error={errorAt('current')} readOnly={busy} inputRef={currentField}/>
      <PasswordField id="new-password" name="new_password" label="New password" choosing value={next} onChange={change('next', setNext)} error={errorAt('next')} readOnly={busy} inputRef={nextField}/>
      {error?.field === 'form' && <p className="error" data-message="error">{error.message}</p>}
      <button type="submit" aria-disabled={busy}>{busy ? 'Saving…' : 'Save password and continue'}</button>
    </form>
    <div className="entry-foot"><button type="button" className="link-button" onClick={onSignOut}>Sign out</button></div>
  </EntryPage>;
}
