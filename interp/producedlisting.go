// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strconv"
	"strings"
)

// ProducedDeclaration is how a produced parameter lists back.
//
// A produced parameter is in none of the tables a listing walks — not Vars,
// not Arrays, not the keyed one — so `typeset -p RANDOM` answered
// `RANDOM: not found` at 1 from a name the same shell had just expanded a
// number for: a listing and an expansion giving two answers to whether a name
// exists (#2451). Every shell in the panel that has the parameter lists it,
// with its value.
//
// Until this, the only thing that could put one into a listing was
// [Runner.MarkReadonly] — the `attributed` guard in declarationOf reaches a
// producer only through an attribute — so a listing was working for
// `zsh/datetime`'s three, which happen to be readonly, and for nothing else.
// A parameter a script may assign to must not be marked readonly, so the mark
// could not be borrowed for the rest; and the attribute it stands for is not
// the attribute a listing writes anyway.
//
// Two facts have to be stated rather than derived, and both are per dialect,
// which is why they are a value the *registering* dialect supplies:
//
//  1. **Which letters.** bash 5.3 writes `declare -i RANDOM="16735"` and
//     `declare -- LINENO="1"`; bash 3.2 writes `-i` for both; ksh93 writes
//     `typeset -i RANDOM=7000`; zsh writes `typeset -i10 RANDOM=13859`. A
//     produced parameter carries no attribute record here to read those off.
//  2. **Which names a listing names at all.** zsh writes *nothing* for
//     `typeset -p LINENO`, at status 0 — neither a listing nor a refusal,
//     which is a third answer rather than a variant of either. Silent says
//     that, and a produced parameter no dialect has registered here keeps the
//     answer it had: not there.
//
// Measured 2026-09-12, `env -i PATH=/usr/bin:/bin` with a scratch HOME, over
// a script file, `typeset -p NAME`:
//
//	           RANDOM                    SECONDS                LINENO
//	bash 5.3   declare -i RANDOM="…"     declare -i SECONDS="0" declare -- LINENO="1"
//	bash 3.2   declare -i RANDOM="…"     declare -i SECONDS="0" declare -i LINENO="1"
//	ksh93u+    typeset -i RANDOM=7000    typeset -F 3 SECONDS=… typeset -i LINENO=1
//	zsh 5.9.2  typeset -i10 RANDOM=…     typeset -i10 SECONDS=0 nothing, status 0
type ProducedDeclaration struct {
	// Integer is the `-i` letter.
	Integer bool
	// Base is the output base written on that letter — zsh's `-i10`. Zero
	// where the dialect writes no base, which is every shell but that one.
	Base int
	// IntegerOnceRead makes the `-i` letter of the operand-less listing wait
	// for the parameter to have been read.
	//
	// One name in the panel does this — bash's `SECONDS`, `declare --
	// SECONDS` before anything expands it and `declare -i SECONDS="0"`
	// afterwards — and it is stated per parameter because it is not a rule
	// about readings: `RANDOM`, `SRANDOM` and `BASHPID` carry `-i` unread,
	// and `LINENO`, `EPOCHSECONDS` and `EPOCHREALTIME` carry none either
	// side. See unreadProducedLetters, and note that the *named*
	// `typeset -p SECONDS` writes the letter in both states (#2451).
	IntegerOnceRead bool
	// Float is the `-F` letter.
	Float bool
	// Places is the number written beside that letter — ksh93's
	// `typeset -F 3 SECONDS=0.001`. Zero writes the letter alone.
	Places int
	// Array says the producer answers with **elements** rather than a value,
	// which a listing needs to know for a reason a scalar's letters do not
	// raise: the operand-less listing withholds a produced *reading* — see
	// ProducedListing — and an array's elements are not one.
	//
	// Measured 2026-09-18 on bash 5.3.20, one bare `declare -p` in a shell
	// that has read nothing: `declare -i BASHPID` and `declare -i SRANDOM`
	// carry their letter and no value, while `declare -a GROUPS=()`,
	// `declare -a BASH_SOURCE=()` and `declare -a DIRSTACK=()` carry the kind
	// letter *and* their elements. So the withholding is about a number the
	// producer would draw and not about producers, and the panel's produced
	// arrays are all views over state the shell already holds rather than
	// generators.
	//
	// It is a statement about the producer and not a letter the listing
	// writes: the `-a` in those rows comes from the elements, the way it does
	// for a stored array.
	//
	// What the operand-less listing writes for one is the **kind and an empty
	// element list** — `declare -a GROUPS=()` from a shell whose `${GROUPS[0]}`
	// is a group id — with `declare -a FUNCNAME` and no `=` for a producer
	// that answers nothing at all, which is the absent-against-empty
	// distinction the named listing makes too. See ListsItsElements for the
	// one produced array in the panel that writes them here.
	Array bool
	// ListsItsElements says the operand-less listing writes this array's
	// elements rather than withholding them.
	//
	// Per parameter and measured, because the panel draws the line per
	// parameter: 2026-09-18, one bare `declare -p` in bash 5.3.20 after
	// `true|false` writes `declare -a PIPESTATUS=([0]="0" [1]="1")` and, in
	// the same listing, `declare -a GROUPS=()`, `declare -a DIRSTACK=()` and
	// `declare -a BASH_ARGC=()` from a shell whose named `declare -p` writes
	// all three in full. So the withholding is not a rule about views and
	// there is nothing to derive it from — it is a fact about each name.
	//
	// Meaningless without Array.
	ListsItsElements bool
	// Silent is zsh's answer for `LINENO`: the name is known to a listing,
	// which writes nothing for it and reports 0. Without it the choice is
	// between a row no shell writes and the `not found` this issue is about.
	Silent bool
	// LocalIsPlain makes a function's own declaration of the parameter an
	// ordinary local: the producer stands aside for the length of the call,
	// so the local holds what it is given and the shell's parameter is back
	// at the return, untouched. Not a listing fact, but a fact about the
	// name stated where the name's other facts are.
	//
	// Per parameter because the panel draws it per parameter. Measured
	// 2026-12-27 on ksh93u+ 2012-08-01 under `-c` (#7829):
	//
	//	function f { typeset RANDOM=100; echo $RANDOM $RANDOM; }; f   100 100
	//	function f { typeset SECONDS=5; sleep 1; echo $SECONDS; }; f  6.001
	//	function f { typeset LINENO=50; echo $LINENO; }; f            49
	//
	// So RANDOM's local holds its value while SECONDS and LINENO go on
	// producing from the value the local gave them.
	LocalIsPlain bool
	// LocalIsRefused makes a function's own declaration of the parameter a
	// refusal: the operand is reported, the builtin's status is 1, the other
	// operands are still declared, and the shell's parameter is what the
	// call goes on seeing. The opposite answer to LocalIsPlain, for a name
	// the shell keeps for itself — see Diagnostics.ProducedLocalRefused for
	// the sentence.
	//
	// Per parameter because the panel draws it per parameter, and the same
	// way in bash 5.3.20 and 3.2.57. Measured 2026-12-27, `-c`, five runs a
	// row (#7881):
	//
	//	f(){ local FUNCNAME; echo $? $FUNCNAME; }; f   refused, 1 f
	//	f(){ local GROUPS=x; }; f                      refused, 1
	//	f(){ declare -i BASH_ARGC; }; f                refused, 1
	//	f(){ local DIRSTACK; echo $?; }; f             0: LocalIsPlain
	//	unset FUNCNAME; f(){ local FUNCNAME=x; }; f    0: no longer produced
	//
	// `declare -g`, `export` and `readonly` inside the function declare no
	// local and are not refused.
	LocalIsRefused bool
	// LocalArrayTakesTheRecord is for the pipeline record's name alone: while
	// a plain local of it stands, every record is written into the local
	// where the local holds an indexed array that was given a value, and
	// nowhere else. The record's statuses overwrite the elements standing in
	// order of their subscripts, the rest go in at their own position, and
	// elements past the record's length go. Measured 2026-12-27 on bash
	// 5.3.20, `-c`, two runs a row (#7884):
	//
	//	f(){ local PIPESTATUS=(x); true|false; declare -p PIPESTATUS; }; f   ([0]="0" [1]="1")
	//	f(){ local PIPESTATUS=(); true|false; …                              ([0]="0" [1]="1")
	//	f(){ local PIPESTATUS=([5]=x); true|false; …                         ([1]="1" [5]="0")
	//	f(){ local -a PIPESTATUS; true|false; …                              declare -a PIPESTATUS
	//	f(){ local PIPESTATUS=7; true|false; …                               declare -- PIPESTATUS="7"
	//	f(){ local -A PIPESTATUS=([k]=v); true|false; …                      ([k]="v" )
	//
	// Meaningful only beside LocalIsPlain, on the name Runner.SetPipelineStatus
	// named.
	LocalArrayTakesTheRecord bool
	// LocalDraws is how many values the producer is asked for when a
	// LocalIsPlain local takes it aside, which is invisible for a clock and
	// is the next number of a seeded sequence for a generator. Measured
	// 2026-12-27 on bash 5.3.20, `-c`, five runs a row (#7838):
	//
	//	RANDOM=7; f() { local RANDOM; }; f; echo $RANDOM      the 5th draw
	//	RANDOM=7; f() { local RANDOM=1; local RANDOM=2; }; f  the 5th draw
	//	RANDOM=7; f() { local RANDOM; }; f; f; echo $RANDOM   the 9th draw
	//
	// So four per local made, whatever it is given, and a second declaration
	// in the same call makes none. Zero asks for nothing.
	LocalDraws int
	// PrefixIsPlain makes an assignment prefix to the parameter, on a command
	// that takes it back, a plain exported cell for the length of the
	// command: the producer stands aside, the command sees exactly the value
	// it was given, and the shell's parameter is producing again afterwards,
	// unseeded. Measured 2026-12-27 on bash 5.3.20 and 3.2.57, `-c`, three
	// runs a row (#7851):
	//
	//	f(){ declare -p RANDOM; }; RANDOM=3 f                declare -x RANDOM="3"
	//	f(){ echo $RANDOM $RANDOM; }; RANDOM=3 f             3 3
	//	f(){ sleep 1; echo $SECONDS; }; SECONDS=100 f         100
	//	RANDOM=3 env | grep ^RANDOM                           RANDOM=3
	//	RANDOM=7; …; RANDOM=7; RANDOM=3 true; echo $RANDOM    the 2nd seed-7 draw
	PrefixIsPlain bool
	// PrefixDraws is how many values the producer is asked for when a
	// PrefixIsPlain prefix takes it aside — one, for bash's RANDOM, whatever
	// the command: `RANDOM=7; RANDOM=3 true; echo $RANDOM` is the second draw
	// of seed 7, and two such commands make it the third. Zero asks for
	// nothing.
	PrefixDraws int

	// LocalToScope, where it is not zero, is the depth of variable scopes at
	// which the parameter is the innermost scope's own: `typeset -p` there
	// writes it without the `-g` a global gets inside a function, and from
	// any deeper scope with it. For a parameter a dialect opens for the
	// length of one function call — see Runner.ScopeDepth.
	LocalToScope int
}

// SetDynamicDeclaration says how a produced parameter lists back.
//
// It travels beside [Runner.SetDynamic], which is the seam a dialect
// registers the producer at, and is required for a produced parameter a
// listing should name — a producer with no declaration is not listed, which
// is the answer every parameter here had before this and the right one for a
// name the shell being modeled does not list either.
//
// **A parameter with an ordinary stored value reaches it too**, and the name
// is the narrower half of what this does rather than a restriction. What it
// records is *how a name describes itself* for a name that carries no
// attribute record to read that off, and a shell's own stored parameter is in
// exactly that position: measured 2026-09-26 on zsh 5.9.2 under `-f`,
// `typeset -p UID` is `typeset -i10 UID=501` and `${(t)UID}` is
// `integer-special` from a name whose value is stored rather than produced.
// The alternative for those four was [Runner.MarkInteger], which is the
// attribute table and therefore also decides what `UID=1+1` stores — and the
// reference stores nothing at all for that line, attempting a `setuid` and
// reporting `failed to change user ID` (measured the same day, and #4476 is
// why a library does not make that call). So the letter is stated here, where
// it is a listing and a type word and nothing else, and the write is left
// exactly as it was.
//
// Deliberately not the attribute tables. Marking `RANDOM` integer would put
// the letter in a listing by the route an ordinary name takes, and would also
// change what `RANDOM=abc` does, what `typeset +i RANDOM` can take off, and
// what an `unset` clears — three behaviors nobody measured, riding on a
// decision about a listing. This states the listing and nothing else.
func (r *Runner) SetDynamicDeclaration(name string, d ProducedDeclaration) {
	if r.dynamicDeclarations == nil {
		r.dynamicDeclarations = map[string]ProducedDeclaration{}
	}
	r.dynamicDeclarations[name] = d
}

// localOfTheProducerIsPlain reports whether a local declaration of name takes
// the producer aside for the call — see ProducedDeclaration.LocalIsPlain.
func (r *Runner) localOfTheProducerIsPlain(name string) bool {
	d, ok := r.producedDeclaration(name)
	return ok && d.LocalIsPlain && r.DynamicParameter(name)
}

// producedLocalRefused reports whether a local declaration of name is
// refused, having said so and costed the operand — see
// ProducedDeclaration.LocalIsRefused. The caller has already established that
// the declaration makes a local.
func (r *Runner) producedLocalRefused(name string) bool {
	d, ok := r.producedDeclaration(name)
	if !ok || !d.LocalIsRefused || !r.DynamicParameter(name) {
		return false
	}
	if lit := r.diag().ProducedLocalRefusedLiteral; lit != "" && r.literalOperands[name] &&
		len(r.frames) > 0 && r.frames[len(r.frames)-1].IsFunction() {
		// The written array literal is refused once more, ahead of the
		// declaration's own sentence, under the running function's name.
		// See Diagnostics.ProducedLocalRefusedLiteral.
		r.diagf("%s\n", Wording(lit, lit, name, r.frames[len(r.frames)-1].Name))
	}
	r.diagf("%s\n", Wording(r.diag().ProducedLocalRefused,
		"%[2]s: %[1]s: variable may not be assigned value", name, r.inBuiltin))
	r.status, r.assignFailed = 1, true
	return true
}

// drawForAPlainLocal asks the producer for the values a plain local of name
// consumes as it takes the producer aside — see
// ProducedDeclaration.LocalDraws. Called before the producer is suspended.
func (r *Runner) drawForAPlainLocal(name string) {
	d, _ := r.producedDeclaration(name)
	if d.LocalDraws == 0 {
		return
	}
	p := r.producersAt(name)
	if p == nil {
		return
	}
	for range d.LocalDraws {
		p(r)
	}
}

// prefixIsPlain reports whether an assignment prefix to name is a plain cell
// — see ProducedDeclaration.PrefixIsPlain.
func (r *Runner) prefixIsPlain(name string) bool {
	d, ok := r.producedDeclaration(name)
	return ok && d.PrefixIsPlain && r.DynamicParameter(name)
}

// drawForAPlainPrefix asks the producer of name for the draws a plain prefix
// to it costs, and reports whether name is one — see
// ProducedDeclaration.PrefixDraws. For the route that makes no store of its
// own, where the child is handed the value and the shell's generator still
// moves.
func (r *Runner) drawForAPlainPrefix(name string) bool {
	if !r.prefixIsPlain(name) {
		return false
	}
	d, _ := r.producedDeclaration(name)
	if p := r.producersAt(name); p != nil {
		for range d.PrefixDraws {
			p(r)
		}
	}
	return true
}

// prefixOverAProducedNameIsPlain makes the prefix entry u was just saved for
// a plain cell where the dialect says a prefix to that produced parameter is
// one — see ProducedDeclaration.PrefixIsPlain. The producer goes aside into
// u, for the take-back to put back.
//
// draw says whether this is the store that consumes the prefix's draws. The
// hold an entry's value is kept in while the entries behind it expand is not:
// `RANDOM=3 x=$RANDOM true` hands x the 3 and still costs the generator one
// draw in all, the same as `RANDOM=3 true`.
func (r *Runner) prefixOverAProducedNameIsPlain(u *savedVar, draw bool) {
	if !r.prefixIsPlain(u.name) {
		return
	}
	if d, _ := r.producedDeclaration(u.name); draw {
		if p := r.producersAt(u.name); p != nil {
			for range d.PrefixDraws {
				p(r)
			}
		}
	}
	p := r.takeProducerAside(u.name)
	u.producer = &p
	r.hideVar(u.name)
	r.emptyPrefixEntry(u.name)
}

// ScopeDepth is how many variable scopes are open: zero at the top level,
// and one more for each function call the shell is inside. See
// ProducedDeclaration.LocalToScope.
func (r *Runner) ScopeDepth() int { return len(r.scopes) }

// UnsetDynamicDeclaration takes back what SetDynamicDeclaration stated, for a
// parameter that exists only for a while — zsh's line-editor parameters,
// which are there for the length of a widget call and are not names at all
// outside one. Separate from UnsetDynamic, which leaves a declaration in
// place on purpose: `unset RANDOM` takes the producer away and the row
// `typeset -p` writes is decided elsewhere (see Runner.removedForDescription).
func (r *Runner) UnsetDynamicDeclaration(name string) {
	delete(r.dynamicDeclarations, name)
}

// producedDeclaration is what a listing was told about this name, and whether
// it was told anything.
//
// A name `unset` has taken away is not listed however it was registered: the
// parameter is gone until something brings it back, and a listing that
// reached the producer anyway would draw a value from a name a read of which
// answers nothing.
func (r *Runner) producedDeclaration(name string) (ProducedDeclaration, bool) {
	// See Runner.removedForDescription: a removed name has no declaration,
	// with the one measured exception this engine keeps a producer across.
	if r.removedForDescription(name) {
		return ProducedDeclaration{}, false
	}
	d, ok := r.dynamicDeclarations[name]
	return d, ok
}

// ProducedListing is what a listing with **no operands** writes for a
// parameter the dialect produces — see [Semantics.ProducedParameterListing].
//
// A separate question from [ProducedDeclaration], which is the named
// `typeset -p NAME`. The panel answers the two differently in the same shell,
// which is why one cannot be derived from the other.
type ProducedListing uint8

const (
	// ProducedListingUnspecified is no answer, and is refused like any other.
	ProducedListingUnspecified ProducedListing = iota

	// ProducedListingNameOnly writes the row — the command word and the
	// letters the dialect stated — and stops before the `=`.
	//
	// bash's answer, and the shape that cannot put a clock into its own
	// output: a listing that never writes the reading cannot differ from
	// itself between two reads.
	ProducedListingNameOnly

	// ProducedListingWithValue writes the value the producer gives, in the
	// same row an ordinary name would take.
	//
	// ksh93's and zsh's answer. It is what re-reads the producer, and in
	// ksh93 that is observable: two listings a line apart hold two different
	// `RANDOM`s.
	ProducedListingWithValue

	// ProducedListingLastReading writes the value the parameter last gave a
	// *script*, and writes no value at all where nothing has read it yet.
	//
	// bash's answer, and it is one behavior rather than the two #2518 read
	// off the same table. Measured 2026-09-13 and again 2026-09-14, over a
	// script file with every listing **redirected** — the `RANDOM` row of an
	// operand-less `typeset -p`, before a plain `: $RANDOM`, after it, and
	// again with nothing in between:
	//
	//	            before the read      after it              and again
	//	bash 5.3    declare -i RANDOM    declare -i RANDOM="…" the same "…"
	//	bash 3.2    no row at all        RANDOM=3261           the same 3261
	//	ksh93u+     typeset -i RANDOM=…  a new number          a new number
	//	zsh 5.9.2   typeset -i10 RANDOM=… a new number         a new number
	//
	// The two bash columns are one rule and not a version split. bash writes
	// the **last** reading, so a parameter nothing has expanded has no
	// reading to write; 5.3 writes the row without one and 3.2, whose listing
	// form is bare assignments and so has no way to spell a name with no
	// value, writes nothing at all. #2518's table read those two cells as
	// "bash 5.3: the names with no values" against "bash 3.2: none of them",
	// and both were the unread state of one rule.
	//
	// So this subsumes ProducedListingNameOnly rather than sitting beside it:
	// name-only is what this writes until something reads the parameter. The
	// older value is kept for a dialect that is name-only *always*, which is
	// no column of the panel today and is a shape a dialect could hold.
	//
	// A listing never fills the cache — see Runner.producedReading — which is
	// what keeps two listings a line apart identical here, where the
	// re-reading answer above makes them differ.
	ProducedListingLastReading
)

func (p ProducedListing) String() string {
	switch p {
	case ProducedListingNameOnly:
		return "ProducedListingNameOnly"
	case ProducedListingWithValue:
		return "ProducedListingWithValue"
	case ProducedListingLastReading:
		return "ProducedListingLastReading"
	}
	return "ProducedListingUnspecified"
}

// producedListing asks the axis, and is asked once per listing rather than
// once per name: an unanswered axis writes one refusal, and a shell with six
// registered producers would otherwise write six.
//
// Only reached where a dialect has registered a producer with
// [Runner.SetDynamicDeclaration]. dash and BusyBox ash have no declaration
// utility at all, so they register none and are never asked.
func (r *Runner) producedListing() ProducedListing {
	p := r.sem().ProducedParameterListing
	if p == ProducedListingUnspecified {
		r.diagf("%s\n", r.unanswered(
			"what a listing with no operands writes for a produced parameter",
		))
		r.status = 2
		r.unspecified = true
	}
	return p
}

// producedListingNames are the registered produced parameters a listing with
// no operands has to name on top of the ones declarableNames already walks.
//
// Keyed off the *registered* set and not off Runner.Dynamic, which is what
// keeps the listing small and keeps it a dialect's decision: a produced
// parameter no dialect has said how to list stays out, exactly as it does for
// the named `typeset -p NAME`. That is also what keeps the hundred-entry
// error table and the fifty-five-key locale table out — those are produced
// *arrays*, and nothing registers a declaration for them.
//
// A name the walk already has is left to the walk. A script that assigned to
// the parameter has an entry in one of those tables, and its own value is the
// one a listing writes.
func (r *Runner) producedListingNames(walked []string) []string {
	if len(r.dynamicDeclarations) == 0 {
		return nil
	}
	have := make(map[string]bool, len(walked))
	for _, name := range walked {
		have[name] = true
	}
	var add []string
	for name := range r.dynamicDeclarations {
		if have[name] {
			continue
		}
		if _, ok := r.producedDeclaration(name); !ok {
			// `unset` has taken the parameter away — producedDeclaration is
			// where that is decided, so that a listing and a named `-p`
			// cannot disagree about whether the name is still there.
			continue
		}
		if !r.dynamicParameterIsThere(name) {
			// Nor is a parameter the dialect says is absent here, which a
			// named `typeset -p` already refuses: measured 2026-10-01, zsh
			// 5.9.2 under `-c` lists no `ZSH_SCRIPT` at all, where this
			// listed `ZSH_SCRIPT=''` (#5157).
			continue
		}
		add = append(add, name)
	}
	return add
}

// recordProducedReading keeps what a produced parameter last gave a script.
//
// Only for a name some dialect has said how to list: the cache exists for
// ProducedListingLastReading and nothing else reads it, so a producer no
// listing names — the hundred-entry error table, the locale keys — costs
// nothing but the lookup it already pays. producedDeclaration rather than the
// map directly, so an `unset` name stops caching by the same rule that stops
// it listing.
func (r *Runner) recordProducedReading(name, value string) {
	if _, ok := r.producedDeclaration(name); !ok {
		return
	}
	if r.producedReading == nil {
		r.producedReading = map[string]string{}
	}
	r.producedReading[name] = value
}

// lastProducedReading is what a listing writes for a produced parameter under
// ProducedListingLastReading, and whether there is one to write.
//
// False means the parameter has never been expanded in this shell, and the
// two listing forms part over what they then do: a form with a row for a name
// holding nothing writes the row bare, and a form that is only assignments
// has nothing to write and writes nothing. Both fall out of hasValue being
// false rather than needing to know which they are.
func (r *Runner) lastProducedReading(name string) (string, bool) {
	v, ok := r.producedReading[name]
	return v, ok
}

// listedDeclarationOf is the row one of the whole-shell listings writes for
// one name, produced or not.
//
// One function for every listing form there is, because the answer is the
// axis's and not the form's: the operand-less `-p`, a bare `set` and the two
// shapes of a bare declaration word all ask the same question about the same
// name, and four copies of it is how one of them would come to disagree with
// the other three.
//
// **A listing that is not going to write a drawn reading must not draw one**,
// and that is a behavior rather than an efficiency: a producer is not always
// free to ask. Measured 2026-09-14 on bash 5.3.15, `RANDOM=42; : $RANDOM;
// a=$RANDOM` against the same three commands with a `declare -p >/dev/null`
// in the middle — the same `a` either way, so the listing does not advance
// that shell's generator. This engine's listing did draw, and the discarded
// value came out of the producer all the same; the counting producer in
// TestAListingDoesNotCountAsAReadOfTheProducer is what shows it, since
// `RANDOM=n` does not seed here yet and so cannot — see #2827 (#2722).
//
// declarationOf is what draws, so the flag is set around it rather than the
// value thrown away after.
func (r *Runner) listedDeclarationOf(name string, produced bool, p ProducedListing) (declaration, bool) {
	if r.engineOwns(name) {
		// The engine's own state is no parameter of the shell being
		// emulated, so a listing that *names* one has not found it either.
		// The whole-table walks already leave these names out (see
		// SetEngineOwnedPrefix); an operand was the route still open, and it
		// is answered here, in the one function every listing form asks,
		// rather than in the `typeset -p` loop alone — `export -p`,
		// `readonly -p`, `typeset +p`, `declare -p` and `local -p` reached
		// the same row. Measured 2026-10-15 on zsh 5.9.2 after `zstyle :a b
		// c`: each of those is `no such variable: .zsh.zstyle` at 1, which
		// is the missing-name route an unknown answer takes (#6427).
		return declaration{}, false
	}
	if !produced {
		// The one place a whole-table listing differs from a named one: what
		// it makes of the running command's own assignment prefix. See
		// interp/prefixlisting.go, and note that this is the chokepoint for
		// the same reason the reading gate above it is — four copies of the
		// question is how one of them would come to disagree.
		d, known := r.declarationOf(name)
		return r.prefixInAWholeTableListing(name, d, known)
	}
	if p != ProducedListingWithValue {
		r.listingDrawsNoReading = true
		defer func() { r.listingDrawsNoReading = false }()
	}
	d, known := r.declarationOf(name)
	d, known = r.prefixInAWholeTableListing(name, d, known)
	if !known {
		return d, false
	}
	return r.producedRow(p, name, d), true
}

// producedRow is the row itself, once the value question has been settled.
func (r *Runner) producedRow(p ProducedListing, name string, d declaration) declaration {
	switch p {
	case ProducedListingNameOnly:
		// The row and its letters, and no reading. Done by taking the value
		// off the declaration rather than by a branch in each renderer:
		// every form already writes the bare name for a name that has none,
		// which is the same row this wants.
		d.value, d.hasValue = "", false
	case ProducedListingLastReading:
		// The last reading a *script* took, and no row's worth of value
		// until there has been one. The value drawn a moment ago is thrown
		// away rather than used, which is the point: this listing must not
		// be the thing that reads the clock.
		d.value, d.hasValue = r.lastProducedReading(name)
		if !d.hasValue {
			// The letters some dialects only write once there is a reading —
			// see ProducedDeclaration.IntegerOnceRead, which is the one of
			// them the panel has.
			d = r.unreadProducedLetters(name, d)
		}
	}
	return d
}

// unreadProducedLetters takes off the letters a produced parameter carries
// only once something has read it.
//
// One name in the panel moves, and it moves in the operand-less listing
// alone. Measured 2026-09-13 on bash 5.3.15, the rows of `typeset -p` with no
// operands, before a plain `: $SECONDS` and after it:
//
//	SECONDS        declare -- SECONDS   →  declare -i SECONDS="0"
//	RANDOM         declare -i RANDOM    →  declare -i RANDOM="…"
//	SRANDOM        declare -i SRANDOM   →  declare -i SRANDOM="…"
//	BASHPID        declare -i BASHPID   →  declare -i BASHPID="…"
//	LINENO         declare -- LINENO    →  declare -- LINENO="…"
//	EPOCHSECONDS   declare -- EPOCH…    →  declare -- EPOCH…="…"
//	EPOCHREALTIME  declare -- EPOCH…    →  declare -- EPOCH…="…"
//
// So it is not "the letters arrive with the reading" — three names carry `-i`
// with no reading behind them and three carry none with one. It is one
// parameter, and it is stated per parameter for that reason rather than
// inferred from anything.
//
// The **named** `typeset -p SECONDS` is a different question and does not
// move: it writes `declare -i SECONDS="0"` whether or not anything has read
// the parameter, which is the letter #2451 recorded and which this leaves
// exactly where it is.
func (r *Runner) unreadProducedLetters(name string, d declaration) declaration {
	if pd, ok := r.producedDeclaration(name); ok && pd.IntegerOnceRead {
		d.integer, d.base = false, 0
	}
	return d
}

// listedNames is every name a listing over the *whole shell* walks: the
// tables declarableNames knows plus the produced parameters the dialect has
// said how to list, with the answer for how those rows are written.
//
// One walk for all four of them — the operand-less `-p`, a bare `set`, and
// the two shapes of a bare declaration word — because the panel answers them
// with one rule per shell and not four. Measured 2026-09-13, redirected and
// never piped, with no reference to the parameter first and then after one:
//
//	              typeset -p              set                typeset
//	bash 5.3      declare -i RANDOM       nothing            nothing
//	              → declare -i RANDOM=…   → RANDOM=…         → RANDOM=…
//	ksh93u+       typeset -i RANDOM=…     RANDOM=…           integer RANDOM
//	zsh 5.9.2     typeset -i10 RANDOM=…   RANDOM=…           integer 10 RANDOM=…
//
// So ProducedParameterListing answers all three columns on all three routes,
// and the two cells that look like exceptions are the *form* rather than the
// axis: bash's `set` is assignments only, so the row it writes before a read
// has no value and therefore no row at all, and ksh93's bare word is
// BareLocalListsAttributedNames, which is silent about a value by
// construction. #2518 recorded the field as governing the operand-less `-p`
// and nothing else, which was untested rather than measured (#2722).
//
// The second result says which of the names came from the producers, since
// only those rows take producedRow — a name a script has assigned to is in
// one of the tables and its own value is what a listing writes.
func (r *Runner) listedNames() ([]string, map[string]bool, ProducedListing) {
	walked := r.declarableNames()
	add := r.producedListingNames(walked)
	if len(add) == 0 {
		return walked, nil, ProducedListingUnspecified
	}
	listing := r.producedListing()
	if r.unspecified {
		return walked, nil, ProducedListingUnspecified
	}
	produced := make(map[string]bool, len(add))
	seen := make(map[string]bool, len(walked)+len(add))
	for _, name := range walked {
		seen[name] = true
	}
	for _, name := range add {
		seen[name], produced[name] = true, true
	}
	return sortedNames(seen), produced, listing
}

// inTheShellsOwnNamespace reports whether a name is stored under the shell's
// own namespace, which no whole-shell listing shows: declarableNames leaves
// it out of every walk.
//
// Measured 2026-12-28 on ksh93u+ 2012-08-01, five runs, every run identical:
// after `.sh.foo=1` and `.bar=2`, `set` lists `.bar=2` and not `.sh.foo`, and
// neither does `typeset -p` or, after `readonly .sh.foo`, `readonly -p`. The
// shell's own `.sh.version` is stored and unlisted the same way. A name asked
// for by name is still answered: `typeset -p .sh.foo` is `.sh.foo=1`.
func (r *Runner) inTheShellsOwnNamespace(name string) bool {
	const own = ".sh"
	return strings.HasPrefix(name, own+memberSep) && r.isTheShellsOwnNamespace(own)
}

// producedFloatRetyped is whether a script has given the integer attribute to
// a parameter its dialect produces as a float.
func (r *Runner) producedFloatRetyped(name string, pd ProducedDeclaration) bool {
	return pd.Float && r.attrHas(name, attrInteger)
}

// producedThroughItsAttributes is a produced value as a read of the parameter
// gives it, once the script's own declaration has had its say.
//
// Two shapes, measured 2026-10-16 under `-c` on zsh 5.9.2 (`-f`) and ksh93u+
// (#6758):
//
//	                                      zsh 5.9.2      ksh93u+
//	typeset -i16 RANDOM; $RANDOM          16#7EDE        a decimal number
//	typeset -i2 LINENO; $LINENO           2#1            1
//	typeset -i16 SECONDS; SECONDS=20      16#14          16#14
//	typeset -i SECONDS; $SECONDS          (an integer)   0, not 0.000
//
// So a produced integer is written in a base the script declared in one
// dialect and not in the other — Semantics.ProducedIntegerReadsInItsBase —
// while a produced *float* the script made an integer is an integer in the
// one dialect that produces it as a float, whole seconds rendered in the
// declared base. The listing writes the number zsh produced in decimal and
// the text ksh93 reads, which is why the declaration's own listing applies
// only the second shape.
func (r *Runner) producedThroughItsAttributes(name, v string) string {
	if r.integerBase[name] == 0 && !r.attrHas(name, attrInteger) {
		// Nearly every read: nothing the script declared is on the name.
		return v
	}
	if pd, ok := r.producedDeclaration(name); ok && r.producedFloatRetyped(name, pd) {
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return v
		}
		return r.integerRendered(name, int(f))
	}
	if !r.spellsIntegerBase(r.integerBase[name]) || !r.attrHas(name, attrInteger) {
		// No base, or base ten, which writes every number as it is: asked
		// only where the two readings can differ.
		return v
	}
	if !r.ask(r.sem().ProducedIntegerReadsInItsBase,
		"a produced integer read in the base the script declared for it") {
		return v
	}
	return r.integerRenderedText(name, v)
}

// producedNumberOfRendered is the number a declared base rendered as text,
// for a produced parameter whose producer is told what was assigned.
func (r *Runner) producedNumberOfRendered(name, value string) string {
	if r.integerBase[name] == 0 || !strings.Contains(value, "#") {
		return value
	}
	n, err := r.parseArithStored(strings.TrimSpace(value))
	if err != nil {
		return value
	}
	return r.formatNum(n)
}
