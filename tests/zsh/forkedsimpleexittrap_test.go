// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// **A forked element or `&` job that is one simple command runs no EXIT trap
// set inside it** (#7355). Measured 2026-12-02 on zsh 5.9.2 under `-f -c`,
// the shell in a process group of its own; every row below is zsh's output.
// Keyed on the body's shape, so the compound rows are the controls, and the
// last element is one too, because it runs in the shell rather than forked.
func TestAForkedSimpleCommandSkipsItsExitTrap(t *testing.T) {
	const body = `eval 'trap "echo X" EXIT; echo in'`
	for _, c := range []struct{ name, src, want string }{
		{"a pipeline element", body + ` | /bin/cat; echo out`, "in\nout\n"},
		{"a background job", body + ` & wait; echo out`, "in\nout\n"},
		{"negated", `! ` + body + ` | /bin/cat`, "in\n"},
		{"with a prefix assignment", `x=1 ` + body + ` | /bin/cat`, "in\n"},
		{"a middle element", `/bin/cat </dev/null | ` + body + ` | /bin/cat`, "in\n"},
		{"a background pipeline's last element", `{ /bin/cat; } </dev/null | ` + body + ` & wait; echo out`, "in\nout\n"},
		{"control: a background brace group", `{ ` + body + `; } & wait; echo out`, "in\nX\nout\n"},
		{"control: a brace group", `{ trap 'echo X' EXIT; echo in; } | /bin/cat`, "in\nX\n"},
		{"control: an if", `if true; then ` + body + `; fi | /bin/cat`, "in\nX\n"},
		{"control: parentheses", `( ` + body + ` ) | /bin/cat`, "in\nX\n"},
		{"control: the last element", `/bin/cat </dev/null | ` + body + `; echo out`, "in\nout\nX\n"},
		{"control: exit runs it", `eval 'trap "echo X" EXIT; exit 3' | /bin/cat`, "X\n"},
	} {
		if got := runZshC(c.src); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
