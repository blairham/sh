// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A word behind `command --` is the command, even one spelled like an option
// `command` takes for itself. Measured 2026-12-01 on zsh 5.9.2 under `-f -c`
// and `env -i PATH=/usr/bin:/bin` (#7122).
func TestAWordBehindCommandsDoubleDashIsTheCommand(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"command -- -p; echo st=$?", "zsh:1: command not found: -p\nst=127\n"},
		{"command -p -- -p; echo st=$?", "zsh:1: command not found: -p\nst=127\n"},
		{"command -- --; echo st=$?", "zsh:1: command not found: --\nst=127\n"},
		{"set -x; command -- -p", "+zsh:1> -p\nzsh:1: command not found: -p\n"},
		// Nothing behind the options is still nothing to run.
		{"command -p --; echo st=$?", "st=0\n"},
		{"command --; echo st=$?", "st=0\n"},
	} {
		if out, _ := runZshOnPath(t, t.TempDir(), c.src); out != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.src, out, c.want)
		}
	}
}
