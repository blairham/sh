// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestEveryDeclarationOperandPathDeclares walks the paths a `declare` line
// takes through the builtin: the function letters, the listings, a bad option,
// the attribute letters under both signs, `-g`, a reference, the containers,
// appends and valueless operands. It reads back what each line left behind.
//
// It exists for #7907, so that the declaration can be split into steps with a
// row standing on each one. A refactor that drops an early stop, a refusal or
// a letter's effect on any path fails a row of its own.
//
// Measured 2026-12-28 on bash 5.3.20 (`/opt/homebrew/bin/bash`) under `env -i
// PATH=/usr/bin:/bin`, invoked as `bash -c` with argv[0] `bash`.
func TestEveryDeclarationOperandPathDeclares(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, out, errs string }{
		{"a value", `declare a=1; echo "[$a] st=$?"`, `[1] st=0`, ""},
		{"-i evaluates the value", `declare -i n=2+3; echo "[$n] st=$?"`, `[5] st=0`, ""},
		{"-i evaluates a later assignment", `declare -i n; n=4*2; echo "[$n]"`, `[8]`, ""},
		{"-x", `declare -x e=1; declare -p e`, `declare -x e="1"`, ""},
		{"-r freezes", `declare -r r=1; r=2; echo "[$r] st=$?"`, "", "bash: line 1: r: readonly variable"},
		{
			"+r is refused", `declare -r r=1; declare +r r; echo "st=$?"`, `st=1`,
			"bash: line 1: declare: r: readonly variable",
		},
		{"+x takes the export off", `export e=1; declare +x e; declare -p e`, `declare -- e="1"`, ""},
		{"-a", `declare -a a=(x y); echo "[${a[1]}] st=$?"`, `[y] st=0`, ""},
		{"-A", `declare -A m=([k]=v); echo "[${m[k]}] st=$?"`, `[v] st=0`, ""},
		{"-n", `v=1; declare -n ref=v; ref=5; echo "[$v] st=$?"`, `[5] st=0`, ""},
		{"+n", `v=1; declare -n ref=v; declare +n ref; echo "[$ref] st=$?"`, `[v] st=0`, ""},
		{"-l", `declare -l s=AbC; echo "[$s]"`, `[abc]`, ""},
		{"-u", `declare -u s=AbC; echo "[$s]"`, `[ABC]`, ""},
		{"-p a name", `declare -i n=3; declare -p n`, `declare -i n="3"`, ""},
		{"-p a missing name", `declare -p nosuch; echo "st=$?"`, `st=1`, "bash: line 1: declare: nosuch: not found"},
		{"-p with a value", `declare -p s=5 2>&1; echo "st=$?"`, "bash: line 1: declare: s=5: not found\nst=1", ""},
		{"+p", `declare -i n=3; declare +p n 2>&1; echo "st=$?"`, "declare -i n=\"3\"\nst=0", ""},
		{"-f", `f() { echo hi; }; declare -f f`, "f () \n{ \n    echo hi\n}", ""},
		{"-F", `f() { echo hi; }; declare -F f`, `f`, ""},
		{"-f a missing function", `declare -f nosuch; echo "st=$?"`, `st=1`, ""},
		{"+f", `f() { :; }; declare +f f; echo "st=$?"`, `st=0`, ""},
		{
			"-fr freezes a function", `f() { :; }; declare -fr f; f() { echo x; } 2>&1; echo "st=$?"`, `st=1`,
			"bash: line 1: f: readonly function",
		},
		{"-Fx lists the exported functions", `f() { :; }; g() { :; }; declare -fx g; declare -Fx`, `declare -fx g`, ""},
		{"-f with -t", `f() { :; }; declare -ft f; echo "st=$?"`, `st=0`, ""},
		{"-g from a function", `f() { declare -g gl=1; }; f; echo "[$gl]"`, `[1]`, ""},
		{"a function's own", `g=0; f() { declare g=1; echo "in[$g]"; }; f; echo "out[$g]"`, "in[1]\nout[0]", ""},
		{
			"a bad name", `declare 1x=2; echo "st=$?"`, `st=1`,
			"bash: line 1: declare: `1x=2': not a valid identifier",
		},
		{
			"a bad name under -x", `declare -x 1x; echo "st=$?"`, `st=1`,
			"bash: line 1: declare: `1x': not a valid identifier",
		},
		{"+= on a scalar", `declare a=x; declare a+=y; echo "[$a]"`, `[xy]`, ""},
		{"+= on an array", `declare -a a=(1); declare a+=(2); echo "[${a[*]}]"`, `[1 2]`, ""},
		{"+= under -i", `declare -i n=1; declare n+=2; echo "[$n]"`, `[3]`, ""},
		{"a valueless name keeps its value", `a=1; declare a; echo "[$a]"`, `[1]`, ""},
		{"a valueless new name", `declare z; declare -p z`, `declare -- z`, ""},
		{
			"a bad option", `declare -Z a 2>&1; echo "st=$?"`,
			"bash: line 1: declare: -Z: invalid option\n" +
				"declare: usage: declare [-aAfFgiIlnrtux] [name[=value] ...] or declare -p [-aAfFilnrtux] [name ...]\n" +
				"st=2",
			"",
		},
		{
			"-M is a bad option here", `declare -M a 2>&1; echo "st=$?"`,
			"bash: line 1: declare: -M: invalid option\n" +
				"declare: usage: declare [-aAfFgiIlnrtux] [name[=value] ...] or declare -p [-aAfFilnrtux] [name ...]\n" +
				"st=2",
			"",
		},
		{"-ir", `declare -ir n=5; n=6 2>&1; echo "[$n]"`, "", "bash: line 1: n: readonly variable"},
		{
			"-p beside a letter filters the listing",
			`declare -i n=1; m=2; s=$(declare -pi); [[ $s == *m=* ]] && echo has-m || echo no-m; [[ $s == *n=\"1\"* ]] && echo has-n`,
			"no-m\nhas-n", "",
		},
		{
			"-g with a literal under a local",
			`y=(9 9); f(){ local y=(5); declare -ga y=(1 2); echo "[${y[@]}]"; }; f; echo "[${y[@]}]"`,
			"[5]\n[1 2]", "",
		},
		{"-g under a call prefix", `f() { declare -g e=3; }; e=1 f; declare -p e`, `declare -- e="3"`, ""},
		{"a literal stored before a later element", `declare -a a=(1 2) a[0]=x; echo "${a[@]}"`, `x 2`, ""},
		{
			"a fatal value ends the line", `f(){ declare -i n=1/0 m=2/0; }; f`,
			"", `bash: line 1: declare: 1/0: division by 0 (error token is "0")`,
		},
		{
			"-n refuses a subscript", `declare -n r[1]=v 2>&1; echo "st=$?"`,
			"bash: line 1: declare: r[1]: reference variable cannot be an array\nst=1", "",
		},
		{"-a with a quoted literal at a subscript", `declare -a a[1]='(x y)'; declare -p a`, `declare -a a=([0]="x" [1]="y")`, ""},
		{"an element", `declare a[1]=x; declare -p a`, `declare -a a=([1]="x")`, ""},
		{
			"a local over a frozen name is refused",
			`readonly x=1; f(){ declare x=5 2>/dev/null; echo "st=$? [$x]"; x=7 2>/dev/null; echo "[$x]"; }; f`,
			"st=1 [1]", "bash: line 1: x: readonly variable",
		},
		{"+n writes the value through", `declare -n foo=bar; declare +n foo=zz; echo "[$bar] [$foo]"`, `[zz] [bar]`, ""},
		{"a letter through a reference", `v=1; declare -n r=v; declare -i r=2+3; declare -p v`, `declare -i v="5"`, ""},
		{
			"a letter over a frozen name is refused", `readonly s=x; declare -i s 2>&1; echo "st=$?"`,
			"bash: line 1: declare: s: readonly variable\nst=1", "",
		},
		{
			"a refused container takes no other letter", `declare -a a; declare -rA a 2>&1; a=(2) 2>&1; echo "[${a[0]}]"`,
			"bash: line 1: declare: a: cannot convert indexed to associative array\n[2]", "",
		},
		{"-rn freezes the reference", `v=1; declare -rn r=v; declare -p r`, `declare -nr r="v"`, ""},
		{
			"-n gives way to a parenthesized value", `declare -n r=(a b) 2>&1; echo "st=$?"; declare -p r`,
			"bash: line 1: declare: r: reference variable cannot be an array\nst=1\ndeclare -a r=([0]=\"a\" [1]=\"b\")", "",
		},
		{"-g past a local", `x=0; f(){ local x=1; declare -g x=2; echo "in[$x]"; }; f; echo "out[$x]"`, "in[1]\nout[2]", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			driver.MainArgs(bashShell(&out, &errs), []string{"bash", "-c", c.src})
			if want := readRowLine(c.out); out.String() != want {
				t.Errorf("out %q, want %q", out.String(), want)
			}
			if want := readRowLine(c.errs); errs.String() != want {
				t.Errorf("errs %q, want %q", errs.String(), want)
			}
		})
	}
}
