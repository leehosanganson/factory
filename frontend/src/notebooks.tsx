import { Component, useEffect, useRef, useState } from 'react';
import type { FormEvent, ReactNode } from 'react';
import { Markdown } from './markdown';

// The notebook screens: the list of notebooks, a notebook's pages, and one page read or edited.
// They use the operator's folder routes under /ui/api/v1/folder/notebooks.

type NotebookSummary = { name: string; title: string };
type PageInfo = { file: string; title: string; hash: string; size: number; updated_at: string };
type PageList = { pages: PageInfo[]; truncated: boolean; skipped: { file: string; problem: string }[] };
type PageRead = { page: PageInfo; content: string };

export const notebookTemplates = [
  { id: 'blank', label: 'Blank' },
  { id: 'house-renovation', label: 'House renovation' },
  { id: 'property-purchase', label: 'Property purchase' },
  { id: 'product-research', label: 'Product research' },
  { id: 'diary', label: 'Diary' },
];

const base = '/ui/api/v1/folder/notebooks';
const loadFailure = "Factory couldn't load your notebooks. Refresh the page to try again.";
const leaveWarning = 'You have unsaved text on this page. Leave without saving? It stays in this tab until you save or discard it.';
const discardWarning = 'Discard your unsaved text?';
const staleMessage = 'This page changed while you were editing. Your text is kept below. Reload to see the newest version, then Save to replace it with your text.';

class NotebookError extends Error {
  code: string;
  constructor(code: string, message: string) {
    super(message);
    this.code = code;
  }
}

function messageOf(caught: unknown): string {
  return caught instanceof Error && caught.message ? caught.message : "Factory couldn't finish this. Try again.";
}

// notebookCall sends one request to the notebook routes. Changes send the CSRF token.
async function notebookCall<T>(path: string, method = 'GET', csrf = '', body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf;
  const response = await fetch(`${base}${path}`, {
    method,
    headers,
    credentials: 'same-origin',
    cache: 'no-store',
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const value = await response.json().catch(() => ({}));
  if (!response.ok) {
    throw new NotebookError(value.error?.code ?? '', value.error?.message || "Factory couldn't finish this. Try again.");
  }
  return value as T;
}

function decodePart(part: string): string {
  try {
    return decodeURIComponent(part);
  } catch {
    return '';
  }
}

// notebookRoute reads #notebook/<name> or #notebook/<name>/<page file> from the address.
export function notebookRoute(hash: string): { name: string; file: string } {
  const [name = '', file = ''] = hash.replace(/^#notebook\//, '').split('/').map(decodePart);
  return { name, file };
}

function notebookHref(name: string): string {
  return `#notebook/${encodeURIComponent(name)}`;
}

function pageHref(name: string, file: string): string {
  return `#notebook/${encodeURIComponent(name)}/${encodeURIComponent(file)}`;
}

function updatedText(value: string): string {
  const time = new Date(value);
  return Number.isNaN(time.getTime()) ? '' : `Updated ${time.toLocaleString()}`;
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

// The open page's unsaved-text check. The App asks before any hash change, so a link, the Back
// button or Sign out cannot silently drop typed text.
let unsavedCheck: (() => boolean) | null = null;

// allowLeave returns true when a navigation may go ahead. With unsaved text it asks first.
export function allowLeave(): boolean {
  if (!unsavedCheck || !unsavedCheck()) return true;
  return window.confirm(leaveWarning);
}

// NotebookScreen chooses the notebook screen for the address.
export function NotebookScreen({ csrf, hash }: { csrf: string; hash: string }) {
  const { name, file } = notebookRoute(hash);
  return (
    <PageBoundary key={hash}>
      {!name && <NotebooksPage csrf={csrf} />}
      {name && file && <NotebookPage key={`${name}/${file}`} csrf={csrf} name={name} file={file} />}
      {name && !file && <NotebookPages key={name} name={name} />}
    </PageBoundary>
  );
}

// PageBoundary shows a plain message when a page cannot be drawn, so one bad page does not blank the dashboard.
class PageBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError(): { failed: boolean } {
    return { failed: true };
  }

  render() {
    if (this.state.failed) {
      return (
        <section className="notebook-page" aria-labelledby="notebook-failed-title">
          <h2 id="notebook-failed-title">Notebook unavailable</h2>
          <p role="alert" className="notebook-error">Factory couldn't show this page. Reload the page to try again.</p>
        </section>
      );
    }
    return this.props.children;
  }
}

// NotebooksPage lists the notebooks and offers New notebook.
export function NotebooksPage({ csrf }: { csrf: string }) {
  const [notebooks, setNotebooks] = useState<NotebookSummary[]>();
  const [failed, setFailed] = useState('');
  const [creating, setCreating] = useState(false);
  useEffect(() => {
    let active = true;
    notebookCall<{ notebooks: NotebookSummary[] }>('')
      .then((value) => { if (active) setNotebooks(value.notebooks); })
      .catch((caught) => { if (active) setFailed(caught instanceof NotebookError && caught.message ? caught.message : loadFailure); });
    return () => { active = false; };
  }, []);
  return (
    <section className="notebook-page" aria-labelledby="notebooks-title">
      <div className="notebook-heading">
        <h1 id="notebooks-title">Notebooks</h1>
        {!creating && <button type="button" onClick={() => setCreating(true)}>New notebook</button>}
      </div>
      {creating && <NewNotebook csrf={csrf} cancel={() => setCreating(false)} />}
      {failed && <p role="alert" className="notebook-error">{failed}</p>}
      {!failed && !notebooks && <p className="muted" role="status">Loading notebooks…</p>}
      {notebooks && notebooks.length === 0 && <p className="empty">No notebooks yet. Create one to start writing.</p>}
      {notebooks && notebooks.length > 0 && (
        <ul className="notebook-list" aria-label="Your notebooks">
          {notebooks.map((notebook) => (
            <li key={notebook.name}><a className="notebook-link" href={notebookHref(notebook.name)}>{notebook.title || notebook.name}</a></li>
          ))}
        </ul>
      )}
    </section>
  );
}

// NewNotebook takes a title and a starting template. Success opens the new notebook.
function NewNotebook({ csrf, cancel }: { csrf: string; cancel: () => void }) {
  const [title, setTitle] = useState('');
  const [template, setTemplate] = useState('blank');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  async function submit(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError('');
    try {
      const created = await notebookCall<{ name: string }>('', 'POST', csrf, { title: title.trim(), template });
      window.location.hash = notebookHref(created.name);
    } catch (caught) {
      setError(messageOf(caught));
      setBusy(false);
    }
  }
  const needsTitle = title.trim() === '';
  const hint = needsTitle ? 'new-notebook-hint' : undefined;
  return (
    <section className="new-notebook">
    <form className="notebook-form" onSubmit={submit} aria-labelledby="new-notebook-title">
      <h2 id="new-notebook-title">New notebook</h2>
      <label htmlFor="notebook-title">Notebook title</label>
      <input id="notebook-title" value={title} maxLength={80} required aria-describedby={hint} onChange={(event) => setTitle(event.target.value)} />
      <label htmlFor="notebook-template">Start from</label>
      <select id="notebook-template" value={template} onChange={(event) => setTemplate(event.target.value)}>
        {notebookTemplates.map((option) => <option key={option.id} value={option.id}>{option.label}</option>)}
      </select>
      {error && <p role="alert" className="notebook-error">{error}</p>}
      <div className="actions">
        <button type="submit" disabled={busy || needsTitle} aria-describedby={hint}>{busy ? 'Creating…' : 'Create notebook'}</button>
        <button type="button" className="secondary" onClick={cancel}>Cancel</button>
      </div>
      {needsTitle && <p id="new-notebook-hint" className="muted">Add a title first.</p>}
    </form>
    </section>
  );
}

// NotebookPages lists one notebook's pages. Files Factory cannot show are listed as skipped, with the reason.
function NotebookPages({ name }: { name: string }) {
  const [title, setTitle] = useState('');
  const [list, setList] = useState<PageList>();
  const [failed, setFailed] = useState('');
  useEffect(() => {
    let active = true;
    Promise.all([
      notebookCall<{ notebooks: NotebookSummary[] }>(''),
      notebookCall<PageList>(`/${encodeURIComponent(name)}/pages`),
    ])
      .then(([notebooks, pages]) => {
        if (!active) return;
        setTitle(notebooks.notebooks.find((notebook) => notebook.name === name)?.title || name);
        setList(pages);
      })
      .catch((caught) => { if (active) setFailed(caught instanceof NotebookError && caught.message ? caught.message : loadFailure); });
    return () => { active = false; };
  }, [name]);
  return (
    <section className="notebook-page" aria-labelledby="notebook-title">
      <p><a className="back-link" href="#notebooks">Back to notebooks</a></p>
      <h1 id="notebook-title">{title}</h1>
      {failed && <p role="alert" className="notebook-error">{failed}</p>}
      {!failed && !list && <p className="muted" role="status">Loading pages…</p>}
      {list && list.pages.length === 0 && <p className="empty">No pages yet.</p>}
      {list && list.pages.length > 0 && (
        <>
          <h2>Pages</h2>
          <ul className="page-list" aria-label="Pages">
            {list.pages.map((page) => (
              <li key={page.file}>
                <a className="page-link" href={pageHref(name, page.file)}>{page.title || page.file}</a>
                <span className="muted">{updatedText(page.updated_at)}</span>
              </li>
            ))}
          </ul>
        </>
      )}
      {list?.truncated && <p className="muted">This notebook has more pages than are listed here.</p>}
      {list && list.skipped.length > 0 && (
        <>
          <h2>Not shown</h2>
          <ul className="skipped-list" aria-label="Skipped files">
            {list.skipped.map((entry) => (
              <li key={entry.file}>
                <span className="skipped-label">Skipped</span> <strong>{entry.file}</strong>: {entry.problem}
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  );
}

// NotebookPage shows one page rendered from Markdown, and edits it in a textarea.
function NotebookPage({ csrf, name, file }: { csrf: string; name: string; file: string }) {
  const [loaded, setLoaded] = useState<PageRead>();
  const [failed, setFailed] = useState('');
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState('');
  const [baseHash, setBaseHash] = useState('');
  const [saving, setSaving] = useState(false);
  const [stale, setStale] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [notice, setNotice] = useState('');
  const [latest, setLatest] = useState<PageRead>();
  const [offer, setOffer] = useState<string | null>(null);
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;
  const dirty = editing && !!loaded && draft !== loaded.content;
  const key = draftKey(name, file, baseHash);
  const dirtyRef = useRef(false);
  dirtyRef.current = dirty;

  useEffect(() => {
    let active = true;
    notebookCall<PageRead>(pagePath)
      .then((value) => {
        if (!active) return;
        setLoaded(value);
        setBaseHash(value.page.hash);
        const stored = readDraft(draftKey(name, file, value.page.hash));
        setOffer(stored !== null && stored !== value.content ? stored : null);
      })
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath, name, file]);

  // The App checks this before any hash change, so a navigation with unsaved text asks first.
  useEffect(() => {
    unsavedCheck = () => dirtyRef.current;
    return () => { unsavedCheck = null; };
  }, []);

  // While the editor holds unsaved text, the text is kept for this tab and a reload or close asks first.
  // A stored draft the person has not chosen to restore or discard is left alone, so typing cannot overwrite it.
  // Text edited back to match the page clears the stored draft.
  useEffect(() => {
    if (!editing || !loaded || !baseHash || offer !== null) return;
    if (dirty) writeDraft(key, draft);
    else clearDraft(key);
  }, [editing, loaded, baseHash, dirty, draft, key, offer]);

  useEffect(() => {
    if (!dirty) return;
    const warnOnClose = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warnOnClose);
    return () => window.removeEventListener('beforeunload', warnOnClose);
  }, [dirty]);

  if (failed) {
    return (
      <section className="notebook-page" aria-labelledby="notebook-page-title">
        <p><a className="back-link" href={notebookHref(name)}>Back to pages</a></p>
        <h1 id="notebook-page-title">Page</h1>
        <p role="alert" className="notebook-error">{failed}</p>
      </section>
    );
  }
  if (!loaded) return <p className="muted" role="status">Loading page…</p>;

  function startEditing() {
    setDraft(loaded!.content);
    setSaveError('');
    setNotice('');
    setEditing(true);
  }

  function restoreOffer() {
    if (offer === null) return;
    setDraft(offer);
    setOffer(null);
    setSaveError('');
    setNotice('');
    setEditing(true);
  }

  function discardOffer() {
    clearDraft(key);
    setOffer(null);
  }

  function cancelEditing() {
    if (dirty && !window.confirm(discardWarning)) return;
    // Cancel clears only the draft this visit wrote. A draft still offered above is kept.
    if (offer === null) clearDraft(key);
    setEditing(false);
    setDraft(loaded!.content);
    setStale(false);
    setSaveError('');
    setLatest(undefined);
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    setSaving(true);
    setSaveError('');
    setNotice('');
    try {
      const value = await notebookCall<{ page: PageInfo }>(pagePath, 'PUT', csrf, { content: draft, base_hash: baseHash });
      // Like Cancel, Save clears only the draft this visit wrote. A draft still offered above is kept.
      if (offer === null) clearDraft(key);
      setLoaded({ page: value.page, content: draft });
      setBaseHash(value.page.hash);
      setEditing(false);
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
      const value = await notebookCall<PageRead>(pagePath);
      setLatest(value);
      setBaseHash(value.page.hash);
      setStale(false);
      setNotice('Reloaded. The newest version is shown under the editor. Your text is still in the editor.');
    } catch (caught) {
      setSaveError(messageOf(caught));
    }
  }

  return (
    <section className="notebook-page page-view" aria-labelledby="notebook-page-title">
      <a className="back-link" href={notebookHref(name)}>Back to pages</a>
      <h1 id="notebook-page-title">{loaded.page.title || loaded.page.file}</h1>
      {notice && <p role="status" className="notebook-status">{notice}</p>}
      {offer !== null && (
        <section className="draft-offer" aria-label="Unsaved text from earlier">
          <p>You have unsaved text from earlier. Restore it to edit it, or discard it.</p>
          <div className="actions">
            <button type="button" onClick={restoreOffer}>Restore it</button>
            <button type="button" className="secondary" onClick={discardOffer}>Discard it</button>
          </div>
        </section>
      )}
      {!editing && (
        <>
          <div className="actions">
            <button type="button" className={offer !== null ? 'secondary' : undefined} onClick={startEditing}>Edit page</button>
          </div>
          <article className="page-body" aria-label="Page">
            <PageBoundary>
              <Markdown source={loaded.content} shift={1} skipTitle={loaded.page.title} />
            </PageBoundary>
          </article>
        </>
      )}
      {editing && (
        <form className="page-editor" onSubmit={save}>
          <label htmlFor="page-text">Page text</label>
          <textarea id="page-text" className="page-textarea" value={draft} rows={18} readOnly={saving} onChange={(event) => setDraft(event.target.value)} />
          {saveError && <p role="alert" className="notebook-error">{saveError}</p>}
          <div className="actions">
            <button type="submit" disabled={saving || !dirty}>{saving ? 'Saving…' : 'Save'}</button>
            <button type="button" className="secondary" onClick={cancelEditing}>Cancel</button>
            {stale && <button type="button" className="secondary" onClick={() => void reload()}>Reload</button>}
          </div>
          {latest && (
            <section className="latest-version" aria-label="Latest version">
              <h2>Latest version</h2>
              <div className="page-body">
                <PageBoundary>
                  <Markdown source={latest.content} shift={1} />
                </PageBoundary>
              </div>
            </section>
          )}
        </form>
      )}
    </section>
  );
}
