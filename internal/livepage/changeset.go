package livepage

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// The functions below follow ChangeDesc.mapPos, mapSet and their helpers in @codemirror/state, so
// that the server maps changes and positions exactly as the dashboard does. A ChangeSet is turned
// into CodeMirror's internal form: pairs of (length in the old document, inserted length or -1 for
// a kept section), with the inserted text of each section in UTF-16 code units.

type sectionList struct {
	sections []int
	inserted [][]uint16
}

func (c ChangeSet) sectionList() sectionList {
	var list sectionList
	for _, section := range c {
		if !section.Replace {
			list.sections = append(list.sections, section.Keep, -1)
			continue
		}
		text := utf16.Encode([]rune(strings.Join(section.Insert, "\n")))
		list.sections = append(list.sections, section.Delete, len(text))
		if len(text) > 0 {
			for len(list.inserted) < len(list.sections)/2-1 {
				list.inserted = append(list.inserted, nil)
			}
			list.inserted = append(list.inserted, text)
		}
	}
	return list
}

func (l sectionList) changeSet() ChangeSet {
	out := ChangeSet{}
	for i := 0; i < len(l.sections); i += 2 {
		length, ins := l.sections[i], l.sections[i+1]
		if ins < 0 {
			out = append(out, ChangeSection{Keep: length})
			continue
		}
		section := ChangeSection{Delete: length, Replace: true}
		if index := i / 2; ins > 0 && index < len(l.inserted) {
			section.Insert = strings.Split(string(utf16.Decode(l.inserted[index])), "\n")
		}
		out = append(out, section)
	}
	return out
}

// Length is the length of the document the changes apply to, in UTF-16 code units.
func (c ChangeSet) Length() int {
	total := 0
	for _, section := range c {
		if section.Replace {
			total += section.Delete
		} else {
			total += section.Keep
		}
	}
	return total
}

// Empty reports whether the changes leave the document as it is.
func (c ChangeSet) Empty() bool {
	for _, section := range c {
		if section.Replace && (section.Delete > 0 || len(section.Insert) > 1 || len(section.Insert) == 1 && section.Insert[0] != "") {
			return false
		}
	}
	return true
}

// MapPos maps a position in the document before the changes to the document after them, as
// ChangeDesc.mapPos in its simple mode does. assoc < 0 keeps the position before text inserted at
// it; assoc > 0 moves it after.
func (c ChangeSet) MapPos(pos, assoc int) int {
	sections := c.sectionList().sections
	posA, posB := 0, 0
	for i := 0; i < len(sections); i += 2 {
		length, ins := sections[i], sections[i+1]
		endA := posA + length
		if ins < 0 {
			if endA > pos {
				return posB + (pos - posA)
			}
			posB += length
		} else {
			if endA > pos || endA == pos && assoc < 0 && length == 0 {
				if pos == posA || assoc < 0 {
					return posB
				}
				return posB + ins
			}
			posB += ins
		}
		posA = endA
	}
	return posB
}

// touchesInside reports whether the changes replace, delete or insert anything strictly inside
// from..to. Text inserted exactly at either edge does not count.
func (c ChangeSet) touchesInside(from, to int) bool {
	sections := c.sectionList().sections
	pos := 0
	for i := 0; i < len(sections) && pos <= to; i += 2 {
		length, ins := sections[i], sections[i+1]
		end := pos + length
		if ins >= 0 && (length == 0 && ins > 0 && pos > from && pos < to || length > 0 && pos < to && end > from) {
			return true
		}
		pos = end
	}
	return false
}

// Map returns c rewritten to apply after other, when both start from the same document, as
// ChangeSet.map does. With before false, other's changes are taken as coming first, so text both
// insert at one position puts other's text first.
func (c ChangeSet) Map(other ChangeSet, before bool) (ChangeSet, error) {
	if c.Length() != other.Length() {
		return nil, fmt.Errorf("%w: mapped changes cover %d units, the other changes %d", ErrInvalidChanges, c.Length(), other.Length())
	}
	if other.Empty() {
		return c, nil
	}
	return mapSet(c.sectionList(), other.sectionList(), before).changeSet(), nil
}

type sectionIter struct {
	list     sectionList
	i        int
	len, ins int
	off      int
}

func newSectionIter(list sectionList) *sectionIter {
	iter := &sectionIter{list: list}
	iter.next()
	return iter
}

func (s *sectionIter) next() {
	if s.i < len(s.list.sections) {
		s.len = s.list.sections[s.i]
		s.ins = s.list.sections[s.i+1]
		s.i += 2
	} else {
		s.len, s.ins = 0, -2
	}
	s.off = 0
}

func (s *sectionIter) text() []uint16 {
	index := (s.i - 2) >> 1
	if index >= len(s.list.inserted) {
		return nil
	}
	return s.list.inserted[index]
}

func (s *sectionIter) forward(length int) {
	if length == s.len {
		s.next()
		return
	}
	s.len -= length
	s.off += length
}

func addSection(sections []int, length, ins int) []int {
	if length == 0 && ins <= 0 {
		return sections
	}
	last := len(sections) - 2
	switch {
	case last >= 0 && ins <= 0 && ins == sections[last+1]:
		sections[last] += length
	case last >= 0 && length == 0 && sections[last] == 0:
		sections[last+1] += ins
	default:
		sections = append(sections, length, ins)
	}
	return sections
}

func addInsert(values [][]uint16, sections []int, value []uint16) [][]uint16 {
	if len(value) == 0 {
		return values
	}
	index := (len(sections) - 2) >> 1
	if index < len(values) {
		last := len(values) - 1
		values[last] = append(append([]uint16(nil), values[last]...), value...)
		return values
	}
	for len(values) < index {
		values = append(values, nil)
	}
	return append(values, value)
}

// mapSet mirrors mapSet(setA, setB, before, true) in @codemirror/state. Callers check that both
// sets cover the same length first.
func mapSet(setA, setB sectionList, before bool) sectionList {
	var sections []int
	var insert [][]uint16
	a, b := newSectionIter(setA), newSectionIter(setB)
	for inserted := -1; ; {
		switch {
		case a.ins == -1 && b.ins == -1:
			length := min(a.len, b.len)
			sections = addSection(sections, length, -1)
			a.forward(length)
			b.forward(length)
		case b.ins >= 0 && (a.ins < 0 || inserted == a.i || a.off == 0 && (b.len < a.len || b.len == a.len && !before)):
			length := b.len
			sections = addSection(sections, b.ins, -1)
			for length > 0 {
				piece := min(a.len, length)
				if a.ins >= 0 && inserted < a.i && a.len <= piece {
					sections = addSection(sections, 0, a.ins)
					insert = addInsert(insert, sections, a.text())
					inserted = a.i
				}
				a.forward(piece)
				length -= piece
			}
			b.next()
		case a.ins >= 0:
			length, left := 0, a.len
			for left > 0 {
				if b.ins == -1 {
					piece := min(left, b.len)
					length += piece
					left -= piece
					b.forward(piece)
				} else if b.ins == 0 && b.len < left {
					left -= b.len
					b.next()
				} else {
					break
				}
			}
			ins := 0
			if inserted < a.i {
				ins = a.ins
			}
			sections = addSection(sections, length, ins)
			if inserted < a.i {
				insert = addInsert(insert, sections, a.text())
			}
			inserted = a.i
			a.forward(a.len - left)
		default:
			// Both are done: the lengths were checked before mapping.
			return sectionList{sections: sections, inserted: insert}
		}
	}
}

// Diff returns one change that turns before into after: the span between their common prefix and
// common suffix is replaced. Boundaries never split a surrogate pair.
func Diff(before, after string) ChangeSet {
	a := utf16.Encode([]rune(before))
	b := utf16.Encode([]rune(after))
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	// Valid text never ends on a high surrogate, so one at the end of the prefix starts a pair
	// whose low halves differ.
	if prefix > 0 && isHighSurrogate(a[prefix-1]) {
		prefix--
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	if suffix > 0 && isLowSurrogate(a[len(a)-suffix]) {
		suffix--
	}
	if prefix == len(a) && prefix == len(b) {
		if len(a) == 0 {
			return ChangeSet{}
		}
		return ChangeSet{{Keep: len(a)}}
	}
	out := ChangeSet{}
	if prefix > 0 {
		out = append(out, ChangeSection{Keep: prefix})
	}
	inserted := string(utf16.Decode(b[prefix : len(b)-suffix]))
	section := ChangeSection{Delete: len(a) - suffix - prefix, Replace: true}
	if inserted != "" {
		section.Insert = strings.Split(inserted, "\n")
	}
	out = append(out, section)
	if suffix > 0 {
		out = append(out, ChangeSection{Keep: suffix})
	}
	return out
}

func isHighSurrogate(unit uint16) bool { return unit >= 0xD800 && unit < 0xDC00 }

func isLowSurrogate(unit uint16) bool { return unit >= 0xDC00 && unit < 0xE000 }
