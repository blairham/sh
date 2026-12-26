// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// TestUnsetOfAFunctionsLocalPathShowsTheGlobalValue pins #7727: `unset PATH`
// on a `function`-form body's own `typeset PATH=…` stores the global PATH's
// value in the local rather than unsetting it, and PATH alone does this.
// Measured 2026-12-26 on ksh93u+ (`/bin/ksh`, `93u+ 2012-08-01`) on `-c`, a
// script file and standard input; every row below is that shell's output with
// the PATH directory written as D. See
// interp.Semantics.UnsetOfALocalPathTakesTheGlobalValue.
//
// The pairs hold the shape fixed and move one thing: the name (PATH against
// V2 and HOME), the function form (`function f` against `f()`, whose typeset
// is global), whether the global is set, and whose value is shown (the
// global's, never a calling function's local).
func TestUnsetOfAFunctionsLocalPathShowsTheGlobalValue(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\necho found\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const body = `typeset PATH=/x; unset PATH; echo "in [${PATH-U}]"`
	rows := []struct {
		name, src, want string
	}{
		{
			"a function's local PATH",
			`function f { ` + body + `; }; f; echo "after [${PATH-U}]"`,
			"in [D]\nafter [D]\n",
		},
		{
			"another inherited name stays unset",
			`function f { typeset V2=/x; unset V2; echo "in [${V2-U}]"; }; f; echo "after [${V2-U}]"`,
			"in [U]\nafter [/v2]\n",
		},
		{
			"another special stays unset",
			`function f { typeset HOME=/x; unset HOME; echo "in [${HOME-U}]"; }; f`,
			"in [U]\n",
		},
		{
			"an exported local",
			`function f { typeset -x PATH=/x; unset PATH; echo "in [${PATH-U}]"; }; f`,
			"in [D]\n",
		},
		{
			"a POSIX-form body has no local",
			`f() { ` + body + `; }; f; echo "after [${PATH-U}]"`,
			"in [U]\nafter [U]\n",
		},
		{
			"an unset global",
			`unset PATH; function f { ` + body + `; }; f; echo "after [${PATH-U}]"`,
			"in [U]\nafter [U]\n",
		},
		{
			"an assigned global",
			`PATH=/p1:/p2; function f { ` + body + `; }; f`,
			"in [/p1:/p2]\n",
		},
		{
			"command lookup after the unset",
			`function f { typeset PATH=/x; unset PATH; probe; }; f; probe`,
			"found\nfound\n",
		},
		{
			"the listing",
			`function f { typeset PATH=/x; unset PATH; typeset -p PATH; }; f`,
			"PATH=D\n",
		},
		{
			"a second unset",
			`function f { typeset PATH=/x; unset PATH; unset PATH; echo "in [${PATH-U}]"; }; f`,
			"in [D]\n",
		},
		{
			"a write after stays local",
			`function f { typeset PATH=/x; unset PATH; PATH=/q; echo "in [${PATH-U}]"; }; f; echo "after [${PATH-U}]"`,
			"in [/q]\nafter [D]\n",
		},
		{
			"the global and not the caller's local",
			`function f { ` + body + `; }; function g { typeset PATH=/g; f; echo "g [$PATH]"; }; g`,
			"in [D]\ng [/g]\n",
		},
		{
			"through the local's attributes",
			`function f { typeset -L3 PATH=/x; unset PATH; echo "in [${PATH-U}]"; }; f`,
			"in [" + dir[:3] + "]\n",
		},
		{
			"a local with no value stays unset",
			`function f { typeset PATH; unset PATH; echo "in [${PATH-U}]"; }; f`,
			"in [U]\n",
		},
		{
			"a callee's unset with no local of its own",
			`function h { unset PATH; echo "h [${PATH-U}]"; }; function g { typeset PATH=/x; h; echo "g [${PATH-U}]"; }; g`,
			"h [U]\ng [/x]\n",
		},
	}
	routes := []interp.Route{interp.RouteCommandString, interp.RouteScriptFile, interp.RouteStandardInput}
	for _, route := range routes {
		for _, c := range rows {
			out, st, err := preset.Combined(t, dialecttest.Base{
				Dir: dir, Env: []string{"PATH=" + dir, "V2=/v2", "HOME=/h"}, Route: route,
			}, c.src)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			want := strings.ReplaceAll(c.want, "D", dir)
			if out != want || st != 0 {
				t.Errorf("%s (route %d):\n%s\ngot  %q, status %d\nwant %q, status 0", c.name, route, c.src, out, st, want)
			}
		}
	}
}

// TestUnsetOfATypedLocalPathRefusesTheGlobalValue is the integer row: the
// global's value goes in through the local's attribute, will not evaluate,
// and the refusal is the builtin's — a line on stderr, status 1, the local
// left at 1, and the script going on. Measured on ksh93u+ as
// `unset: /usr/bin:/bin: arithmetic syntax error`, `st=1 in [1]`.
func TestUnsetOfATypedLocalPathRefusesTheGlobalValue(t *testing.T) {
	dir := t.TempDir()
	src := `function f { typeset -i PATH=1; unset PATH; echo "st=$? in [${PATH-U}]"; }; f; echo "after [$PATH]"`
	out, st, err := preset.Combined(t, dialecttest.Base{Dir: dir, Env: []string{"PATH=" + dir}}, src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "unset: "+dir+": arithmetic syntax error\n") ||
		!strings.HasSuffix(out, "st=1 in [1]\nafter ["+dir+"]\n") || st != 0 {
		t.Errorf("got %q, status %d", out, st)
	}
}
