// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestAnElementPrefixHandsAProgramNothing pins this shell's answer to
// Semantics.SubscriptedPrefixHandsAProgramItsArray: an element write in front
// of a program hands the child nothing for the array, where ksh93 hands it the
// array's name. Measured 2026-12-25 on zsh 5.9.3, `-c` (#7669).
func TestAnElementPrefixHandsAProgramNothing(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"an array", `b=(x y z); b[1]=Z /usr/bin/printenv b; echo $?`, "1\n"},
		{"a table", `typeset -A h; h[k]=v; h[k]=Z /usr/bin/printenv h; echo $?`, "1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runZshOnPath(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
