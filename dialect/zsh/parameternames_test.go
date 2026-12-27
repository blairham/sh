// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"slices"
	"testing"

	"github.com/blairham/sh/interp"
)

// The keys-only reading of `$parameters` has to be the view's keys exactly,
// across the kinds of name the view treats differently: an ordinary scalar,
// an integer, an array, an association, a readonly, one declared holding
// nothing under TYPESET_TO_UNSET (which `${(t)v}` describes and zsh 5.9.3
// leaves out of the keys all the same, measured 2026-12-26), one unset
// again (not described), and the shell's own produced parameters.
func TestTheParameterNamesAreTheViewsKeys(t *testing.T) {
	r, out, run := functionNamesRunner(t)
	run("plain=1\ninteger i=2\narr=(a b)\ntypeset -A tab=(k v)\nreadonly RO=1\n" +
		"setopt typesettounset\ntypeset held\ngone=1\nunset gone\n")
	if out.Len() > 0 {
		t.Fatalf("setting up wrote %q", out.String())
	}
	view := zshParametersView(r)
	viewKeys := make([]string, 0, len(view))
	for k := range view {
		viewKeys = append(viewKeys, k)
	}
	slices.Sort(viewKeys)
	names := zshParameterNames(r)
	if !slices.Equal(names, viewKeys) {
		t.Errorf("zshParameterNames differs from the view's keys\n names: %q\n view:  %q", names, viewKeys)
	}
	// The controls: the view has to hold the names the rows are about, and
	// not the one unset again, or the comparison above is between two lists
	// that agree by leaving the same thing out.
	for _, want := range []string{"plain", "i", "arr", "tab", "RO", "SECONDS", "parameters"} {
		if !slices.Contains(viewKeys, want) {
			t.Errorf("the view's keys lack %q", want)
		}
	}
	if slices.Contains(viewKeys, "gone") || slices.Contains(viewKeys, "held") {
		t.Errorf("the view's keys %q hold `gone` or `held`, which zsh does not list", viewKeys)
	}
}

// The same agreement read from a script, inside a function, so a local, a
// local hiding an outer value and a local declared holding nothing are among
// the names: `${(k)parameters}` and `${parameters[(I)*]}` take the keys-only
// route and `${(kv)parameters}` builds the table, and all three list the same
// names in the same order. `${(v)parameters[(I)xint]}` asks a key search for
// values, which the keys-only route cannot answer, so it is the control that
// the whole table still answers where it must.
func TestTheParameterKeysAgreeInsideAFunction(t *testing.T) {
	_, out, run := functionNamesRunner(t)
	run(`outer=1; xglobal=1
f() {
  local xlocal=2 outer=3
  local xempty
  integer xint=4
  local -a k i kv
  k=(${(k)parameters})
  i=(${parameters[(I)*]})
  kv=()
  for n v in "${(@kv)parameters}"; do kv+=($n); done
  [[ ${(j: :)k} == ${(j: :)kv} ]] && print k-agrees
  [[ ${(j: :)i} == ${(j: :)kv} ]] && print i-agrees
  (( ${#k} == ${#kv} && ${#k} > 100 )) && print counts-agree
  print -r -- ${(o)parameters[(I)x*]}
  print -r -- ${parameters[(i)xe*]}
  print -r -- ${(v)parameters[(I)xint]}
  print -r -- ${(kv)parameters[(I)xint]}
}
f
`)
	want := "k-agrees\ni-agrees\ncounts-agree\n" +
		"xempty xglobal xint xlocal\n" +
		"xempty\n" +
		"integer-local\n" +
		"xint integer-local\n"
	if got := out.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// A key search and a `(k)` describe no parameter: neither produces the
// table. The counter is the assertion, as in
// TestReadingTheFunctionNamesRendersNoBody — an answer that happens to be
// right does not say which route made it. This is the cost #6363 measured:
// `${#parameters[(I)POWERLEVEL9K_*]}` described every parameter in the shell
// to count the few that matched.
func TestAKeySearchOfTheParametersBuildsNoTable(t *testing.T) {
	r, out, run := functionNamesRunner(t)
	whole := 0
	view := r.AssocProducer("parameters")
	if view == nil {
		t.Fatal("no whole-table producer registered for parameters")
	}
	r.SetDynamicAssoc("parameters", func(r *interp.Runner) interp.AssocArray {
		whole++
		return view(r)
	})
	run("POWERLEVEL9K_A=1 POWERLEVEL9K_B=2\n" +
		`print -r -- ${#parameters[(I)POWERLEVEL9K_*]} ${parameters[(i)POWERLEVEL9K_*]}` + "\n" +
		`print -r -- ${${(k)parameters}[(I)POWERLEVEL9K_B]}` + "\n")
	if got, want := out.String(), "2 POWERLEVEL9K_A\n"; len(got) < len(want) || got[:len(want)] != want {
		t.Errorf("the search printed %q, want it to start %q", got, want)
	}
	if whole != 0 {
		t.Errorf("a key search produced the whole table %d times, want 0", whole)
	}
	// The control: a search that wants the values still goes through the
	// wrapper, so the zero above is the keys route and not a wrapper nothing
	// calls.
	run(`: ${(v)parameters[(I)POWERLEVEL9K_*]}` + "\n")
	if whole == 0 {
		t.Error("`${(v)parameters[(I)…]}` did not reach the whole-table producer: the count above proves nothing")
	}
}

// The names are kept sorted between reads (#6363), so every read here comes
// after an earlier one has built that list, and each step changes what the
// shell has in a way the list must follow: a name made, unset and made again,
// a local pushed and popped and unset inside its call, a `-g` from a
// function, an association and an array local to a call, the shell's own
// produced parameters, a subshell's name that must not outlive it, a
// function (not a parameter), and a name the environment brings in after the
// list was built and `unset` then takes away. Each name is `+` where
// `${(k)parameters}` lists it, with `!` where `${(t)name}` disagrees.
//
// Measured 2026-12-27 against zsh 5.9.3 with the same script as a file under
// `-f`, `BORNX=1` in its environment; its output is byte for byte the want
// below, the three `!` rows included.
func TestTheParameterNamesFollowTheShellBetweenReads(t *testing.T) {
	r, out, run := functionNamesRunner(t)
	run(`chk() {
  local x s= l t
  for x; do
    (( ${${(k)parameters}[(Ie)$x]} )) && l=+ || l=-
    [[ -n ${(tP)x} ]] && t=+ || t=-
    s+=" $l$x"; [[ $l == $t ]] || s+='!'
  done
  print -r -- ${s# }
}
chk pa pb
pa=1; chk pa
unset pa; chk pa
pa=2; chk pa
f() { local pl=1 pa=3; chk pl pa; unset pl; chk pl; }
f; chk pl pa
g() { typeset -g pg=1; local -a la=(x); typeset -A lt=(k v); chk pg la lt; }
g; chk pg la lt
chk RANDOM SECONDS parameters
( pc=1; chk pc ); chk pc
f2() { :; }; chk f2
chk BORNX
`)
	// A new environment slice, after the list was built from the old one.
	r.Env = append(slices.Clone(r.Env), "BORNX=1")
	run("chk BORNX\nunset BORNX; chk BORNX\n")
	want := "+pa! -pb\n+pa\n+pa!\n+pa\n" +
		"+pl +pa\n-pl\n-pl +pa\n" +
		"+pg +la +lt\n+pg -la +lt!\n" +
		"+RANDOM +SECONDS +parameters\n" +
		"+pc\n-pc\n-f2\n" +
		"-BORNX\n+BORNX\n-BORNX\n"
	if got := out.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
