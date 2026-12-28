// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// A command's assignment prefix that would not expand where it is walked
// ahead of a declaration's operand.
//
// **The word that failed decides the status, and a prefix entry is not one of
// the declaration's words.** One column leaves `$?` alone when a declaration's
// own word will not expand (Semantics.FailedExpansionInADeclarationOrCaseSetsNoStatus),
// and the walk that works through the prefix ahead of the operand
// (Semantics.PrefixExpandedBeforeADeclarationsOperand) ran while the words
// were being read under that rule, so the prefix's failure was read as the
// operand's. Measured 2026-12-28 on zsh 5.9.3 (`/opt/homebrew/bin/zsh -f`),
// five runs each from `-c` and from a script file:
//
//	v=$((1/0)) typeset c=1                the division, exit 1
//	typeset c=$((1/0))                    the division, exit 0
//	(exit 3); v=$((1/0)) typeset c=1      exit 1
//	(exit 3); typeset c=$((1/0))          exit 3
//	v=$(exit 4)$((1/0)) typeset c=1       exit 1
//	v=$((1/0)) typeset c                  exit 1
//
// The first two rows are the minimal pair: the same division, in the prefix
// and in the operand, and only the operand keeps the status. `local`,
// `export`, `readonly`, `integer` and `float` answer as `typeset` does, and
// so does a declaration in a function body. This shell ended those at 0, or
// at whatever `$?` held, where an operand had a value to expand — and at 1
// for `typeset c`, which has none and so reaches the ordinary prefix walk.
//
// **And the walk stops at the entry that failed**, as the ordinary walk does:
// `v=$((1/0)) w=$(echo W >&2) typeset c=1` writes no `W` in zsh 5.9.3 or in
// ksh93u+ 2012-08-01 (`/bin/ksh`), and neither does `typeset c=$(echo OP >&2)`
// behind the same prefix. This walk expanded every entry and then the
// operand.
//
// **And zsh's half-written line is held for the shell's end**, as the
// ordinary walk holds it (see interp/xtraceprefixasitgoes.go): `set -x; v=1
// w=$((1/0)) typeset c=1` writes the division and then `+zsh:1> v=1 w=`
// with no newline, for every declaration above and for `typeset -a c=(1)`.
// This shell wrote the division alone (#8066).

// expandThePrefixAheadOfTheOperand is prefixBeforeADeclarationsOperand's
// walk, an entry at a time, and stops at the first entry whose value would
// not expand. It hands that entry back, or nil where every entry expanded.
//
// **Each entry's line is written as the entry is performed**, in the column
// that writes one line per entry, so a failure behind it lands after it and
// the entry that failed has no line at all. Measured 2026-12-28 on ksh93u+
// 2012-08-01 (`/bin/ksh`), five runs each from `-c` and from a script file:
//
//	set -x; v=1 w=$((1/0)) typeset c=1        `+ v=1`, then the division
//	set -x; v=$((1/0)) typeset c=1            the division alone
//	set -x; v=1 w=2 x=$((1/0)) typeset c=1    `+ v=1`, `+ w=2`, the division
//	set -x; v=$(echo s >&2) w=$((1/0)) typeset c=1
//	                                          the substitution's lines, `s`,
//	                                          `+ v=''`, then the division
//
// `export`, `readonly`, `typeset -a c=(1 2)`, `typeset c=(a=1)` and a value
// that unwinds, `${u?boom}`, answer the same, and so does `typeset c`, whose
// prefix the ordinary walk performs. This walk wrote every entry's line once
// all were expanded, so the complaint came first and the failed entry was
// written with an empty value (#8065).
func (r *Runner) expandThePrefixAheadOfTheOperand(
	assigns []*syntax.Assign,
	argv []string,
	held *heldPrefix,
	local string,
	subscripts prefixSubscriptTurn,
) *syntax.Assign {
	walk := r.beginPrefixWalk(assigns)
	// The line a substitution in a value continues. See
	// interp/prefixoperandline.go.
	line := r.openThePrefixLineAheadOfTheOperand(assigns, argv)
	for i, a := range assigns {
		if a.Operand {
			continue
		}
		line.reach(r, a)
		r.expandPrefixTraceValuesHolding(assigns[i:i+1], held, local, subscripts)
		if r.prefixWalkFailed(walk) {
			line.close(r)
			return a
		}
		line.passed(r, assigns[i:i+1])
		r.writeThePrefixAheadOfTheOperand(assigns, argv)
	}
	// Still open while the operand expands, and closed by the caller once
	// it has. See Runner.takeThePrefixLineForTheOperand.
	r.prefixLineForTheOperand = line.holdForTheOperand()
	return nil
}

// holdThePrefixLineThatStoppedAheadOfTheOperand keeps the part of the
// prefix's trace line the walk reached before failed, in the dialect that
// writes it a word at a time, for the shell to write if it stops. See
// Runner.tracePrefixAsItGoes, whose line this is.
func (r *Runner) holdThePrefixLineThatStoppedAheadOfTheOperand(
	assigns []*syntax.Assign,
	argv []string,
	failed *syntax.Assign,
) {
	if !r.tracesPrefixAsItGoes() || !r.tracesItsPrefix(assigns, argv) {
		return
	}
	d := r.diag()
	done := []string{}
	for i, a := range assigns {
		if a == failed {
			done = append(done, traceAssignTarget(a, nil, nil, r.wordAsWrittenLayout()))
			break
		}
		if a.Operand {
			continue
		}
		if words := r.prefixTraceWords(assigns[i:i+1], d); len(words) == 1 {
			done = append(done, words[0])
		}
	}
	r.heldPrefix = heldPrefixTrace{text: r.tracePrefix() + strings.Join(done, " "), to: r.traceTo}
}

// prefixAheadOfTheOperandCarriesOn is Runner.prefixBeforeADeclarationsOperand
// for a caller that gives the command up itself, and reports whether the
// command may carry on.
//
// Where the walk stopped at a value that would not expand, the command is
// given up here under rule — the status rule of the words around the command,
// not the declaration's own — and the line held for it is written if the
// shell stops. Where it stopped for any other reason, that reason has already
// said what it costs and nothing is given up twice.
func (r *Runner) prefixAheadOfTheOperandCarriesOn(
	assigns []*syntax.Assign,
	argv []string,
	held *heldPrefix,
	rule failedExpansionStatus,
) bool {
	walk := r.beginPrefixWalk(assigns)
	if r.prefixBeforeADeclarationsOperand(assigns, argv, held) {
		return true
	}
	saved := r.failedExpansionStatus
	r.failedExpansionStatus = rule
	r.givesUpForAFailedPrefix(walk, r.prefixCommandOf(argv))
	r.failedExpansionStatus = saved
	r.writeHeldPrefixTrace()
	return false
}
