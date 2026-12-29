import { createContext, useContext, type ReactNode } from 'react';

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
