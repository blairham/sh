// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"sort"
	"strings"
	"unicode"

	"github.com/blairham/sh/syntax"
)

// A **name reference**: a parameter whose value is another parameter's *name*,
// through which every read, every write and every `unset` reaches that other
// parameter.
//
// Measured 2026-09-15 against bash 5.3.15 and ksh93u+ 2012-08-01, `env -i`
// with a scratch HOME and no startup files. The two shells agree on all of
// this, which is why it is the core's and not an axis — what they disagree
// about is in the two fields at the bottom of this file.
//
//	v=1; typeset -n r=v; echo "$r"            1
//	v=1; typeset -n r=v; r=2; echo "$v"       2
//	v=1; typeset -n r=v; r+=x; echo "$v"      1x
//	v=1; typeset -n r=v; echo "${!r}"         v
//	v=(a b c); typeset -n r=v; echo "${r[1]}" b
//	v=(a b c); typeset -n r=v; r[1]=Z         a Z c
//	typeset -A m=([k]=1); typeset -n r=m      ${r[k]} is 1
//	typeset -n r=v; v=1; (( r++ )); echo "$v" 2
//	v=1; typeset -n r=v; read r <<< zz        v is zz
//	v=1; typeset -n r=v; unset r              **v** is gone
//	v=1; typeset -n r=v; unset -n r           r is gone and v is 1
//	typeset -n r="a[2]"; a=(x y z)            $r is z, and r=Q writes a[2]
//
// # It is a redirect, not a copy
//
// The target is resolved **when the name is used** and never when the
// reference is made: `typeset -n r=v; v=5; echo "$r"` writes 5, and the
// declaration happens before `v` exists at all. That is why this is a table
// consulted by the stores rather than anything written into one.
//
// # Three things that are *not* a read through the reference
//
//   - **`typeset -p r` lists the reference**, `declare -n r="v"` — the name
//     it points at, not the value it reaches. So the listing asks the table
//     directly and never goes through resolution.
//   - **`${!r}` is the target's name.** Not an indirection through the
//     reference's value, which is what the same spelling means for an
//     ordinary parameter: `v=1; typeset -n r=v; echo "${!r}"` is `v` in both
//     shells, where a double read would have looked for a parameter called
//     `1`.
//   - **`for r in x y` re-points the reference** rather than writing through
//     it. Measured in both: after the loop `typeset -p r` is `declare -n
//     r="y"` and `v` is untouched. It is the same rule as the one below —
//     the loop's assignment is an assignment — read from the other side.
//
// # An assignment to a reference with no target sets the target
//
// `typeset -n r; r=v` makes `r` a reference to `v`, and `typeset -p r` then
// writes `declare -n r="v"`. So a reference that points nowhere is not a
// reference to the empty name: the first assignment is what aims it. With a
// target already set the same assignment writes *through*, which is the two
// halves of namerefAssignment.
//
// # Where the resolution happens
//
// At the **stores**, not at the expansion. Every reader of a parameter in
// this package goes through a small number of funnels — varValue for a
// scalar, arrayElems and assocFor for the two containers, setVarAs and the
// element stores for the writes, unsetName for the removal — and putting the
// redirect there is what makes `${r:-d}`, `${#r}`, `${r/a/b}`, `case $r`,
// `[[ -v r ]]`, `$(( r + 1 ))` and every other reader correct by
// construction rather than one at a time. The alternative — resolving in the
// expansion — would have left every builtin that takes a *name* operand
// (`read`, `getopts`, `printf -v`) reaching around it.

// namerefDepth bounds how far a chain is followed.
//
// A reference to a reference is real — `typeset -n r=v; typeset -n s=r`
// reads `v` through both — so the chain has to be walked, and a cycle is a
// state both shells can be talked into: bash takes `typeset -n a=b; typeset
// -n b=a` at status 0 and warns only when the name is read. A depth is what
// makes that a finite answer rather than a hang, and it is deliberately not a
// visited-set: the two shells report a cycle and carry on rather than
// refusing, so what this needs is a stop and not a diagnosis.
const namerefDepth = 32

// namerefTarget follows the chain to the name a read or a write really lands
// on. The second result is false when the name references nothing, in which
// case the name itself is the answer and no caller has to special-case it.
func (r *Runner) namerefTarget(name string) (string, bool) {
	target, _, aimed := r.namerefWalk(name)
	return target, aimed
}

// namerefWalk is namerefTarget with the third thing a walk learns: whether it
// came back to where it started, which is the cycle the warning is about.
func (r *Runner) namerefWalk(name string) (target string, cycle, aimed bool) {
	target, cycle, _, aimed = r.namerefWalkDeep(name)
	return target, cycle, aimed
}

// namerefWalkDeep is namerefWalk with the fourth thing a walk can learn: that
// it gave up at the dialect's depth (Semantics.NamerefDepthLimit) rather than
// coming back to its start. Such a walk is reported as a cycle, because every
// route answers it as one, and deep says which sentence it is told in — see
// Runner.cycleSentence.
func (r *Runner) namerefWalkDeep(name string) (target string, cycle, deep, aimed bool) {
	start := name
	t, ok := r.nameref[name]
	if !ok {
		return name, false, false, false
	}
	limit := r.sem().NamerefDepthLimit
	for i := 0; ok && i < namerefDepth; i++ {
		if t == "" {
			// A reference aimed at nothing, which is what `typeset -n r`
			// leaves before its first assignment has aimed it.
			return name, false, false, false
		}
		if limit > 0 && i >= limit {
			// The hop to t would be one more than the dialect follows, so
			// the walk stops here whether or not t is the start: a cycle of
			// nine names is the depth's and not the circle's.
			return start, true, true, false
		}
		if t == start {
			// Round the loop and back to the name the read started from.
			return start, true, false, false
		}
		name = t
		t, ok = r.nameref[name]
	}
	return name, false, false, true
}

// cycleSentence is the warning a walk that is answered as a cycle says about
// name: the circular one when it came back to its start, and the depth one
// when it gave up at the dialect's depth first (#7910).
func (r *Runner) cycleSentence(name string) string {
	if _, _, deep, _ := r.namerefWalkDeep(name); deep && !r.chainReachesASelfReference(name) {
		return Wording(r.diag().NamerefDepthWarning, "warning: %[1]s: maximum nameref depth exceeded", name)
	}
	return Wording(r.diag().NamerefCircularWarning, "warning: %[1]s: circular name reference", name)
}

// A target may be an **element** rather than a name: `typeset -n r="a[2]"`
// reads and writes that element in both shells. The split is
// [Runner.indirectElement], which the `(P)` flag already needed for the same
// shape — one helper, because a second one is how the fix for a subscript
// that is live text rather than a literal reaches one caller and not the
// other.

// throughNameref is the funnels' one line: the name the store should use.
//
// A target carrying a subscript comes back *whole*, because the two callers
// that can act on one — the scalar read and the scalar write — are the two
// that split it, and a funnel that could not would rather hold a name it will
// not find than an element it would read as a variable literally called
// `a[2]`.
func (r *Runner) throughNameref(name string) string {
	target, _ := r.namerefTarget(name)
	return target
}

// throughNamerefName is throughNameref for the one caller that may not
// evaluate a subscript: the scalar read.
//
// [Runner.varValue] is reached from the locale's own parameter read, which is
// reached from `echo`, which is in the builtin table — so a reference from
// there to the arithmetic a subscript needs closes a package initialization
// cycle. The element reading is done in paramSource instead, which is not on
// that path, and this leaves a reference aimed at an element resolving to
// itself rather than to a name it would not find.
func (r *Runner) throughNamerefName(name string) string {
	target, cycle, is := r.namerefWalk(name)
	if cycle {
		r.warnAboutACycle(name)
		if end, ok := r.selfReferenceTheReadReaches(name); ok {
			// The read reads what the self reference on the chain reads.
			// See Runner.selfReferenceTheReadReaches (#7987).
			return end
		}
		return name
	}
	if !is {
		return name
	}
	if _, _, element := r.indirectElement(target); element {
		return name
	}
	return target
}

// attributedName is the name whose **attributes** decide what a value stored
// through this one becomes.
//
// A reference redirects the store, and the attributes travel with the store
// rather than staying on the reference: `typeset -i v=1; typeset -n r=v;
// r+=2` is `3` in bash 5.3.20, because the integer letter is `v`'s and the
// append is a write to `v`. Measured with the table too — `typeset -A m;
// typeset -i m; typeset -n r=m[k]; r=1; r+=2` is `3` there — which is why an
// element target comes back as its **base**: a subscript names a cell and the
// letters are the whole name's.
//
// The plain assignment already had this right, because it folds at the store
// and the store is reached with the target's name. The append did not, and
// could not: `+=` joins the two sides *before* it reaches a store, so it has
// to ask about the attributes itself, and it was asking about the reference —
// which carries none — so `typeset -i v=1; typeset -n r=v; r+=2` built the
// text `12` and stored a wrong number at status 0 with nothing said.
func (r *Runner) attributedName(name string) string {
	target, is := r.namerefTarget(name)
	if !is {
		return name
	}
	if base, _, element := r.indirectElement(target); element {
		return base
	}
	return target
}

// namerefReadsAnElement answers the expansion's half of the split above: the
// value a reference aimed at `a[2]` reads, and false for every other
// reference.
//
// Called from paramSource, which is where a `${r}` becomes a value. A builtin
// that takes a *name* operand — `read`, `getopts` — does not come this way,
// so a reference aimed at an element is not one of those builtins' targets
// yet; a reference aimed at a plain name is, because that half is resolved at
// the store.
func (r *Runner) namerefReadsAnElement(name string) (string, bool, bool) {
	target, is := r.namerefTarget(name)
	if !is {
		return "", false, false
	}
	base, sub, element := r.indirectElement(target)
	if !element {
		return "", false, false
	}
	v, set := r.readThroughNamerefElement(base, sub)
	return v, set, true
}

// namerefAimedAtTheWholeArray answers a reference aimed at **all** of an
// array — `typeset -n r=a[@]`, `typeset -n r=a[*]` — with the node that
// expansion stands for, so that every reading of the name goes on to be the
// reading of `${a[@]}` or `${a[*]}`.
//
// Distinct from Runner.namerefReadsAnElement one function down, which answers
// a reference aimed at *one* element and answers it with a string. A whole
// array is not a string in any of the ways that matter: it is one field per
// element under `[@]` even inside quotes, one joined field under `[*]`, and
// `${#r}` is the element count rather than a length. Reading it as a scalar
// meant Runner.subscriptValue was handed `@`, refused it as arithmetic, and
// the reference came back **empty at status 0** — a silent wrong answer, and
// under `set -u` a fatal one, which is what left `nameref.tests` of bash's
// own suite exiting 127 where bash exits 0 (#2299).
//
// Measured on bash 5.3.20, 2026-09-16, with `a=(x y z)`:
//
//	typeset -n r=a[@]; printf "<%s>" "$r"      <x><y><z>   was <>
//	typeset -n r=a[*]; printf "<%s>" "$r"      <x y z>     was <>
//	typeset -n r=a[*]; printf "<%s>" $r        <x><y><z>   was <>
//	typeset -n r=a[@]; echo ${#r}              3           was 0
//	typeset -A m=([k]=v [j]=w); typeset -n r=m[@]; echo "$r"
//	                                           v w         was empty
//
// and under `set -u` with `a` never set, `typeset -n r=a[@]; : "$r"` is
// silent at 0 there, because `${a[@]}` on an unset array is not an unbound
// parameter in bash and never was.
//
// The rewrite rather than a reading of its own, for the reason
// Runner.bareArrayAsList is a rewrite: what a whole-array subscript means is
// already written once, and a second copy of it would drift. The parse comes
// from Runner.reference, which is the same door the `(P)` flag opens on the
// same text.
//
// Not for `${!r}`, which is the *target's own text* — `a[@]` — in bash and
// already answers that way, and not for a node that carries a subscript of
// its own: `${r[1]}` and `${#r[@]}` subscript the reference, which is not an
// array, and bash answers both with nothing.
func (r *Runner) namerefAimedAtTheWholeArray(e *syntax.ParamExpr) (*syntax.ParamExpr, bool) {
	if e == nil || e.Index != nil || e.Indirect || e.Prefix != 0 || e.Inner != nil {
		return nil, false
	}
	target, is := r.namerefTarget(e.Name)
	if !is {
		return nil, false
	}
	ref, ok := r.reference(target)
	if !ok || !r.wholeArrayIndex(ref) {
		return nil, false
	}
	aimed := *e
	aimed.Name, aimed.Index, aimed.IndexFlags = ref.Name, ref.Index, ref.IndexFlags
	return &aimed, true
}

// namerefSplicesItsArray is namerefAimedAtTheWholeArray asked by the two
// callers that decide **fields** rather than a value, and it is where the
// spelling parts: only the bare `$r` splices the array, and `${r}` is a
// scalar read of the reference whose value is the elements joined.
//
// Measured 2026-09-19 on bash 5.3.20, `a=(aa bb cc)` and `declare -n r=a[@]`,
// `env -i PATH=/usr/bin:/bin LC_ALL=C` under `-c`, a script file and standard
// input alike:
//
//	printf "<%s>" "$r"     <aa><bb><cc>   the splice
//	printf "<%s>" "${r}"   <aa bb cc>     one field
//	IFS=-; "${r}"          <aa-bb-cc>     joined by IFS, not by a space
//	${r:0:2}               aa             a substring of the join, where
//	                                      ${a[*]:0:2} is `aa bb` — so the
//	                                      braced spelling is not `[*]` either
//	${r@Q}                 'aa bb cc'     one quoted string
//	set -u, a never set    r: unbound variable, where `$r` is silent
//
// Four discriminators and no two of them are the same operator, which is what
// says this is the *spelling* rather than a rule about any one of them. The
// first three are wrong **values** at status 0, which is the shape the
// earlier reading of this construct kept producing (#2299) and the reason it
// is worth a line rather than a diagnostic.
//
// `${#r}` is the exception and it is measured, not conceded: it is the
// element **count** in that shell — `a=(aaa bbb); ${#r}` is `2` where the
// join is seven characters long — so the length block wants the splice under
// either spelling and asks for it here.
//
// One caller-side test rather than two copies of the rewrite: this returns
// what namerefAimedAtTheWholeArray returns and cannot come to a different
// node than the scalar path does.
//
// bash 5.3 is the only column that can be asked — zsh has no `-n` letter at
// all, bash 3.2 has none, and ksh93 refuses this target at the declaration
// (#3124) — so this is the core's reading rather than an axis.
func (r *Runner) namerefSplicesItsArray(e *syntax.ParamExpr) (*syntax.ParamExpr, bool) {
	if e != nil && !e.Bare && !e.Length {
		return nil, false
	}
	return r.namerefAimedAtTheWholeArray(e)
}

// readThroughNamerefElement reads the one element a reference to `a[2]` is
// aimed at, through whichever of the two containers the base is.
//
// The subscript is **text the declaration stored**, not a word the parser
// read: `i='$(echo 0)'; declare -n r="a[$i]"` aims the reference at the six
// characters `$(echo 0)`, because the quotes are what kept the `$` from the
// round that expanded the declaration's word. So it is expanded here, when
// the reference is read, which is the same rule
// [Runner.subscriptValueOfReference] writes down for every other resolved
// text and the same one the declaration's own settling already used.
//
// Measured 2026-09-21, bash 5.3.20, with `$(echo RAN >&2 ; echo 0)` as the
// subscript's text and `a=(x y)`: `RAN` on stderr and then `x`, where this
// shell ran nothing and read empty (#4071). The keyed half is the same
// sentence — `declare -A m=([k]=v); i='$(echo k)'; declare -n r="m[$i]"`
// reads `v` there and read nothing here — and it is one function because a
// reference does not know which container it will land in.
func (r *Runner) readThroughNamerefElement(base, sub string) (string, bool) {
	if r.assocDeclared(base) {
		a, ok := r.assocFor(base)
		if !ok {
			return "", false
		}
		if key, again := r.expandedSubscriptText(base + "[" + sub + "]"); again {
			sub = key
		}
		v, there := a[sub]
		// The element's text, which is what `${m[k]}` reads, and not Str: an
		// element holding a nested array or a compound has nothing there.
		// Measured 2026-11-02 on ksh93u+ 2012-08-01, `typeset -A a; typeset
		// -n e='a[x]'; e[k]=1; echo "$e"` is `1`, as `${a[x]}` is, where this
		// read nothing (#7366).
		return r.elemText(v), there
	}
	idx, err := r.subscriptValueOfReference(sub)
	if err != nil {
		if r.arithNounsetNamedTheParameter {
			// `set -u` naming a name the *subscript* read, which is the one
			// failure here that is not this reference's: measured
			// 2026-09-18, `set -u; declare -n r=a[b]; : "$r"` is `b: unbound
			// variable` in bash 5.3.20 and `r: unbound variable` for the
			// same line with a literal subscript, which is the control. The
			// sentence is written here because this is the site that read
			// the expression, and checkNounset says nothing further about
			// `r` once it has been (#3574, #3125).
			r.diagf("%s\n", err)
			return "", false
		}
		return "", false
	}
	elems, ok := r.arrayElems(base)
	if !ok {
		return "", false
	}
	return r.elemAt(base, elems, idx)
}

// storeThroughNamerefElement is the other half, and it is written the way the
// `(P)` flag's assignment is for the same reason: the two questions a
// subscript raises — which container, and what the text evaluates to — have
// one answer each and both are already settled elsewhere.
//
// Including the round the subscript is owed. The aim is **text the
// declaration stored** rather than a word the parser read — `i='$(echo 0)';
// declare -n r="a[$i]"` aims the reference at the nine characters `$(echo
// 0)`, because the quotes are what kept the `$` from the round that expanded
// the declaration's own word — so the substitution in it is performed when
// the reference is *used*, and a write uses it exactly as a read does. This
// is [Runner.readThroughNamerefElement]'s sentence said on the store, and
// the two are one rule rather than two: a reference does not know which
// container it will land in, and it does not know whether it is about to be
// read or written either.
//
// Measured 2026-09-21, bash 5.3.20, `env -i PATH=/usr/bin:/bin LC_ALL=C`,
// each line its own `-c`:
//
//	a=(x y); i='$(echo RAN >&2; echo 0)'; declare -n r="a[$i]"; r=Z
//	                     `RAN`, then `declare -a a=([0]="Z" [1]="y")`, at 0 —
//	                     here it was `arithmetic syntax error: operand
//	                     expected`, at 1
//	declare -A m=([k]=v); i='$(echo k)'; declare -n r="m[$i]"; r=Z
//	                     `declare -A m=([k]="Z" )` — the key is overwritten —
//	                     where here the unexpanded text became a key of its
//	                     own beside the untouched `k`, at status 0
//
// The keyed row is the sharper one and is why both branches move together:
// it was a **silent wrong answer**, the script exiting 0 with the element it
// meant to write still holding its old value (#4085).
func (r *Runner) storeThroughNamerefElement(base, sub, value string, form assignForm) {
	// The base is taken **literally**, and a base that is itself a reference
	// gives the attribute up rather than redirecting once more.
	//
	// Measured 2026-09-22 on bash 5.3.20, script files under `env -i`:
	//
	//	typeset -n a=v; typeset -n b='a[1]'; b=foo
	//	   warning: a: removing nameref attribute, and `a` is then
	//	   `declare -a a=([1]="foo")` while `v` is not there at all
	//	typeset -n a=b; typeset -n b='a[1]'; b=foo   the same
	//
	// So an element the *reference* named is an element of the name it wrote
	// down, whoever that name turns out to be. The direct spelling is the
	// other way and is left alone — `typeset -n a=v; a[1]=foo` writes `v[1]`
	// there and here, because that subscript is the script's own and the
	// name in front of it is a name a reference may redirect.
	//
	// This walked the base's reference too, so the value landed in the far
	// name and the near one kept an attribute bash had taken off — a wrong
	// cell at status 0, with nothing said.
	//
	// Except where the base's own reference names an **element of the base
	// itself** — `typeset -n a='a[0]'`, which is the circular shape. There
	// is no second name there to take an attribute off, and bash reports the
	// cycle instead. The discriminator is the *immediate* target and not the
	// resolved one, because the resolved one is this same element in both
	// shapes: measured 2026-09-22, `typeset -n a=b; typeset -n b='a[1]';
	// a=foo` drops `a`'s reference and writes the element, where a local
	// `typeset -n a='a[1]'` warns twice about the cycle and writes nothing.
	if target, is := r.nameref[base]; is && target != "" && !r.namesAnElementOf(base, target) {
		if w := r.diag().NamerefArrayLiteralDropsTheAttribute; w != "" {
			r.DiagnoseAsTheShellf("%s\n", Wording(w, "warning: %[1]s: removing nameref attribute", base))
		}
		r.unsetNameref(base)
	}
	if r.storeWholeArraySubscriptThroughAReference(base, sub, value, form) {
		// `declare -n b='a[@]'; b=Z` — brackets that name the whole array
		// rather than an element, which walked on to the arithmetic
		// evaluator and ended the script over a line bash gives up and
		// carries on from. Ahead of the table, because the column that
		// stores a key for the bare `m[@]=Z` does not store one here. See
		// storeWholeArraySubscriptThroughAReference, where the rows are.
		return
	}
	if r.assocDeclared(base) {
		if key, again := r.expandedSubscriptText(base + "[" + sub + "]"); again {
			sub = key
		}
		r.setAssocElem(base, sub, value)
		return
	}
	idx, err := r.subscriptValueOfReference(sub)
	if err != nil {
		r.fatal("%s\n", r.subscriptFailure(sub, err))
		return
	}
	r.setArrayElem(base, idx, sub, value)
}

// namerefAssignmentTarget answers what an assignment to `name` really does.
//
// write is false where the value **aimed** the reference instead of being
// written through it, which the assignment's caller then has nothing left to
// do about. Measured in bash 5.3.15 and ksh93u+ alike: `typeset -n r; r=v`
// leaves `declare -n r="v"` and creates no parameter called `r`, where
// `typeset -n r=v; r=x` leaves `v` holding `x`. One rule read twice — a
// reference with nothing to point at is aimed by its first value — and it is
// also what `for r in x y` does, which is why the loop re-points the
// reference in both shells rather than writing through it.
func (r *Runner) namerefAssignmentTarget(name, value string, form assignForm) (target string, write bool) {
	if !r.isNameref(name) {
		return name, true
	}
	target, cycle, aimed := r.namerefWalk(name)
	if aimed {
		return target, true
	}
	if !cycle {
		// The reference the value aims, which is the one at the end of a
		// chain in the column that aims that one (#7114). Every check below
		// is about the reference being aimed, so they are all asked of it.
		name = r.referenceAValueAims(name, target)
	}
	if cycle {
		// **A reference in a cycle is aimed, not unaimed.** The walk cannot
		// hand back a name, but the reference has one written in it, so an
		// assignment is a write through it rather than an invitation to
		// re-point it. The write lands nowhere and the shell says why.
		//
		// Measured 2026-09-23 against bash 5.3.15 in the pinned image and
		// bash 5.3.20 on macOS, which agree: `typeset -n ref=re re=ref`, then
		// `re=4`, is `warning: re: circular name reference` with both
		// references still standing and `${ref}` unset. This shell read the
		// walk's "not aimed" as the shape `typeset -n r; r=v` has and tried
		// to aim `re` at `4`, which it then refused as a bad name — a
		// sentence about the value where the reference's is about the cycle.
		//
		// The same reading Runner.selfNameref already applies one shape over,
		// for a reference aimed straight at its own name (#4178).
		end, aims := r.declarationReachesASelfReference(name, form)
		if !aims {
			if r.chainReachesASelfReferenceWithNoCell(name) && r.declarationAimsTheReference(name, value, form) {
				// See interp/selfrefchain.go (#8018).
				return "", false
			}
			r.cycleWriteRefused(name, value, form)
			return "", false
		}
		// Except a declaration whose chain reaches a self reference, which
		// says the name's warning and the self reference's, and then aims
		// the self reference by the rules below (#8008). See
		// interp/selfrefchain.go.
		r.warnAboutACycle(name)
		r.warnAboutACycle(end)
		// `local` writes its operand as an assignment; aiming the self
		// reference is the declaration's, refusal and all.
		name, form = end, assignedByDeclaration
		if !r.namerefTargetIsAName(value) {
			// The refusal below is said, and the builtin fails at 1.
			r.assignFailed = true
		}
	}
	// **Aiming is a write to the reference itself**, so a frozen one refuses
	// it — where a frozen reference that is already aimed passes the value
	// through to its target above, and the target's own freeze is what
	// decides there. Measured 2026-09-23 against bash 5.3.15 in the pinned
	// image and bash 5.3.20 on macOS, which agree:
	//
	//	typeset -n f; typeset -r f; typeset f=v   typeset: f: readonly variable, 1
	//	typeset -nr f; typeset f=v                the same
	//	typeset -n g; typeset g=v                 0 — not frozen
	//	b=1; typeset -nr f=b; typeset f=v         0 — aimed, so b takes it
	//
	// The plainly written `f=v` already refused it one caller up, which is
	// what left the declaration spelling of the same write going through: the
	// listing then read `declare -nr f="v"` where the reference had refused
	// to be aimed (#4178).
	if r.attrHas(name, attrReadonly) {
		r.refuseReadonly(name, form)
		return "", false
	}
	if !r.namerefTargetIsAName(value) {
		// **A reference this call made local is the declaration's to refuse**,
		// and the declaration keeps it. Measured 2026-09-24 against bash
		// 5.3.20 and bash 5.3.15, which agree:
		//
		//	f() { typeset -n q; typeset q=42; typeset -p q; }
		//	  `typeset: `42': invalid variable name for name reference`, and
		//	  `declare -n q` still standing afterwards
		//	typeset -n q; typeset q=42          (at the top level)
		//	  `typeset: `42': not a valid identifier`, and no `q` at all
		//
		// So the same two lines part on nothing but whose binding the
		// reference is.
		//
		// One row of this family is measured and **left**: a letter written
		// on the refused line itself sticks here and does not in bash —
		// `typeset -i q=7*6` over the call's own reference is `declare -n q`
		// there and `declare -in q` here. Taking back only what this line
		// applied wants the declaration's held snapshot, which this function
		// is below; clearing the letters outright is the wrong tool and was
		// measured so — bash **keeps** a letter that predates the line
		// (`typeset -in q; typeset q=42` is `declare -in q`), and clearing
		// them here left no cell for a listing at all. The controls all agree and say it is the *call's own*
		// that matters rather than being in a function at all: the caller's
		// reference with `declare -g q=42` inside a function takes the
		// top-level answer, a plain `q=42` over the call's own reference is
		// the bare assignment's sentence with the reference left standing,
		// and a second function declaring `q` makes a fresh local and writes
		// into it.
		if form.declaresRatherThanAssigns() && r.referenceIsThisCallsOwn(name) {
			r.refuseNameref(r.builtinComplaintName(r.inBuiltin),
				r.namerefBadTargetWording(value, false))
			return "", false
		}
		r.refuseNamerefAim(value, form)
		// **A declaration's refused aim takes the name away**, where the
		// bare assignment's leaves the reference standing. Measured
		// 2026-09-24 against bash 5.3.20 and bash 5.3.15, which agree, over
		// seven values — `/`, `42`, `7*6`, `a b`, `-x`, `1bad` and `@` —
		// each after a `declare -n q` on the line before:
		//
		//	declare q=VALUE    the refusal, status 1, and `declare -p q` is
		//	                   then `q: not found`
		//	q=VALUE            the refusal, status 1, and `declare -p q` is
		//	                   still `declare -n q`
		//
		// The value reads UNSET and the next line runs on both spellings and
		// in both shells; what parts is only whether the name is still
		// there. Here the reference stood after either, so a listing showed
		// a name bash has none of.
		//
		// This corrects the row written in refuseNamerefAim's own table
		// below, which recorded `declare -p q` as `declare -n q` after the
		// declaration spelling. That was measured with one value on one
		// spelling and read as covering both; the seven values above say the
		// value never mattered and the spelling always did.
		if form.declaresRatherThanAssigns() {
			// Everything, including the letters this line put on: bash
			// leaves no trace of the operand at all. `declare -n foo;
			// declare -i foo=7*6` is `foo: not found` there, where clearing
			// only the reference left `declare -i foo` standing — the `i`
			// applied before the store, and a refusal that takes the name
			// away has to take what the same line gave it.
			r.unsetNameref(name)
			r.varsDel(name)
			r.restoreAttributes(name, nameAttributes{})
		}
		return "", false
	}
	if r.refusedAsALocalAimOfAGlobalsName(name, value) || r.refusedAsASelfAimWithNowhereToReferTo(name, value) {
		return "", false
	}
	if r.namespace != "" && r.namespaceOfFunction(name) == r.namespace {
		// A reference a namespace body aims by assignment points where its
		// declaration would have: `namespace foo { typeset -n r; r=x; }` is
		// `.foo.r=.foo.x` with no `x`, as `typeset -n r=x` is (#8042).
		value = r.namespaceReferenceTarget(value)
	}
	r.setNameref(name, value)
	return name, false
}

// referenceAValueAims is the reference a value written to name aims, where
// name's chain ends at end, a reference aimed at nothing: end itself in the
// column whose value follows the chain there, and name everywhere else. A
// name with no chain behind it is its own end, so `typeset -n m; m=y` aims
// `m` whatever the answer. See Semantics.ValueThroughAReferenceAimsTheUnaimedEnd
// and Runner.nameTracedThroughTheReference, which writes the same name.
func (r *Runner) referenceAValueAims(name, end string) string {
	if end != name && r.sem().ValueThroughAReferenceAimsTheUnaimedEnd == Yes {
		return end
	}
	return name
}

// referenceIsThisCallsOwn reports whether the reference under this name was
// made local by the call that is running — the innermost scope holds the outer
// name it displaced, which is what says the binding is this call's rather than
// one it inherited.
func (r *Runner) referenceIsThisCallsOwn(name string) bool {
	if len(r.scopes) == 0 {
		return false
	}
	return r.scopes[len(r.scopes)-1].shadowsValue(name)
}

// refuseNamerefAim reports a value that cannot aim a reference, and is the
// **assignment's** half of the check the declaration makes in
// [Runner.declareNameref]: a reference with nothing to point at is aimed by
// its first value, and a value that is no possible name aims it nowhere.
//
// Measured 2026-09-17 on bash 5.3.20, script files under `env -i
// PATH=/usr/bin:/bin` with a scratch HOME, each over `declare -n q` and then
// one write:
//
//	q=/                  `` `/': not a valid identifier ``, 1, and the
//	                     *rest of the input line is given up*
//	read q <<< /         `read: `/': not a valid identifier``, 1, and the
//	                     rest of the line runs
//	declare q=/          `declare: `/': not a valid identifier``, 1, rest
//	                     of the line runs
//	q=a, q=a[0], q=a[@]  taken, and the reference is aimed there
//
// So the sentence is the one a bad *target* earns everywhere else, the
// builtin that made the write names itself where there was one, and the name
// never becomes the text.
//
// **Whether the reference survives is the spelling's, not this function's**,
// and this table used to say it was neither: it recorded the reference as
// left unaimed after every row, which is true of the bare assignment and of
// `read`, and false of the declaration — `declare q=/` leaves no `q` at all.
// See namerefAssignmentTarget, where the seven values that say so are. This shell aimed the reference at whatever
// it was handed, so `${!q}` answered `/` and every later write through it
// went to a parameter no shell can name.
//
// Giving up the rest of the line for the bare form and not for a builtin's is
// the split [assignForm] already draws for the readonly refusal, and it is
// the same observation: `declare -n t; t=/ ; echo after` never prints
// `after`, where the `read` and `declare` spellings both do. See
// selfNamerefAssignment, whose two lines these are.
//
// **The sentence is the declaration's ordinary one** — see
// namerefBadTargetWording, asked for the ordinary route — because ksh93
// reaches here too, and says what it says about any bad name. Measured
// 2026-11-01 on ksh93u+ 2012-08-01, script files under `env -i
// PATH=/usr/bin:/bin`: `typeset -n m; m=1`, `m=a=b`, `m="a b"` and a `for m
// in 1` over an aimed `m` are each `p.sh: line 1: <word>: invalid variable
// name`, with no backquotes, where this used to write bash's sentence in every
// column (#7085). It is the sentence a member path's shape draws at the
// declaration (#3933). And it ends the shell there, which is
// Semantics.RefusedReferenceAimIsFatal.
func (r *Runner) refuseNamerefAim(value string, form assignForm) {
	sentence := r.namerefBadTargetWording(value, true)
	// Who made the write, which is what the sentence names. Two routes reach
	// here with no builtin running and neither was named: `(( r = 1 ))`,
	// where the *construct* names itself as it names its own arithmetic —
	// measured 2026-09-17, bash 5.3.20 writes ``((: `1': not a valid
	// identifier`` — and the descriptor a `{name}>` redirection stores, where
	// the command word the redirection belongs to speaks (#3491).
	speaker := r.inBuiltin
	if speaker == "" {
		speaker = r.fdVarSpeaker
	}
	switch {
	case speaker != "":
		sentence = speaker + ": " + sentence
	case r.arithCommand > 0:
		sentence = r.diag().arithConstructFailure("((", sentence)
	}
	r.assignFailed = true
	if r.sem().RefusedReferenceAimIsFatal == Yes {
		r.fatal("%s\n", sentence)
		return
	}
	r.diagf("%s\n", sentence)
	if form == assignedAlone && r.posixMode && r.ask(r.sem().PosixModeSharpensARefusedReferenceAim,
		"POSIX mode sharpening a refused reference aim written as an assignment of its own") {
		// A failed assignment statement, which the mode makes fatal: the
		// shell ends, at the command string's 127 for a fatal failure where
		// the dialect has one. The loop and the declaration never come here.
		// See Semantics.PosixModeSharpensARefusedReferenceAim (#7343).
		r.fatalExpansionQuiet()
		return
	}
	r.status = 1
	if form == assignedAlone {
		r.abandonTheCommand()
	}
}

// namerefArrayLiteralTarget answers where an array literal assigned through a
// reference goes, and reports whether it goes anywhere at all.
//
// Measured 2026-09-17 on bash 5.3.20, script files under `env -i`, with
// `a=(Z Y)`:
//
//	declare -n v=a; v=(n1 n2)          a becomes (n1 n2)
//	declare -n w=a; w+=(app)           a becomes (Z Y app)
//	f(){ declare -n p=$1; p+=(x); }    the caller's array grows
//	declare -A M=([x]=1)
//	  declare -n n=M; n=([y]=2)        M becomes ([y]=2) — the target's
//	                                   own replace rule, not the reference's
//	declare -n u; u=(a b)              `warning: u: removing nameref
//	                                   attribute`, and u itself is the array
//	declare -n e=q[0]; e=(a b)         `` `q[0]': not a valid identifier ``
//	                                   and nothing is written
//
// Every one of those wrote nowhere here: the literal branches of
// [Runner.assign] read the name as itself, so an assignment through a
// reference silently reached no container at all. The scalar path already
// went through [Runner.namerefAssignmentTarget]; this is its literal half,
// and the three answers above are its three returns.
func (r *Runner) namerefArrayLiteralTarget(name string) (target string, write bool) {
	if !r.isNameref(name) {
		return name, true
	}
	if r.arrayWriteOverACycle(name) {
		return name, true
	}
	aimed, is := r.namerefTarget(name)
	if !is {
		// Nothing to point at: the reference gives the attribute up and the
		// name takes the array itself.
		if w := r.diag().NamerefArrayLiteralDropsTheAttribute; w != "" {
			r.DiagnoseAsTheShellf("%s\n", Wording(w, "warning: %[1]s: removing nameref attribute", name))
		}
		r.unsetNameref(name)
		return name, true
	}
	if !isNameLike(aimed) {
		// Aimed at an element. A whole array cannot go into one, and the
		// shell says so rather than writing the first word into it.
		r.diagf("`%s': not a valid identifier\n", aimed)
		// Reported and carried on, at 1: measured, the next line runs and
		// `echo "after $?"` is `after 1` in bash 5.3.20.
		r.assignFailed = true
		r.status = 1
		return "", false
	}
	return aimed, true
}

// isNameref reports whether a name is a reference, which is what a listing
// and `${!r}` ask.
func (r *Runner) isNameref(name string) bool {
	_, ok := r.nameref[name]
	return ok
}

// setNameref aims a reference.
func (r *Runner) setNameref(name, target string) {
	if r.nameref == nil {
		r.nameref = map[string]string{}
	}
	r.nameref[name] = target
}

// namerefSelfReference reports whether aiming `name` at `target` would make a
// reference that reaches itself, which both shells complain about.
//
// The walk is over the *existing* table with the new edge laid on top, which
// is what catches `typeset -n a=b; typeset -n b=a`: neither edge is a self
// reference on its own.
func (r *Runner) namerefSelfReference(name, target string) bool {
	if target == name {
		return true
	}
	seen := target
	for i := 0; i < namerefDepth; i++ {
		next, ok := r.nameref[seen]
		if !ok {
			return false
		}
		if next == name {
			return true
		}
		if next == seen && r.referenceResolvesOutward(seen) {
			// A call's reference aimed at its own name refers out, to the
			// shell's own name, so a walk that reaches one has reached
			// somewhere and not a loop: measured 2026-12-27 on ksh93u+, `x=5;
			// function f { typeset -n x=x; typeset -n z=x; echo "${!z} $z";
			// z=3; }; f; echo $x` is `x 5` and then 3 (#7979).
			return false
		}
		seen = next
	}
	return true
}

// namerefTargetIsAName reports whether a word may be aimed at: a name, a name
// with a subscript, or — in the dialect that has compound variables — a
// **member path** whose base name is there. Both shells refuse anything else
// at the declaration. See interp/namerefmember.go for the third shape's rows.
func (r *Runner) namerefTargetIsAName(target string) bool {
	// A letter past ASCII is a name character where the dialect and the
	// locale say so (#7996): `é=v; typeset -n r=é; echo $r` is `v` in ksh93u+
	// under `LC_ALL=en_US.UTF-8`.
	if r.isNameHere(target) {
		return true
	}
	if r.namerefTargetIsAMember(target) {
		return true
	}
	if r.isTheShellsOwnNamespace(target) {
		// `.sh` itself, which a reference may aim at: measured 2026-10-16 on
		// ksh93u+, `nameref r=.sh` is taken at 0, `$r` reads the namespace's
		// member names and `r=1` is `.sh: is read only` (#6794).
		return true
	}
	name, dotted := strings.CutPrefix(target, memberSep)
	if dotted && isNameLike(name) && r.diag().NamerefTargetHasNoParent != "" {
		// A dotted name with nothing under it, which is how a namespace is
		// aimed at. Measured 2026-12-28 on ksh93u+ 2012-08-01 under `-c`,
		// five runs a row (#7974): `namespace foo { y=1; }; typeset -n
		// x=.foo` is taken at 0, and so is `typeset -n x=.nosuch` with no
		// namespace by that name — the name decides, not what it names.
		return true
	}
	base, _, bracketed := strings.Cut(target, "[")
	return bracketed && r.isNameHere(base) && strings.HasSuffix(target, "]")
}

// namerefAppendedTarget is the word an **appending** declaration aims at.
//
// `typeset -n ref+=[@]` is not a re-aim at `[@]`. The `+=` joins the text to
// whatever the reference is already pointing at, and the join is what is then
// validated — so the operand reaches the ordinary target checks carrying
// `var[@]`, not the fragment. Measured 2026-09-23 on bash 5.3.20, scripts
// under a scratch HOME, with `var=abc`:
//
//	typeset -n ref=var;  typeset -n ref+=[@]     declare -n ref="var[@]"
//	typeset -n ref=v;    typeset -n ref+=a
//	                     typeset -n ref+=b       declare -n ref="vab"
//	typeset -n ref=var;  typeset -n ref+=        declare -n ref="var"
//	typeset -n ref;      typeset -n ref+=var     declare -n ref="var"
//	plain=tgt;           typeset -n plain+=2     declare -n plain="tgt2"
//	typeset -nx ref=v;   typeset -nx ref+=a      the child's entry is ref=va
//
// ksh93u+ 2012-08-01 has no appending spelling on a declaration at all —
// every one of those lines is `typeset: ref+: is not an identifier` there,
// which this shell's ksh column already answers — so the rule is core rather
// than an axis, for the reason the frozen reference is. See the declaration
// loop in interp/declarebuiltin.go.
//
// Three bases, in the order they are consulted:
//
//   - a reference already aimed joins onto its **target**, not onto the value
//     read through it: `va=HI; typeset -n ref=v; typeset -n ref+=a` reads `HI`
//     afterwards;
//   - a name that is not a reference joins onto the **value it holds**, which
//     is the same cell the valueless form adopts one branch down, and under
//     the same `adopts` gate: `ref=abc; f(){ local -n ref+=X; }` is
//     `declare -n ref="X"` in bash, because the binding `local` just made has
//     never held anything;
//   - a name with neither joins onto nothing, which leaves the fragment
//     standing on its own.
func (r *Runner) namerefAppendedTarget(name, value string, adopts bool) string {
	if target, is := r.nameref[name]; is {
		return target + value
	}
	if held, set := r.getVar(name); set && adopts {
		return held + value
	}
	return value
}

// declareNameref is one operand of a declaration carrying the `n` letter.
//
// The letter does not store anything: `typeset -n r=v` records that `r` is a
// reference to `v`, and `typeset -n r` records that `r` is a reference with
// nothing to point at yet — which the first assignment through it then aims.
// Both shells list the second as `declare -n r` and `typeset -n r`.
//
// Two refusals, and they are per dialect rather than shared because the
// wording and the reach differ. Both shells refuse a target that is not a
// name, and both complain about a reference that reaches itself; what they do
// about the second one is [Semantics.NamerefCycleIsRefused], where the
// measurements are.
// adopts says a value already standing under the name may aim the reference —
// false where *this declaration* created the cell, which is a binding nothing
// has written to whatever the name meant outside it. Measured 2026-09-17 on
// bash 5.3.20: `outer=good` and then `f(){ local -n outer; }` or `f(){
// declare -n outer; }` leave `declare -n outer` unaimed, where `f(){ declare
// -gn outer; }` — no new cell — aims at `good`, and `f(){ local x=good;
// local -n x; }` aims at it too.
func (r *Runner) declareNameref(builtin, name, target string, df *declareFlags,
	hasValue, appends, frozen, adopts bool, held declarationHeld, fresh bool,
) int {
	// A refusal this declaration **reports** leaves the name the way the
	// operand found it, letters and all — see declarationtakenback.go, where
	// the rows are. Through one door because there are eight of them and they
	// are the same answer: a `refuse(…)` that forgot the take-back would be a
	// letter left standing under one wording alone.
	refuseAs := func(speaker, wording string) int {
		code := r.refuseNameref(speaker, wording)
		r.takeTheDeclarationBack(name, held, fresh)
		return code
	}
	refuse := func(wording string) int { return refuseAs(builtin, wording) }
	// The word a reported refusal names, which is the operand's own except
	// where the appending spelling has joined it onto something — see there.
	reported := target
	// namerefSelfReferenceIsSpokenByTheShell: the **appending** spelling's
	// self-reference diagnostics carry no builtin name, and that is the one
	// thing about them the plain spelling does not share. Measured 2026-09-23
	// on bash 5.3.20, scripts under a scratch HOME:
	//
	//	typeset -n s=s                  typeset: s: nameref variable self
	//	                                references not allowed
	//	typeset -n ref=r
	//	  typeset -n ref+=ef            ref: nameref variable self references
	//	                                not allowed
	//	f(){ local -n ref=ref; }        local: warning: ref: circular name
	//	                                reference
	//	                                warning: ref: circular name reference
	//	f(){ local -n ref=r
	//	     local -n ref+=ef; }        warning: ref: circular name reference
	//
	// So it is one warning where the plain spelling writes two, and the
	// refusal is spoken as the shell where the plain one is spoken as the
	// builtin. Both halves come out of the same empty name: the builtin's
	// copy of the warning is the one that is not written, and the refusal
	// loses the same prefix.
	//
	// Only these two. The append's **bad target** keeps the builtin's name —
	// `typeset -n ref=var; typeset -n ref+=' bad'` is `typeset: ` bad': not a
	// valid identifier` there — so the empty speaker is carried to the self
	// reference alone rather than made the whole call's.
	selfSpeaker := builtin
	if appends {
		selfSpeaker = ""
	}
	// The readonly refusal a **frozen reference** makes, in the one place its
	// order against the other two is measured. bash 5.3.20 puts the bad
	// target ahead of it and nothing else: `v=1; declare -rn r=v` then
	// `declare -n r=1x` is ``declare: `1x': invalid variable name for name
	// reference`` where `declare -n r=ok` is `declare: r: readonly
	// variable`. So it sits behind the target's own check and in front of
	// everything that changes the name.
	//
	// A frozen name that is **not** a reference refuses a `-n` declaration in
	// bash too — `readonly v=1; declare -n v=w` is `declare: v: readonly
	// variable` at 1 there and a silent 0 here — and that half is left alone
	// deliberately. It is not this change's claim, and refusing on it turns a
	// *second* defect into a diagnostic the reference shell does not write:
	// three of the panel's shells unset OPTARG when `getopts` runs out of
	// options, which takes a freeze on it away, and this shell keeps both.
	// See #3146. Every row below is a reference this shell made frozen
	// itself, so this shell's own record is what it consults.
	refuseFrozen := func() bool {
		if !frozen {
			return false
		}
		r.refuseReadonly(name, assignedByDeclaration)
		return true
	}
	if !hasValue {
		if !r.isNameref(name) {
			// The valueless form over a name carrying an array, which both
			// shells refuse on the attribute alone and in the same words —
			// no axis, and no other refusal to race, because there is no
			// target here to be a bad name or a self reference. See
			// [NamerefArrayRefusal].
			if r.namerefArrayAttribute(name) {
				return refuse(Wording(r.diag().NamerefCannotBeAnArray,
					"%[1]s: reference variable cannot be an array", name))
			}
			// **A value the name already holds aims the reference.** The
			// letter on its own does not always leave a reference with
			// nothing to point at: measured 2026-09-17 on bash 5.3.20 and
			// ksh93u+ 2012-08-01, script files under `env -i`, `good=G;
			// r=good; typeset -n r` lists back as a reference to `good` in
			// both and `$r` reads `G`. Only a name nothing has set becomes
			// the unaimed reference below.
			//
			// Every value is adopted, not only the ones that read as names:
			// `a=(p q); t=a[1]; declare -n t` aims at the element and `$t`
			// is `q`. What is *not* a possible target is refused in the
			// declaration's own words — `e=""; declare -n e` and `b=/;
			// typeset -n b` both report the bad target at 1 and leave the
			// name the plain scalar it was, in bash and in ksh93 alike
			// (ksh93 ends the script over it, which refuseNameref already
			// asks).
			//
			// The self-reference refusals the valued form makes are
			// deliberately **not** asked here, and that is measured rather
			// than an omission: `declare -n s=s` is `nameref variable self
			// references not allowed` at 1 in bash 5.3.20, while `s=s;
			// declare -n s` is a silent 0 that lists as `declare -n s="s"`
			// and warns `circular name reference` at the first read. So the
			// value route goes through the target's validity and nothing
			// else.
			held, set := r.getVar(name)
			if set && adopts && !r.namerefTargetIsAName(held) {
				// A value the name was already holding takes the `n`
				// letter's sentence whatever it is, the empty string
				// included — the written route's exception is the written
				// route's. See namerefBadTargetWording.
				return refuse(r.namerefBadTargetWording(held, false))
			}
			// And a frozen name takes no reference, behind the bad target:
			// measured 2026-12-01, `readonly b=1; typeset -n b` is the bad
			// target `1` in ksh93u+ and bash 5.3.20 alike, and `x=1;
			// readonly b=x; typeset -n b` and `readonly b; typeset -n b` are
			// the freeze in both (#7203).
			if refuseFrozen() {
				return 1
			}
			if set && adopts {
				r.namerefEmptiesTheCell(name, df)
				r.setNameref(name, held)
				return 0
			}
			r.namerefEmptiesTheCell(name, df)
			r.setNameref(name, "")
			return 0
		}
		// A second `typeset -n r` over a reference that is already aimed
		// leaves it aimed, measured in both: the letter says what the name
		// *is*, and saying it twice says nothing new — unless the reference
		// is frozen, where saying it again is refused.
		if refuseFrozen() {
			return 1
		}
		r.namerefKeepsOnlyThisLinesFolding(name, df)
		return 0
	}
	d := r.diag()
	// Resolved once, before anything is reported, because the answer decides
	// which of three refusals speaks for this line — and asked only where the
	// name really carries an array, so an ordinary `typeset -n r=v` over a
	// scalar never reaches an unanswered field. See [NamerefArrayRefusal].
	arrayed := r.namerefArrayAttribute(name)
	var shape NamerefArrayRefusal
	if arrayed {
		shape = r.namerefArrayRefusal()
		if r.unspecified {
			return r.status
		}
		if shape == NamerefArrayCheckedFirstOnTheContents && r.namerefArrayContents(name) {
			return refuse(Wording(d.NamerefCannotBeAnArray,
				"%[1]s: reference variable cannot be an array", name))
		}
	}
	// The one shape the late answer still reaches: a bare attribute under the
	// contents reading is *not* an array, so the late check must not fire on
	// it either.
	refusedLate := arrayed && shape == NamerefArrayCheckedLastOnTheAttribute
	// **The appending spelling joins before anything reads the word.** The
	// `+=` is not a second way to aim a reference: `typeset -n ref=var;
	// typeset -n ref+=[@]` points at `var[@]`, so every check below weighs
	// the join rather than the fragment the operand carried. See
	// namerefAppendedTarget for the three bases and their rows.
	//
	// The freeze is refused **ahead** of the join, which is the reverse of
	// the order the plain spelling keeps and is measured that way rather than
	// chosen. bash 5.3.20, 2026-09-23, after `v=1; declare -rn r=v`:
	//
	//	declare -n r=1x       `1x': invalid variable name for name reference
	//	declare -n r+=-x      r: readonly variable
	//	declare -n r+=x       r: readonly variable
	//	declare -n r+=        r: readonly variable
	//	declare -rn r='v[0]'
	//	  then declare -n r+=x    r: readonly variable
	//
	// So the bad target goes first when the operand brought a whole word and
	// the freeze goes first when it brought a fragment — in the second the
	// name's own contents are half of the word, and there is nothing to weigh
	// until the frozen name has been consulted. The array refusal stays in
	// front of both: `declare -a a=(1); readonly a; typeset -n a+=X` is
	// `a: reference variable cannot be an array` there, and it is already
	// above.
	if appends {
		// **A name already carrying an array refuses the letter here** rather
		// than at the end of the line. `declare -a a=(x); typeset -n a+=-b`
		// is `a: reference variable cannot be an array` in bash 5.3.20, where
		// the plain `typeset -n a=1b` over the same array answers the **bad
		// target** instead: the written spelling weighs the word it was
		// handed and never looks at the name, while this one has no word at
		// all until the name has been read, and the name is what is wrong.
		//
		// The control that makes this a real order rather than a coincidence
		// is a join that *would* have been a good target: `typeset -n a+=b`
		// over the same array is the array sentence too, so the refusal is
		// not the join's.
		if refusedLate {
			return refuse(Wording(d.NamerefCannotBeAnArray,
				"%[1]s: reference variable cannot be an array", name))
		}
		// A **frozen** name is settled ahead of the join in the same way —
		// `v=1; declare -rn r=v; declare -n r+=' x'` is `r: readonly
		// variable` where the plain `declare -n r=1x` is the bad target —
		// and there is deliberately no line for it here. Mutation says so:
		// with a refusal written at this point and then taken away again,
		// every frozen row answered the same, because the appending spelling
		// already reaches the attribute-over-a-frozen-name refusal one level
		// up and the written spelling does not. A second copy here would
		// have been a line that could never be wrong, which is the same as a
		// line that says nothing.
		//
		// The join is what is **weighed**; the fragment is what is **named**.
		// bash reports the operand's own word and not the word the join made
		// of it — `typeset -n ref=var; typeset -n ref+=' bad'` names ` bad`
		// and `typeset -n ref=v; typeset -n ref+=-x` names `-x` — so the two
		// part here and the reported refusals below take the written one.
		//
		// The sentence itself is deliberately left where it stands. bash
		// draws the declaration's ordinary `not a valid identifier` for these
		// and the `n` letter's own sentence for a whole word, and which of
		// the two a refusal takes is the wordings group's question rather
		// than this rule's: what is measured here is that the reference ends
		// up aimed at the join.
		reported, target = target, r.namerefAppendedTarget(name, target, adopts)
	}
	// A **member path with no parent**, which is refused in words of its own
	// and ahead of the bad-name check: the parent is half of what makes a
	// member path a name here, so behind that check this sentence could never
	// be reached. The shape is still settled first — `typeset -n c=1a.b` is
	// the bad-name refusal in ksh93u+ and `typeset -n c=qq.b` is this one —
	// which is namerefMemberWithoutAParent asking for a well-formed path.
	// See interp/namerefmember.go.
	if r.namerefMemberWithoutAParent(target) {
		return refuse(Wording(d.NamerefTargetHasNoParent,
			"%[1]s: no parent", reported))
	}
	if !r.namerefTargetIsAName(target) {
		// The empty word is the written route's own exception, and an
		// **appended** fragment takes the builtin's sentence outright. See
		// namerefBadTargetWording, where the eleven words are.
		return refuse(r.namerefBadTargetWording(reported, appends || reported == ""))
	}
	aim, aimIsAName := r.namerefAim(target, df)
	if !aimIsAName {
		// The letter shaped the name into something that is not one, which
		// is refused **in silence** — see namerefAim. Behind the check above
		// and not folded into it, because the two are worded differently and
		// the difference is measured: the word as written gets the sentence,
		// what the letters made of it gets nothing at all.
		//
		// And it leaves behind what the reported refusals do not: the letters
		// stand on a binding that was already there or that this call made
		// local, and only a name brought into being at the top level goes.
		// See takeBackTheNameItMade.
		r.takeBackTheNameItMade(name, held, fresh)
		return 1
	}
	// And what the letters made of it is what a dialect that settles the
	// target here settles: the fold shapes the word and the settling reads
	// the shaped one. The two never meet in a real dialect — the column that
	// settles refuses an `n` letter in company at all, see
	// Semantics.NamerefLetterStandsAlone — so the order is the one the two
	// rules read in rather than a measurement.
	if settled, ok := r.namerefTargetSettledHere(aim); ok {
		aim = settled
	} else if r.unspecified || r.badSubscript {
		// The subscript would not evaluate, which in the column that
		// evaluates it here is this declaration's failure rather than a
		// later read's. badSubscriptToADeclaration has already reported it
		// and decided how much of the input goes with it.
		return r.status
	}
	if refuseFrozen() {
		return 1
	}
	if target == name || aim == name || r.namesAnElementOf(name, target) {
		// A reference aimed straight at itself, and **where it is written
		// decides what happens to it**.
		//
		// An **element of its own name** is aimed at itself too, and the same
		// rule reaches it: measured 2026-09-23 against bash 5.3.15 in the
		// pinned image and bash 5.3.20 on macOS, `declare -n g='g[0]'` and
		// `declare -n m='m[2]'` are `nameref variable self references not
		// allowed` at 1 with the name never brought into being, and
		// `f() { local -n j='j[0]'; }` writes the circular warning twice at 0
		// and keeps the reference — which is the same top-level-against-
		// function split this branch already draws. The control is an element
		// of *another* name: `declare -n h='k[0]'` is 0 in both. Every one of
		// those was 0 and silent here (#4178).
		//
		// At the top level both shells refuse — measured, `typeset -n r=r`
		// is `nameref variable self references not allowed` in bash 5.3.20
		// and `invalid self reference` in ksh93u+ — so that much is the
		// core's answer and no axis is asked. There is nowhere for the name
		// to refer *out* to, which is the whole of why it is refused.
		//
		// Where the declaration makes a local there is somewhere, and
		// `local -n r=r` is the ordinary spelling of "give me a handle on the
		// outer variable of the same name". **Whether the declaration makes a
		// local decides**, and the two shells agree on it: bash takes the
		// reference, says so twice, and resolves it outward; ksh93 takes it
		// silently inside a `function`-form body, or a POSIX-form one called
		// from such a body, and resolves it to the outer `r`. A POSIX-form
		// function with no `function` caller makes no local in ksh93, so
		// there it is the top level's refusal, and that is what #3048
		// measured. Measured 2026-12-27 on ksh93u+ 2012-08-01, five runs a
		// row, every run identical (#7950):
		//
		//	r=5; function f { typeset -n r=r; echo $r; r=7; }; f; echo $r   5, 7
		//	r=5; f() { typeset -n r=r; }; f                              invalid self reference
		//	r=5; function g { f; }; f() { typeset -n r=r; echo $r; }; g   5
		//
		// So inside a function the question is asked only of a dialect that
		// refuses a cycle ([Semantics.NamerefCycleIsRefused], the split over
		// the *pair* `typeset -n a=b; typeset -n b=a` that the branch below
		// reaches): one that takes a cycle takes this as well, and one that
		// refuses a cycle still takes a self reference with somewhere outer
		// to refer to, which is whether the declaration made a local.
		if len(r.scopes) == 0 || (r.ask(r.sem().NamerefCycleIsRefused, "a name reference that reaches itself") &&
			!r.typesetDeclaresALocalHere()) {
			return refuseAs(selfSpeaker, Wording(d.NamerefSelfReference,
				"%[1]s: invalid self reference", name))
		}
		if r.unspecified {
			return r.status
		}
		// Between the two halves of the warning, and that is measured rather
		// than convenient: `f(){ typeset r=(a b); typeset -n r=r; }` in bash
		// 5.3.20 writes the *builtin's* `warning: r: circular name
		// reference` and then the array refusal at 1, and never the shell's
		// second copy. So the array check sits inside the warning rather
		// than before or after it.
		r.warnAboutASelfReferenceOnTheBuiltin(selfSpeaker, name)
		if refusedLate {
			r.sayOwedPairOverACycle(name)
			return refuse(Wording(d.NamerefCannotBeAnArray,
				"%[1]s: reference variable cannot be an array", name))
		}
		r.warnAboutACycle(name)
		// Over the shell's own cycle, the pair a local made there says,
		// after this one. See Runner.localOverACycle (#7940).
		r.sayOwedPairOverACycle(name)
		// The cell is emptied here too, and it is not the one the reference
		// reads: `local -n r=r` refers *out*, to the copy the oldest scope
		// that shadowed the name is holding, which is untouched by this
		// (#3048). What goes is the value standing in the live table under
		// the name this binding just took over.
		r.namerefEmptiesTheCell(name, df)
		r.setNameref(name, aim)
		return 0
	}
	if r.namerefSelfReference(name, aim) {
		if r.ask(r.sem().NamerefCycleIsRefused, "a name reference that reaches itself") {
			return refuse(Wording(d.NamerefSelfReference,
				"%[1]s: invalid self reference", name))
		}
		if r.unspecified {
			return r.status
		}
		// The other answer: the reference is made, silently, and the
		// complaint arrives when something reads through it. Measured on
		// bash 5.3.15 — `declare -n a=b; declare -n b=a` is a silent 0 and
		// `echo "$a"` is then `warning: a: circular name reference` followed
		// by an empty line — so nothing is said here. See warnAboutACycle,
		// which is the read's half.
	}
	if refusedLate {
		return refuse(Wording(d.NamerefCannotBeAnArray,
			"%[1]s: reference variable cannot be an array", name))
	}
	r.namerefEmptiesTheCell(name, df)
	r.setNameref(name, aim)
	return 0
}

// namerefAim is what the letters on a `-n` declaration make of the name the
// reference is aimed at.
//
// **A reference's own cell holds the target's name**, so a letter that shapes
// a value shapes that name — the same letter, doing the same thing, to the
// one string the cell has. Measured 2026-09-18 on bash 5.3.20, `env -i` with
// a scratch HOME, from a file, with `v=1` and `V=BIGV`:
//
//	declare -nu r=v     declare -nu r="V"     and `$r` reads BIGV
//	declare -nl r=V     declare -nl r="v"     and `$r` reads 1
//	declare -nu r=a[1]  declare -nu r="A[1]"  the element of `A`, not of `a`
//	declare -ni r=v     refused at 1, in silence, and nothing is made
//
// The last row is the same rule reaching its end: the integer letter makes
// what the cell holds a **number**, and a number is not a name. So the
// declaration has nowhere to aim and is refused — with no sentence at all,
// which is measured and is the one thing here that is not simply the letter
// doing its job. The word as *written* still gets the ordinary complaint:
// `declare -ni r=1` is “declare: `1': invalid variable name for name
// reference“ in that shell, because `1` fails the check on the written word
// before this is reached, where `declare -ni r=v` passes it and fails here.
//
// The fold runs **in front of** the self-reference check and the written word
// is still tested too, which is two measurements rather than one: `declare
// -nl r=R` is `nameref variable self references not allowed` — the fold is
// what made it one — and `declare -nu r=r` is the same refusal, where the
// fold alone would have aimed it at `R` and let it through. `declare -nu r=R`
// is taken at 0, which is the control that says the comparison is not merely
// case-blind.
//
// Core rather than an axis for the reason the rest of interp/nameref.go is:
// bash is the only column that reads the two letters together at all. The
// other shell that spells a reference refuses the pair at the option parser
// and never arrives — see Semantics.NamerefLetterStandsAlone.
//
// Read off the declaration's own letters rather than off the name's, because
// the two answer different questions: an attribute the name was already
// carrying is discarded by this very declaration and shapes nothing. See
// namerefEmptiesTheCell.
func (r *Runner) namerefAim(target string, df *declareFlags) (string, bool) {
	if df.integer && !df.integerOff {
		return "", false
	}
	switch {
	case df.lower:
		return r.caseChanged(target, unicode.ToLower), true
	case df.upper:
		return r.caseChanged(target, unicode.ToUpper), true
	}
	return target, true
}

// namerefTargetSettledHere is the target a reference records where the
// dialect settles it **at the declaration** rather than at every read.
//
// Two shapes and one rule. A subscript is arithmetic, so it is evaluated now
// and the number is what the reference holds — which is why a later change to
// the variable the subscript named moves nothing. And a target that is itself
// a reference is followed to the end of its chain now, so re-aiming the
// middle link afterwards leaves this one where it was. See
// Semantics.NamerefTargetResolvedWhenAimed, where the panel is.
//
// A **keyed table's** subscript is a key rather than an expression and is
// left as written, in that column as much as in the other:
// `typeset -A m=([k]=1); typeset -n r=m[k]` lists `m[k]` in both. The same
// question a declaration's own subscripted operand asks, answered through the
// same function, so the two cannot come to read one set of brackets two ways.
//
// A **negative** subscript is resolved too, against the array as it stands:
// `a=(x y z); typeset -n r=a[-1]` records `a[2]`. Which is the position the
// element store would have used, so it is the store's own arithmetic and not
// a second copy.
//
// The second result is false where nothing was settled — either because the
// dialect does not settle here, or because the subscript would not evaluate,
// which in this column is the declaration's own failure and is reported as
// one.
func (r *Runner) namerefTargetSettledHere(target string) (string, bool) {
	base, sub, element := r.indirectElement(target)
	chained := !element && r.isNameref(target)
	if !element && !chained {
		// A plain name is the same declaration under either answer, so the
		// axis is not put to a dialect that only ever writes one.
		return "", false
	}
	if !r.ask(r.sem().NamerefTargetResolvedWhenAimed,
		"a name reference's target being settled at the declaration") {
		return "", false
	}
	if chained {
		end, _ := r.namerefTarget(target)
		return end, true
	}
	if _, _, isKey := r.subscriptedOperandKey(base, sub, r.assocDeclared(base)); isKey {
		// A key, not an expression — and not evaluated in either column.
		return target, !r.unspecified
	}
	if r.unspecified {
		return "", false
	}
	// The same put-aside declareElement makes for the same complaint: the
	// sentence is the *language's* — `typeset: @: arithmetic syntax error` —
	// so the builtin leaves the location and is recorded for the one reader
	// that still names it. Without it the subscript this declaration cannot
	// evaluate was reported with an empty name where the element store one
	// function over reports the builtin's.
	outer := r.inBuiltin
	r.inBuiltin, r.declarationSpeaker = "", outer
	defer func() { r.inBuiltin, r.declarationSpeaker = outer, "" }()
	idx, err := r.subscriptValueOfReference(sub)
	if err != nil {
		r.badSubscriptToADeclaration(sub, err)
		return "", false
	}
	if idx < 0 {
		// Counted forwards from the end the array has *now*, which is the
		// whole of what settling it here means for a negative.
		if pos, in := r.elemPos(r.arraysAt(base), idx); in {
			idx = pos + r.arrayBase()
		}
	}
	return base + "[" + itoa(idx) + "]", true
}

// namerefEmptiesTheCell is what a `-n` declaration does to whatever the name
// was holding: the name becomes a **reference**, and a reference has no value
// under it. Both shells discard it, and the discard is not a fact about scope
// — `r=OUTER; typeset -n r=v; unset -n r` reads the name as unset at the top
// level, inside a function, and through `-g` alike, in bash 5.3.20 and in
// ksh93u+ 2012 (#3084). The reference hides the discard everywhere else,
// because a read of the name goes through it; `unset -n` is what takes the
// reference away and asks the cell underneath what it holds.
//
// The value is the only thing that goes of what the *name* holds. Most
// attributes stay, because the same declaration applied them a few lines
// earlier and `unset`'s clearing would take them straight back off; and the
// reference itself is recorded after this, in the nameref table rather than in
// a parameter one.
//
// **The three attributes that fold a value go with the value**, and that is
// measured rather than derived from the sentence above. With `tgt=T`,
// `typeset -i k; typeset -n k=tgt` lists as `declare -n k="tgt"` in bash
// 5.3.20 with no `i` left in it, and so do the `-l` and `-u` spellings, while
// `typeset -x k` keeps its `x` — `declare -nx k="tgt"`. The behavior agrees
// with the listing in both shells: `typeset -i k; typeset -n k=tgt; k=3+4`
// leaves `tgt` holding the text `3+4` in bash 5.3.20 and ksh93u+ alike, so
// the attribute is gone rather than merely unlisted. A reference holds no
// value, and an attribute that exists to fold one has nothing to fold.
//
// Only what the *declaration* discards. An attribute that arrives afterwards
// is the reference's own and is kept: `typeset -n y; typeset -i y` lists as
// `declare -in y` there.
//
// **And only what it found already standing.** A letter written on the `-n`
// line itself is the reference's own from the start and survives: measured
// 2026-09-18 on bash 5.3.20, `v=1; declare -nu r=v` lists as `declare -nu
// r="V"` where `declare -u r; declare -n r=v` lists as `declare -n r="v"` —
// the same letter, kept in one and discarded in the other, and the only
// difference is which line wrote it. That is why df is read here rather than
// the maps: by the time this runs applyAttributes has already put this
// line's letters in them, so the maps can no longer say which line they came
// from. See namerefAim for what the kept letter then does to the name the
// reference is aimed at.
//
// The **array attribute goes with it**, and that is measured rather than
// assumed. Almost no array reaches here at all — a `-n` declaration over one
// is refused, see [NamerefArrayRefusal] — but one shape does: ksh93 takes
// `typeset -a r; typeset -n r=v`, because a bare indexed attribute is not yet
// an array there. Its own listing then writes `typeset -n r=v` with no `-a`
// left in it, and `unset -n r` afterwards leaves `typeset -p r` with nothing
// to print and `${r-GONE}` reading GONE (#3103). So the attribute is
// discarded with the value rather than surviving under the reference, which
// is also the only reading that keeps `${#r[@]}` from answering for a name
// that reads as unset.
//
// Nothing here runs on a refusal. A `-n` declaration the shell will not make
// leaves the name exactly as it found it — measured, `r=OUTER` followed by
// `typeset -n r=NOT_A_NAME` or by a refused self reference reports 1 and
// leaves `r` holding OUTER in both shells — so every caller is on a path that
// has already decided the reference is going to be made.
func (r *Runner) namerefEmptiesTheCell(name string, df *declareFlags) {
	r.arraysDel(name)
	r.dropAssocTable(name)
	r.namerefKeepsOnlyThisLinesFolding(name, df)
	// hideVar rather than a bare delete: a name that came from the
	// environment is not in Vars to begin with, so deleting nothing would
	// leave the inherited value answering every read of the cell the
	// reference has just taken over.
	r.hideVar(name)
}

// namerefKeepsOnlyThisLinesFolding takes the three value-shaping attributes
// off a name a `-n` declaration has just made a reference of, except the ones
// that declaration wrote itself.
//
// Its own function because a *second* `typeset -n r` over a reference that is
// already aimed changes nothing else at all and still does this: measured
// 2026-09-18 on bash 5.3.20, `declare -nu r=v` lists as `declare -nu r="V"`
// and a bare `declare -n r` after it lists as `declare -n r="V"` — the letter
// gone, the name it had already folded left standing. So the discard belongs
// to the `n` letter rather than to the emptying of the cell, and the two
// paths through the declaration share it.
func (r *Runner) namerefKeepsOnlyThisLinesFolding(name string, df *declareFlags) {
	if !df.integer {
		r.attrClear(name, attrInteger)
	}
	if !df.lower {
		r.attrClear(name, attrLower)
	}
	if !df.upper {
		r.attrClear(name, attrUpper)
	}
}

// namerefAttributeRemoved is `typeset +n r`: the reference goes and **the name
// it pointed at stays behind as the value**.
//
// Measured 2026-09-17 from script files under `env -i PATH=/usr/bin:/bin
// LC_ALL=C` with a scratch HOME, with `v=bar; typeset -n foo=v`:
//
//	                          bash 5.3.20            ksh93u+ 2012-08-01
//	typeset +n foo            declare -- foo="v"     foo=v
//	then `echo "$foo"`        v                      v
//	typeset -n g; typeset +n g   declare -- g        the name, with no value
//	h=1; typeset +n h         declare -- h="1"       h=1
//
// Unanimous across the two shells that spell a reference, so no axis is
// asked. The value is the **target's name** and not what the target holds,
// which is the row that says the reference was not followed: `$foo` reads `v`
// afterwards and not `bar`.
//
// Here the letter did nothing at all: `f.nameref = !f.remove` recorded a plus
// as "no `n` letter on this line", so `typeset +n foo` left the reference
// standing and every later read still went through it. That is a silent
// no-op on a declaration a script wrote on purpose — and worse than nothing,
// because the redirect this is asked in front of would then have carried the
// rest of the operand off to the target.
//
// It reports whether this operand is **finished**, which is not the same as
// whether it did anything. A `+n` on a name that is not a reference falls
// through to the ordinary declaration, which is what leaves `h=1; typeset +n
// h` the plain `h=1` both shells list — and so does a reference with nothing
// to point at, because there is no value to leave behind and the name is then
// an ordinary valueless declaration: `typeset -n g; typeset +n g` lists as
// `declare -- g` there and as a bare `g` in ksh93, which is what
// declareEmpty already writes.
func (r *Runner) namerefAttributeRemoved(name string) (finished, consumed bool) {
	if !r.isNameref(name) {
		return false, false
	}
	if text := r.nameref[name]; r.referenceResolvesOutward(name) && !r.attrHas(name, attrReadonly) {
		// A reference that resolves outward says the circular pair and
		// leaves its own text behind as the value: measured 2026-12-27 on
		// bash 5.3.20, `x=G; g(){ declare -n x=y y=x; declare +n x; declare
		// -p x; }; g` is two circular warnings and `declare -- x="y"`, and
		// the shell's own x is still G. Here it left an empty `x` (#7932).
		r.warnAboutACycle(name)
		r.warnAboutACycle(name)
		r.unsetNameref(name)
		r.setVar(name, text)
		return true, false
	}
	if r.nameref[name] != name && !r.cycleIsAFunctions(name) {
		if _, cycle, _ := r.namerefWalk(name); cycle {
			// The shell's own cycle keeps the reference: the letter does not
			// come off, and the pair is all that is said. Measured
			// 2026-12-27 on bash 5.3.20, `declare -n x=y y=x; declare +n x`
			// is two circular warnings, 0, and `declare -n x="y"` still;
			// `typeset +n x y` the pair about each, and `declare -g +n x`
			// in a function the same. Here the reference came off and left
			// an empty `x` (#7932).
			r.warnAboutACycle(name)
			r.warnAboutACycle(name)
			return true, false
		}
	}
	target, aimed := r.namerefTarget(name)
	// A **frozen reference that is aimed** may not be taken apart: measured
	// 2026-09-17, `w=2; declare -rn k=w; declare +n k` is `declare: k:
	// readonly variable` at 1 in bash 5.3.20, and `k` is still the frozen
	// reference afterwards. It is the freeze the *reference* carries, which
	// is the half `unset -n` already asks and the opposite of what a write
	// through one asks.
	//
	// **A frozen reference with nothing to point at is not refused**, and
	// that is the half this used to get wrong by asking before it knew.
	// Measured 2026-09-24 against bash 5.3.20 and bash 5.3.15, which agree:
	//
	//	declare -rn foo; typeset +n foo    0, and `declare -r foo` after it
	//	w=2; declare -rn k=w; typeset +n k `k: readonly variable` at 1
	//
	// Here both were refused, so the first left `declare -nr foo` standing
	// and wrote a sentence bash does not. The split is the whole of it: an
	// aimed reference has a target whose name the letter would leave behind
	// as a **value**, and writing a value into a frozen name is what the
	// freeze is about; an unaimed one has no value to leave, so taking the
	// letter off changes nothing the freeze protects and the name is simply
	// the frozen empty declaration it already was.
	//
	// Core rather than an axis, because bash is the only column that can be
	// asked: ksh93u+ answers `typeset -rn` with its usage block at 2 and so
	// never makes a frozen reference at all — the same ground the frozen
	// reference's other rules are already recorded on.
	//
	// attributeRatherThanAValue is the form this is: a declaration asking a name
	// to give an attribute up, whose sentence is the declaration's and
	// which gives up nothing of the enclosing line.
	if aimed && r.refuseReadonly(name, attributeRatherThanAValue) {
		return true, false
	}
	r.unsetNameref(name)
	if !aimed {
		// Nothing to leave behind, so the operand falls through to the
		// ordinary declaration it now is — and **the letter is spent**,
		// which is what the second result says. `typeset -n g; typeset +n g;
		// typeset -p g` was `g: not found` here against `declare -- g` in
		// bash 5.3.20 and a bare `g` in ksh93u+: the fall-through reached
		// declareEmpty with the `n` letter still set, declareEmpty read that
		// as a line *adding* an attribute to a name rather than bringing one
		// into being, and so created no cell for a listing to print. The
		// hide namerefEmptiesTheCell put on the name comes off with the
		// declaration; it needed no undoing of its own, which a mutation
		// proved by leaving one in and killing nothing.
		//
		// The **value** agreed all along: the name reads unset in all three
		// shells, `${g-UNSET}` is UNSET everywhere, so what was wrong was
		// the listing alone. Measured 2026-09-23 against bash 5.3.20, with
		// the controls that already agreed and still do — a reference that
		// *was* aimed leaves the target's name behind (the branch below), a
		// name that was never a reference is untouched, and `unset -n` still
		// takes the name away outright in both (#4178).
		return false, true
	}
	// The target's *name*, which is what the reference was holding — not
	// what the target holds, which is the row that says the reference was
	// not followed: `$foo` reads `v` afterwards and not `bar`.
	r.setVar(name, target)
	return true, false
}

// unsetNameref takes the reference attribute off a name, which is what
// `unset -n` does and what an ordinary `unset` does not: the plain spelling
// removes what the reference points at and leaves the reference aimed at a
// name that is now gone.
func (r *Runner) unsetNameref(name string) { delete(r.nameref, name) }

// warnAboutACycle is the read's half of Semantics.NamerefCycleIsRefused's
// second answer: the dialect that lets a cycle be built says so when
// something reads through one.
//
// Spoken as the *shell* and not as a builtin, measured: `bash: line 1:
// warning: a: circular name reference`, where the refusals on the same
// builtin carry `declare:` in front of them. The read still answers — an
// empty value, which is what a name resolving to itself already gives — so
// this adds a sentence and changes no value.
func (r *Runner) warnAboutACycle(name string) {
	if r.cyclePairOpensWith != "" {
		// The pair's first warning names the operand the declaration was
		// written through. See Runner.declarationLandsOnASelfReference.
		name, r.cyclePairOpensWith = r.cyclePairOpensWith, ""
	}
	if !r.cycleWarningCounted(name) {
		// Said as often as the expansion it belongs to says it, and no more.
		// See cyclewarnings.go.
		return
	}
	r.sayCycleWarning(name)
}

// cycleWriteRefused is what a write through a reference cycle says and what it
// costs, which **the operation decides**: the cycle is the same in every row.
// Measured 2026-12-27 on bash 5.3.20, `-c` with `X` as `$0`, five runs a row,
// every run identical, each line run as `declare -n a=b b=a; LINE; echo end`
// (#7879):
//
//	a=1               one warning, and the script ends at 1
//	a+=1              the same: the append reads nothing first
//	declare a=1       two warnings, and `end 0`
//	declare a+=1      the same
//	f(){ a=1; echo inf; }; f   one warning, the script ends at 1
//	(a=1; echo sub)   the subshell ends at 1 and the line after it runs
//	set -o posix; a=1 one warning, the script ends at 127
//
// So the bare assignment is a **failed assignment**, costing exactly what a
// readonly reassignment costs — `readonly r; r=2` ends the script at 1, and at
// 127 under `-o posix`, the same pair — and it goes the readonly refusal's
// route with the cycle's sentence in place of the freeze's, 127 and all (see
// Runner.posixModeEndsTheAssignmentAtTheStringsStatus, #7912). A declaration of
// the name says the warning twice and fails nothing, where a readonly name's
// declaration fails at 1: the sentence there is not the readonly one and
// neither is the cost.
//
// `export a=1` and `readonly a=1` are a declaration too, one warning more and
// failing at 1 (see declarationOverACycle, which says the operand's own).
// Every other form keeps the one warning it had; what `read`, `printf -v`,
// arithmetic and the prefix spelling say over a cycle is #7891.
func (r *Runner) cycleWriteRefused(name, value string, form assignForm) {
	switch {
	case r.cycleIsAFunctions(name):
		// A cycle of a function's own references is not this one: measured,
		// `g(){ declare -n x=y y=x; x=1; echo NOPE; }; g` is a depth warning
		// and `NOPE`, the write having landed somewhere. Left as it was.
		if r.chainReachesASelfReference(name) {
			// A write through a chain to a self reference is the depth
			// warning where the read is the circular one: measured
			// 2026-12-28 on bash 5.3.20, `x=5; f(){ local -n x=x; local
			// -n z=x; z=7; }; f` leaves x at 5, the same sentence for
			// `z+=1`, `read z`, `printf -v z` and `for z in q` (#7987). An
			// arithmetic store looks at the name first and says the
			// circular warning ahead of it (#8008). The value lands on the
			// shell's own cell of the name written (#8050): see
			// Runner.depthWriteLandsOnTheShellsOwnCell.
			if r.arithStoring != arithNotStoring {
				r.warnAboutACycle(name)
			}
			r.warnAboutNamerefDepth(name)
			r.depthWriteLandsOnTheShellsOwnCell(name, value, form)
			return
		}
		r.warnAboutACycle(name)
	case r.arithStoring != arithNotStoring:
		// An arithmetic store says it twice and fails nothing: measured
		// 2026-12-27 on bash 5.3.20, `let a=1`, `((a=1))` and `echo
		// $((a=3))` are two warnings at their own status, and `let a++` and
		// `((a+=1))` three, the read's one ahead of the store's pair (#7891).
		r.warnAboutACycle(name)
		r.warnAboutACycle(name)
	case form == assignedAlone && r.inBuiltin == "" && r.arithCommand == 0,
		r.storingTheLoopName:
		// A `for` variable is refused the same way, and refuseWithASentence
		// gives up the loop for it. See Runner.outputParameterIsACycle.
		r.refuseWithASentence(name, form, r.sem().ReadonlyReassignmentFatal, r.cycleSentence(name))
	case form == assignedByDeclaration && (r.inBuiltin == "export" || r.inBuiltin == "readonly"):
		// One more after the operand's own (see declarationOverACycle), and
		// the builtin fails: `export a=1` is three warnings at 1, `export -n
		// a=1` two at 1 (#7891).
		r.warnAboutACycle(name)
		r.assignFailed = true
	case form == assignedByDeclaration && (r.inBuiltin == "declare" || r.inBuiltin == "typeset"):
		r.warnAboutACycle(name)
		r.warnAboutACycle(name)
	default:
		r.warnAboutACycle(name)
	}
}

// outputParameterIsACycle reports whether a builtin's output parameter, or a
// name the shell itself fills in (a `for` or `select` variable, a prefix
// assignment), is a reference into the shell's own cycle. Such a write is
// refused **as a freeze refuses it**, with the cycle's sentence in place of
// the freeze's, and costs exactly what that refusal costs. Measured
// 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run identical,
// after `declare -n a=b b=a`, and beside each the same line after `readonly
// a=0` (#7891):
//
//	read a <<< x            one warning, 1      a: readonly variable, 1
//	read a z <<< "x y"      one warning, 2, z   the same, 2, z unset
//	                        unset
//	read z a <<< "x y"      z=x, one warning, 1 the same, 1
//	printf -v a x           one warning, 1      the same, 1
//	for a in 1; do …; done  one warning, 1, no  the same, 1, no body
//	                        body
//	a=1 true                one warning, 0      the same, 0
//
// Not a cycle of a function's own references, which bash resolves outward.
func (r *Runner) outputParameterIsACycle(name string) bool {
	if !isPlainName(name) || !r.isNameref(name) || r.cycleIsAFunctions(name) {
		return false
	}
	_, cycle, _ := r.namerefWalk(name)
	return cycle
}

// arrayWriteOverACycle is a write that makes a container of a name that is a
// reference into the shell's own cycle, and reports whether it was one. The
// reference gives the attribute up and the name takes the array itself, as
// it does with nothing to point at, but what is said is the cycle's warning
// and not the attribute's. Measured 2026-12-27 on bash 5.3.20, `-c`, five
// runs a row, every run identical, after `declare -n a=b b=a` (#7891):
//
//	a=(1 2), a+=(1 2), a=()      one warning, 0, `declare -a a=(…)`, and b
//	                             still a reference to a
//	declare -a a, declare -A a   one warning, 0, a plain array or table
//	declare -a a=(1)             one warning, 0, `declare -a a=([0]="1")`
//	read -a a, mapfile a         one warning, 0, the array filled
//
// A cycle of a function's own references is left where it was.
func (r *Runner) arrayWriteOverACycle(name string) bool {
	if !r.outputParameterIsACycle(name) {
		return false
	}
	r.warnAboutACycle(name)
	r.unsetNameref(name)
	return true
}

// literalOperandOverACycle is an `export` or `readonly` operand written with
// an array literal and no container letter, over a reference into the
// shell's own cycle: the operand says the pair, the literal the third, and
// the name becomes the array and takes the word's letter. Measured
// 2026-12-27 on bash 5.3.20 after `declare -n a=b b=a`: `export a=(1)` is
// three warnings, 0, and `declare -ax a=([0]="1")`, and `readonly a=(1)` the
// same with `-ar` (#7891). With a container letter the operand says one; see
// biReadonly.
func (r *Runner) literalOperandOverACycle(name string) {
	if !r.literalOperands[name] || !r.declarationNamesACycle(name, &declareFlags{}) {
		return
	}
	r.warnAboutACycle(name)
	r.warnAboutACycle(name)
	r.arrayWriteOverACycle(name)
}

// literalOperandsOverACycle is literalOperandOverACycle for the order that
// stores a line's literals before its word runs, where the operand would
// otherwise meet a name the literal had already made an array. See
// Runner.literalOperandOverACycle.
func (r *Runner) literalOperandsOverACycle(c *syntax.SimpleCmd) {
	for _, a := range c.Assigns {
		if a.Operand && a.IsArray {
			r.literalOperandOverACycle(a.Name)
		}
	}
}

// cycleIsAFunctions reports whether some live function call has taken name
// over, so the reference in the cycle is that call's rather than the shell's.
func (r *Runner) cycleIsAFunctions(name string) bool {
	for _, sc := range r.scopes {
		if sc.shadowsValue(name) {
			return true
		}
	}
	return false
}

// sayCycleWarning writes the warning, uncounted.
func (r *Runner) sayCycleWarning(name string) {
	if r.diag().NamerefCircularWarning != "" {
		r.DiagnoseAsTheShellf("%s\n", r.cycleSentence(name))
	}
}

// warnAboutASelfReferenceOnTheBuiltin is the first half of what a
// *declaration* of `local -n r=r` says in the dialect that takes one, which
// says it twice.
//
// Measured 2026-09-15 on bash 5.3.20, `f() { local -n r=r; }; f`:
//
//	f.sh: line 1: local: warning: r: circular name reference
//	f.sh: line 1: warning: r: circular name reference
//
// This is the first, carrying the builtin's name; warnAboutACycle is the
// second, spoken as the shell. The same pair comes out of `declare -n` and
// `typeset -n` with their own word in front. Two sentences and not one
// because that is what the shell writes; a single warning left the line count
// short wherever this shape is scored.
//
// The two are written at the call site rather than joined in one helper
// because a refusal can land **between** them: measured, `f(){ local r=(a b);
// local -n r=r; }` in bash writes this half, then `r: reference variable
// cannot be an array`, and never the second half. See declareNameref.
//
// Nothing at all in the dialect with no wording for it, which is the one that
// refuses this declaration outright and never reaches here.
func (r *Runner) warnAboutASelfReferenceOnTheBuiltin(builtin, name string) {
	w := r.diag().NamerefCircularWarning
	if w == "" || builtin == "" {
		return
	}
	r.diagf("%s: %s\n", builtin, Wording(w, "warning: %[1]s: circular name reference", name))
}

// warnAboutNamerefDepth is what a *write* through a self reference says,
// which is a different sentence from the read's.
//
// Measured on bash 5.3.20 over the same function: reading `$r` writes
// `warning: r: circular name reference` and `r=SET` writes `warning: r:
// maximum nameref depth (8) exceeded`, both as the shell. The 8 is bash's own
// bound and travels with the wording rather than with namerefDepth here: on
// this route it is a number this shell reports rather than one it enforces —
// the resolution below is a single step to the outer cell and never a walk.
// Where a walk does give up at it, that is Semantics.NamerefDepthLimit.
func (r *Runner) warnAboutNamerefDepth(name string) {
	if _, mixed := r.cycleThroughTheShellsOwnReference(name); mixed {
		// A mixed cycle's write is said nowhere. See
		// Runner.cycleThroughTheShellsOwnReference.
		return
	}
	if w := r.diag().NamerefDepthWarning; w != "" {
		r.DiagnoseAsTheShellf("%s\n", Wording(w, "warning: %[1]s: maximum nameref depth exceeded", name))
	}
}

// A self reference resolves **outward**, to the cell the name had before any
// function took it over.
//
// Measured 2026-09-15 on bash 5.3.20, and the discriminator is a caller that
// has a local of the same name in between:
//
//	r=L0
//	h() { local r=L1; g; echo "h=[$r]"; }
//	g() { local r=L2; f; echo "g=[$r]"; }
//	f() { local -n r=r; echo "f=[$r]"; r=SET; }
//	h; echo "top=[$r]"
//
// writes `f=[L0]`, `g=[L2]`, `h=[L1]`, `top=[SET]`. So it is not "the
// caller's" cell — two callers' locals are stepped straight over — it is the
// global one, and both the read and the write land there.
//
// In this engine there is one table and a stack of saved outer values, so the
// global cell is the copy held by the **oldest** scope that shadowed the name
// — the value the last return will put back — which is the same walk
// setGlobalVar takes. What is deliberately different is the answer when no
// scope shadowed it at all: there the reference *is* the global cell and the
// loop closes on itself, which bash reports as a circular read of an empty
// value. `f() { declare -gn r=r; echo "[$r]"; r=SET; }` over an outer `r`
// writes `[]` and leaves the outer value alone, where the same line without
// `-g` writes `[OUTER]` and sets it.

// selfNameref reports whether a name is a reference aimed at its own name,
// which is the one shape that resolves outward rather than to another name —
// or a member of a cycle a function built out of its own locals, which is the
// same shape walked the long way round (#7911).
func (r *Runner) selfNameref(name string) bool {
	target, ok := r.nameref[name]
	if !ok {
		return false
	}
	if target == name || r.cycleOfAFunctionsOwn(name) {
		return true
	}
	_, mixed := r.cycleThroughTheShellsOwnReference(name)
	return mixed
}

// referenceResolvesOutward reports whether name is a reference that resolves
// outward and some live call has shadowed the shell's own cell it lands on —
// the shape every route below lifts that shadow for.
func (r *Runner) referenceResolvesOutward(name string) bool {
	return isPlainName(name) && r.selfNameref(name) && r.outermostScopeHolding(name) != nil
}

// cycleThroughTheShellsOwnReference reports whether name, a reference a live
// call has taken over, is the start of a cycle that passes through a
// reference **no call** has taken over — the mixed cycle — and answers the
// name that reference is aimed at, which is where a scalar write lands.
//
// **Where the walk starts decides it.** Measured 2026-12-27 on bash 5.3.20,
// `-c`, five runs a row, every run identical:
//
//	declare -n y=x; x=G; g(){ declare -n x=y; LINE; }; g
//	  echo "[$x]"   the circular warning, and `[G]`
//	  x=1           nothing said, 0, and the shell's own x is 1
//	  y=1           the circular warning, and the script ends at 1: the
//	                walk starts at the shell's own y, and that is the shell's
//	                own cycle (Runner.cycleWriteRefused)
//
// So the mixed cycle is the function cycle's route (cycleOfAFunctionsOwn)
// with one sentence fewer: no write through it says the depth warning. Every
// other row of that route is the same line for line — elements, literals,
// `read -a`, `mapfile`, `export`, `declare`, the prefix — measured over
// nineteen lines. A scalar write lands where the reference no call took over
// points: `declare -n z=x; g(){ declare -n x=y y=z; y=1; }` writes the
// shell's own x and leaves the shell's own y alone, where the read `$y` in
// the same place answers that y (#7932).
func (r *Runner) cycleThroughTheShellsOwnReference(name string) (string, bool) {
	if len(r.scopes) == 0 || !r.cycleIsAFunctions(name) {
		return "", false
	}
	if _, cycle, deep, _ := r.namerefWalkDeep(name); !cycle || deep {
		return "", false
	}
	for n := r.nameref[name]; n != name; n = r.nameref[n] {
		if !r.cycleIsAFunctions(n) {
			return r.nameref[n], true
		}
	}
	return "", false
}

// cycleOfAFunctionsOwn reports whether name is a member of a reference cycle
// every member of which a live function call has taken over.
//
// **Whose cycle it is decides where the write goes.** Such a cycle resolves
// outward exactly as `local -n x=x` does, read and write alike. Measured
// 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run identical, as
// `x=G; g(){ declare -n x=y y=x; LINE; }; g; declare -p x`, and beside it the
// same line after `local -n x=x` in place of the cycle:
//
//	x=1             the depth warning, and the global x is 1
//	echo "[$x]"     the circular warning, and `[G]`
//	read x <<< v    the depth warning, and the global x is v
//	for x in q      the depth warning, the body runs, the global x is q
//	y=1             the depth warning about y, and the global y is 1
//
// and every one of those rows, nineteen in all, is the self reference's row
// line for line once the declaration's own two warnings are set aside — which
// a self reference says and a cycle does not. At the top level the same two
// names are a cycle that refuses the write (Runner.cycleWriteRefused).
//
// Every member, because one that is not the call's own is a different shape:
// `declare -n y=x; g(){ declare -n x=y; x=1; }` writes the global x in bash
// with nothing said, through the global y: the mixed cycle, which
// Runner.cycleThroughTheShellsOwnReference answers (#7932).
func (r *Runner) cycleOfAFunctionsOwn(name string) bool {
	if len(r.scopes) == 0 {
		return false
	}
	if _, cycle, deep, _ := r.namerefWalkDeep(name); !cycle || deep {
		return false
	}
	for n := name; ; {
		if !r.cycleIsAFunctions(n) {
			return false
		}
		if n = r.nameref[n]; n == name {
			return true
		}
	}
}

// selfNamerefValue is the read: what the global cell of `name` holds, and
// whether it holds anything. The second result is false where nothing
// shadowed the name, which is the closed loop above and not an unset cell —
// the two answer alike here, an empty value, and no caller has to tell them
// apart.
func (r *Runner) selfNamerefValue(name string) (string, bool) {
	for _, sc := range r.scopesPastTheSeal(name) {
		v, existed, saved := sc.savedValue(name)
		if !saved {
			continue
		}
		if sc.recordBit(recRemovedBefore, name) || !existed {
			return "", false
		}
		return v, true
	}
	return "", false
}

// appendedOldValue is the text an **append** joins, read without the read's
// own warning where the name is a reference aimed at its own name.
//
// A write through a self reference says `maximum nameref depth (8) exceeded`
// and a read says `circular name reference` — two sentences for two events,
// which warnAboutNamerefDepth already records. An append is one event and
// says one sentence: the write's. It reads the old text to join to, and that
// read is part of the write rather than a read of its own.
//
// Measured 2026-09-23 on bash 5.3.20 and bash 5.3.15 alike, from a script
// file, with an outer `ref=B`:
//
//	f() { typeset -n ref=ref; ref+=X; echo "[$ref]"; }
//	  bash     the declaration's two warnings, then the depth sentence
//	           alone for the append, then the read's own on the echo, and
//	           `[BX]`
//	  before   the same with a `circular name reference` in front of the
//	           depth sentence — the join's read warning as if the script
//	           had read the name itself
//
//	f() { typeset -n ref=ref; declare -g ref+=X; }
//	  bash     the declaration's two warnings and **nothing** for the
//	           append
//	  before   a `circular name reference` for the join's read
//
// The second row is the sharper one: there is no depth sentence to hide
// behind, so the extra line stood alone.
//
// Only the self-aimed shape. An ordinary aimed reference joins what its
// target holds and the walk to it warns about nothing, which is the path this
// keeps: `typeset -n r=v; r+=X` joins `v`'s text in both shells.
func (r *Runner) appendedOldValue(name string) string {
	if r.selfNameref(name) {
		if r.inBuiltin == "declare" || r.inBuiltin == "typeset" || r.inBuiltin == "local" {
			// A declaration's append aims the reference at its own text and
			// the word, so that text is what it joins. See
			// Runner.declarationAimsTheReference.
			return r.nameref[name]
		}
		v, _ := r.selfNamerefValue(name)
		return v
	}
	if (r.inBuiltin == "declare" || r.inBuiltin == "typeset") && r.chainReachesASelfReferenceWithNoCell(name) {
		// The same aim over a chain to a self reference with no cell of the
		// shell's behind it. See interp/selfrefchain.go (#8018).
		return r.nameref[name]
	}
	if _, cycle, _ := r.namerefWalk(name); cycle {
		// Nothing to join, and nothing said for the reading: the write the
		// join is for is refused with the one warning the cycle earns —
		// `declare -n a=b b=a; a+=1` warns once in bash 5.3.20, as `a=1`
		// does, and `declare a+=1` twice, as `declare a=1` does (#7879).
		// Except a chain to a self reference, whose write lands on the
		// shell's own cell and joins what that holds (#8050).
		return r.depthWriteJoins(name)
	}
	old, _ := r.storedVar(name)
	return old
}

// containerWriteResolvesOutward is the element and array-literal half of the
// write above: the shadow over the shell's own cell comes off for the length
// of the store, so the ordinary store writes that cell, and the function it
// hands back puts the shadow on again with the cell's new contents saved
// under it. It hands back nil for every other assignment, and for a self
// reference with no shadow under it, which is the global cell itself.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical, as `x=G; g(){ declare -n x=y y=x; LINE; }; g; declare -p x`,
// and the same with `local -n x=x` in place of the cycle:
//
//	x[1]=z   two circular warnings, 0, `declare -a x=([0]="G" [1]="z")`
//	x=(1 2)  one circular warning, 0, `declare -a x=([0]="1" [1]="2")`
//
// with the reference standing afterwards, inside the call, in both. Here the
// element was refused as a write through an unaimed reference and the script
// ended, and the literal took the attribute off the call's own reference and
// wrote there (#7911). The lift is the one a `-g` array literal already
// takes past a local; see globalStoreRunsOnTheShellsOwnCell.
func (r *Runner) containerWriteResolvesOutward(a *syntax.Assign) func() {
	if (a.Index == nil && !a.IsArray) || a.Name == "" || !r.selfNameref(a.Name) {
		return nil
	}
	if r.outermostScopeHolding(a.Name) == nil {
		return nil
	}
	r.warnAboutACycle(a.Name)
	putBack := r.liftToTheShellsOwnCell(a.Name)
	if a.Index != nil && !r.assocDeclared(a.Name) {
		// A table's element says one fewer: measured 2026-12-27 on bash
		// 5.3.20, over `declare -A x=([k]=5)` in the same shapes, `x[k]=Q`
		// and `x[1]=Q` are one circular warning each, as an arithmetic
		// store into a table is two where an array's is three (#7939).
		r.warnAboutACycle(a.Name)
	}
	return putBack
}

// arrayFillResolvesOutward is the array `read -a` and `mapfile` fill, named
// by a reference that resolves outward: the circular warning, once, and the
// shadow over the shell's own cell comes off until the function handed back
// puts it on again, so the builtin fills that cell as it would any name. nil
// where name is no such reference.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical, as `x=G; g(){ declare -n x=y y=x; LINE; }; g; declare -p x`,
// and the same with `local -n x=x` in place of the cycle:
//
//	read -a x <<< "a b"   one circular warning, 0, `declare -a x=([0]="a"
//	                      [1]="b")`
//	mapfile x < /dev/null one circular warning, 0, `declare -a x=()`
//
// Here both were the scalar write's depth warning, and the shell's own x
// took the first word as a string (#7932).
func (r *Runner) arrayFillResolvesOutward(name string) func() {
	if !r.referenceResolvesOutward(name) {
		return nil
	}
	r.warnAboutACycle(name)
	return r.liftToTheShellsOwnCell(name)
}

// declarationOverAnOutwardReference is a `declare`, `typeset` or `local`
// operand, without `-g`, naming a reference that resolves outward. A
// valueless one says the circular pair and goes on to put its letters on the
// reference; a value that is not a name is refused here, before the letters
// land, and the result says the operand is finished.
//
// **The value decides whether this line's letters stay.** Measured
// 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run identical, as
// `x=G; g(){ declare -n x=y y=x; LINE; declare -p x; }; g; declare -p x`,
// and the same with `local -n x=x` in place of the cycle:
//
//	declare -x x, local -i x, typeset -x x, declare x, declare +x x
//	                     two circular warnings, 0, the letter on the
//	                     reference (`declare -nx x="y"`)
//	declare -n x         three, 0, the reference as it was
//	declare -x x=1       two, `` `1': invalid variable name for name
//	                     reference``, 1, and `declare -n x="y"`: the letter
//	                     gone with the value
//	declare -i x; declare x=1   the same refusal, and `-in` kept: only
//	                     this line's letters go
//	declare -i x=foo     two, 1, nothing said, `-in` kept (see
//	                     Runner.declarationAimsTheReference)
//
// The pair was said nowhere here, and the refused value left its letters on
// the reference (#7932). The array letters say the same pair; bash then
// lists the reference as `declare -an x=()` and reads it back as text that
// is not there — `declare -a x; x=1` is an invalid-name refusal quoting
// bytes that are not in the script — which is not something to copy, so
// the reference keeps its text here.
func (r *Runner) declarationOverAnOutwardReference(name, value string, df *declareFlags, hasValue, appends bool) bool {
	if df.namerefOff || !r.referenceResolvesOutward(name) && !r.chainReachesASelfReferenceWithNoCell(name) {
		// A chain to a self reference with no cell of the shell's behind
		// it is declared as this is. See interp/selfrefchain.go (#8018).
		return false
	}
	if !hasValue {
		r.warnAboutACycle(name)
		r.warnAboutACycle(name)
		if df.nameref {
			r.warnAboutACycle(name)
		}
		return false
	}
	if appends || df.nameref || df.array || df.assoc || df.compoundVar || r.namerefTargetIsAName(value) {
		return false
	}
	r.warnAboutACycle(name)
	r.warnAboutACycle(name)
	r.refuseNameref(r.builtinComplaintName(r.inBuiltin), r.namerefBadTargetWording(value, false))
	return true
}

// declarationAimsTheReference is a declaration's value over a reference that
// resolves outward, which **aims** the reference rather than being written
// through it, and reports whether it was one.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical, as `x=G; g(){ declare -n x=y y=x; LINE; declare -p x; }; g;
// declare -p x`, and the same with `local -n x=x` in place of the cycle:
//
//	declare x=foo    two circular warnings, 0, `declare -n x="foo"`, and
//	                 the shell's own x still G
//	typeset x=foo, local x=foo, declare -x x=foo   the same
//	declare x+=foo   the same, aimed at the reference's own text and foo
//	declare x=1      two circular warnings, then `declare: `1': invalid
//	                 variable name for name reference`, 1, and nothing moved
//	declare -g x=foo the shell's own x is foo, nothing said (the -g route
//	                 never comes here)
//
// Here every row was the write's depth warning and the value in the shell's
// own cell (#7911). The integer letter is answered below (#7932).
func (r *Runner) declarationAimsTheReference(name, value string, form assignForm) bool {
	switch {
	case form == assignedByDeclaration && (r.inBuiltin == "declare" || r.inBuiltin == "typeset"):
	case (form == assignedAnyhow || form == assignedByDeclaration) && r.inBuiltin == "local":
		// `local` stores a name it already holds by the general route, and
		// an append by the declaration's: `x=G; g(){ local -n x=x; local
		// x+=foo; }` aims x at `xfoo` and leaves the shell's own x G,
		// measured 2026-12-28 on bash 5.3.20, where this wrote `xfoo` into
		// the shell's own x (#8036).
	default:
		return false
	}
	r.warnAboutACycle(name)
	r.warnAboutACycle(name)
	if r.attrHas(name, attrInteger) && r.namerefTargetIsAName(value) {
		// The integer letter makes the name a number before it can aim
		// anything, and a number is never a name: the expression is read,
		// with whatever its reads say, and the aim fails at 1 with nothing
		// said and the letters kept. Measured 2026-12-27 on bash 5.3.20,
		// `-c`, five runs a row, every run identical: `declare -i x=foo`,
		// `x=bar` unset and `x=q` with `q=zz` are the pair, 1, `declare -in
		// x="y"`; `declare -i x=y` adds the circular warning about `y`, its
		// own read; the shell's own x is G in every row. The silent refusal
		// interp/declarationtakenback.go describes for `declare -ni r=v`.
		r.integerNumber(value)
		r.assignFailed = true
		return true
	}
	if !r.namerefTargetIsAName(value) {
		r.refuseNameref(r.builtinComplaintName(r.inBuiltin), r.namerefBadTargetWording(value, false))
		r.assignFailed = true
		return true
	}
	r.setNameref(name, value)
	return true
}

// shellsOwnCellIsFrozen reports whether the cell a reference resolving
// outward lands on is readonly.
func (r *Runner) shellsOwnCellIsFrozen(name string) bool {
	sc := r.outermostScopeHolding(name)
	return sc != nil && bindingFromScope(sc, name).readonly
}

// liftToTheShellsOwnCell takes the shadow off name so the runner holds the
// shell's own cell, and hands back what puts the shadow on again with that
// cell's new contents saved under it — nil where no call shadowed name.
func (r *Runner) liftToTheShellsOwnCell(name string) func() {
	sc := r.outermostScopeHolding(name)
	if sc == nil {
		return nil
	}
	l := liftedShadow{name: name, holder: sc, held: r.captureBinding(name)}
	r.installBinding(name, bindingFromScope(sc, name))
	if r.isNameref(name) {
		// The shell's own cell carried no attributes to put in place of the
		// reference's, so the reference is taken aside by hand; held puts it
		// back.
		r.unsetNameref(name)
	}
	// Kept where an arithmetic element access meanwhile can see it: the
	// subscript of `${x[x[1]-6]}` or `x[x[1]-6]=Q` still reads its element
	// through the reference, and says so. See arithoutward.go (#7939).
	r.arithOutward.lifted = append(r.arithOutward.lifted, name)
	return func() {
		r.arithOutward.unlift(l.name)
		writeBindingToScope(l.holder, l.name, r.captureBinding(l.name))
		r.installBinding(l.name, l.held)
	}
}

// operandResolvesOutward is an `export` or `readonly` operand naming a
// reference that resolves outward: the attribute, and the value with it, land
// on the shell's own cell and the call's reference is left as it was.
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical, as `x=5; g(){ declare -n x=y y=x; LINE; declare -p x; }; g;
// declare -p x`, and the same with `local -n x=x` in place of the cycle:
//
//	export x=1     the depth warning, the circular one, 0, the reference
//	               still `declare -n`, and `declare -x x="1"` afterwards
//	readonly x=1   the same with `declare -r x="1"`
//	export x       the circular warning, 0, `declare -x x="5"`
//	readonly x     the same with `-r`
//	export -n x    the circular warning, 0
//
// Here the letter went on the call's reference (`declare -nx`) and the
// shell's own cell came back plain (#7911). The shadow stays off until the
// builtin returns, so what this hands back joins the builtin's list for
// putBackNewestFirst; nil where the operand is no such reference.
func (r *Runner) operandResolvesOutward(name string, hasValue bool) func() {
	if !r.referenceResolvesOutward(name) {
		return nil
	}
	if hasValue {
		// Ahead of the lift, which takes the reference that decides the
		// sentence aside: a mixed cycle says none. See
		// Runner.cycleThroughTheShellsOwnReference.
		r.warnAboutNamerefDepth(name)
	}
	putBack := r.liftToTheShellsOwnCell(name)
	r.warnAboutACycle(name)
	return putBack
}

// outwardOperands is the list of what puts back each shadow an `export` or
// `readonly` operand took off. See Runner.operandResolvesOutward.
type outwardOperands []func()

// add keeps a put-back, if there is one.
func (o *outwardOperands) add(putBack func()) {
	if putBack != nil {
		*o = append(*o, putBack)
	}
}

// putBackNewestFirst puts every shadow back in the reverse of the order it
// was taken off.
func (o *outwardOperands) putBackNewestFirst() {
	for i := len(*o) - 1; i >= 0; i-- {
		(*o)[i]()
	}
	*o = nil
}

// selfNamerefStore is the write, and it reports whether the value landed
// anywhere: a reference that is itself the global cell has nothing outside it
// to write to, and bash says `circular name reference` there rather than the
// depth it says when the write does land.
func (r *Runner) selfNamerefStore(name, value string) bool {
	if lands, mixed := r.cycleThroughTheShellsOwnReference(name); mixed && r.cycleIsAFunctions(lands) {
		// A mixed cycle's scalar write lands where the reference no call
		// took over points. See Runner.cycleThroughTheShellsOwnReference.
		name = lands
	}
	for _, sc := range r.scopesPastTheSeal(name) {
		if !sc.shadowsValue(name) {
			continue
		}
		if r.selfNamerefStoreOverACompound(sc, name, value) {
			return true
		}
		sc.saveValue(name, value, true)
		if sc.madeRecord(recRemovedBefore) {
			sc.putRecord(recRemovedBefore, name, false)
		}
		return true
	}
	return false
}

// selfNamerefAssignment is setVarAs's one line for the shape above.
//
// A write that lands nowhere is a **failed assignment** and not merely a
// quiet one: measured on bash 5.3.20, `f() { declare -gn r=r; r=SET; echo
// NOPE; }; f; echo AFTER` writes the warning, reports 1, never writes `NOPE`,
// and runs `AFTER` — which is the shape a readonly reassignment already
// takes here, the command list given up and the caller carrying on. See
// refuseReadonly, whose two lines these are.
func (r *Runner) selfNamerefAssignment(name, value string, form assignForm) {
	if r.declarationAimsTheReference(name, value, form) {
		return
	}
	if r.shellsOwnCellIsFrozen(name) {
		// The cell the write lands on is frozen, so the write is refused as
		// any write to it would be, after the depth warning that says where
		// it was going: measured 2026-12-27 on bash 5.3.20, `g(){ declare -n
		// x=y y=x; readonly x=1; x=2; echo in; }; g` is the export-style pair,
		// then the depth warning and `x: readonly variable`, and the script
		// ends there (#7911).
		r.warnAboutNamerefDepth(name)
		if putBack := r.liftToTheShellsOwnCell(name); putBack != nil {
			r.refuseReadonly(name, form)
			putBack()
		}
		return
	}
	if r.selfNamerefStored(name, value) {
		return
	}
	if r.arithStoring != arithNotStoring {
		// An arithmetic store into a reference that is itself the shell's
		// own cell fails nothing: the expression answers its own status and
		// the line goes on. Measured 2026-12-27 on bash 5.3.20, `-c`, five
		// runs a row, every run identical, `x=G; g(){ declare -gn x=x; LINE;
		// echo "in $?"; }; g`: `let x=1`, `((x=1))` and `: $((x=5))` are the
		// declaration's pair, two circular warnings and `in 0`; `let x=0` and
		// `let x++` the same at `in 1`; `echo $((x=3))` writes 3. The shell's
		// own x is left as it was in every row, as the cycle's arithmetic
		// store leaves it (Runner.cycleWriteRefused, #7932).
		return
	}
	r.assignFailed = true
	if !form.declaresRatherThanAssigns() {
		r.abandonTheCommand()
	}
}

// selfNamerefStored is the store and the sentence it earns: the depth warning
// where the value landed, and the cycle warning with a status of 1 where there
// was nowhere outside the reference for it to land.
//
// The **cost** of a failure is the caller's and is deliberately not in here,
// because the two callers pay different ones. An assignment gives up the
// command; a `for` loop's variable gives up the loop and never runs the body —
// measured 2026-09-24 on bash 5.3.20, `ref=B; f() { declare -gn ref=ref; for
// ref in X; do echo body; done; }` writes the warning, reports 1, prints no
// `body` and leaves `ref` the reference it was. Folding the cost in would have
// meant one of the two spellings borrowing the other's.
func (r *Runner) selfNamerefStored(name, value string) bool {
	overAnArray := r.arithStoreOverTheShellsOwnArray(name)
	if r.selfNamerefStore(name, value) {
		if overAnArray {
			// See Runner.arithStoreOverTheShellsOwnArray.
			r.sayCycleWarning(name)
			return true
		}
		r.warnAboutNamerefDepth(name)
		return true
	}
	r.warnAboutACycle(name)
	r.status = 1
	return false
}

// refuseNameref reports a declaration this shell will not make, and gives up
// the script where the dialect gives one up.
//
// The fatality is BadNameToDeclarationFatal and not an axis of its own,
// because that is the question being asked: both refusals here are about the
// *name* on a declaration's operand — one is not a name at all and the other
// is a name that cannot stand where it was written — and ksh93 counts
// `typeset` among its special builtins, so both end the script there and
// neither does in bash. Measured 2026-09-15: `typeset -n r=r; echo st=$?`
// writes `st=1` in bash 5.3.15 and nothing at all in ksh93u+.
// namerefNameCannotBeSubscripted refuses `declare -n name[sub]`, where the
// name a reference is being made of carries a subscript.
//
// A reference is a *name*, and a subscript is not part of one: the operand is
// refused before anything is declared, and the next operand on the line is
// still declared. Measured 2026-09-23 against bash 5.3.15 in the pinned image
// and bash 5.3.20 on macOS, which agree:
//
//	declare -n 'x[3]'                 x[3]: reference variable cannot be an array, 1
//	declare -n 'x[3]'=y               the same
//	declare -nr 'y[2]'=v              the same
//	declare -n 'var[@]'=v             the same, the subscript unevaluated
//	local -n 'x[3]'=y                 the same, named for `local`
//	declare -n 'x[3]' good=v          refused, and `good` is still a reference
//	v=1; declare -n r='v[0]'          **0** — the subscript is in the value
//	declare +n 'z[1]'                 **0** — the letter under a plus
//
// The last two are the controls: it is the name's subscript and the letter's
// on sign, not a subscript anywhere on the line. Every row answered 0 here
// before, and `declare -n 'a[0]'` went further and created an indexed array
// `a` — where the reference the operand asked for was never made (#4178).
//
// The subscript is never evaluated, which `var[@]` is what says: this shell
// read it as arithmetic and reported `@` as a syntax error.
func (r *Runner) namerefNameCannotBeSubscripted(builtin, name string) bool {
	base, _, subscripted := r.operandSubscripts(r.inBuiltin, name)
	if !subscripted {
		return false
	}
	named := name
	if r.sem().NamerefSubscriptedNameIsTheArrays == Yes {
		// The array's refusal rather than the operand's: its freeze first,
		// and its name in the sentence. See
		// Semantics.NamerefSubscriptedNameIsTheArrays.
		if r.attrHas(base, attrReadonly) {
			r.refuseReadonly(base, assignedByDeclaration)
			return true
		}
		named = base
	}
	r.refuseNameref(builtin, Wording(r.diag().NamerefCannotBeAnArray,
		"%[1]s: reference variable cannot be an array", named))
	return true
}

// An empty builtin writes the sentence as the **shell** rather than as the
// builtin, which is what the appending spelling's self-reference refusal
// does. See namerefSelfReferenceIsSpokenByTheShell.
func (r *Runner) refuseNameref(builtin, wording string) int {
	if builtin == "" {
		r.diagf("%s\n", wording)
	} else {
		r.diagf("%s: %s\n", builtin, wording)
	}
	if r.ask(r.sem().BadNameToDeclarationFatal, "a declaration's bad name ending the script") {
		r.status = 1
		r.fatalUsageQuiet()
		return r.status
	}
	if r.unspecified {
		return r.status
	}
	return 1
}

// What is measured and deliberately **not** modeled: the `n` letter's
// company.
//
// The two shells refuse different pairs and in different words, and neither
// refusal is the one they give a bad option. Measured 2026-09-15:
//
//	declare -in r=v    bash  status 1 and **no diagnostic at all**
//	declare -an r=v    bash  status 0
//	declare -rn r=v    bash  status 0
//	typeset -in r=v    ksh93 typeset's whole usage block, and the script ends
//	typeset -an r=v    ksh93 `-an: invalid variable name`
//	typeset -rn r=v    ksh93 the usage block again
//
// So a shell that refused the pairs one of them refuses would take a line the
// other runs, and bash's silent 1 has no wording to carry. Both shells refuse
// `-i` beside `-n` and that much could be shared; the rest could not, and a
// rule built from the one row they agree on would be a rule about the letter
// rather than about either shell. Left as it is: `-n` is read and so is
// whatever stands beside it, which is bash's answer for four of the six rows
// above and ksh93's for none. It is the corner of a corner — no script in the
// wild writes a reference and an attribute on one word — and it is written
// down here so the next reader does not have to measure it again.

// A declaration performed **through a reference** declares the name the
// reference points at, and the binding it makes is that name's — so inside a
// function the target is made local, and what the line wrote goes away with
// the call.
//
// This is the seam #4088 is about. The redirect was already here: a
// declaration over a name holding a reference puts its letters and its value
// on the target, which is attributeFollowsTheReference. What was missing is
// the **scope**. The shadow was taken on the name the script wrote, the write
// then landed on a target nothing had saved, and a `local` of the call's own
// name wrote a global that stayed written — a local leaking its value out of
// the call that made it.
//
// Measured 2026-09-21, `env -i PATH=/usr/bin:/bin LC_ALL=C` with a scratch
// HOME, from a script file, on bash 5.3.20. The target is a global in the
// first block and a local of the same call in the second:
//
//	g=SEED
//	f() { local -n v=g; local v=4; declare -p v g; }; f
//	                          declare -n v="g"      the reference stands
//	                          declare -- g="4"      the write is the target's
//	   g afterwards           SEED                  and it was local
//	the same with `local v`   g is unset inside and SEED again afterwards
//	the same with `local -i v=4`, then g   SEED
//	the same, then `v=9`                   SEED — a later write is the
//	                                       local target's too
//	the same, then `unset v`               SEED — and so is a removal
//
//	f() { local u=1; local -n s=u; local s=9; declare -p s u; }; f
//	                          declare -n s="u"
//	                          declare -- u="9"      already local, so the
//	                                                shadow is a no-op and the
//	                                                value simply lands
//
// The second block is why this is a shadow of the target rather than a
// refusal to follow the reference: bash plainly *does* follow it — the letter
// and the value reach `u` — and the only question is whose binding is written.
// Reading the first block alone as "the declaration replaces the reference"
// fits every row of it and breaks the second, which is the reading this was
// written with and the test above that caught it.
//
// Three shapes make no binding and so are not this, each measured in the same
// run and each unchanged: `typeset -g v=4` and `export v=4` write the shell's
// own cell through the reference, and so does a declaration at the top level,
// where there is no scope to shadow into. A **callee** declaring a name its
// caller aimed is not this either — the fresh cell has already dropped the
// reference, so there is nothing to follow.
//
// **The word's own shadow is what is re-asked**, rather than a scope test
// written again here, and that is the third state rather than a tidiness
// argument: a word may make no binding at all where a scope exists. ksh93's
// POSIX-form function has a scope on the stack and `typeset` inside one
// declares a global there — `u=1; typeset -n s=u; f() { typeset -i s; }; f`
// leaves `typeset -i u=1`, so the letter has to reach the target untouched.
// A test of `r.scopes` alone answers that row wrongly, which is what
// dialect/ksh's own
// TestAnAttributeLetterLandsOnWhatTheReferencePointsAt/inside_a_function_with_no_scope_of_its_own
// says. So the caller hands in the same function it shadowed the written
// name with — `shadow` for `local`, `shadowTypeset` for the declaration
// utilities — and this asks it about the target.
//
// It reports the fresh flag the caller should carry on with, because the
// question "did this line make the cell" is now about the target's cell.
func (r *Runner) declarationThroughAReferenceShadowsTheTarget(
	target string,
	fresh, redeclared bool,
	shadow func(string) (bool, bool),
) (bool, bool) {
	if len(r.scopes) == 0 {
		return fresh, redeclared
	}
	if !r.ask(r.sem().DeclarationThroughAReferenceMakesTheTargetLocal,
		"a declaration through a function's own reference making the target local") {
		// ksh93 writes the target the reference reaches, so the line makes
		// no binding and is writing over whatever is standing there — the
		// answer the no-scope case gives (#7352).
		return false, true
	}
	// Both answers are the target's, because the target is the name being
	// declared: the cell that matters is its, and so is whether the binding
	// is one this declaration makes. See Runner.shadow for why the two are
	// not one answer.
	return shadow(target)
}

// exportedNamerefs is the environment entries a reference carrying the export
// letter earns.
//
// No other pass can produce them. A reference keeps no scalar view — its
// target is in r.nameref and nowhere else — so the walk over Vars never sees
// the name, and a `typeset -nx r=v` reached a child as nothing at all.
//
// What a child is handed is the **target's name**, not the value read through
// it. Measured on bash 5.3.20, 2026-09-22, with `var=foo`:
//
//	typeset -nx ref=var; env          ref=var
//	typeset -a a=(x y)
//	typeset -nx ref=a[1]; env         ref=a[1]
//	typeset -nx ref; env              nothing
//
// So the entry is the text the reference is aimed at, subscript and all, and
// a reference aimed at nothing earns none — which is the same rule
// declaredEmpty states for a plain name one loop up.
//
// Only the letter given at the declaration puts a reference in a child's
// environment. `typeset -n ref=var; export ref` does not: that one exports
// the *target*, because `export` takes a name operand and a name operand is
// resolved through the reference. Both halves are already right at their own
// ends; this is the half that had nowhere to be written.
//
// Sorted, for the reason exportedTables is: a child's environment must not
// depend on a map walk.
func (r *Runner) exportedNamerefs() []string {
	var out []string
	for k, target := range r.nameref {
		if target != "" && !r.isExported(k) {
			if entry, ok := r.outwardExportedEntry(k); ok {
				out = append(out, entry)
			}
			continue
		}
		if target == "" {
			continue
		}
		if _, own := r.varsLookup(k); own {
			continue
		}
		out = append(out, k+"="+target)
	}
	sort.Strings(out)
	return out
}

// outwardExportedEntry is the entry a child is handed for name, a reference
// that resolves outward and does not carry the export letter itself, where
// the shell's own cell it lands on does: that cell's value, as an exported
// global stands behind any local not exported. Measured 2026-12-27 on bash
// 5.3.20, `-c`, five runs a row, every run identical:
//
//	x=G; g(){ declare -n x=y y=x; export x=1; env | grep ^x=; }; g   x=1
//	x=G; g(){ local -n x=x; export x; env | grep ^x=; }; g           x=G
//	export x=G; g(){ local +x x=L; env | grep ^x=; }; g              x=G
//
// The third is the control: a local that is not exported is not what the
// child is handed. Here the first two handed the child nothing (#7932).
func (r *Runner) outwardExportedEntry(name string) (string, bool) {
	if !r.referenceResolvesOutward(name) {
		return "", false
	}
	b := bindingFromScope(r.outermostScopeHolding(name), name)
	if !b.exportedSaid || !b.exported || !b.valueExists {
		return "", false
	}
	return name + "=" + b.value, true
}

// namerefBadTargetWording is the refusal a declaration gives a word it will
// not aim a reference at, and there are two of them in one column.
//
// bash has a sentence the `n` letter owns, `invalid variable name for name
// reference`, and a second the builtin says about any word it will not bind,
// `not a valid identifier`. ksh93 writes one sentence for every shape, with
// the word dropped in.
//
// **Which of the two a refusal takes is decided by the route, not by the
// word.** That is the correction this function carries: it used to read the
// word, and an empty operand was the only shape sent down the ordinary road.
// Measured 2026-09-24 against bash 5.3.20 and bash 5.3.15, which agree, over
// eleven words — the empty one, `12345`, `/`, `1bad`, `a b`, `-x`, `.b`, `a[`,
// `0`, `@` and `+` — down each route:
//
//	declare -n r=WORD          the `n` letter's sentence for every word
//	                           **except** the empty one, which takes the
//	                           builtin's
//	WORD as a held value,
//	  then declare -n r        the `n` letter's sentence for every word,
//	                           the empty one included
//	declare -n r
//	  then typeset -n r+=WORD  the builtin's sentence for every word,
//	                           whatever it is
//
// So the empty exception belongs to the **written** route alone, an adopted
// value never takes it, and an appended fragment takes the builtin's sentence
// outright. Both of the latter were wrong here: an adopted empty drew the
// builtin's sentence and every appended word but the empty one drew the `n`
// letter's.
//
// This is why the word was the wrong thing to read. Across fourteen target
// shapes and seven aiming routes the two wordings were already right
// everywhere else, which is exactly what a rule keyed on the word looks like
// when the real key is the route: it agrees wherever the two happen to line
// up (#4178).
//
// ordinary says this route takes the builtin's sentence. Which sentence that
// is, and whether the dialect has a second one at all, is
// Diagnostics.NamerefEmptyTargetIsAnOrdinaryBadName — an empty wording there
// means the dialect has only the one, which is ksh93 and is why none of this
// moves that column. A dialect that words **neither** has said nothing about
// which sentence is its one, so each route keeps the substrate's own: the
// ordinary route the ordinary sentence. That is what an assignment's refused
// aim wrote before it asked here (#7085).
func (r *Runner) namerefBadTargetWording(target string, ordinary bool) string {
	d := r.diag()
	if r.namerefMemberWithoutAParent(target) {
		// A well-formed member path whose parent is missing has no parent,
		// whichever route aims the reference at it. The declaration asks
		// this first, and an assignment, a `+=`, a `for` loop and a
		// declaration over an existing reference all reach this sentence
		// instead. Measured 2026-12-28 on ksh93u+ 2012-08-01, under `-c` and
		// from a script file, five runs a row: `typeset -n x; x=zz.q`,
		// `x=zz.`, `x+=zz.q`, `for x in zz.q` and `typeset x=zz.q` each
		// write `zz.q: no parent` (or `zz.:`), where this wrote the bad-name
		// sentence. **What stands before the final dot decides**, as it does
		// at the declaration: `x=1a.q` and `x=a..b` are still bad names
		// (#8026).
		return Wording(d.NamerefTargetHasNoParent, "%[1]s: no parent", target)
	}
	if ordinary && (d.NamerefEmptyTargetIsAnOrdinaryBadName != "" || d.NamerefBadTarget == "") {
		return Wording(d.NamerefEmptyTargetIsAnOrdinaryBadName, "`%[1]s': not a valid identifier", target)
	}
	return Wording(d.NamerefBadTarget,
		"%[1]s: invalid variable name for name reference", target)
}

// arrayLetterTakesAnUnaimedReference is the declaration loop's one line for
// Semantics.ArrayLetterOverAnUnaimedReferenceDropsIt: an `a` or `A` letter
// written over a reference that has never been aimed, in the column where
// the reference gives way to it.
//
// Only the unaimed shape reaches here. An aimed reference sends its letters
// to the target and keeps being a reference, which attributeFollowsTheReference
// resolved one step earlier, and `-n` written on this very line is the
// declaration making a reference rather than one landing on it.
func (r *Runner) arrayLetterTakesAnUnaimedReference(name string, df *declareFlags) {
	if df.nameref || (!df.array && !df.assoc) {
		return
	}
	if target, is := r.nameref[name]; !is || target != "" {
		return
	}
	if r.ask(r.sem().ArrayLetterOverAnUnaimedReferenceDropsIt,
		"an array letter over a name reference with nothing to point at") {
		r.unsetNameref(name)
	}
}

// namerefRefusesACompoundLiteral reports — and refuses — an `n` letter
// written beside a **parenthesized** value.
//
// A reference points at a name and a literal is a container, so there is
// nothing for the letter to mean. Both shells with the letter say so, in the
// sentence they already share for a reference over an array. Measured
// 2026-09-22, `env -i` with a scratch HOME, from a file:
//
//	typeset -n x=(a b)              x: reference variable cannot be an array
//	  bash 5.3.20                   status 1, and `x` is then
//	                                `declare -a x=([0]="a" [1]="b")`
//	  ksh93u+ 2012                  the same sentence, and the script ends
//	typeset -na y=(a b)             the same in both
//	typeset -n z=()                 the same in both
//
// So the value lands in bash and does not in ksh93 — which is not a second
// question: refuseNameref already asks BadNameToDeclarationFatal, and the
// column that ends the script never reaches the assignment at all.
//
// A reference that is **already aimed** is not this shape and is left alone:
// `typeset -n q=v; typeset -n q=(a b)` writes the array through to `v` at 0
// in bash, because the letter is saying again what the name already is
// rather than declaring it over a literal.
//
// This shell used to write the warning an *assignment statement* gives —
// `warning: x: removing nameref attribute` — at status 0, because the letter
// made an unaimed reference and the literal then took it away at the store.
// That is the right sentence for `x=(a b)` over a reference and the wrong
// one here, and the status was wrong with it.
func (r *Runner) namerefRefusesACompoundLiteral(builtin, name string) bool {
	if !r.literalOperands[name] {
		return false
	}
	if target, is := r.nameref[name]; is && target != "" {
		return false
	}
	r.refuseNameref(builtin, Wording(r.diag().NamerefCannotBeAnArray,
		"%[1]s: reference variable cannot be an array", name))
	// The 1 rides on a mark rather than on the builtin's own return, because
	// a builtin answering anything but 0 never reaches assignOperands and the
	// literal would then not land at all — which is the half bash keeps. Not
	// r.assignFailed either: that one is read *before* the value is expanded
	// and would stop the very assignment this is meant to leave alone.
	r.lettersRefusedTheOperand = true
	return true
}

// namesAnElementOf reports whether target is an element of name — the shape a
// reference aimed at its own subscript has.
func (r *Runner) namesAnElementOf(name, target string) bool {
	b, _, element := r.indirectElement(target)
	return element && b == name
}

// elementWriteRefusesAReferenceToAnElement reports — and refuses — a
// subscripted write whose name resolved, through a reference, to an element
// rather than to a name.
//
// `typeset -n r='A[0]'` aims at one cell, so `r[1]=v` has two subscripts and
// names nothing. Measured 2026-09-22 on bash 5.3.20, from a file, with no
// `A` anywhere: the target is quoted back as `not a valid identifier` at 1,
// the next line runs, and no `A` and no `A[0]` come into being.
//
// This stored under the resolved text, so a parameter literally called
// `A[0]` appeared — invisible to `${A[0]}` and to `typeset -p A`, at status
// 0. The same shape #1380 fixed for a valueless subscripted operand, on the
// other route in.
//
// Worded as the shell rather than as a builtin, because the routes that
// reach it are statements: [Runner.refuseNamerefAim] is the same sentence
// with the same speakers, and this reuses it so that `(( r[1] = 5 ))` and a
// builtin's own store name themselves here exactly as they do there.
//
// And it costs what that refusal costs, which the caller's form decides: the
// assignment statement hands assignedAlone and gives up the rest of the line,
// as the bare `m=1` over an unaimed reference does, and every other route —
// `read`, `printf -v`, an arithmetic construct — hands assignedByBuiltin and
// runs on. See Runner.elementWriteThroughAnElementReferenceRefused (#7367).
func (r *Runner) elementWriteRefusesAReferenceToAnElement(name string, form assignForm) bool {
	if isNameLike(name) {
		return false
	}
	if _, _, element := r.indirectElement(name); !element {
		return false
	}
	r.refuseNamerefAim(name, form)
	return true
}

// namerefGivesUpForAContainer is the half of namerefArrayLiteralTarget a
// builtin that fills an **array** needs on its own: a reference with nothing
// to point at gives the attribute up and the container lands in the name
// itself.
//
// Measured 2026-09-22 on bash 5.3.20, from a file:
//
//	typeset -n r; mapfile r < /dev/null   warning: r: removing nameref
//	                                      attribute, then `declare -a r=()`
//	typeset -n x; coproc x { :; }         the same warning, and the ends
//	                                      land in `x`
//
// Both refused the operand here instead, because the store walked on to the
// scalar write — where a reference with nothing to point at is *aimed* by
// what is assigned to it, and a file descriptor is not a name. So `mapfile`
// answered the empty-name refusal and `coproc` said it twice, once per end,
// and neither array was ever written.
//
// The aimed cases are each builtin's own: one refuses a reference to an
// element in its own words, the other in the shell's.
func (r *Runner) namerefGivesUpForAContainer(name string) {
	if target, is := r.nameref[name]; !is || target != "" {
		return
	}
	if w := r.diag().NamerefArrayLiteralDropsTheAttribute; w != "" {
		r.DiagnoseAsTheShellf("%s\n", Wording(w, "warning: %[1]s: removing nameref attribute", name))
	}
	r.unsetNameref(name)
}

// selfNamerefStoreOverACompound is the shape above where the cell the write
// lands on holds an **array or a table**, and reports whether it took the
// write.
//
// A plain value assigned over a compound does not replace it in every column:
// `a=(p q); a=z` leaves `declare -a a=([0]="z" [1]="q")` in bash, which is
// Semantics.ScalarAssignedOverACompoundReplacesTheName and is implemented in
// Runner.scalarOverCompound. A write through a self-aimed reference never
// reached that rule, because the cell it lands on is **shadowed** — the
// ordinary store looks at the live tables and the value is in the scope's
// saved slot — so the scalar went straight in and the caller's array came
// back with its first element unchanged.
//
// Measured 2026-09-23 under `env -i PATH=/usr/bin:/bin LC_ALL=C bash f.sh`
// over a script file, against bash 5.3.20:
//
//	declare -a b=(0); g() { local -n b=$1; b=X; }; g b; declare -p b
//	                                        declare -a b=([0]="X")
//
// against `([0]="0")` here, the three circular-reference warnings identical
// on both sides. The controls already agreed and still do: the same function
// with different names — `f() { local -n r=$1; r=X; }; f a` — writes element
// zero through the ordinary path, and a caller whose name holds a *scalar*
// takes the saved slot exactly as before.
//
// **The rule is borrowed rather than restated.** The saved compound is put
// back in the live table for the length of the store, scalarOverCompound
// runs over it — the axis asked, the table branch and the array branch and
// the base index all its own — and whatever it leaves is moved back to the
// scope. A second implementation of "a scalar over a compound" here is
// exactly the shape that goes stale: this file would have had to learn about
// the axis, about tables, and about the base index, and would have learned
// about none of them the next time one moved.
func (r *Runner) selfNamerefStoreOverACompound(sc *scope, name, value string) bool {
	// **Held, not merely saved.** A scope records an entry for every name it
	// shadows, so the presence of a key here says the name was displaced and
	// nothing about what it held; the two existed bits are the half that
	// says the caller's cell really carried a compound. Gating on the key
	// alone sent a caller holding an ordinary scalar down this path and into
	// an empty array's nil map.
	savedArray, heldArray := sc.savedArray(name)
	savedTable, heldTable := sc.savedAssocTable(name)
	if !heldArray && !heldTable {
		return false
	}
	// Whatever the *live* tables hold under this name belongs to the binding
	// that shadowed it, and has to be exactly as it was afterwards. Both
	// tables, because scalarOverCompound reads both to decide which branch
	// this is.
	liveArray, hadLiveArray := r.arraysLookup(name)
	// Owned before the live table is taken aside, because it is put back
	// below: taken from a table a subshell still shares, it would go back
	// into this shell's own copy as the very map the subshell is reading.
	// See sharedtable.go.
	r.ownAssocs()
	liveAssoc, hadLiveAssoc := r.assocsLookup(name)
	r.arraysDel(name)
	r.dropAssocTable(name)
	if heldArray {
		r.arraysPut(name, savedArray)
	}
	if heldTable {
		r.ownAssocs()
		r.assocsPut(name, savedTable)
	}
	// The borrowed rule writes through storeArray, which keeps the scalar
	// copy in step by calling setVarAs — and setVarAs would divert straight
	// back here, because the name is still the self-aimed reference whose
	// write this is. The guard says "this one is already landing".
	was := r.storingSelfNameref
	r.storingSelfNameref = name
	took := r.scalarOverCompound(name, value, assignedAnyhow)
	r.storingSelfNameref = was
	if stored, ok := r.arraysLookup(name); ok && heldArray {
		sc.saveArray(name, stored, true)
	}
	if stored, ok := r.assocsLookup(name); ok && heldTable {
		if r.assocShare != nil {
			// The write above may have run a subshell that now shares the
			// table this came out of, and the scope is going to put it back.
			stored = stored.clone()
		}
		sc.saveAssocTable(name, stored, true)
	}
	r.arraysDel(name)
	r.dropAssocTable(name)
	if hadLiveArray {
		r.arraysPut(name, liveArray)
	}
	if hadLiveAssoc {
		r.ownAssocs()
		r.assocsPut(name, liveAssoc)
	}
	return took
}
