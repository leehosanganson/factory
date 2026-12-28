import { useCallback, useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { useAnnounce } from './announcer';
import { unreachable } from './entry-page';
import { ProviderLogo } from './provider-logo';

const providerIDs = ['github', 'google', 'oidc'];
export function providerName(id: string, oidcName?: string) {
  if (id === 'oidc') return oidcName || 'Team sign-in';
  return id === 'google' ? 'Google' : id === 'github' ? 'GitHub' : id;
}
export const unlinkedMessage = "This account isn't linked to Factory. Sign in with your password and link it from Account, or ask for an invite.";
const tooMany = 'Too many sign-in attempts from this network. Try again in a few minutes.';
const takenMessage = "That sign-in can't be linked to this account. Use a different one.";
const base = '/ui/api/v1/account/sign-in';

// takeOutcome returns the outcome after prefix in the address's fragment and
// replaces the address with next, so a reload or Back does not show it again.
function takeOutcome(prefix: string, outcomes: string[], next: string) {
  const hash = window.location.hash;
  if (!hash.startsWith(prefix)) return '';
  const outcome = hash.slice(prefix.length);
  window.history.replaceState(window.history.state, '', next);
  return outcomes.includes(outcome) ? outcome : '';
}

// Read once when the page loads, before the app picks its page from the fragment.
const signInLanding = window.location.pathname.startsWith('/ui/invite') ? '' : takeOutcome('#sign-in=', ['code', 'unlinked', 'refused', 'failed', 'locked'], '/ui/');
let accountLanding = window.location.pathname.startsWith('/ui/invite') ? '' : takeOutcome('#account=', ['linked', 'taken', 'exists', 'failed', 'locked'], '/ui/#account');

// signInOutcome is how the last provider sign-in ended: 'code' when it still needs
// the two-step code; a notice when the provider's account is not linked, which
// is advice rather than an error; and otherwise an error message, or ''.
export function signInOutcome(oidcName?: string): { secondStep: boolean; notice: string; message: string } {
  const team = providerName('oidc', oidcName);
  const messages: Record<string, string> = {
    refused: `Couldn't sign you in with ${team}. If you have a password, sign in with it and link ${team} under Account. Otherwise ask your admin.`,
    failed: "That sign-in didn't finish, so you're not signed in. Try again, or use your password.",
    locked: tooMany,
  };
  return { secondStep: signInLanding === 'code', notice: signInLanding === 'unlinked' ? unlinkedMessage : '', message: messages[signInLanding] || '' };
}

// inviteLanding splits an invite address's fragment into the invite token and
// how a provider round trip ended, and drops the outcome from the address.
export function inviteLanding(): { token: string; outcome: string } {
  const [token, rest = ''] = window.location.hash.replace(/^#/, '').split('&', 2);
  if (!rest.startsWith('sign-in=')) return { token, outcome: '' };
  window.history.replaceState(window.history.state, '', `/ui/invite#${token}`);
  const outcome = rest.slice('sign-in='.length);
  return { token, outcome: ['refused', 'taken', 'name', 'username', 'failed', 'locked'].includes(outcome) ? outcome : '' };
}

export const inviteOutcomeMessages: Record<string, string> = {
  refused: 'Team sign-in was refused. Ask your admin.',
  taken: "That sign-in is already linked to a Factory account, so it can't be used here. Use a different one, or choose a password.",
  name: 'Someone here took the name you chose while you were signing in. Add a last name or choose another.',
  username: 'That username was taken while you were signing in. Choose another.',
  failed: "That sign-in didn't finish, so your account wasn't created. Try again, or choose a password.",
  locked: tooMany,
};

export function providerError(reply: Reply, id: string, oidcName?: string) {
  return id === 'oidc' && reply.code === 'unavailable' ? `${providerName(id, oidcName)} is unavailable. Try again.` : reply.message;
}

type Reply = { ok: boolean; status: number; code: string; message: string; value: Record<string, unknown> };

// send posts JSON and returns the reply in one shape. A refused sign-in can
// reply with plain text, so the body is read as text first.
async function send(path: string, body: unknown, csrf = ''): Promise<Reply> {
  try {
    const headers: Record<string, string> = { 'Content-Type': 'application/json' };
    if (csrf) headers['X-CSRF-Token'] = csrf;
    const response = await fetch(path, { method: 'POST', headers, credentials: 'same-origin', cache: 'no-store', body: JSON.stringify(body) });
    const text = await response.text();
    let value: Record<string, unknown> & { error?: { code?: string; message?: string } } = {};
    try { value = JSON.parse(text); } catch { /* A plain-text reply keeps its words as the message. */ }
    const code = value.error?.code || (response.status === 429 ? 'too_many' : '');
    const message = value.error?.message || (response.status === 429 ? text.trim() || tooMany : 'Factory could not start that sign-in. Try again.');
    return { ok: response.ok, status: response.status, code, message, value };
  } catch {
    return { ok: false, status: 0, code: 'network', message: unreachable, value: {} };
  }
}

// startProviderSignIn asks the server for the provider's address and goes
// there. It returns the refusal when the server does not start the round trip.
export async function startProviderSignIn(provider: string, body: { purpose: 'sign-in' } | { purpose: 'invite'; token: string; name?: string; username: string }): Promise<Reply | null> {
  const reply = await send(`/ui/sign-in/${encodeURIComponent(provider)}/start`, body);
  if (reply.ok && typeof reply.value.url === 'string') {
    window.location.assign(reply.value.url);
    return null;
  }
  return reply;
}

// useBackFromProvider runs onBack when Back returns from the provider to this page as it
// was left, so its buttons stop saying they are opening the provider and work again.
function useBackFromProvider(onBack: () => void) {
  useEffect(() => {
    const shown = (event: PageTransitionEvent) => { if (event.persisted) onBack(); };
    window.addEventListener('pageshow', shown);
    return () => window.removeEventListener('pageshow', shown);
  }, [onBack]);
}

// ProviderButtons offers one button for each provider the server has set
// up. The "or" sits between the buttons and the password they replace: above
// them, or below when first.
export function ProviderButtons({ oidcName, providers, pending, first = false, onChoose, onBack }: { oidcName?: string; providers: string[]; pending: string; first?: boolean; onChoose: (provider: string) => void; onBack: () => void }) {
  useBackFromProvider(onBack);
  const known = providerIDs.filter(id => providers.includes(id));
  if (known.length === 0) return null;
  const divider = <p className="sign-in-providers-divider"><span>or</span></p>;
  return <div className="sign-in-providers">
    {!first && divider}
    <div className="sign-in-provider-row">
      {known.map(id => {
        const name = providerName(id, oidcName);
        return <button key={id} type="button" className="secondary sign-in-provider" data-provider={id}
          aria-busy={pending === id || undefined}
          aria-disabled={pending !== ''} onClick={() => { if (!pending) onChoose(id); }}>
          <ProviderLogo provider={id} name={name}/>
          <span>{pending === id ? `Opening ${name}…` : `Continue with ${name}`}</span>
        </button>;
      })}
    </div>
    {first && divider}
  </div>;
}

type Linked = { provider: string; label: string; linked_at: string; inactive?: boolean };
type State = { step: 'loading' } | { step: 'hidden' } | { step: 'failed' } | { step: 'ready'; configured: string[]; linked: Linked[]; password: boolean };

const accountOutcomes: Record<string, { message: string; ok: boolean }> = {
  linked: { message: 'Linked. You can now sign in with it from the sign-in page.', ok: true },
  taken: { message: takenMessage, ok: false },
  exists: { message: 'Your account already has one linked there. Unlink it first, then link the other.', ok: false },
  failed: { message: "Linking didn't finish, so nothing changed. Try again.", ok: false },
  locked: { message: tooMany, ok: false },
};

function linkedSince(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? '' : date.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

// LinkedSignIns lists the providers set up on this server and any linked before
// that no longer are, and links or unlinks one after the person confirms their password.
export function LinkedSignIns({ csrf, oidcName }: { csrf: string; oidcName?: string }) {
  const [state, setState] = useState<State>({ step: 'loading' });
  const [attempt, setAttempt] = useState(0);
  // open is the provider being linked or unlinked, with which of the two.
  const [open, setOpen] = useState<{ provider: string; action: 'link' | 'unlink' } | null>(null);
  const [password, setPassword] = useState('');
  const [error, setError] = useState<{ field: 'password' | 'form'; message: string } | null>(null);
  const [landing] = useState(() => accountOutcomes[accountLanding] || null);
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const passwordField = useRef<HTMLInputElement>(null);

  useEffect(() => { accountLanding = ''; }, []);

  useEffect(() => {
    const controller = new AbortController();
    void (async () => {
      try {
        const response = await fetch(base, { credentials: 'same-origin', cache: 'no-store', signal: controller.signal });
        if (controller.signal.aborted) return;
        if (response.status === 404) { setState({ step: 'hidden' }); return; }
        const value = await response.json();
        if (!response.ok) throw new Error();
        setState({ step: 'ready', configured: value.providers, linked: value.linked ?? [], password: value.password !== false });
      } catch {
        if (!controller.signal.aborted) setState({ step: 'failed' });
      }
    })();
    return () => controller.abort();
  }, [attempt]);

  useBackFromProvider(useCallback(() => { inFlight.current = false; setBusy(false); }, []));

  useEffect(() => { if (open) passwordField.current?.focus(); }, [open]);

  function close() {
    setOpen(null);
    setPassword('');
    setError(null);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!open || inFlight.current) return;
    if (!password) { setError({ field: 'password', message: 'Enter your password.' }); passwordField.current?.focus(); return; }
    inFlight.current = true;
    setBusy(true);
    setError(null);
    setNotice('');
    const reply = await send(`${base}/${open.action}`, { provider: open.provider, password }, csrf);
    if (open.action === 'link' && reply.ok && typeof reply.value.url === 'string') {
      // The page stays busy while the browser leaves for the provider.
      window.location.assign(reply.value.url);
      return;
    }
    inFlight.current = false;
    setBusy(false);
    if (!reply.ok) {
      if (reply.code === 'wrong_password') { setPassword(''); setError({ field: 'password', message: 'That password is not right.' }); passwordField.current?.focus(); return; }
      setError({ field: 'form', message: providerError(reply, open.provider, oidcName) });
      return;
    }
    const name = state.step === 'ready' && state.linked.some(item => item.provider === open.provider && item.inactive) ? 'Previous service' : providerName(open.provider, oidcName);
    close();
    setNotice(`${name} is unlinked. It no longer signs you in to this account.`);
    setAttempt((n) => n + 1);
  }

  useAnnounce(state.step === 'loading' && 'Loading linked sign-ins', 'polite', 1000);
  useAnnounce(state.step === 'failed' && 'Factory could not load your linked sign-ins.', 'assertive');
  useAnnounce(landing?.message, landing?.ok ? 'polite' : 'assertive');
  useAnnounce(notice);
  useAnnounce(error?.message, 'assertive');
  const shown = state.step === 'ready' ? providerIDs.filter(id => state.configured.includes(id) || state.linked.some(item => item.provider === id)) : [];
  // After the last old link is gone the section stays to say so.
  if (state.step === 'hidden' || (state.step === 'ready' && shown.length === 0 && !notice)) return null;
  let body;
  if (state.step === 'loading') body = <p data-message="note">Loading…</p>;
  else if (state.step === 'failed') body = <>
    <p className="github-field-error" data-message="error">Factory could not load your linked sign-ins.</p>
    <div className="actions"><button type="button" className="secondary" onClick={() => { setState({ step: 'loading' }); setAttempt((n) => n + 1); }}>Try again</button></div>
  </>;
  else body = <>
    {landing && <p className={landing.ok ? 'notice success' : 'github-field-error'} data-message={landing.ok ? 'note' : 'error'}>{landing.message}</p>}
    {notice && <p className="notice success" data-message="note">{notice}</p>}
    {!state.password && shown.length > 0 && <p className="muted sign-in-providers-note">Your account has no Factory password, so linking and unlinking are turned off. Ask your Factory admin to reset your password if you want to change them.</p>}
    {shown.length > 0 && <ul className="linked-sign-ins">
      {shown.map((provider) => {
        const linked = state.linked.find((item) => item.provider === provider);
        const name = linked?.inactive ? 'Previous service' : providerName(provider, oidcName);
        const since = linked ? linkedSince(linked.linked_at) : '';
        const editing = open?.provider === provider;
        return <li key={provider} data-provider={provider}>
          <div className="linked-sign-in-row">
            <div className="linked-sign-in-identity">
              <strong><ProviderLogo provider={provider} name={name}/>{name}</strong>
              {linked && (linked.inactive || !state.configured.includes(provider)) ? <span className="muted">No longer in use</span> : linked
                ? <span className="muted">Linked{linked.label ? <> as <span className="linked-sign-in-name"><span className="linked-sign-in-label" title={linked.label}>{linked.label}</span>{since && ','}</span></> : since && ','}{since && ` since ${since}`}</span>
                : <span className="muted">Not linked</span>}
            </div>
            {state.password && !editing && <button type="button" className="secondary" aria-disabled={busy} onClick={() => { if (!busy) { setNotice(''); setError(null); setPassword(''); setOpen({ provider, action: linked ? 'unlink' : 'link' }); } }}>{linked ? `Unlink ${name}` : `Link ${name}`}</button>}
          </div>
          {editing && open && <form className="github-form linked-sign-in-confirm" onSubmit={submit} noValidate aria-labelledby={`link-${provider}-title`}>
            <h3 className="github-subheading" id={`link-${provider}-title`}>{open.action === 'link' ? `Link ${name}` : `Unlink ${name}`}</h3>
            <p className="muted">{open.action === 'link'
              ? `Confirm your password. Factory then opens ${name}, where you choose the account to link.`
              : `Confirm your password. Afterwards, ${name} no longer signs you in to this account.`}</p>
            <label htmlFor={`link-${provider}-password`}>Password</label>
            <input id={`link-${provider}-password`} type="password" autoComplete="current-password" ref={passwordField} value={password} maxLength={1024} readOnly={busy} onChange={(event) => { setPassword(event.target.value); if (error?.field === 'password') setError(null); }} aria-invalid={error?.field === 'password' ? true : undefined} aria-describedby={error?.field === 'password' ? `link-${provider}-password-error` : undefined}/>
            {error?.field === 'password' && <p className="two-step-field-error" id={`link-${provider}-password-error`} data-message="error">{error.message}</p>}
            {error?.field === 'form' && <p className="github-field-error" data-message="error">{error.message}</p>}
            <div className="actions">
              <button type="submit" className={open.action === 'unlink' ? 'danger' : undefined} aria-busy={busy || undefined} aria-disabled={busy}>{busy ? (open.action === 'link' ? `Opening ${name}…` : 'Unlinking…') : open.action === 'link' ? `Continue to ${name}` : `Unlink ${name}`}</button>
              <button type="button" className="secondary" onClick={close}>Cancel</button>
            </div>
          </form>}
        </li>;
      })}
    </ul>}
  </>;

  return <section className="account-section github-settings linked-sign-ins-settings" aria-labelledby="linked-sign-ins-title">
    <h2 id="linked-sign-ins-title">Linked sign-ins</h2>
    {body}
  </section>;
}
