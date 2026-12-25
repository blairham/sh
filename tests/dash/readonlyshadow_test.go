// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package dash_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/dialect/dash"
	"github.com/blairham/sh/interp"
)

// A `local` over a name this shell has frozen is refused, and the refusal
// ends the script. Measured 2026-09-07 on dash, `env -i PATH=/usr/bin:/bin`
// with a scratch HOME and HISTFILE, over a script file.
//
// The axis had been written down as one this shell could not ask, for want of
// a `typeset -r` to freeze with — but `readonly` is POSIX and `local` is the
// one declaration here, so both words the question needs do exist. It
// answers, and it answers `No` (#1168).
func TestADeclarationWillNotShadowAFrozenNameHere(t *testing.T) {
	if got := dash.Semantics().DeclarationMayShadowAReadonly; got != interp.No {
		t.Errorf("DeclarationMayShadowAReadonly = %v, want No", got)
	}
	if !diagTable(dash.Diagnostics()).ReadonlyRefusalNamesBuiltin["local"] {
		t.Error("ReadonlyRefusalNamesBuiltin has no `local` entry, so the refusal " +
			"loses the builtin's name — this shell names all three of the " +
			"declarations it has")
	}
	out, st := runDash(t, t.TempDir(), `readonly x=1
f() { local x=2; echo "in=[$x]"; }
f
echo never`)
	if !strings.Contains(out, "local: x: is read only") {
		t.Errorf("`local` over a frozen name = %q, want the refusal with `local` "+
			"named", out)
	}
	if strings.Contains(out, "never") || strings.Contains(out, "in=[") || st != 2 {
		t.Errorf("out = %q (status %d), want the script to end and exit 2 — a "+
			"declaration's refusal is fatal here", out, st)
	}
}

// And an ordinary `local`, over a name nothing froze, is untouched by any of
// it: the question is asked only where a declaration meets a freeze, so every
// function in every script must not reach it.
func TestAnOrdinaryLocalIsUnaffectedHere(t *testing.T) {
	out, st := runDash(t, t.TempDir(), `x=1
f() { local x=2; echo "in=[$x]"; }
f
echo "out=[$x]"`)
	want := "in=[2]\nout=[1]\n"
	if out != want || st != 0 {
		t.Errorf("an ordinary local = %q (status %d), want %q", out, st, want)
	}
}

// A valueless `local` over a frozen name is taken in silence, and the call
// sees the frozen binding — value and freeze both. The value is what decides:
// the same `local` with `=1` is the refusal above. Measured 2026-12-25 on dash
// 0.5.12 and macOS /bin/dash, under `-c` and from a script file alike (#7552).
func TestAValuelessLocalOverAFrozenNameKeepsTheBindingHere(t *testing.T) {
	out, st := runDash(t, t.TempDir(), `readonly a=5
f() { local a; echo "in=[$a] st=$?"; }
f
echo "out=[$a] st=$?"`)
	if want := "in=[5] st=0\nout=[5] st=0\n"; out != want || st != 0 {
		t.Errorf("valueless local over a frozen name = %q (status %d), want %q",
			out, st, want)
	}

	// The freeze came with it: a store inside the call is the assignment's
	// own refusal, with no builtin named, and it ends the script.
	out, st = runDash(t, t.TempDir(), `readonly a=5
f() { local a; a=6; echo never; }
f
echo never`)
	if !strings.Contains(out, "a: is read only") || strings.Contains(out, "local:") ||
		strings.Contains(out, "never") || st != 2 {
		t.Errorf("store after valueless local = %q (status %d), want the plain "+
			"`a: is read only` and the script ended at 2", out, st)
	}

	// A calling function's frozen local is the same: the valueless local
	// reads the caller's value, and only the one with a value is refused.
	out, st = runDash(t, t.TempDir(), `outer() { local x=O; readonly x; inner; }
inner() { local x; echo "inner=[$x]"; local x=I; echo never; }
outer
echo never`)
	if !strings.Contains(out, "inner=[O]\n") || !strings.Contains(out, "local: x: is read only") ||
		strings.Contains(out, "never") || st != 2 {
		t.Errorf("valueless local over a caller's frozen local = %q (status %d), "+
			"want inner=[O] and then the refusal of `local x=I`", out, st)
	}
}
