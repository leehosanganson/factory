import { useLayoutEffect, useRef } from 'react';
import { Face } from './face';

import { Markdown } from './markdown';
import { LinkWords } from './page-links';
import { pageBody } from './page-types';
import { personWorking, requestStatus, StateMark } from './status';
import { type Thread, threadLabel } from './thread-card';
import { personTurn, TurnFace } from './turn';
import { Updated } from './updated';

// RequestRow ends with one face: the person who must act next, else the agent or the owner.
export function RequestRow({ thread, finished }: { thread: Thread; finished?: boolean }) {
  const status = requestStatus(thread);
  const agent = thread.assigned_agent || thread.run_agent || thread.agent;
  const ended = finished && thread.completed_at;
  const title = threadLabel(thread);
  const turn = thread.owner || thread.mine ? personTurn(thread) : undefined;
  return <div className="project-row">
    <span role="img" aria-label={status.word} title={status.word} className="project-mark" data-tone={status.tone}><StateMark state={status.key} still={personWorking(thread)}/></span>
    <a href={`#request/${encodeURIComponent(thread.id)}`} title={title}><span className="two-lines">{title}</span></a>
    <Updated time={ended || thread.updated_at} by={ended ? undefined : thread.updated_by}/>
    {turn ? <TurnFace turn={turn}/> : agent ? <Face name={agent} agent/> : thread.owner && <Face name={thread.owner_name || thread.owner}/>}
  </div>;
}

// Excerpt is the first words of a page. Nothing in it can be pressed: the card around it leads to the page.
export function Excerpt({ text, title }: { text: string; title: string }) {
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const node = box.current!;
    const measure = () => {
      // A table ends with its last whole row. Other words fade out at the edge.
      const edge = node.getBoundingClientRect().bottom + 1;
      let rows = false;
      for (const row of node.querySelectorAll('tr')) {
        const { top, bottom } = row.getBoundingClientRect();
        row.style.visibility = bottom > edge ? 'hidden' : '';
        rows ||= bottom > edge && top < edge;
      }
      node.classList.toggle('cut', !rows && (node.scrollHeight > node.clientHeight || text.length === 1200));
    };
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    measure();
    return () => observer.disconnect();
  }, [text]);
  return <div ref={box} className="project-excerpt" inert><LinkWords value><Markdown source={pageBody(text)} shift={1} skipTitle={title}/></LinkWords></div>;
}
