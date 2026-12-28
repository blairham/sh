// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A `function` body's own unaimed reference, named like a global, is refused
// any aim at something of the call's own — the reference itself, a local, or a
// name that is nowhere yet — and the refusal ends the call and not the script.
// Measured 2026-12-27 against ksh93u+ 2012-08-01 (`/bin/ksh`) from script
// files, five runs a row, every run identical. This shell took every one of
// them at 0, the first reading the global through the reference (#7951).
//
// The minimal pair is the first two rows: the same body, with and without a
// global of the reference's name. The rows after them say what the target
// decides once there is one: a global target is taken and a local one is not.
// See interp.Semantics.GlobalNamedReferenceAimsOnlyOutward.
func TestAGlobalNamedReferenceIsRefusedALocalAim(t *testing.T) {
	t.Parallel()
	const refused = "p.sh[1]: f: line 1: x: global reference cannot refer to local variable\n"
	for _, c := range []struct{ name, src, want string }{
		{"the row: a new name", `x=5; function f { typeset -n x; x=nosuch; echo "in=$x"; }; f; echo st=$?`, refused + "st=1\n"},
		{"the pair: no global", `function f { typeset -n x; x=nosuch; echo "in=$x"; }; f; echo st=$?`, "in=\nst=0\n"},
		{"the issue's row: itself", `x=5; function f { typeset -n x; x=x; echo "in=$x"; }; f; echo st=$?`, refused + "st=1\n"},
		{"a local target", `x=5; function f { typeset y=3; typeset -n x; x=y; echo "in=$x"; }; f; echo st=$?`, refused + "st=1\n"},
		{"a global target", `x=5; y=7; function f { typeset -n x; x=y; echo "in=$x"; }; f; echo st=$?`, "in=7\nst=0\n"},
		{"the call ends, the script runs on", `x=5; function f { typeset -n x; x=x || echo failed; echo in; }; f; echo "st=$? x=$x"`, refused + "st=1 x=5\n"},
		{"a bare declaration is a global", `typeset x; function f { typeset -n x; x=nosuch; }; f; echo st=$?`, refused + "st=1\n"},
		{"a caller's local is not", `function f { typeset -n x; x=nosuch; echo in; }; function g { typeset x=1; f; }; g; echo st=$?`, "in\nst=0\n"},
		{"an append", `x=5; function f { typeset -n x; x+=nosuch; }; f; echo st=$?`, refused + "st=1\n"},
		{"a declaration's operand", `x=5; function f { typeset -n x; typeset x=nosuch; }; f; echo st=$?`, refused + "st=1\n"},
		{"through a chain", `x=5; function f { typeset -n x; typeset -n y=x; y=nosuch; }; f; echo st=$?`, refused + "st=1\n"},
		{"a loop aims by its own route", `x=5; function f { typeset -n x; for x in nosuch; do echo in; done; }; f; echo st=$?`, "in\nst=0\n"},
		{"a POSIX-form body makes no local", `y=7; f() { typeset -n x; x=y; echo "in=$x"; }; f; echo st=$?`, "in=7\nst=0\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
