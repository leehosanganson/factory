import { useEffect, useRef } from 'react';
import type { FormEvent } from 'react';
import { EntryPage, PasswordField } from './entry-page';
import { InstallApp } from './install-app';
import { ProviderButtons } from './sign-in-providers';

export const passwordRefused = 'Username or password was not accepted.';
export const tokenRefused = 'That access token was not accepted.';
export const signInFailed = 'Factory could not sign you in. Try again.';
// The server compares the page's address with the Host header it got, which some proxies replace.
export const addressChanged = 'The proxy in front of Factory changes its address. It must keep the Host header.';
// The same words whatever was wrong, so they never say whether an account exists.
export const passwordAdvice = 'Check both, then try again. If you forgot your password, ask the person who runs this Factory to reset it.';

// SignInPage is the first screen for someone who already has an account: an email or username and a password, or an access token
// on a server without password accounts.
export function SignInPage({ passwordLogin, username, onUsername, secret, onSecret, pending, error, notice, hint, onSubmit, oidcName, providers, providerPending, onProvider, onProviderBack }: {
  passwordLogin: boolean;
  username: string;
  onUsername: (value: string) => void;
  secret: string;
  onSecret: (value: string) => void;
  pending: boolean;
  error: string;
  notice: string;
  hint: string;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
  oidcName?: string;
  providers: string[];
  providerPending: string;
  onProvider: (provider: string) => void;
  onProviderBack: () => void;
}) {
  const usernameField = useRef<HTMLInputElement>(null);
  const secretField = useRef<HTMLInputElement>(null);
  const refused = error === passwordRefused || error === tokenRefused;
  const heading = useRef<HTMLHeadingElement>(null);
  // On a phone, focus in a field would open the keyboard over the other ways to sign in, so the title takes it.
  useEffect(() => { (window.matchMedia('(pointer: fine)').matches ? usernameField.current ?? secretField.current : heading.current)?.focus(); }, []);
  useEffect(() => { if (refused && !pending) secretField.current?.focus(); }, [refused, pending]);
  return <EntryPage titleID="login-title" title="Sign in" titleHidden={!passwordLogin} tagline={passwordLogin ? undefined : 'Where amazing things start'} headingRef={heading} foot={<InstallApp place="sign-in"/>}>
    <p className="sign-in-notice" data-message="note">{notice}</p>
    {hint && <p className="notice success" data-message="note">{hint}</p>}
    <form onSubmit={onSubmit}>
      {passwordLogin ? <>
        <label htmlFor="username">Email or username</label>
        <input id="username" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} required maxLength={254} value={username} onChange={(event) => onUsername(event.target.value)} ref={usernameField}/>
        <PasswordField id="token" name="password" label="Password" value={secret} onChange={onSecret} describedBy={refused ? 'sign-in-error' : undefined} inputRef={secretField}/>
      </> : <>
        <label htmlFor="token">Access token</label>
        <input id="token" name="token" type="password" autoComplete="current-password" maxLength={1024} required value={secret} onChange={(event) => onSecret(event.target.value)} ref={secretField} aria-describedby={refused ? 'sign-in-error' : undefined}/>
      </>}
      <div id="sign-in-error">
        <p className="error" data-message="error">{error}</p>
        {error === passwordRefused && <p className="entry-hint">{passwordAdvice}</p>}
      </div>
      <button type="submit" aria-busy={pending || undefined} aria-disabled={pending || providerPending !== ''}>{pending ? 'Signing in…' : 'Sign in'}</button>
    </form>
    <ProviderButtons oidcName={oidcName} providers={providers} pending={pending ? 'password' : providerPending} onChoose={onProvider} onBack={onProviderBack}/>
  </EntryPage>;
}
