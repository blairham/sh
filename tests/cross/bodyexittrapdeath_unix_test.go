// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import "testing"

// A background body killed by TERM while it waits for a program runs its own
// EXIT trap before `wait` answers, in the dialects that run one on a death,
// and runs none in the rest (#7566).
//
// Measured 2026-12-25 under `-c`, each shell in a process group of its own,
// TERM sent to `$!` once the program had opened the fifo: bash 5.3.20, bash
// 3.2.57 and ksh93u+ write h before the status, zsh 5.9.3 and dash write no
// h. See interp/exittrapinabody.go.
func TestAKilledBodyRunsItsExitTrapWhereTheDialectDoes(t *testing.T) {
	const wait = `/bin/sh -c 'echo r > @fifo@; exec /bin/sleep 2'`
	const then = ` read x < @fifo@; kill -TERM $!; wait $!; echo st=$?`
	for _, c := range []struct {
		dialect, name, script, out string
	}{
		{"bash", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "h\nst=143\n"},
		{"bash", "parentheses", `( trap 'echo h' EXIT; ` + wait + ` ) &` + then, "h\nst=143\n"},
		// The trap's own program is waited for: the death is set aside
		// while the trap runs.
		{
			"bash", "a program in the trap",
			`{ trap '/bin/sleep 0.1; echo h $?' EXIT; ` + wait + `; } &` + then, "h 0\nst=143\n",
		},
		{"ksh", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "h\nst=271\n"},
		{"zsh", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "st=143\n"},
		{"dash", "braces", `{ trap 'echo h' EXIT; ` + wait + `; echo after; } &` + then, "st=143\n"},
	} {
		t.Run(c.dialect+"/"+c.name, func(t *testing.T) {
			_, out, _ := runInAGroup(t, c.dialect, withAFifo(t, c.script))
			if out != c.out {
				t.Errorf("wrote %q, want %q", out, c.out)
			}
		})
	}
}
