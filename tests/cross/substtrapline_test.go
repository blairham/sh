// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// An EXIT trap set inside `$( )` numbers its body from its own first line in
// bash, as it would at the top level or in `( )`, and not from the
// substitution's offset.
//
// Measured 2026-12-01 on bash 5.3.20 from a script file (#7136).
func TestASubstitutionsTrapBodyCountsFromItself(t *testing.T) {
	const body = "trap ':\necho L=$LINENO' EXIT"
	for _, tc := range []struct{ name, src string }{
		{"at the first line", "x=$(" + body + "\nexit 0)\necho \"x=$x\"\n"},
		{"two lines down", ":\n:\nx=$(" + body + "\nexit 0)\necho \"x=$x\"\n"},
		{"closed by eval", "x=$(" + body + "\neval 'exit 0')\necho \"x=$x\"\n"},
		{"backquoted", ":\nx=`" + body + "\nexit 0`\necho \"x=$x\"\n"},
		{"from a function", ":\nx=$(f() { " + body + "; }\nf\nexit 0)\necho \"x=$x\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := presets["bash"].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteScriptFile}, tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != "x=L=2\n" {
				t.Errorf("answered %q, want %q", out, "x=L=2\n")
			}
		})
	}
}
