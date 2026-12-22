import { Facet } from '@codemirror/state';

// PageMarks is what stands in the text besides the text itself: open suggestions, as ranges, and places such as
// another person's cursor. Page comments belong here too once they exist.
export type PageMarks = { ranges: { id: string; from: number; to: number }[]; places: number[] };

// pageMarks gives an edit that moves text what it has to keep in place. A live page provides it.
export const pageMarks = Facet.define<() => PageMarks>();
