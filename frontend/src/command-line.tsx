import { useRef, useState } from 'react';
import { announce } from './announcer';
import { IconButton } from './icons';

const byHand = 'Your browser did not allow copying. The text is selected, so you can copy it yourself.';

// CommandLine shows one command, setting or path to use on another screen: whole, on more lines
// when it is long, with Copy beside it. Browsers refuse the clipboard to a page opened over plain http, so the text is then selected instead.
// what names the line for a screen reader, such as "start command".
export function CommandLine({ what, children }: { what: string; children: string }) {
  const [state, setState] = useState<'' | 'copied' | 'selected'>('');
  const line = useRef<HTMLPreElement>(null);

  async function copy() {
    try {
      await navigator.clipboard.writeText(children);
      setState('copied');
      announce('Copied');
    } catch {
      if (line.current) window.getSelection()?.selectAllChildren(line.current);
      setState('selected');
      announce(byHand, 'assertive');
    }
  }

  return <div className="command-line">
    <pre role="group" aria-label={what} ref={line}>{children}</pre>
    <IconButton icon={state === 'copied' ? 'check' : 'copy'} label={`${state === 'copied' ? 'Copied' : 'Copy'} ${what}`} onClick={() => void copy()}/>
    {state === 'selected' && <p className="entry-hint">{byHand}</p>}
  </div>;
}
