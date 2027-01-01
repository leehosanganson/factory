import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from 'react';
import { announce, useAnnounce } from '../announcer';
import { CardPopover, moveFocus } from '../card-popover';
import { userHref } from '../route';
import { Face } from '../face';
import { Icon, IconButton } from '../icons';
import { confirmLayer, useLayer } from '../layer';
import type { CommentMessage } from './contract';
import { useKeyboardInset } from './delegate';
import { placeBeside, samePlace, When, type Place } from './live-people';
import { newComment, type LivePeople, type LiveSession, type ShownThread } from './session';

// Comments on a live page: a short exchange between people about some words of it, in the margin beside them, or in a
// sheet at the bottom of a narrow window. Comments whose text was deleted, and resolved ones, are reached from the list
// in the page's header.

const maxCommentLength = 4000;
const counterFrom = maxCommentLength - 400;
// The field grows with its text up to this many lines, then scrolls.
const maxLines = 6;

const fieldID = 'live-comment-text';

// openCardTarget is where focus goes in the open comment: its field, else its first button.
const openCardTarget = () => {
  const card = document.querySelector<HTMLElement>('.live-comment-card');
  return card?.querySelector<HTMLElement>('textarea') ?? card?.querySelector<HTMLElement>('button') ?? null;
};

// focusComment moves focus into the open comment, and answers whether there was one.
export function focusComment(): boolean {
  const target = openCardTarget();
  target?.focus();
  return !!target;
}

// CommentField is where a comment or a reply is typed. Enter sends it, Shift+Enter starts a new line, and its text
// stays when it could not be sent. stopped is why it cannot be sent at all any more; its text can still be copied.
function CommentField({ label, text, onText, send, stopped = '' }: { label: string; text: string; onText: (text: string) => void; send: (body: string) => Promise<string>; stopped?: string }) {
  const input = useRef<HTMLTextAreaElement>(null);
  const [busy, setBusy] = useState(false);
  const [refused, setError] = useState('');
  const error = stopped || refused;
  useAnnounce(error, 'assertive');
  useLayoutEffect(() => {
    const field = input.current;
    if (!field) return;
    const style = getComputedStyle(field);
    const most = parseFloat(style.lineHeight) * maxLines + parseFloat(style.paddingTop) + parseFloat(style.paddingBottom);
    field.style.height = 'auto';
    field.style.height = `${Math.min(field.scrollHeight, most)}px`;
    field.style.overflowY = field.scrollHeight > most ? 'auto' : 'hidden';
  }, [text]);
  const body = text.trim();
  // The server counts characters, not the UTF-16 units a string's length does.
  const length = [...body].length;
  const tooLong = length > maxCommentLength;
  async function submit() {
    if (busy || !body || tooLong || stopped) return;
    setBusy(true);
    setError('');
    const refused = await send(body);
    setBusy(false);
    setError(refused);
  }
  function onKeyDown(event: KeyboardEvent) {
    if (event.key !== 'Enter' || event.shiftKey || event.nativeEvent.isComposing) return;
    event.preventDefault();
    void submit();
  }
  const described = [error && `${fieldID}-error`, length >= counterFrom && `${fieldID}-count`].filter(Boolean).join(' ') || undefined;
  return (
    <div className="live-comment-field">
      <div className="live-instruct-row">
        <textarea ref={input} id={fieldID} rows={1} aria-label={label} placeholder={label} value={text} readOnly={busy} autoComplete="off"
          aria-invalid={error || tooLong ? true : undefined} aria-describedby={described}
          onChange={(event) => { onText(event.target.value); if (error) setError(''); }} onKeyDown={onKeyDown}/>
        <button type="button" className="icon-action live-instruct-send" aria-busy={busy || undefined} aria-label="Send" title="Send (Enter)" disabled={busy || !body || tooLong || !!stopped}
          onMouseDown={(event) => event.preventDefault()} onClick={() => void submit()}><Icon name={busy ? 'progress' : 'send'}/></button>
      </div>
      {length >= counterFrom && <p id={`${fieldID}-count`} className="live-instruct-count" data-over={tooLong || undefined}>{length.toLocaleString('en-US')} / {maxCommentLength.toLocaleString('en-US')}</p>}
      {error && <p id={`${fieldID}-error`} data-message="error" className="notebook-error">{error}</p>}
    </div>
  );
}

function Message({ message, onDelete }: { message: CommentMessage; onDelete?: () => void }) {
  return (
    <li className="live-comment-message">
      <a href={userHref('person', message.author)} aria-label={message.author_name}><Face name={message.author_name} className="live-face" captioned/></a>
      <span className="live-comment-by"><a className="live-comment-name" href={userHref('person', message.author)}>{message.author_name}</a><When at={message.created_at}/></span>
      {onDelete && <IconButton icon="trash" label="Delete" className="live-comment-delete" onClick={onDelete}/>}
      <p>{message.body}</p>
    </li>
  );
}

// LiveComments shows the comment that is open, or the field for a new one, beside the text it is about.
export function LiveComments({ session, people, container }: { session: LiveSession; people: LivePeople; container: RefObject<HTMLElement | null> }) {
  // Words typed and not sent stay with their comment while the page is open.
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const id = people.comment;
  if (!id) return null;
  return <CommentCard key={id} session={session} people={people} container={container} id={id}
    text={drafts[id] ?? ''} onText={(text) => setDrafts((all) => ({ ...all, [id]: text }))}
    onSent={(body) => setDrafts((all) => (all[id]?.trim() === body ? { ...all, [id]: '' } : all))}/>;
}

function CommentCard({ session, people, container, id, text, onText, onSent }: { session: LiveSession; people: LivePeople; container: RefObject<HTMLElement | null>; id: string; text: string; onText: (text: string) => void; onSent: (body: string) => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const messages = useRef<HTMLUListElement>(null);
  const [place, setPlace] = useState<Place | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  useAnnounce(error, 'assertive');
  const known = people.comments.find((entry) => entry.id === id);
  const thread = known ?? people.commentGone;
  const gone = !known && !!thread;
  // writes is true while focus is in the field, and removed counts the replies deleted here.
  const [writes, setWrites] = useState(false);
  const [removed, setRemoved] = useState(0);
  const added = useRef(false);
  const at = people.commentAt;
  const count = thread?.messages.length ?? 0;

  useLayoutEffect(() => {
    const measure = () => {
      const box = container.current;
      if (!box) return;
      const spot = at < 0 ? null : session.commentSpot(id, box);
      // A comment whose text is gone, or is not drawn because it is far away, stands at the top of what is visible.
      const top = Math.max(0, 80 - box.getBoundingClientRect().top);
      const next = placeBeside(spot ?? { top, bottom: top, left: 0 }, box);
      setPlace((previous) => (samePlace(previous, next) ? previous : next));
    };
    measure();
    // The words of a comment just opened are marked right after this, and are measured then.
    let left = false;
    queueMicrotask(() => { if (!left) measure(); });
    window.addEventListener('resize', measure);
    return () => {
      left = true;
      window.removeEventListener('resize', measure);
    };
  }, [session, container, id, at]);

  const sheet = place?.sheet ?? false;
  const inset = useKeyboardInset(sheet);
  // The sheet covers the bottom of the screen, so the text is scrolled clear of it.
  useLayoutEffect(() => {
    if (sheet) session.revealComment((ref.current?.offsetHeight ?? 0) + 16);
  }, [session, sheet, id]);
  const placed = !!place;
  const entered = people.commentEntered;
  useEffect(() => {
    if (placed && entered) focusComment();
  }, [placed, entered]);
  // The newest message is the one to read.
  useLayoutEffect(() => {
    if (messages.current) messages.current.scrollTop = messages.current.scrollHeight;
  }, [count, placed]);
  // The button that deleted a reply left with it, so focus goes on in the card: in its field, or on Close in a sheet,
  // where the field would bring up the keyboard.
  useEffect(() => {
    if (!removed || document.activeElement !== document.body) return;
    (sheet ? ref.current?.querySelector<HTMLElement>('.live-comment-close') : openCardTarget())?.focus();
  }, [removed, sheet]);
  const last = thread?.messages[count - 1];
  useAnnounce(last && !entered ? `Comment by ${last.author_name}: ${last.body}` : '');

  useLayer(ref, true, {
    close: () => session.closeComment(),
    initialFocus: 'none',
    returnFocus: () => session.editorElement(),
    kept: () => text.trim() !== '' && !added.current && !gone,
  });
  const typed = text.trim() !== '';
  useLayoutEffect(() => {
    session.holdComment(typed || writes);
    return () => session.holdComment(false);
  }, [session, typed, writes]);
  useEffect(() => {
    const away = (event: PointerEvent) => {
      if (!(event.target instanceof Element) || event.target.closest('.live-comment-card, [data-comment], dialog, .confirm-layer')) return;
      if (id !== newComment || !typed) session.closeComment();
    };
    document.addEventListener('pointerdown', away);
    return () => document.removeEventListener('pointerdown', away);
  }, [session, id, typed]);

  const writing = id === newComment;
  if (!writing && !thread) return null;

  async function act(change: () => Promise<string>, said: string) {
    if (busy) return false;
    setBusy(true);
    setError('');
    const refused = await change();
    setBusy(false);
    setError(refused);
    if (!refused) announce(said);
    return !refused;
  }
  async function remove(message: CommentMessage, first: boolean) {
    const sure = await confirmLayer({ title: first ? 'Delete this comment?' : 'Delete this reply?', body: first && count > 1 ? 'Its replies are deleted too.' : '', action: 'Delete', danger: true });
    if (!sure || !await act(() => session.deleteMessage(id, message.id), first ? 'Comment deleted' : 'Reply deleted')) return;
    if (first) session.closeComment(id);
    else setRemoved((all) => all + 1);
  }
  async function send(body: string) {
    const refused = writing ? await session.addComment(body, () => { added.current = true; }) : await session.reply(id, body);
    if (refused) return refused;
    onSent(body);
    announce(writing ? 'Comment added' : 'Reply added');
    return '';
  }
  async function resolve(thread: ShownThread) {
    if (await act(() => session.settleComment(id, !thread.resolved), thread.resolved ? 'Reopened' : 'Resolved') && !thread.resolved) session.closeComment(id);
  }

  const quote = (writing ? people.commentQuote : thread!.quote).replace(/\s+/g, ' ').trim();
  return (
    <div ref={ref} className={`live-suggest-pop live-comment-card${sheet ? ' is-sheet' : ''}`} role="group" aria-label={writing ? 'New comment' : 'Comment'}
      onFocus={(event) => setWrites(event.target.id === fieldID)}
      onBlur={() => { if (document.activeElement === document.body) setWrites(false); }}
      style={!place ? { visibility: 'hidden' } : place.sheet ? { bottom: inset || undefined } : { top: place.top, left: place.left }}>
      <div className="live-comment-head">
        <Quote text={quote} detached={thread?.detached}/>
        {known && people.canEdit && <IconButton icon={known.resolved ? 'refresh' : 'checkCircle'} label={known.resolved ? 'Reopen' : 'Resolve'} aria-disabled={busy} onClick={() => void resolve(known)}/>}
        <IconButton icon="close" label="Close" className="live-comment-close" onClick={() => session.closeComment()}/>
      </div>
      {thread && <ul ref={messages} className="live-comment-messages">
        {thread.messages.map((message, index) => <Message key={message.id} message={message} onDelete={message.mine && known && people.canEdit ? () => void remove(message, index === 0) : undefined}/>)}
      </ul>}
      {thread?.resolved && <p className="live-comment-resolved"><Icon name="checkCircle"/>{thread.resolvedBy ? `Resolved by ${thread.resolvedBy}` : 'Resolved'}</p>}
      {error && <p data-message="error" className="notebook-error">{error}</p>}
      {(people.canEdit ? !thread?.resolved || typed || writes : typed) && <CommentField label={writing ? 'Comment' : 'Reply'} text={text} onText={onText} send={send} stopped={gone ? 'This comment was deleted.' : people.canEdit ? '' : 'You can no longer comment here.'}/>}
    </div>
  );
}

// Quote is the text a comment is about, struck through once it was deleted from the page.
function Quote({ text, detached }: { text: string; detached?: boolean }) {
  return detached
    ? <del className="live-comment-quote" title={text}><span className="sr-only">Deleted text: </span>{text}</del>
    : <span className="live-comment-quote" title={text}>{text}</span>;
}

// CommentList is the page header's button for the comments on the page, and the list it opens: the open ones in page
// order, then the resolved ones. A page without comments has no button.
export function CommentList({ session, people }: { session: LiveSession; people: LivePeople }) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  // chosen is true once a comment was picked, which takes the focus instead of the button.
  const chosen = useRef(false);
  const waiting = people.comments.filter((thread) => !thread.resolved);
  const threads = [...waiting, ...people.comments.filter((thread) => thread.resolved)];
  if (!threads.length) {
    if (open) setOpen(false);
    return null;
  }
  const label = waiting.length ? `${waiting.length} open ${waiting.length === 1 ? 'comment' : 'comments'}` : 'Resolved comments';
  return <>
    <button ref={button} type="button" className="live-roster live-comment-count" aria-haspopup="dialog" aria-expanded={open} aria-label={label} title={label}
      onClick={() => { chosen.current = false; setOpen(!open); }}>
      <Icon name="marginNote"/>{waiting.length > 0 && <span>{waiting.length}</span>}
    </button>
    {open && <CardPopover label="Comments" anchor={() => button.current} returnFocus={() => (chosen.current ? openCardTarget() : button.current)} onClose={() => setOpen(false)}>
      <ul className="live-roster-names live-comment-list" onKeyDown={(event) => moveFocus(event, 'button')}>
        {threads.map((thread) => <li key={thread.id}>
          <button type="button" className="live-roster-row" onClick={() => { chosen.current = true; setOpen(false); session.showComment(thread.id); }}>
            <Face name={thread.messages[0]?.author_name ?? ''} className="live-face" captioned/>
            <span className="live-roster-who"><span className="live-comment-first">{thread.messages[0]?.body}</span><Quote text={thread.quote.replace(/\s+/g, ' ').trim()} detached={thread.detached}/></span>
            {thread.resolved && <span className="live-comment-done" title="Resolved"><Icon name="checkCircle"/><span className="sr-only">Resolved</span></span>}
          </button>
        </li>)}
      </ul>
    </CardPopover>}
  </>;
}
