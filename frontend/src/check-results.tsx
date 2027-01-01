import { useId, useLayoutEffect, useRef, useState } from 'react';
import { programLabel, setupNeed, type CheckEvidence, type CheckSetup } from './check-setup';
import { computeHref } from './compute';
import { Icon } from './icons';

// The project checks of a run, by name and result, in plain words.
const checkWords: Record<string, string> = {
  passed: 'passed',
  failed: 'failed',
  setup: 'stopped by a setup problem',
  not_completed: 'did not finish',
  not_run: 'did not run',
  canceled: 'was canceled',
  cancelled: 'was cancelled',
  unavailable: 'has no result',
  skipped: 'was skipped',
  running: 'is still running',
};
// Named project checks the Worker detected get plain labels. Generated check names (check-01) become "Project check 1" for everyone; operators also see the command each one ran.
const namedCheckWords: Record<string, string> = {
  tests: 'Project tests',
  lint: 'Project lint check',
  vet: 'Go code check',
  build: 'Project build',
  website: 'Website pages and links',
};

function SetupReason({ setup }: { setup: CheckSetup }) {
  const worker = setup.worker_name || setup.worker_id;
  return <div className="check-setup">
    <div>{programLabel(setup)}{!setup.installed && ' missing'}{worker && <> on {setup.worker_id ? <a href={computeHref(setup.worker_id)}>{worker}</a> : worker}</>}</div>
    {setup.minimum && <div>{setupNeed(setup)}</div>}
  </div>;
}

export const checkLabel = (name: string) => namedCheckWords[name] ?? (/^check-\d+$/.test(name) ? `Project check ${Number(name.slice(6))}` : name);
const checkCommand = (check: CheckEvidence) => (/^check-\d+$/.test(check.name) ? check.description : undefined);
function outcomeWords(check: CheckEvidence) {
  const words = checkWords[check.outcome] ?? check.outcome;
  return check.name === 'tests' || check.name === 'website' ? words.replace(/^was /, 'were ').replace(/^has /, 'have ').replace(/^is /, 'are ') : words;
}
export const checkResult = (check: CheckEvidence) => `${checkLabel(check.name)} ${outcomeWords(check)}`;

// checkSentence is a check on the operator's job detail page, which keeps the command on the line.
export const checkSentence = (check: CheckEvidence) => {
  const outcome = outcomeWords(check);
  const command = checkCommand(check);
  if (command)
    return (
      <>
        Ran <code>{command}</code>: {outcome}
      </>
    );
  return `${checkLabel(check.name)}: ${outcome}`;
};

// problemsFirst puts checks that did not pass first, so a problem is never the part that is folded away.
export const problemsFirst = (checks: CheckEvidence[]) =>
  [...checks.filter((check) => check.outcome !== 'passed'), ...checks.filter((check) => check.outcome === 'passed')];

const shownChecks = 5;

// checkTime says how long a check took in its two largest units, such as 12s or 2m 5s.
export function checkTime(ms: number) {
  const seconds = Math.round(ms / 1000);
  if (seconds < 1) return '<1s';
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  const [large, small] = minutes < 60 ? [`${minutes}m`, seconds % 60 && `${seconds % 60}s`] : [`${Math.floor(minutes / 60)}h`, minutes % 60 && `${minutes % 60}m`];
  return small ? `${large} ${small}` : large;
}

// CheckOutput is what a check printed, as plain text. It starts at the end, where the reason for a failure is.
export function CheckOutput({ id, label, check }: { id?: string; label: string; check: Pick<CheckEvidence, 'output' | 'output_truncated'> }) {
  const box = useRef<HTMLPreElement>(null);
  useLayoutEffect(() => { if (box.current) box.current.scrollTop = box.current.scrollHeight; }, []);
  return (
    <div className="check-output">
      <pre ref={box} id={id} role="region" aria-label={label} tabIndex={0}>
        {check.output_truncated && '…\n'}{check.output}
      </pre>
    </div>
  );
}

// CheckRow is one check: its result as a mark, its name and its time. A check that printed something opens it, and one that
// did not pass starts open. A check, a cross and a warning say passed, failed and not finished; any other result is also in words.
function CheckRow({ check, command }: { check: CheckEvidence; command?: string }) {
  const [open, setOpen] = useState(check.outcome !== 'passed');
  const id = useId();
  // The end that was kept can be blank. Then the row still opens, and "…" says that something was left out.
  const printed = !!check.output || !!check.output_truncated;
  const mark = ({ passed: 'check', failed: 'close' } as const)[check.outcome] ?? 'warning';
  const word = ` ${outcomeWords(check)}`;
  const marked = ['passed', 'failed', 'not_completed', 'setup'].includes(check.outcome);
  const row = (
    <>
      <Icon name={mark} />
      <span className="check-name">{checkLabel(check.name)}{marked ? <span className="visually-hidden">{word}.</span> : word}</span>
      {!!check.duration_ms && <> <span className="check-time">{checkTime(check.duration_ms)}</span></>}
    </>
  );
  return (
    <li data-outcome={check.outcome}>
      {printed ? (
        <button type="button" className="check-row" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => setOpen(!open)}>
          {row}
          <Icon name="chevronDown" />
        </button>
      ) : <div className="check-row">{row}</div>}
      {command && <p className="check-detail"><code>{command}</code></p>}
      {check.detail && <p className="check-detail">{check.detail}</p>}
      {check.setup && <SetupReason setup={check.setup} />}
      {printed && open && <CheckOutput id={id} label={`${checkLabel(check.name)} output`} check={check} />}
    </li>
  );
}

// CheckList shows up to five checks and folds the rest. commands also shows an operator the command each check ran.
export function CheckList({ checks, commands = false }: { checks: CheckEvidence[]; commands?: boolean }) {
  const [more, setMore] = useState(false);
  if (!checks.length) return null;
  const ordered = problemsFirst(checks);
  const rest = ordered.slice(shownChecks);
  const problems = rest.filter((check) => check.outcome !== 'passed').length;
  const list = (rows: CheckEvidence[]) => (
    <ul className="check-results">
      {rows.map((check) => <CheckRow key={check.name} check={check} command={commands ? checkCommand(check) : undefined} />)}
    </ul>
  );
  return (
    <>
      {list(ordered.slice(0, shownChecks))}
      {!!rest.length && (
        <details className="more-checks" onToggle={(event) => setMore(event.currentTarget.open)}>
          <summary>
            <span>{rest.length} more {rest.length === 1 ? 'check' : 'checks'}{problems ? `, ${problems} did not pass` : ''}</span>
            <Icon name="chevronDown" />
          </summary>
          {more && list(rest)}
        </details>
      )}
    </>
  );
}
