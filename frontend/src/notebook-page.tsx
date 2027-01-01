import { IconButton, IconLink } from './icons';
import { confirmLayer, MenuButton } from './layer';
import { moveFocus } from './card-popover';
import { FolderNames } from './folder-names';
import { ProjectPictureMark } from './project-pictures';
import { phoneLayout, smallScreen } from './layout';
import { Component, useContext, useDeferredValue, useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { flushSync } from 'react-dom';
import { headings } from './live/sections';
import { Markdown, plainInline } from './markdown';
import { PageLinks, usePages } from './page-links';
import { editorPictures } from './editor/pictures';
import { EditorFind } from './editor/find';
import { EditorLinks } from './editor/links';
import { FindBar, type Finding } from './find-bar';
import { useNarrowScreen } from './phone-fold';
import { cellAt, cellForFormat, tableKey } from './editor/tables';
import { tableGrid } from './editor/table-grid';
import { moveSelected, type MoveOutcome } from './editor/blocks';
import { blockDrag } from './editor/block-drag';
import { formatPage } from './page-format';
import type { FormatAction } from './page-format';
import { tableCsv } from './table-csv';
import { notify } from './actions';
import { announce, useAnnounce } from './announcer';
import { Incoming } from './ticket-asset-lists';
import { useTabReturn } from './project-directory';
import { useAssetLinks } from './use-asset-links';
import { AssetTag } from './asset-tag';
import { MarkdownEditor } from './markdown-editor';
import { EditorView } from '@codemirror/view';
import { downloadFailure, findPages, messageOf, notebookCall, NotebookError, notebookWord, notebookZip, saveFile, type JobStatus, type PageInfo, type PageMatch, type PageRead } from './notebook-api';
import { historyHref, notebookHref, pageHref } from './notebook-links';
import { HandStatus, HandToAgent, readHighlight, sameHighlight, selectionAnnounced, shortened, type HandSetup, type Highlight, type PageFacts } from './notebook-hand';
import { NotebookReview, PageMenu } from './notebook-review';
import { PageTypeButton, PageTypeMark } from './page-type-mark';
import { changeType, pageBody, pageType, splitHead, typeOf, type PageType } from './page-types';
import { LiveSession, type FinishedDelegation } from './live/session';
import { livePath, openLive } from './live/transport';
import { pageTitle } from './page-names';
import { LiveGate, LiveStatusWord, useLiveStatus } from './live/live-status';
import { LiveAgents, LivePeopleStack, SuggestionBar, SuggestionPopover, useLivePeople, useReplies } from './live/live-people';
import { InstructField, ReplyField } from './live/delegate';
import { CommentList, focusComment, LiveComments } from './live/comments';
import { sectionSpan } from './live/sections';
import { agentAtStart, type AgentChoice } from './agent-field';
import { UpdatedLine } from './updated';
import { useNoteChange } from './note-changed';
import { EditorMenu } from './editor/menu';
import { EditorMenuList } from './editor/menu-list';
import { useAssetChoices, useLinkedAssets } from './asset-data';
import { assetOptions, insertOptions, pageOptions } from './editor/insert';

// One notebook page, rendered from Markdown and edited in a Markdown editor, with its unsaved-text guard.

const leaveWarning = 'Your unsaved text stays in this tab until you save or discard it.';
const liveWarning = 'Your last changes are not saved yet. If you leave now, you can lose them.';
const pictureWarning = 'The picture is still being added.';
const discardWarning = 'The text you typed here is removed.';
const staleMessage = 'This page changed while you were editing. Your text is kept below. Reload to see the newest version, then Save to replace it with your text.';

// carriedNotice is one line shown on the page after a screen change, such as a restore. The page reads it
// when it opens and clears it once it has been shown.
let carriedNotice = '';

// carryNotice sets the line the page shows when it next opens.
export function carryNotice(notice: string) {
  carriedNotice = notice;
}

// Unsaved text is kept in this tab's session storage, keyed by notebook, page and the version it was
// typed against, so it is offered again when the person comes back to the same page.
function draftKey(name: string, file: string, hash: string): string {
  return `factory-notebook-draft:${name}/${file}/${hash}`;
}

function readDraft(key: string): string | null {
  try {
    return window.sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeDraft(key: string, text: string) {
  try {
    window.sessionStorage.setItem(key, text);
  } catch {
    // Storage can be unavailable; the text stays in the editor for this visit.
  }
}

function clearDraft(key: string) {
  try {
    window.sessionStorage.removeItem(key);
  } catch {
    // Nothing to clear when storage is unavailable.
  }
}

// The open page's check of what leaving it would drop: the warning to show, or nothing. The App asks before any hash
// change, so a link, the Back button or Sign out cannot silently drop typed text or a picture.
let leaveCheck: (() => string) | null = null;

// hasUnsavedWork is true while the open page has typed text that is not saved, or a picture that is still being added.
export function hasUnsavedWork(): boolean {
  return !!leaveCheck?.();
}

// confirmLeave resolves true when a navigation may go ahead. With unsaved work it asks first.
export function confirmLeave(): Promise<boolean> {
  const body = leaveCheck?.();
  if (!body) return Promise.resolve(true);
  return confirmLayer({ title: 'Leave this page?', body, action: 'Leave' });
}

// PageBoundary shows a plain message when a page cannot be drawn, so one bad page does not blank the dashboard.
export class PageBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError(): { failed: boolean } {
    return { failed: true };
  }

  componentDidCatch() {
    announce("Factory couldn't show this page. Reload the page to try again.", 'assertive');
  }

  render() {
    if (this.state.failed) {
      return (
        <section className="notebook-page" aria-labelledby="notebook-failed-title">
          <h2 id="notebook-failed-title">Note unavailable</h2>
          <p data-message="error" className="notebook-error">Factory couldn't show this page. Reload the page to try again.</p>
        </section>
      );
    }
    return this.props.children;
  }
}

// The page text seam. A page's text is read from the server only by readPageText, changes only through NotebookPage's
// draft state (setDraft), and is written back only by savePageText against the version it was read at.
// When the server opens the page live (live/session.ts), the session sends every change instead, and these two
// functions are not used.
function readPageText(pagePath: string): Promise<PageRead> {
  return notebookCall<PageRead>(pagePath);
}

function savePageText(pagePath: string, csrf: string, content: string, baseHash: string): Promise<{ page: PageInfo }> {
  return notebookCall<{ page: PageInfo }>(pagePath, 'PUT', csrf, { content, base_hash: baseHash });
}

function useBacklinks(path: string) {
  const version = useTabReturn(path);
  const [answer, setAnswer] = useState<{ path: string; links: PageMatch[] }>();
  useEffect(() => {
    setAnswer(undefined);
    if (!path) return;
    const controller = new AbortController();
    findPages<{ links: PageMatch[] }>(path + '/links', controller.signal)
      .then(data => { if (!controller.signal.aborted) setAnswer({ path, links: data.links }); })
      .catch(() => { if (!controller.signal.aborted) setAnswer(undefined); });
    return () => controller.abort();
  }, [path, version]);
  return answer?.path === path ? answer.links ?? [] : [];
}

function LinkedFrom({ name, links }: { name: string; links: PageMatch[] }) {
  if (!links.length) return null;
  return <section className="linked-from" aria-labelledby="linked-title" tabIndex={-1}>
    <h2 id="linked-title">Linked from</h2>
    {links.map(link => <a key={link.file} href={pageHref(name, link.file)}>
      {link.title}<span className="muted">{plainInline(link.snippet)}</span>
    </a>)}
  </section>;
}

function PageOutline({ body, backlinks, jump }: { body: string; backlinks: number; jump: (from: number) => void }) {
  const sections = useMemo(() => headings(body).filter(section => section.title), [body]);
  if (!sections.length && !backlinks) return null;
  const firstLevel = sections.reduce((level, section) => Math.min(level, section.level), 6);
  const items = <>
    {backlinks > 0 && <button type="button" className="outline-links" onClick={() => window.requestAnimationFrame(() => {
      const target = document.querySelector<HTMLElement>('.writing-page .linked-from');
      target?.focus();
      target?.scrollIntoView({ block: 'center' });
    })}>Linked from <span>{backlinks}</span></button>}
    {sections.map(({ title, from, level }) => <button key={from} type="button" data-depth={level - firstLevel}
      onClick={() => jump(from)}>{plainInline(title)}</button>)}
  </>;
  return <>
    <MenuButton className="outline-menu" icon="bulletList" label="Page outline" menuClassName="download-options outline-items">{items}</MenuButton>
    <nav aria-label="Page outline" className="outline-margin outline-items" onKeyDown={event => moveFocus(event, 'button')}>{items}</nav>
  </>;
}

// repeatedHeading is the start of a page's text that only repeats its title, with the empty line after it.
function repeatedHeading(text: string, title: string): string {
  const gap = /^\n*/.exec(text)![0];
  const heading = `${gap}# ${title}\n`;
  return !text.startsWith(heading) ? '' : text.startsWith(heading + '\n') ? heading + '\n' : heading;
}

// NotebookPage shows one page rendered from Markdown, and edits it in a Markdown editor.
export function NotebookPage({ csrf, name, file: opened, setup }: { csrf: string; name: string; file: string; setup: HandSetup }) {
  const { project, folder } = useContext(FolderNames)(name);
  const projectName = project?.name || folder;
  const phone = useNarrowScreen(smallScreen);
  const [loaded, setLoaded] = useState<PageRead>();
  const [failed, setFailed] = useState('');
  const [mention, setMention] = useState<{ agent: string; remaining: string; line?: { text: string; place: ReturnType<LiveSession['follow']> } }>();
  useEffect(() => mention?.line?.place.letGo, [mention]);
  const [formatting, setFormatting] = useState(false);
  const [raw, setRaw] = useState(false);
  const [typedHead, setTypedHead] = useState(false);
  const [draft, setDraft] = useState('');
  const [baseHash, setBaseHash] = useState('');
  const [saving, setSaving] = useState(false);
  const [stale, setStale] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [notice, setNotice] = useState(() => carriedNotice);
  const [latest, setLatest] = useState<PageRead>();
  const [offer, setOffer] = useState<string | null>(null);
  const [handing, setHanding] = useState(false);
  const [handText, setHandText] = useState('');
  const [handJob, setHandJob] = useState<JobStatus>();
  const [revision, setRevision] = useState(0);
  // highlight is the text selected on the page now, and handHighlight is the one the open form was started with.
  const [highlight, setHighlight] = useState<Highlight | null>(null);
  const [handHighlight, setHandHighlight] = useState<Highlight | null>(null);
  const [handAgent, setHandAgent] = useState('');
  const [handQuote, setHandQuote] = useState<string | null>(null);
  const [handThread, setHandThread] = useState('');
  const [preview, setPreview] = useState(false);
  const [selection, setSelection] = useState<Highlight | null>(null);
  const pageEditor = useRef<EditorView | null>(null);
  const [copyNote, setCopyNote] = useState<{ ok: boolean; text: string } | null>(null);
  // The file Factory is making, while the page waits for it.
  const [preparing, setPreparing] = useState<'' | 'Word file' | 'zip'>('');
  const [downloadError, setDownloadError] = useState('');
  // mode is 'live' when the server opened the page live, and 'plain' when the page is read and saved by hand.
  const [mode, setMode] = useState<'probe' | 'live' | 'plain'>('probe');
  const [liveSession, setLiveSession] = useState<LiveSession | null>(null);
  // editorGeneration makes the live editor again when a remote change edits the hidden title.
  const [editorGeneration, setEditorGeneration] = useState(0);
  const liveStatus = useLiveStatus(liveSession);
  // A note renamed while it is open goes on here under its new name.
  const file = liveStatus?.file ?? opened;
  const livePeople = useLivePeople(liveSession);
  const reviewOne = useRef<HTMLButtonElement>(null);
  const editorBox = useRef<HTMLDivElement>(null);
  // instructAt names the selection the field for an agent's instruction is under, once the selection has settled;
  // dismissedAt is a selection whose field was dismissed. instructText is the instruction, kept across selections
  // until it is sent.
  const [{ at: instructAt, dismissed: dismissedAt }, setInstructState] = useState<{ at: string | null; dismissed: string | null }>({ at: null, dismissed: null });
  // instructNow is the same state as it is now, for selection events that arrive before the page renders again.
  const instructNow = useRef({ at: null as string | null, dismissed: null as string | null });
  const setInstruct = (at: string | null, dismissed: string | null) => {
    instructNow.current = { at, dismissed };
    setInstructState({ at, dismissed });
  };
  const dismissInstruct = () => setInstruct(instructNow.current.at, instructNow.current.at);
  const [instructText, setInstructText] = useState('');
  // instructAgent is the agent the "/" menu named for the selected section, until that selection goes.
  const [instructAgent, setInstructAgent] = useState<AgentChoice | null>(null);
  const [assetQuery, setAssetQuery] = useState<string>();
  const choices = useAssetChoices(name, assetQuery);
  const assets = useLinkedAssets(draft + '\n' + (latest?.content ?? ''));
  const [menu] = useState(() => new EditorMenu());
  const [pictureError, setPictureError] = useState('');
  // sending counts the pictures being added. Their upload stops when the page is left.
  const [sending, setSending] = useState(0);
  const [links] = useState(() => new EditorLinks(name));
  const [find] = useState(() => new EditorFind());
  const [finding, setFinding] = useState<Finding | null>(null);
  const openFind = () => {
    const state = pageEditor.current?.state;
    const words = state?.sliceDoc(state.selection.main.from, state.selection.main.to) ?? '';
    setFinding({ words: words.length <= 100 && !words.includes('\n') ? words : '' });
  };
  useEffect(() => {
    if (preview) return;
    const key = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey || !(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 'f') return;
      // Pressed again inside the bar, the browser's own search opens. A dialog over the page keeps that search too.
      if (!pageEditor.current || document.activeElement?.closest('.find-bar, [role="dialog"]')) return;
      event.preventDefault();
      openFind();
    };
    document.addEventListener('keydown', key);
    return () => document.removeEventListener('keydown', key);
  }, [preview]);
  const { list: pageList, pages, load: loadPages } = usePages(name, draft, mode === 'live');
  const changed = useNoteChange(name, file, loaded?.page.updated_at || pageList?.find(page => page.file === file)?.updated_at);
  useEffect(() => {
    links.setPages(pages, assets, [
      ...(setup.people ?? []).map(person => ({ ...person, kind: 'person' as const })),
      ...(setup.agents ?? []).map(agent => ({ kind: 'agent' as const, id: agent.name, name: agent.label })),
    ]);
    menu.refresh();
  }, [links, menu, pages, assets, editorGeneration, liveSession, setup.people, setup.agents]);
  useEffect(() => { menu.refresh(); }, [menu, choices]);
  const settle = useRef<{ timer?: number; pointer: boolean }>({ pointer: false });
  const csrfRef = useRef(csrf);
  csrfRef.current = csrf;
  // The preview renders the draft at a lower priority, so typing stays responsive on a long page.
  const previewSource = useDeferredValue(draft);
  const bodyRef = useRef<HTMLElement>(null);
  const toolRef = useRef<HTMLButtonElement>(null);
  // returnFocus is set when the form is cancelled, so focus goes back to the button that opened it.
  const returnFocus = useRef(false);
  // holdRef is set while the person presses the selection action. A tap can clear the selection before its click,
  // so selection changes are ignored until the press ends.
  const holdRef = useRef(false);
  const holdTimer = useRef<number | undefined>(undefined);
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  const incoming = useAssetLinks('linked_from', loaded?.page.asset_id);
  const legacy = !loaded?.page.asset_id || incoming.legacy;
  const backlinks = useBacklinks(loaded && legacy ? pagePath : '');
  const dirty = !liveSession && !!loaded && draft !== loaded.content;
  const title = loaded?.page.title || file;
  // Hide only the repeated Markdown title. Keep its exact spacing in saves and line references.
  const savedHeading = repeatedHeading(pageBody(loaded?.content ?? ''), title);
  const titleHidden = (text: string) => !raw && !!savedHeading && text.startsWith(savedHeading);
  // The page's head, which holds its type, is hidden too. One the person types here stays until the page opens again,
  // so their words never vanish while they write.
  const headSize = (text: string) => (typedHead ? 0 : splitHead(text)[0].length);
  const hidden = (text: string) => {
    const size = headSize(text);
    return size + (titleHidden(text.slice(size)) ? savedHeading.length : 0);
  };
  const hiddenNow = useRef(hidden);
  hiddenNow.current = hidden;
  const prefix = draft.slice(0, hidden(draft));
  const body = draft.slice(prefix.length);
  const readOnly = saving || handing || offer !== null || (!!liveStatus && !liveStatus.canEdit);
  // Hand-off text that has not been sent is unsaved text too, so the leave guard covers it.
  const drafted = dirty || (handing && handText.trim() !== '');
  // In a live page, a change the server has not accepted yet is unsaved too. No draft of it is stored, so leaving drops it.
  const unsent = !!liveStatus && liveStatus.write !== 'confirmed';
  const unsaved = drafted || unsent;
  const key = draftKey(name, file, baseHash);
  const dirtyRef = useRef(false);
  dirtyRef.current = unsaved;
  const warning = [drafted && leaveWarning, unsent && liveWarning, sending > 0 && pictureWarning].filter(Boolean).join(' ');
  const warningRef = useRef('');
  warningRef.current = warning;

  // The carried notice is shown once, so a later visit does not repeat it.
  useEffect(() => {
    carriedNotice = '';
  }, []);

  // openLiveEditor connects a new editor to the live session, whose text can be newer than the draft. The editor is made
  // again when the hidden title changes, at once, so the next key press reaches the new one.
  const openLiveEditor = (session: LiveSession) => {
    setDraft(session.text());
    return session.openEditor((text) => hiddenNow.current(text), (text, kept) => flushSync(() => {
      setDraft(text);
      if (!kept) setEditorGeneration((generation) => generation + 1);
    }));
  };

  // The page is opened live first. A server without live editing answers 404, and the page is then read and saved by hand. So
  // is one that the server cannot tell from another page later.
  useEffect(() => {
    let active = true;
    let session: LiveSession | null = null;
    openLive(livePath(name, opened)).catch(() => null).then((snapshot) => {
      if (!active) return;
      if (!snapshot?.identity) {
        setMode('plain');
        return;
      }
      session = new LiveSession(name, opened, () => csrfRef.current, snapshot);
      session.start();
      setLiveSession(session);
      setLoaded({ page: { file: opened, asset_id: snapshot.asset_id, title: pageTitle(opened, snapshot.text), hash: snapshot.hash, size: new TextEncoder().encode(snapshot.text).length, updated_at: '' }, content: snapshot.text });
      setDraft(snapshot.text);
      setBaseHash(snapshot.hash);
      setMode('live');
    });
    return () => {
      active = false;
      session?.close();
    };
  }, [name, opened]);

  // The address follows the new name without opening the page again, so the text, the caret and undo stay.
  const addressed = useRef(opened);
  useEffect(() => {
    if (file === addressed.current) return;
    addressed.current = file;
    window.history.replaceState(window.history.state, '', pageHref(name, file));
    setLoaded((current) => current && { ...current, page: { ...current.page, file, title: pageTitle(file, current.content) } });
  }, [name, file]);

  useEffect(() => {
    if (mode !== 'plain') return;
    let active = true;
    readPageText(pagePath)
      .then((value) => {
        if (!active) return;
        // A review can update this page. Never replace text typed while the update loaded.
        if (revision && dirtyRef.current) return;
        setLoaded(value);
        setDraft(value.content);
        setBaseHash(value.page.hash);
        const stored = readDraft(draftKey(name, file, value.page.hash));
        setOffer(stored !== null && stored !== value.content ? stored : null);
      })
      .catch((caught) => {
        if (!active) return;
        if (revision) setSaveError(messageOf(caught));
        else setFailed(messageOf(caught));
      });
    return () => { active = false; };
  }, [mode, pagePath, name, file, revision]);

  // The App checks this before any hash change, so a navigation with unsaved work asks first.
  useEffect(() => {
    leaveCheck = () => warningRef.current;
    return () => { leaveCheck = null; };
  }, []);

  // While the editor holds unsaved text, the text is kept for this tab and a reload or close asks first.
  // A stored draft the person has not chosen to restore or discard is left alone, so typing cannot overwrite it.
  // Text edited back to match the page clears the stored draft.
  useEffect(() => {
    if (liveSession || !loaded || !baseHash || offer !== null) return;
    if (dirty) writeDraft(key, draft);
    else clearDraft(key);
  }, [liveSession, loaded, baseHash, dirty, draft, key, offer]);

  useEffect(() => {
    if (!warning) return;
    const warnOnClose = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warnOnClose);
    return () => window.removeEventListener('beforeunload', warnOnClose);
  }, [warning]);

  useEffect(() => {
    if (!preview || handing) {
      setHighlight(null);
      return;
    }
    if (!loaded) return;
    const page: PageFacts = { file, title: loaded.page.title || file, hash: loaded.page.hash };
    const update = () => {
      if (holdRef.current) return;
      const next = readHighlight(bodyRef.current, page);
      setHighlight((previous) => (sameHighlight(previous, next) ? previous : next));
    };
    update();
    document.addEventListener('selectionchange', update);
    return () => document.removeEventListener('selectionchange', update);
  }, [preview, handing, loaded, pagePath, file]);

  // readSelection keeps the selected page text, with its line numbers in the saved page, for formatting and hand-off.
  function readSelection(view: EditorView) {
    readInstructAt(view);
    if (handing) return;
    const { from, to } = view.state.selection.main;
    const selected = view.state.sliceDoc(from, to);
    const text = selected.trim();
    if (!text) {
      setSelection(null);
      return;
    }
    const start = (prefix + view.state.sliceDoc(0, from + selected.indexOf(text))).split('\n').length;
    const next = { text, file, title, hash: baseHash, start, end: start + text.split('\n').length - 1 };
    setSelection(current => sameHighlight(current, next) ? current : next);
  }

  // selectionKey names the editor's selection while someone who can edit a live page has text selected.
  function selectionKey(view: EditorView) {
    const { from, to } = view.state.selection.main;
    return from !== to && liveSession?.getStatus().canEdit && !view.state.readOnly ? `${from}-${to}` : null;
  }

  // readInstructAt shows the field for an agent's instruction under the selection once it settles: the pointer is up
  // and the selection has stayed the same for a moment. It goes as soon as nothing is selected.
  function readInstructAt(view: EditorView) {
    window.clearTimeout(settle.current.timer);
    const key = selectionKey(view);
    const { at, dismissed } = instructNow.current;
    if (!key) {
      setInstruct(null, null);
      setInstructAgent(null);
      return;
    }
    if (key === at) return;
    // Someone else's change moves the selection while the instruction is being typed: the field stays with it.
    if (document.activeElement?.closest('.live-instruct, .live-comment-card')) {
      setInstruct(key, dismissed === at ? key : dismissed);
      return;
    }
    setInstruct(null, dismissed);
    settle.current.timer = window.setTimeout(() => {
      if (!settle.current.pointer && selectionKey(view) === key) setInstruct(key, instructNow.current.dismissed);
    }, 300);
  }

  // focusInstruct moves focus into the field for the selected text, showing it at once (Ctrl+Shift+Enter).
  function focusInstruct(view: EditorView) {
    const key = selectionKey(view);
    if (!key) {
      announce('Select some text first.');
      return;
    }
    window.clearTimeout(settle.current.timer);
    // The field is drawn and focused before the next key or change arrives; until then typing would replace the selection.
    flushSync(() => setInstruct(key, null));
    document.getElementById('live-instruct')?.focus();
  }

  // startComment opens the field for a comment on the selected text (Ctrl+Alt+M). It takes the place of the field for
  // an agent, which stays away until the selection changes.
  function startComment() {
    const view = pageEditor.current;
    if (!view || !liveSession) return;
    window.clearTimeout(settle.current.timer);
    const key = selectionKey(view);
    const refused = liveSession.startComment();
    if (refused) {
      notify(refused);
      return;
    }
    setInstruct(key, key);
    // A new comment that was already open moves to these words and keeps its place on the page, so it is focused here.
    focusComment();
  }

  // assignSection starts the hand-off of the section at the cursor: the instruction field on a live page, and the
  // Assign form on a page saved by hand.
  function assignSection(view: EditorView, agent: AgentChoice | null) {
    const { from, to } = sectionSpan(view.state.doc.toString(), view.state.selection.main.head);
    if (from === to) {
      announce('Write something first.');
      return;
    }
    view.dispatch({ selection: { anchor: from, head: to }, scrollIntoView: true });
    if (liveSession) {
      setInstructAgent(agent);
      focusInstruct(view);
      return;
    }
    const text = view.state.doc.toString();
    const start = (prefix + text.slice(0, from)).split('\n').length;
    setHandHighlight({ text: text.slice(from, to), file, title, hash: baseHash, start, end: start + text.slice(from, to).split('\n').length - 1 });
    setMention({ agent: agent?.name ?? '', remaining: prefix + text });
    setHanding(true);
  }
  const blockMoved = (outcome: MoveOutcome, words: string) => {
    if (outcome === 'moved') announce(words);
    if (typeof outcome === 'string') return;
    liveSession?.activate(outcome.suggestion);
    notify('Keep or drop the suggestion before you move this.');
  };
  const moveBlock = (view: EditorView, direction: 'up' | 'down') => blockMoved(moveSelected(view, direction), `Moved ${direction}`);
  const dropped = useRef(blockMoved);
  useEffect(() => { dropped.current = blockMoved; });
  const [grip] = useState(() => blockDrag((outcome) => dropped.current(outcome, 'Moved')));
  menu.onAssetQuery = setAssetQuery;
  menu.assets = (query, lineStart) => {
    const agents = lineStart ? setup.agents ?? [] : [];
    // A complete agent name at the start of a line belongs to the existing hand-off on Enter.
    if (agentAtStart(agents, query) || /^\d{4}-/.test(query)) return [];
    return assetOptions(choices, agents, query);
  };
  menu.options = (kind, state) => (kind === 'insert' ? insertOptions(setup.agents ?? [], assignSection, cellAt(state, state.selection.main.head) !== null) : pageOptions((pageList ?? []).filter((page) => page.file !== file)));
  menu.onOpen = (kind) => { if (kind === 'page') loadPages(); };

  // A selection made with the pointer settles when the pointer is let go, wherever that is. A pointerup the page never
  // hears, as when the window loses focus mid-drag, is forgotten on blur or Escape, so keyboard selections still settle.
  const readInstructNow = useRef(readInstructAt);
  readInstructNow.current = readInstructAt;
  useEffect(() => {
    if (!liveSession) return;
    const up = () => {
      if (!settle.current.pointer) return;
      settle.current.pointer = false;
      if (pageEditor.current) readInstructNow.current(pageEditor.current);
    };
    const forget = () => { settle.current.pointer = false; };
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') forget(); };
    document.addEventListener('pointerup', up);
    document.addEventListener('pointercancel', up);
    window.addEventListener('blur', forget);
    document.addEventListener('keydown', escape, true);
    return () => {
      document.removeEventListener('pointerup', up);
      document.removeEventListener('pointercancel', up);
      window.removeEventListener('blur', forget);
      document.removeEventListener('keydown', escape, true);
    };
  }, [liveSession]);

  // replyTo is the reply box on an agent's finished work.
  const replies = useReplies(livePeople);
  const replyTo = (done: FinishedDelegation) => liveSession && <ReplyField session={liveSession} file={file} agents={setup.agents ?? []} done={done} apart={replies.apart(done)}
    text={replies.draft(done.id)} onText={(text) => replies.write(done.id, text)} onFocus={() => replies.stay(done.id)} />;

  // Clicking anywhere outside the text and its field dismisses the field and leaves the selection as it was.
  const instructShown = !!liveSession && !!instructAt && instructAt !== dismissedAt;
  useEffect(() => {
    if (!instructShown) return;
    const away = (event: PointerEvent) => {
      if (!(event.target instanceof Node) || !editorBox.current?.contains(event.target)) {
        const { at } = instructNow.current;
        instructNow.current = { at, dismissed: at };
        setInstructState({ at, dismissed: at });
      }
    };
    document.addEventListener('pointerdown', away);
    return () => document.removeEventListener('pointerdown', away);
  }, [instructShown]);

  // A new highlight is announced once. The reference only changes for a different selection, so repeated
  // selectionchange events with the same words do not announce again.
  // Live pages have no hand-off button; the field itself is described in the editor's hint.
  useEffect(() => {
    if (!liveSession && (highlight || selection)) announce(selectionAnnounced);
  }, [highlight, selection, liveSession]);

  // Focus returns to the button that opened the form once it closes after a cancel.
  useEffect(() => {
    if (!handing && returnFocus.current) {
      returnFocus.current = false;
      toolRef.current?.focus();
    }
  }, [handing]);

  // A pending hold timer is dropped when the page leaves the screen, so it never sets state after unmount.
  useEffect(() => () => window.clearTimeout(holdTimer.current), []);

  async function cancelHanding() {
    if (handText.trim() !== '' && !(await confirmLayer({ title: 'Discard your text?', body: discardWarning, action: 'Discard', danger: true }))) return;
    returnFocus.current = true;
    setHanding(false);
    setMention(undefined);
    setHandText('');
    setHandHighlight(null);
  }

  // holdSelection keeps the selection action mounted while it is pressed. When the press ends, the selection is
  // read again after a short pause, so a selection that was cleared by the press goes away.
  function holdSelection() {
    holdRef.current = true;
    const release = () => {
      window.clearTimeout(holdTimer.current);
      holdTimer.current = window.setTimeout(() => {
        holdRef.current = false;
        if (!loaded) return;
        const page: PageFacts = { file, title: loaded.page.title || file, hash: loaded.page.hash };
        setHighlight((previous) => {
          const next = readHighlight(bodyRef.current, page);
          return sameHighlight(previous, next) ? previous : next;
        });
      }, 400);
    };
    window.addEventListener('pointerup', release, { once: true });
    window.addEventListener('pointercancel', release, { once: true });
  }

  // startHighlightHandOff opens the form for the highlight the person selected, and keeps it for the whole form.
  function startHighlightHandOff() {
    holdRef.current = false;
    setHandHighlight(highlight || selection);
    setHanding(true);
  }

  // clearHighlight drops the selection and returns the open form to a whole-page hand-off. Its text is kept.
  function clearHighlight() {
    window.getSelection()?.removeAllRanges();
    setHandHighlight(null);
  }

  useAnnounce(failed, 'assertive');
  useAnnounce(!failed && !loaded && 'Loading page', 'polite', 1000);
  useAnnounce(notice);
  useAnnounce(preparing && `Preparing the ${preparing}`, 'polite', 1000);
  useAnnounce(downloadError, 'assertive');
  useAnnounce(pictureError, 'assertive');
  useAnnounce(saveError, 'assertive');
  if (failed) {
    return (
      <section className="notebook-page" aria-labelledby="notebook-page-title">
        <p><IconLink icon="back" label="Back to pages" href={notebookHref(name)} /></p>
        <h1 id="notebook-page-title">Page</h1>
        <p data-message="error" className="notebook-error">{failed}</p>
      </section>
    );
  }
  if (!loaded) return <p className="muted" data-message="note">Loading page…</p>;

  // applyFormat runs one toolbar action on the editor's selection as one edit, so the editor's undo reverts it.
  function applyFormat(action: FormatAction) {
    const view = pageEditor.current;
    if (!view || view.state.readOnly) return;
    const { from, to } = view.state.selection.main;
    const cell = cellForFormat(view.state, from, to);
    if (cell !== undefined && (!cell || !['bold', 'italic', 'link'].includes(action))) {
      setNotice(cell ? 'A table cell cannot hold a heading or a list.' : 'Select text in one table cell to format it.');
      view.focus();
      return;
    }
    const edit = formatPage(view.state.doc.toString(), cell?.from ?? from, cell?.to ?? to, action);
    const unchanged = view.state.sliceDoc(edit.from, edit.to) === edit.insert;
    view.dispatch({
      ...(unchanged ? {} : { changes: { from: edit.from, to: edit.to, insert: edit.insert } }),
      selection: { anchor: edit.selectStart, head: edit.selectEnd },
      userEvent: 'input.format',
      scrollIntoView: true,
    });
    view.focus();
  }

  function moveFromToolbar(direction: 'up' | 'down') {
    const view = pageEditor.current;
    if (!view) return;
    moveBlock(view, direction);
    view.focus();
  }

  // download saves a file Factory makes from the saved pages: this page as a Word file, or the notebook's zip.
  async function download(what: 'Word file' | 'zip') {
    setPreparing(what);
    setDownloadError('');
    try {
      const { blob, fileName } = what === 'zip' ? { blob: await notebookZip(name), fileName: `${name}.zip` } : await notebookWord(name, file);
      saveFile(blob, fileName);
    } catch (caught) {
      setDownloadError(caught instanceof NotebookError && caught.message ? caught.message : downloadFailure);
    } finally {
      setPreparing('');
    }
  }

  // downloadTable saves one table of the saved page as <page>-table-<n>.csv, made in the browser from the cells shown.
  function downloadTable(table: HTMLTableElement, number: number) {
    saveFile(new Blob([tableCsv(table)], { type: 'text/csv;charset=utf-8' }), `${file.replace(/\.md$/, '')}-table-${number}.csv`);
  }

  // copyPage puts the rendered page on the clipboard as HTML, with plain text as the fallback, so Word and
  // Google Docs keep the headings, bold text, lists and tables.
  async function copyPage() {
    const body = bodyRef.current;
    if (!body) return;
    const title = loaded!.page.title || loaded!.page.file;
    try {
      if (typeof ClipboardItem === 'undefined' || !navigator.clipboard?.write) throw new Error('clipboard unavailable');
      const wrapper = document.createElement('div');
      const heading = document.createElement('h1');
      heading.textContent = title;
      wrapper.append(heading, ...Array.from(body.childNodes, (node) => node.cloneNode(true)));
      // The sideways-scroll cue under a wide table is screen help, not page text.
      // The Download as CSV button under each table is screen help too.
      wrapper.querySelectorAll('.markdown-table-cue, .markdown-table-tools, .markdown-code > button').forEach((cue) => cue.remove());
      // A link to a page of the notebook works outside Factory's own tab only with its whole address.
      wrapper.querySelectorAll<HTMLAnchorElement>('a[href^="#"]').forEach((link) => link.setAttribute('href', link.href));
      const cues = new Set(Array.from(body.querySelectorAll('.markdown-table-cue, .markdown-table-tools'), (cue) => cue.textContent ?? ''));
      const text = body.innerText.split('\n').filter((line) => !cues.has(line)).join('\n');
      const html = new Blob([wrapper.innerHTML], { type: 'text/html' });
      const plain = new Blob([`${title}\n\n${text}`], { type: 'text/plain' });
      await navigator.clipboard.write([new ClipboardItem({ 'text/html': html, 'text/plain': plain })]);
      setCopyNote({ ok: true, text: 'Copied. Paste it into Word or Google Docs.' });
      announce('Copied');
    } catch {
      setCopyNote({ ok: false, text: "This browser won't let Factory copy the page. Select the text on the page and copy it instead." });
      announce("This browser won't let Factory copy the page. Select the text on the page and copy it instead.", 'assertive');
    }
  }

  function offerMention(view: EditorView) {
    const { from, to: end } = view.state.selection.main;
    if (from !== end || (end < body.length && body[end] !== '\n')) return false;
    const start = body.lastIndexOf('\n', end - 1) + 1;
    const line = body.slice(start, end);
    if (!line.startsWith('@')) return false;
    const found = agentAtStart(setup.agents ?? [], line.slice(1));
    if (!found) return false;
    const remaining = prefix + body.slice(0, start) + body.slice(end + 1);
    setMention({ agent: found.agent.name, remaining, ...(liveSession ? { line: { text: line, place: liveSession.follow(prefix.length + start, prefix.length + end) } } : {}) });
    setHandText(line.slice(found.length + 1).trim());
    setHanding(true);
    return true;
  }

  // dropMention takes the line that was sent to the agent out of the page. On a live page others may have written since:
  // a line that somebody changed stays, also when the page has another line with the same words.
  function dropMention() {
    if (!mention) return;
    if (!liveSession) {
      setDraft(mention.remaining);
      return;
    }
    if (!mention.line) return;
    const { from, to } = mention.line.place.range;
    const line = mention.line.text;
    if (to - from !== line.length || !`\n${liveSession.text()}\n`.startsWith(`\n${line}\n`, from)) return;
    liveSession.change({ from, to: Math.min(to + 1, liveSession.text().length), insert: '' });
    setDraft(liveSession.text());
  }

  function restoreOffer() {
    if (offer === null) return;
    setDraft(offer);
    setOffer(null);
    setSaveError('');
    setNotice('');
  }

  function discardOffer() {
    clearDraft(key);
    setOffer(null);
  }

  function changePageType(type: PageType) {
    setSelection(null);
    if (liveSession) {
      liveSession.change(changeType(liveSession.text(), type));
      setDraft(liveSession.text());
      return;
    }
    const { from, to, insert } = changeType(draft, type);
    setDraft(draft.slice(0, from) + insert + draft.slice(to));
  }

  async function cancelEditing() {
    if (dirty && !(await confirmLayer({ title: 'Discard your edits?', body: discardWarning, action: 'Discard', danger: true }))) return;
    clearDraft(key);
    setDraft(loaded!.content);
    setStale(false);
    setSaveError('');
    setLatest(undefined);
  }

  async function save() {
    if (saving || !dirty || handing) return;
    setSaving(true);
    setSaveError('');
    setNotice('');
    try {
      const value = await savePageText(pagePath, csrf, draft, baseHash);
      clearDraft(key);
      setLoaded({ page: value.page, content: draft });
      setBaseHash(value.page.hash);
      setStale(false);
      setLatest(undefined);
      setNotice('Saved.');
    } catch (caught) {
      const isStale = caught instanceof NotebookError && caught.code === 'page_changed';
      setStale(isStale);
      setSaveError(isStale ? staleMessage : messageOf(caught));
    } finally {
      setSaving(false);
    }
  }

  // reload fetches the newest version. It appears below the editor, and the person's text stays in the editor.
  async function reload() {
    setSaveError('');
    try {
      const value = await readPageText(pagePath);
      setLatest(value);
      setBaseHash(value.page.hash);
      setStale(false);
      setNotice('Reloaded. The newest version is shown under the editor. Your text is still in the editor.');
    } catch (caught) {
      setSaveError(messageOf(caught));
    }
  }

  const live = handJob?.status === 'running' || handJob?.status === 'queued';
  const agent = live && handAgent ? handAgent : setup.agents?.length === 1 ? setup.agents[0].label : 'Any agent';
  function jump(from: number) {
    const view = pageEditor.current;
    if (!view || from > view.state.doc.length) return;
    view.dispatch({ selection: { anchor: from }, effects: EditorView.scrollIntoView(from, { y: 'center' }) });
    window.requestAnimationFrame(() => view.focus());
  }

  function startWith(mark: string) {
    const view = pageEditor.current;
    if (!view || view.state.readOnly || view.state.doc.length) return;
    view.focus();
    view.dispatch({ changes: { from: 0, insert: mark }, selection: { anchor: mark.length }, userEvent: 'input.type' });
  }

  return (
    <section className={`notebook-page page-view writing-page${preview ? ' with-preview' : ''}`} aria-labelledby="notebook-page-title">
      <div className="page-tools">
        <a className="note-project" href={notebookHref(name)} aria-label="Back to pages" aria-description={projectName} title={projectName}>
          <ProjectPictureMark mark={project ?? { id: name, notebook: true }} /><span>{projectName}</span>
        </a>
        {liveSession && livePeople && <LivePeopleStack session={liveSession} people={livePeople} />}
        {dirty && <IconButton icon="save" label="Save" title="Save" aria-keyshortcuts="Control+S Meta+S" disabled={saving || handing} onClick={() => void save()} />}
        <AssetTag type={typeOf(pageType(draft)).name} id={loaded.page.asset_id}/>
        {!phone && <IconLink icon="history" label="History" href={historyHref(name, file)} />}
        <PageMenu>
          <button type="button" aria-pressed={preview} onClick={() => { setPreview(!preview); setSelection(null); find.close(false); setFinding(null); }}>{preview ? 'Write' : 'Preview'}</button>
          {!preview && <button type="button" aria-keyshortcuts="Control+F Meta+F" onClick={() => window.setTimeout(openFind)}>Find</button>}
          <button type="button" aria-pressed={formatting} onClick={() => setFormatting(!formatting)}>Formatting</button>
          {(titleHidden(pageBody(draft)) || raw) && <button type="button" onClick={() => { setRaw(!raw); setSelection(null); }}>{raw ? 'Hide repeated title' : 'Edit Markdown title'}</button>}
          {phone && <a href={historyHref(name, file)}>History</a>}
          <button type="button" onClick={() => void copyPage()}>Copy formatted text</button>
          <button type="button" title="To make a PDF, choose Save as PDF as the destination in the print dialog." aria-description="To make a PDF, choose Save as PDF as the destination in the print dialog." onClick={() => window.print()}>Print or save as PDF</button>
          <button type="button" className="page-export" onClick={() => saveFile(new Blob([liveSession ? draft : loaded.content], { type: 'text/markdown;charset=utf-8' }), file)}>Download Markdown (.md)</button>
          <button type="button" disabled={preparing !== ''} onClick={() => void download('Word file')}>{preparing === 'Word file' ? 'Preparing the Word file…' : 'Download Word (.docx)'}</button>
          <button type="button" disabled={preparing !== ''} onClick={() => void download('zip')}>{preparing === 'zip' ? 'Preparing the zip…' : 'Download all notes (.zip)'}</button>
          {dirty && <button type="button" disabled={saving || handing} onClick={() => void cancelEditing()}>Discard edits</button>}
        </PageMenu>
        {finding && <FindBar find={find} finding={finding} onClose={() => setFinding(null)} />}
      </div>
      <header className="note-heading">
        <h1 id="notebook-page-title" title={title}>{title}</h1>
        <div className="note-meta">
          {liveStatus && !liveStatus.canEdit ? <PageTypeMark type={pageType(draft)} />
            : <PageTypeButton type={pageType(draft)} disabled={saving || handing || offer !== null} onPick={changePageType} />}
          <UpdatedLine {...changed}/>
          {!preview && <PageOutline body={body} backlinks={legacy ? backlinks.length : incoming.assets.length} jump={jump} />}
          {liveStatus && <LiveStatusWord status={liveStatus} />}
          {liveSession && livePeople && <CommentList session={liveSession} people={livePeople} />}
          <button type="button" aria-description={agent} title={`Assign to ${agent}`} className={live ? 'page-agent live' : 'page-agent'} ref={toolRef} disabled={saving || handing} aria-expanded={handing} onClick={() => setHanding(true)}>Assign</button>
        </div>
      </header>
      {handing && <HandToAgent csrf={csrf} name={name} text={handText} onText={setHandText} onCancel={() => void cancelHanding()}
        onClear={clearHighlight} highlight={handHighlight} setup={setup} initialAgent={mention?.agent || ''}
        unsaved={liveStatus ? !liveStatus.saved : (mention?.remaining ?? draft) !== loaded.content}
        onSent={(threadID, job, agentLabel, quote) => {
          setHandAgent(agentLabel);
          dropMention();
          setMention(undefined);
          setHandThread(threadID);
          setHandJob(job);
          setHandQuote(quote);
          setHanding(false);
          setHandText('');
          setHandHighlight(null);
          setSelection(null);
        }} />}
      <h1 className="print-title">{title}</h1>
      {highlight && !handing && !liveSession && <div className="selection-action" role="region" aria-label="Selected text">
        <p className="selection-words" aria-hidden="true">{shortened(highlight.text, 60)}</p>
        <button type="button" onMouseDown={event => event.preventDefault()} onPointerDown={holdSelection} onClick={startHighlightHandOff}>Assign this to an agent</button>
      </div>}
      {handJob && <HandStatus key={handThread} job={handJob} setJob={setHandJob} quote={handQuote} csrf={csrf} name={name} threadID={handThread} />}
      {handJob?.status === 'succeeded' && <NotebookReview key={handJob.id} name={name} jobID={handJob.id} csrf={csrf} level={2} threadID={handThread} onUpdate={() => setRevision(n => n + 1)} />}
      {notice && <p data-message="note" className="notebook-status">{notice}</p>}
      {liveSession && liveStatus && <LiveGate session={liveSession} status={liveStatus} />}
      {liveSession && livePeople && <LiveAgents session={liveSession} people={livePeople} replies={replies} reply={replyTo} />}
      {liveSession && livePeople && <SuggestionBar reviewOne={reviewOne} session={liveSession} people={livePeople} replies={replies} reply={replyTo} />}
      {offer !== null && (
        <section className="draft-offer" aria-label="Unsaved text from earlier">
          <p>You have unsaved text from earlier. Restore it to edit it, or discard it.</p>
          <div className="actions">
            <button type="button" onClick={restoreOffer}>Restore it</button>
            <button type="button" className="secondary" onClick={discardOffer}>Discard it</button>
          </div>
        </section>
      )}
      {preparing && <p data-message="note" className="notebook-status">Preparing the {preparing}…</p>}
      {downloadError && <p data-message="error" className="notebook-error">{downloadError}</p>}
      {copyNote && <p data-message={copyNote.ok ? 'note' : 'error'} className={copyNote.ok ? 'notebook-status' : 'notebook-error'}>{copyNote.text}</p>}
      {pictureError && <p data-message="error" className="notebook-error">{pictureError}</p>}
      {saveError && <p data-message="error" className="notebook-error">{saveError}</p>}
      {stale && <button type="button" className="secondary" onClick={() => void reload()}>Reload</button>}
      <div className="page-editor-panes" data-view={preview && !handing ? 'preview' : 'write'}>
        <div className="page-editor" ref={editorBox} data-instructing={instructShown || undefined} onPointerDownCapture={() => { settle.current.pointer = true; }}>
          <p id="page-text-hint" className="sr-only">Select text to format it{liveSession ? ', or press Control+Shift+Enter (Command+Shift+Enter on a Mac) to tell an agent what to do with it, or Control+Alt+M (Command+Option+M on a Mac) to comment on it' : ''}. Add a date like @2026-12-18, or a date and time like @2026-12-18 14:30, to a line to see it on This week. Type @ to link an asset, / to insert a picture, heading, list or table, and [[ to link to a page. Control+Alt+O (Command+Option+O on a Mac) opens the page outline. Control+Enter opens the link at the cursor, and Alt with an arrow key moves its block.</p>
          <MarkdownEditor id="page-text" label="Page text" describedBy="page-text-hint" autoFocus={!matchMedia(phoneLayout).matches}
            key={liveSession ? `live-${editorGeneration}-${raw}-${prefix.length - headSize(draft)}` : undefined}
            live={liveSession ? () => openLiveEditor(liveSession) : undefined}
            extensions={[menu.extension, links.extension, find.extension, editorPictures({ name, csrf, error: setPictureError, sending: (change) => setSending((count) => count + change) }), grip, tableGrid]}
            value={body} readOnly={readOnly}
            onView={(view) => { pageEditor.current = view; }}
            onSelectionChange={readSelection}
            onChange={(text) => {
              const next = liveSession ? liveSession.text() : prefix + text;
              if (!splitHead(draft)[0] && splitHead(next)[0]) setTypedHead(true);
              setDraft(next);
              setSelection(null);
              setNotice('');
            }}
            onKeyDown={(event, view) => {
              if (menu.key(event, view) || tableKey(event, view)) return true;
              if (event.altKey && (event.ctrlKey || event.metaKey) && !event.shiftKey && event.code === 'KeyO' && !event.isComposing) {
                const tools = view.dom.closest('.writing-page')?.querySelector('.note-meta');
                const trigger = tools?.querySelector<HTMLButtonElement>('.outline-menu > button');
                if (!trigger) return false;
                event.preventDefault();
                if (trigger.offsetWidth) {
                  trigger.focus();
                  trigger.click();
                } else tools?.querySelector<HTMLButtonElement>('.outline-margin button')?.focus();
                return true;
              }
              if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.shiftKey && !event.altKey && links.openAtCursor(view)) {
                event.preventDefault();
                return true;
              }
              if (event.key === 'Tab' && !event.shiftKey && livePeople?.active) {
                const decision = editorBox.current?.querySelector<HTMLButtonElement>('.live-suggest-pop button:enabled');
                if (decision) {
                  event.preventDefault();
                  decision.focus();
                  return true;
                }
              }
              if (event.key === 'Tab' && !event.shiftKey && livePeople?.comment && focusComment()) {
                event.preventDefault();
                return true;
              }
              // AltGr is Control and Alt together on some keyboards, where AltGr+M types a sign.
              if (liveSession && (event.code === 'KeyM' || event.key.toLowerCase() === 'm') && event.altKey && (event.ctrlKey || event.metaKey) && !event.shiftKey && !event.getModifierState('AltGraph')) {
                event.preventDefault();
                startComment();
                return true;
              }
              if ((event.key === 'ArrowUp' || event.key === 'ArrowDown') && event.altKey && !event.shiftKey && !event.ctrlKey && !event.metaKey && !view.state.readOnly) {
                event.preventDefault();
                moveBlock(view, event.key === 'ArrowUp' ? 'up' : 'down');
                return true;
              }
              // While the text is read-only, Ctrl/Cmd+S still must not open the browser's own Save page dialog.
              if (view.state.readOnly && (event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
                event.preventDefault();
                return true;
              }
              if (liveSession && !view.state.readOnly && (event.ctrlKey || event.metaKey) && event.shiftKey && !event.altKey && event.key === 'Enter') {
                event.preventDefault();
                focusInstruct(view);
                return true;
              }
              if (view.state.readOnly || event.isComposing || event.shiftKey || event.altKey) return false;
              if (!(event.ctrlKey || event.metaKey)) {
                if (event.key === 'Enter' && offerMention(view)) {
                  event.preventDefault();
                  return true;
                }
                return false;
              }
              const key = event.key.toLowerCase();
              if (key === 's') {
                event.preventDefault();
                void save();
                return true;
              }
              if (key === 'b' || key === 'i') {
                event.preventDefault();
                applyFormat(key === 'b' ? 'bold' : 'italic');
                return true;
              }
              return false;
            }} />
          {liveSession && instructShown && <InstructField session={liveSession} file={file} agents={setup.agents ?? []} at={instructAt!} text={instructText} onText={setInstructText} agent={instructAgent}
            onDismiss={dismissInstruct} onSent={dismissInstruct} container={editorBox} onNotReady={setup.refresh} />}
          {!body && !readOnly && !formatting && <div className="note-start" role="group" aria-label="Start writing">
            <button type="button" title="Insert" aria-label="Insert" onClick={() => startWith('/')}>/</button>
            <button type="button" title="Link to a page" aria-label="Link to a page" onClick={() => startWith('[[')}>[[</button>
          </div>}
          <EditorMenuList menu={menu} container={editorBox} />
          {liveSession && livePeople && <SuggestionPopover reviewOne={reviewOne} session={liveSession} people={livePeople} container={editorBox} />}
          {liveSession && livePeople && <LiveComments session={liveSession} people={livePeople} container={editorBox} />}
          {!handing && !offer && (selection || formatting) && (
            // A press leaves the focus where it is. On a phone the bar moves when the page gets the focus, and would slip from under the press.
            <div className="page-format" role="group" aria-label="Formatting" aria-controls="page-text" onMouseDown={(event) => event.preventDefault()}>
              <IconButton icon="heading" label="Heading" disabled={saving} onClick={() => applyFormat('heading')} />
              <IconButton icon="bold" label="Bold" disabled={saving} aria-keyshortcuts="Control+B Meta+B" onClick={() => applyFormat('bold')} />
              <IconButton icon="italic" label="Italic" disabled={saving} aria-keyshortcuts="Control+I Meta+I" onClick={() => applyFormat('italic')} />
              <IconButton icon="link" label="Link" disabled={saving} onClick={() => applyFormat('link')} />
              <IconButton icon="bulletList" label="Bulleted list" disabled={saving} onClick={() => applyFormat('bullet')} />
              <IconButton icon="numberList" label="Numbered list" disabled={saving} onClick={() => applyFormat('numbered')} />
              <IconButton icon="checklist" label="Checklist item" disabled={saving} onClick={() => applyFormat('checklist')} />
              <IconButton icon="moveUp" label="Move up" className="page-move-up" disabled={saving} aria-keyshortcuts="Alt+ArrowUp" onClick={() => moveFromToolbar('up')} />
              <IconButton icon="moveDown" label="Move down" className="page-move-down" disabled={saving} aria-keyshortcuts="Alt+ArrowDown" onClick={() => moveFromToolbar('down')} />
              {liveSession && <IconButton icon="marginNote" label="Comment" className="page-comment" disabled={!selection} aria-keyshortcuts="Control+Alt+M Meta+Alt+M" onClick={startComment} />}
              {selection && !liveSession && <button type="button" className="page-format-hand" aria-label="Assign this to an agent" onClick={startHighlightHandOff}><span className="page-format-hand-words">Assign this to an agent</span><span className="page-format-hand-short">Assign</span></button>}
            </div>
          )}
        </div>
        <section className="page-preview" aria-label="Preview">
          <article className="page-body" aria-label="Page" ref={bodyRef}>
            <PageBoundary>
              <PageLinks name={name} pages={pages} assets={assets}><Markdown source={pageBody(previewSource)} shift={1} skipTitle={loaded.page.title} tableDownload={downloadTable} /></PageLinks>
            </PageBoundary>
          </article>
        </section>
      </div>
      {latest && (
        <section className="latest-version" aria-label="Latest version">
          <h2>Latest version</h2>
          <div className="page-body">
            <PageBoundary>
              <PageLinks name={name} pages={pages} assets={assets}><Markdown source={pageBody(latest.content)} shift={1} /></PageLinks>
            </PageBoundary>
          </div>
        </section>
      )}
      {legacy ? <LinkedFrom name={name} links={backlinks} />
        : (incoming.assets.length > 0 || incoming.incomplete) && <div className="linked-from incoming-links" tabIndex={-1}>
          <Incoming assets={incoming.assets} incomplete={incoming.incomplete}/>
        </div>}
    </section>
  );
}
