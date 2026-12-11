import { useEffect, useState } from 'react';
import type { FormEvent } from 'react';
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
const leaveWarning = 'You have unsaved text on this page. Leave without saving?';
const discardWarning = 'Discard your unsaved text?';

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

// NotebookScreen chooses the notebook screen for the address.
export function NotebookScreen({ csrf, hash }: { csrf: string; hash: string }) {
  const { name, file } = notebookRoute(hash);
  if (!name) return <NotebooksPage csrf={csrf} />;
  if (file) return <NotebookPage key={`${name}/${file}`} csrf={csrf} name={name} file={file} />;
  return <NotebookPages key={name} name={name} />;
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
  return (
    <form className="notebook-form" onSubmit={submit} aria-label="New notebook">
      <label htmlFor="notebook-title">Notebook title</label>
      <input id="notebook-title" value={title} maxLength={80} required onChange={(event) => setTitle(event.target.value)} />
      <label htmlFor="notebook-template">Start from</label>
      <select id="notebook-template" value={template} onChange={(event) => setTemplate(event.target.value)}>
        {notebookTemplates.map((option) => <option key={option.id} value={option.id}>{option.label}</option>)}
      </select>
      {error && <p role="alert" className="notebook-error">{error}</p>}
      <div className="actions">
        <button type="submit" disabled={busy || title.trim() === ''}>{busy ? 'Creating…' : 'Create notebook'}</button>
        <button type="button" className="secondary" onClick={cancel}>Cancel</button>
      </div>
    </form>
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
// Unsaved text is kept after a stale save, so the person can copy it before they reload.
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
  const pagePath = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}`;

  useEffect(() => {
    let active = true;
    notebookCall<PageRead>(pagePath)
      .then((value) => {
        if (!active) return;
        setLoaded(value);
        setBaseHash(value.page.hash);
      })
      .catch((caught) => { if (active) setFailed(messageOf(caught)); });
    return () => { active = false; };
  }, [pagePath]);

  const dirty = editing && !!loaded && draft !== loaded.content;

  // Leaving with unsaved text asks first: in-app links are checked here, and reloading or closing
  // the tab is checked by the browser's own prompt.
  useEffect(() => {
    if (!dirty) return;
    const warnOnClose = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    const confirmLink = (event: MouseEvent) => {
      if (!(event.target instanceof Element)) return;
      const link = event.target.closest('a[href]');
      if (!link || link.getAttribute('href') === window.location.hash) return;
      if (!window.confirm(leaveWarning)) {
        event.preventDefault();
        event.stopPropagation();
      }
    };
    window.addEventListener('beforeunload', warnOnClose);
    document.addEventListener('click', confirmLink, true);
    return () => {
      window.removeEventListener('beforeunload', warnOnClose);
      document.removeEventListener('click', confirmLink, true);
    };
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

  function cancelEditing() {
    if (dirty && !window.confirm(discardWarning)) return;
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
      setLoaded({ page: value.page, content: draft });
      setBaseHash(value.page.hash);
      setEditing(false);
      setStale(false);
      setLatest(undefined);
      setNotice('Saved.');
    } catch (caught) {
      setStale(caught instanceof NotebookError && caught.code === 'page_changed');
      setSaveError(messageOf(caught));
    } finally {
      setSaving(false);
    }
  }

  // reload fetches the newest version and keeps the person's text in the editor for comparison.
  async function reload() {
    setSaveError('');
    try {
      const value = await notebookCall<PageRead>(pagePath);
      setLatest(value);
      setBaseHash(value.page.hash);
      setStale(false);
      setNotice('Reloaded the new version. Your text is still in the editor, so compare the two before you save.');
    } catch (caught) {
      setSaveError(messageOf(caught));
    }
  }

  return (
    <section className="notebook-page" aria-labelledby="notebook-page-title">
      <p><a className="back-link" href={notebookHref(name)}>Back to pages</a></p>
      <h1 id="notebook-page-title">{loaded.page.title || loaded.page.file}</h1>
      {notice && <p role="status" className="notebook-status">{notice}</p>}
      {!editing && (
        <>
          <div className="actions">
            <button type="button" onClick={startEditing}>Edit page</button>
          </div>
          <article className="page-body" aria-label="Page">
            <Markdown source={loaded.content} shift={1} />
          </article>
        </>
      )}
      {editing && (
        <form className="page-editor" onSubmit={save}>
          <label htmlFor="page-text">Page text</label>
          <textarea id="page-text" className="page-textarea" value={draft} rows={18} readOnly={saving} onChange={(event) => setDraft(event.target.value)} />
          {saveError && <p role="alert" className="notebook-error">{saveError}</p>}
          {stale && <button type="button" className="secondary" onClick={() => void reload()}>Reload</button>}
          <div className="actions">
            <button type="submit" disabled={saving || !dirty}>{saving ? 'Saving…' : 'Save'}</button>
            <button type="button" className="secondary" onClick={cancelEditing}>Cancel</button>
          </div>
          {latest && (
            <section className="latest-version" aria-label="Latest version">
              <h2>Latest version</h2>
              <div className="page-body">
                <Markdown source={latest.content} shift={1} />
              </div>
            </section>
          )}
        </form>
      )}
    </section>
  );
}
