// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A prefix assignment in a `function` body to that body's own local, in front
// of a builtin or a function, is kept after the command and exported. In
// front of an external command it is put back, and a prefix to a name the
// body does not hold is put back as usual. Measured 2026-12-28 against
// ksh93u+ 2012-08-01 (`/bin/ksh`) from script files, five runs a row, every
// run identical (#7997). This shell put every one of them back.
//
// The rule is "whether the running body holds the name as its own local
// decides". The minimal pair is the first two rows. #7966 is the reference
// rows: a prefix over the body's unaimed reference aims it, and the aim is
// kept. See interp.Semantics.PrefixToTheCallsOwnLocalPersists.
func TestAPrefixToAFunctionBodysOwnLocalIsKept(t *testing.T) {
	t.Parallel()
	const g = `function g { :; }; `
	for _, c := range []struct{ name, src, want string }{
		{"the pair: its own local", `function f { typeset y=1; y=2 echo hi; echo "y=$y"; typeset -p y; }; f`, "hi\ny=2\ntypeset -x y=2\n"},
		{"the pair: a global", `y=1; function f { y=2 echo hi; echo "y=$y"; }; f; echo "out=$y"`, "hi\ny=1\nout=1\n"},
		{"the top level", `y=1; y=2 echo hi; echo "y=$y"`, "hi\ny=1\n"},
		{"exported to a child", `function f { typeset y=1; y=2 true; /usr/bin/printenv y; }; f`, "2\n"},
		{"an external puts it back", `function f { typeset y=1; y=2 /usr/bin/printenv y; typeset -p y; }; f`, "2\ny=1\n"},
		{"a special builtin exports nothing", `function f { typeset y=1; y=2 :; typeset -p y; }; f`, "y=2\n"},
		{"command", `function f { typeset y=1; y=2 command true; echo "y=$y"; }; f`, "y=2\n"},
		{"read", `function f { typeset y=1; y=2 read r <<< q; echo "y=$y"; }; f`, "y=2\n"},
		{"a function", g + `function f { typeset y=1; y=2 g; typeset -p y; }; f`, "typeset -x y=2\n"},
		{"a function sees it", `function g { echo "g=$y"; }; function f { typeset y=1; y=2 g; echo "f=$y"; }; f`, "g=2\nf=2\n"},
		{"a POSIX-form function", `g() { :; }; function f { typeset y=1; y=2 g; echo "y=$y"; }; f`, "y=2\n"},
		{"the global is untouched", `y=0; function f { typeset y=1; y=2 echo hi; echo "y=$y"; }; f; echo "out=$y"`, "hi\ny=2\nout=0\n"},
		{"a caller's local is not the body's", `function g { typeset y=1; f; echo "g=$y"; }; function f { y=2 echo hi; echo "f=$y"; }; g; echo "out=${y-unset}"`, "hi\nf=\ng=1\nout=unset\n"},
		{"a POSIX-form body under a function body", `function g { f; }; f() { typeset y=1; y=2 true; typeset -p y; }; g`, "typeset -x y=2\n"},
		{"a typed local keeps its type", `function f { typeset -i y=1; y=1+1 echo hi; echo "y=$y"; }; f`, "hi\ny=2\n"},
		{"an append", `function f { typeset y=1; y+=2 echo hi; echo "y=$y"; }; f`, "hi\ny=12\n"},
		{"two names", `function f { typeset y=1 z=1; y=2 z=3 echo hi; echo "y=$y z=$z"; }; f`, "hi\ny=2 z=3\n"},
		{"an element", `function f { typeset -a y=(a b); y[1]=Z true; typeset -p y; }; f`, "typeset -x -a y=(a Z)\n"},
		{"an associative element", `function f { typeset -A y=([k]=v); y[k]=Z true; typeset -p y; }; f`, "typeset -x -A y=([k]=Z)\n"},
		{"a subshell keeps it to itself", `function f { typeset y=1; ( y=2 true; echo "sub y=$y" ); echo "y=$y"; }; f`, "sub y=2\ny=1\n"},
		{"#7966: the issue's row", `x=5; function f { typeset -n x; x=x echo hi; echo "in=$x"; }; f; echo st=$?`, "hi\nin=5\nst=0\n"},
		{"#7966: a reference is aimed and exported", `v=7; function f { typeset -n x; x=v echo hi; typeset -p v x; /usr/bin/printenv x; }; f`, "hi\nv=7\ntypeset -n -x x=v\nv\n"},
		{"#7966: an aimed reference writes through", `w=1; function f { typeset -n x=w; x=v echo hi; typeset -p w x; }; f`, "hi\ntypeset -x w=v\ntypeset -n x=w\n"},
		{"#7966: no global", `function f { typeset -n x; x=x echo hi; typeset -p x; echo "in=$x"; }; f`, "hi\ntypeset -n -x x=x\nin=\n"},
		{"#7966: a special builtin is still refused", `x=5; function f { typeset -n x; x=x :; echo "in=$x"; }; f; echo st=$?`, "p.sh[1]: f: line 1: x: global reference cannot refer to local variable\nst=1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
