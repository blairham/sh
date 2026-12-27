// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/dialect/bash"
	"github.com/blairham/sh/dialect/ksh"
	"github.com/blairham/sh/dialect/zsh"
	"github.com/blairham/sh/syntax"
)

// A compound variable is a fourth kind of thing a name can be, beside the
// scalar and the two arrays, and `c=(a=1 b=2)` is how one is written. Until
// #2620 the literal was stored as an indexed array of the two *strings*
// `a=1` and `b=2`, so `${c.a}` answered empty — which is what an unset name
// answers and is therefore indistinguishable from the name never having been
// written at all.
//
// Every row here was measured on ksh93u+ 2012-08-01, 2026-09-13, under
// `env -i PATH=/usr/bin:/bin` with a scratch HOME, and the block that ended
// up in share/suite/ksh/params.tests runs byte-identical against that binary.
func TestACompoundVariableStoresMembers(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		// The row the issue is named for.
		{`c=(a=1 b=2); printf '%s\n' "${c.a}" "${c.b}"`, "1\n2\n"},
		// A `;` between two members is the same literal as a blank: the body
		// is a list of declarations, and those are what `;` separates.
		{`c=(a=1; b=2); printf '%s\n' "${c.a}" "${c.b}"`, "1\n2\n"},
		// The listing is one line for the whole tree, members sorted
		// whatever order they were written in, with a `;` after every member
		// but the last.
		{`c=(b=2 a=1); typeset -p c`, "typeset -C c=(a=1;b=2)\n"},
		// A member lists as the name it is when it is named.
		{`c=(a=1); typeset -p c.a`, "c.a=1\n"},
		// A member that is a compound of its own, which is the nesting the
		// grammar allows and the listing has to carry.
		{`c=(a=1 b=(y=2)); printf '%s\n' "${c.b.y}"`, "2\n"},
		{`c=(a=1 b=(y=2)); typeset -p c`, "typeset -C c=(a=1;b=(y=2))\n"},
		// The body may hold declaration commands, which is what makes it a
		// small program rather than a word list: the member carries its own
		// attributes and its value is folded by them.
		{`c=(typeset -i n=5+5); printf '%s\n' "${c.n}"`, "10\n"},
		{`c=(typeset -i n=5); typeset -p c.n`, "typeset -i c.n=5\n"},
		// An array-valued member keeps its own letters in the listing, and
		// its elements are reached through the member's name.
		{`c=(a=1 q=(p r)); printf '%s\n' "${c.q[1]}"`, "r\n"},
		{`c=(a=1 q=(p r)); typeset -p c`, "typeset -C c=(a=1;typeset -a q=(p r);)\n"},
		// A bare `$c` is the whole tree laid out over several lines, and it
		// is *text*: measured, `d=$c` leaves `d` a scalar holding those
		// lines and `${d.a}` empty, so this is a rendering and not a copy.
		// Compound copy-by-value is `typeset -C d=c`, which takes the name
		// rather than its value and is #2620's remaining piece.
		{`c=(a=1 b=2); d=$c; typeset -p d`, "d=$'(\\n\\ta=1\\n\\tb=2\\n)'\n"},
		{`c=(a=1 b=2); d=$c; printf '[%s]' "${d.a}"`, "[]"},
		// A quoted first word is not an assignment, so the same parentheses
		// are an array of two strings. The reading is decided by what was
		// *written*, not by what the words expand to.
		{`c=("a=1" "b=2"); printf '%s\n' "${#c[@]}"`, "2\n"},
		{`w=a=1; c=($w); printf '%s\n' "${#c[@]}"`, "1\n"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// The surfaces that walk a compound rather than read one member of it.
//
// `${!c.@}` is the generic prefix listing and not a construct of its own,
// which is measured: `c=(a=1 b=2); cx=9; ${!c@}` answers `c.a c.b cx` on
// ksh93u+, so a member is an ordinary name that happens to be spelled with a
// dot. The interior node is the part a value-table walk misses — `c.b` holds
// no value of its own — and it is listed there beside the leaf under it.
func TestACompoundVariableEnumerates(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`c=(a=1 b=2); printf '[%s]' "${!c.@}"`, "[c.a][c.b]"},
		{`c=(a=1 b=(y=2)); printf '[%s]' "${!c.@}"`, "[c.a][c.b][c.b.y]"},
		{`c=(a=1 b=(y=2 z=(w=3))); printf '[%s]' "${!c.@}"`, "[c.a][c.b][c.b.y][c.b.z][c.b.z.w]"},
		{`c=(a=1 b=(y=2)); printf '[%s]' "${!c.b.@}"`, "[c.b.y]"},
		{`c=(a=1 q=(p r)); printf '[%s]' "${!c.@}"`, "[c.a][c.q]"},
		{`c=(a=1 b=2); printf '[%s]\n' "${!c.*}"`, "[c.a c.b]\n"},
		// Read back through the name the enumeration gave, which is the use
		// the operator has. `eval` and not `${!k}`: in this shell that
		// operator answers the *name*, which is the row above. Braced,
		// because `$c.a` unbraced is `$c` followed by the two characters
		// `.a` — the dot is a name character inside a `${ }` and not after
		// a bare `$`.
		{`c=(a=1 b=2); for k in "${!c.@}"; do eval "printf '%s=%s\n' \"\$k\" \"\${$k}\""; done`, "c.a=1\nc.b=2\n"},
		// `[[ -v ]]` sees a member as the name it is. It used to decline the
		// spelling: the operator's name test knew nothing of the dot, so a
		// member that read back perfectly well answered *unset*.
		{`c=(a=1); [[ -v c.a ]] && echo set`, "set\n"},
		{`c=(a=1); [[ -v c.zz ]] || echo unset`, "unset\n"},
		// `unset` of a member takes that name away and leaves the rest.
		{`c=(a=1 b=2); unset c.a; printf '[%s]' "${c.a}" "${!c.@}"`, "[][c.b]"},
		// And `unset` of the parent takes the members with it: they would
		// otherwise outlive it and read back the value the shell had just
		// been told to forget.
		{`c=(a=1 b=2); unset c; printf '[%s]' "${c.a}" "${!c.@}"`, "[]"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// A compound is one kind at a time, so a value of another kind replaces it —
// and takes the members with it, which is the half a mark-only change would
// have missed. Measured 2026-09-13; the listing rows are what a branch
// carrying only the mark got wrong, answering `typeset -C c=(a=1)` for every
// one of them.
func TestAValueOfAnotherKindRetypesACompound(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`c=(a=1); c=(x y); typeset -p c`, "typeset -a c=(x y)\n"},
		{`c=(a=1); c=(x y); printf '[%s]' "${c.a}" "${!c.@}"`, "[]"},
		{`c=(a=1); c=hello; typeset -p c`, "c=hello\n"},
		{`c=(a=1); c=hello; printf '[%s]' "${c.a}"`, "[]"},
		{`c=(a=1); typeset -a c; printf '[%s]' "${c.a}"`, "[]"},
		{`c=(a=1); typeset -A c; typeset -p c`, "typeset -A c=()\n"},
		{`c=(a=1); typeset -A c; c[k]=v; typeset -p c`, "typeset -A c=([k]=v)\n"},
		// A literal replaces the whole compound rather than merging into it;
		// `+=` is the spelling that keeps what is there.
		{`c=(a=1 b=2); c=(d=3); typeset -p c`, "typeset -C c=(d=3)\n"},
		{`c=(a=1); c+=(b=2); typeset -p c`, "typeset -C c=(a=1;b=2)\n"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// The kind can be declared without a literal, which is what `-C` is for. The
// word `compound` is that same declaration under an alias, and it is graded
// in share/suite/ksh/params.tests rather than here: the alias is installed by
// the runner and this harness parses before one exists. An empty compound lists
// with its parentheses — `typeset -C c=()` — where an empty indexed array
// lists without them, so the letter is visible on a name holding nothing.
func TestTheCompoundLetterDeclaresTheKind(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`typeset -C c; typeset -p c`, "typeset -C c=()\n"},
		{`typeset -C c; c.a=1; typeset -p c`, "typeset -C c=(a=1)\n"},
		{`typeset -C c=(a=1 b=2); typeset -p c`, "typeset -C c=(a=1;b=2)\n"},
		// The letter takes whatever the name held, rather than carrying the
		// old value in as a member or a first element.
		{`c=1; typeset -C c; typeset -p c`, "typeset -C c=()\n"},
		// An empty compound renders as an empty pair of lines, which is what
		// `$c` answers where an empty array answers nothing at all.
		{`typeset -C c; printf '[%s]\n' "$c"`, "[(\n)]\n"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// A dotted name whose head is *not* a compound is two ordinary scalars, which
// is what says the dot is a name character and not a tree operator. Measured:
// `a=1; a.b=2` is accepted on ksh93u+, `typeset -p a` writes `a=1` alone, and
// `${!a.@}` answers `a.b` — so a name has children whether or not anything
// declared it a compound, and what `typeset -C` adds is how the *parent*
// reads, lists and enumerates.
func TestADottedNameNeedsNoCompound(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`a=1; a.b=2; typeset -p a`, "a=1\n"},
		{`a=1; a.b=2; printf '%s\n' "${a.b}"`, "2\n"},
		{`a=1; a.b=2; printf '[%s]' "${!a.@}"`, "[a.b]"},
		// The head keeps its own value, which is the row that tells the two
		// models apart: a tree would have replaced it.
		{`a=1; a.b=2; printf '%s\n' "$a"`, "1\n"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// The construct is ksh93's alone, and the flag that carries it is the
// parser's: the other dialects read `c=(a=1 b=2)` as an array of two strings
// and must go on doing so. Asserted on the dialect rather than on an output
// because that is where a leak would be — an empty declarator set is what
// makes the compound reading unreachable, and it is one line from being
// filled in by a copy-paste.
func TestCompoundVariablesAreKshsAlone(t *testing.T) {
	if len(ksh.Dialect().CompoundVariableDeclarators) == 0 {
		t.Errorf("ksh: CompoundVariableDeclarators is empty, want the declarator words")
	}
	for _, d := range []struct {
		name string
		dia  syntax.Dialect
	}{
		{"bash", bash.Dialect()},
		{"zsh", zsh.Dialect()},
	} {
		if got := d.dia.CompoundVariableDeclarators; len(got) != 0 {
			t.Errorf("%s: CompoundVariableDeclarators = %v, want none", d.name, got)
		}
	}
}

// And the letter is a letter this shell now has, so it must be gone from the
// list of the ones it does not — the paired tables that have drifted apart
// before. A letter in both reads as accepted and then refused.
func TestTheCompoundLetterIsNoLongerRefused(t *testing.T) {
	d := ksh.Diagnostics()
	s := ksh.Semantics()
	for _, name := range []string{"typeset", "integer"} {
		if strings.ContainsRune(d.UnimplementedOptionLetters[name], 'C') {
			t.Errorf("UnimplementedOptionLetters[%s] = %q, which still claims -C is missing",
				name, d.UnimplementedOptionLetters[name])
		}
	}
	if !strings.ContainsRune(s.DeclareOptions, 'C') {
		t.Errorf("DeclareOptions = %q, want the C letter", s.DeclareOptions)
	}
	if !strings.ContainsRune(s.IntegerOptions, 'C') {
		t.Errorf("IntegerOptions = %q, want the C letter", s.IntegerOptions)
	}
}

// Copying a compound is a bare **name** on the right of an assignment, not
// the value the name reads back as — `d=$c` renders the tree as text and
// leaves a scalar. Two spellings read the right-hand side that way and they
// differ in one measured place: a `-C` declaration takes a name of *any*
// kind, where a bare assignment to a target that is already a compound takes
// only another compound and otherwise stores the text.
//
// Measured on ksh93u+ 2012-08-01, 2026-09-13. See interp/compoundcopy.go.
func TestACompoundIsCopiedByName(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`c=(a=1 b=2); typeset -C d=c; typeset -p d`, "typeset -C d=(a=1;b=2)\n"},
		{`c=(a=1 b=2); d=(a=9); d=c; typeset -p d`, "typeset -C d=(a=1;b=2)\n"},
		// The copy is independent afterwards, which is what makes it a copy
		// rather than another name for the same tree.
		{`c=(a=1); typeset -C d=c; d.a=9; printf '[%s]' "${c.a}" "${d.a}"`, "[1][9]"},
		// The right-hand name decides the *kind*, so a scalar source leaves
		// a scalar and an array source an array — the `-C` letter says how
		// the value is read and not what the target ends up being.
		{`x=5; typeset -C d=x; typeset -p d`, "d=5\n"},
		{`a=(x y); typeset -C d=a; typeset -p d`, "typeset -a d=(x y)\n"},
		{`typeset -A h=([k]=v); typeset -C d=h; typeset -p d`, "typeset -A d=([k]=v)\n"},
		// A member is a name, so it is a source like any other.
		{`c=(a=(p=1)); typeset -C d=c.a; typeset -p d`, "typeset -C d=(p=1)\n"},
		{`c=(a=1); typeset -C d=c.a; typeset -p d`, "d=1\n"},
		// A source nobody set takes the target with it rather than leaving
		// an empty compound behind, which is the same statement
		// Runner.moveParameter makes about a move with nothing to move.
		{`d=hello; typeset -C d=nosuch; printf '[%s]' "$d"; [[ -v d ]] || echo unset`, "[]unset\n"},
		// Text that is not a name at all is not a source, so the letter's
		// own empty compound is what stands.
		{`typeset -C d="not a name"; typeset -p d`, "typeset -C d=()\n"},
		{`c=(a=1 b=2); typeset -C d=${c}; typeset -p d`, "typeset -C d=()\n"},
		// The target is emptied before the source is read, which is the rule
		// a self-copy states on its own.
		{`c=(a=1); typeset -C d=(z=2); typeset -C d=c; typeset -p d`, "typeset -C d=(a=1)\n"},
		{`c=(a=1); typeset -C c=c; typeset -p c`, "typeset -C c=()\n"},
		// `+=` merges instead, with the source standing over the target.
		{`c=(a=1); typeset -C d=(z=2); d+=c; typeset -p d`, "typeset -C d=(a=1;z=2)\n"},
		{`c=(a=1 z=3); typeset -C d=(z=2); d+=c; typeset -p d`, "typeset -C d=(a=1;z=3)\n"},
		// A member's attributes travel, because they are part of the
		// compound's value; the root's do not, because they belong to the
		// name holding it. Both rows measured.
		{`c=(typeset -i n=5); typeset -C d=c; typeset -p d.n`, "typeset -i d.n=5\n"},
		{`typeset -i x=7; typeset -C d=x; typeset -p d`, "d=7\n"},
		// The nesting travels whole.
		{`c=(a=1 b=(y=2)); typeset -C d=c; printf '[%s]' "${d.b.y}" "${!d.@}"`, "[2][d.a][d.b][d.b.y]"},
		// The bare spelling reads only a compound out of the name: every
		// other kind is the text it was written as, and a target that was
		// not a compound is never a copy at all.
		{`x=5; d=(a=9); d=x; typeset -p d`, "d=x\n"},
		{`a=(p q); d=(a=9); d=a; typeset -p d`, "d=a\n"},
		{`c=(a=1 b=2); d=c; typeset -p d`, "d=c\n"},
		{`c=(a=1); typeset -C d=(z=2); d=nosuchname; typeset -p d`, "d=nosuchname\n"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// A write *through a subscript* is not a whole-name write: the compound stops
// reading as one and its members stay, where `c=(x y)` and `c=hello` take them
// with the mark. Measured on ksh93u+ 2012-08-01, 2026-09-13.
//
// Two more facts come with it and neither follows from the other: the
// compound's text is never what the write builds on — element 0 is absent
// after `c[1]=z` — and the compound still occupies the base, which is why
// `c+=(x y)` starts at subscript 1. See interp/compoundvariable.go.
func TestASubscriptedWriteKeepsTheMembers(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`c=(a=1); c[0]=z; typeset -p c`, "typeset -a c=(z)\n"},
		{`c=(a=1); c[0]=z; printf '[%s]' "${c.a}" "${!c.@}"`, "[1][c.a]"},
		{`c=(a=1); c[1]=z; typeset -p c`, "typeset -a c=([1]=z)\n"},
		{`c=(a=1); c[1]=z; printf '[%s]' "${c.a}"`, "[1]"},
		{`c=(a=1); c[0]+=z; typeset -p c`, "typeset -a c=(z)\n"},
		{`c=(a=1); c+=(x y); typeset -p c`, "typeset -a c=([1]=x [2]=y)\n"},
		{`c=(a=1); c+=(x y); printf '[%s]' "${c.a}"`, "[1]"},
		{`typeset -C c; c+=(x y); typeset -p c`, "typeset -a c=([1]=x [2]=y)\n"},
		// A scalar append is a whole-name write, so it drops them — and the
		// tree's text is not what it joins either.
		{`c=(a=1); c+=z; typeset -p c`, "c=z\n"},
		{`c=(a=1); c+=z; printf '[%s]' "${c.a}"`, "[]"},
		// The subtree goes with the parent even once the parent is an array,
		// which is what keeps the mark after the reading is gone.
		{`c=(a=1); c[0]=z; unset c; printf '[%s]' "${c.a}"`, "[]"},
		// And a name inside it is listed inside its parent, so nowhere:
		// `a=1; a.b=2; a=(x y)` writes `a.b=2` beside the array and this
		// writes the array alone, which is the pair that says the filter
		// asks the mark rather than the reading.
		{`c=(a=1); c[0]=z; typeset -p c`, "typeset -a c=(z)\n"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// An **empty** literal is a compound too, and the knock-ons are what make it
// worth a test of its own: `c=()` is the ordinary way a script starts an
// array, so reading it as a compound moves `${#c[@]}`, moves `${c[0]}`, and
// moves where a later `+=` begins. Measured on ksh93u+ 2012-08-01,
// 2026-09-13; the same spelling under every other dialect is the empty array
// it always was, which TestAnEmptyLiteralIsAnArrayEverywhereElse holds.
func TestAnEmptyLiteralIsACompound(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`c=(); typeset -p c`, "typeset -C c=()\n"},
		{`c=(); printf '%s\n' "$c"`, "(\n)\n"},
		{`c=(); c.a=1; typeset -p c`, "typeset -C c=(a=1)\n"},
		{`c=(); printf '%s\n' "${#c[@]}" "${!c[@]}"`, "1\n0\n"},
		{`c=(); c+=(x y); typeset -p c`, "typeset -a c=([1]=x [2]=y)\n"},
		{`c=(); [[ -v c ]] && echo set`, "set\n"},
		// A prior declaration of the other kind does not change the reading.
		{`typeset -a c; c=(); typeset -p c`, "typeset -C c=()\n"},
		{`a=(x y); a=(); typeset -p a`, "typeset -C a=()\n"},
		// The declaration's own letters do, and they reach the *parse*: the
		// two readings take a `;` differently, and an empty pair of
		// parentheses has no word in it to decide with.
		{`typeset -C c=(); typeset -p c`, "typeset -C c=()\n"},
		{`typeset -A c=(); printf '%s\n' "${#c[@]}"`, "0\n"},
		{`typeset -a c=(); printf '%s\n' "${#c[@]}"`, "0\n"},
		{`typeset -a c=(a=1 b=2); printf '%s\n' "${#c[@]}" "${c[0]}"`, "2\na=1\n"},
		// `+=` with an empty body adds nothing to a name that is already a
		// container, where it declares the kind over anything else.
		{`a=(x y); a+=(); typeset -p a`, "typeset -a a=(x y)\n"},
		{`typeset -A h=([k]=v); h+=(); typeset -p h`, "typeset -A h=([k]=v)\n"},
		{`a=1; a+=(); typeset -p a`, "typeset -C a=()\n"},
		{`unset a; a+=(); typeset -p a`, "typeset -C a=()\n"},
	} {
		if out, st := kshOut(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q at %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}

// And the letters refuse the body the other reading would have taken, which
// is the half that says this is a parse and not a store: `typeset -C c=(x y)`
// has a word in it that is no declaration, and `typeset -a c=(a=1; b=2)`
// has a `;` where an element list ends.
func TestTheDeclarationLettersDecideTheLiteral(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`typeset -C c=(x y)`, `"x" unexpected`},
		{`typeset -a c=(a=1; b=2)`, `"b=2" unexpected`},
	} {
		out, st := kshOut(t, c.src)
		if !strings.Contains(out, c.want) || st == 0 {
			t.Errorf("%s\n got %q at %d\nwant %q and a nonzero status", c.src, out, st, c.want)
		}
	}
}

// A body that stops at an operator rather than at its `)` is refused on the
// operator. Measured 2026-12-27 on ksh93u+ 2012-08-01: `c=(a=1 &)` is
// "syntax error at line 1: `&' unexpected" at status 3, and `c=(a=1 | b=2)`
// names the `|` the same way; neither blames the closing parenthesis. kshOut
// reports a refused parse in the parser's own words, as the test above reads.
func TestACompoundBodyStoppedByAnOperatorBlamesTheOperator(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`c=(a=1 &); echo x`, `"&" unexpected`},
		{`c=(a=1 | b=2); echo x`, `"|" unexpected`},
	} {
		out, st := kshOut(t, c.src)
		if !strings.Contains(out, c.want) || st == 0 {
			t.Errorf("%s\n got %q at %d\nwant %q and a nonzero status", c.src, out, st, c.want)
		}
	}
}

// `a=()` is the ordinary way a script starts an array and it must keep being
// one everywhere else, which is the regression the empty-literal reading is
// one line away from. Asserted on the tree rather than on an output: what
// distinguishes the two readings at run time is a store, and what distinguishes
// them here is whether the parser produced a body at all.
func TestAnEmptyLiteralIsAnArrayEverywhereElse(t *testing.T) {
	members := func(t *testing.T, d syntax.Dialect) []*syntax.SimpleCmd {
		t.Helper()
		f, err := syntax.Parse("a=()", d)
		if err != nil {
			t.Fatal(err)
		}
		pipe, ok := f.Stmts[0].Expr.(*syntax.Pipeline)
		if !ok || len(pipe.Cmds) != 1 {
			t.Fatalf("a=() parsed as %T", f.Stmts[0].Expr)
		}
		call, ok := pipe.Cmds[0].(*syntax.SimpleCmd)
		if !ok || len(call.Assigns) != 1 {
			t.Fatalf("a=() parsed as %T", pipe.Cmds[0])
		}
		return call.Assigns[0].Members
	}
	if got := members(t, ksh.Dialect()); got == nil {
		t.Errorf("ksh: a=() has no compound body, want an empty one")
	} else if len(got) != 0 {
		t.Errorf("ksh: a=() has %d body items, want none", len(got))
	}
	for _, d := range []struct {
		name string
		dia  syntax.Dialect
	}{
		{"bash", bash.Dialect()},
		{"zsh", zsh.Dialect()},
	} {
		if got := members(t, d.dia); got != nil {
			t.Errorf("%s: a=() has a compound body, want an array literal", d.name)
		}
	}
}
