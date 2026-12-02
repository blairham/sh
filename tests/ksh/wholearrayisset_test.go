// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// **`[[ -v name[@] ]]` evaluates `@` as arithmetic, which it is not** —
// Semantics.ConditionWholeArraySubscript (#7474). Measured 2026-12-02 on
// ksh93u+ 2012-08-01 under `-c`; every row is what ksh93 wrote. A name holding
// nothing, a scalar, an empty and a full indexed array alike are an
// arithmetic syntax error that ends a `[[ ]]` script and fails a `test`
// command; a table looks the subscript up as a key, as before.
func TestAWholeArraySubscriptIsArithmeticInASetTest(t *testing.T) {
	for _, c := range []struct{ name, src, out, errs string }{
		{"a name holding nothing", `[[ -v x[@] ]]; echo st=$?`, "", "@: arithmetic syntax error"},
		{"a scalar", `x=a; [[ -v x[*] ]]; echo st=$?`, "", "*: arithmetic syntax error"},
		{"an empty array", `e=(); [[ -v e[@] ]]; echo st=$?`, "", "@: arithmetic syntax error"},
		{"a full array", `f=(x); [[ -v f[@] ]]; echo st=$?`, "", "@: arithmetic syntax error"},
		{"through test", `test -v "x[@]"; echo st=$?`, "st=1\n", "test: @: arithmetic syntax error"},
		{"control: a table", `typeset -A n; n[k]=v; [[ -v n[@] ]]; echo st=$?`, "st=1\n", ""},
		{"control: an element", `f=(x); [[ -v f[0] ]]; echo st=$?`, "st=0\n", ""},
	} {
		var out, errs bytes.Buffer
		driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
		if out.String() != c.out {
			t.Errorf("%s: stdout %q, want %q", c.name, out.String(), c.out)
		}
		if got := errs.String(); (c.errs == "") != (got == "") || !strings.Contains(got, c.errs) {
			t.Errorf("%s: stderr %q, want it to hold %q", c.name, got, c.errs)
		}
	}
}
