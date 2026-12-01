// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/interp"
)

// A shell `set -e` ends runs no `zshexit` hook, at the top level, in a
// function and in a subshell, while the EXIT trap still runs — unless the
// trap's own `exit` takes the ending over, which brings the hook back.
//
// Measured 2026-12-01 on zsh 5.9.2 -f under `env -i PATH=/usr/bin:/bin`, by
// `-c` and a script file alike (#7084).
func TestASetEStopRunsNoExitHook(t *testing.T) {
	const hook = "zshexit() { echo H; }; "
	for _, c := range []struct {
		src, want string
		status    int
	}{
		{"set -e; false", "", 1},
		{"set -e; f() { false; }; f", "", 1},
		{"set -e; (exit 4)", "H\n", 4},
		{"( set -e; false ); echo st=$?", "st=1\nH\n", 0},
		{"trap 'echo T' EXIT; set -e; false", "T\n", 1},
		{"trap 'echo T; exit 5' EXIT; set -e; false", "T\nH\n", 5},
		// Every other ending runs it.
		{"false", "H\n", 1},
		{"exit 3", "H\n", 3},
	} {
		for _, route := range []interp.Route{interp.RouteCommandString, interp.RouteScriptFile} {
			out, st, _ := runZshSplitOnRoute(t, route, hook+c.src)
			if out != c.want || st != c.status {
				t.Errorf("%v %q: wrote %q at %d, want %q at %d", route, c.src, out, st, c.want, c.status)
			}
		}
	}
}
