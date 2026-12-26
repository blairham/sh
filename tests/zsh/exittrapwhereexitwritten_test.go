// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// An `exit` runs the EXIT trap at the word, under every redirection standing
// there, in borrowed text as at the top. A function's frame is left first, so
// with a call standing the trap runs as the outermost call is left, under the
// redirections its caller wrote around it. See
// Semantics.ExitTrapRunsWhereTheExitWasWritten (#7133).
//
// Measured 2026-12-25 on zsh 5.9.3 under `-f` and `env -i
// PATH=/usr/bin:/bin`, reading standard output and the file `o`, on a script
// file, standard input and `-c` alike. Before the change every row but the
// two that leave a function wrote the trap to standard output, and those two
// wrote it there too, which is where they still write it.
func TestTheExitTrapRunsWhereTheExitWasWritten(t *testing.T) {
	const trap = "trap 'echo T' EXIT\n"
	file, cmd := interp.RouteScriptFile, interp.RouteCommandString
	for _, c := range []struct {
		name      string
		route     interp.Route
		src       string
		out, file string
	}{
		{"a group's redirection", file, trap + "{ exit 0; } >o\n", "", "T\n"},
		{"a group's redirection under -c", cmd, trap + "{ exit 0; } >o\n", "", "T\n"},
		{"exit's own redirection", file, trap + "exit 0 >o\n", "", "T\n"},
		{"the innermost redirection", file, trap + "{ { exit 0; } >/dev/null; } >o\n", "", ""},
		{"eval's text", file, trap + "eval '{ exit 0; } >o'\n", "", "T\n"},
		{"a sourced file", file, trap + ". ./inc.sh\n", "", "T\n"},
		{
			"a substitution's body", file,
			trap + "x=$( trap 'echo I' EXIT; { exit 0; } >o ); echo \"x=$x\"\n", "x=\nT\n", "I\n",
		},
		{"a signal trap's action", file, trap + "trap '{ exit 0; } >o' USR1\nkill -USR1 $$\n", "", "T\n"},
		// The call is left first, and the trap runs under what its caller
		// wrote around it.
		{"around the call", file, trap + "f() { exit 0; }\n{ f; } >o\n", "", "T\n"},
		{"on the call", file, trap + "f() { exit 0; }\nf >o\n", "", "T\n"},
		{"around the call in eval", file, trap + "f() { exit 0; }\neval '{ f; } >o'\n", "", "T\n"},
		{"inside the body", file, trap + "f() { { exit 0; } >o; }\nf\n", "T\n", ""},
		{"around a call inside a call", file, trap + "f() { exit 0; }\ng() { { f; } >o; }\ng\n", "T\n", ""},
		// Control: the script running out runs it at the end.
		{"no exit", file, trap + "{ :; } >o\n", "T\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "inc.sh"), []byte("{ exit 0; } >o\n"), 0o600); err != nil {
				t.Fatal(err)
			}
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
