// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestWarnCreateGlobalNamesANumberArithmeticMade pins the word the lint uses
// for a name arithmetic declares as it creates it. Measured 2026-10-02 on zsh
// 5.9.2 under `-f` (#5155).
func TestWarnCreateGlobalNamesANumberArithmeticMade(t *testing.T) {
	t.Parallel()
	got, _ := runZshOnPath(t, t.TempDir(),
		"f(){ setopt warncreateglobal; (( g=1.5 )); let h=2; x=$(( q=3 )); (( z++ )); s=1 }; f")
	want := "f: numeric parameter g created globally in function f\n" +
		"f: numeric parameter h created globally in function f\n" +
		"f: numeric parameter q created globally in function f\n" +
		"f: scalar parameter x created globally in function f\n" +
		"f: numeric parameter z created globally in function f\n" +
		"f: scalar parameter s created globally in function f\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// An arithmetic write to an associative array's element, inside a function
// running with warn_nested_var, names the *key* as though it were a parameter
// set in an enclosing scope — whatever the key, whatever the operator, a
// `local` of that name or not, and wherever the table lives (#6480). Measured
// 2026-12-01 on zsh 5.9.2 under `-f`; the plain route, warn_create_global
// alone and the top level write nothing.
func TestWarnNestedVarNamesTheKeyAnArithmeticElementWriteUses(t *testing.T) {
	t.Parallel()
	const on = "setopt localoptions warn_nested_var; "
	for _, c := range []struct{ src, want string }{
		{
			"typeset -A h; h=(k 1); f(){ " + on + "(( h[k]=3 )); (( h[zz]++ )); let 'h[k]+=1' }; f",
			"f: numeric parameter k set in enclosing scope in function f\n" +
				"f: numeric parameter zz set in enclosing scope in function f\n" +
				"f: numeric parameter k set in enclosing scope in function f\n",
		},
		{
			"typeset -A h; h=(k 1); f(){ " + on + "local k; (( h[(e)k]=3 )) }; f",
			"f: numeric parameter k set in enclosing scope in function f\n",
		},
		{
			"f(){ " + on + "typeset -A h; h=(k 1); (( h[k]=3 )) }; f",
			"f: numeric parameter k set in enclosing scope in function f\n",
		},
		{"typeset -A h; h=(k 1); f(){ " + on + "h[k]=3 }; f", ""},
		{"typeset -A h; h=(k 1); f(){ setopt localoptions warn_create_global; (( h[k]=3 )) }; f", ""},
		{"setopt warn_nested_var; typeset -A h; h=(k 1); (( h[k]=3 ))", ""},
	} {
		got, _ := runZshOnPath(t, t.TempDir(), c.src)
		if got != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.src, got, c.want)
		}
	}
}
