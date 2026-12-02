// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// **The shell's own `kill $$`, written as the negated command itself, is
// answered after the `!`** (#7377). Measured 2026-12-02 under `-c` against
// bash 5.3.20 and 3.2.57, each in a process group of its own; every row is
// what both wrote unless it says otherwise. Only `kill` as the sole command: a body around it — a
// function, an `eval`, a brace group, a pipeline of two — is answered inside
// it, before the `!`, which the control rows hold.
func TestTheNegatedSelfKillIsAnsweredAfterTheNegation(t *testing.T) {
	const trap = `trap 'echo U $?' USR1; `
	for _, c := range []struct{ name, src, want string }{
		{"after a success", trap + `true; ! kill -USR1 $$; echo b$?`, "U 1\nb1\n"},
		{"before an or-list goes on", trap + `true; ! kill -USR1 $$ || echo o$?`, "U 1\no1\n"},
		{"as a loop condition", trap + `true; while ! kill -USR1 $$; do echo w; break; done; echo d$?`, "U 1\nd0\n"},
		// A handler that signals the shell again answers that one inside
		// itself, not after it (bash 5.3.20; 3.2.57 loops on this one).
		{"a handler's own kill", `trap 'echo V $?' USR2; trap 'echo U $?; kill -USR2 $$; echo after' USR1; ` +
			`true; ! kill -USR1 $$; echo b$?`, "U 1\nV 0\nafter\nb1\n"},
		{"in an and-list", trap + `false; ! kill -USR1 $$ && echo a$?`, "U 1\n"},
		{"inside a function body", trap + `f() { ! kill -USR1 $$; echo i$?; }; true; f; echo b$?`, "U 1\ni1\nb0\n"},
		{"with a redirection", trap + `true; ! kill -USR1 $$ 2>/dev/null; echo b$?`, "U 1\nb1\n"},
		{"control: a function call", trap + `f() { kill -USR1 $$; }; true; ! f; echo b$?`, "U 0\nb1\n"},
		{"control: eval", trap + `true; ! eval 'kill -USR1 $$'; echo b$?`, "U 0\nb1\n"},
		{"control: a brace group", trap + `true; ! { kill -USR1 $$; }; echo b$?`, "U 0\nb1\n"},
		{"control: a pipeline of two", trap + `true; ! kill -USR1 $$ | true; echo b$?`, "U 0\nb1\n"},
		{"control: not negated", trap + `false; kill -USR1 $$; echo b$?`, "U 0\nb0\n"},
	} {
		if got, _ := runBashCommandString(t, c.src); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
