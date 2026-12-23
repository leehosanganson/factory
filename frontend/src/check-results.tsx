import { Icon } from './icons';

// The project checks of a run, by name and result, in plain words.
const checkWords: Record<string, string> = {
  passed: 'passed',
  failed: 'failed',
  not_completed: 'did not finish',
  not_run: 'did not run',
  canceled: 'was canceled',
};
// Named project checks the Worker detected get plain labels. Generated check names (check-01) become "Project check 1" for everyone; operators also see the command each one ran.
const namedCheckWords: Record<string, string> = {
  tests: 'Project tests',
  lint: 'Project lint check',
  vet: 'Go code check',
  build: 'Project build',
  website: 'Website pages and links',
};
// The server sends a check's description (the command it ran) only to operators, so it is shown only when present.
export type CheckEvidence = { name: string; outcome: string; detail?: string; description?: string };

const checkLabel = (name: string) => namedCheckWords[name] ?? (/^check-\d+$/.test(name) ? `Project check ${Number(name.slice(6))}` : name);
const checkCommand = (check: CheckEvidence) => (/^check-\d+$/.test(check.name) ? check.description : undefined);
export const checkResult = (check: CheckEvidence) => `${checkLabel(check.name)} ${checkWords[check.outcome] ?? check.outcome}`;

// A request review says each check in plain words. The operator's job detail page keeps the command on the line.
export const checkSentence = (check: CheckEvidence, detailPage: boolean) => {
  if (!detailPage) return checkResult(check) + '.';
  const outcome = checkWords[check.outcome] ?? check.outcome;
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

// CheckList marks each check with a check or a cross; the sentence beside it says the result in words. It shows up to five and folds the rest.
// commands also shows an operator the command each check ran.
export function CheckList({ checks, commands = false }: { checks: CheckEvidence[]; commands?: boolean }) {
  if (!checks.length) return null;
  const ordered = problemsFirst(checks);
  const rest = ordered.slice(shownChecks);
  const problems = rest.filter((check) => check.outcome !== 'passed').length;
  const list = (rows: CheckEvidence[]) => (
    <ul className="check-results">
      {rows.map((check) => (
        <li key={check.name} data-outcome={check.outcome}>
          <Icon name={check.outcome === 'passed' ? 'check' : 'close'} />
          <p>{checkSentence(check, false)}</p>
          {commands && checkCommand(check) && <p className="check-detail"><code>{checkCommand(check)}</code></p>}
          {check.detail && <p className="check-detail">{check.detail}</p>}
        </li>
      ))}
    </ul>
  );
  return (
    <>
      {list(ordered.slice(0, shownChecks))}
      {!!rest.length && (
        <details className="more-checks">
          <summary>
            {rest.length} more {rest.length === 1 ? 'check' : 'checks'}
            {problems ? `, ${problems} did not pass` : ''}
          </summary>
          {list(rest)}
        </details>
      )}
    </>
  );
}
