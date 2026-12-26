// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/sh/dialect/ksh"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// runKshTailIn runs src in a directory of its own on route, as the whole of
// the input when last is set, which is what the front end says of a `-c`
// string. It answers what reached standard output, what the files o and o2
// hold, and the status.
func runKshTailIn(t *testing.T, route interp.Route, last bool, src string) (out, o, o2 string, st int) {
	t.Helper()
	f, err := syntax.Parse(src, ksh.Dialect())
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	var stdout, stderr bytes.Buffer
	sem, diag := ksh.Semantics(), ksh.Diagnostics()
	dir := t.TempDir()
	r := (&interp.Runner{
		Stdout: &stdout, Stderr: &stderr, Semantics: &sem, Diagnostics: &diag,
		Dir: dir, Name: "ksh",
		Dialect: presetDialect(), Route: route,
	}).SeedVars(map[string]string{"PATH": "/usr/bin:/bin"})
	ksh.Apply(r)
	r.LastPart = last
	st, err = r.Run(context.Background(), f)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		return string(data)
	}
	return stdout.String(), read("o"), read("o2"), st
}

// A `-c` string's EXIT trap runs under its last command's redirections,
// because ksh93 never puts that list back. The places the last command can be
// are the descriptor save rule's (#6637), and of the commands there, a
// compound command or a function call keeps its list, while a builtin's or a
// program's is put back. Every row was measured 2026-12-26 on ksh93u+
// (2012-08-01) under `-c` (#7736). out is what reached standard output, and
// o and o2 are what the files hold.
func TestACommandStringRunsItsExitTrapUnderItsLastCommandsRedirections(t *testing.T) {
	t.Parallel()
	const trap = "trap 'echo T$x st=$?' EXIT; "
	for _, c := range []struct {
		name, src, out, o, o2 string
	}{
		{"a group", "{ :; } >o", "", "T st=0\n", ""},
		{"a failing group", "{ false; } >o", "", "T st=1\n", ""},
		{"a subshell", "( : ) >o", "", "T st=0\n", ""},
		{"a function call", "f() { x=in; }; f >o", "", "Tin st=0\n", ""},
		{"a while", "while false; do :; done >o", "", "T st=0\n", ""},
		{"an if that took no branch", "if false; then :; fi >o", "", "T st=0\n", ""},
		{"a case that matched nothing", "case x in y) :;; esac >o", "", "T st=0\n", ""},
		{"a for, after its last pass", "for i in 1 2; do echo $i; done >o", "", "1\n2\nT st=0\n", ""},
		{"a test", "[[ x ]] >o", "", "T st=0\n", ""},
		{"the right of an and", ": && { :; } >o", "", "T st=0\n", ""},
		{"the innermost group", "{ { :; } >o2; } >o", "", "", "T st=0\n"},
		{"an if's branch", "if true; then { :; } >o2; fi >o", "", "", "T st=0\n"},
		{"a group ending on a redirected builtin", "{ :; : >o2; } >o", "", "T st=0\n", ""},
		{"an eval's text", `eval "{ :; } >o"`, "", "T st=0\n", ""},
		{"an exit inside it", "{ exit 5; :; } >o", "", "T st=5\n", ""},
		{"an exit in an inner list", "{ { exit 0; } >o2; :; } >o", "", "T st=0\n", ""},
		{"an exit inside the call", "f() { exit 0; }; f >o", "", "T st=0\n", ""},
		{"set -e", "set -e; { false; :; } >o", "", "T st=1\n", ""},
		{"a parameter error", "{ : ${q?b}; } >o", "", "T st=1\n", ""},
		{"a fatal error", "readonly r=1; { r=2; } >o", "", "T st=1\n", ""},
		// The controls: the list is put back and the trap writes out.
		{"a builtin", ": >o", "T st=0\n", "", ""},
		{"a program", "/bin/echo a >o", "T st=0\n", "a\n", ""},
		{"something after it", "{ :; } >o; :", "T st=0\n", "", ""},
		{"the left of an and", "{ :; } >o && :", "T st=0\n", "", ""},
		{"negated", "! { :; } >o", "T st=1\n", "", ""},
		{"a pipeline", "{ :; } | cat >o", "T st=0\n", "", ""},
		{"a loop's body", "for i in 1; do { :; } >o2; done", "T st=0\n", "", ""},
		{"a function's body", "f() { { :; } >o2; }; f", "T st=0\n", "", ""},
		{"inside a subshell", "( { :; } >o2 )", "T st=0\n", "", ""},
		{"an eval with a list of its own", `eval "{ :; } >o2" >o`, "T st=0\n", "", ""},
		{"a parameter error put back", "{ : ${q?b}; }", "T st=0\n", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, o, o2, _ := runKshTailIn(t, interp.RouteCommandString, true, trap+c.src)
			if out != c.out || o != c.o || o2 != c.o2 {
				t.Errorf("%s: out %q, o %q, o2 %q; want %q, %q, %q", c.src, out, o, o2, c.out, c.o, c.o2)
			}
		})
	}
}

// A script file and standard input put the list back, so the trap writes to
// standard output there.
func TestAScriptRunsItsExitTrapWithItsLastCommandsRedirectionsUndone(t *testing.T) {
	t.Parallel()
	for _, route := range []interp.Route{interp.RouteScriptFile, interp.RouteStandardInput} {
		out, o, _, _ := runKshTailIn(t, route, true, "trap 'echo T' EXIT\n{ :; } >o\n")
		if out != "T\n" || o != "" {
			t.Errorf("route %v: out %q, o %q; want %q and an empty o", route, out, o, "T\n")
		}
	}
}
