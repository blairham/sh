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
