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

// A request review leads each check with plain words; an operator's commands wait in CheckCommands.
// The operator's job detail page keeps the command on the line.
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

export function CheckCommands({ checks }: { checks?: CheckEvidence[] }) {
  const ran = (checks ?? []).filter((check) => checkCommand(check));
  if (!ran.length) return null;
  return (
    <details className="check-commands">
      <summary>Show the commands these checks ran</summary>
      <ul>
        {ran.map((check) => (
          <li key={check.name}>
            {checkLabel(check.name)}: <code>{checkCommand(check)}</code>
          </li>
        ))}
      </ul>
    </details>
  );
}

const shownChecks = 5;

// CheckList marks each check with a check or a cross; the sentence beside it says the result in words. It shows up to five and folds the rest. Checks that did not pass come first, so a problem is never the part that is folded away.
export function CheckList({ checks }: { checks: CheckEvidence[] }) {
  if (!checks.length) return null;
  const ordered = [...checks.filter((check) => check.outcome !== 'passed'), ...checks.filter((check) => check.outcome === 'passed')];
  const rest = ordered.slice(shownChecks);
  const problems = rest.filter((check) => check.outcome !== 'passed').length;
  const list = (rows: CheckEvidence[]) => (
    <ul className="check-results">
      {rows.map((check) => (
        <li key={check.name} data-outcome={check.outcome}>
          <Icon name={check.outcome === 'passed' ? 'check' : 'close'} />
          <p>{checkSentence(check, false)}</p>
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
