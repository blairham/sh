// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/sh/interp"
)

// An `unset` of a local `PATH` that is not hidden takes the caller's `path`
// away for good: the local held `path` only as its mirror, so the call's
// return puts back `PATH` and not `path`. Command lookup reads `PATH` and
// still finds what the caller could. Which half the call declared decides:
// a hidden local is not tied, and a local `path` is a local whose return
// restores it. A write to `path`, or to a `PATH` an `unset` left with no
// value, brings it back; a write to a `PATH` holding a value does not.
//
// Measured 2026-12-26 on zsh 5.9.3 (`/opt/homebrew/bin/zsh`) under `env -i
// PATH=/usr/bin:/bin`, `-f`, on `-c`, a script file and standard input
// alike. This shell put `path` back on the return (#6838).
func TestUnsetOfALocalPathTakesTheCallersArrayHalf(t *testing.T) {
	t.Parallel()
	const orphan = `f(){ local PATH=/x; unset PATH; }; f; `
	for _, c := range []struct{ name, src, want string }{
		{
			"unset PATH", `f(){ local PATH=/x; unset PATH; echo "in [$path]"; }; f; ` +
				`echo "${+path} ${#path} [${(t)path}] ${+PATH}"; probe`,
			"in []\n0 0 [] 1\nfound\n",
		},
		{
			"unset path, from the other name", `f(){ local PATH=/x; unset path; }; f; ` +
				`echo "${+path} ${+PATH}"`,
			"0 1\n",
		},
		{
			"a nested call's unset", `g(){ unset PATH; }; f(){ local PATH=/x; g; echo "in [$path]"; }; f; ` +
				`echo "${+path}"`,
			"in []\n0\n",
		},
		{
			"an assignment to a held PATH", orphan + `PATH=/a:/b; echo "${+path} [$PATH]"`,
			"0 [/a:/b]\n",
		},
		{
			"a later call's local", orphan + `g(){ local PATH=/y; echo "in ${+path}"; }; g; echo "${+path}"`,
			"in 0\n0\n",
		},
		{
			"an assignment to path", orphan + `path=(/a /b); echo "[$path] [$PATH]"`,
			"[/a /b] [/a:/b]\n",
		},
		{
			"an assignment to an unset PATH", orphan + `unset PATH; PATH=/a; echo "[$path]"`,
			"[/a]\n",
		},
		{
			"a later call's unset and assignment",
			orphan + `g(){ local PATH=/y; unset PATH; PATH=/q; echo "in [$path]"; }; g; echo "${+path} ${#path}"`,
			"in [/q]\n1 1\n",
		},
		// The controls, holding the call's shape and moving which half it
		// declared, or whether it hid it.
		{
			"control: a hidden local", `f(){ local -h PATH=/x; unset PATH; }; f; echo "${+path} ${#path}"`,
			"1 1\n",
		},
		{
			"control: a local path", `f(){ local path=(/x); unset PATH; }; f; echo "${+path} ${#path}"`,
			"1 1\n",
		},
	} {
		for _, route := range []interp.Route{
			interp.RouteCommandString, interp.RouteScriptFile, interp.RouteStandardInput,
		} {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "probe"), []byte("#!/bin/sh\necho found\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			out, _ := runZshRoute(t, dir, c.src, route)
			if out != c.want {
				t.Errorf("%s on %v\n got %q\nwant %q", c.name, route, strings.ReplaceAll(out, dir, "$DIR"), c.want)
			}
		}
	}
}

// With the array half orphaned, the tie's listing still writes the elements
// the scalar holds, split on the separator: an empty field is listed as an empty
// quoted word, and so is an empty value. It wrote `path=(  )` whatever `PATH` held. An
// unset `PATH` lists nothing. Measured 2026-12-26 on zsh 5.9.3 under `env -i
// PATH=/usr/bin:/bin`, `-f`, `-c` (#6838).
func TestAnOrphanedTieListsTheScalarsElements(t *testing.T) {
	t.Parallel()
	// The fixture's PATH is not exported, where a real shell's comes from its
	// environment; `export PATH` first makes the two the same.
	const orphan = `export PATH; f(){ local PATH=/x; unset PATH; }; f; `
	for _, c := range []struct{ src, want string }{
		{`PATH=/a:/b; typeset -p PATH`, "export -T PATH path=( /a /b )\n"},
		{`PATH=/a::/b; typeset -p path PATH`, "export -T PATH path=( /a '' /b )\n"},
		{`PATH=; typeset -p PATH`, "export -T PATH path=( '' )\n"},
		{`PATH='/a b:/c'; typeset -p PATH`, "export -T PATH path=( '/a b' /c )\n"},
		{`PATH=/a:/b; typeset -p1 PATH`, "export -T PATH path=(\n  /a\n  /b\n)\n"},
		{`unset PATH; typeset -p PATH; echo rc=$?`, "rc=0\n"},
		// The control: a write to path ends the orphaning, and the array is
		// listed as it always was.
		{`path=(/q); typeset -p PATH`, "export -T PATH path=( /q )\n"},
	} {
		if out, _ := runZshRoute(t, t.TempDir(), orphan+c.src, interp.RouteCommandString); out != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
