// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// **A status of 256 + N survives as a status inside the shell** (#7468).
// Measured 2026-12-02 on ksh93u+ 2012-08-01 under `-c`; every row is what
// ksh93 wrote. `return` and a subshell's `exit` keep 257 through 256 plus
// the highest signal number whole, and cut everything else to eight bits as
// every shell does — the rows past the range are the controls.
func TestAStatusOfASignalSurvivesInsideTheShell(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"return", `f(){ return 271; }; f; echo $?`, "271\n"},
		{"a subshell's exit", `(exit 271); echo $?`, "271\n"},
		{"a substitution's exit", `x=$(exit 271); echo $?`, "271\n"},
		{"the last element", `true | (exit 271); echo $?`, "271\n"},
		{"the top of the range", `f(){ return 287; }; f; echo $?`, "287\n"},
		{"control: past the range", `f(){ return 288; }; f; echo $?`, "32\n"},
		{"control: not a signal", `(exit 300); echo $?`, "44\n"},
		{"control: 256", `f(){ return 256; }; f; echo $?`, "0\n"},
	} {
		var out, errs bytes.Buffer
		driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
		if got := out.String(); got != c.want {
			t.Errorf("%s: got %q, want %q (stderr %q)", c.name, got, c.want, errs.String())
		}
	}
}
