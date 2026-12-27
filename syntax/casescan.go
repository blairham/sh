// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

import "errors"

// caseScanState is where the line's read of an unquoted `$( )` stands for the
// one question it asks about a `case`: whether it would take the next word for
// one. See [Dialect.CaseInACommandSubstitutionIsReadByItsPosition], where the
// table this implements was measured.
//
// The zero value is the state the body starts in, which is also the state
// every operator puts the read back in.
type caseScanState uint8

const (
	// caseScanAtOperator: the start of the body, or just past an operator.
	caseScanAtOperator caseScanState = iota
	// caseScanAfterKeyword: just past `while`, `until`, `select`, `!`, `[[`,
	// `]]` or `function`, or a second word after one that left the reading off.
	caseScanAfterKeyword
	// caseScanOff: a `case` here is a word, reached from the first state.
	caseScanOff
	// caseScanOffAfterKeyword: the same, reached from the second state, where
	// a brace keeps it off.
	caseScanOffAfterKeyword
)

// recognizesCase reports whether a `case` standing here is one to the read.
func (s caseScanState) recognizesCase() bool {
	return s == caseScanAtOperator || s == caseScanAfterKeyword
}

// after is the state once tok has been passed.
func (s caseScanState) after(tok Token) caseScanState {
	if tok.Kind != TokWord {
		return caseScanAtOperator
	}
	switch tok.Text {
	case "{", "}":
		if s == caseScanAtOperator || s == caseScanOff {
			return caseScanAtOperator
		}
		return caseScanOffAfterKeyword
	case "while", "until", "select", "!", "[[", "]]", "function":
		return caseScanAfterKeyword
	}
	switch s {
	case caseScanAtOperator:
		return caseScanOff
	case caseScanAfterKeyword:
		return caseScanOffAfterKeyword
	}
	return caseScanAfterKeyword
}

// errCaseScanClosed unwinds the read where an arm's `)` closed the
// substitution rather than ending a pattern. It is never a refusal: the reader
// that set it reads Parser.caseScanClosed instead, and nothing else is told to
// track the state that sets it.
var errCaseScanClosed = errors.New("an arm's parenthesis closed the substitution")

// armClosesTheScan reports whether the `)` ending an arm's patterns closes
// the substitution — or the innermost subshell open in it — to the line's
// read, rather than ending the patterns.
//
// unknown says the read does not know a pattern is coming: the first arm of a
// `case` it did not recognize. There a `)` with no `(` of the arm's own before
// it closes a parenthesis. Otherwise the read knows it is a pattern list, and
// one opened with `(` closes all the same where an alternative is a `}` after
// nothing but letters, digits and underscores. patterns is the source between
// the arm's `(` and its `)`, read only where there is a `(`.
func armClosesTheScan(unknown, parenthesized bool, patterns string) bool {
	if unknown {
		return !parenthesized
	}
	if !parenthesized {
		return false
	}
	for _, alt := range patternAlternatives(patterns) {
		if braceAfterAName(alt) {
			return true
		}
	}
	return false
}

// patternAlternatives splits an arm's pattern list at the `|` that stand
// outside any quotes and any parentheses, trimming the blanks around each.
func patternAlternatives(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			i++
			for i < len(s) && s[i] != '\'' {
				i++
			}
		case '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case '(':
			depth++
		case ')':
			depth--
		case '|':
			if depth == 0 {
				out = append(out, trimBlanks(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, trimBlanks(s[start:]))
}

func trimBlanks(s string) string {
	for s != "" && (s[0] == ' ' || s[0] == '\t' || s[0] == '\n') {
		s = s[1:]
	}
	for s != "" && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n') {
		s = s[:len(s)-1]
	}
	return s
}

// braceAfterAName reports whether alt begins with a run of letters, digits and
// underscores — possibly empty — followed by an unquoted `}`.
func braceAfterAName(alt string) bool {
	for i := 0; i < len(alt); i++ {
		c := alt[i]
		switch {
		case c == '}':
			return true
		case c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			continue
		}
		return false
	}
	return false
}
