// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/interp"
)

// A `[[ ]]` finishing over an earlier operand's failure is ended by a later
// lexed `-v name[…]` on a set name: the failure is cleared, the test answers
// as though it never happened, and the line runs on. A bare name, a quoted
// subscript, an unset name, or an arithmetic comparison read after the
// failure keeps it, and the line stops. Measured 2026-12-26 on zsh 5.9.3
// under `-c`, a script file and standard input; the output is the same on all
// three (#7728).
func TestASubscriptedSetTestEndsAFinishingCondition(t *testing.T) {
	t.Parallel()
	routes := []interp.Route{interp.RouteCommandString, interp.RouteScriptFile, interp.RouteStandardInput}
	for _, c := range []struct {
		src, tail string // tail is "" where the line stops
		sentences int
	}{
		{`x=(a b); [[ -n $((1+)) || -v x[1] ]]; echo same $?`, "same 0\n", 1},
		{`x=(a b); [[ -n $((1+)) || -v x[5] ]]; echo same $?`, "same 1\n", 1},
		{`x=(a b); i=0; [[ -n $((1+)) || -v x[i++] ]]; echo same $? i=$i`, "same 1 i=1\n", 1},
		{`x=(a b); [[ -v x[1/0] || -v x[1] ]]; echo same $?`, "same 0\n", 1},
		{`x=(a b); [[ -n $((1+)) || a = b || -v x[1] ]]; echo same $?`, "same 0\n", 1},
		// Controls: each keeps the failure, and the line stops.
		{`x=(a b); [[ -n $((1+)) || -v x ]]; echo same $?`, "", 1},
		{`x=(a b); [[ -n $((1+)) || -v x"[1]" ]]; echo same $?`, "", 1},
		{`[[ -n $((1+)) || -v x[1] ]]; echo same $?`, "", 1},
		{`x=(a b); [[ -n $((1+)) || 1 -eq 2 || -v x[1] ]]; echo same $?`, "", 1},
		{`x=(a b); [[ -n $((1+)) || -v x[$((2+))] ]]; echo same $?`, "", 2},
	} {
		for _, route := range routes {
			out, _ := runZshRoute(t, t.TempDir(), c.src, route)
			n := strings.Count(out, "bad math expression") + strings.Count(out, "division by zero")
			ran := strings.Contains(out, "same")
			switch {
			case n != c.sentences:
				t.Errorf("%s on %v: %d sentences, want %d\n got %q", c.src, route, n, c.sentences, out)
			case c.tail == "" && ran:
				t.Errorf("%s on %v ran on, want the line stopped\n got %q", c.src, route, out)
			case c.tail != "" && !strings.HasSuffix(out, c.tail):
				t.Errorf("%s on %v\n got %q\nwant it to end %q", c.src, route, out, c.tail)
			}
		}
	}
}
