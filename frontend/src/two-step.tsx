import { useEffect, useRef, useState } from 'react';
import type { FormEvent, Ref } from 'react';
import { QrCode } from './qr-code';
import { announce, useAnnounce } from './announcer';
import { EntryPage, unreachable } from './entry-page';
import { Icon, IconButton } from './icons';

const base = '/ui/api/v1/account/two-step';
const wrongCode = "That code didn't work. Try again.";
const unavailable = "Two-step sign-in isn't available on this server. It needs the server's secret key file, which the person who set up Factory controls.";
// Server codes the page turns into sentences; any other code keeps the server's own plain message.
const friendly: Record<string, string> = {
  wrong_code: wrongCode,
  wrong_password: 'That password is not right.',
  enrollment_expired: 'This setup has expired. Select Cancel, then start again.',
  two_step_on: 'Two-step sign-in is already on. Reload the page.',
  two_step_off: 'Two-step sign-in is already off. Reload the page.',
  two_step_unavailable: unavailable,
  changed_elsewhere: 'Your account was changed somewhere else. Reload the page.',
};

type Reply = { ok: boolean; status: number; code: string; message: string; value: Record<string, unknown> };

// send posts a JSON body and returns the reply in one shape; a 429 reply is plain text.
async function send(csrf: string, path: string, body: unknown): Promise<Reply> {
  try {
    const response = await fetch(`${base}${path}`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, credentials: 'same-origin', cache: 'no-store', body: JSON.stringify(body) });
    if (response.status === 429) return { ok: false, status: 429, code: 'too_many', message: (await response.text()).trim() || 'Too many tries. Wait a few minutes, then try again.', value: {} };
    const value = await response.json().catch(() => ({}));
    const code: string = value.error?.code || '';
    return { ok: response.ok, status: response.status, code, message: friendly[code] || value.error?.message || 'Factory could not save this change. Try again.', value };
  } catch {
    return { ok: false, status: 0, code: 'network', message: unreachable, value: {} };
  }
}

// groups splits a secret into groups of four, the way people read them out.
function groups(text: string) {
  return text.match(/.{1,4}/g) ?? [text];
}

// CodeField is one input. For a code from the app it is drawn as six boxes, so its shape says six digits.
function CodeField({ id, label, value, onChange, error, recovery = false, readOnly, inputRef }: { id: string; label: string; value: string; onChange: (value: string) => void; error: string; recovery?: boolean; readOnly?: boolean; inputRef?: Ref<HTMLInputElement> }) {
  useAnnounce(error, 'assertive');
  return <>
    <label htmlFor={id}>{label}</label>
    <div className={recovery ? undefined : 'code-boxes'}><input
      id={id}
      className={recovery ? 'two-step-code is-recovery' : 'two-step-code'}
      ref={inputRef}
      value={value}
      onChange={(event) => onChange(recovery ? event.target.value : event.target.value.replace(/\D/g, '').slice(0, 6))}
      inputMode={recovery ? 'text' : 'numeric'}
      autoComplete={recovery ? 'off' : 'one-time-code'}
      autoCapitalize="none"
      spellCheck={false}
      // The browser would cut a pasted "482 913" before the space is taken out, so onChange keeps the six digits.
      maxLength={recovery ? 32 : undefined}
      readOnly={readOnly}
      aria-invalid={error ? true : undefined}
      aria-describedby={error ? `${id}-error` : undefined}
    /></div>
    {error && <p className="two-step-field-error" id={`${id}-error`} data-message="error">{error}</p>}
  </>;
}

// SignInCode is the second step of a sign-in with two-step sign-in on: a code
// from the authenticator app, or a recovery code. The password step has already
// passed; this step's ticket lives in an HttpOnly cookie for five minutes.
export function SignInCode<S>({ onSignedIn, onStartOver }: { onSignedIn: (session: S) => void; onStartOver: (message: string) => void }) {
  const [code, setCode] = useState('');
  const [recovery, setRecovery] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  // inFlight blocks a second submit before the re-render, so a double click cannot use up the one-time ticket.
  const inFlight = useRef(false);
  const field = useRef<HTMLInputElement>(null);

  useEffect(() => { field.current?.focus(); }, [recovery]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (inFlight.current) return;
    const typed = code.trim();
    if (!recovery && !/^\d{6}$/.test(typed)) { setError('Enter the 6-digit code from your authenticator app.'); field.current?.focus(); return; }
    if (recovery && typed.replace(/[\s-]/g, '').length < 10) { setError('Enter one of your recovery codes, for example abcd-efgh-jkmn.'); field.current?.focus(); return; }
    inFlight.current = true;
    setBusy(true);
    setError('');
    try {
      const response = await fetch('/ui/login/code', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams({ code: typed }), cache: 'no-store' });
      if (response.ok) { onSignedIn(await response.json()); return; }
      if (response.status === 429) { setError((await response.text()).trim() || 'Too many sign-in attempts. Try again in a few minutes.'); return; }
      const value = await response.json().catch(() => ({}));
      if (value.error?.code === 'sign_in_expired') { onStartOver(value.error?.message || 'Your sign-in has expired. Enter your password again.'); return; }
      setCode('');
      setError(value.error?.code === 'wrong_code' ? (recovery ? "That recovery code didn't work. Each one works only once." : wrongCode) : value.error?.message || 'Factory could not sign you in. Try again.');
      field.current?.focus();
    } catch {
      setError(unreachable);
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  return <EntryPage titleID="two-step-title" title={recovery ? 'Enter a recovery code' : 'Enter your code'} className="two-step-sign-in" mark={recovery ? 'key' : 'shield'} foot={<>
    <button type="button" className="link-button" onClick={() => { setRecovery(!recovery); setCode(''); setError(''); }}>{recovery ? 'Use a code from your app' : 'Use a recovery code'}</button>
    <button type="button" className="link-button" onClick={() => onStartOver('')}>Start over</button>
  </>}>
    {recovery && <p className="entry-lead">Each works once. None left? Ask the person who runs this Factory to reset two-step sign-in.</p>}
    <form onSubmit={submit} noValidate>
      <CodeField id="sign-in-code" label={recovery ? 'Recovery code' : '6-digit code from your authenticator app'} value={code} onChange={(value) => { setCode(value); if (error) setError(''); }} error={error} recovery={recovery} readOnly={busy} inputRef={field}/>
      <button type="submit" aria-busy={busy || undefined} aria-disabled={busy}>{busy ? 'Checking…' : 'Sign in'}</button>
    </form>
  </EntryPage>;
}

type State =
  | { step: 'loading' }
  | { step: 'failed' }
  | { step: 'unavailable' }
  | { step: 'off' }
  | { step: 'setup'; secret: string; uri: string }
  | { step: 'codes'; codes: string[]; fresh: boolean }
  | { step: 'on'; left: number };

// TwoStepSettings turns two-step sign-in on and off for the signed-in account and replaces its recovery codes.
export function TwoStepSettings({ csrf }: { csrf: string }) {
  const [state, setState] = useState<State>({ step: 'loading' });
  const [attempt, setAttempt] = useState(0);
  // open names the form shown while two-step sign-in is on: new recovery codes, or turning it off.
  const [open, setOpen] = useState<'' | 'codes' | 'off'>('');
  const [code, setCode] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState<{ field: 'code' | 'password' | 'form'; message: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const [copied, setCopied] = useState('');
  const [notice, setNotice] = useState('');
  const codeField = useRef<HTMLInputElement>(null);
  const passwordField = useRef<HTMLInputElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const codesHeading = useRef<HTMLHeadingElement>(null);
  const [focusNext, setFocusNext] = useState<'' | 'code' | 'password' | 'heading' | 'codes'>('');

  useEffect(() => {
    if (!focusNext) return;
    const target = { code: codeField.current, password: passwordField.current, heading: heading.current, codes: codesHeading.current }[focusNext];
    target?.focus();
    setFocusNext('');
  }, [focusNext]);

  useEffect(() => {
    const controller = new AbortController();
    void (async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        if (controller.signal.aborted) return;
        if (response.status === 404) { setState({ step: 'unavailable' }); return; }
        const value = await response.json();
        if (!response.ok) throw new Error();
        if (value.enabled) setState({ step: 'on', left: value.recovery_codes_left ?? 0 });
        else setState(value.available ? { step: 'off' } : { step: 'unavailable' });
      } catch {
        if (!controller.signal.aborted) setState({ step: 'failed' });
      }
    })();
    return () => controller.abort();
  }, [attempt]);

  function reset() {
    setCode('');
    setPassword('');
    setError(null);
    setCopied('');
  }

  // fail shows a refusal under the field it belongs to and moves focus there; other problems appear above the buttons.
  function fail(reply: Reply) {
    const where = reply.code === 'wrong_password' ? 'password' : reply.code === 'wrong_code' || reply.code === 'enrollment_expired' || reply.code === 'too_many' ? 'code' : 'form';
    if (reply.code === 'wrong_code') setCode('');
    setError({ field: where, message: reply.message });
    if (where !== 'form') setFocusNext(where);
  }

  // post sends one change at a time; a second submit while one is in flight is ignored.
  async function post(path: string, body: unknown): Promise<Reply | null> {
    if (inFlight.current) return null;
    inFlight.current = true;
    setBusy(true);
    try {
      return await send(csrf, path, body);
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }

  async function start() {
    if (inFlight.current) return;
    reset();
    setNotice('');
    const reply = await post('/start', {});
    if (!reply) return;
    if (!reply.ok) { setError({ field: 'form', message: reply.message }); return; }
    setState({ step: 'setup', secret: String(reply.value.secret), uri: String(reply.value.uri) });
    setFocusNext('heading');
  }

  async function enable(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (inFlight.current) return;
    if (!password) { setError({ field: 'password', message: 'Enter your password.' }); setFocusNext('password'); return; }
    if (!/^\d{6}$/.test(code)) { setError({ field: 'code', message: 'Enter the 6-digit code your authenticator app shows for Factory.' }); setFocusNext('code'); return; }
    setError(null);
    const reply = await post('/enable', { password, code });
    if (!reply) return;
    if (!reply.ok) { fail(reply); return; }
    reset();
    setState({ step: 'codes', codes: reply.value.recovery_codes as string[], fresh: true });
    setFocusNext('codes');
  }

  async function replaceCodes(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (inFlight.current) return;
    if (!/^\d{6}$/.test(code)) { setError({ field: 'code', message: 'Enter the 6-digit code your authenticator app shows for Factory.' }); setFocusNext('code'); return; }
    setError(null);
    const reply = await post('/recovery-codes', { code });
    if (!reply) return;
    if (!reply.ok) { fail(reply); return; }
    reset();
    setOpen('');
    setState({ step: 'codes', codes: reply.value.recovery_codes as string[], fresh: false });
    setFocusNext('codes');
  }

  async function disable(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (inFlight.current) return;
    if (!password) { setError({ field: 'password', message: 'Enter your password.' }); setFocusNext('password'); return; }
    if (code.replace(/[\s-]/g, '').length < 6) { setError({ field: 'code', message: 'Enter the 6-digit code from your app, or a recovery code.' }); setFocusNext('code'); return; }
    setError(null);
    const reply = await post('/disable', { password, code: code.trim() });
    if (!reply) return;
    if (!reply.ok) { fail(reply); return; }
    reset();
    setOpen('');
    setState({ step: 'off' });
    setNotice('Two-step sign-in is off. Your other signed-in browsers were signed out.');
  }

  function copy(text: string, what: string) {
    void navigator.clipboard?.writeText(text).then(
      () => { setCopied(what); announce('Copied'); },
      () => setError({ field: 'form', message: `Copy did not work. Select the ${what} and copy it by hand.` }),
    );
  }

  useAnnounce(error?.field !== 'code' && error?.message, 'assertive');
  useAnnounce(state.step === 'loading' && 'Loading sign-in settings', 'polite', 1000);
  useAnnounce(state.step === 'failed' && 'Factory could not load your sign-in settings.', 'assertive');
  useAnnounce(notice);
  const formError = error?.field === 'form' ? <p className="github-field-error" data-message="error">{error.message}</p> : null;
  const codeError = error?.field === 'code' ? error.message : '';
  const passwordInput = (id: string) => <>
    <label htmlFor={id}>Password</label>
    <input id={id} type="password" autoComplete="current-password" ref={passwordField} value={password} maxLength={1024} readOnly={busy} onChange={(event) => { setPassword(event.target.value); if (error?.field === 'password') setError(null); }} aria-invalid={error?.field === 'password' ? true : undefined} aria-describedby={error?.field === 'password' ? `${id}-error` : undefined}/>
    {error?.field === 'password' && <p className="two-step-field-error" id={`${id}-error`} data-message="error">{error.message}</p>}
  </>;

  // now is the row that says whether two-step sign-in is on and what a sign-in asks for.
  const now = (on: boolean) => <>
    <span className="two-step-mark" data-on={on || undefined}><Icon name="shield"/></span>
    <p tabIndex={on ? -1 : undefined} ref={on ? heading : undefined}><strong><span className="sr-only">Two-step sign-in is </span>{on ? 'On' : 'Off'}</strong><span className="muted">{on ? 'Password and a code from your app' : 'Password only'}</span></p>
  </>;

  let body;
  switch (state.step) {
    case 'loading':
      body = <p data-message="note">Loading…</p>;
      break;
    case 'failed':
      body = <>
        <p className="github-field-error" data-message="error">Factory could not load your sign-in settings.</p>
        <div className="actions"><button type="button" className="secondary" onClick={() => { setState({ step: 'loading' }); setAttempt((n) => n + 1); }}>Try again</button></div>
      </>;
      break;
    case 'unavailable':
      body = <p className="muted">{unavailable}</p>;
      break;
    case 'off':
      body = <>
        <div className="two-step-row">
          {now(false)}
          <button type="button" aria-label={busy ? undefined : 'Turn on two-step sign-in'} aria-busy={busy || undefined} aria-disabled={busy} onClick={() => void start()}>{busy ? 'Starting…' : 'Turn on'}</button>
        </div>
        {notice && <p className="muted" data-message="note">{notice}</p>}
        {formError}
      </>;
      break;
    case 'setup': {
      // On a phone the app is usually on the same device, which cannot scan its own screen.
      const onPhone = window.matchMedia('(pointer: coarse)').matches;
      const openHere = <a className="two-step-open" href={state.uri}>Open in an authenticator app</a>;
      body = <>
        <h3 className="github-subheading" id="two-step-setup-title" tabIndex={-1} ref={heading}>Scan with your authenticator app</h3>
        <ol className="two-step-steps">
          <li>
            {onPhone && openHere}
            <div className="two-step-qr"><QrCode text={state.uri} label="QR code that adds Factory to an authenticator app"/></div>
            {!onPhone && openHere}
            <details className="two-step-by-hand">
              <summary>Type a key instead</summary>
              <div className="two-step-key"><code aria-label={`Setup key ${state.secret.split('').join(' ')}`}>{groups(state.secret).map((group, index) => <span key={index}>{group}</span>)}</code><IconButton icon={copied === 'key' ? 'check' : 'copy'} label={copied === 'key' ? 'Copied' : 'Copy key'} onClick={() => copy(state.secret, 'key')}/></div>
            </details>
          </li>
          <li>
            <form className="github-form two-step-form" onSubmit={enable} noValidate>
              {passwordInput('two-step-enable-password')}
              <CodeField id="two-step-enable-code" label="6-digit code the app shows" value={code} onChange={(value) => { setCode(value); if (codeError) setError(null); }} error={codeError} readOnly={busy} inputRef={codeField}/>
              {formError}
              <div className="actions">
                <button type="submit" aria-busy={busy || undefined} aria-disabled={busy}>{busy ? 'Checking…' : 'Turn on'}</button>
                <button type="button" className="secondary" onClick={() => { reset(); setState({ step: 'off' }); }}>Cancel</button>
              </div>
            </form>
          </li>
        </ol>
      </>;
      break;
    }
    case 'codes':
      body = <section className="teammates-issued two-step-recovery" aria-labelledby="two-step-codes-title">
        <h3 id="two-step-codes-title" tabIndex={-1} ref={codesHeading}>{state.fresh ? 'Two-step sign-in is on. Save your recovery codes' : 'Your new recovery codes'}</h3>
        <p>For when you lose your phone. Each works once.{state.fresh ? '' : ' Your old recovery codes no longer work.'}</p>
        <ol className="two-step-codes">{state.codes.map((value) => <li key={value}><code>{value}</code></li>)}</ol>
        <p className="shown-once"><Icon name="warning"/>Shown only once</p>
        {formError}
        <div className="actions">
          <button type="button" onClick={() => copy(state.codes.join('\n'), 'codes')}>{copied === 'codes' ? 'Copied' : 'Copy codes'}</button>
          <button type="button" className="secondary" onClick={() => { reset(); setState({ step: 'on', left: state.codes.length }); setFocusNext('heading'); }}>Done, I have saved them</button>
        </div>
      </section>;
      break;
    case 'on':
      body = <>
        <div className="two-step-row">
          {now(true)}
          {open === '' && <button type="button" className="secondary" onClick={() => { reset(); setOpen('off'); setFocusNext('password'); }}>Turn off</button>}
        </div>
        <div className="two-step-row">
          <span className="two-step-mark"><Icon name="key"/></span>
          <p className={state.left <= 2 ? 'two-step-left is-low' : 'two-step-left muted'}>{state.left === 1 ? '1 recovery code left' : `${state.left} recovery codes left`}{state.left <= 2 ? '. Make new ones so you are not locked out.' : ''}</p>
          {open === '' && <button type="button" className="secondary" onClick={() => { reset(); setOpen('codes'); setFocusNext('code'); }}>New recovery codes</button>}
        </div>
        {notice && <p className="muted" data-message="note">{notice}</p>}
        {open === 'codes' && <form className="github-form two-step-form" onSubmit={replaceCodes} noValidate aria-labelledby="two-step-new-codes-title">
          <h3 className="github-subheading" id="two-step-new-codes-title">New recovery codes</h3>
          <p className="muted">Your old recovery codes stop working when you make new ones.</p>
          <CodeField id="two-step-codes-code" label="6-digit code from your app" value={code} onChange={(value) => { setCode(value); if (codeError) setError(null); }} error={codeError} readOnly={busy} inputRef={codeField}/>
          {formError}
          <div className="actions">
            <button type="submit" aria-busy={busy || undefined} aria-disabled={busy}>{busy ? 'Checking…' : 'Make new codes'}</button>
            <button type="button" className="secondary" onClick={() => { reset(); setOpen(''); }}>Cancel</button>
          </div>
        </form>}
        {open === 'off' && <form className="github-form two-step-form two-step-off" onSubmit={disable} noValidate aria-labelledby="two-step-off-title">
          <h3 className="github-subheading" id="two-step-off-title">Turn off two-step sign-in</h3>
          <p className="muted">Your password alone will sign you in again, and your other signed-in browsers are signed out.</p>
          {passwordInput('two-step-off-password')}
          <CodeField id="two-step-off-code" label="6-digit code or recovery code" value={code} recovery onChange={(value) => { setCode(value); if (codeError) setError(null); }} error={codeError} readOnly={busy} inputRef={codeField}/>
          {formError}
          <div className="actions">
            <button type="submit" className="danger" aria-busy={busy || undefined} aria-disabled={busy}>{busy ? 'Turning off…' : 'Turn off two-step sign-in'}</button>
            <button type="button" className="secondary" onClick={() => { reset(); setOpen(''); }}>Keep it on</button>
          </div>
        </form>}
      </>;
      break;
  }

  return <section className="account-section github-settings two-step-settings" aria-labelledby="two-step-settings-title">
    <h2 id="two-step-settings-title">Two-step sign-in</h2>
    {body}
  </section>;
}
