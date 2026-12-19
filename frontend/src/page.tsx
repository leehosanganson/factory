import { createContext, useContext, type ReactNode } from 'react';

// PageNotices carries the frame's own page-level notices (such as the setup result) into the page's message slot.
export const PageNotices = createContext<ReactNode>(null);

// Page is the one layout for every main page: a header row with the page title (the page's only h1), an optional
// count or subtitle and a tools slot on the right, then one slot for page-level messages, then the body. Keyboard
// order follows the reading order: back link, title, tools, messages, body.
export function Page({ id, title, count, subtitle, back, tools, messages, className, label, children }: {
  id: string;
  title: ReactNode;
  count?: ReactNode;
  subtitle?: ReactNode;
  back?: ReactNode;
  tools?: ReactNode;
  messages?: ReactNode;
  className?: string;
  // label makes the page a named region, for a page whose visible title is not its best name.
  label?: string;
  children?: ReactNode;
}) {
  const notices = useContext(PageNotices);
  const titleID = `${id}-title`;
  const Frame = label ? 'section' : 'div';
  return <Frame className={'page-frame' + (className ? ' ' + className : '')} data-page={id} aria-label={label}>
    <header className="page-head">
      {back}
      <h1 id={titleID}>{title}</h1>
      {count !== undefined && count !== null && count !== false && <span className="page-count">{count}</span>}
      {tools && <div className="page-actions">{tools}</div>}
      {subtitle && <p className="page-subtitle">{subtitle}</p>}
    </header>
    <div className="page-messages">{notices}{messages}</div>
    <div className="page-content">{children}</div>
  </Frame>;
}
