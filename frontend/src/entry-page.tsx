import { useEffect, useRef, useState } from 'react';
import type { ReactNode, Ref } from 'react';
import { Icon, IconButton, type IconName } from './icons';

import { ProjectCover } from './project-look';

export const unreachable = 'Could not reach Factory. Check your connection, then try again.';
export const tooManyTries = 'Too many tries. Wait a few minutes, then try again.';
export const usernameRules = 'Use letters, numbers, dashes or underscores for the username, starting with a letter or number, up to 64 characters.';
export const usernamePattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
// The server takes a password or a link only from an https:// page, so elsewhere no form is shown to type one into.
export const insecure = window.location.protocol === 'http:';
const minimumBytes = 16;
const maximumBytes = 1024;

// The server counts a password's bytes, so the page does too.
const byteLength = (password: string) => new TextEncoder().encode(password).length;

// passwordProblem says why the server would refuse a new password, or returns ''.
export function passwordProblem(password: string, kind = 'password') {
  const bytes = byteLength(password);
  if (bytes < minimumBytes) return `Use a ${kind} of at least 16 characters.`;
  return bytes > maximumBytes ? `Use a ${kind} of at most 1024 bytes.` : '';
}

// InsecureAddress stands in for every form before the app. The link keeps the whole address, so an invite still works.
export function InsecureAddress() {
  const { port, href, host } = window.location;
  return <main className="entry">
    <section className="entry-page" aria-labelledby="insecure-title">
      <a className="brand" href="/ui">Factory</a>
      <div className="entry-card">
        <span className="entry-mark"><Icon name="lock"/></span>
        <h1 id="insecure-title">This address is not secure</h1>
        {port ? <p>Factory’s address starts with https://</p> : <a className="setup-primary" href={href.replace(/^http:/, 'https:')}>Open https://{host}</a>}
      </div>
    </section>
  </main>;
}

// EntryPage is the one frame for every screen before the app: the logo, one card with the step, and quieter ways
// below it. mark is a small picture of the step; without one, the logo and the fields say what the card is, so its
// title is only read out.
export function EntryPage({ titleID, title, headingRef, className, mark, titleHidden = !mark, foot, children }: { titleID: string; title: ReactNode; headingRef?: Ref<HTMLHeadingElement>; className?: string; mark?: IconName | ReactNode; titleHidden?: boolean; foot?: ReactNode; children: ReactNode }) {
  if (insecure) return <InsecureAddress/>;
  return <main className="entry">
    <section className={`entry-page${className ? ` ${className}` : ''}`} aria-labelledby={titleID}>
      <a className="brand" href="/ui">Factory</a>
      <div className="entry-card">
        <div className="entry-scene"><ProjectCover id="sky"/></div>
        {typeof mark === 'string' ? <span className="entry-mark"><Icon name={mark as IconName}/></span> : mark}
        <h1 id={titleID} className={titleHidden ? 'sr-only' : undefined} tabIndex={headingRef ? -1 : undefined} ref={headingRef}>{title}</h1>
        {children}
      </div>
      {foot && <div className="entry-foot">{foot}</div>}
    </section>
  </main>;
}

// EntryLoading keeps the brand where the next screen puts it, so nothing jumps when the answer arrives.
export function EntryLoading({ children }: { children: string }) {
  return <main className="entry">
    <div className="entry-page">
      <a className="brand" href="/ui">Factory</a>
      <p className="session-opening" data-message="note">{children}</p>
    </div>
  </main>;
}

export function FieldError({ id, children }: { id: string; children?: string }) {
  return children ? <p className="entry-field-error" id={id} data-message="error">{children}</p> : null;
}

// PasswordField lets people check what they typed instead of typing it twice. choosing adds the length rule and
// counts down to it with a bar, and lets a too long password in, so it is refused with a reason and never cut. The password is hidden again when the form is sent, so a password manager still knows the field.
export function PasswordField({ id, name, label, value, onChange, choosing = false, error, describedBy, readOnly, inputRef }: {
  id: string;
  name: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  choosing?: boolean;
  error?: string;
  describedBy?: string;
  readOnly?: boolean;
  inputRef?: Ref<HTMLInputElement>;
}) {
  const [shown, setShown] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const form = box.current?.closest('form');
    const hide = () => setShown(false);
    form?.addEventListener('submit', hide);
    return () => form?.removeEventListener('submit', hide);
  }, []);
  const bytes = byteLength(value);
  const missing = minimumBytes - bytes;
  // An error already says what a new password needs, so the rule is not said twice.
  const hint = choosing && !error;
  const described = [error ? `${id}-error` : '', hint ? `${id}-hint` : '', describedBy ?? ''].filter(Boolean).join(' ');
  return <>
    <label htmlFor={id}>{label}</label>
    <div className="password-box" ref={box}>
      <input id={id} name={name} type={shown ? 'text' : 'password'} autoComplete={choosing ? 'new-password' : 'current-password'} autoCapitalize="none" spellCheck={false} required maxLength={choosing ? undefined : maximumBytes}
        value={value} onChange={(event) => onChange(event.target.value)} readOnly={readOnly} ref={inputRef} aria-invalid={error ? true : undefined} aria-describedby={described || undefined}/>
      <IconButton icon={shown ? 'eyeOff' : 'eye'} label={`${shown ? 'Hide' : 'Show'} ${label.toLowerCase()}`} className="password-show" aria-controls={id} onClick={() => setShown(!shown)}/>
    </div>
    {choosing && <span className="password-length" data-state={missing <= 0 ? 'enough' : error ? 'short' : undefined} aria-hidden="true">
      {Array.from({ length: minimumBytes }, (_, index) => <i key={index} data-filled={index < bytes || undefined}/>)}
    </span>}
    <FieldError id={`${id}-error`}>{error}</FieldError>
    {hint && <p className="entry-hint password-rule" id={`${id}-hint`}><span>At least 16 characters</span>{bytes > 0 && missing > 0 && <span>{missing} more</span>}{missing <= 0 && <Icon name="check"/>}</p>}
  </>;
}

// Letters that do not split into a base letter and an accent.
const plainLetters: Record<string, string> = { ø: 'o', ł: 'l', ß: 'ss', æ: 'ae', œ: 'oe', đ: 'd', þ: 'th', ð: 'd', ı: 'i' };

// suggestUsername turns a person's name into a username the server accepts, or '' when it has no Latin letters or digits.
export function suggestUsername(name: string) {
  return name.normalize('NFKD').replace(/\p{M}/gu, '').toLowerCase().replace(/[øłßæœđþðı]/g, (letter) => plainLetters[letter]).replace(/['’]/g, '').replace(/[^a-z0-9]+/g, '-').slice(0, 64).replace(/^-|-$/g, '');
}
