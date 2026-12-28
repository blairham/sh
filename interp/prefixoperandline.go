// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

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
	// failedBefore is whether an expansion had failed before the operand
	// took the line, so that close can tell the operand's own failure.
	failedBefore bool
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

// The same line is still open while the operand expands.
//
// **Where the walk got to decides what the operand's substitution writes
// first, and the walk ends with the whole prefix on the line.** zsh writes a
// declaration's line once its operands are in, so the prefix's text is still
// in the buffer while they expand, and each operand's substitution writes all
// of it ahead of its own first line. Measured 2026-12-28 on zsh 5.9.3 under
// `-f`, from `-c` and a script file, five runs each (#8082):
//
//	set -x; v=1 typeset c=$(echo t >&2)
//	        `+zsh:1> v=1 +zsh:1> echo t`, `t`, `+zsh:1> v=1 +zsh:1> typeset c=''`
//	set -x; typeset c=$(echo t >&2)
//	        `+zsh:1> echo t`: no prefix, no text, the control
//	set -x; v=1 typeset c=$(echo t >&2) d=$(echo u >&2)
//	        `+zsh:1> v=1 +zsh:1> echo t`, `t`, `+zsh:1> v=1 +zsh:1> echo u`
//	set -x; x=$( v=1 typeset c=$(echo t >&2) d=$(echo u >&2) )
//	        `+zsh:1> x=+zsh:1> v=1 +zsh:1> echo t`, then `echo u` behind
//	        `+zsh:1> v=1 ` alone: the handed `x=` goes out once
//
// and the same for `export`, `local` in a function, an operand behind a plain
// one, and `typeset -a c=($(echo t >&2))`. This shell closed the line when
// the walk ended, so the operand's substitution wrote its line bare.

// holdForTheOperand leaves the line open with the whole prefix on it, for the
// operand that expands behind it, and hands it back to be closed there. The
// declaration's own line is written after it closes, as it was before.
func (t *prefixLineAheadOfTheOperand) holdForTheOperand() *prefixLineAheadOfTheOperand {
	if t == nil {
		return nil
	}
	t.line.pending = t.line.lead + t.so
	return t
}

// takeThePrefixLineForTheOperand hands a caller of
// Runner.prefixAheadOfTheOperandCarriesOn the line the walk left open, to
// close once the operand has expanded. Taken at once, so a command the
// operand runs in this shell neither sees it nor closes it.
func (r *Runner) takeThePrefixLineForTheOperand() *prefixLineAheadOfTheOperand {
	t := r.prefixLineForTheOperand
	r.prefixLineForTheOperand = nil
	if t != nil {
		t.failedBefore = r.expandErr
	}
	return t
}

// An operand that would not expand leaves the line where it is.
//
// **Whether the command was given up decides, and not which operand failed
// or how: the whole prefix, with the space behind it, is held for the
// shell's end**, as a prefix entry's failure holds the part it reached
// (interp/prefixoperandfailure.go). Measured 2026-12-28 on zsh 5.9.3 under
// `-f`, five runs each from `-c` and from a script file (#8087):
//
//	set -x; v=1 w=2 typeset c=$((1/0))
//	        the division, then `+zsh:1> v=1 w=2 ` with no newline
//	set -x; typeset c=$((1/0))
//	        the division alone: no prefix, nothing held, the control
//	set -x; v=1 typeset c=$(exit 3)
//	        nothing failed, so the declaration's line takes the prefix up
//	set -x; v=1 typeset c=${u?boom}
//	        the complaint, then `+zsh:1> v=1 `
//	set -x; v=1 typeset c=$(echo t >&2) d=$((1/0))
//	        `+zsh:1> v=1 +zsh:1> echo t`, `t`, the division, `+zsh:1> v=1 `
//	set -x; { v=1 typeset c=$((1/0)) } always { TRY_BLOCK_ERROR=0 }
//	        the division, then `+zsh:1> v=1 +zsh:1> TRY_BLOCK_ERROR=0 `: the
//	        held text is where the next trace line starts
//
// and the same for `export`, `readonly`, `local` in a function, `c+=`, a
// failure in the middle of several operands, `typeset -a c=($((1/0)))`,
// `typeset -a c=(/nonexist*)` and `~nosuchuser`. A `( … )` a `${u?}` stops
// writes nothing, as the ordinary walk's does (see
// Runner.writeHeldPrefixTrace). This shell dropped the line (#8087).

// close puts back the line that was open before the walk, with what the
// child was handed still on it where nothing wrote it, for the declaration's
// own line or the complaint to take up as it did before. Where the operand
// gave the command up, what is left of the line is held and written instead.
func (t *prefixLineAheadOfTheOperand) close(r *Runner) {
	if t == nil {
		return
	}
	r.openTrace = t.outer
	if r.ctl != controlNone || r.expandErr && !t.failedBefore {
		// Written here where the failure has already unwound, and otherwise
		// once the failed expansion has decided what it ends. See
		// Runner.failedExpansion's caller in Runner.simpleCommand.
		r.heldPrefix = heldPrefixTrace{
			text: t.line.lead + strings.TrimPrefix(t.so, t.line.flushed),
			to:   r.traceTo,
		}
		if r.ctl != controlNone {
			r.writeHeldPrefixTrace()
		}
		return
	}
	if t.line.lead != "" && t.outer != nil {
		t.outer.pending = t.line.lead
	}
}
