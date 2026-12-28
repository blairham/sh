// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// Arithmetic reads `.sh.version` as the date its version names, whatever text
// the name holds, until the name is unset. Measured 2026-12-28 against ksh93u+
// 2012-08-01 (`/bin/ksh`), under `-c` and from a script file, five runs a row,
// every run identical: there the number is `20120801`, and here it is the date
// this shell's own version names (#8024).
//
// The name decides. The pair is `x=.sh.version; $((x))`, which reaches the
// name through a value and is the number, against `v=${.sh.version}; $((v))`,
// which copies the text and is a syntax error in both shells.
func TestArithmeticReadsTheVersionAsItsDate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		{"the row", `echo $((.sh.version))`, "20260902\n"},
		{"a new value keeps the number", `.sh.version=7; echo $((.sh.version)) ${.sh.version}`, "20260902 7\n"},
		{"the pair: the name through a value", `x=.sh.version; echo $((x))`, "20260902\n"},
		{"through the reference", `KSH_VERSION=3; echo $((KSH_VERSION)) $KSH_VERSION`, "20260902 3\n"},
		{"through a reference of the script's", `typeset -n z=.sh.version; echo $((z))`, "20260902\n"},
		{"a comparison", `(( .sh.version > 20000000 )) && echo new`, "new\n"},
		{"let", `let 'y=.sh.version+1'; echo $y`, "20260903\n"},
		{"an integer declaration", `typeset -i n=.sh.version; echo $n`, "20260902\n"},
		{"printf", `printf '%d\n' .sh.version`, "20260902\n"},
		{"a local", `function g { typeset .sh.version=4; echo $((.sh.version)); }; g`, "20260902\n"},
		{"unset ends it", `unset .sh.version; echo $((.sh.version))`, "0\n"},
		{"unset, then a value", `unset .sh.version; .sh.version=5; echo $((.sh.version))`, "5\n"},
		{"unset through the reference", `unset KSH_VERSION; echo $((.sh.version))`, "0\n"},
		{"a subshell's unset is its own", `( unset .sh.version; echo $((.sh.version)) ); echo $((.sh.version))`, "0\n20260902\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, st := runKshFile(t, c.src+"\n")
			if got != c.want || st != 0 {
				t.Errorf("got %q at %d, want %q at 0", got, st, c.want)
			}
		})
	}
	t.Run("the pair: a copy of the text", func(t *testing.T) {
		t.Parallel()
		got, st := runKshFile(t, "v=${.sh.version}; echo $((v))\n")
		want := "p.sh: line 1: Version blairham 93u+ 2026-09-02: arithmetic syntax error\n"
		if got != want || st != 1 {
			t.Errorf("got %q at %d, want %q at 1", got, st, want)
		}
	})
}

// A bare `typeset` lists every name reference as `nameref NAME`, the shell's
// own KSH_VERSION among them. Measured 2026-12-28 against ksh93u+ 2012-08-01,
// under `-c` and from a script file, five runs a row. This shell listed no
// reference at all (#8024).
func TestABareTypesetListsEveryReference(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"the shell's own", `typeset`, []string{"nameref KSH_VERSION"}},
		{"a script's", `typeset -n r=HOME; typeset`, []string{"nameref KSH_VERSION", "nameref r"}},
		{"one with no target yet", `typeset -n q; typeset`, []string{"nameref q"}},
		{"a function's own", `function f { typeset -n q=HOME; typeset; }; f`, []string{"nameref q"}},
		{"after an unset through it", `unset KSH_VERSION; typeset`, []string{"nameref KSH_VERSION"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, st := runKshFile(t, c.src+"\n")
			lines := strings.Split(got, "\n")
			for _, w := range c.want {
				found := false
				for _, l := range lines {
					found = found || l == w
				}
				if !found {
					t.Errorf("no %q line at %d in %q", w, st, got)
				}
			}
		})
	}
}
