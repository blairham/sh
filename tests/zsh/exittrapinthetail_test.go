// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/sh/dialect/zsh"
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// runZshTailIn runs src in a directory of its own on route, as the whole of
// the input when last is set — which is what the front end says of a `-c`
// string — and answers what it wrote and the files o and o2 it left.
func runZshTailIn(t *testing.T, route interp.Route, last bool, src string) (out, o, o2 string, st int) {
	t.Helper()
	f, err := syntax.Parse(src, zsh.Dialect())
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	var b bytes.Buffer
	sem, diag := zsh.Semantics(), zsh.Diagnostics()
	dir := t.TempDir()
	r := (&interp.Runner{
		Stdout: &b, Stderr: &b, Semantics: &sem, Diagnostics: &diag,
		Dir: dir, Name: "zsh",
		Dialect: presetDialect(), Route: route,
	}).SeedVars(map[string]string{"PATH": "/usr/bin:/bin"})
	zsh.Apply(r)
	r.LastPart = last
	st, err = r.Run(context.Background(), f)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		return string(data)
	}
	return b.String(), read("o"), read("o2"), st
}

// A `-c` string ending on a brace group, an `if` that took a branch, a `for`
// over words or a `case` that matched runs its EXIT trap inside that
// construct, under its redirections, in the innermost one (#7100). Every row
// was measured 2026-12-26 on zsh 5.9.3 under `-f -c`; out is what reached
// standard output and o and o2 what the files hold.
func TestACommandStringRunsItsExitTrapInsideTheConstructItEndsOn(t *testing.T) {
	t.Parallel()
	const trap = "trap 'echo T' EXIT; "
	for _, c := range []struct {
		name, src, out, o, o2 string
	}{
		{"a group", "{ :; } >o", "", "T\n", ""},
		{"an if that ran", "if true; then :; fi >o", "", "T\n", ""},
		{"an else", "if false; then :; else :; fi >o", "", "T\n", ""},
		{"an elif", "if false; then :; elif true; then :; fi >o", "", "T\n", ""},
		{"a for, after its last pass", "for i in 1 2; do echo $i; done >o", "", "1\n2\nT\n", ""},
		{"a for left by break", "for i in 1; do break; done >o", "", "T\n", ""},
		{"a case", "case x in x) echo c;; esac >o", "", "c\nT\n", ""},
		{"a case falling through", "case x in x) :;& y) :;; esac >o", "", "T\n", ""},
		{"the innermost", "{ echo a; { echo b; } >o2; } >o", "", "a\n", "b\nT\n"},
		{"the right of an and", "true && { :; } >o", "", "T\n", ""},
		{"a group ending on a subshell", "{ ( : ); } >o", "", "T\n", ""},
		{"a group ending on a call", "f() { :; }; { f; } >o", "", "T\n", ""},
		{"a group ending on a while", "{ while false; do :; done; } >o", "", "T\n", ""},
		{"a trap set inside the group", "{ trap 'echo T' EXIT; :; } >o", "", "T\n", ""},
		// The controls: the trap runs once the shell is left.
		{"something after it", "{ :; } >o; :", "T\n", "", ""},
		{"the left of an and", "{ :; } >o && :", "T\n", "", ""},
		{"negated", "! { :; } >o", "T\n", "", ""},
		{"an if that took no branch", "if false; then :; fi >o", "T\n", "", ""},
		{"a for with no words", "for i in; do :; done >o", "T\n", "", ""},
		{"a case that matched nothing", "case x in y) :;; esac >o", "T\n", "", ""},
		{"a while", "while false; do :; done >o", "T\n", "", ""},
		{"a C-style for", "for ((i=0;i<1;i++)); do :; done >o", "T\n", "", ""},
		{"a subshell", "( : ) >o", "T\n", "", ""},
		{"a call", "f() { :; }; f >o", "T\n", "", ""},
		{"a simple command", ": >o", "T\n", "", ""},
		{"the group's own command redirected", "{ : >o; }", "T\n", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			src := trap + c.src
			if strings.HasPrefix(c.src, "{ trap") {
				src = c.src
			}
			out, o, o2, _ := runZshTailIn(t, interp.RouteCommandString, true, src)
			if out != c.out || o != c.o || o2 != c.o2 {
				t.Errorf("%s: out %q, o %q, o2 %q; want %q, %q, %q", src, out, o, o2, c.out, c.o, c.o2)
			}
		})
	}
}

// The trap reads the status the string ended on and can still name its own,
// and a script file or standard input runs it past the end either way.
func TestTheExitTrapInsideTheLastCommandKeepsTheStatusAndTheRoute(t *testing.T) {
	t.Parallel()
	if out, o, _, st := runZshTailIn(t, interp.RouteCommandString, true,
		"trap 'echo \"T $?\"' EXIT; { (exit 3); } >o"); out != "" || o != "T 3\n" || st != 3 {
		t.Errorf("status: out %q, o %q, status %d; want nothing, T 3 and 3", out, o, st)
	}
	if out, o, _, st := runZshTailIn(t, interp.RouteCommandString, true,
		"trap 'echo T; exit 4' EXIT; { :; } >o"); out != "" || o != "T\n" || st != 4 {
		t.Errorf("exit in the body: out %q, o %q, status %d; want nothing, T and 4", out, o, st)
	}
	for _, route := range []interp.Route{interp.RouteScriptFile, interp.RouteStandardInput} {
		if out, o, _, _ := runZshTailIn(t, route, false, "trap 'echo T' EXIT\n{ :; } >o\n"); out != "T\n" || o != "" {
			t.Errorf("%v: out %q, o %q; want T on standard output", route, out, o)
		}
	}
}

// And it counts as having fired on the construct's own line, the innermost
// one's. Measured 2026-12-26 on zsh 5.9.3 under `-f -c`.
func TestTheExitTrapInsideTheLastCommandIsLocatedOnItsLine(t *testing.T) {
	t.Parallel()
	const head = ":\ntrap 'echo L=$LINENO' EXIT\n"
	for _, c := range []struct{ name, src, want string }{
		{"an if", "if true; then\n:\nfi", "3"},
		{"a for", "for i in 1; do\n:\ndone", "3"},
		{"a case", "case x in\nx) :;;\nesac", "3"},
		{"a group", "{ :\n}", "3"},
		{"an if inside a group", "{\n:\nif true; then\n:\nfi\n}", "5"},
		{"an else", "if false; then\n:\nelse\n:\nfi", "3"},
		// The controls: a string that ran out is counted from line 1 (#6953).
		{"an if that took no branch", "if false; then\n:\nfi", "1"},
		{"a while", "while true; do\nbreak\ndone", "1"},
		{"something after it", "if true; then\n:\nfi\n:", "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, _, _, _ := runZshTailIn(t, interp.RouteCommandString, true, head+c.src)
			if want := "L=" + c.want + "\n"; out != want {
				t.Errorf("%q wrote %q, want %q", c.src, out, want)
			}
		})
	}
}
