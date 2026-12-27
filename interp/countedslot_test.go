// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"strings"
	"testing"

	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// AssignOrErrorOperatorLeavesACountedSlot: Yes has `${a[k]=x}` and `${a[k]?m}`
// leave a counted slot at an indexed array's missing element, which the
// colon-less test finds set and empty, which `${#a[@]}` counts, which `+`
// calls unset and which no listing shows while there is a hole; No leaves the
// element unset for both operators to act on (#7208).
func TestAnAssignOrErrorOperatorAsksWhetherItLeavesACountedSlot(t *testing.T) {
	t.Parallel()
	const src = `a=(p q); echo "<${a[3]=x}>" ${#a[@]} "${!a[@]}" "<${a[3]-u}><${a[3]+s}>"; ` +
		`echo "<${a[5]?m}>" ${#a[@]}`
	for _, tc := range []struct {
		a      Answer
		want   string
		refuse bool
	}{
		{Yes, "<> 3 0 1 <><>\n<> 4\n", false},
		{No, "<x> 3 0 1 3 <x><s>\n", true},
	} {
		s := testSemantics()
		s.ArraysAreSparse = Yes
		s.AssignOrErrorOperatorLeavesACountedSlot = tc.a
		out, st := runSlot(t, src, s)
		if !strings.HasPrefix(out, tc.want) || (st != 0) != tc.refuse {
			t.Errorf("answered %v: got %q status %d, want %q, refused %v", tc.a, out, st, tc.want, tc.refuse)
		}
	}
}

// A slot is listed, as an element holding nothing, exactly where the elements
// and slots together are every position from the first: then the keys, the
// words and the count all take it in. And a write fills it, an unset takes it
// away, and the append lands past it.
func TestACountedSlotIsListedOnlyWhereItLeavesNoHole(t *testing.T) {
	t.Parallel()
	s := testSemantics()
	s.ArraysAreSparse = Yes
	s.AssignOrErrorOperatorLeavesACountedSlot = Yes
	for _, tc := range []struct{ src, want string }{
		{`a=(p q); : ${a[2]=x}; echo ${#a[@]} "${!a[@]}"; printf '[%s]' "${a[@]}"`, "3 0 1 2\n[p][q][]"},
		{`a=(p q); : ${a[3]=x}; printf '[%s]' "${a[@]}"; a+=(r); echo " ${!a[@]}" ${#a[@]}`, "[p][q] 0 1 4 4\n"},
		{`a=(p q); : ${a[3]=x}; a[3]=z; echo ${#a[@]} "${!a[@]}" "${a[3]}"`, "3 0 1 3 z\n"},
		{`a=(p q); : ${a[3]=x}; unset 'a[3]'; echo ${#a[@]} "${!a[@]}"`, "2 0 1\n"},
		{`a=(p q); : ${a[3]=x}; echo "<${a[3]:-d}>" "<${a[3]:=y}>" ${#a[@]} "${!a[@]}"`, "<d> <y> 3 0 1 3\n"},
		{`a=(p q); : ${a[5]=x}; echo "<${a[-1]-u}>"`, "<>\n"},
		{`a=(p q); : ${a[3]=x}; ( echo ${#a[@]} ); b=("${a[@]}"); echo ${#b[@]}`, "3\n2\n"},
	} {
		if out, st := runSlot(t, tc.src, s); out != tc.want || st != 0 {
			t.Errorf("%s:\n got %q status %d\nwant %q", tc.src, out, st, tc.want)
		}
	}
}

// Slots and no element read as one key and no words, wherever the slots
// stand; and the first position of an array that has never held anything is
// the one place the operator stays ordinary.
func TestSlotsWithNoElementAreOneKeyAndNoWords(t *testing.T) {
	t.Parallel()
	s := testSemantics()
	s.ArraysAreSparse = Yes
	s.AssignOrErrorOperatorLeavesACountedSlot = Yes
	for _, tc := range []struct{ src, want string }{
		{`unset a; : ${a[1]=x} ${a[3]=x}; set -- "${a[@]}"; echo $# ${#a[@]} "${!a[@]}"`, "0 2 0\n"},
		{`unset a; echo "<${a[0]=x}>" "$a"`, "<x> x\n"},
		{`unset a; : ${a[1]=x}; echo "<${a[0]?m}>" ${#a[@]}`, "<> 2\n"},
		{`a=(p); unset 'a[0]'; echo "<${a[0]?m}>" ${#a[@]}`, "<> 1\n"},
	} {
		if out, st := runSlot(t, tc.src, s); out != tc.want || st != 0 {
			t.Errorf("%s:\n got %q status %d\nwant %q", tc.src, out, st, tc.want)
		}
	}
}

// The question is put only where the element is missing and the operator is
// `=` or `?`: an element that is there, `-`, `+`, `:=` and a plain read never
// raise it, so a vector that leaves it open still runs them.
func TestOnlyAMissingElementUnderTheOperatorAsksAboutTheSlot(t *testing.T) {
	t.Parallel()
	s := testSemantics()
	s.ArraysAreSparse = Yes
	s.AssignOrErrorOperatorLeavesACountedSlot = Unspecified
	const src = `a=(p q); : ${a[0]=x} ${a[1]?e} ${a[3]:=v} ${a[5]-d} ${a[6]+s} ${a[7]}; echo "${a[*]}" ${#a[@]}`
	if out, st := runSlot(t, src, s); out != "p q v 3\n" || st != 0 {
		t.Errorf("got %q status %d, want the expansions made and nothing asked", out, st)
	}
}

// runSlot is run() under s with `${!a[@]}` enabled by name, the one construct
// these rows need beyond the core grammar.
func runSlot(t *testing.T, src string, s Semantics) (string, int) {
	t.Helper()
	return runGrammar(t, src, func(d *syntax.Dialect) {
		d.ParamIndirection = true
		d.ParamIndirectionPrefixListing = true
	}, withSem(s))
}
