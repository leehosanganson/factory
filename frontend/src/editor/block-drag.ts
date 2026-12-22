import type { Extension } from '@codemirror/state';
import { ViewPlugin, type EditorView, type ViewUpdate } from '@codemirror/view';
import { groupAt, runMove, spanOf, targets, type MoveOutcome, type Span } from './blocks';

// What a line starts with that is not its words: a list mark, a checkbox, a heading or a quote.
const marker = /^\s*(?:(?:[-*+]|\d+[.)]|#{1,6}|>)\s+)?(?:\[[ xX]\]\s+)?/;

// The grip beside the block under the pointer. Dragging it fades and outlines the block, shows a line where it will go,
// and letting go moves it as one edit. Another person's typing during the drag moves the block's place along. Keys and the Formatting
// toolbar do the same, so the grip is left out of the tab order and hidden from screen readers.

const edge = 56;

class BlockDrag {
  private readonly grip = document.createElement('div');
  private readonly line = document.createElement('div');
  private readonly veil = document.createElement('div');
  // block is the block the grip is for, and drag the pointer's height while it is dragged.
  private block: Span | null = null;
  private drag: { id: number; y: number; index: number | null } | null = null;
  private frame = 0;

  constructor(private readonly view: EditorView, private readonly done: (outcome: MoveOutcome) => void) {
    this.grip.className = 'block-grip';
    this.grip.title = 'Drag to move';
    this.grip.setAttribute('aria-hidden', 'true');
    this.grip.hidden = true;
    this.line.className = 'block-drop';
    this.line.setAttribute('aria-hidden', 'true');
    this.line.hidden = true;
    this.veil.className = 'block-veil';
    this.veil.setAttribute('aria-hidden', 'true');
    this.veil.hidden = true;
    view.dom.append(this.veil, this.grip, this.line);
    view.dom.addEventListener('pointermove', this.hover);
    view.dom.addEventListener('pointerleave', this.leave);
    this.grip.addEventListener('pointerdown', this.start);
    this.grip.addEventListener('pointermove', this.move);
    this.grip.addEventListener('pointerup', this.drop);
    this.grip.addEventListener('pointercancel', this.stop);
    window.addEventListener('keydown', this.key, true);
  }

  update(update: ViewUpdate) {
    if (!update.docChanged) return;
    if (this.block) {
      const from = update.changes.mapPos(this.block.from, 1);
      const to = update.changes.mapPos(this.block.to, -1);
      this.block = from < to ? { from, to } : null;
    }
    if (!this.block) this.stop();
    if (!this.drag) this.show(null);
    else this.view.requestMeasure({ key: this, read: () => {}, write: () => this.aim() });
  }

  destroy() {
    cancelAnimationFrame(this.frame);
    window.removeEventListener('keydown', this.key, true);
    this.view.dom.removeEventListener('pointermove', this.hover);
    this.view.dom.removeEventListener('pointerleave', this.leave);
    this.grip.remove();
    this.line.remove();
    this.veil.remove();
  }

  private readonly hover = (event: PointerEvent) => {
    if (this.drag || event.pointerType !== 'mouse' || event.buttons || event.target === this.grip) return;
    this.show(this.view.state.readOnly ? null : this.under(event.clientY));
  };

  private readonly leave = () => { if (!this.drag) this.show(null); };

  // under is the block at a height on the screen.
  private under(y: number): Span | null {
    const height = y - this.view.documentTop;
    if (height < 0 || height > this.view.contentHeight) return null;
    const line = this.view.lineBlockAtHeight(height);
    const text = this.view.state.sliceDoc(line.from, line.to);
    if (!text.trim()) return null;
    const at = line.from + text.length - text.trimStart().length;
    const group = groupAt(this.view.state, { from: at, to: at });
    return group && spanOf(group);
  }

  private show(block: Span | null) {
    this.block = block;
    this.grip.hidden = !block;
    if (block) this.grip.style.top = `${this.view.lineBlockAt(block.from).top + this.offset()}px`;
  }

  // offset is from the height of a line in the text to its place in the editor's box.
  private offset() {
    return this.view.documentTop - this.view.dom.getBoundingClientRect().top;
  }

  private readonly start = (event: PointerEvent) => {
    if (event.button !== 0 || !this.block) return;
    // The cursor and the focus stay where they are.
    event.preventDefault();
    this.grip.setPointerCapture(event.pointerId);
    this.drag = { id: event.pointerId, y: event.clientY, index: null };
    this.view.dom.classList.add('is-moving-block');
    this.aim();
    this.frame = requestAnimationFrame(this.scroll);
  };

  private readonly move = (event: PointerEvent) => {
    if (!this.drag) return;
    this.drag.y = event.clientY;
    this.aim();
  };

  // scroll moves the page while the pointer is held near its top or bottom.
  private readonly scroll = () => {
    if (!this.drag) return;
    const { y } = this.drag;
    const by = y < edge ? y - edge : y > window.innerHeight - edge ? y - window.innerHeight + edge : 0;
    if (by) {
      window.scrollBy(0, Math.max(-16, Math.min(16, by / 3)));
      this.aim();
    }
    this.frame = requestAnimationFrame(this.scroll);
  };

  // group is the dragged block among its neighbours, as the text is now.
  private group() {
    if (!this.block) return null;
    const { state } = this.view;
    const at = this.block.from + /^\s*/.exec(state.sliceDoc(this.block.from, this.block.to))![0].length;
    return groupAt(state, { from: at, to: at });
  }

  // aim marks the dragged block and draws the line at the nearest place it can go.
  private aim() {
    const group = this.group();
    if (!this.drag || !this.block || !group) return;
    const { view } = this;
    const top = view.lineBlockAt(this.block.from).top;
    this.veil.hidden = false;
    this.veil.style.top = `${top + this.offset()}px`;
    this.veil.style.height = `${view.lineBlockAt(this.block.to).bottom - top}px`;
    const { siblings } = group;
    const height = (index: number) => {
      const above = siblings[index - 1] && view.lineBlockAt(siblings[index - 1].to).bottom;
      const below = siblings[index] && view.lineBlockAt(siblings[index].from).top;
      return above === undefined ? below! : below === undefined ? above : (above + below) / 2;
    };
    const wanted = this.drag.y - view.documentTop;
    let best: { index: number; at: number } | null = null;
    for (const { index } of targets(group)) {
      const at = height(index);
      if (!best || Math.abs(at - wanted) < Math.abs(best.at - wanted)) best = { index, at };
    }
    const still = !best || (best.index >= group.first && best.index <= group.last + 1);
    this.drag.index = still ? null : best!.index;
    this.line.hidden = still;
    if (still) return;
    this.line.style.top = `${best!.at + this.offset()}px`;
    const { from, text } = view.state.doc.lineAt(this.block.from);
    this.line.dataset.words = (text.replace(marker, '') || view.state.sliceDoc(from, this.block.to)).trim();
  }

  private readonly drop = (event: PointerEvent) => {
    if (!this.drag) return;
    this.drag.y = event.clientY;
    this.aim();
    const { index } = this.drag;
    const group = this.group();
    this.stop();
    if (group && index !== null) this.done(runMove(this.view, group, index));
  };

  private readonly stop = () => {
    if (!this.drag) return;
    cancelAnimationFrame(this.frame);
    if (this.grip.hasPointerCapture(this.drag.id)) this.grip.releasePointerCapture(this.drag.id);
    this.drag = null;
    this.line.hidden = true;
    this.veil.hidden = true;
    this.view.dom.classList.remove('is-moving-block');
    this.show(null);
  };

  private readonly key = (event: KeyboardEvent) => {
    if (!this.drag || event.key !== 'Escape') return;
    event.preventDefault();
    event.stopPropagation();
    this.stop();
  };
}

// blockDrag adds the grip to an editor. done hears what each drop did.
export function blockDrag(done: (outcome: MoveOutcome) => void): Extension {
  return ViewPlugin.define((view) => new BlockDrag(view, done));
}
