// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package bash_test

import (
	"bytes"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blairham/sh/driver"
)

// A background job a signal ends from inside gets one notice, naming what the
// shell that saw it die ran (#7387).
//
// Measured 2026-11-04 under `-c`, the shell in a process group of its own,
// against GNU bash 5.3.20(1)-release at /opt/homebrew/bin/bash:
//
//	( kill -USR1 $BASHPID; echo after ) & wait $!; echo st=$?
//	        bash: line 1: PID User defined signal 1: 30  ( kill -USR1 $BASHPID; echo after )
//	        st=158
//	( kill -TERM $BASHPID; echo after ) & wait $!; echo st=$?
//	        st=143, and no notice at all
//	( p=$BASHPID; ( kill -USR1 $p ); echo after ) & wait $!     the same, naming the job
//	( kill -USR1 $BASHPID; echo after ) & wait                  the same, at st=0
//	( kill -USR1 $BASHPID ) & /bin/sleep 0.2; wait              nothing: reaped before
//	{ ( kill -USR1 $BASHPID; echo after ); echo grp=$?; } & wait $!
//	        the notice names the parentheses, grp=158, st=0
//	f() { ( kill -USR1 $BASHPID ); echo f=$?; }; f & wait $!
//	        the notice names `( kill -USR1 $BASHPID )`, f=158, st=0
//
// This shell wrote two notices for the first: one from the parentheses
// themselves, which named the prelude's `popd` function written out whole,
// and the job's own. The TERM row wrote the first of those alone. The last two
// named `popd` and `f () { … }`: the copy a job runs in recorded nothing it ran,
// and kept whatever the shell that started it had run last.
//
// Run through the front end, because the prelude it installs is what the
// stale record held. The words for the signal are the host's — SIGUSR1 is 10
// on Linux and 30 here — so only their shape is asserted, as in
// subshellkillednotice_unix_test.go.
func TestAJobKilledFromInsideGetsOneNoticeNamingWhatRan(t *testing.T) {
	usr1 := strconv.Itoa(128 + int(syscall.SIGUSR1))
	for _, tc := range []struct{ name, src, command, stdout string }{
		{
			"its own kill",
			`( kill -USR1 $BASHPID; echo after ) & wait $!; echo st=$?`,
			`( kill -USR1 $BASHPID; echo after )`, "st=" + usr1 + "\n",
		},
		{
			"a copy's kill",
			`( p=$BASHPID; ( kill -USR1 $p ); echo after ) & wait $!; echo st=$?`,
			`( p=$BASHPID; ( kill -USR1 $p ); echo after )`, "st=" + usr1 + "\n",
		},
		{
			"a bare wait that reaps it",
			`( kill -USR1 $BASHPID; echo after ) & wait; echo st=$?`,
			`( kill -USR1 $BASHPID; echo after )`, "st=0\n",
		},
		{
			"parentheses a group job runs",
			`{ ( kill -USR1 $BASHPID; echo after ); echo grp=$?; } & wait $!; echo st=$?`,
			`( kill -USR1 $BASHPID; echo after )`, "grp=" + usr1 + "\nst=0\n",
		},
		{
			"parentheses a function job runs",
			`f() { ( kill -USR1 $BASHPID ); echo f=$?; }; f & wait $!; echo st=$?`,
			`( kill -USR1 $BASHPID )`, "f=" + usr1 + "\nst=0\n",
		},
		// A body that *ends* with the parentheses exits with their 128+N as a
		// status, and the job is not a death of its own: one notice, the
		// body's, and not a second for the job (#7417).
		{
			"parentheses ending a group job",
			`{ ( kill -USR1 $BASHPID; echo a ); } & wait $!; echo st=$?`,
			`( kill -USR1 $BASHPID; echo a )`, "st=" + usr1 + "\n",
		},
		{
			"parentheses ending a group job, a bare wait",
			`{ ( kill -USR1 $BASHPID ); } & wait; echo st=$?`,
			`( kill -USR1 $BASHPID )`, "st=0\n",
		},
		{
			"parentheses on the left of an and-or job",
			`( kill -USR1 $BASHPID; echo a ) && echo b & wait $!; echo st=$?`,
			`( kill -USR1 $BASHPID; echo a )`, "st=" + usr1 + "\n",
		},
		{
			"parentheses ending a function job",
			`f() { ( kill -USR1 $BASHPID ); }; f & wait $!; echo st=$?`,
			`( kill -USR1 $BASHPID )`, "st=" + usr1 + "\n",
		},
		// And the two shapes beside them that are still the job's death: the
		// body killed by the copy it ran last, and a program a function job
		// ends with, which bash execs, so the notice is the job's.
		{
			"a body its last parentheses kill",
			`{ p=$BASHPID; ( kill -USR1 $p ); } & wait $!; echo st=$?`,
			`{ p=$BASHPID; ( kill -USR1 $p ); }`, "st=" + usr1 + "\n",
		},
		{
			"a program ending a function job",
			`f() { /bin/sh -c 'kill -USR1 $$'; }; f & wait $!; echo st=$?`,
			`f`, "st=" + usr1 + "\n",
		},
		// A program the body ran as a child, where the fork would not have
		// exec'd it, is a foreground program's death: its own notice, as it
		// ends, and nothing from the job (#7430). Measured 2026-11-30 against
		// GNU bash 5.3.20; dash and ksh93 write their own notice on the first
		// two as well.
		{
			"a program a group job runs before more",
			`{ /bin/sh -c 'kill -USR1 $$'; echo x; } & wait $!; echo st=$?`,
			`/bin/sh -c 'kill -USR1 $$'`, "x\nst=0\n",
		},
		{
			"a program a function job runs before more",
			`f() { /bin/sh -c 'kill -USR1 $$'; echo y; }; f & wait $!; echo st=$?`,
			`/bin/sh -c 'kill -USR1 $$'`, "y\nst=0\n",
		},
		{
			"a program on the left of an and-or job",
			`/bin/sh -c 'kill -USR1 $$' && : & wait $!; echo st=$?`,
			`/bin/sh -c 'kill -USR1 $$'`, "st=" + usr1 + "\n",
		},
		{
			"a program parentheses in a job run before more",
			`( /bin/sh -c 'kill -USR1 $$'; echo x ) & wait $!; echo st=$?`,
			`/bin/sh -c 'kill -USR1 $$'`, "x\nst=0\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errs := runBashCWithin(t, tc.src)
			if out != tc.stdout {
				t.Errorf("stdout = %q, want %q", out, tc.stdout)
			}
			if n := strings.Count(errs, "\n"); n != 1 {
				t.Fatalf("stderr = %q, want one notice and not %d lines", errs, n)
			}
			line := killedNoticeLine(t, errs, tc.command)
			if !strings.HasPrefix(line, "bash: line 1: ") {
				t.Errorf("the notice is %q, want the located form", line)
			}
		})
	}
}

// And the two rows that write nothing: a TERM, which this dialect's `wait`
// keeps quiet, and a job the shell had collected at a reap before the bare
// `wait` came to it.
func TestAJobKilledFromInsideIsQuietWhereTheReferenceIs(t *testing.T) {
	term := strconv.Itoa(128 + int(syscall.SIGTERM))
	for _, tc := range []struct{ name, src, stdout string }{
		{"terminate", `( kill -TERM $BASHPID; echo after ) & wait $!; echo st=$?`, "st=" + term + "\n"},
		{"reaped before the wait", `( kill -USR1 $BASHPID ) & /bin/sleep 0.2; wait; echo st=$?`, "st=0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errs := runBashCWithin(t, tc.src)
			if out != tc.stdout || errs != "" {
				t.Errorf("stdout %q, stderr %q; want %q and nothing", out, errs, tc.stdout)
			}
		})
	}
}

// runBashCWithin runs src as `bash -c` through the front end, prelude and
// all, and fails the test if it has not finished within a generous bound.
func runBashCWithin(t *testing.T, src string) (stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	sh := bashShell(&out, &errs)
	sh.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		driver.MainArgs(sh, []string{"bash", "-c", src})
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: still running after 20s", src)
	}
	return out.String(), errs.String()
}
