// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"bytes"
	"context"
	"syscall"
	"testing"

	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// A `( … )` that is the last command of a `-c` string, reached through a
// `function name { … }` call whose own trap table holds no EXIT trap, is where
// the shell ends: the caller's EXIT trap is never put back to run. A POSIX-form
// call, a table holding an EXIT trap, anything after the parentheses or the
// call, and a string that is not the last part all run it (#7764).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, five runs each under `-c`, `trap
// 'echo "bye $?"' EXIT` and the line. See keywordcalltail.go.
func TestATailCopyInAKeywordCallEndsTheShellInsideIt(t *testing.T) {
	const trap = `trap 'echo "bye $?"' EXIT; `
	for _, tc := range []struct {
		name, src string
		last      bool
		want      string
		status    int
		died      syscall.Signal
	}{
		{"a keyword call", "function g { (exit 3); }; g", true, "", 3, 0},
		{"a death in it", "function g { ! true; (kill -TERM $$); }; g", true, "", 143, syscall.SIGTERM},
		{"through a group", "function g { { (exit 3); }; }; g", true, "", 3, 0},
		{"a pipeline's last element", "function g { : | (exit 3); }; g", true, "", 3, 0},
		{"a call in an if", "function g { (exit 3); }; if :; then g; fi", true, "", 3, 0},
		{"a keyword call in one", "function g { (exit 3); }; function h { g; }; h", true, "", 3, 0},
		{"an ERR trap at the top", `function g { (exit 3); }; trap 'echo e' ERR; g`, true, "", 3, 0},
		{"a USR1 trap in the call", `function g { trap 'echo u' USR1; (exit 3); }; g`, true, "", 3, 0},
		// The call or its table changed.
		{"a POSIX-form call", "g() { (exit 3); }; g", true, "bye 3\n", 3, 0},
		{"through a POSIX-form call", "function g { (exit 3); }; h() { g; }; h", true, "bye 3\n", 3, 0},
		{"an ignored EXIT trap in the call", `function g { trap '' EXIT; (exit 3); }; g`, true, "bye 3\n", 3, 0},
		{"an EXIT trap in the call", `function g { trap 'echo g $?' EXIT; (exit 3); }; g`, true, "g 3\nbye 3\n", 3, 0},
		// The route to the end changed.
		{"not the last part", "function g { (exit 3); }; g", false, "bye 3\n", 3, 0},
		{"a command after the copy", "function g { (exit 3); :; }; g", true, "bye 0\n", 0, 0},
		{"a command after the call", "function g { (exit 3); }; g; echo after", true, "after\nbye 0\n", 0, 0},
		{"a negated call", "function g { (exit 3); }; ! g", true, "bye 0\n", 0, 0},
		{"a loop in the call", "function g { for i in 1; do (exit 3); done; }; g", true, "bye 3\n", 3, 0},
		{"a copy not last in its pipeline", "function g { (exit 3) | :; }; g", true, "bye 0\n", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sem := errActionDeathSem(Yes)
			sem.HangupIsAnOrderlyExit = No
			sem.SubshellRunsOnAfterSignalingTheShell = No
			sem.CopysSignalIsAnswered = CopysSignalInsideItsRedirections
			sem.FunctionLocalTraps = TrapsGoBackAtTheReturnOfAKeywordFunction
			sem.OwnDescriptors = LastPipelineElementsInputTakesANumber
			sem.LastPipelineElementInCurrentShell = No
			f, err := syntax.Parse(trap+tc.src, syntax.Core())
			if err != nil {
				t.Fatal(err)
			}
			var o, e bytes.Buffer
			var died syscall.Signal
			r := newTestRunner(t, &Runner{
				Stdout: &o, Stderr: &e, Semantics: &sem, Name: "testsh",
				DieBySignal: func(s syscall.Signal) error { died = s; return nil },
			})
			r.ListenForFatalSignals = func() {}
			r.LastPart = tc.last
			status, err := r.Run(context.Background(), f)
			if err != nil {
				t.Fatal(err)
			}
			if o.String() != tc.want || status != tc.status || died != tc.died {
				t.Errorf("wrote %q, ended %d, died of %v; want %q, %d, %v (stderr %q)",
					o.String(), status, died, tc.want, tc.status, tc.died, e.String())
			}
		})
	}
}
