// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strings"
	"testing"
	"time"
)

// A command substitution's value is read until no background job the body
// started still holds its output, so what the job writes after the body has
// ended is part of the value (#7425). Every reference in the panel agrees on
// each row; see substholders.go for the timings.
func TestASubstitutionWaitsForTheJobsHoldingItsOutput(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"on standard output",
			`x=$( (sleep .2; echo late) & echo early ); echo "[$x]"`,
			"[early\nlate]",
		},
		{
			"through a saved copy",
			`x=$( exec 3>&1; (sleep .2; echo held >&3) >/dev/null & echo e ); echo "[$x]"`,
			"[e\nheld]",
		},
		{
			"through a joined standard error",
			`x=$( (sleep .2; echo err >&2) 2>&1 >/dev/null & echo e ); echo "[$x]"`,
			"[e\nerr]",
		},
		{
			"from a job inside a subshell",
			`x=$( ( (sleep .2; echo inner) & ); echo e ); echo "[$x]"`,
			"[e\ninner]",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := run(t, tc.src, nil)
			if !strings.Contains(out, tc.want) {
				t.Errorf("%s\ngot  %q\nwant it to hold %q", tc.src, out, tc.want)
			}
		})
	}
}

// The other half: a job whose descriptors no longer reach the output holds
// nothing, so the value is read as the body ends. A program a job became
// with its streams redirected away, and a job whose own streams were.
// Bounded by time because the value is the same either way; what is wrong
// is waiting for a job nothing of the value is coming from.
func TestASubstitutionDoesNotWaitForAJobThatLetGo(t *testing.T) {
	for _, src := range []string{
		`x=$( sleep 3 >/dev/null & echo e ); echo "[$x]"`,
		`x=$( (sleep 3 &) >/dev/null; echo e ); echo "[$x]"`,
		`x=$( exec 3>&1; sleep 3 >/dev/null 3>&- & echo e ); echo "[$x]"`,
	} {
		t.Run(src, func(t *testing.T) {
			start := time.Now()
			out, _ := runLeavingJobsRunning(t, src, nil)
			if !strings.Contains(out, "[e]") {
				t.Fatalf("%s\ngot %q, want [e]", src, out)
			}
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("%s took %v: the value waited for a job holding none of it", src, took)
			}
		})
	}
}
