import { createContext, useContext, type ReactNode } from 'react';

import { userHref } from './route';
import { mentionMatcher, type Mention } from './user-mentions';

export const SavedMentions = createContext<Mention[] | undefined>(undefined);
export const IssueBase = createContext<string | undefined>(undefined);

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

const reference = /(?<![^\s([{"'])((?:https?:\/\/[^\s<>"']+)|(?:A-|#)[1-9]\d*\b)/gi;

export function LinkedWords({ text }: { text: string }) {
  const mentions = useContext(SavedMentions);
  const repo = useContext(IssueBase);
  const parts: ReactNode[] = [];
  let start = 0;
  for (const match of text.matchAll(reference)) {
    const label = match[0].replace(/[.,;:!?)}\]]+$/, '');
    const asset = /^A-/i.test(label);
    const issue = label.startsWith('#');
    if (issue && !repo || !asset && !issue && !URL.canParse(label)) continue;
    const href = asset ? '#asset/' + label.toUpperCase() : issue ? repo + '/issues/' + label.slice(1) : label;
    parts.push(mentionText(text.slice(start, match.index), mentions),
      <a key={match.index} href={href} target={asset ? undefined : '_blank'} rel="noopener noreferrer">{label}</a>);
    start = match.index + label.length;
  }
  return <>{parts}{mentionText(text.slice(start), mentions)}</>;
}

// The links that names of notes in an agent's answer become. ReplyNotes fills it.
export const NoteLinks = createContext<ReadonlyMap<string, ReactNode> | null>(null);

const pathPattern = /(?<![^\s([{'"“‘])pages\/[^/\\\n]{1,120}\.md/gu;
const boundary = /^(?:$|[\s)\]}'"”’,;:!?]|\.(?:\s|$))/u;

export function ReplyText({ text, fallback }: { text: string; fallback?: ReactNode }) {
  const notes = useContext(NoteLinks);
  if (fallback !== undefined) return notes?.get(text) ?? fallback;
  if (!notes?.size) return text;
  const words: ReactNode[] = [];
  let start = 0;
  for (const match of text.matchAll(pathPattern)) {
    // A filename can itself contain ".md ". Keep the longest complete match, even if ambiguous.
    let path = '';
    for (const end of match[0].matchAll(/\.md/g)) {
      const candidate = match[0].slice(0, end.index + 3);
      if (notes.has(candidate) && boundary.test(text.slice(match.index + candidate.length))) path = candidate;
    }
    const link = notes.get(path);
    if (!link) continue;
    words.push(text.slice(start, match.index), <span key={match.index}>{link}</span>);
    start = match.index + path.length;
  }
  return <>{words}{text.slice(start)}</>;
}
