// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A declaration's operands are stored before its redirections are opened, in
// the cell the declaration makes and with its container letters, and only the
// other letters wait for the utility behind them. Measured 2026-12-28 on
// ksh93u+ 2012-08-01 (`/bin/ksh`) from script files and `-c`, five runs each,
// where this shell left every name as it was (#8053). See
// interp/declarationstoredahead.go.
func TestADeclarationIsStoredAheadOfItsRedirections(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		// The issue's rows.
		{"a compound", `command typeset c=(a=1) >/nope/x; echo "[${c.a}]"`, "[1]\n"},
		{
			"a function's local compound",
			`function f { command typeset c=(a=1) >/nope/x; typeset -p c; }; c=(z=9); f; typeset -p c`,
			"typeset -C c=(a=1)\ntypeset -C c=(z=9)\n",
		},
		{"a table letter", `command typeset -A m=(p=1) >/nope/x; typeset -p m`, "typeset -A m=([0]=(p=1))\n"},
		{"an indexed letter", `command typeset -a e=(1 2) >/nope/x; echo "[${e[@]}]"`, "[1 2]\n"},
		{"a compound letter", `command typeset -C k=(a=1) >/nope/x; typeset -p k`, "typeset -C k=(a=1)\n"},
		// The scalar half, which is the axis.
		{"a scalar", `x=0; command typeset x=1 >/nope/x; echo "[$x]"`, "[1]\n"},
		{"a substitution's value", `command typeset w=$(echo W) >/nope/x; echo "[$w]"`, "[W]\n"},
		{
			"a POSIX-form function's scalar",
			`f() { command typeset y=1 >/nope/x; echo "in [$y]"; }; y=0; f; echo "[$y]"`, "in [1]\n[1]\n",
		},
		{
			"a function-form local scalar",
			`function f { command typeset x=1 >/nope/x; typeset -p x; }; x=g; f; typeset -p x`, "x=1\nx=g\n",
		},
		// The letters that wait: the integer is not evaluated, the case not
		// folded, the name not frozen.
		{"an integer letter waits", `command typeset -i n=1+1 >/nope/x; typeset -p n`, "n=1+1\n"},
		{"a case letter waits", `command typeset -u z=abc >/nope/x; echo "[$z]"`, "[abc]\n"},
		{
			"the readonly letter waits",
			`command typeset -r r=(a=1) >/nope/x; r.a=2; echo "st=$? [${r.a}]"`, "st=0 [2]\n",
		},
		{"a numbered letter waits", `command typeset -L 1 l=abc >/nope/x; echo "[$l]"`, "[abc]\n"},
		// A bare word is the utility's, which never ran: nothing refuses it.
		{"a bare word waits", `command typeset q=AB 3 >/nope/x; echo "st=$? [$q]"`, "st=1 [AB]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out, _ := runKsh(t, t.TempDir(), c.src)
			if rest, failed := withoutTheOpenFailure(out); failed != 1 || rest != c.want {
				t.Errorf("got %q (%d failed opens), want %q after one", out, failed, c.want)
			}
		})
	}
}

// Where the redirections open, the store still stood outside them: a compound
// body's substitution writes to the stream the command was given, and its
// member's trace line is written there ahead of the command's own. The
// controls: the same lines with nothing redirected, and the letters that wait
// still landing once the redirection is open.
func TestADeclarationsStoreStandsOutsideItsRedirections(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		{"a member's substitution", `typeset c=(a=$(echo S >&2)) 2>/dev/null; echo after`, "S\nafter\n"},
		{
			"the trace",
			`set -x; typeset c=(a=1) 2>/dev/null`,
			"+ c.a=1\n+ typeset c\n+ 2> /dev/null\n",
		},
		{
			"the trace over a failed open",
			`set -x; typeset c=(a=1) >/nope/x`,
			"+ c.a=1\n+ typeset c\n+ ksh: /nope/x: cannot create [No such file or directory]\n",
		},
		{"the control, nothing redirected", `typeset c=(a=$(echo S >&2)); echo "${c.a}"`, "S\n\n"},
		{"an integer lands behind an open", `typeset -i n=1+1 >/dev/null; typeset -p n`, "typeset -i n=2\n"},
		{
			"a bare word is refused behind an open",
			`command typeset -El 3 c=1.5 2>&1; echo "st=$? [$c]"`,
			"ksh: typeset: 3: invalid variable name\nst=1 [1.5]\n",
		},
		{
			"a local lands behind an open",
			`function f { typeset -u x=abc >/dev/null; typeset -p x; }; x=g; f; echo "$x"`,
			"typeset -u x=ABC\ng\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, _ := runKsh(t, t.TempDir(), c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
