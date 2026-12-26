// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"
	"strings"

	"github.com/blairham/sh/syntax"
)

// tildeThroughMark stands in front of a `~` whose prefix runs on through a
// quote or an expansion, in the dialect that reads the name through them
// (Semantics.TildePrefixStopsAtAQuoteOrAnExpansion answering no): the name is
// whatever the word comes to between the tilde and the first `/`, so it is
// read once the word has been expanded. Measured 2026-10-03 on zsh 5.9.2
// under -f:
//
//	~"root"  ~'root'/x  ~\root  ~ro"o"t     /var/root, /var/root/x, …
//	v=root; ~$v  ~${v}  ~$(echo root)      /var/root
//	v=ro; ~${v}ot  ~"root/x"                /var/root, /var/root/x
//	~"/x"  e=; ~$e/x                        the home, and /x behind it
//	~"+"  ~"1"                              $PWD; a stack entry
//	~root"x"  v=root; ~${v}x                no such user or named directory: rootx
//	~"a b"  ~"root":x                       as written: not a name
//	a=(root x); ~$a                         /var/root x: the first field
//
// tildeThroughColonMark is the same for an assignment's value and the words
// shaped like one, where a `:` ends the name as well: `x=~"root":~"root"` is
// two homes (#5655).
//
// These four, headTokenMark, equalsMark, pendingMark and liveMark are the
// interpreter's in-band marks, and all eight are spelled U+FDE8–U+FDEF, the
// top of the noncharacter block Unicode keeps for a program's internal use and
// never assigns. They were U+F8F8–U+F8FF once, the top of the private-use
// area, which real text does hold: a value carrying U+F8FF, the Apple logo on
// macOS, was taken for a mark and lost (#7442). A value can still be given a
// noncharacter on purpose, so this narrows the collision and does not end it.
const (
	tildeThroughMark      = "\ufdeb"
	tildeThroughColonMark = "\ufdea"
	// tildeThroughWrittenMark opens a name that ends at tildeThroughEndMark,
	// placed where the word writes the closing byte, or at the end of the
	// text where it writes none — the dialect of
	// Semantics.TildeNameEndsOnlyAtAWrittenSlash. A name holding a `/`
	// there is no name, and the word stands as written.
	tildeThroughWrittenMark = "\ufde9"
	tildeThroughEndMark     = "\ufde8"
)

// wroteTildeMarks reports whether a tilde pass marked any of these spans: the
// marks are only ever written into a word's own literal text. A word with none
// holds the four code points only where a value brought them, and those are
// the value's characters. Read as marks they were dropped from every
// assignment and word, and a value `\ufdeb~root` expanded as a home (#7602).
func wroteTildeMarks(spans []syntax.Span) bool {
	for i := range spans {
		v := spans[i].Value
		if spans[i].Kind == syntax.Literal && holdsAMark(v) &&
			(strings.Contains(v, tildeThroughMark) || strings.Contains(v, tildeThroughColonMark) ||
				strings.Contains(v, tildeThroughWrittenMark) || strings.Contains(v, tildeThroughEndMark)) {
			return true
		}
	}
	return false
}

// resolveTildesThrough reads every marked tilde in s, which is in the escaped
// form when escaped says so, and takes the marks out.
func (r *Runner) resolveTildesThrough(s string, escaped bool) string {
	return r.resolveTildesThroughWith(s, escaped, globEscape)
}

// tildeMarkEscape stands in front of a digit for one of a value's own code
// points from U+FDE7 to U+FDEB, in a word that wrote tilde marks: U+FDE7 is
// `0`, tildeThroughEndMark `1`, and so on up to tildeThroughMark at `4`.
// wroteTildeMarks tells a word that wrote no marks from one that did, but
// inside one that did a value's code point and a mark were the same text, so
// `x=/\ufdebb; y=~root$x` lost the value's character in zsh and ksh lost a
// U+FDE8 the same way. Escaped where an expansion's text enters such a word
// and read back once its marks are, the value comes through as it was (#7602).
const tildeMarkEscape = "\ufde7"

var (
	tildeMarkCodePointEscaper = strings.NewReplacer(
		"\ufde7", tildeMarkEscape+"0", tildeThroughEndMark, tildeMarkEscape+"1",
		tildeThroughWrittenMark, tildeMarkEscape+"2", tildeThroughColonMark, tildeMarkEscape+"3",
		tildeThroughMark, tildeMarkEscape+"4",
	)
	tildeMarkCodePointUnescaper = strings.NewReplacer(
		tildeMarkEscape+"0", "\ufde7", tildeMarkEscape+"1", tildeThroughEndMark,
		tildeMarkEscape+"2", tildeThroughWrittenMark, tildeMarkEscape+"3", tildeThroughColonMark,
		tildeMarkEscape+"4", tildeThroughMark,
	)
)

// escapeTildeMarkCodePoints is an expansion's text as it enters a word that
// wrote tilde marks. See tildeMarkEscape.
func escapeTildeMarkCodePoints(v string) string {
	if !holdsAMark(v) {
		return v
	}
	return tildeMarkCodePointEscaper.Replace(v)
}

// escapeTildeMarkCodePointsIn is escapeTildeMarkCodePoints over the fields
// a list expansion came to. The fields may be a variable's own, so a copy is
// made rather than written over.
func escapeTildeMarkCodePointsIn(parts []string) []string {
	if !slices.ContainsFunc(parts, holdsAMark) {
		return parts
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = escapeTildeMarkCodePoints(p)
	}
	return out
}

// escapeValueText is escapeTildeMarkCodePoints for the text of span s, in a
// word that marked says wrote tilde marks: a literal is the word's own and is
// left alone.
func escapeValueText(marked bool, s syntax.Span, text string) string {
	if !marked || s.Kind == syntax.Literal {
		return text
	}
	return escapeTildeMarkCodePoints(text)
}

// escapeValueParts is escapeValueText over the fields of a list expansion.
func escapeValueParts(marked bool, s syntax.Span, parts []string) []string {
	if !marked || s.Kind == syntax.Literal {
		return parts
	}
	return escapeTildeMarkCodePointsIn(parts)
}

// unescapeTildeMarkCodePoints is escapeTildeMarkCodePoints undone.
func unescapeTildeMarkCodePoints(s string) string {
	if !strings.Contains(s, tildeMarkEscape) {
		return s
	}
	return tildeMarkCodePointUnescaper.Replace(s)
}

// resolveTildesThroughWith is resolveTildesThrough with the escape a
// directory takes in the escaped form named. The value code points escaped
// on their way in are read back here. See tildeMarkEscape.
func (r *Runner) resolveTildesThroughWith(s string, escaped bool, escape func(string) string) string {
	return unescapeTildeMarkCodePoints(r.resolveTildeMarks(s, escaped, escape))
}

// resolveTildeMarks is resolveTildesThroughWith before the value code points
// are read back.
func (r *Runner) resolveTildeMarks(s string, escaped bool, escape func(string) string) string {
	if !holdsAMark(s) {
		// All four marks are spelled in the noncharacter block, so a string
		// with none of that block's lead byte holds none of them and the
		// four scans below are skipped (#6362).
		return s
	}
	if !strings.Contains(s, tildeThroughMark) && !strings.Contains(s, tildeThroughColonMark) &&
		!strings.Contains(s, tildeThroughWrittenMark) {
		return strings.ReplaceAll(s, tildeThroughEndMark, "")
	}
	var b strings.Builder
	for {
		i, ends, n := nextTildeThroughMark(s)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		s = s[i+n:]
		if !strings.HasPrefix(s, "~") {
			continue
		}
		end := tildeThroughNameEnd(s, ends, escaped)
		after := end
		if ends == "" {
			// The written kind: up to its end mark, which is taken out.
			end = len(s)
			if k := strings.Index(s, tildeThroughEndMark); k >= 0 {
				end, after = k, k+len(tildeThroughEndMark)
			} else {
				after = end
			}
		}
		name := s[1:end]
		if escaped {
			name = globUnescape(name)
		}
		if ends == "" && strings.ContainsRune(name, '/') {
			// A slash the word did not write is part of the name, and a name
			// with one in it names nothing.
			b.WriteString(s[:end])
			s = s[after:]
			continue
		}
		dir, _, ok, miss := r.tildeSplit("~" + unescapeTildeMarkCodePoints(name))
		if !ok {
			r.refuseTilde(miss)
			b.WriteByte('~')
			s = s[1:]
			continue
		}
		if escaped {
			dir = escape(dir)
		}
		b.WriteString(dir)
		if ends == "" {
			s = s[after:]
			continue
		}
		s = s[end:]
	}
}

// nextTildeThroughMark finds the next mark of either kind, with the bytes
// that end the name it opens and the mark's own length.
func nextTildeThroughMark(s string) (at int, ends string, n int) {
	at, n = -1, 0
	for _, m := range []struct{ mark, ends string }{
		{tildeThroughMark, tildeEndsAtASlash},
		{tildeThroughColonMark, tildeEndsAtASlashOrColon},
		{tildeThroughWrittenMark, ""},
	} {
		if i := strings.Index(s, m.mark); i >= 0 && (at < 0 || i < at) {
			at, ends, n = i, m.ends, len(m.mark)
		}
	}
	return at, ends, n
}

// tildeThroughNameEnd is where the name after the tilde at s[0] ends: the first
// byte of ends, written or escaped, another mark, or the end of s.
func tildeThroughNameEnd(s, ends string, escaped bool) int {
	for i := 1; i < len(s); i++ {
		c := s[i]
		if escaped && c == '\\' && i+1 < len(s) {
			if strings.IndexByte(ends, s[i+1]) >= 0 {
				return i
			}
			i++
			continue
		}
		if strings.IndexByte(ends, c) >= 0 ||
			strings.HasPrefix(s[i:], tildeThroughMark) || strings.HasPrefix(s[i:], tildeThroughColonMark) {
			return i
		}
	}
	return len(s)
}

// resolveFieldsTildesThrough is resolveTildesThrough over escaped fields.
func (r *Runner) resolveFieldsTildesThrough(fields []string) []string {
	for i, f := range fields {
		fields[i] = r.resolveTildesThrough(f, true)
	}
	return fields
}

// resolvePatternTildesThrough is resolveTildesThrough over a pattern's text,
// where the directory is matched as text, as a written tilde's is. See
// Runner.patternTilde.
func (r *Runner) resolvePatternTildesThrough(s string) string {
	return r.resolveTildesThroughWith(s, true, escapePatternMeta)
}

// holdsAMark reports whether s holds the lead byte of the noncharacters
// the tilde marks are spelled with. False means none of them is
// there; true means only that one might be.
func holdsAMark(s string) bool {
	return strings.IndexByte(s, tildeThroughMark[0]) >= 0
}
