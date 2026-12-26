// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package bash_test

import (
	"regexp"
	"testing"
)

// aPid is a process id in a diagnostic, which differs from run to run.
var aPid = regexp.MustCompile(`\b[0-9]{3,} `)

// **A bare `wait` keeps the job `$!` names, if it had already ended, and lets
// every other job go in silence, in bash** — see
// interp.Semantics.BareWaitKeepsTheLastJobThatEndedBeforeIt (#7679). `$!`
// decides, not whether the job had ended: each pair below holds one of the
// two fixed and moves the other.
//
// A job has ended before the `wait` once `kill -0` finds it gone, and the
// `/usr/bin/true` after that is the foreground reap that lets the shell
// notice. Polled rather than awaited on a fifo, whose writer opening and
// dying at once can be missed by a reader on darwin, which then waits forever
// (#7717). Measured 2026-12-26 under `-c` on GNU bash 5.3.20 with these very
// scripts; /bin/bash 3.2.57 and zsh 5.9.3 list nothing on any row. Before
// this change, this shell listed nothing either.
func TestABareWaitKeepsTheLastJob(t *testing.T) {
	const job = `/bin/sh -c 'exit 3'`
	const ended = ` & until ! kill -0 $! 2>/dev/null; do :; done; /usr/bin/true; `
	const row = "[1]+  Exit 3                     " + job + "\n"
	cases := []struct {
		name, src, want string
	}{
		// $! names the job, and the job had ended: it is listed, or a `wait`
		// naming it afterwards answers its status.
		{"the last job, ended", job + ended + `wait; jobs`, row},
		{"the last job, waited", job + ended + `wait; wait %1; echo "st=$?"`, "st=3\n"},
		// The same job ended the same way, and `$!` names a later one that
		// was running: nothing is kept.
		{"not the last job", job + ended + `/bin/sleep 1 & wait; jobs; echo end`, "end\n"},
		// `$!` names the job in both, and it is the only one: the same job
		// still running when the wait began is reaped by it and not kept.
		{"the last job, running", `/bin/sleep 1 & wait; jobs; echo end`, "end\n"},
		// Two jobs that had both ended: only the second, `$!`, is kept, and
		// the first is not even a `wait` by pid's any more.
		{
			"two ended", job + ended + `p=$!; /bin/sh -c 'exit 4'` + ended +
				`wait; jobs; wait $p; echo "first=$?"`,
			"[2]+  Exit 4                     /bin/sh -c 'exit 4'\n" +
				"bash: line 1: wait: pid N is not a child of this shell\nfirst=127\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, st := runBash(t, t.TempDir(), c.src)
			out = aPid.ReplaceAllString(out, "N ")
			if out != c.want || st != 0 {
				t.Errorf("got %q (status %d), want %q", out, st, c.want)
			}
		})
	}
}
