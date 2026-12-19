import { Icon, IconButton } from './icons';
import { useLayer } from './layer';
import { useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { jobStatus, statusEntry, StatusChip } from './status';
import { AgentField, type AgentChoice } from './agent-field';
import { DraftSetup, setupBlockedReason } from './draft-setup';
import { announce, useAnnounce, useAnnounceChange } from './announcer';
import { jobCall, messageOf, notebookCall, NotebookError, type JobStatus } from './notebook-api';

// Handing notebook work to an agent: the highlight a person selects on a page, the hand-off form with its sources and
// questions, and the status of a sent hand-off.

function handHelp(highlight: boolean, files: boolean, service = 'the AI service') {
  const request = highlight ? 'The highlighted words, your request' : 'Your request';
  return `${request}${files ? ', the notebook text and the chosen files' : ' and the notebook text'} are sent to ${service}.`;
}
// notebookJobStatus names a notebook hand-off's state: its finished changes always wait for the person to review them.
export const notebookJobStatus = (job: { status: string }) => (job.status === 'succeeded' ? statusEntry('review') : jobStatus(job));

// A highlight is the text a person selected inside a rendered page, with the source lines of the blocks it
// touches. Its text is plain text from the DOM and is only ever shown or sent as text.
// The page facts travel with the highlight, so a request never pairs words from one version with another hash.
export type Highlight = { text: string; start: number; end: number; file: string; title: string; hash: string };
export type PageFacts = { file: string; title: string; hash: string };

const highlightLimit = 4000;
const highlightBytes = 12 << 10;
const excerptLimit = 240;
const quoteLimit = 120;
export const selectionAnnounced = 'Hand this to an agent is available below.';
// compareInstruction fills an empty hand-off box for a comparison table. The person still sends it themselves.
const compareInstruction = 'Compare the options in this notebook against what matters in the question. Put the result in a Markdown table with one row per option and a Source column that links where each fact came from. Then add a short recommendation under the table, and say what you could not check.';
// Several questions in one hand-off: at least 2 filled-in questions, and at most 8 question fields.
const severalMinimum = 2;
const severalLimit = 8;
const severalIntro = 'Answer each of these questions about this notebook. Add one section to the notebook for each question, in the same order. Each section has a heading that repeats the question, a Markdown table with one row per fact and a source link for each fact, a one-line answer, and a line saying what you could not check.';
// composeSeveralQuestions numbers the filled-in questions under the instruction. It is empty when fewer than two are filled in.
export function composeSeveralQuestions(questions: string[]): string {
  const filled = questions.map((question) => question.trim()).filter((question) => question !== '');
  if (filled.length < severalMinimum) return '';
  return `${severalIntro}\n\nQuestions:\n${filled.map((question, index) => `${index + 1}. ${question}`).join('\n')}`;
}
const tooLongMessage = 'This request is too long for Factory to send. Shorten what you wrote, then send it again.';
// A refusal for an invalid request is read as too long only when the request is this large, so the plain message is not shown for other refusals.
const tooLongBytes = 200_000;

// shortened returns the first limit characters of text, with an ellipsis when anything was left out.
export function shortened(text: string, limit: number): string {
  const characters = Array.from(text);
  return characters.length > limit ? `${characters.slice(0, limit).join('')}…` : text;
}

// capHighlight returns the start of text that fits both limits: highlightLimit characters and highlightBytes of
// UTF-8. It stops between characters, so a surrogate pair is never split.
export function capHighlight(text: string): { quote: string; cut: boolean } {
  const encoder = new TextEncoder();
  let quote = '';
  let characters = 0;
  let bytes = 0;
  for (const character of text) {
    const size = encoder.encode(character).length;
    if (characters === highlightLimit || bytes + size > highlightBytes) return { quote, cut: true };
    quote += character;
    characters++;
    bytes += size;
  }
  return { quote, cut: false };
}

// edgePoint returns the first or last text position inside element, or its own edge when it holds no text.
function edgePoint(element: HTMLElement, atEnd: boolean): Range {
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  let first: Text | null = null;
  let last: Text | null = null;
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    first ??= node as Text;
    last = node as Text;
  }
  const point = document.createRange();
  if (atEnd && last) point.setStart(last, last.length);
  else if (!atEnd && first) point.setStart(first, 0);
  else point.setStart(element, atEnd ? element.childNodes.length : 0);
  point.collapse(true);
  return point;
}

// touchesBlock reports whether the range has text inside the block. A range that only ends at the block's
// first position, or only starts at its last, does not count, so a boundary offset 0 never adds a block.
function touchesBlock(range: Range, element: HTMLElement): boolean {
  if (!range.intersectsNode(element)) return false;
  const start = document.createRange();
  start.setStart(range.startContainer, range.startOffset);
  start.collapse(true);
  const end = document.createRange();
  end.setStart(range.endContainer, range.endOffset);
  end.collapse(true);
  if (end.compareBoundaryPoints(Range.START_TO_START, edgePoint(element, false)) <= 0) return false;
  return start.compareBoundaryPoints(Range.START_TO_START, edgePoint(element, true)) < 0;
}

// readHighlight returns the selection inside the page body as a highlight, or null when there is no usable
// selection. A selection whose ends sit just outside the body, such as after a triple-click on the last
// paragraph, is clamped to the body. It counts only when all of its text is inside the body.
export function readHighlight(body: HTMLElement | null, page: PageFacts): Highlight | null {
  const selection = window.getSelection();
  if (!body || !selection || selection.rangeCount === 0 || selection.isCollapsed) return null;
  const whole = selection.toString().trim();
  const range = selection.getRangeAt(0).cloneRange();
  const inside = document.createRange();
  inside.selectNodeContents(body);
  if (range.compareBoundaryPoints(Range.START_TO_START, inside) < 0) range.setStart(inside.startContainer, inside.startOffset);
  if (range.compareBoundaryPoints(Range.END_TO_END, inside) > 0) range.setEnd(inside.endContainer, inside.endOffset);
  const text = range.toString().trim();
  if (text === '' || text !== whole) return null;
  // The blocks the selection touches, keeping only the innermost ones so a list reports its items, not the whole list.
  const touched = Array.from(body.querySelectorAll<HTMLElement>('[data-line-start]')).filter((element) => touchesBlock(range, element));
  const innermost = touched.filter((element) => !touched.some((other) => other !== element && element.contains(other)));
  const starts = innermost.map((element) => Number(element.dataset.lineStart));
  const ends = innermost.map((element) => Number(element.dataset.lineEnd));
  if (starts.length === 0 || !starts.every(Number.isInteger) || !ends.every(Number.isInteger)) return null;
  return { text, start: Math.min(...starts), end: Math.max(...ends), file: page.file, title: page.title, hash: page.hash };
}

export function sameHighlight(left: Highlight | null, right: Highlight | null): boolean {
  if (left === null || right === null) return left === right;
  return left.text === right.text && left.start === right.start && left.end === right.end && left.hash === right.hash && left.file === right.file;
}

// selectionTask builds the request text for a highlight: the person's instruction, where the highlight is, the
// exact words, and what the agent should start with. The page version lets a reader see which text was meant.
export function selectionTask(input: { instruction: string; highlight: Highlight }): string {
  const { highlight } = input;
  const { quote, cut } = capHighlight(highlight.text);
  const lines = [
    input.instruction,
    '',
    `Page: ${highlight.title.trim()}`,
    `Path: pages/${highlight.file}`,
    `Page version: ${highlight.hash}`,
    `Source lines: ${highlight.start}-${highlight.end}`,
    '',
    'Highlighted words, as shown on the page and quoted exactly:',
    ...quote.split('\n').map((line) => `> ${line}`),
  ];
  if (cut) lines.push('', `(The highlight was too long, so only the first ${Array.from(quote).length.toLocaleString('en-US')} characters are quoted here.)`);
  lines.push('', 'Start with the highlighted part. You may read any page in this notebook. Edit other pages only if the work needs it.');
  return lines.join('\n');
}

// HandSetup says whether a hand-off can be sent now. blocked is true while AI model setup is not finished; refresh re-reads it.
export type HandSetup = { agents?: AgentChoice[]; role?: 'operator' | 'submitter'; blocked: boolean; refresh: () => void };

export function handService(agents?: AgentChoice[], selected?: string) {
  if (selected && agents && agents.length > 1) return agents.find(agent => agent.name === selected)?.service_label || undefined;
  const service = agents?.[0]?.service_label;
  return service && agents?.every(agent => agent.service_label === service) ? service : undefined;
}

// SeveralQuestions lists the questions for one hand-off. Use these questions writes them into the instruction box,
// where the person can still edit them before sending; Stop asking several questions drops the list.
function SeveralQuestions({ boxText, onUse, onStop }: { boxText: string; onUse: (instruction: string) => void; onStop: () => void }) {
  const [fields, setFields] = useState([{ id: 0, text: '' }, { id: 1, text: '' }]);
  const [error, setError] = useState('');
  const boxHasText = boxText.trim() !== '';
  // An edit to the box or a question clears the alert, so a message does not outlive the text it was about.
  useEffect(() => {
    setError('');
  }, [boxText]);
  const nextID = useRef(2);
  const inputs = useRef(new Map<number, HTMLInputElement>());
  // focusID is the question field to focus after the list changes: the first one when it opens.
  const focusID = useRef<number | null>(0);
  useEffect(() => {
    if (focusID.current !== null) inputs.current.get(focusID.current)?.focus();
    focusID.current = null;
  });
  function add() {
    const id = nextID.current++;
    focusID.current = id;
    setError('');
    setFields([...fields, { id, text: '' }]);
  }
  function remove(index: number) {
    const remaining = fields.filter((_, position) => position !== index);
    // Focus moves to the question that took the removed one's place, or to the last one.
    focusID.current = remaining[Math.min(index, remaining.length - 1)].id;
    setError('');
    setFields(remaining);
  }
  function type(id: number, text: string) {
    setError('');
    setFields(fields.map((field) => (field.id === id ? { ...field, text } : field)));
  }
  function use() {
    const instruction = composeSeveralQuestions(fields.map((field) => field.text));
    if (instruction === '') {
      setError(`Fill in at least ${severalMinimum} questions to ask several at once.`);
      announce(`Fill in at least ${severalMinimum} questions to ask several at once.`, 'assertive');
      return;
    }
    // The box is replaced, so text typed into it since the list opened is not overwritten silently.
    if (boxHasText) {
      setError('Clear the box first to use these questions.');
      announce('Clear the box first to use these questions.', 'assertive');
      return;
    }
    onUse(instruction);
  }
  return (
    <section className="several-questions" aria-labelledby="several-title">
      <h3 id="several-title">Several questions</h3>
      <p className="muted">The agent adds one section and table for each question. Empty questions are ignored.</p>
      {fields.map((field, index) => (
        <div className="several-row" key={field.id}>
          <label htmlFor={`several-question-${field.id}`}>{`Question ${index + 1}`}</label>
          <input id={`several-question-${field.id}`} type="text" ref={(element) => { if (element) inputs.current.set(field.id, element); else inputs.current.delete(field.id); }} value={field.text} onChange={(event) => type(field.id, event.target.value)} />
          <IconButton icon="trash" label={`Remove question ${index + 1}`} onClick={() => remove(index)} disabled={fields.length === 1} />
        </div>
      ))}
      <div className="several-actions">
        <button type="button" className="secondary" onClick={add} disabled={fields.length >= severalLimit} aria-describedby={fields.length >= severalLimit ? 'several-limit' : undefined}>Add a question</button>
        {fields.length >= severalLimit && <p id="several-limit" className="muted">Up to {severalLimit} questions.</p>}
        <button type="button" onClick={use}>Use these questions</button>
        <button type="button" className="quiet" onClick={onStop}>Stop asking several questions</button>
      </div>
      {error && <p data-message="error" className="notebook-error">{error}</p>}
    </section>
  );
}

// NotebookSource is one file in the notebook's sources folder that an agent can be given; a skipped one has a reason instead.
type NotebookSource = { file: string; size: number };
type SkippedSource = { file: string; problem: string };
// uploads is set when the Worker that holds the notebook takes files added here.
type SourceListing = { sources: NotebookSource[]; skipped: SkippedSource[]; truncated: boolean; folder: string; uploads: boolean; web_research: boolean };
// maxSources matches the most sources one hand-off may name, and maxListedSources the most entries a list looks at.
const maxSources = 10;
const maxListedSources = 200;
const sourcesHelp = 'The agent reads the files you choose and names the file and the page or section for each fact it takes from them.';
const searchPrivacy = 'Your request text is sent to the search service.';
const sourcesKinds = `PDF, Word (.docx), text, Markdown or CSV, up to 20 MB each, ${maxSources} per hand-off.`;
const sourcesFailure = "Factory couldn't list this notebook's source files. You can still send the request without them.";

// A file is added in pieces that fit Factory's notebook channel; the Worker checks each piece again.
const sourcePieceBytes = 256 * 1024;
const maxSourceBytes = 20 * 1024 * 1024;
const sourceKinds = /\.(pdf|docx|txt|md|csv)$/i;
const sourceKindProblem = "This kind of file can't be added. Use PDF, Word (.docx), text, Markdown or CSV.";
const sourceSizeProblem = 'This file is larger than 20 MB. Choose a smaller file, or split it into parts.';
const sourceUnreachable = "Factory couldn't reach this notebook, so the file wasn't added. Try again in a moment.";
// AddedSource is one file the person chose to add, with how far it got or why it was not added.
type AddedSource = { file: string; state: 'adding' | 'added' | 'failed'; percent: number; message: string };

// readBase64 reads part of a file as base64, the form a piece of a file is sent in.
function readBase64(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => { const url = String(reader.result); resolve(url.slice(url.indexOf(',') + 1)); };
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}

// addSourceFile sends one file to the notebook's sources folder in pieces. When a piece is refused, the
// Worker is asked to drop the part already written, and the refusal is passed on.
async function addSourceFile(name: string, csrf: string, file: File, onProgress: (percent: number) => void) {
  const upload = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('');
  const path = `/${encodeURIComponent(name)}/sources`;
  let offset = 0;
  try {
    do {
      const end = Math.min(offset + sourcePieceBytes, file.size);
      const data = await readBase64(file.slice(offset, end));
      await notebookCall(path, 'POST', csrf, { upload, file: file.name, offset, data, done: end === file.size });
      offset = end;
      onProgress(file.size ? Math.round((offset * 100) / file.size) : 100);
    } while (offset < file.size);
  } catch (caught) {
    void notebookCall(path, 'POST', csrf, { upload, abort: true }).catch(() => undefined);
    throw caught;
  }
}

function sizeWords(bytes: number): string {
  if (bytes < 1024) return `${bytes} bytes`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

// SourcePicker lists the files in the notebook's sources folder, so the person can choose which ones the agent uses and cites.
// It says where the folder is, which files work, and why each file that can't be used is left out.
// When the Worker takes added files, Add files sends chosen files to the folder one at a time and says how each one went.
function SourcePicker({ csrf, name, picked, onPick, disabled, web, onWeb }: { web: boolean; onWeb: (checked: boolean) => void; csrf: string; name: string; picked: string[]; onPick: (files: string[]) => void; disabled: boolean }) {
  const [listing, setListing] = useState<SourceListing>();
  const [failed, setFailed] = useState(false);
  const [reload, setReload] = useState(0);
  const [added, setAdded] = useState<AddedSource[]>([]);
  const adding = added.some((item) => item.state === 'adding');
  useEffect(() => {
    let active = true;
    notebookCall<Partial<SourceListing>>(`/${encodeURIComponent(name)}/sources`)
      .then((value) => { if (active) { setListing({ sources: value.sources ?? [], skipped: value.skipped ?? [], truncated: value.truncated === true, folder: value.folder ?? '', uploads: value.uploads === true, web_research: value.web_research === true }); setFailed(false); } })
      .catch(() => { if (active) setFailed(true); });
    return () => { active = false; };
  }, [name, reload]);
  async function addFiles(files: File[]) {
    setAdded(files.map((file) => ({ file: file.name, state: 'adding', percent: 0, message: '' })));
    const update = (index: number, change: Partial<AddedSource>) => setAdded((items) => items.map((item, at) => (at === index ? { ...item, ...change } : item)));
    // Each file's outcome is read once; the upload percentage is not.
    const refuse = (index: number, file: File, message: string) => { update(index, { state: 'failed', message }); announce(`${file.name}: ${message}`, 'assertive'); };
    for (const [index, file] of files.entries()) {
      if (!sourceKinds.test(file.name)) { refuse(index, file, sourceKindProblem); continue; }
      if (file.size > maxSourceBytes) { refuse(index, file, sourceSizeProblem); continue; }
      try {
        await addSourceFile(name, csrf, file, (percent) => update(index, { percent }));
        update(index, { state: 'added', percent: 100 });
        announce(`${file.name} added`);
        setReload((count) => count + 1);
      } catch (caught) {
        refuse(index, file, caught instanceof NotebookError && caught.code !== 'notebook_unavailable' && caught.code !== 'notebook_timeout' ? caught.message : sourceUnreachable);
      }
    }
  }
  const full = picked.length >= maxSources;
  useAnnounce(!failed && !listing && 'Loading the source files', 'polite', 1000);
  useAnnounce(failed && sourcesFailure, 'assertive');
  function toggle(file: string, checked: boolean) {
    onPick(checked ? [...picked, file] : picked.filter((item) => item !== file));
  }
  const folder = listing?.folder ? <> (<code>{listing.folder.split('/').map((part, index) => <span key={index}>{index > 0 && <>/<wbr /></>}{part}</span>)}</code>)</> : null;
  const where = listing?.uploads
    ? <>You can also put files in the sources folder inside this notebook's folder{folder}. Reopen this panel to see files put there.</>
    : <>To add files, put them in the sources folder inside this notebook's folder{folder}. Reopen this panel to see new files.</>;
  return (
    <fieldset className="hand-sources" aria-describedby="hand-sources-help">
      <legend>Sources (optional)</legend>
      <p id="hand-sources-help" className="muted">{sourcesHelp}</p>
      {failed && <p className="muted">{sourcesFailure}</p>}
      {listing && !listing.uploads && <p className="muted">{where}</p>}
      {listing && <p className="muted">{sourcesKinds}</p>}
      {!failed && !listing && <p className="muted" data-message="note">Loading the source files…</p>}
      {listing && listing.sources.length === 0 && <p>No files to choose yet.</p>}
      {listing && listing.sources.length > 0 && (
        <ul className="hand-source-list">
          {listing.sources.map((source) => {
            const checked = picked.includes(source.file);
            return (
              <li key={source.file}>
                <label className="hand-source">
                  <input type="checkbox" checked={checked} disabled={disabled || (full && !checked)} onChange={(event) => toggle(source.file, event.target.checked)} />
                  <span className="hand-source-name">{source.file}</span>
                  <span className="muted">{sizeWords(source.size)}</span>
                </label>
              </li>
            );
          })}
        </ul>
      )}
      {listing?.uploads && (
        <label className="secondary hand-source-add" data-disabled={disabled || adding ? 'true' : undefined}>
          Add files
          <input type="file" multiple accept=".pdf,.docx,.txt,.md,.csv" disabled={disabled || adding} onChange={(event) => { const files = Array.from(event.target.files ?? []); event.target.value = ''; if (files.length) void addFiles(files); }} />
        </label>
      )}
      {added.length > 0 && (
        <ul className="hand-source-adding" aria-label="Files you added">
          {added.map((item, index) => (
            <li key={index} className={item.state === 'failed' ? 'notebook-error' : item.state === 'adding' ? 'hand-source-progress' : 'muted'}>
              <span className="hand-source-name">{item.file}</span>
              {' — '}
              {item.state === 'adding' ? `Adding… ${item.percent}%` : item.state === 'added' ? 'Added. You can choose it above.' : item.message}
              {item.state === 'adding' && <progress max={100} value={item.percent} aria-label={item.file} />}
            </li>
          ))}
        </ul>
      )}
      {listing?.uploads && (
        <details className="hand-source-where">
          <summary>Where are these files kept?</summary>
          <p className="muted">{where}</p>
        </details>
      )}
      {listing?.web_research && (
        <>
          <label className="hand-source">
            <input type="checkbox" name="web_research" checked={web} onChange={(event) => onWeb(event.target.checked)} disabled={disabled} aria-describedby={web ? 'web-research-help search-privacy' : 'web-research-help'} />
            <span className="hand-source-name">Also search the web</span>
          </label>
          <p id="web-research-help" className="muted">Factory searches the web for your request and adds the pages it finds as sources.{!web && ' ' + searchPrivacy}</p>
        </>
      )}
      {full && <p className="muted">You can choose up to {maxSources} sources.</p>}
      {listing && listing.skipped.length > 0 && (
        <div className="hand-sources-skipped">
          <p className="muted">{listing.skipped.length === 1 ? "This file can't be used:" : "These files can't be used:"}</p>
          <ul aria-label="Files that can't be used">
            {listing.skipped.map((item) => <li key={item.file} className="muted"><span className="hand-source-name">{item.file}</span> — {item.problem}</li>)}
          </ul>
        </div>
      )}
      {listing?.truncated && <p className="muted">Only {maxListedSources} files in the sources folder are shown.</p>}
    </fieldset>
  );
}

// HandToAgent asks for one job on this notebook. Its text stays in the page until it is sent or the person cancels.
// With a highlight, the form is in selection mode: the highlighted words are shown read-only and the request
// names them. Without one, the form asks for work on the whole page.
export function HandToAgent({ csrf, name, text, onText, onCancel, onClear, onSent, highlight, setup, initialAgent, unsaved }: {
  initialAgent: string;
  unsaved: boolean;
  csrf: string;
  setup: HandSetup;
  name: string;
  text: string;
  onText: (value: string) => void;
  onCancel: () => void;
  onClear: () => void;
  onSent: (threadID: string, job: JobStatus, agent: string, quote: string | null) => void;
  highlight: Highlight | null;
}) {
  const [busy, setBusy] = useState(false);
  const handOff = useRef<HTMLElement>(null);
  // The form is a non-modal layer: Escape inside it cancels, unless a send is in progress.
  useLayer(handOff, true, { close: () => { if (!busy) onCancel(); }, initialFocus: 'none' });
  const [error, setError] = useState('');
  const [sources, setSources] = useState<string[]>([]);
  const [web, setWeb] = useState(false);
  const [selectedAgent, setSelectedAgent] = useState(initialAgent);
  const [options, setOptions] = useState(false);
  const agentLabel = setup.agents?.find(agent => agent.name === selectedAgent)?.label || (setup.agents?.length === 1 ? setup.agents[0].label : 'the agent');
  const serviceLabel = handService(setup.agents, selectedAgent);
  // The key stays the same while the same request is retried, so a send whose reply was lost does not
  // queue a second job. A changed request gets a new key.
  const attempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const area = useRef<HTMLTextAreaElement>(null);
  const [several, setSeveral] = useState(false);
  const askButton = useRef<HTMLButtonElement>(null);
  // Stop returns focus to the button that opened the list, once the button is shown again.
  const returnFocus = useRef(false);
  useEffect(() => {
    if (!several && returnFocus.current) askButton.current?.focus();
    returnFocus.current = false;
  }, [several]);
  const hadHighlight = useRef(highlight !== null);
  const sourceSummary = [sources.length || '', web ? 'web' : ''].filter(Boolean).join(' + ');
  const hint = text.trim() === '' ? 'hand-off-hint' : undefined;
  const described = [hint && 'hand-off-hint', setup.blocked && 'hand-off-setup-reason'].filter(Boolean).join(' ') || undefined;
  const instruction = text.trim();
  // Clearing the selection moves focus to the instruction, so the person can keep writing it.
  useEffect(() => {
    if (hadHighlight.current && highlight === null) area.current?.focus();
    hadHighlight.current = highlight !== null;
  }, [highlight]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !instruction || setup.blocked) return;
    const task = highlight ? selectionTask({ instruction, highlight }) : instruction;
    const form = new FormData(event.currentTarget);
    const agent = form.get('agent');
    const body = {
      repository: name, task,
      ...(agent ? { agent } : {}),
      ...(sources.length ? { sources } : {}),
      ...(form.has('web_research') ? { web_research: true } : {}),
    };
    const fingerprint = JSON.stringify(body);
    if (!attempt.current || attempt.current.fingerprint !== fingerprint) attempt.current = { fingerprint, key: crypto.randomUUID() };
    const key = attempt.current.key;
    setBusy(true);
    setError('');
    try {
      // The hand-off starts a Thread, so the person can send more instructions on it later.
      const created = await jobCall<{ thread: { id: string }; job: JobStatus }>('/v1/threads', 'POST', csrf, body, key);
      attempt.current = null;
      onSent(created.thread.id, created.job, agentLabel, highlight ? shortened(highlight.text, quoteLimit) : null);
    } catch (caught) {
      // A not_ready answer may also mean AI model setup is not finished after all, so readiness is re-read and the reason shows if so.
      if (caught instanceof NotebookError && caught.code === 'not_ready') setup.refresh();
      setError(refusalMessage(caught, task));
    } finally {
      setBusy(false);
    }
  }
  const cap = highlight ? capHighlight(highlight.text) : null;
  const shownText = highlight ? shortened(highlight.text, excerptLimit) : '';
  // One note says what was shortened: the sent words when the cap cut them, otherwise the on-screen excerpt.
  let note = '';
  if (highlight && cap) {
    if (cap.cut) note = `Shortened here. Only the first ${Array.from(cap.quote).length.toLocaleString('en-US')} characters of your highlight are sent.`;
    else if (shownText !== highlight.text) note = 'Shortened here. The full highlight is sent.';
  }
  useAnnounce(error, 'assertive');
  return (
    <section className="hand-off" aria-labelledby="hand-off-title" ref={handOff}>
      <form className="notebook-form" onSubmit={submit} aria-labelledby="hand-off-title">
        <h2 id="hand-off-title" className="sr-only">{highlight ? 'Hand this to an agent' : 'Assign to an agent'}</h2>
        {highlight && (
          <div className="hand-excerpt">
            <p id="hand-excerpt-label" className="muted">Highlighted words</p>
            <blockquote aria-labelledby="hand-excerpt-label" className="hand-excerpt-text">{shownText}</blockquote>
            {note && <p className="muted">{note}</p>}
          </div>
        )}
        <AgentField id="hand-off-agent" agents={setup.agents} value={selectedAgent} onChange={setSelectedAgent} disabled={busy}/>
        <label className="sr-only" htmlFor="hand-off-task">{highlight ? 'What should the agent do with this part?' : 'What should the agent do?'}</label>
        <textarea id="hand-off-task" ref={area} className="page-textarea" rows={3} value={text} disabled={busy} autoFocus placeholder={`What should ${agentLabel} do?`} onKeyDown={event => {
          if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && !event.repeat) {
            event.preventDefault();
            event.currentTarget.form?.requestSubmit();
          }
        }} aria-describedby={error ? 'hand-off-help hand-off-error' : 'hand-off-help'} aria-invalid={error ? true : undefined} onChange={(event) => onText(event.target.value)} />
        <p id="hand-off-help" className="muted">{handHelp(!!highlight, sources.length > 0, serviceLabel)}{web && <span id="search-privacy"> {searchPrivacy}</span>}</p>
        {unsaved && <p className="muted">The agent reads the saved page, not your draft.</p>}
        {hint && <p id="hand-off-hint" className="sr-only">Describe the work first.</p>}
        {setup.blocked && <p id="hand-off-setup-reason" className="muted disabled-reason">{setupBlockedReason}</p>}
        {error && <p id="hand-off-error" data-message="error" className="notebook-error">{error}</p>}
        <div className="actions">
          <button type="submit" disabled={busy || setup.blocked || text.trim() === ''} className={setup.blocked ? 'setup-blocked' : undefined} aria-label="Send to the agent" aria-describedby={described}>{busy ? 'Sending…' : 'Send'}</button>
          <button type="button" className="secondary" onClick={onCancel} disabled={busy}>Cancel</button>
          <IconButton icon="more" label="Request options" title="Request options" aria-expanded={options} onClick={() => setOptions(!options)} />
          {!options && sourceSummary && <span>{sourceSummary}</span>}
          {highlight && <button type="button" className="quiet" onClick={onClear} disabled={busy}>Clear the selection</button>}
        </div>
        <div hidden={!options}>
          <details className="hand-options">
            <summary><Icon name="plus" />Add sources{sourceSummary && ' (' + sourceSummary + ')'}</summary>
            <SourcePicker web={web} onWeb={setWeb} csrf={csrf} name={name} picked={sources} onPick={setSources} disabled={busy} />
          </details>
          {!highlight && (
            <div className="hand-quick">
              {/* Filling the box disables this button, so focus moves to the box to keep the keyboard in place. */}
              <button type="button" className="quiet" onClick={() => { onText(compareInstruction); area.current?.focus(); }} disabled={busy || text.trim() !== ''} aria-describedby={text.trim() !== '' ? 'hand-quick-hint' : undefined}>Compare options</button>
              {/* The list replaces this button while it is open, so the button does not look unavailable beside it. */}
              {!several && <button ref={askButton} type="button" className="quiet" onClick={() => setSeveral(true)} disabled={busy || text.trim() !== ''} aria-describedby={text.trim() !== '' ? 'hand-quick-hint' : undefined}>Ask several questions</button>}
              {text.trim() !== '' && <p id="hand-quick-hint" className="muted">Clear the box first to use this.</p>}
            </div>
          )}
          {!highlight && several && (
            <SeveralQuestions boxText={text} onUse={(instruction) => { onText(instruction); setSeveral(false); area.current?.focus(); }} onStop={() => { returnFocus.current = true; setSeveral(false); }} />
          )}
        </div>
      </form>
      {setup.blocked && <DraftSetup role={setup.role} csrf={csrf} onReady={setup.refresh} kept="Your text stays here." />}
    </section>
  );
}

// finishedRequestMessage says a follow-up was refused because its request is already complete. The server's code is thread_closed.
const finishedRequestMessage = "This request is finished, so it can't take more changes. Start a new request from the notebook.";

// refusalMessage says a refused request in plain words. An invalid request this large is almost always one that is too long.
export function refusalMessage(caught: unknown, task: string): string {
  if (caught instanceof NotebookError && caught.code === 'not_ready') return 'Factory is starting up or busy. Nothing was sent, and your text is kept.';
  if (caught instanceof NotebookError && caught.code === 'invalid_request' && caught.message === 'Request is invalid.' && new TextEncoder().encode(task).length >= tooLongBytes) return tooLongMessage;
  if (caught instanceof NotebookError && caught.code === 'thread_closed') return finishedRequestMessage;
  return messageOf(caught);
}

// HandStatus shows where a job handed to an agent stands, and checks again while it is queued or running.
// It takes focus when it appears, so a keyboard user is not left at the top of the page. Once the job has
// settled, the person can send more instructions in the same Thread; the agent starts again from the notebook
// as it is now, and the earlier change waits for review as before.
export function HandStatus({ job, setJob, quote, csrf, name, threadID }: { job: JobStatus; setJob: (job: JobStatus) => void; quote: string | null; csrf: string; name: string; threadID: string }) {
  const [sentMore, setSentMore] = useState(false);
  const [more, setMore] = useState('');
  const [sending, setSending] = useState(false);
  const [moreError, setMoreError] = useState('');
  const moreAttempt = useRef<{ fingerprint: string; key: string } | null>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    heading.current?.focus();
  }, []);
  useEffect(() => {
    if (job.status !== 'queued' && job.status !== 'running') return;
    let active = true;
    const timer = window.setTimeout(() => {
      jobCall<JobStatus>(`/v1/jobs/${encodeURIComponent(job.id)}`)
        .then((latest) => { if (active) setJob(latest); })
        .catch(() => { if (active) setJob({ ...job }); });
    }, 3000);
    return () => { active = false; window.clearTimeout(timer); };
  }, [job, setJob]);
  const settled = job.status !== 'queued' && job.status !== 'running';
  // The status is read when it changes, such as Working to Ready to review; the heading is read when it opens.
  useAnnounceChange(notebookJobStatus(job).word);
  useAnnounce(moreError, 'assertive');
  async function sendMore(event: FormEvent) {
    event.preventDefault();
    const task = more.trim();
    const body = { repository: name, task };
    const fingerprint = JSON.stringify(body);
    if (!moreAttempt.current || moreAttempt.current.fingerprint !== fingerprint) moreAttempt.current = { fingerprint, key: crypto.randomUUID() };
    const key = moreAttempt.current.key;
    setSending(true);
    setMoreError('');
    try {
      const created = await jobCall<{ job: JobStatus }>(`/v1/threads/${encodeURIComponent(threadID)}/jobs`, 'POST', csrf, body, key);
      moreAttempt.current = null;
      setJob(created.job);
      setSentMore(true);
      setMore('');
    } catch (caught) {
      setMoreError(refusalMessage(caught, task));
    } finally {
      setSending(false);
    }
  }
  return (
    <section className="hand-status" aria-labelledby="hand-status-title">
      <h2 className="sr-only" id="hand-status-title" ref={heading} tabIndex={-1}>Sent to the agent</h2>
      <a href="#threads-title" className="hand-status-link">
        <StatusChip status={notebookJobStatus(job)}/>
        {quote !== null && !sentMore && <span className="sr-only">{' “' + quote + '”'}</span>}
      </a>
      {settled && <details>
        <summary><Icon name="reply" />Send more instructions</summary>
        <form className="notebook-form hand-more" onSubmit={sendMore} aria-labelledby="hand-more-title">
          <h3 id="hand-more-title">Send more instructions on this hand-off</h3>
          <p className="muted">Starts a new run with this notebook and the last result.</p>
          <label htmlFor="hand-more-task">What should the agent do next?</label>
          <textarea id="hand-more-task" className="page-textarea" rows={4} value={more} disabled={sending} aria-invalid={moreError ? true : undefined} onChange={(event) => setMore(event.target.value)} />
          {moreError && <p data-message="error" className="notebook-error">{moreError}</p>}
          <div className="actions">
            <button type="submit" disabled={sending || more.trim() === ''}>{sending ? 'Sending…' : 'Send more instructions'}</button>
          </div>
        </form>
      </details>}
    </section>
  );
}
