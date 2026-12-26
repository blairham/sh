// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/interp"
)

// A `$(( ))` that fails while a builtin operand's subscript is expanded is
// written once and ends the shell, as this shell's failed expansions do. It
// was written three times: the round's failure, the marker a refused store
// stopped with, and then the subscript's own reading of what the round left
// (`bad math expression: empty string`). Measured 2026-12-25 on zsh 5.9.3
// under `-c`, `readonly r=1` first and an `echo` behind (#7633).
func TestAFailedExpansionInAnOperandsSubscriptIsWrittenOnce(t *testing.T) {
	t.Parallel()
	const src = `readonly r=1; read 'x[$((r=5))]' <<< v; echo same`
	if out, st := runZsh(t, t.TempDir(), src); out != "zsh:1: read-only variable: r\n" || st != 1 {
		t.Errorf("%s\n got %q (status %d)\nwant one refusal (status 1)", src, out, st)
	}
	for _, c := range []string{
		`read 'x[$((1+))]' <<< v`,
		`printf -v 'x[$((1+))]' v`,
		`typeset 'x[$((1+))]=v'`,
	} {
		src := "readonly r=1; " + c + "; echo same"
		out, st := runZsh(t, t.TempDir(), src)
		if strings.Count(out, "bad math expression") != 1 || strings.Contains(out, "same") || st != 1 {
			t.Errorf("%s\n got %q (status %d)\nwant one sentence and the shell ended at 1", src, out, st)
		}
	}
}

// A `$(( ))` that fails in a subscript inside `let`'s arithmetic is written
// once, and stops the evaluation: it was written twice, the second time
// located as `let`'s (`zsh:let:1:`). Measured 2026-12-25 on zsh 5.9.3 under
// `-c` (#7640).
func TestAFailedExpansionInLetsSubscriptIsWrittenOnce(t *testing.T) {
	t.Parallel()
	const src = `x=(5 6 7); let "z=x[\$((1+))]" "w=2"; echo "st=$? z=$z w=$w"`
	const want = "zsh:1: bad math expression: operand expected at end of string\nst=1 z= w=\n"
	if out, st := runZsh(t, t.TempDir(), src); out != want || st != 0 {
		t.Errorf("%s\n got %q (status %d)\nwant %q (status 0)", src, out, st, want)
	}
}

// A `$(( ))` that fails in a builtin operand's subscript speaks as the
// language: no builtin in the location, as `read 'x[1+]'` already writes it.
// `test -v` on a name holding nothing reads no subscript, so its `$(( ))` is
// never expanded; with the name set it is. And the lexed `[[ -v ]]` writes
// the sentence once, where it was written a second time by reading the word
// again. Measured 2026-12-26 on zsh 5.9.3 under `-c`, a script file and
// standard input, `readonly r=1` first and `; echo same $?` behind (#7641).
func TestAFailedExpansionInAnOperandsSubscriptSpeaksAsTheLanguage(t *testing.T) {
	t.Parallel()
	const sentence = "bad math expression: operand expected at end of string"
	routes := []interp.Route{interp.RouteCommandString, interp.RouteScriptFile, interp.RouteStandardInput}
	for _, c := range []string{
		`read 'x[$((1+))]' <<< v`,
		`printf -v 'x[$((1+))]' v`,
		`typeset 'x[$((1+))]=v'`,
		`x=(a b); test -v 'x[$((1+))]'`,
		`x=; test -v 'x[$((1+))]'`,
		`x=(a b); [ -v 'x[$((1+))]' ]`,
		`[[ -v x[$((1+))] ]]`,
		`x=(a b); [[ -v x[$((1+))] ]]`,
		`[[ -n $((1+)) || -v x[$((2+))] ]]`,
	} {
		src := "readonly r=1; " + c + "; echo same $?"
		for _, route := range routes {
			out, _ := runZshRoute(t, t.TempDir(), src, route)
			for _, b := range []string{"read:", "printf:", "typeset:", "test:", "[:"} {
				if strings.Contains(out, b) {
					t.Errorf("%s on %v names the builtin\n got %q", c, route, out)
				}
			}
			if strings.Count(out, sentence) != 1 || strings.Contains(out, "same") {
				t.Errorf("%s on %v\n got %q\nwant the sentence once and the shell ended", c, route, out)
			}
		}
	}
	// A name holding nothing: the subscript is not read, so nothing is said
	// and nothing in it runs.
	for _, c := range []struct{ src, want string }{
		{`test -v 'x[$((1+))]'; echo same $?`, "same 1\n"},
		{`[ -v 'x[$((1+))]' ]; echo same $?`, "same 1\n"},
		{`i=0; test -v 'x[$((i++))]'; echo "same $? i=$i"`, "same 1 i=0\n"},
	} {
		for _, route := range routes {
			if out, st := runZshRoute(t, t.TempDir(), c.src, route); out != c.want || st != 0 {
				t.Errorf("%s on %v\n got %q (status %d)\nwant %q (status 0)", c.src, route, out, st, c.want)
			}
		}
	}
}

// A `$(( ))` that fails in a store's operand subscript leaves the number the
// refused store leaves: 0 from `-c` for `printf -v` and a declaration, 1 for
// `read`, and an `&&` or a loop raising it to 1. A lexed `[[ -v ]]` whose own
// operand failed answers whether the name written ahead of it is set, and a
// loop around a condition finishing over a failure says 1. A declaration's
// element refusals come ahead of the subscript's round, quoting the text as
// written. A script file and standard input exit 1 for every row. Measured
// 2026-12-26 on zsh 5.9.3 with `(exit 3)` in front (#7728).
func TestAFailedRoundInAStoresSubscriptLeavesTheRefusalsNumber(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src     string
		cStatus int
	}{
		{`printf -v 'x[$((1+))]' v`, 0},
		{`print -v 'x[1+]' v`, 0},
		{`typeset 'x[$((1+))]=v'`, 0},
		{`local 'x[$((1+))]=v'`, 0},
		{`export 'x[$((1+))]=v'`, 0},
		{`typeset -A x; printf -v 'x[$((1+))]' v`, 0},
		{`printf -v 'x[$(exit 4)${(P)a\ b}]' v`, 0},
		{`read 'x[$((1+))]' <<< v`, 1},
		{`printf -v 'x[${q?boom}]' v`, 1},
		{`typeset 'x[${q?boom}]=v'`, 1},
		{`printf -v 'x[$((1+))]' v && echo y`, 1},
		{`for i in 1; do typeset 'x[$((1+))]=v'; done`, 1},
		{`x=(a b); [[ -v x[$((1+))] ]]`, 0},
		{`x=; [[ -v x[$((1+))] ]]`, 0},
		{`x=(a b); [[ -v x$((1+)) ]]`, 0},
		{`[[ -v x[$((1+))] ]]`, 1},
		{`x=(a b); [[ ! -v x[$((1+))] ]]`, 1},
		{`x=(a b); [[ -v 'x[$((1+))]' ]]`, 1},
		{`x=(a b); [[ -v x[$((1+))] ]] && echo y`, 1},
		{`x=(a b); for i in 1; do [[ -n x[$((1+))] ]]; done`, 1},
		{`x=(a b); while :; do [[ -n x[$((1+))] ]]; break; done`, 1},
		{`x=(a b); f(){ [[ -n x[$((1+))] ]]; }; for i in 1; do f; done`, 1},
		{`x=(a b); [[ -n x[$((1+))] ]]`, 0},
	} {
		src := "(exit 3); " + c.src + "; echo same"
		for _, route := range []interp.Route{interp.RouteCommandString, interp.RouteScriptFile, interp.RouteStandardInput} {
			want := 1
			if route == interp.RouteCommandString {
				want = c.cStatus
			}
			out, st := runZshRoute(t, t.TempDir(), src, route)
			if st != want || strings.Contains(out, "same") || strings.Count(out, "\n") != 1 {
				t.Errorf("%s on %v\n got %q (status %d)\nwant a complaint and status %d", c.src, route, out, st, want)
			}
		}
	}
	// Inside a subshell the number shows through on every route, unless a
	// loop is around it.
	for _, c := range []struct{ src, want string }{
		{`( printf -v 'x[$((1+))]' v ); echo st=$?`, "st=0\n"},
		{`( typeset 'x[$((1+))]=v' || echo no ); echo st=$?`, "st=0\n"},
		{`( x=(a b); [[ -v x[$((1+))] ]] ); echo st=$?`, "st=0\n"},
		{`( [[ -v x[$((1+))] ]] ); echo st=$?`, "st=1\n"},
		{`( x=(a b); for i in 1; do [[ -n x[$((1+))] ]]; done ); echo st=$?`, "st=1\n"},
	} {
		for _, route := range []interp.Route{interp.RouteCommandString, interp.RouteScriptFile, interp.RouteStandardInput} {
			out, _ := runZshRoute(t, t.TempDir(), c.src, route)
			if _, after, _ := strings.Cut(out, "\n"); after != c.want {
				t.Errorf("%s on %v\n got %q\nwant the complaint, then %q", c.src, route, out, c.want)
			}
		}
	}
	// The element refusals read the subscript as written, so nothing in it
	// runs and the refusal is the one sentence.
	for _, c := range []struct{ src, want string }{
		{`i=0; readonly "x[\$((i++))]=v"`, "zsh:readonly:1: x[$((i++))]: can't create readonly array elements\n"},
		{`i=0; integer "x[\$((1+))]=1"`, "zsh:integer:1: x[$((1+))]: inconsistent array element or slice assignment\n"},
		{`i=0; typeset -A "x[\$((i++))]=1"`, "zsh:typeset:1: x[$((i++))]: inconsistent type for assignment\n"},
		{`i=0; f(){ typeset "x[\$((i++))]=v"; }; f`, "f:typeset: x[$((i++))]: can't create local array elements\n"},
	} {
		if out, st := runZshRoute(t, t.TempDir(), c.src+"; echo i=$i", interp.RouteCommandString); out != c.want || st != 1 {
			t.Errorf("%s\n got %q (status %d)\nwant %q (status 1)", c.src, out, st, c.want)
		}
	}
}
