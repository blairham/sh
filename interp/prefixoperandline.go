// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// The open trace line of a prefix walked ahead of a declaration's operand.
//
// In the dialect that writes a prefix a word at a time, a substitution in a
// prefix value runs in a child with a copy of the line so far, and writes
// that copy in front of its own first line. The walk ahead of a declaration's
// operand is the same walk, and its line is open the same way. Measured
// 2026-12-28 on zsh 5.9.3 under `-f`, from `-c` and a script file, five runs
// each (#8072):
//
//	set -x; v=1 w=$(echo s >&2) typeset c=1
//	        `+zsh:1> v=1 w=+zsh:1> echo s`, `s`, then
//	        `+zsh:1> v=1 w='' +zsh:1> typeset c=1`
//	set -x; v=$(echo a >&2) w=$(echo b >&2) typeset c=1
//	        `+zsh:1> v=+zsh:1> echo a`, `a`, `+zsh:1> v='' w=+zsh:1> echo b`
//	set -x; x=$( v=1 w=$(echo s >&2) typeset c=1 )
//	        `+zsh:1> x=+zsh:1> v=1 w=+zsh:1> echo s`, then the declaration's
//	        line without `x=`, which went out ahead of the copy
//
// and the same for `export`, `local`, `typeset -a c=(1 2)` and a function's
// body. `typeset c`, with no operand, is walked by Runner.tracePrefixAsItGoes
// and was already right; this walk opened no line at all, so the child's
// line started bare.

// prefixLineAheadOfTheOperand is the line that walk holds open, and what was
// open before it.
type prefixLineAheadOfTheOperand struct {
	line, outer *openTraceLine
	// so is the line's text ahead of the entry being expanded.
	so string
}

// openThePrefixLineAheadOfTheOperand opens the walk's line, in the dialect
// that writes a prefix a word at a time, and nil elsewhere. It takes up what
// a substitution's child was handed, as Runner.tracePrefixAsItGoes does.
func (r *Runner) openThePrefixLineAheadOfTheOperand(
	assigns []*syntax.Assign,
	argv []string,
) *prefixLineAheadOfTheOperand {
	if !r.tracesPrefixAsItGoes() || !r.tracesItsPrefix(assigns, argv) {
		return nil
	}
	t := &prefixLineAheadOfTheOperand{outer: r.openTrace, so: r.tracePrefix()}
	t.line = &openTraceLine{owner: r, unflushed: true, lead: r.takeInheritedTraceLine()}
	r.openTrace = t.line
	return t
}

// reach puts the line as far as a's name, ahead of its value expanding.
func (t *prefixLineAheadOfTheOperand) reach(r *Runner, a *syntax.Assign) {
	if t == nil {
		return
	}
	t.line.pending = t.line.lead + t.so + traceAssignTarget(a, nil, nil, r.wordAsWrittenLayout())
}

// passed puts the whole of an expanded entry on the line.
func (t *prefixLineAheadOfTheOperand) passed(r *Runner, one []*syntax.Assign) {
	if t == nil {
		return
	}
	if words := r.prefixTraceWords(one, r.diag()); len(words) == 1 {
		t.so += words[0] + " "
	}
}

// close puts back the line that was open before the walk, with what the
// child was handed still on it where nothing wrote it, for the declaration's
// own line or the complaint to take up as it did before.
func (t *prefixLineAheadOfTheOperand) close(r *Runner) {
	if t == nil {
		return
	}
	r.openTrace = t.outer
	if t.line.lead != "" && t.outer != nil {
		t.outer.pending = t.line.lead
	}
}
