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
//	mkfifo r; { trap 'echo T' USR1; /bin/sh -c 'exec 3>r; echo ready >&3;
//	  until [ -e g ] || ! kill -0 $PPID 2>/dev/null; do :; done; echo go'
//	  echo jobend; } &
//	read x <r; KILL; : >g; wait; echo after
//
// Re-measured 2026-12-26 in this shape, five runs a row: the first group
// printed `go T jobend after` every time. The control printed `T` once on
// nine of ten runs over two batches, since two `kill`s whose copies both arrive while the
// job waits are merged there too. bodyinbox.go leaves that merge unmodeled,
// so the control pins this shell's one copy per `kill`.
//
// The program the job waits on is what says the job is ready, so every copy
// arrives while the job is waiting on it, and the handler runs after `go`.
// The job used to say so itself and start `/bin/cat` afterward. A `kill` that
// landed between the two ran the handler at once, so `T` came out first
// (#7742). The program also holds `r` open on a descriptor rather than
// writing and closing it, and it waits on a file rather than on a second
// fifo. On darwin a reader blocked opening a fifo can miss a writer that
// opens and closes at once, and then waits forever (#7732). The loop also
// ends if the test process is gone, so a failed run leaves nothing spinning.
func TestOneKillNamingAJobTwiceSendsItOnce(t *testing.T) {
	const job = `/usr/bin/mkfifo r; { trap 'echo T' USR1; ` +
		`/bin/sh -c 'exec 3>r; echo ready >&3; until [ -e g ] || ! kill -0 $PPID 2>/dev/null; do :; done; echo go'; ` +
		`echo jobend; } & read x <r; `
	const after = `; : >g; wait; echo after`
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
