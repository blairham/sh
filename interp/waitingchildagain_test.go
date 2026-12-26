// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
)

// Semantics.WaitingChildConditionArrivingAgainRunsOnce: a `CHLD` handler for
// several children that ended while the condition was already waiting
// (#7242).
func waitingChildRun(t *testing.T, a Answer, src string) (string, int) {
	t.Helper()
	return run(t, "trap 'echo C' CHLD\n"+src, func(r *Runner) {
		s := *r.Semantics
		s.ChildConditionCountsEveryReapedChild = Yes
		s.WaitingChildConditionArrivingAgainRunsOnce = a
		r.Semantics = &s
	})
}

// The pair that holds the children fixed: two of them, one external program
// each. What moves the answer is only whether both ended before the handler
// had a turn — inside one pipeline they did, on two lines they did not.
func TestAChildConditionArrivingAgainWhileItWaitsRunsAsTheDialectSays(t *testing.T) {
	for _, tc := range []struct {
		name, src   string
		once, every string
	}{
		{
			"two children of one pipeline",
			"/bin/echo x | /bin/cat >/dev/null\necho after\n",
			"C\nafter\n", "C\nC\nafter\n",
		},
		{
			"three children of one pipeline",
			"/bin/echo x | /bin/cat | /bin/cat >/dev/null\necho after\n",
			"C\nafter\n", "C\nC\nC\nafter\n",
		},
		{
			"a turn between",
			"/bin/echo x >/dev/null\n/bin/echo y >/dev/null\necho after\n",
			"C\nC\nafter\n", "C\nC\nafter\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, a := range []struct {
				answer Answer
				want   string
			}{{Yes, tc.once}, {No, tc.every}} {
				if out, st := waitingChildRun(t, a.answer, tc.src); out != a.want || st != 0 {
					t.Errorf("%v: got %q, status %d; want %q, 0", a.answer, out, st, a.want)
				}
			}
		})
	}
}

// The two axes are separate: a `CHLD` folded does not fold a repeated
// signal, and a repeated signal folded does not fold `CHLD`.
func TestTheChildConditionAndOtherSignalsFoldApart(t *testing.T) {
	src := "trap 'echo U' USR1\n( kill -USR1 $$; kill -USR1 $$ )\necho after\n"
	for _, tc := range []struct {
		signals, child Answer
		want           string
	}{
		{No, Yes, "U\nU\nafter\n"},
		{Yes, No, "U\nafter\n"},
	} {
		out, _ := run(t, src, func(r *Runner) {
			s := *r.Semantics
			s.WaitingSignalArrivingAgainRunsOnce = tc.signals
			s.WaitingChildConditionArrivingAgainRunsOnce = tc.child
			r.Semantics = &s
		})
		if out != tc.want {
			t.Errorf("signals %v, child %v: got %q, want %q", tc.signals, tc.child, out, tc.want)
		}
	}
	out, _ := run(t, "trap 'echo C' CHLD\n/bin/echo x | /bin/cat >/dev/null\necho after\n", func(r *Runner) {
		s := *r.Semantics
		s.WaitingSignalArrivingAgainRunsOnce = Yes
		s.WaitingChildConditionArrivingAgainRunsOnce = No
		r.Semantics = &s
	})
	if out != "C\nC\nafter\n" {
		t.Errorf("signals folded, child not: got %q, want both children's runs", out)
	}
}

// Unanswered, the axis is refused by name where a handled `CHLD` waits twice,
// and asked nowhere else.
func TestAnUnansweredChildConditionArrivingAgainIsAskedOnlyWhereItWaitsTwice(t *testing.T) {
	out, _ := waitingChildRun(t, Unspecified, "/bin/echo x | /bin/cat >/dev/null\necho after\n")
	if !strings.Contains(out, "children that ended while it was waiting") {
		t.Errorf("got %q; want the axis refused by name", out)
	}
	out, st := waitingChildRun(t, Unspecified, "/bin/echo x >/dev/null\necho after\n")
	if out != "C\nafter\n" || st != 0 {
		t.Errorf("one child: got %q, status %d; want C after, 0", out, st)
	}
}
