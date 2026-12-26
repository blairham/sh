// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// **bash's EXIT trap, fired by `set -e` or by `${x?word}` under it, sees a
// view of its own** (#7744): a `set -e` stop in a call shows the innermost
// call's `$1` with every call's locals gone, waits for a simple command with
// redirections written on it that the stop is inside to end, and runs where
// `exit` would once no call is left; `${x?word}` and a `set -u` refusal under
// `set -e` are `exit 1` at the word, every call and redirection standing.
// See Semantics.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals and
// Semantics.ErrexitMakesAnUnsetParameterAnExitAtTheWord.
//
// Every row measured 2026-12-26 on bash 5.3.20, under `-c` and on a script
// file; where the two routes differ the row says so.
func TestAnErrexitStopShowsTheExitTrapAViewOfItsOwnInOneDialect(t *testing.T) {
	const pre = `trap 'echo "x=$x y=$y a=$1"' EXIT; x=out; y=outy; set -- top; `
	top := "x=out y=outy a=top\n"
	type want struct {
		out, o string
		status int
	}
	for _, c := range []struct {
		name, src string
		// file is the script-file route's answer where it is not -c's.
		c    want
		file *want
	}{
		{
			"set -e in a call in a call",
			`g() { local y=gy; false; }; f() { local x=in; g garg; }; set -e; f arg`,
			want{"x=out y=outy a=garg\n", "", 1},
			nil,
		},
		{
			"${x?word} under set -e",
			`g() { local y=gy; : ${q?b}; }; f() { local x=in; g garg; }; set -e; f arg`,
			want{"x=in y=gy a=garg\n", "", 1},
			nil,
		},
		{
			"${x?word} with set -e off",
			`g() { local y=gy; : ${q?b}; }; f() { local x=in; g garg; }; f arg`,
			want{top, "", 127},
			&want{top, "", 1},
		},
		{
			"a set -u refusal under set -e",
			`f() { local x=in; : $nope; }; set -eu; f arg`,
			want{"x=in y=outy a=arg\n", "", 1},
			nil,
		},
		{
			"${x?word} under set -e in a call written with a redirection",
			`f() { local x=in; : ${q?b}; }; set -e; f arg >o`,
			want{"", "x=in y=outy a=arg\n", 1},
			nil,
		},
		{
			"set -e under a group's redirection",
			`f() { local x=in; false; }; set -e; { f arg; } >o`,
			want{"", "x=out y=outy a=arg\n", 1},
			nil,
		},
		{
			"set -e in a call written with a redirection waits for it",
			`f() { local x=in; false; }; set -e; f arg >o`,
			want{top, "", 1},
			nil,
		},
		{
			"and runs in the call around it",
			`f() { local x=in; false; }; h() { f arg >p; }; set -e; h hh >o`,
			want{"", "x=out y=outy a=hh\n", 1},
			nil,
		},
		{
			"a redirection on the failing command itself",
			`f() { local x=in; false >o; }; set -e; f arg`,
			want{"x=out y=outy a=arg\n", "", 1},
			nil,
		},
		{
			"an eval written with a redirection at the top",
			`set -e; eval false >o`,
			want{top, "", 1},
			nil,
		},
		{
			"a redirected call at the top inside a redirected group",
			`f() { local x=in; false; }; set -e; { f arg >p; } >o`,
			want{top, "", 1},
			&want{"", top, 1},
		},
		{
			"set -e at the top under a group's redirection",
			`set -e; { false; } >o`,
			want{top, "", 1},
			&want{"", top, 1},
		},
		{
			"set -e in an eval in a call",
			`f() { local x=in; eval false; }; set -e; f arg`,
			want{top, "", 1},
			&want{"x=out y=outy a=arg\n", "", 1},
		},
		// The control: `||` takes `set -e` off, so there is no stop and the
		// trap runs at the end.
		{
			"a failure set -e is not on for",
			`f() { local x=in; false; }; set -e; f arg || echo or`,
			want{"or\n" + top, "", 0},
			nil,
		},
	} {
		for _, route := range []interp.Route{interp.RouteCommandString, interp.RouteScriptFile} {
			w := c.c
			if route == interp.RouteScriptFile && c.file != nil {
				w = *c.file
			}
			dir := t.TempDir()
			out, st, err := presets["bash"].Combined(t, dialecttest.Base{Dir: dir, Route: route}, pre+c.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			o, _ := os.ReadFile(filepath.Join(dir, "o"))
			// A `${x?word}` row writes its refusal ahead of the trap, so
			// what is compared is the trap's line, where it has one, and
			// that no trap line is left on the streams where it has none.
			if !strings.HasSuffix(out, w.out) || (w.out == "" && strings.Contains(out, "x=")) ||
				string(o) != w.o || st != w.status {
				t.Errorf("%s, route %v: got %q, o %q, status %d; want %q, o %q, status %d",
					c.name, route, out, o, st, w.out, w.o, w.status)
			}
		}
	}
}
