// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A `( … )` that is the last thing the shell runs is the shell itself, so
// `$sysparams[pid]` is `$$` there; one that anything follows is a fork with
// a process of its own (#7307). Measured 2026-12-01 against zsh 5.9.2 under
// `-f -c`, every row.
func TestTailParenthesesAreTheShellsOwnProcess(t *testing.T) {
	const same = `print same=$(( sysparams[pid] == $$ ))`
	for _, c := range []struct{ name, src, want string }{
		{"the last command", `( ` + same + ` )`, "same=1\n"},
		{"nested", `( ( ` + same + ` ) )`, "same=1\n"},
		{"after &&", `true && ( ` + same + ` )`, "same=1\n"},
		{"in braces", `{ ( ` + same + ` ) }`, "same=1\n"},
		// The controls: something follows, a function call, an EXIT trap,
		// and a pipe inside, each of which leaves a fork.
		{"followed", `( ` + same + ` ); :`, "same=0\n"},
		{"in a function", `f() { ( ` + same + ` ) }; f`, "same=0\n"},
		{"with an EXIT trap", `trap : EXIT; ( ` + same + ` )`, "same=0\n"},
		{"a pipe inside", `( ` + same + ` | /bin/cat )`, "same=0\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Through the `-c` route: the last command of a command string
			// is what the shell does not fork. See runZshC.
			if out := runZshC("zmodload zsh/system; " + c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
