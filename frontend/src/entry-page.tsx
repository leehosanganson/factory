import { useEffect, useRef, useState } from 'react';
import type { ReactNode, Ref } from 'react';
import { Icon, IconButton, type IconName } from './icons';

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

function Lake() {
  return <div className="entry-scene" aria-hidden="true">
    <svg viewBox="0 0 1440 900" preserveAspectRatio="none">
      <defs>
        <linearGradient id="water" x2="0" y2="1">
          <stop stopColor="light-dark(#c0dfee, #29436c)"/>
          <stop offset="1" stopColor="light-dark(#639bc0, #101e39)"/>
        </linearGradient>
        <path id="fir" d="M0 0l-9 34h4l-9 24h6l-10 26h16v12h4V84h16L8 58h6L5 34h4Z"/>
      </defs>
      <path fill="light-dark(transparent, #d1edff)" d="M91 135h3v3h-3zM164 213h2v2h-2zM371 64h3v3h-3zM467 162h2v2h-2zM646 102h3v3h-3zM793 58h2v2h-2zM949 202h3v3h-3zM1010 111h2v2h-2zM1126 167h3v3h-3zM1270 75h2v2h-2zM1370 221h3v3h-3zM1189 292h2v2h-2z"/>
      <path fill="light-dark(#ffffff80, #afceff18)" d="M0 271q90-12 118-2t200 13H0ZM1010 315q60-8 116-9t106-9q93-17 208 1v17Z"/>
      <path fill="light-dark(#aec7df, #425781)" d="M0 395l86-30 114 47 145-93 48 21 91-42 210 128 288-69 65 24 152-101 88 57 53-18 100 69v230H0Z"/>
      <path fill="light-dark(#edf5ff, #8296b6)" d="M1094 350l105-70 88 57-55-18-12 5-27-16-27 24-7-8ZM282 360l63-41 48 21 91-42 54 33-46-10-37 18 5-11-67 29-49-17Z"/>
      <path fill="light-dark(#85aecf, #304770)" d="M0 316Q118 338 226 428T600 536L920 520Q1070 387 1205 403T1440 331V620H0Z"/>
      <path fill="url(#water)" d="M0 548h1440v352H0Z"/>
      <path fill="light-dark(#5488ac, #23385c)" d="M0 427q79-1 205 65t301 68H0Zm1440-81q-138 16-246 118t-280 101h526Z"/>
      <path stroke="light-dark(#fffbe9, #a6cdef)" strokeWidth="3" strokeLinecap="round" opacity=".62" d="M232 569h106m-75 9h27m9 0h53m-127 12h86m-38 10h53m-81 19h45m-84 28h67m17 1h30m-68 36h55m667-95h63m-12 48h111m-45 23h27m-226 78h58M420 781h106"/>
      <g fill="light-dark(#386789, #162b4a)">
        <path d="M0 494q78 72 213 112L0 621Zm1440 8q-174 16-259 83l259 16Z"/>
        <use href="#fir" x="85" y="483"/><use href="#fir" x="112" y="504"/><use href="#fir" x="1313" y="472"/><use href="#fir" x="1333" y="451"/>
      </g>
      <g fill="light-dark(#224968, #0b192f)">
        <path d="M0 604Q198 650 336 792T855 921H0ZM1440 584q-93 85-240 114T842 900h598Z"/>
        <g transform="translate(25 411) scale(3)"><use href="#fir"/><use href="#fir" x="22" y="14"/><use href="#fir" x="49" y="22"/></g>
        <g transform="translate(1376 412) scale(3)"><use href="#fir"/><use href="#fir" x="-28" y="16"/><use href="#fir" x="-63" y="22"/></g>
        <use href="#fir" x="1157" y="668"/><use href="#fir" x="1136" y="674"/><use href="#fir" x="242" y="665"/>
      </g>
    </svg>
  </div>;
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
    <Lake/>
    <section className={`entry-page${className ? ` ${className}` : ''}`} aria-labelledby={titleID}>
      <div className="entry-card">
        <a className="brand" href="/ui">Factory</a>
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
