import { useEffect, useRef, useState } from 'react';
import type { ReactNode, Ref } from 'react';

export const unreachable = 'Could not reach Factory. Check your connection, then try again.';
export const tooManyTries = 'Too many tries. Wait a few minutes, then try again.';
export const usernameRules = 'Use letters, numbers, dashes or underscores for the username, starting with a letter or number, up to 64 characters.';
export const usernamePattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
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

// EntryPage is the one frame for every screen before the app: sign-in, joining, choosing a password and setup.
export function EntryPage({ titleID, title, headingRef, className, children }: { titleID: string; title: ReactNode; headingRef?: Ref<HTMLHeadingElement>; className?: string; children: ReactNode }) {
  return <main className="entry">
    <section className={`narrow entry-page${className ? ` ${className}` : ''}`} aria-labelledby={titleID}>
      <a className="brand" href="/ui">Factory</a>
      <h1 id={titleID} tabIndex={headingRef ? -1 : undefined} ref={headingRef}>{title}</h1>
      {children}
    </section>
  </main>;
}

// EntryLoading keeps the brand where the next screen puts it, so nothing jumps when the answer arrives.
export function EntryLoading({ children }: { children: string }) {
  return <main className="entry">
    <div className="narrow entry-page">
      <a className="brand" href="/ui">Factory</a>
      <p className="session-opening" data-message="note">{children}</p>
    </div>
  </main>;
}

export function FieldError({ id, children }: { id: string; children?: string }) {
  return children ? <p className="entry-field-error" id={id} data-message="error">{children}</p> : null;
}

// PasswordField lets people check what they typed instead of typing it twice. choosing adds the length rule and
// counts down to it, and lets a too long password in, so it is refused with a reason and never cut. The password is hidden again when the form is sent, so a password manager still knows the field.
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
  const missing = value ? minimumBytes - byteLength(value) : 0;
  // An error already says what a new password needs, so the rule is not said twice.
  const hint = choosing && !error;
  const described = [error ? `${id}-error` : '', hint ? `${id}-hint` : '', describedBy ?? ''].filter(Boolean).join(' ');
  return <>
    <label htmlFor={id}>{label}</label>
    <div className="password-box" ref={box}>
      <input id={id} name={name} type={shown ? 'text' : 'password'} autoComplete={choosing ? 'new-password' : 'current-password'} autoCapitalize="none" spellCheck={false} required maxLength={choosing ? undefined : maximumBytes}
        value={value} onChange={(event) => onChange(event.target.value)} readOnly={readOnly} ref={inputRef} aria-invalid={error ? true : undefined} aria-describedby={described || undefined}/>
      <button type="button" className="password-show" aria-controls={id} onClick={() => setShown(!shown)}>{shown ? 'Hide' : 'Show'}<span className="sr-only"> {label.toLowerCase()}</span></button>
    </div>
    <FieldError id={`${id}-error`}>{error}</FieldError>
    {hint && <p className="entry-hint" id={`${id}-hint`}>{missing > 0 ? `At least 16 characters: ${missing} more to go.` : 'At least 16 characters. A few unrelated words make a strong password.'}</p>}
  </>;
}

// Letters that do not split into a base letter and an accent.
const plainLetters: Record<string, string> = { ø: 'o', ł: 'l', ß: 'ss', æ: 'ae', œ: 'oe', đ: 'd', þ: 'th', ð: 'd', ı: 'i' };

// suggestUsername turns a person's name into a username the server accepts, or '' when it has no Latin letters or digits.
export function suggestUsername(name: string) {
  return name.normalize('NFKD').replace(/\p{M}/gu, '').toLowerCase().replace(/[øłßæœđþðı]/g, (letter) => plainLetters[letter]).replace(/['’]/g, '').replace(/[^a-z0-9]+/g, '-').slice(0, 64).replace(/^-|-$/g, '');
}
