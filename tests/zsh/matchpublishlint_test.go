// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestAPublishedMatchIsAnAssignmentTheScopeLintsJudge: each publish of a match
// is an assignment, and warn_create_global and warn_nested_var judge it like
// any other (#7995). `match`, `mbegin` and `mend` are array stores, `MATCH` a
// scalar one, and `MBEGIN` and `MEND` integer ones — so their word is
// `numeric`, and a name the store makes is an integer. Every answer is real
// zsh 5.9.3's, measured 2026-12-28 under `-f -c`, five runs per row, all
// identical.
func TestAPublishedMatchIsAnAssignmentTheScopeLintsJudge(t *testing.T) {
	t.Parallel()
	const (
		create = "setopt warncreateglobal extendedglob; "
		nested = "setopt warnnestedvar extendedglob; "
		arrays = "f: array parameter match created globally in function f\n" +
			"f: array parameter mbegin created globally in function f\n" +
			"f: array parameter mend created globally in function f\n"
		setArrays = "f: array parameter match set in enclosing scope in function f\n" +
			"f: array parameter mbegin set in enclosing scope in function f\n" +
			"f: array parameter mend set in enclosing scope in function f\n"
	)
	for _, c := range []struct{ src, want string }{
		// The pair: the same match, and a `local` in front silencing it.
		{create + "f(){ [[ ab = (#b)(a)(b) ]] }; f", arrays},
		{create + "f(){ local -a match mbegin mend; [[ ab = (#b)(a)(b) ]] }; f", ""},
		// A `local` in a caller is not this call's, so two of three warn.
		{
			create + "g(){ [[ ab = (#b)(a)b ]] }; f(){ local -a match; g }; f",
			"g: array parameter mbegin created globally in function g\n" +
				"g: array parameter mend created globally in function g\n",
		},
		// The substitution's publish is the same assignment.
		{create + "f(){ local x=ab; : ${x/(#b)(a)/<>} }; f", arrays},
		// Nothing published, nothing judged: no group, and no match.
		{create + "f(){ [[ ab = (#b)ab ]] }; f", ""},
		{create + "f(){ [[ ab = (#b)(x)b ]] }; f", ""},
		// A name standing outside the call is the other sentence.
		{
			nested + "match=(); f(){ [[ ab = (#b)(a)b ]] }; f",
			"f: array parameter match set in enclosing scope in function f\n",
		},
		// One publish per match, even where the replacement expands nothing.
		{
			"setopt warnnestedvar warncreateglobal extendedglob; f(){ local x=abc; : ${x//(#b)(?)/-} }; f",
			arrays + setArrays + setArrays,
		},
		// The positions are numeric whatever the name held.
		{
			create + "f(){ [[ ab = (#m)ab ]] }; f",
			"f: scalar parameter MATCH created globally in function f\n" +
				"f: numeric parameter MBEGIN created globally in function f\n" +
				"f: numeric parameter MEND created globally in function f\n",
		},
		{
			nested + "MBEGIN=x; f(){ [[ ab = (#m)ab ]] }; f",
			"f: numeric parameter MBEGIN set in enclosing scope in function f\n",
		},
	} {
		got, _ := runZshOnPath(t, t.TempDir(), c.src)
		if got != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.src, got, c.want)
		}
	}
}

// TestAMatchPositionIsAnIntegerTheStoreMakes: `(#m)` stores `MBEGIN` and
// `MEND` as integers, so a name the store makes carries the attribute, and an
// existing scalar keeps what it had (#7995). Real zsh 5.9.3, `-f -c`, five
// runs per row.
func TestAMatchPositionIsAnIntegerTheStoreMakes(t *testing.T) {
	t.Parallel()
	const on = "setopt extendedglob; "
	for _, c := range []struct{ src, want string }{
		{
			on + "[[ ab = (#m)ab ]]; typeset -p MATCH MBEGIN MEND",
			"typeset MATCH=ab\ntypeset -i MBEGIN=1\ntypeset -i MEND=2\n",
		},
		{on + "[[ ab = (#m)ab ]]; MBEGIN=1+2; print $MBEGIN", "3\n"},
		{on + "MBEGIN=x; [[ ab = (#m)ab ]]; typeset -p MBEGIN", "typeset MBEGIN=1\n"},
		{on + "typeset -a MBEGIN; [[ ab = (#m)ab ]]; typeset -p MBEGIN", "typeset -i MBEGIN=1\n"},
		{on + "typeset -A MEND; MEND[k]=1; [[ ab = (#m)ab ]]; typeset -p MEND", "typeset -i MEND=2\n"},
	} {
		got, _ := runZshOnPath(t, t.TempDir(), c.src)
		if got != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.src, got, c.want)
		}
	}
}
