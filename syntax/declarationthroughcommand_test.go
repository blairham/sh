// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax_test

import (
	"testing"

	"github.com/blairham/sh/syntax"
)

// DeclarationThroughCommand lets the array reading of a declaration's
// operand through the `command` words in front of the utility, and through
// nothing else: the word after `command` still decides, by the rule
// DeclarationArrayFromTheCommandWord states, and `command` is written by that
// same rule. An option word ends the reading (#8054).
func TestADeclarationKeepsItsArrayOperandBehindCommand(t *testing.T) {
	t.Parallel()
	off := syntax.Core()
	off.DeclarationArrayFromTheCommandWord = syntax.DeclarationArrayFromAWrittenWord
	on := off
	on.DeclarationThroughCommand = true

	for _, tc := range []struct {
		name, src string
		on        bool
	}{
		{"behind command", "command typeset c=(1 2)", true},
		{"behind command twice", "command command typeset c=(1 2)", true},
		{"a quoted command", "'command' typeset c=(1 2)", true},
		{"a quoted utility", "command 'typeset' c=(1 2)", true},
		{"a redirection between", "command >/dev/null typeset c=(1 2)", true},
		{"a letter before the operand", "command typeset -a x c=(1 2)", true},
		{"a second operand", "command typeset b=1 c=(1 2)", true},
		// The controls: what stands between is not `command`, or the word
		// after it is not a declaration utility.
		{"behind an option", "command -p typeset c=(1 2)", false},
		{"behind an end of options", "command -- typeset c=(1 2)", false},
		{"an expanded command", "$x typeset c=(1 2)", false},
		{"behind builtin", "builtin typeset c=(1 2)", false},
		{"no utility", "command echo c=(1 2)", false},
		{"command as the operand", "echo command c=(1 2)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := arrayOperandOf(t, tc.src, on); got != tc.on {
				t.Errorf("%q with the flag: array operand = %v, want %v", tc.src, got, tc.on)
			}
			// Without the flag nothing behind `command` is an array, and the
			// `(` is a parenthesis behind a word.
			if got, _ := arrayOperandOf(t, tc.src, off); got {
				t.Errorf("%q without the flag read an array operand", tc.src)
			}
		})
	}
	// And the flag does not take the reading away from the utility standing
	// first, which is the row every dialect already had.
	if got, _ := arrayOperandOf(t, "typeset c=(1 2)", on); !got {
		t.Error("`typeset c=(1 2)` lost its array operand under the flag")
	}
}
