import { createContext, Fragment, useContext, useLayoutEffect, useRef, type ReactNode } from 'react';
import { ToastSlot } from './actions';
import { Icon, type IconName } from './icons';

export function LoadingRows() {
  return <div className="loading-rows" aria-hidden="true"><span /><span /><span /></div>;
}
// QuietEmpty is a list with nothing in it: one picture and a few words.
export function QuietEmpty({ icon, children }: { icon: IconName; children: ReactNode }) {
  return <div className="quiet-empty"><span className="row-mark"><Icon name={icon}/></span>{children}</div>;
}

// Breakable lets a long name wrap after "/" and "_", as it already does after "-".
export function Breakable({ name }: { name: string }) {
  return name.split(/(?<=[/_])/).map((part, index) => <Fragment key={index}>{index > 0 && <wbr/>}{part}</Fragment>);
}

export function ListError({ message, retry, pending }: { message: string; retry: () => void; pending?: boolean }) {
  // The button stays focusable while a retry runs, so keyboard focus is still on it if the retry fails.
  return <p data-message="error" className="list-error">
    <span>{/^Request failed \(\d{3}\)\.$/.test(message) ? 'Factory could not load this list.' : message}</span>
    <button type="button" className="secondary" aria-disabled={pending} onClick={() => { if (!pending) retry(); }}>Try again</button>
  </p>;
}

// PageNotices carries the frame's own page-level notices (such as the setup result) into the page's message slot.
export const PageNotices = createContext<ReactNode>(null);

// Page is the one layout for every main page: a header row with the page title (the page's only h1), an optional
// count and a tools slot on the right, an optional subtitle under it, then one slot for page-level messages (the action toast first), then the
// body. problem is why a change of the title itself was refused, so it stands right under the title, above the toast. The tools stay on the title row at every width; the title shortens first. Keyboard order follows the reading
// order: back link, title, tools, messages, body.
export function Page({ id, title, count, subtitle, back, tools, problem, messages, className, label, children }: {
  id: string;
  title: ReactNode;
  count?: ReactNode;
  subtitle?: ReactNode;
  back?: ReactNode;
  tools?: ReactNode;
  problem?: string;
  messages?: ReactNode;
  className?: string;
  // label makes the page a named region, for a page whose visible title is not its best name.
  label?: string;
  children?: ReactNode;
}) {
  // Tools and subtitles can wrap. Leave the actual header height clear for anchors and keyboard focus.
  const head = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const header = head.current!;
    if (header.closest('.has-canvas')) return;
    const root = document.documentElement.style;
    const measure = () => root.setProperty('--page-head-height', header.offsetHeight + 'px');
    const observer = new ResizeObserver(measure);
    observer.observe(header, { box: 'border-box' });
    measure();
    return () => { observer.disconnect(); root.removeProperty('--page-head-height'); };
  }, [className]);
  const notices = useContext(PageNotices);
  const titleID = `${id}-title`;
  const Frame = label ? 'section' : 'div';
  return <Frame className={'page-frame' + (className ? ' ' + className : '')} data-page={id} aria-label={label}>
    <header ref={head} className="page-head">
      {back}
      <div className="page-title">
        <h1 id={titleID} tabIndex={-1}>{title}</h1>
        {count !== undefined && count !== null && count !== false && <span className="page-count">{count}</span>}
      </div>
      {tools && <div className="page-actions">{tools}</div>}
      {subtitle && <p className="page-subtitle">{subtitle}</p>}
    </header>
    <div className="page-messages">{problem && <p id={`${id}-problem`} data-message="error">{problem}</p>}<ToastSlot rank={1} />{notices}{messages}</div>
    <div className="page-content">{children}</div>
  </Frame>;
}
