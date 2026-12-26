// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// An `exit` with no call standing runs the EXIT trap at the word, under the
// redirections standing there, unless it was read in text the shell borrowed
// — `eval`'s, a trap's action, a substitution's body, the `-c` string — which
// is left first. See Semantics.ExitTrapRunsWhereTheExitWasWritten and
// Semantics.ExitTrapWaitsForBorrowedTextToBeLeft (#7133).
//
// Measured 2026-12-25 on bash 5.3.20 and 3.2.57 under `env -i
// PATH=/usr/bin:/bin`, reading standard output and the file `o`. Before the
// change every row wrote the trap to standard output.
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
		{"exit's own redirection", file, trap + "exit 0 >o\n", "", "T\n"},
		{"a loop's redirection", file, trap + "while :; do exit 0; done >o\n", "", "T\n"},
		{"the innermost redirection", file, trap + "{ { exit 0; } >/dev/null; } >o\n", "", ""},
		{
			"a subshell's own trap", file,
			trap + "( trap 'echo I' EXIT; { exit 0; } >o ); echo s\n", "s\nT\n", "I\n",
		},
		{
			"a subshell's own trap under -c", cmd,
			trap + "( trap 'echo I' EXIT; { exit 0; } >o ); echo s\n", "s\nT\n", "I\n",
		},
		// Borrowed text is left, and the redirections set up inside it
		// with it.
		{"the -c string", cmd, trap + "{ exit 0; } >o\n", "T\n", ""},
		{"eval's text", file, trap + "eval '{ exit 0; } >o'\n", "T\n", ""},
		{
			"a substitution's body", file,
			trap + "x=$( trap 'echo I' EXIT; { exit 0; } >o ); echo \"x=$x\"\n", "x=I\nT\n", "",
		},
		{"a signal trap's action", file, trap + "trap '{ exit 0; } >o' USR1\nkill -USR1 $$\n", "T\n", ""},
		// A call standing keeps every redirection too, where dash and ash
		// undo them (#7137).
		{"a group around a call", file, trap + "f() { exit 0; }\n{ f; } >o\n", "", "T\n"},
		{
			"a descriptor past the three around a call", file,
			"exec 3>&1\ntrap 'echo T >&3' EXIT\nf() { exit 0; }\n{ f; } 3>o\n", "", "T\n",
		},
		// Control: the script running out runs it at the end.
		{"no exit", file, trap + "{ :; } >o\n", "T\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, inO := runBashBesideAFile(t, c.route, c.src)
			if out != c.out || inO != c.file {
				t.Errorf("wrote %q and %q into o, want %q and %q", out, inO, c.out, c.file)
			}
		})
	}
}

// runBashBesideAFile runs src on route in a directory of its own and reports
// what it wrote and what the file `o` there holds afterwards.
func runBashBesideAFile(t *testing.T, route interp.Route, src string) (out, inO string) {
	t.Helper()
	dir := t.TempDir()
	out, _, err := preset.Combined(t, dialecttest.Base{Dir: dir, Route: route}, src)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "o"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out, string(b)
}
