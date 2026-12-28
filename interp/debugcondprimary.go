// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"strings"

	"github.com/blairham/sh/syntax"
)

// condFiring is one `[[ … ]]` whose primaries each fire the DEBUG trap once
// evaluated, in the dialect whose head fires on its expansion. See
// Semantics.DebugTrapHeadFiresOnItsExpansion.
//
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script, five runs a
// row, every run identical, with the action printing `C=[${.sh.command}]`
// (#8020):
//
//	[[ a == a && b = b ]]       [[[ a '==' a ]]], [[[ b '==' b ]]]
//	[[ a == b && b = b ]]       [[[ a '==' b ]]] — the primary not reached fires nothing
//	[[ ! -n x || -z "" ]]       [[[ !  -n x ]]], [[[ -z '' ]]]
//	[[ ! ( a == b ) ]]          [[[ a '==' b ]]] — a `!` on a group is not written
//	[[ a ]]                     [[[ -n a ]]]
//	[[ a -nt b ]]               [[[ a -nt b ]]] — a lettered operator bare
//	[[ ab =~ a ]]               [[[ ab '==' ~(E)a ]]]
//
// The operands are written as the trace writes them, which is the same
// measured spelling: see ksh93TracePattern.
type condFiring struct {
	c *syntax.TestClause
	// not is a `!` met directly in front of the primary being evaluated.
	not bool
	// words is the primary just evaluated, as the trace writes it, and nil
	// until one has been.
	words []string
}

// beginConditionFiring starts firing one `[[ … ]]`'s primaries, where they
// fire, and returns the function that ends it. The previous one is put back,
// for the reason Runner.beginConditionTrace gives: an operand's substitution
// can hold a condition of its own.
func (r *Runner) beginConditionFiring(c *syntax.TestClause) func() {
	if !r.headFiresOnItsExpansion() || r.debugTrap == nil || *r.debugTrap == "" || r.inDebugTrap {
		return func() {}
	}
	prev := r.condFiring
	r.condFiring = &condFiring{c: c}
	return func() { r.condFiring = prev }
}

// notInFrontOfAPrimary notes a `!` standing directly in front of a primary,
// which the primary's firing writes; one in front of a group writes nothing.
func (r *Runner) notInFrontOfAPrimary(x syntax.CondExpr) {
	if f := r.condFiring; f != nil {
		switch x.(type) {
		case *syntax.CondUnary, *syntax.CondBinary:
			f.not = true
		}
	}
}

// conditionPrimaryWritten reports whether anything writes the primary being
// evaluated: a trace line, or its own DEBUG firing.
func (r *Runner) conditionPrimaryWritten() bool {
	return r.condTrace != nil || r.condFiring != nil
}

// keepTheConditionPrimary keeps the words of the primary being evaluated, as
// the trace writes them, for its firing.
func (r *Runner) keepTheConditionPrimary(words []string) {
	if f := r.condFiring; f != nil {
		f.words = append(f.words[:0], words...)
	}
}

// fireTheConditionPrimary makes the firing of the primary just evaluated, if
// one was. An action that unwinds ends the condition at the `&&` or `||`
// after it, in evalCond.
func (r *Runner) fireTheConditionPrimary(ctx context.Context) {
	f := r.condFiring
	if f == nil {
		return
	}
	words, not := f.words, f.not
	f.words, f.not = nil, false
	if words == nil {
		return
	}
	head := make([]string, 0, len(words)+1)
	if not {
		// Two blanks after it, measured: `[[ !  -n x ]]`.
		head = append(head, "! ")
	}
	for i, w := range words {
		if len(words) == 3 && i == 1 && !strings.HasPrefix(w, "-") {
			// An operator of symbols is quoted, one of letters is not:
			// `'=='`, `'<'`, against `-nt`.
			w = "'" + w + "'"
		}
		head = append(head, w)
	}
	r.recordRunning(f.c, WholeCommand)
	r.nameTheHead(head...)
	r.runDebugTrap(ctx)
	r.nameTheHead()
	r.debugTrapSkipped()
}
