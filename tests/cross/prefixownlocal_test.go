// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import "testing"

// Whether a prefix assignment to a function body's own local, in front of a
// builtin or a function, is kept: interp.Semantics.PrefixToTheCallsOwnLocalPersists
// (#7997). Measured 2026-12-28, five runs a row, every run identical: ksh93u+
// 2012-08-01 keeps it in a `function` body; bash 5.3.20, zsh 5.9.3, dash
// 0.5.12 and BusyBox ash 1.37.0 in the pinned alpine image give the local
// back, in either spelling of the function where the shell has both.
func TestAPrefixToAFunctionBodysOwnLocalIsKeptWhereTheShellsKeepIt(t *testing.T) {
	t.Parallel()
	const body = `local y=1; y=2 true; echo "y=$y"; y=3 g; echo "y=$y"; }; `
	const posix = `f() { ` + body + `g() { :; }; f`
	const keyword = `function f { ` + body + `function g { :; }; f`
	const back = "y=1\ny=1\n"
	for _, r := range []struct{ name, dialect, src, want string }{
		{"ksh", "ksh", `function f { typeset y=1; y=2 true; echo "y=$y"; y=3 g; echo "y=$y"; }; function g { :; }; f`, "y=2\ny=3\n"},
		{"bash", "bash", posix, back},
		{"bash, function", "bash", keyword, back},
		{"zsh", "zsh", posix, back},
		{"zsh, function", "zsh", keyword, back},
		{"dash", "dash", posix, back},
		{"ash", "ash", posix, back},
	} {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			if got := runToAFile(t, presets[r.dialect], r.src); got != r.want {
				t.Errorf("got %q, want %q", got, r.want)
			}
		})
	}
}
