import { createContext, useContext, type ReactNode } from 'react';

import { userHref } from './route';
import { mentionMatcher, type Mention } from './user-mentions';

export const SavedMentions = createContext<Mention[] | undefined>(undefined);
export const TicketLinks = createContext<{ repo?: string } | null>(null);

// Only match the identities saved on this comment, never the current directory.
function mentionText(body: string, mentions?: Mention[]) {
  if (!mentions?.length) return body;
  const parts: ReactNode[] = [];
  let end = 0;
  for (const match of mentionMatcher(mentions)(body)) {
    const { item, start } = match;
    parts.push(body.slice(end, start));
    end = match.end;
    parts.push(<a className="mention" key={start} href={userHref(item.kind, item.id)}>
      <span className="visually-hidden">{item.kind === 'person' ? 'Person' : 'Agent'} </span>@{item.name}
    </a>);
  }
  return [...parts, body.slice(end)];
}

// The links that names of notes in an agent's answer become. ReplyNotes fills it.
export const NoteLinks = createContext<ReadonlyMap<string, ReactNode> | null>(null);

const reference = /(?<![^\s([{"'])(?:https?:\/\/[^\s<>"']+|(?:A-|#)[1-9]\d*\b)|(?<![^\s([{'"“‘])pages\//giu;
const pathPattern = /^pages\/[^/\\\n]{1,120}\.md/u;
const boundary = /^(?:$|[\s)\]}'"”’,;:!?]|\.(?:\s|$))/u;

export function ReplyText({ text, fallback, prose = false }: { text: string; fallback?: ReactNode; prose?: boolean }) {
  const notes = useContext(NoteLinks);
  const mentions = useContext(SavedMentions);
  const ticket = useContext(TicketLinks);
  if (!ticket) return fallback ?? text;
  const { repo } = ticket;
  if (fallback !== undefined) return notes?.get(text) ?? fallback;
  const parts: ReactNode[] = [];
  let start = 0;
  const plain = (value: string) => prose ? mentionText(value, mentions) : value;
  for (const match of text.matchAll(reference)) {
    if (match.index < start) continue;
    if (match[0].toLowerCase() === 'pages/') {
      if (!notes?.size) continue;
      const filename = pathPattern.exec(text.slice(match.index))?.[0];
      if (!filename) continue;
      // A filename can itself contain ".md ". Keep the longest complete match, even if ambiguous.
      let path = '';
      for (const end of filename.matchAll(/\.md/g)) {
        const candidate = filename.slice(0, end.index + 3);
        if (notes.has(candidate) && boundary.test(text.slice(match.index + candidate.length))) path = candidate;
      }
      const link = notes.get(path);
      if (!link) continue;
      parts.push(plain(text.slice(start, match.index)), <span key={match.index}>{link}</span>);
      start = match.index + path.length;
      continue;
    }
    if (!prose) continue;
    const label = match[0].replace(/[.,;:!?)}\]]+$/, '');
    const asset = /^A-/i.test(label);
    const issue = label.startsWith('#');
    if (issue && !repo || !asset && !issue && !URL.canParse(label)) continue;
    const href = asset ? '#asset/' + label.toUpperCase() : issue ? repo + '/issues/' + label.slice(1) : label;
    parts.push(plain(text.slice(start, match.index)),
      <a key={match.index} href={href} target={asset ? undefined : '_blank'} rel="noopener noreferrer">{label}</a>);
    start = match.index + label.length;
  }
  return <>{parts}{plain(text.slice(start))}</>;
}
