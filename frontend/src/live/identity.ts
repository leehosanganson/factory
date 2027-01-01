// sameNote tells whether a note that was opened now is the one a tab already shows. Only the identity the server gave it
// counts: its name, text and epoch can all change for the same note, and can all be equal for another one. It is
// 'unknown' while a side has no identity, as from an older server, and the tab must then not go on in that note.
export function sameNote(shown: { identity?: string }, opened: { identity?: string }): 'same' | 'other' | 'unknown' {
  if (!shown.identity || !opened.identity) return 'unknown';
  return shown.identity === opened.identity ? 'same' : 'other';
}
