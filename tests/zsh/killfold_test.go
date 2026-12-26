// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestOneKillNamingAJobTwiceSendsItOnce: a `kill` that names one background
// job twice runs the job's handler once, however the two operands spell it.
// The job is a process in a real shell, and one `kill` sends both copies
// before that process runs again, so the second copy finds the first still
// pending and is merged with it (#7243). Two `kill`s, each sending one copy,
// still run the handler twice here.
//
// Measured 2026-12-25 on zsh 5.9.3 with this script, five runs a row. Every
// row in the first group printed `T` once, and bash 5.3, ksh93u+ and dash did
// the same for the `$!` row:
//
//	mkfifo r g; { trap 'echo T' USR1; echo ready >r; /bin/cat g; echo jobend; } &
//	read x <r; KILL; echo go >g; wait; echo after
//
// The job says when its trap is set and then waits on the second fifo, so
// nothing here depends on a timer.
func TestOneKillNamingAJobTwiceSendsItOnce(t *testing.T) {
	const job = `/usr/bin/mkfifo r g; { trap 'echo T' USR1; echo ready >r; /bin/cat g; echo jobend; } & read x <r; `
	const after = `; echo go >g; wait; echo after`
	for _, tc := range []struct{ name, kill, want string }{
		{"the pid twice", `kill -USR1 $! $!`, "go\nT\njobend\nafter\n"},
		{"the job twice", `kill -USR1 %1 %1`, "go\nT\njobend\nafter\n"},
		{"the pid and the job", `kill -USR1 $! %1`, "go\nT\njobend\nafter\n"},
		{"three times", `kill -USR1 $! $! %1`, "go\nT\njobend\nafter\n"},
		// The control: one copy per `kill` is a copy each.
		{"two kills", `kill -USR1 $!; kill -USR1 $!`, "go\nT\nT\njobend\nafter\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := runZsh(t, t.TempDir(), job+tc.kill+after)
			if out != tc.want {
				t.Errorf("got %q, want %q", out, tc.want)
			}
		})
	}
}
