import { isolateHistory } from '@codemirror/commands';
import { Facet, Prec, Transaction } from '@codemirror/state';
import { Decoration, EditorView, ViewPlugin, WidgetType, type ViewUpdate } from '@codemirror/view';
import { createRoot, type Root } from 'react-dom/client';
import { announce } from '../announcer';
import { safeHref } from '../markdown';
import { linkedPicture, pageLink } from '../page-names';
import { NotebookError, uploadFile } from '../notebook-api';
import { FailedPicture, Picture } from '../picture';
import { photo } from './photo';
import { cellAt } from './tables';

export const notebookName = Facet.define<string>();

export class PictureWidget extends WidgetType {
  private root?: Root;
  constructor(readonly notebook: string, readonly address: string, readonly alt: string) { super(); }
  eq(other: PictureWidget) {
    return this.notebook === other.notebook && this.address === other.address && this.alt === other.alt;
  }
  toDOM(view: EditorView) {
    const host = document.createElement('span');
    this.root = createRoot(host);
    const { notebook, address, alt } = this;
    this.root.render(safeHref(address) ? <a href={address} target="_blank" rel="noopener noreferrer">{alt || address}</a>
      : <Picture notebook={notebook} address={address} alt={alt} />);
    host.addEventListener('keydown', event => {
      if (event.key !== 'Delete' && event.key !== 'Backspace') return;
      if (view.state.readOnly) return;
      event.preventDefault();
      const from = view.posAtDOM(host);
      const to = view.posAtDOM(host.parentNode!, Array.from(host.parentNode!.childNodes).indexOf(host) + 1);
      view.dispatch({ changes: { from, to }, selection: { anchor: from }, userEvent: 'delete' });
      view.focus();
    });
    return host;
  }
  destroy() {
    const root = this.root;
    queueMicrotask(() => root?.unmount());
  }
}

class UploadWidget extends WidgetType {
  constructor(readonly src: string, readonly title: string, readonly percent: number) { super(); }
  toDOM() {
    const wrap = document.createElement('span');
    wrap.className = 'upload-picture';
    const image = new Image();
    image.alt = this.title;
    image.src = this.src;
    const progress = document.createElement('progress');
    progress.setAttribute('aria-label', 'Uploading ' + this.title);
    progress.max = 100;
    if (this.percent) progress.value = this.percent;
    wrap.append(image, progress);
    return wrap;
  }
  updateDOM(dom: HTMLElement) {
    if (dom.querySelector('img')?.src !== this.src) return false;
    if (this.percent) dom.querySelector('progress')!.value = this.percent;
    return true;
  }
}

// A picture that could not be added stays at its place in the page, with the reason, until it is tried again or removed.
class FailedWidget extends WidgetType {
  private root?: Root;
  constructor(readonly src: string, readonly title: string, readonly reason: string, readonly retry: (() => void) | undefined, readonly remove: () => void) { super(); }
  toDOM() {
    const host = document.createElement('span');
    this.root = createRoot(host);
    this.root.render(<FailedPicture src={this.src} title={this.title} reason={this.reason} onRetry={this.retry} onRemove={this.remove} />);
    return host;
  }
  destroy() {
    const root = this.root;
    queueMicrotask(() => root?.unmount());
  }
}

type Batch = { from: number; to: number; original: string; widget?: UploadWidget | FailedWidget };
// sending is told 1 when a picture starts to be added and -1 when that ended.
type Options = { name: string; csrf: string; error: (message: string) => void; sending: (change: number) => void };
const options = Facet.define<Options>();

// A batch has a place in the editor but no text in the document until the server returns the actual name.
class Uploads {
  private controller = new AbortController();
  private pending = new Set<Batch>();
  constructor(private view: EditorView) {
    window.addEventListener('pagehide', this.cancel);
  }
  private cancel = () => {
    this.controller.abort();
    this.pending.clear();
    this.controller = new AbortController();
  };
  destroy() {
    window.removeEventListener('pagehide', this.cancel);
    this.cancel();
  }
  update(update: ViewUpdate) {
    for (const tr of update.transactions) {
      if (!tr.docChanged) continue;
      for (const batch of this.pending) {
        const side = batch.from !== batch.to || tr.annotation(Transaction.remote) ? 1 : -1;
        batch.from = tr.changes.mapPos(batch.from, side);
        batch.to = Math.max(batch.from, tr.changes.mapPos(batch.to, -1));
      }
    }
  }
  get decorations() {
    return Decoration.set([...this.pending].flatMap(({ from, widget }) => widget ? [Decoration.widget({ widget, side: -1 }).range(from)] : []), true);
  }
  start(from: number, to = from) {
    const batch: Batch = { from, to, original: this.view.state.sliceDoc(from, to) };
    this.pending.add(batch);
    return batch;
  }
  pick(from: number, to: number) {
    const input = document.createElement('input');
    input.type = 'file';
    input.accept = 'image/png,image/jpeg,image/webp,image/gif';
    input.multiple = true;
    const batch = this.start(from, to);
    input.hidden = true;
    this.view.dom.append(input);
    input.oncancel = () => {
      input.remove();
      this.pending.delete(batch);
    };
    input.onchange = () => {
      const files = Array.from(input.files ?? []);
      input.remove();
      void this.add(batch, files, false);
    };
    input.click();
  }
  private fail(at: Batch, file: File, pasted: boolean, reason: string, src: string, title: string) {
    const { view } = this;
    const failed = this.start(at.from, at.to);
    const leave = () => {
      this.pending.delete(failed);
      view.dispatch({});
      view.focus();
    };
    // A file that is no picture fails again, so only one that was sent can be tried again.
    const retry = src ? () => {
      const { from, to, original } = failed;
      leave();
      void this.add(this.start(from, view.state.sliceDoc(from, to) === original ? to : from), [file], pasted);
    } : undefined;
    failed.widget = new FailedWidget(src, title, reason, retry, leave);
    announce(reason, 'assertive');
  }
  async add(batch: Batch, files: File[], pasted: boolean) {
    const { view } = this;
    const { name, csrf, error, sending } = view.state.facet(options)[0];
    const { signal } = this.controller;
    error('');
    for (const file of files) {
      if (signal.aborted || view.state.readOnly) break;
      if (cellAt(view.state, batch.from)) {
        error('Add pictures outside the table.');
        break;
      }
      let sent = { title: file.name, preview: '' };
      sending(1);
      try {
        const { ready, title, preview } = await photo(file, pasted);
        sent = { title, preview };
        if (signal.aborted) return;
        const progress = (percent: number) => {
          if (signal.aborted) return;
          batch.widget = new UploadWidget(preview, title, percent);
          view.dispatch({});
        };
        progress(0);
        const saved = await uploadFile(name, 'pictures', csrf, ready, progress, signal);
        if (signal.aborted) return;
        if (!saved.file || linkedPicture(encodeURIComponent(saved.file)) !== saved.file) throw new Error('Invalid picture name.');
        const { from, to, original } = batch;
        if (view.state.readOnly || view.state.sliceDoc(from, to) !== original || cellAt(view.state, from)) throw new Error('Page changed. Add the picture again.');
        const line = view.state.doc.lineAt(from);
        const insert = (from === line.from ? '' : '\n') + '!' + pageLink({ title, file: saved.file }) + '\n';
        const cursor = view.state.selection.main;
        batch.widget = undefined;
        view.dispatch({ changes: { from, to, insert }, selection: cursor.empty && cursor.head === to ? { anchor: from + insert.length } : undefined,
          userEvent: 'input.insert', annotations: isolateHistory.of('full') });
        batch.from = batch.to = from + insert.length;
        batch.original = '';
        announce('Added ' + title);
      } catch (caught) {
        if (signal.aborted) return;
        const reason = caught instanceof NotebookError && caught.code === 'worker_outdated' ? 'Pictures need a server update.'
          : caught instanceof Error && !(caught instanceof TypeError) ? caught.message : 'Upload failed.';
        batch.widget = undefined;
        this.fail(batch, file, pasted, reason, sent.preview, sent.title);
      } finally {
        sending(-1);
      }
    }
    this.pending.delete(batch);
    if (!signal.aborted) view.dispatch({});
  }
}

const uploads = ViewPlugin.fromClass(Uploads, { decorations: plugin => plugin.decorations });
export function pickPictures(view: EditorView, from: number, to: number) {
  view.plugin(uploads)?.pick(from, to);
}

export function editorPictures(config: Options) {
  return [options.of(config), notebookName.of(config.name), uploads, Prec.high(EditorView.domEventHandlers({
    paste(event, view) {
      const data = event.clipboardData;
      const files = Array.from(data?.files ?? []);
      // Word and Excel copy a picture of the text along with the text. A copied file has only its name as text.
      const words = data?.getData('text/html') && data.getData('text/plain').trim();
      if (!files.length || words) return false;
      const plugin = view.plugin(uploads)!;
      void plugin.add(plugin.start(view.state.selection.main.from), files, true);
      return true;
    },
    dragover(event) { return !!event.dataTransfer?.types.includes('Files'); },
    drop(event, view) {
      const files = Array.from(event.dataTransfer?.files ?? []);
      if (!files.length) return false;
      const at = view.posAtCoords({ x: event.clientX, y: event.clientY }, false);
      const plugin = view.plugin(uploads)!;
      void plugin.add(plugin.start(at), files, false);
      return true;
    },
  }))];
}
