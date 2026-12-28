// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A prefix over the running `function` body's own names is refused on two
// routes that took it before. Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`
// and script files alike, five runs a row, every run identical (#8004).
//
// **Whose name the prefix lands on decides**: the call's own readonly local
// refuses the prefix in front of a regular builtin and a function, where the
// shell's readonly name in front of the same builtin is taken. And in front of
// a program, a prefix that would aim the call's own unaimed reference at
// anything but a name the shell's scope holds is refused with the global
// reference's sentence, where one aimed at such a name runs the program.

func runKshPrefixOwnCall(t *testing.T, src string) (string, int) {
	t.Helper()
	out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	return out, st
}

func TestAPrefixOverTheCallsOwnReadonlyLocalIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
		st              int
	}{
		{
			"before a regular builtin, the command is skipped and the body goes on",
			`function h { typeset -r z=1; z=2 true; echo "h st=$?"; }; h; echo end`,
			"ksh: h[1]: z: is read only\nh st=1\nend\n", 0,
		},
		{
			"before a function, the calling function ends",
			`function k { typeset -r w=1; w=2 k2; echo "k st=$?"; }; function k2 { echo "k2 w=$w"; }; k; echo "end $?"`,
			"ksh: k: line 1: w: is read only\nend 1\n", 0,
		},
		// The controls: the shell's readonly name before a builtin is taken,
		// and a POSIX-form body makes no local for the prefix to land on.
		{
			"the shell's readonly name before a builtin",
			`typeset -r y=1; function g { y=2 true; echo "g st=$?"; }; g`,
			"g st=0\n", 0,
		},
		{
			"a POSIX-form body",
			`p() { typeset -r u=1; u=2 true; echo "p st=$?"; }; p`,
			"p st=0\n", 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := runKshPrefixOwnCall(t, tc.src)
			if out != tc.want || st != tc.st {
				t.Errorf("%s = %q (status %d), want %q (status %d)", tc.src, out, st, tc.want, tc.st)
			}
		})
	}
}

func TestAProgramsPrefixAimingTheCallsOwnReferenceIsRefused(t *testing.T) {
	const refused = "ksh: f: line 1: x: global reference cannot refer to local variable\n"
	for _, tc := range []struct{ name, src, want string }{
		{
			"aimed at itself",
			`x=5; function f { typeset -n x; x=x /bin/echo RAN; echo "st=$?"; typeset -p x; }; f; echo "out=$?"`,
			refused + "st=1\ntypeset -n x\nout=0\n",
		},
		{
			"with no global of the name",
			`function f { typeset -n x; x=x /bin/echo RAN; echo "st=$?"; }; f`,
			refused + "st=1\n",
		},
		{
			"aimed at a local of the call",
			`x=5; function f { typeset -n x; typeset y=1; x=y /bin/echo RAN; echo "st=$?"; }; f`,
			refused + "st=1\n",
		},
		{
			"aimed at a name that is nowhere",
			`x=5; function f { typeset -n x; x=y /bin/echo RAN; echo "st=$?"; }; f`,
			refused + "st=1\n",
		},
		// The control: a name the shell holds is a place the reference may
		// refer out to, and the program runs.
		{
			"aimed at the shell's own name",
			`y=7; x=5; function f { typeset -n x; x=y /bin/echo RAN; echo "st=$?"; typeset -p x; }; f`,
			"RAN\nst=0\ntypeset -n x\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := runKshPrefixOwnCall(t, tc.src)
			if out != tc.want || st != 0 {
				t.Errorf("%s = %q (status %d), want %q", tc.src, out, st, tc.want)
			}
		})
	}
}
