// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blairham/sh/dialect/zsh"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// An assignment to SECONDS restarts the clock at the assigned value, and a
// local's assignment is a clock of its own that leaves the caller's running
// (#7776). Measured 2026-12-26 on zsh 5.9.3 under `-f`, after `sleep 0.3`:
//
//	SECONDS=0; sleep 0.1; $SECONDS                        0.108 (-F 3)
//	SECONDS=5; $SECONDS                                   5.000 (-F 3)
//	f() { typeset -F 3 SECONDS=0; sleep 0.1; $SECONDS }   0.109
//	the caller's $SECONDS after f returns                 0.417
//
// where this counted the assigned value on top of the whole time since the
// shell started — 0.418, 5.418, and inside f the same as outside — so zi's
// per-plugin load times came out as running totals.
//
// The runner is started a hundred seconds in the past through its Clock, so
// the uptime an unrestarted clock would add is far larger than anything the
// script itself can take, and no row waits on a timer.
func TestAnAssignmentToSecondsRestartsTheClock(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"typeset -F 3 SECONDS=0; print ${SECONDS%.*}\n", "0\n"},
		{"SECONDS=5; print $SECONDS\n", "5\n"},
		{"typeset -F 3 SECONDS; SECONDS=5; print ${SECONDS%.*}\n", "5\n"},
		// The local's clock is its own, and the caller's goes on counting
		// from its own assignment after the return rather than from the
		// local's.
		{"SECONDS=7; f() { typeset -F 3 SECONDS=0; print ${SECONDS%.*}; }; f; print $SECONDS\n", "0\n7\n"},
		{"SECONDS=7; f() { local SECONDS=0; print $SECONDS; }; f; print $SECONDS\n", "0\n7\n"},
		// Control: a shell nobody has assigned SECONDS in reads the whole
		// uptime, which is what proves the hundred seconds took.
		{"print $SECONDS\n", "100\n"},
		{"f() { typeset -F 3 SECONDS=0; }; f; print $SECONDS\n", "100\n"},
	} {
		if got := runZshStartedEarlier(t, 100*time.Second, c.src); got != c.want {
			t.Errorf("%q: wrote %q, want %q", c.src, got, c.want)
		}
	}
}

// startedAgo is a stopped clock that started ago before it stopped: the
// first read, which is the one Run takes as the runner's start, is one
// moment, and every read after it is that moment plus ago. So `SECONDS` reads
// exactly ago, or exactly what was assigned, however long the script takes
// on a loaded machine (#8067).
func startedAgo(ago time.Duration) func() time.Time {
	start := time.Date(2026, time.December, 28, 12, 0, 0, 0, time.UTC)
	var read atomic.Bool
	return func() time.Time {
		if read.CompareAndSwap(false, true) {
			return start
		}
		return start.Add(ago)
	}
}

// runZshStartedEarlier runs src in a zsh runner whose clock says it started
// ago before now, and stands still after that.
func runZshStartedEarlier(t *testing.T, ago time.Duration, src string) string {
	t.Helper()
	f, err := syntax.Parse(src, zsh.Dialect())
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	var o, e bytes.Buffer
	sem, diag := zsh.Semantics(), zsh.Diagnostics()
	dir := t.TempDir()
	r := (&interp.Runner{
		Stdout: &o, Stderr: &e, Semantics: &sem, Diagnostics: &diag,
		Dir: dir, Name: "zsh",
		Dialect: presetDialect(), Route: interp.RouteScriptFile,
		Clock: startedAgo(ago),
	}).SeedVars(map[string]string{"PATH": dir})
	zsh.Apply(r)
	if _, err := r.Run(context.Background(), f); err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	if e.Len() != 0 {
		t.Errorf("%q: stderr %q", src, e.String())
	}
	return o.String()
}
