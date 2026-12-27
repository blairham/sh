// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// TestAnAssignOrErrorOperatorLeavesACountedSlot: `${a[k]=x}` and `${a[k]?m}`
// at an indexed array's missing element leave a counted slot — set and empty
// to `-`, `=` and `?`, null to the colon forms, unset to `+` and `-v`, counted
// by `${#a[@]}` and listed only where it leaves no hole (#7208). Measured
// 2026-12-26 on ksh93u+ 2012-08-01, `-c`, every row five times.
func TestAnAssignOrErrorOperatorLeavesACountedSlot(t *testing.T) {
	const pq = "typeset -a a=([0]=p [1]=q)\n"
	for _, c := range []struct{ name, src, want string }{
		// The issue's rows.
		{"=", `a=(p q); echo "<${a[3]=x}>"; typeset -p a; echo ${#a[@]} "${!a[@]}"`, "<>\n" + pq + "3 0 1\n"},
		{"?", `a=(p q); echo "<${a[3]?m}>"; typeset -p a; echo ${#a[@]}`, "<>\n" + pq + "3\n"},
		{
			"how it reads",
			`a=(p q); : ${a[3]=x}; echo "<${a[3]-u}><${a[3]+s}><${a[3]:-n}><${#a[3]}>"; [[ -v a[3] ]] && echo v || echo nv`,
			"<><><n><0>\nnv\n",
		},
		{
			":= fills it", `a=(p q); : ${a[3]=x}; echo "<${a[3]:=y}>"; typeset -p a`,
			"<y>\ntypeset -a a=([0]=p [1]=q [3]=y)\n",
		},
		{"set -u reads it", `a=(p q); set -u; : ${a[3]=x}; echo "<${a[3]}>"`, "<>\n"},
		{"a computed subscript", `a=(p q); i=3; : ${a[i+1]=x}; echo ${#a[@]}`, "3\n"},

		// Where it stands among the positions.
		{
			"the append lands past it", `a=(p q); : ${a[3]=x}; a+=(r); typeset -p a; echo ${#a[@]}`,
			"typeset -a a=([0]=p [1]=q [4]=r)\n4\n",
		},
		{"a negative subscript reaches it", `a=(p q); : ${a[5]=x}; echo "<${a[-1]-u}>" ${#a[@]}`, "<> 3\n"},
		{"a write fills it", `a=(p q); : ${a[3]=x}; a[3]=z; typeset -p a`, "typeset -a a=([0]=p [1]=q [3]=z)\n"},
		{
			"unset takes it", `a=(p q); : ${a[3]=x}; unset 'a[3]'; echo ${#a[@]}; typeset -p a`,
			"2\ntypeset -a a=(p q)\n",
		},
		{
			"a subshell carries it, a copy does not",
			`a=(p q); : ${a[3]=x}; ( echo ${#a[@]} ); b=("${a[@]}"); echo ${#b[@]}`, "3\n2\n",
		},
		{"one made in a subshell stays there", `a=(p q); ( : ${a[3]=x} ); echo ${#a[@]}`, "2\n"},

		// Listed, where elements and slots are every position from 0.
		{
			"listed at the end",
			`a=(p q); : ${a[2]=x}; typeset -p a; echo ${#a[@]} "${!a[@]}"; printf '[%s]' "${a[@]}"; echo`,
			"typeset -a a=(p q )\n3 0 1 2\n[p][q][]\n",
		},
		{
			"listed in a hole", `a=(p q); unset 'a[1]'; : ${a[1]=x}; typeset -p a; echo ${#a[@]} "${!a[@]}"`,
			"typeset -a a=(p )\n2 0 1\n",
		},
		{"listed once the hole fills", `typeset -a a; : ${a[1]=x}; a[0]=z; typeset -p a`, "typeset -a a=(z )\n"},
		{
			"two, listed once joined", `a=(p q); : ${a[3]=x} ${a[2]=x}; typeset -p a; echo ${#a[@]}`,
			"typeset -a a=(p q  )\n4\n",
		},
		{"the control: an empty element is quoted", `a=(p q ''); typeset -p a`, "typeset -a a=(p q '')\n"},

		// Slots and no element: one key, no words, `([0]=)`.
		{
			"slots alone",
			`typeset -a a; : ${a[1]=x} ${a[3]=x}; typeset -p a; echo ${#a[@]} "${!a[@]}"; printf '[%s]' "${a[@]}"; echo`,
			"typeset -a a=([0]=)\n2 0\n[]\n",
		},
		{
			"an unset name", `unset a; : ${a[3]=x}; typeset -p a; echo ${#a[@]} "${!a[@]}" "<${a[0]-u}>"`,
			"typeset -a a=([0]=)\n1 0 <u>\n",
		},
		{
			"an element beside them", `typeset -a a; : ${a[1]=x}; a[2]=z; typeset -p a; echo ${#a[@]} "${!a[@]}"`,
			"typeset -a a=([2]=z)\n2 2\n",
		},
		{
			"the last one unset", `typeset -a a; : ${a[3]=x}; unset 'a[3]'; typeset -p a; echo ${#a[@]}`,
			"typeset -a a=([0]=)\n0\n",
		},

		// The first position of an array that never held anything is the
		// one place the operator is ordinary.
		{"declared, at 0", `typeset -a a; echo "<${a[0]=x}>"; typeset -p a`, "<x>\ntypeset -a a=x\n"},
		{"unset, at 0", `unset a; echo "<${a[0]=x}>"; typeset -p a`, "<x>\na=x\n"},
		{
			"emptied, at 0", `a=(p); unset 'a[0]'; echo "<${a[0]?m}>"; echo ${#a[@]}; typeset -p a`,
			"<>\n1\ntypeset -a a=()\n",
		},
		{"a slot made it something", `typeset -a a; : ${a[1]=x}; echo "<${a[0]?m}>" ${#a[@]}`, "<> 2\n"},

		// A scalar becomes the array of its value with the slot past it
		// (#7843), measured 2026-12-27 the same way.
		{"scalar =", `x=s; echo "<${x[1]=y}>"; typeset -p x; echo ${#x[@]}`, "<>\ntypeset -a x=(s )\n2\n"},
		{"scalar ?", `x=s; : ${x[1]?m}; typeset -p x; echo ${#x[@]}`, "typeset -a x=(s )\n2\n"},
		{"scalar, a hole", `x=s; : ${x[2]=y}; typeset -p x; echo ${#x[@]}`, "typeset -a x=([0]=s)\n2\n"},
		{"empty scalar", `x=; : ${x[1]=y}; typeset -p x`, "typeset -a x=('' )\n"},
		{
			"scalar slot reads", `x=s; : ${x[1]=y}; echo "${x[@]}|${!x[@]}|<${x[1]-d}><${x[1]:-d}>"; [[ -v x[1] ]] || echo nv`,
			"s |0 1|<><d>\nnv\n",
		},
		{"scalar slot holds its place", `x=s; : ${x[1]=y}; x+=(t); typeset -p x`, "typeset -a x=(s  t)\n"},
		{"scalar letters stay", `typeset -u x=s; : ${x[1]=y}; typeset -p x`, "typeset -a -u x=(S )\n"},
		{"scalar's own place", `x=s; : ${x[0]=y}; typeset -p x`, "x=s\n"},
		{"scalar :=", `x=s; : ${x[1]:=y}; typeset -p x`, "typeset -a x=(s y)\n"},

		// And a compound, which `a=()` is, becomes an array holding the slot
		// alone, its members staying (#7844).
		{"after a=()", `a=(); echo "<${a[1]=x}>"; typeset -p a; echo ${#a[@]}`, "<>\ntypeset -a a=([0]=)\n1\n"},
		{"after a=(), ?", `a=(); : ${a[3]?m}; typeset -p a; echo ${#a[@]}`, "typeset -a a=([0]=)\n1\n"},
		{"after a=(), two", `a=(); : ${a[2]=x} ${a[1]=y}; typeset -p a; echo ${#a[@]}`, "typeset -a a=([0]=)\n2\n"},
		{"a compound's members", `c=(m=1); : ${c[1]=x}; typeset -p c; echo ${#c[@]} "${c.m}" "${!c.@}"`, "typeset -a c=([0]=)\n1 1 c.m\n"},
		{"a=() at 0", `a=(); : ${a[0]=x}; typeset -p a`, "typeset -C a=()\n"},
		{"a=() then a store", `a=(); a[1]=x; typeset -p a`, "typeset -a a=([1]=x)\n"},

		// The controls: the other operators make nothing.
		{"-, +, :- and a read", `a=(p q); : ${a[3]-x} ${a[4]+x} ${a[5]:-x} "${a[6]}"; echo ${#a[@]}`, "2\n"},
		{":= stores", `a=(p q); : ${a[3]:=x}; typeset -p a`, "typeset -a a=([0]=p [1]=q [3]=x)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}

// TestACountedSlotIsMadeOverAFreeze: the operator stores no value, so the
// slot is made over a readonly name as over any other, and the freeze stays
// on the array it makes. `:=` and a plain store still refuse (#7848).
// Measured 2026-12-27 on ksh93u+ 2012-08-01, `-c`, every row five times.
func TestACountedSlotIsMadeOverAFreeze(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"indexed =", `readonly a=(p); : ${a[3]=x}; typeset -p a; echo ${#a[@]}`, "typeset -r -a a=([0]=p)\n2\n"},
		{"indexed ?", `readonly a=(p); : ${a[3]?m}; typeset -p a; echo ${#a[@]}`, "typeset -r -a a=([0]=p)\n2\n"},
		{"scalar ?", `readonly x=s; echo "<${x[1]?m}>"; typeset -p x`, "<>\ntypeset -r -a x=(s )\n"},
		{"scalar =", `readonly x=s; : ${x[1]=y}; typeset -p x`, "typeset -r -a x=(s )\n"},
		{"scalar's own place, and a hole", `readonly x=s; : ${x[0]=y} ${x[2]=z}; typeset -p x; echo ${#x[@]}`, "typeset -r -a x=([0]=s)\n2\n"},
		{"a name holding nothing", `readonly a; : ${a[1]=x}; typeset -p a`, "typeset -r -a a=([0]=)\n"},
		{"after a=()", `readonly a=(); : ${a[1]=x}; typeset -p a`, "typeset -r -a a=([0]=)\n"},
		{"a compound", `readonly c=(m=1); : ${c[1]=x}; typeset -p c; echo "${c.m}"`, "typeset -r -a c=([0]=)\n1\n"},
		{"an element there already", `readonly a=(p); : ${a[0]=x}; typeset -p a`, "typeset -r -a a=(p)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
	// The controls: a store is still refused, and so is `:=`, which stores.
	for _, src := range []string{
		`readonly a=(p); : ${a[3]:=x}; echo not`,
		`readonly a=(p); : ${a[3]=x}; a[3]=z; echo not`,
		`readonly a; : ${a[0]=x}; echo not`,
	} {
		out, st := runKsh(t, t.TempDir(), src)
		if !strings.Contains(out, "a: is read only\n") || strings.Contains(out, "not") || st == 0 {
			t.Errorf("%s: got %q status %d, want the refusal ending the shell", src, out, st)
		}
	}
}

// TestACountedSlotOutlivesTheName: `unset` of the whole name leaves its slots,
// its kind, its letters and a compound's members, and a literal over the name
// keeps every slot it does not fill. Only a store at the slot's position or
// `unset` of that element takes it away (#7852). Measured 2026-12-27 on
// ksh93u+ 2012-08-01, `-c`, every row five times.
func TestACountedSlotOutlivesTheName(t *testing.T) {
	const slot = "typeset -a a=([0]=)\n"
	for _, c := range []struct{ name, src, want string }{
		{"unset", `a=(p); : ${a[3]=x}; unset a; typeset -p a; echo "<${#a[@]}><${!a[@]}>"; [[ -v a ]] && echo v || echo nv`, slot + "<1><0>\nnv\n"},
		{"unset twice", `a=(p); : ${a[3]=x}; unset a; unset a; typeset -p a`, slot},
		{"how it reads", `a=(p); : ${a[3]=x}; unset a; echo "<${a}><${a[0]-u}><${a[0]+s}>"`, "<><u><>\n"},
		{"an append goes past it", `a=(p); : ${a[3]=x}; unset a; a+=(z); typeset -p a; echo ${#a[@]}`, "typeset -a a=([4]=z)\n2\n"},
		{"an append to slots alone", `typeset -a a; : ${a[3]=x}; a+=(z); typeset -p a`, "typeset -a a=([4]=z)\n"},
		{"a store beside it", `a=(p); : ${a[3]=x}; unset a; a[2]=z; typeset -p a; echo ${#a[@]}`, "typeset -a a=([2]=z)\n2\n"},
		{"the letters stay", `typeset -u a; : ${a[1]=x}; unset a; typeset -p a`, "typeset -a -u a=([0]=)\n"},
		{"in a function", `function f { typeset -a a; : ${a[1]=x}; unset a; typeset -p a; }; f`, slot},
		{"over a scalar", `x=s; : ${x[1]=y}; unset x; typeset -p x; echo ${#x[@]}`, "typeset -a x=([0]=)\n1\n"},
		{
			"a compound's members stay", `c=(m=1 n=2); : ${c[1]=x}; unset c; typeset -p c; echo "${c.m}"; c.m=2; echo "${c.m}"`,
			"typeset -a c=([0]=)\n1\n2\n",
		},
		{"a shorter literal keeps it", `a=(p); : ${a[3]=x}; a=(q r); typeset -p a; echo ${#a[@]} "${!a[@]}"`, "typeset -a a=([0]=q [1]=r)\n3 0 1\n"},
		{"a literal that fills it", `a=(p); : ${a[3]=x}; a=(q r s t u); typeset -p a; echo ${#a[@]}`, "typeset -a a=(q r s t u)\n5\n"},
		{
			"a literal after unset, then unset", `a=(p); : ${a[3]=x}; unset a; a=(q r); typeset -p a; unset a; typeset -p a`,
			"typeset -a a=([0]=q [1]=r)\n" + slot,
		},

		// The controls: the slot taken away first, and no slot at all.
		{"unset of the element first", `a=(p); : ${a[3]=x}; unset 'a[3]'; unset a; typeset -p a; echo "<${#a[@]}>"`, "<0>\n"},
		{"a store at it first", `a=(p); : ${a[3]=x}; a[3]=z; unset a; typeset -p a; echo "<${#a[@]}>"`, "<0>\n"},
		{"a compound with no slot", `c=(m=1); unset c; typeset -p c; echo "<${c.m}>"`, "<>\n"},
		{"emptied, then an append", `a=(p); unset 'a[0]'; a+=(z); typeset -p a`, "typeset -a a=([1]=z)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}

// TestAColonErrorOperatorRefusesACountedSlot:`:?` reads a slot as null, and
// on a declared-only array the first position is ordinary, so all three
// refuse with the parameter's name (#7208). Measured 2026-12-26 on ksh93u+
// 2012-08-01: `a: m` and nothing after it.
func TestAColonErrorOperatorRefusesACountedSlot(t *testing.T) {
	for _, src := range []string{
		`a=(p q); : ${a[3]=x}; : ${a[3]:?m}; echo not`,
		`a=(p q); : ${a[3]:?m}; echo not`,
		`typeset -a a; : ${a[0]?m}; echo not`,
	} {
		out, st := runKsh(t, t.TempDir(), src)
		if !strings.Contains(out, "a: m\n") || strings.Contains(out, "not") || st == 0 {
			t.Errorf("%s: got %q status %d, want the refusal ending the shell", src, out, st)
		}
	}
}
