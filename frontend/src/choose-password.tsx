import { useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { announce, useAnnounce } from './announcer';
import { EntryPage, PasswordField, passwordProblem, tooManyTries, unreachable } from './entry-page';

// Server codes for a password change, turned into plain sentences; unknown codes keep the server's message.
const friendly: Record<string, string> = {
  invalid_password: 'Use a new password of at least 16 characters.',
  changed_elsewhere: 'Your password was changed somewhere else. Sign out, then sign in again.',
  unavailable: 'Factory could not save the new password. Try again.',
};
const startingWords: Record<string, string> = {
  missing: 'Enter the starting password you signed in with.',
  wrong_password: 'The starting password is not right. Check the copy you were given.',
  same_password: 'Choose a password that is different from the starting password.',
};
const ownWords: Record<string, string> = {
  missing: 'Enter your current password.',
  wrong_password: 'That is not your current password. Try again.',
  same_password: 'Choose a password that is different from the current one.',
};
type Field = 'current' | 'next' | 'form';
const fieldFor: Record<string, Field> = { current_password_needed: 'current', wrong_password: 'current', invalid_password: 'next', same_password: 'next' };

// PasswordForm changes the signed-in person's password. starting names the current one the way someone given it knows
// it; known leaves its field out, because the server saw it at the sign-in a moment ago, until the server asks for it.
function PasswordForm({ csrf, starting = false, known = false, submitLabel, onChanged, onCancel }: { csrf: string; starting?: boolean; known?: boolean; submitLabel: string; onChanged: () => void; onCancel?: () => void }) {
  const words = starting ? startingWords : ownWords;
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [ask, setAsk] = useState(!known);
  const [error, setError] = useState<{ field: Field; message: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const currentField = useRef<HTMLInputElement>(null);
  const nextField = useRef<HTMLInputElement>(null);

  // Focus moves to the field to fix once it is on the page.
  useEffect(() => {
    if (error) ({ current: currentField.current, next: nextField.current, form: null })[error.field]?.focus();
  }, [error]);
  // Someone who opened this form came to type; the page for a starting password leaves focus alone.
  useEffect(() => { if (!starting) currentField.current?.focus(); }, [starting]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    if (ask && !current) { setError({ field: 'current', message: words.missing }); return; }
    const problem = passwordProblem(next, 'new password');
    if (problem) { setError({ field: 'next', message: problem }); return; }
    if (ask && next === current) { setError({ field: 'next', message: words.same_password }); return; }
    setError(null);
    setBusy(true);
    try {
      const response = await fetch('/ui/api/v1/account/password', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        credentials: 'same-origin',
        cache: 'no-store',
        body: JSON.stringify(ask ? { current_password: current, new_password: next } : { new_password: next }),
      });
      if (response.ok) { onChanged(); return; }
      if (response.status === 429) {
        // A lockout says how long it lasts; the server's other limit does not.
        const wait = (await response.text()).trim();
        setError({ field: 'form', message: wait.startsWith('Too many') ? wait : tooManyTries });
        return;
      }
      const value = await response.json().catch(() => ({}));
      const code: string = value.error?.code || '';
      if (code === 'current_password_needed') setAsk(true);
      if (code === 'changed_elsewhere') { setCurrent(''); setNext(''); }
      const message = code === 'current_password_needed' ? words.missing : words[code] || friendly[code] || value.error?.message || 'Factory could not change the password. Try again.';
      setError({ field: fieldFor[code] ?? 'form', message });
    } catch {
      setError({ field: 'form', message: unreachable });
    } finally {
      setBusy(false);
    }
  }

  useAnnounce(error?.message, 'assertive');
  const change = (field: Field, set: (value: string) => void) => (value: string) => { set(value); if (error?.field === field) setError(null); };
  const errorAt = (field: Field) => error?.field === field ? error.message : undefined;
  return <form className="password-form" onSubmit={submit} noValidate>
    {ask && <PasswordField id={starting ? 'starting-password' : 'current-password'} name="current_password" label={starting ? 'Starting password' : 'Current password'} value={current} onChange={change('current', setCurrent)} error={errorAt('current')} readOnly={busy} inputRef={currentField}/>}
    <PasswordField id="new-password" name="new_password" label="New password" choosing value={next} onChange={change('next', setNext)} error={errorAt('next')} readOnly={busy} inputRef={nextField}/>
    {error?.field === 'form' && <p className="error" data-message="error">{error.message}</p>}
    <div className="actions">
      <button type="submit" aria-busy={busy || undefined} aria-disabled={busy}>{busy ? 'Saving…' : submitLabel}</button>
      {onCancel && <button type="button" className="secondary" onClick={onCancel}>Cancel</button>}
    </div>
  </form>;
}

// ChoosePasswordPage is the only screen a person with a starting password sees until they choose their own password.
export function ChoosePasswordPage({ csrf, known, onChanged, onSignOut }: { csrf: string; known: boolean; onChanged: () => void; onSignOut: () => void }) {
  return <EntryPage titleID="choose-password-title" title="Choose your password" mark="key" foot={<button type="button" className="link-button" onClick={onSignOut}>Sign out</button>}>
    <p className="entry-lead">Someone else has seen your starting password.</p>
    <PasswordForm csrf={csrf} starting known={known} submitLabel="Save password" onChanged={onChanged}/>
  </EntryPage>;
}

// PasswordSettings is the Password section of the Account page. Factory never writes the server's password file, so
// someone whose password is set there is told that instead of offered a change.
export function PasswordSettings({ csrf, change, operator, onChanged }: { csrf: string; change: 'here' | 'password_file'; operator: boolean; onChanged: () => void }) {
  const [open, setOpen] = useState(false);
  const [changed, setChanged] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const returnFocus = useRef(false);
  useEffect(() => {
    if (!open && returnFocus.current) button.current?.focus();
    returnFocus.current = open;
  }, [open]);
  const done = "Password changed. You're still signed in here. Your other browsers were signed out.";
  return <section className="account-section github-settings password-settings" aria-labelledby="password-settings-title">
    <h2 id="password-settings-title">Password</h2>
    {change === 'password_file' ? <p>{operator
      ? <>Your password is set in the server's password file, so you can't change it here. The server configuration names that file under <code>web_ui.password_file</code>.</>
      : "Your password is set in a file on the server, so you can't change it here. Ask your Factory admin to change it."}</p>
      : open ? <>
        <p>Your other browsers will be signed out. This one stays signed in.</p>
        <PasswordForm csrf={csrf} submitLabel="Save password" onChanged={() => { onChanged(); setOpen(false); setChanged(true); announce(done); }} onCancel={() => setOpen(false)}/>
      </> : <>
        {changed && <p data-message="note">{done}</p>}
        <div className="actions"><button type="button" className="secondary" ref={button} onClick={() => { setChanged(false); setOpen(true); }}>Change password</button></div>
      </>}
  </section>;
}
