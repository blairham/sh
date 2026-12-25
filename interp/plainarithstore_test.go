// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// plainArithStoreScript writes arithmetic stores, loop variables and first
// stores after a valueless declaration over every state the plain routes in
// interp/plainarithstore.go must answer exactly as the full road does or
// leave to it: an ordinary integer and an ordinary scalar, a name holding a
// base, an output format, a float into an integer, the most negative
// integer, a frozen name, a case attribute, an array, a produced parameter,
// allexport, the scope lints, a local and a declared one with no value, an
// export after the store, a loop into an integer name and into a frozen one,
// a redeclaration, and a reference, which comes last because it turns every
// shortcut off for what follows it.
const plainArithStoreScript = `p() { printf '[%s]' "$@"; echo; }
typeset -i n=1; (( n = n + 4 )); p "$n"; (( n++ )); (( n *= 3 )); p "$n"; (( n = -n )); p "$n"
s=abc; (( s = 7 )); p "$s"; (( fresh = 3 )); p "$fresh"
typeset -i h=0x10; (( h = 5 )); p "$h"; typeset -i o; (( o = [#16] 255 )); p "$o"
typeset -i fl; (( fl = 7 / 2.0 )); p "$fl"; sf=1; (( sf = 7 / 2.0 )); p "$sf"
typeset -i mn; (( mn = -9223372036854775807 - 1 )); p "$mn"; (( mn = mn + 1 )); p "$mn"
command eval 'readonly ro=1'; command eval '(( ro = 2 ))'; echo "<$?>"; p "$ro"
command eval 'typeset -u up=a'; (( up = 9 )); p "$up"; command eval 'typeset -l lo=A'; for lo in BC; do :; done; p "$lo"
command eval 'a=(1 2)'; (( a = 5 )); p "${a[@]}"; (( COUNT = 4 )); p "$COUNT"
set -a; (( ex = 2 )); for lx in q; do :; done; set +a
case "$(export -p)" in *ex=*) echo ex-exported;; esac; case "$(export -p)" in *lx=*) echo lx-exported;; esac
f() { local l; l=in; p "$l"; local li; typeset -i li; (( li = 4 )); p "$li"; local m; (( m = 3 )); p "$m"
  for lv in a b; do :; done; p "$lv"; local k; for k in x y; do :; done; p "$k"
  local e1; e1=one; export e1; local e2; (( e2 = 22 )); export e2; local e3; for e3 in three; do :; done; export e3
  /usr/bin/env | /usr/bin/grep '^e[123]=' | /usr/bin/sort; }
f; p "${lv-unset}" "${l-unset}"
g() { (( gg = 1 )); for gl in z; do :; done; gs=1; (( gs = 2 )); local d; d=2; (( d = 3 )); }; g; p "$gg" "$gl" "$gs"
typeset -i li2; for li2 in 3+4 8; do p "$li2"; done
command eval 'readonly rl=1'; command eval 'for rl in a; do :; done'; echo "<$?>"; p "$rl"
h2() { local q; local q; p "<$q>"; q=v; p "$q"; typeset -i qi; typeset -i qi; (( qi = 2 )); p "$qi"; local w; local w; for w in y; do :; done; p "$w"; }
h2
h3() { local x1 x2 x3; set -a; x1=one; (( x2 = 2 )); for x3 in three; do :; done; set +a; /usr/bin/env | /usr/bin/grep '^x[123]=' | /usr/bin/sort; }; h3
command eval 'typeset -n ref=n'; command eval '(( ref = 11 ))'; p "$n"; for ref in 12; do :; done; p "$n"
`

// plainArithStoreRun runs the script with the routes on or off, under a
// vector where a valueless declaration sets the empty string, an integer name
// takes its base from what it is given, and both scope lints speak.
func plainArithStoreRun(t *testing.T, d *syntax.Dialect, f *syntax.File, on bool) (string, int) {
	t.Helper()
	was := SetPlainArithStoreShortcutForTest(on)
	defer SetPlainArithStoreShortcutForTest(was)
	wasStore := SetPlainScalarStoreShortcutForTest(on)
	defer SetPlainScalarStoreShortcutForTest(wasStore)
	sem := plainArithStoreVector()
	var out strings.Builder
	r := plainParamRunner(t, sem, &out)
	dg := PosixDiagnostics()
	dg.GlobalCreatedInAFunction = "CREATE<%[1]s|%[2]s|%[3]s>"
	dg.EnclosingScopeSetInAFunction = "OUTER<%[1]s|%[2]s|%[3]s>"
	r.Diagnostics = &dg
	r.Dialect = d
	r.SetWarnsAboutAGlobalCreatedInAFunction(true)
	r.SetWarnsAboutAnEnclosingScopeSet(true)
	st, err := r.Run(context.Background(), f)
	if err != nil {
		t.Fatalf("shortcut %v: %v", on, err)
	}
	return out.String(), st
}

// TestAPlainArithStoreAnswersAsTheFullRoadDoes runs plainArithStoreScript
// with the plain routes on and off, and requires the same output and status
// (#6423).
func TestAPlainArithStoreAnswersAsTheFullRoadDoes(t *testing.T) {
	if _, err := exec.LookPath("/usr/bin/env"); err != nil {
		t.Skip("no env to read a child's environment with")
	}
	d := syntax.Core()
	d.ArithOutputFormat = true
	d.ArithFloat = true
	f, err := syntax.Parse(plainArithStoreScript, d)
	if err != nil {
		t.Fatal(err)
	}
	full, fullStatus := plainArithStoreRun(t, &d, f, false)
	short, shortStatus := plainArithStoreRun(t, &d, f, true)
	if short != full || shortStatus != fullStatus {
		t.Errorf("with the shortcut:\n%s(status %d)\nwithout it:\n%s(status %d)", short, shortStatus, full, fullStatus)
	}
	// The rows the comparison leans on, so a script that stopped early, or a
	// vector that lost a capability the rows need, compares nothing.
	for _, row := range []string{
		"[5]\n[18]\n[-18]\n[7]\n[3]\n", "[16#5]\n[255]\n", "[3]\n[3.5]\n",
		"[-9223372036854775808]\n[-9223372036854775807]\n", "[9]\n[bc]\n[5][2]\n",
		"ex-exported\nlx-exported\n", "[in]\n", "[4]\n[3]\n", "e1=one\ne2=22\ne3=three\n",
		"CREATE<numeric|gg|g>\n", "CREATE<scalar|gl|g>\n", "OUTER<numeric|gs|g>\n",
		"[7]\n[8]\n", "[<>]\n[v]\n[2]\n[y]\n", "[11]\n", "x1=one\nx2=2\nx3=three\n",
	} {
		if !strings.Contains(full, row) {
			t.Errorf("the script did not reach %q:\n%s", row, full)
		}
	}
}

// TestThePlainArithAndLoopStoresAreReached says the comparison above compares
// something: an arithmetic store into an ordinary integer or scalar and a
// loop's pass over an ordinary name are answered by the routes, and the
// states they must leave to the full road are left to it.
func TestThePlainArithAndLoopStoresAreReached(t *testing.T) {
	t.Parallel()
	sem := plainArithStoreVector()
	var out strings.Builder
	r := plainParamRunner(t, sem, &out)
	run := func(src string) {
		f, err := syntax.Parse(src, syntax.Core())
		if err != nil {
			t.Fatal(err)
		}
		if st, err := r.Run(context.Background(), f); st != 0 || err != nil {
			t.Fatalf("%q: %d %v %s", src, st, err, out.String())
		}
	}
	run("typeset -i n h=0x10 li; s=x; readonly ro=1")
	for _, tc := range []struct {
		src         string
		arith, loop int
	}{
		{"(( n = 1 ))", 1, 0},
		{"(( n++, s = 2 ))", 2, 0},
		{"(( h = 3 ))", 0, 0},
		{"(( fresh = 3 ))", 1, 0},
		{"for v in a b; do :; done", 0, 2},
		{"for li in 1; do :; done", 0, 0},
		{"for COUNT in 1; do :; done", 0, 0},
	} {
		arith, loop := PlainArithStoresForTest(r), PlainLoopStoresForTest(r)
		run(tc.src)
		if got := PlainArithStoresForTest(r) - arith; got != tc.arith {
			t.Errorf("%s: %d plain arithmetic stores, want %d", tc.src, got, tc.arith)
		}
		if got := PlainLoopStoresForTest(r) - loop; got != tc.loop {
			t.Errorf("%s: %d plain loop stores, want %d", tc.src, got, tc.loop)
		}
	}
}

// plainArithStoreVector is the vector both tests run under: a valueless
// declaration sets the empty string, and an integer name takes its base from
// what it is given and renders it.
func plainArithStoreVector() Semantics {
	sem := plainParamVectors()["first element"]
	sem.DeclaredNameWithoutValueIsEmpty = Yes
	sem.IntegerBaseDigits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	sem.IntegerBaseMarkIsCSpelled = No
	sem.IntegerBaseNegativeIsTwosComplement = No
	sem.IntegerAttributeTakesABase = Yes
	sem.IntegerBaseComesFromTheValueAssigned = Yes
	sem.IntegerBaseTenIsNoBase = No
	return sem
}
