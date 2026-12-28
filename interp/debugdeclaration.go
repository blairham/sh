// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"slices"
	"strings"
)

// fireTheDeclarationsAssignments makes the firings a declaration utility's
// `name=value` operands make ahead of its own, in the dialect where each one
// fires. See Semantics.DebugTrapFiresForEachDeclarationAssignment.
//
// words is the command as its own firing would name it, with the operands the
// expansion read as assignments at operandAt, and what comes back
// is the same command with each such operand cut down to its name. The
// action sees each value under its name, assigned as it is, from the
// operand's firing through the command's own; undo puts the names back after
// that, so the utility makes its own store with its own attributes and in
// its own scope. goOn reports whether the command goes on.
//
// Only an operand the expansion read as an assignment counts: `typeset "y=a
// b"` and `n=y; typeset $n=1` fire nothing of their own.
func (r *Runner) fireTheDeclarationsAssignments(
	ctx context.Context,
	words []string,
	operandAt []int,
) (named []string, undo []savedVar, goOn bool) {
	if len(operandAt) == 0 || r.sem().DebugTrapFiresForEachDeclarationAssignment != Yes {
		return words, nil, true
	}
	named = slices.Clone(words)
	for _, at := range operandAt {
		if at <= 0 || at >= len(words) {
			continue
		}
		word := words[at]
		eq := strings.IndexByte(word, '=')
		if eq <= 0 {
			continue
		}
		// `y+=b` keeps its `+`, which ksh93u+ goes on to refuse as a name:
		// `typeset y=a; typeset y+=b` fires `[y+=b]` and `[typeset y+]`.
		name, value := word[:eq], word[eq+1:]
		if isPlainName(name) {
			undo = append(undo, r.saveVar(name))
			r.setVar(name, value)
		}
		named[at] = name
		if !r.fireDebugTrapOverAssignmentText(ctx, word) {
			return named, undo, false
		}
	}
	return named, undo, true
}
