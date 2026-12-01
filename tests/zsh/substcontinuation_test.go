// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/blairham/sh/dialect/zsh"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// runZshWithItsText is runZshSplitOnRoute with the program's text handed to
// the runner, as the front end hands it: the count is made in that text.
func runZshWithItsText(t *testing.T, route interp.Route, src string) string {
	t.Helper()
	f, err := syntax.Parse(src, zsh.Dialect())
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	var o bytes.Buffer
	sem, diag := zsh.Semantics(), zsh.Diagnostics()
	dir := t.TempDir()
	r := (&interp.Runner{
		Stdout: &o, Stderr: &o, Semantics: &sem, Diagnostics: &diag,
		Dir: dir, Name: "zsh", Dialect: presetDialect(), Route: route,
	}).SeedVars(map[string]string{"PATH": dir})
	zsh.Apply(r)
	r.SetProgramText(src)
	if _, err := r.Run(context.Background(), f); err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	return o.String()
}

// A substitution's body is numbered without the line continuations its
// command was written with before the opener, in a script file and under
// `-c` alike. Measured 2026-12-01 on zsh 5.9.2 -f (#7105).
func TestASubstitutionBodySkipsItsCommandsContinuations(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{":\necho a \\\n$(\necho L=$LINENO\n)\n", "a L=3\n"},
		{":\necho a \\\nb \\\n$(\necho L=$LINENO\n)\n", "a b L=3\n"},
		{":\nx=\\\n$(\necho L=$LINENO\n); echo $x\n", "L=3\n"},
		{":\necho a \\\n`\necho L=$LINENO\n`\n", "a L=3\n"},
		// The control: no continuation, physical numbering.
		{":\necho a $(\necho L=$LINENO\n)\n", "a L=3\n"},
		// And the count is back in step once the command is over.
		{":\necho a \\\nb\necho N=$LINENO\n", "a b\nN=4\n"},
	} {
		for _, route := range []interp.Route{interp.RouteCommandString, interp.RouteScriptFile} {
			if out := runZshWithItsText(t, route, c.src); out != c.want {
				t.Errorf("%v %q: wrote %q, want %q", route, c.src, out, c.want)
			}
		}
	}
}
