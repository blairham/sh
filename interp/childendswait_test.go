// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strconv"
	"strings"
	"syscall"
	"testing"

	. "github.com/blairham/sh/interp"
)

// Semantics.ChildConditionEndsAWait: whether a trapped `CHLD` that arrives
// while `wait` waits ends it (#7714).
func childEndsWaitRun(t *testing.T, e ChildConditionWaitEnding, src string) (string, int) {
	t.Helper()
	return run(t, "trap 'echo C' CHLD\n"+src, func(r *Runner) {
		s := *r.Semantics
		s.ChildConditionCountsEveryReapedChild = Yes
		s.WaitingChildConditionArrivingAgainRunsOnce = No
		s.WaitForAJobFailsWhenInterrupted = No
		s.ChildConditionEndsAWait = e
		r.Semantics = &s
	})
}

// The pair that holds the arrival fixed — the first of two children ending —
// and changes only which job the wait is on. The rule dash keeps is keyed on
// whether that job is still running, and ash's on the arrival alone.
func TestATrappedChildConditionEndsAWaitAsTheDialectSays(t *testing.T) {
	// 128 plus SIGCHLD's own number: 148 on darwin, 145 on linux.
	cut := strconv.Itoa(128 + int(syscall.SIGCHLD))
	const two = "/bin/sleep 0.1 & p=$!\n/bin/sleep 1 & q=$!\n"
	for _, tc := range []struct {
		name, src             string
		never, running, every string
	}{
		{
			"the wait on the job still running",
			two + "wait $q; echo $?\nwait; echo $?\n",
			"C\nC\n0\n0\n", "C\n" + cut + "\nC\n0\n", "C\n" + cut + "\nC\n" + cut + "\n",
		},
		{
			"the wait on the job that ended",
			two + "wait $p; echo $?\nwait; echo $?\n",
			"C\n0\nC\n0\n", "C\n0\nC\n0\n", "C\n" + cut + "\nC\n" + cut + "\n",
		},
		{
			"a bare wait",
			two + "wait; echo $?\nwait; echo $?\n",
			"C\nC\n0\n0\n", "C\n" + cut + "\nC\n0\n", "C\n" + cut + "\nC\n" + cut + "\n",
		},
		{
			"a child that ended before the wait",
			"/bin/echo x >/dev/null & p=$!\n/bin/sleep 0.3\nwait; echo $?\n",
			// Two runs: the background child and the foreground sleep.
			"C\nC\n0\n", "C\nC\n0\n", "C\nC\n0\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, a := range []struct {
				answer ChildConditionWaitEnding
				want   string
			}{
				{ChildConditionNeverEndsAWait, tc.never},
				{ChildConditionEndsAWaitForAJobStillRunning, tc.running},
				{ChildConditionAlwaysEndsAWait, tc.every},
			} {
				if out, st := childEndsWaitRun(t, a.answer, tc.src); out != a.want || st != 0 {
					t.Errorf("%v: got %q, status %d; want %q, 0", a.answer, out, st, a.want)
				}
			}
		})
	}
}

// A wait cut short leaves the job it was on in the table, so the status of
// the child whose own ending cut it short is still there for the next one.
func TestAWaitCutShortByAChildsEndingLeavesItsStatus(t *testing.T) {
	cut := strconv.Itoa(128 + int(syscall.SIGCHLD))
	out, st := childEndsWaitRun(t, ChildConditionAlwaysEndsAWait,
		"/bin/sh -c 'sleep 0.1; exit 3' & p=$!\nwait $p; echo $?\nwait $p; echo $?\n")
	if want := "C\n" + cut + "\n3\n"; out != want || st != 0 {
		t.Errorf("got %q, status %d; want %q, 0", out, st, want)
	}
}

// Unanswered, the axis is refused by name where a handled `CHLD` arrives
// during a wait, and asked nowhere else.
func TestAnUnansweredChildConditionEndingAWaitIsAskedOnlyWhereOneArrives(t *testing.T) {
	out, _ := childEndsWaitRun(t, ChildConditionWaitEndingUnspecified, "/bin/sleep 0.1 &\nwait\necho after\n")
	if !strings.Contains(out, "arrives during a `wait`") {
		t.Errorf("got %q; want the axis refused by name", out)
	}
	out, st := childEndsWaitRun(t, ChildConditionWaitEndingUnspecified,
		"/bin/echo x >/dev/null &\n/bin/sleep 0.3\nwait; echo $?\n")
	if out != "C\nC\n0\n" || st != 0 {
		t.Errorf("no arrival during the wait: got %q, status %d; want C C 0, 0", out, st)
	}
}
