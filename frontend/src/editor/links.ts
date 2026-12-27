import { StateEffect, type EditorState, type Extension, type Range } from '@codemirror/state';
import { createElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { assetAddress, assetHref, AssetChip, type AssetMap, type LinkedAsset } from '../asset-links';
import { Decoration, EditorView, ViewPlugin, WidgetType, type DecorationSet, type ViewUpdate } from '@codemirror/view';
import { syntaxTree } from '@codemirror/language';
import { safeHref } from '../markdown';
import { isMissing, type PageTitles } from '../page-links';
import { linkedPage } from '../page-names';
import { notebookPageHref } from '../notebook-links';
import { userHref } from '../route';
import { mentionMatcher, type Mention } from '../user-mentions';
import { activeLines, isVerbatim } from './syntax';

// Links in the page editor. Off the cursor line a link shows as its words and a click opens it; on the cursor line a
// click places the cursor, and Ctrl or Cmd with a click or Enter opens it. A link to a page that is not in the
// notebook looks different.

const refreshLinks = StateEffect.define<null>();

class UserLink extends WidgetType {
  constructor(readonly href: string, readonly text: string) { super(); }
  eq(other: UserLink) { return this.href === other.href && this.text === other.text; }
  toDOM() {
    const anchor = document.createElement('a');
    anchor.className = 'mention';
    anchor.href = this.href;
    anchor.textContent = this.text;
    anchor.onmousedown = event => event.preventDefault();
    return anchor;
  }
}

class Chip extends WidgetType {
  private root?: Root;
  constructor(readonly asset: LinkedAsset | undefined, readonly label: string) { super(); }
  eq(other: Chip) { return this.asset === other.asset && this.label === other.label; }
  toDOM() {
    const host = document.createElement('span');
    this.root = createRoot(host);
    this.root.render(createElement(AssetChip, { asset: this.asset, label: this.label }));
    return host;
  }
  destroy() {
    const root = this.root;
    queueMicrotask(() => root?.unmount());
  }
}

type Link = { from: number; to: number; address: string };

// linksIn are the links between from and to that have an address Factory can open.
function linksIn(state: EditorState, from: number, to: number): Link[] {
  const links: Link[] = [];
  syntaxTree(state).iterate({
    from, to,
    enter(node) {
      if (node.name !== 'Link' && node.name !== 'Autolink') return;
      const url = node.node.getChild('URL');
      const address = url ? state.sliceDoc(url.from, url.to).replace(/^<(.*)>$/, '$1') : '';
      if (assetAddress.test(address) || linkedPage(address) || safeHref(address)) links.push({ from: node.from, to: node.to, address });
    },
  });
  return links;
}

// EditorLinks draws and opens the links of one notebook page's editor.
export class EditorLinks {
  private mentions = mentionMatcher([]);
  private assets: AssetMap = new Map();
  private pages: PageTitles | null = null;
  private view: EditorView | null = null;
  readonly extension: Extension;

  constructor(private readonly name: string) {
    const draw = (view: EditorView) => this.draw(view);
    this.extension = [
      ViewPlugin.define((view) => {
        this.view = view;
        const plugin = {
          decorations: draw(view),
          update(update: ViewUpdate) {
            if (update.docChanged || update.selectionSet || update.focusChanged || update.viewportChanged || syntaxTree(update.startState) !== syntaxTree(update.state)
              || update.transactions.some((transaction) => transaction.effects.some((effect) => effect.is(refreshLinks)))) plugin.decorations = draw(update.view);
          },
          destroy: () => { if (this.view === view) this.view = null; },
        };
        return plugin;
      }, { decorations: (plugin) => plugin.decorations }),
      EditorView.domEventHandlers({
        mousedown: (event, view) => {
          const link = event.button === 0 ? this.pressed(event, view) : null;
          if (!link) return false;
          // The cursor stays where it was, so the link's marks do not appear under the pointer.
          event.preventDefault();
          return true;
        },
        click: (event, view) => {
          const link = event.button === 0 ? this.pressed(event, view) : null;
          if (!link) return false;
          event.preventDefault();
          this.open(link);
          return true;
        },
      }),
    ];
  }

  // setPages marks links to pages that are not in the list.
  setPages(pages: PageTitles | null, assets: AssetMap, users: Mention[]) {
    this.mentions = mentionMatcher(users);
    this.assets = assets;
    this.pages = pages;
    this.view?.dispatch({ effects: refreshLinks.of(null) });
  }

  // openAtCursor opens the link or the mentioned user the cursor is in, and is false when there is none.
  openAtCursor(view: EditorView): boolean {
    const { head } = view.state.selection.main;
    const link = linksIn(view.state, head, head).find((found) => found.from <= head && head <= found.to);
    if (link) {
      this.open(link);
      return true;
    }
    const line = view.state.doc.lineAt(head);
    for (const { start, end, item } of this.mentions(line.text)) {
      if (head < line.from + start || head > line.from + end || isVerbatim(view.state, line.from + start)) continue;
      window.location.hash = userHref(item.kind, item.id);
      return true;
    }
    return false;
  }

  // pressed is the link a click opens: one off the cursor line, or any with Ctrl or Cmd held.
  private pressed(event: MouseEvent, view: EditorView): Link | null {
    const target = event.target instanceof Element ? event.target.closest('.cm-md-open-link') : null;
    if (!target || (!target.classList.contains('is-idle') && !event.ctrlKey && !event.metaKey)) return null;
    const from = view.posAtDOM(target);
    return linksIn(view.state, from, from + 1).find((link) => link.from <= from && from < link.to) ?? null;
  }

  private open({ address }: Link) {
    const id = assetAddress.exec(address)?.[1];
    if (id) {
      const asset = this.assets.get(id);
      if (asset) window.location.assign(assetHref(asset));
      return;
    }
    const file = linkedPage(address);
    if (file) window.location.hash = notebookPageHref(this.name, file);
    else window.open(address, '_blank', 'noopener,noreferrer');
  }

  private draw(view: EditorView): DecorationSet {
    const active = activeLines(view);
    const ranges: Range<Decoration>[] = [];
    for (const { from, to } of view.visibleRanges) {
      const { state } = view;
      for (const { start, end, item } of this.mentions(state.sliceDoc(from, to))) {
        const a = from + start, b = from + end;
        if (active.has(state.doc.lineAt(a).number)) continue;
        const tree = syntaxTree(state);
        let node: ReturnType<typeof tree.resolveInner> | null = tree.resolveInner(a, 1);
        while (node && node.name !== 'Link' && node.name !== 'Image') node = node.parent;
        if (node || isVerbatim(state, a)) continue;
        const widget = new UserLink(userHref(item.kind, item.id), state.sliceDoc(a, b));
        ranges.push(Decoration.replace({ widget }).range(a, b));
      }
      for (const link of linksIn(view.state, from, to)) {
        const idle = !active.has(view.state.doc.lineAt(link.from).number);
        const id = assetAddress.exec(link.address)?.[1];
        if (id) {
          const asset = this.assets.get(id);
          const { main } = view.state.selection;
          if (idle || main.to < link.from || main.from > link.to) {
            const label = view.state.sliceDoc(link.from + 1, link.to - link.address.length - 3);
            ranges.push(Decoration.replace({ widget: new Chip(asset, label) }).range(link.from, link.to));
            continue;
          }
          if (!asset) continue;
        }
        const file = linkedPage(link.address);
        const missing = !!file && isMissing(this.pages, file);
        ranges.push(Decoration.mark({
          class: `cm-md-open-link${file ? ' is-page' : ''}${idle ? ' is-idle' : ''}${missing ? ' is-missing-page' : ''}`,
          ...(missing ? { attributes: { title: 'Missing page' } } : {}),
        }).range(link.from, link.to));
      }
    }
    return Decoration.set(ranges, true);
  }
}
