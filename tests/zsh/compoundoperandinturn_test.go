// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// zsh has no compound operand, and its array-literal operands keep their own
// order: expanded in turn, and stored by the utility after the operand behind
// them has read the name. Measured 2026-12-28 on 5.9.3 from `-c`, five runs
// each: the control for ksh93's compound performed at its turn (#8074). See
// interp/compoundoperandinturn.go.
func TestAnArrayLiteralOperandKeepsItsOrder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		{"a literal first", `typeset a=($(echo S1 >&2)) x=$(echo S2 >&2)`, "S1\nS2\n"},
		{"a scalar first", `typeset x=$(echo S2 >&2) a=($(echo S1 >&2))`, "S2\nS1\n"},
		{"read behind it", `typeset a=(1 2) y=${a[1]}${a[2]}; echo "y=$y"`, "y=\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, _ := runZsh(t, t.TempDir(), c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
