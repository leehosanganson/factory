import { useClockWords } from './card-clock';

export type AgentStep = { code: string; at: string };

const words = new Map([
  ['reading', 'Reading the files'],
  ['editing', 'Making changes'],
  ['testing', 'Running the tests'],
  ['running', 'Running a command'],
  ['searching', 'Looking it up online'],
  ['planning', 'Planning'],
  ['helping', 'Using a helper'],
  ['working', 'Using a tool'],
  ['thinking', 'Thinking'],
]);

export function LiveStep({ step }: { step: AgentStep }) {
  const late = useClockWords(() => {
    const minutes = Math.floor((Date.now() - Date.parse(step.at)) / 60_000);
    if (minutes < 5) return '';
    if (minutes < 120) return ` for ${minutes} min`;
    return minutes < 2880 ? ` for ${Math.floor(minutes / 60)} hours` : ` for ${Math.floor(minutes / 1440)} days`;
  });
  const label = words.get(step.code);
  if (!label) return null;
  return <p className="live-step"><span>{late && step.code === 'thinking' ? 'Quiet' : label}</span>{late && <span>{late}</span>}</p>;
}

export function RunSteps({ steps }: { steps: AgentStep[] }) {
  const current = steps.at(-1);
  if (!current) return null;
  const earlier = steps.slice(-20, -1).reverse().filter(step => words.has(step.code));
  return <>
    <LiveStep step={current}/>
    {earlier.length > 0 && <details className="earlier-steps">
      <summary>Earlier steps</summary>
      <ol>{earlier.map(({ code, at }, index) => <li key={index}>
        {words.get(code)} <time dateTime={at}>{new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</time>
      </li>)}</ol>
    </details>}
  </>;
}
