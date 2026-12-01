// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// continuationsBeforeASubstitution is how many line continuations the simple
// command holding span was written with before the span's opener, in the
// dialect that numbers a substitution's body without them, and 0 elsewhere.
// See Diagnostics.SubstitutionBodySkipsTheCommandsContinuations (#7105).
//
// Counted in the text the command was read from, between the command's start
// and the opener. A position that does not stand where the text says — an
// opener that is not there, a command read from text this runner does not
// hold — counts nothing, which is the physical numbering the shell had.
func (r *Runner) continuationsBeforeASubstitution(span syntax.Span) int {
	d := r.diag()
	c := r.expandingSimple
	if !d.SubstitutionBodySkipsTheCommandsContinuations || c == nil {
		return 0
	}
	text, _ := r.textInForce()
	start, end := int(c.Pos().Offset), int(span.Pos.Offset)
	if start < 0 || start >= end || end >= len(text) || (text[end] != '$' && text[end] != '`') {
		return 0
	}
	n := 0
	for i := start; i+1 < end; i++ {
		if text[i] != '\\' {
			continue
		}
		if text[i+1] != '\n' {
			i++ // an escaped character, the backslash's own included
			continue
		}
		if !(d.SubstitutionBodyCountsAnAssignmentsContinuations && inAPrefixValue(c, i)) {
			n++
		}
		i++
	}
	return n
}

// inAPrefixValue reports whether offset i stands inside the value of one of
// c's prefix assignments.
func inAPrefixValue(c *syntax.SimpleCmd, i int) bool {
	for _, a := range c.Assigns {
		if int(a.Pos().Offset) < i && i < int(a.End().Offset) {
			return true
		}
	}
	return false
}
