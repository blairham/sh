// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// operandWasAnAssignmentWord reports whether a declaration operand starting
// with prefix stood in the command as an assignment word — read by the shell
// as `name+=value` ahead of the utility — rather than as a word the utility
// reads itself: quoted, or produced by an expansion. See
// Semantics.DeclarationTakesAnAppendOperandItReads.
//
// Matched by text against the argv the recorded positions index, because the
// operand list a builtin sees has had its options taken off the front and
// its positions no longer line up with the command's words.
func (r *Runner) operandWasAnAssignmentWord(prefix string) bool {
	for _, at := range r.declarationOperands {
		if at < len(r.declarationArgv) && strings.HasPrefix(r.declarationArgv[at], prefix) {
			return true
		}
	}
	return false
}
