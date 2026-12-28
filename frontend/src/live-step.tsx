import { useClockWords } from './card-clock';

export type AgentStep = { code: string; at: string };

const words = new Map([
  ['reading', 'Reading the files'],
  ['editing', 'Making changes'],
  ['testing', 'Running the tests'],
  ['running', 'Running a command'],
  ['searching', 'Looking it up online'],
  ['planning', 'Planning'],
  ['helping', 'Working with a helper'],
  ['working', 'Using a tool'],
  ['thinking', 'Thinking'],
]);

export function LiveStep({ step }: { step: AgentStep }) {
  const line = useClockWords(() => {
    const label = words.get(step.code);
    if (!label) return '';
    const minutes = Math.floor((Date.now() - Date.parse(step.at)) / 60_000);
    return minutes >= 5 ? `${step.code === 'thinking' ? 'Quiet' : label} for ${minutes} min` : label;
  });
  return line ? <p className="live-step">{line}</p> : null;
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
