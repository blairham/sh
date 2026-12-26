// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package dash_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// An `exit` inside a function runs the EXIT trap inside the call — its locals
// still visible — but with every redirection on the call, around it and inside
// it already undone (#7137). See Semantics.ExitTrapRunsWhereTheExitWasWritten,
// which is no here, and Semantics.ExitTrapRunsInsideTheExitingCall, which is
// yes.
//
// Measured 2026-12-25 on dash 0.5.12 under `env -i PATH=/usr/bin:/bin` on a
// script file, standard input and `-c`, reading standard output and the file
// `o`; every route alike. Before the change every row but the last two wrote
// the trap into `o`.
func TestTheExitTrapInACallRunsPastTheRedirectionsStanding(t *testing.T) {
	const trap = "trap 'echo T' EXIT\n"
	const f = "f() { exit 0; }\n"
	file, cmd := interp.RouteScriptFile, interp.RouteCommandString
	for _, c := range []struct {
		name      string
		route     interp.Route
		src       string
		out, file string
	}{
		{"a group around the call", file, trap + f + "{ f; } >o\n", "T\n", ""},
		{"a group around the call under -c", cmd, trap + f + "{ f; } >o\n", "T\n", ""},
		{"the call's own redirection", file, trap + f + "f >o\n", "T\n", ""},
		{"exit's own redirection", file, trap + "f() { exit 0 >o; }\nf\n", "T\n", ""},
		{"a group inside the call", file, trap + "f() { { exit 0; } >o; }\nf\n", "T\n", ""},
		{"a call inside a redirected call", file, trap + "g() { exit 0; }\nf() { { g; } >o; }\nf\n", "T\n", ""},
		{"eval's text inside the call", file, trap + "f() { eval '{ exit 0; } >o'; }\nf\n", "T\n", ""},
		{
			"the call's locals stay", file,
			"f() { local v=in; { exit 0; } >o; }\ntrap 'echo T$v' EXIT\nv=gl\nf\n", "Tin\n", "",
		},
		{
			"a descriptor past the three", file,
			"exec 3>&1\ntrap 'echo T >&3' EXIT\n" + f + "{ f; } 3>o\n", "T\n", "",
		},
		{
			"a subshell's own streams", file,
			trap + f + "( trap 'echo I' EXIT; { f; } >o )\necho s\n", "I\ns\nT\n", "",
		},
		// Controls. An `exec` redirection is not one the shell puts back,
		// and a subshell's streams are where it starts.
		{"exec's redirection stays", file, trap + "f() { exec >o; exit 0; }\nf\n", "", "T\n"},
		{
			"a subshell started under the redirection", file,
			trap + f + "{ ( trap 'echo I' EXIT; f ); } >o\necho s\n", "s\nT\n", "I\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			out, _, err := preset.Combined(t, dialecttest.Base{Dir: dir, Route: c.route}, c.src)
			if err != nil {
				t.Fatalf("run %q: %v", c.src, err)
			}
			b, err := os.ReadFile(filepath.Join(dir, "o"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if out != c.out || string(b) != c.file {
				t.Errorf("wrote %q and %q into o, want %q and %q", out, b, c.out, c.file)
			}
		})
	}
}
