// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// kshUsageBlock is the usage block ksh93's `typeset` writes under a refusal.
const kshUsageBlock = "Usage: typeset [-bflmnprstuxACHS] [-a[type]] [-i[base]] [-E[n]] [-F[n]] [-L[n]]\n" +
	"               [-M[mapping]] [-R[n]] [-X[n]] [-h string] [-T[tname]] [-Z[n]]\n" +
	"               [name[=value]...]\n" +
	"   Or: typeset [ options ] -f [name...]"

// TestEveryDeclarationOperandPathDeclares walks the paths a `typeset` line
// takes through the builtin: `integer`, the number and width letters, the
// function letters, compound and member operands, a reference, the hide
// letter, the letters that cannot share a line, a bad name under each wording,
// a plus word, and the listings. It reads back what each line left behind.
//
// It exists for #7907, so that the declaration can be split into steps with a
// row standing on each one. A refactor that drops an early stop, a refusal or
// a letter's effect on any path fails a row of its own.
//
// Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`) under `env -i
// PATH=/usr/bin:/bin`, invoked as `ksh -c` with argv[0] `ksh`.
func TestEveryDeclarationOperandPathDeclares(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, out, errs string }{
		{"a value", `typeset a=1; echo "[$a] st=$?"`, `[1] st=0`, ""},
		{"-i evaluates the value", `typeset -i n=2+3; echo "[$n] st=$?"`, `[5] st=0`, ""},
		{"integer", `integer n=7; echo "[$n]"`, `[7]`, ""},
		{"-F", `typeset -F 2 x=1.5; echo "[$x]"`, `[1.50]`, ""},
		{"-x", `typeset -x e=1; typeset -p e`, `typeset -x e=1`, ""},
		{"+x takes the export off", `export e=1; typeset +x e; typeset -p e`, `e=1`, ""},
		{"-r freezes", `typeset -r r=1; (r=2) 2>&1; echo "[$r]"`, "ksh: r: is read only\n[1]", ""},
		{"-a", `typeset -a a=(x y); echo "[${a[1]}]"`, `[y]`, ""},
		{"-A", `typeset -A m=([k]=v); echo "[${m[k]}]"`, `[v]`, ""},
		{"-n", `v=1; typeset -n ref=v; ref=5; echo "[$v]"`, `[5]`, ""},
		{"-l", `typeset -l s=AbC; echo "[$s]"`, `[abc]`, ""},
		{"-u", `typeset -u s=AbC; echo "[$s]"`, `[ABC]`, ""},
		{"-p a name", `typeset -i n=3; typeset -p n`, `typeset -i n=3`, ""},
		{"-p a missing name", `typeset -p nosuch; echo "st=$?"`, `st=0`, ""},
		{"+p", `typeset -i n=3; typeset +p n; echo "st=$?"`, "typeset -i n\nst=0", ""},
		{"-f", `function f { echo hi; }; typeset -f f; echo "|"`, `function f { echo hi; };|`, ""},
		{"+f", `function f { echo hi; }; typeset +f`, `f`, ""},
		{"-f a missing function", `typeset -f nosuch; echo "st=$?"`, `st=1`, ""},
		{"-ft", `function f { :; }; typeset -ft f; echo "st=$?"`, `st=0`, ""},
		{"-C", `typeset -C c=(a=1 b=2); echo "[${c.a}]"`, `[1]`, ""},
		{"a compound member", `typeset -C c=(a=1); typeset c.b=2; echo "[${c.b}]"`, `[2]`, ""},
		{"a bad name", `typeset 1x 2>&1; echo "st=$?"`, "ksh: typeset: 1x: invalid variable name", ""},
		{"a bad name under -x", `typeset -x 3 2>&1; echo "st=$?"`, "ksh: typeset: 3: is not an identifier", ""},
		{"a bad option", `typeset -Z9Q a 2>&1; echo "st=$?"`, "ksh: typeset: -Q: unknown option\n" + kshUsageBlock, ""},
		{"-H", `typeset -H h=1; echo "[$h]"`, `[1]`, ""},
		{"-iH is refused", `typeset -iH n=5 2>&1; echo "st=$?"`, kshUsageBlock, ""},
		{"-iF", `typeset -iF n=1 2>&1; echo "st=$?"`, `st=0`, ""},
		{"a function's own", `g=0; function f { typeset g=1; echo "in[$g]"; }; f; echo "out[$g]"`, "in[1]\nout[0]", ""},
		{"a plus word over a new name", `typeset -i +x s; s=1+2; echo "[$s]"`, `[1+2]`, ""},
		{"a valueless new name", `typeset z; typeset -p z; echo "st=$?"`, `st=0`, ""},
		{"-R", `typeset -R4 w=ab; echo "[$w]"`, `[  ab]`, ""},
		{"-T names a type", `typeset -T P 2>&1; echo "st=$?"`, `st=0`, ""},
		{"-iE is refused", `typeset -iE n=1 2>&1; echo "st=$?"`, kshUsageBlock, ""},
		{"-iL is refused", `typeset -iL4 n=1 2>&1; echo "st=$?"`, kshUsageBlock, ""},
		{"-a with a word declares a scalar", `typeset -a a=word; typeset -p a`, `a=word`, ""},
		{"a value without the letter resets it", `typeset -i n=5; typeset n=abc 2>&1; typeset -p n`, `n=abc`, ""},
		{"a local takes no export", `export E=1; function f { typeset E=2; typeset -p E; }; f`, `E=2`, ""},
		{"-C copies a compound", `typeset -C c=(a=1); typeset -C d=c; echo "[${d.a}]"`, `[1]`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
			if want := readRowLine(c.out); out.String() != want {
				t.Errorf("out %q, want %q", out.String(), want)
			}
			if want := readRowLine(c.errs); errs.String() != want {
				t.Errorf("errs %q, want %q", errs.String(), want)
			}
		})
	}
}
