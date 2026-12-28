// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestEveryDeclarationOperandPathDeclares walks the paths a `typeset` line
// takes through the builtin: the function letters and their marks, `-m` under
// both signs, the tie, the hide letters, the listings, the number and width
// letters, a bad name, a plus word, and a kind letter over a special parameter
// or an array literal. It reads back what each line left behind.
//
// It exists for #7907, so that the declaration can be split into steps with a
// row standing on each one. A refactor that drops an early stop, a refusal or
// a letter's effect on any path fails a row of its own.
//
// Measured 2026-12-28 on zsh 5.9.3 (`/opt/homebrew/bin/zsh`) under `env -i
// PATH=/usr/bin:/bin`, invoked as `zsh -f -c` with argv[0] `zsh`.
func TestEveryDeclarationOperandPathDeclares(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, out, errs string }{
		{"a value", `typeset a=1; echo "[$a] st=$?"`, `[1] st=0`, ""},
		{"-i evaluates the value", `typeset -i n=2+3; echo "[$n] st=$?"`, `[5] st=0`, ""},
		{"-F", `typeset -F 2 x=1.5; echo "[$x]"`, `[1.50]`, ""},
		{"-x", `typeset -x e=1; typeset -p e`, `export e=1`, ""},
		{"+x takes the export off", `export e=1; typeset +x e; typeset -p e`, `typeset e=1`, ""},
		{"-r freezes", `typeset -r r=1; (r=2) 2>&1; echo "[$r]"`, "zsh:1: read-only variable: r\n[1]", ""},
		{"-a", `typeset -a a; a=(x y); echo "[${a[2]}]"`, `[y]`, ""},
		{"-A", `typeset -A m; m=(k v); echo "[${m[k]}]"`, `[v]`, ""},
		{"-l", `typeset -l s=AbC; echo "[$s]"`, `[abc]`, ""},
		{"-u", `typeset -u s=AbC; echo "[$s]"`, `[ABC]`, ""},
		{"-p a name", `typeset -i n=3; typeset -p n`, `typeset -i n=3`, ""},
		{"-p a missing name", `typeset -p nosuch; echo "st=$?"`, `st=1`, "zsh:typeset:1: no such variable: nosuch"},
		{"-p with a value", `typeset -p s=5; echo "st=$?"`, `st=1`, "zsh:typeset:1: no such variable: s"},
		{"+p", `typeset -i n=3; typeset +p n; echo "st=$?"`, "typeset -i n=3\nst=0", ""},
		{"-f", `f() { echo hi; }; typeset -f f`, "f () {\n\techo hi\n}", ""},
		{"+f", `f() { echo hi; }; typeset +f f`, `f`, ""},
		{"functions", `f() { echo hi; }; functions f`, "f () {\n\techo hi\n}", ""},
		{"-fu marks a name", `typeset -fu nm; functions -u`, "nm () {\n\t# undefined\n\tbuiltin autoload -X\n}", ""},
		{"+fu is refused", `typeset +fu nm 2>&1; echo "st=$?"`, "zsh:typeset:1: invalid option(s)\nst=1", ""},
		{"-t marks a function", `f() { :; }; functions -t f; functions -t`, "f () {\n\t# traced\n\t:\n}", ""},
		{"-t over a missing function", `functions -t f nosuch 2>&1; echo "st=$?"`, `st=1`, ""},
		{"-m", `ab=1 ac=2 b=3; typeset -m 'a?'`, "ab=1\nac=2", ""},
		{"+m", `ab=1 ac=2; typeset +m 'a?'`, "ab\nac", ""},
		{"-T ties", `typeset -T FOO foo; foo=(a b); echo "[$FOO]"`, `[a:b]`, ""},
		{
			"+T is refused", `typeset -T FOO foo; typeset +T FOO 2>&1; echo "st=$?"`,
			"zsh:typeset:1: use unset to remove tied variables", "",
		},
		{"-pT", `typeset -T FOO foo; foo=(a b); typeset -pT FOO`, `typeset -T FOO foo=( a b )`, ""},
		{
			"a kind letter over a special parameter", `typeset -i path=(1 2) 2>&1; echo "st=$?"`,
			"zsh:typeset:1: path: can't change type of a special parameter", "",
		},
		{"a local takes no export", `export E=1; f(){ typeset E=2; typeset -p E; }; f`, `typeset E=2`, ""},
		{"a deferred name is listed", `typeset funcstack; echo "st=$?"`, "funcstack\nst=0", ""},
		{
			"+pT is refused as +T is", `typeset -T FOO foo; typeset +pT FOO 2>&1; echo "st=$?"`,
			"zsh:typeset:1: use unset to remove tied variables", "",
		},
		{"-H", `typeset -H h=secret; typeset h`, `h=secret`, ""},
		{"-h", `typeset -h hh=1; typeset -p hh`, `typeset hh=1`, ""},
		{"-g from a function", `f() { typeset -g gl=1; }; f; echo "[$gl]"`, `[1]`, ""},
		{"a function's own", `g=0; f() { typeset g=1; echo "in[$g]"; }; f; echo "out[$g]"`, "in[1]\nout[0]", ""},
		{"a bad name", `typeset ':' 2>&1; echo "st=$?"`, "zsh:typeset:1: not valid in this context: :", ""},
		{
			"a bad name before a good one", `typeset ':' ok=1 2>&1; echo "st=$? [$ok]"`,
			"zsh:typeset:1: not valid in this context: :", "",
		},
		{"-iF", `typeset -iF n=1 2>&1; echo "st=$?"`, `st=0`, ""},
		{"-iL with a number", `typeset -iL 3 n=1 2>&1; echo "[$n] st=$?"`, `[3#1] st=0`, ""},
		{"-R", `typeset -R 4 w=ab; echo "[$w]"`, `[  ab]`, ""},
		{"a valueless new name", `typeset z; typeset -p z`, `typeset z=''`, ""},
		{"a plus word over a new name", `typeset -i +x s; s=1+2; echo "[$s]"`, `[3]`, ""},
		{"-a with a literal", `typeset -a arr=(1 2); echo "[${arr[2]}]"`, `[2]`, ""},
		{
			"-i over a literal is refused", `typeset -i arr=(1 2) 2>&1; echo "st=$?"`,
			"zsh:typeset:1: arr: inconsistent type for assignment", "",
		},
		{
			"-a over a special parameter is refused", `typeset -a SECONDS 2>&1; echo "st=$?"`,
			"zsh:typeset:1: SECONDS: can't change type of a special parameter", "",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			driver.MainArgs(zshWriting(&out, &errs), []string{"zsh", "-f", "-c", c.src})
			if want := readRowLine(c.out); out.String() != want {
				t.Errorf("out %q, want %q", out.String(), want)
			}
			if want := readRowLine(c.errs); errs.String() != want {
				t.Errorf("errs %q, want %q", errs.String(), want)
			}
		})
	}
}
