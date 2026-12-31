import { useId, useMemo, useState } from 'react';
import { Icon } from './icons';
import { Markdown } from './markdown';
import { acceptAll, changedLines, wordChanges, type Pick } from './note-picks';
import type { NotebookDecision } from './notebook-review';
import { PageLinks } from './page-links';
import { PictureFolder } from './picture';

type Content = { path: string; text: string };
export type NotePage = {
  regions: []; path: string; title: string; status: string; id: string; seen: string; choice: boolean;
  original: Content | null; current: Content | null; occupied?: Content;
  proposed: string | null; combined: string | null;
};
type Props = { decision: NotebookDecision; folder: string; Heading: 'h2' | 'h3' | 'h4' };
const priority = (page: NotePage) => page.choice ? 0 : page.status === 'added' ? 1 : page.status === 'removed' ? 3 : 2;
const title = (note: Content) => note.path.replace(/^pages\//, '').replace(/\.md$/, '');

export function DatabaseNotes({ review, ...props }: Props & { review: NonNullable<NotebookDecision['database']> }) {
  const { name, busy, choose, picks } = props.decision;
  const count = review.pages.length;
  return <PageLinks name={name} pages={null}>
    <ul className="review-pages note-decisions" aria-label="Changed notes">
      <li className="review-page-head"><strong>{review.result ? 'Review complete' : `${count} ${count === 1 ? 'change' : 'changes'}`}</strong>
        {!review.result && review.pages.some(page => !page.choice) && <button type="button" className="page-create" disabled={busy}
          onClick={() => choose({ ...picks, ...acceptAll(review.pages) })}>Accept all</button>}
      </li>
      {[...review.pages].sort((a, b) => priority(a) - priority(b)).map(page => <Note key={page.id} {...props} page={page} />)}
    </ul>
  </PageLinks>;
}

function Note({ page, decision, folder, Heading }: Props & { page: NotePage }) {
  const { database, busy, picks, choose, changed } = decision;
  const { current, original, occupied, proposed, combined, status, choice, id } = page;
  const [open, setOpen] = useState(false);
  const group = useId();
  const pick = picks[id];
  const select = (value: Pick) => choose({ ...picks, [id]: value });
  const removed = status === 'removed';
  const finished = database?.result;
  // The icon already says that a whole note is new or removed.
  const block = removed || status === 'added' ? 'review-block note-whole' : 'review-block';
  const recheck = !finished && changed?.includes(id);
  const mine = 'Your version';
  const agent = `${database?.agent || 'Agent'}’s version`;
  const currentPictures = current?.text === original?.text ? folder + '/before' : 'pictures';
  const showing = pick === 'mine' ? current?.text : proposed;
  const saved = pick === 'keep' || pick === 'agent';
  const outcome = choice ? pick === 'mine' ? mine : agent : saved ? removed ? 'Removed' : 'Kept' : removed ? 'Kept' : 'Dropped';
  const version = (side: 'mine' | 'agent') => {
    const personal = side === 'mine';
    const label = personal ? mine : agent;
    const text = personal ? current?.text : proposed;
    return <div className="note-version" key={side}>
      {(personal || !occupied) && <input type="radio" name={group} id={group + side} aria-label={label} disabled={busy} checked={pick === side} onChange={() => select(side)} />}
      <div>
        <strong><label htmlFor={personal || !occupied ? group + side : undefined}>{label}</label></strong>
        {personal && original && current && original.path !== current.path && <p>Renamed to {title(current)}</p>}
        {!personal && occupied && <p>Name taken by {title(occupied)}</p>}
        {text == null ? <p>Note removed</p> : <PictureFolder value={personal ? currentPictures : `${folder}/after`}><Markdown source={text} shift={3} /></PictureFolder>}
      </div>
    </div>;
  };
  const { before, after, runs } = useMemo(() => {
    const lines = choice ? { before: '', after: '' } : changedLines(current?.text ?? '', combined ?? '');
    return { ...lines, runs: wordChanges(lines.before, lines.after) };
  }, [choice, current, combined]);
  return <li className="review-page" data-recheck={recheck || undefined} tabIndex={recheck ? -1 : undefined}>
    <div className="review-page-head">
      <span className="review-page-mark" data-status={status}><Icon name={removed ? 'pageRemoved' : status === 'added' ? 'pageNew' : 'pageChanged'} /></span>
      <Heading id={group}>{page.title}</Heading>
      {recheck && <span className="muted">Changed</span>}
      {finished ? <span className="muted">{outcome}</span>
        : choice ? <button type="button" className="quiet" aria-expanded={open} onClick={() => setOpen(!open)} style={{ color: pick ? 'var(--accent)' : 'var(--warn)' }}>
          {pick === 'mine' ? mine : pick === 'agent' ? agent : 'Choose version'}
        </button> : <div className="segments" role="group" aria-labelledby={group}>
          <button type="button" disabled={busy} aria-pressed={pick === 'keep'} onClick={() => select('keep')}>{removed ? 'Remove' : 'Keep'}</button>
          <button type="button" disabled={busy} aria-pressed={pick === 'drop'} onClick={() => select('drop')}>{removed ? 'Keep note' : 'Drop'}</button>
        </div>}
    </div>
    {status === 'renamed' && original && <span className="muted">Renamed from {title(original)}</span>}
    {choice && (open && !finished ? <div className="note-versions" role="radiogroup" aria-labelledby={group}>{version('mine')}{version('agent')}</div>
      : <PictureFolder value={pick === 'mine' ? currentPictures : `${folder}/after`}>{showing == null ? 'Note removed' : <Markdown source={showing} shift={3} />}</PictureFolder>)}
    {runs && <div className="note-words">{runs.map(({ kind, text }, i) => kind === 'same' ? text : kind === 'added'
      ? <ins key={i}><span className="visually-hidden">Added: </span>{text}</ins>
      : <del key={i}><span className="visually-hidden">Removed: </span>{text}</del>)}</div>}
    {!runs && before && <div className={block}><span className="visually-hidden">Before</span><div className="review-text"><PictureFolder value={currentPictures}><Markdown source={before} shift={3} /></PictureFolder></div></div>}
    {!runs && after && <div className={`${block} review-after`}><span className="visually-hidden">After</span><div className="review-text"><PictureFolder value={`${folder}/after`}><Markdown source={after} shift={3} /></PictureFolder></div></div>}
  </li>;
}
