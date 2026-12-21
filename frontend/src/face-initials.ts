// faceInitials gives every avatar two letters so faces tell apart: the first letters of the first two words (Claude Code is
// CC, Mira Chen is MC), or for one word the first and last letters (Codex is CX). A word split by case counts as two (OpenCode is OC),
// and an email address uses only the part before @ (mira.chen@example.com is MC).
export function faceInitials(name: string) {
  const words = name.trim().replace(/@.*$/, '').split(/[\s._-]+|(?<=\p{Ll})(?=\p{Lu})/u).filter(Boolean);
  const first = (word: string) => Array.from(word)[0] ?? '';
  if (words.length > 1) return (first(words[0]) + first(words[1])).toUpperCase();
  const letters = Array.from(words[0] ?? '');
  return (letters.length > 1 ? letters[0] + letters[letters.length - 1] : letters.join('')).toUpperCase();
}
