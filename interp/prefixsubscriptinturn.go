// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"maps"
	"strings"

	"github.com/blairham/sh/syntax"
)

// A subscripted assignment prefix's subscript, read **in turn** — where the
// entry stands in the prefix, between its own value and the next entry's —
// and read once.
//
// `a[k]=v cmd` is an element write, and an element write has three pieces to
// read: the subscript's words, the value, and for an indexed name the
// subscript's arithmetic. This engine read the value in the prefix walk and
// left the subscript to the store the route makes once the walk is over, so
// the trace line — written by the walk — could only spell the subscript as the
// script typed it, and the one store that warns while tracing warned after
// every line. ksh93 reads the three pieces, stores, and then writes the line,
// with the subscript as it resolved and quoted as a word (#6582's rule).
// Measured 2026-10-28 on ksh93u+ 2012-08-01 (`/bin/ksh`), script files under
// `env -i PATH=/usr/bin:/bin` with `typeset -A a; b=(x y z); i=1` and `set -x`
// above (#6771):
//
//	a[""]=1 :                 the empty-key warning, `+ a['']=1`, `+ :`
//	a["p q"]=1 a[""]=2 a[$((1+1))]=3 :
//	                          `+ a['p q']=1`, the warning, `+ a['']=2`,
//	                          `+ a[2]=3`, `+ :`
//	a["p q"]=1 a[""]=2 /usr/bin/true
//	                          `+ /usr/bin/true`, `+ a['p q']=1`, the
//	                          warning, `+ a['']=2`
//	f() { :; }; a[""]=1 f     the warning, `+ a['']=1`, `+ f`
//	b[i++]=$((i*10)) :        `+ b[1]=10`, and `i` is 2 after
//	b[-1]=Q :                 `+ b[2]=Q`
//	k="x y"; a[$k]=1 :        `+ a['x y']=1`
//	a[$(echo s >&2; echo k)]=$(echo t >&2; echo v) :
//	                          `+ echo s`, `+ echo k`, `+ echo t`, `+ echo
//	                          v`, `+ a[k]=v` — the subscript's words, then
//	                          the value, then the line
//	b[1/0]=v :                the division alone, and no line
//
// So the order is the element write's own (Semantics.
// ElementSubscriptIsExpandedBeforeTheValue, interp/elementorder.go), and the
// line waits for it as a bare element write's does
// (Semantics.TraceElementSubscriptIsEvaluated). That axis is the one asked
// here: the question is the bare statement's, put to the same word in front of
// a command.
//
// The reading is not only the trace's. The same shell reads a persisting
// prefix — a special builtin's, a function's — ahead of the command's
// redirections and ahead of the entries behind it, whether or not it is
// tracing, measured the same day without `set -x`:
//
//	i=1; b[i++]=Q y=$i f; echo $i        `f` sees `y=2`, and `i` is 2
//	b[i++]=1 f >/nope/x; echo i=$i       the file's complaint, then `i=2`
//
// where this engine showed the body `y=1` and left `i` at 1 behind the failed
// redirection. Reading it in the walk for a traced command alone would have
// made `set -x` change both answers, so the ordered walk two columns make
// ahead of the redirections reads it for every command — and only one of the
// two reaches it, since the other refuses a subscripted prefix outright (see
// interp/prefixsubscript.go). A regular builtin's prefix is read by the store
// that shows it to the builtin, in the same order: `a[$(echo s >&2; echo
// k)]=$(echo t >&2; echo v) echo hi` writes `s` before `t` untraced as well,
// and `b[1/0]=v echo hi` is located as the builtin's, `S[2]:`, as a failed
// value of it is (interp/prefixfailurelocation.go).
//
// And a prefix in front of a program is read in the child, which is a copy of
// this shell here: `b[1/0]=v /usr/bin/true; echo after $?` writes the division
// and `after 1` in ksh93u+ and in zsh 5.9.2 (`division by zero`), and `i=1;
// b[i++]=v /usr/bin/true` leaves `i` at 1 in both, where this engine never
// read the subscript at all and ran the program at 0. See
// Runner.prefixExpansionShell. And through `command`, which is transparent
// to it: `b[1/0]=v command /usr/bin/true` is the same division and `after 1`
// in both, and the program is run by the program's own route (#6988) — see
// Runner.commandsProgramTakesTheChildsRoute.
//
// The route's store then takes what was read rather than reading it again —
// the arrangement interp/declarationinturn.go makes for a declaration's
// element literal, through the same two fields — so `b[i++]=Q :` steps `i`
// once, and the warning the store makes under the empty key is owed to the
// walk's and swallowed (Runner.emptyKeyWarningsOwed).
//
// The **element** is not stored by the walk, but it is held: an entry behind
// it reads the element the entry wrote, in both shells that store one. This
// engine held a scalar entry for the entries behind it and nothing for a
// subscripted one, so they read the element the shell held (#6985), and so did
// a declaration's operand (#7012). Measured 2026-10-29 on ksh93u+ 2012-08-01
// (`/bin/ksh`) and zsh 5.9.2, script files and `-c` alike under `env -i
// PATH=/usr/bin:/bin`, with `f() { echo "f y=$y"; }; typeset -A a; b=(x y z)`:
//
//	                                          ksh93u+       zsh 5.9.2
//	a[k]=1 y=${a[k]} f                        f y=1         f y=1
//	b[1]=Q y=${b[1]} f                        f y=Q         f y=Q
//	b[1]=Q y="${b[@]}" f                      f y=x Q z     f y=Q y z
//	n[1]=Q y="${n[@]}" f   (n unset)          f y=Q         f y=Q
//	b[5]=Q y=${#b[@]} f                       f y=4         f y=5
//	b[1]+=Q y=${b[1]} f                       f y=yQ        f y=xQ
//	s=str; s[1]=Q y="${s[*]}" f               f y=str Q     f y=Qtr
//	b[1]=Q y=${b[1]} eval 'echo "$y"'         Q             Q
//	i=1; b[i++]=Q y=$i:${b[1]} f              f y=2:Q       f y=2:Q
//	a[k]=2 y=${a[k]} /usr/bin/printenv y      2             2
//	c=(p q r); c[1]=B typeset y=${c[1]}       y=B           y=B
//	function g { c=(p q r); c[1]=B typeset y=${c[1]}; echo "$y"; }; g
//	                                          B             B
//
// with `i` stepped once, and the same under `set -x`. The function and
// builtin routes in zsh already agreed, since they store each entry as they
// walk it; the rest read the element the shell held, and the operand walk read
// a subscript's words after its value, where ksh93 reads them first. bash
// refuses the word (bash 3.2 takes it and shows `f y=y`) and dash has no
// arrays, so neither reaches this.
//
// The walk holds the element where it has read the whole subscript, so the
// place is the one the store will take — see Runner.holdPrefixElement — and
// the store still makes the write for real, so where the element persists and
// where it is given back is the route's answer, as it was. An entry through a
// reference aimed at a plain name is held on that name (#7016). A numeric name
// is still left to the store, and the entries behind it read the old value
// (#7591). A program's prefix under zsh's
// `set -x` is read in the child as well, by a walk that expands in the same
// copy (#7015).

// prefixSubscriptRead is one subscripted prefix entry's subscript, as the
// walk read it.
type prefixSubscriptRead struct {
	assign *syntax.Assign
	// text is the subscript's words expanded: a table's key, or the
	// expression an indexed name evaluates.
	text string
	// keyed says the name was a table when the words were read, so text is
	// the whole of the subscript and there is no arithmetic to come.
	keyed bool
	// idx is the position the expression evaluated to, and placed says the
	// subscript is fully read — evaluated, or a key.
	idx    int
	placed bool
}

// prefixSubscriptTurn is whether a walk over a command's prefix reads each
// element write's subscript in turn, and for whose store.
type prefixSubscriptTurn uint8

const (
	// subscriptsLeftToTheStore reads none, and the route's store reads its
	// own: a walk in this shell over a prefix a child stores, where reading
	// one would step an `i++` in the shell that must not see it.
	subscriptsLeftToTheStore prefixSubscriptTurn = iota
	// subscriptsForThisShell reads them for a store this shell makes.
	subscriptsForThisShell
	// subscriptsForTheChild reads them in the copy of this shell a
	// program's prefix expands in, for the store its child makes. See
	// Runner.prefixExpansionShell.
	subscriptsForTheChild
	// subscriptsIntoAFreshArray reads them for a store this shell makes into
	// a fresh array of the command's own: an indexed name's words, whatever
	// the name is bound to, and the arithmetic against the array the walk
	// holds for the command. See interp/prefixfresharray.go.
	subscriptsIntoAFreshArray
)

// prefixSubscriptsReadHere is how a walk made in this shell reads the
// subscripts of the prefix in front of argv: for this shell's store where the
// command is one this shell stores the prefix for, and not at all where a
// child makes the store. Asks nothing where no entry is subscripted, which is
// nearly every prefixed command.
//
// route is the command as the walk holds it, which says whether the store is
// into the command's own fresh array — see interp/prefixfresharray.go.
func (r *Runner) prefixSubscriptsReadHere(
	assigns []*syntax.Assign,
	argv []string,
	route heldExportRoute,
) prefixSubscriptTurn {
	for _, a := range assigns {
		if a.Operand || !prefixIsSubscripted(a) {
			continue
		}
		if len(argv) == 0 || r.subscriptedPrefixReachesAChild(r.prefixCommandOf(argv)) {
			return subscriptsLeftToTheStore
		}
		return r.subscriptsForThisShellsStore(route)
	}
	return subscriptsLeftToTheStore
}

// subscriptsForThisShellsStore is the turn of a walk whose store this shell
// makes: into a fresh array where the route makes the prefix the command's
// own, and into the name the shell holds otherwise.
func (r *Runner) subscriptsForThisShellsStore(route heldExportRoute) prefixSubscriptTurn {
	if r.prefixRouteMakesFreshArrays(route) {
		return subscriptsIntoAFreshArray
	}
	return subscriptsForThisShell
}

// readsPrefixSubscriptInTurn reports whether this prefix entry is an element
// write whose subscript the walk reads in turn: one the dialect stores at all,
// to a plain name, with one subscript holding an expression or a key.
//
// The other shapes — a chain, an element literal, a flag group or a range, a
// whole-array subscript, a dotted name, a reference that does not land on a
// plain name, a frozen one — keep the store's own reading, which is what they
// had.
//
// A reference aimed at a plain name is read through to it (#7016). Measured
// 2026-12-22 on ksh93u+ 2012-08-01, with `b=(x y z); typeset -n r=b`:
//
//	r[1]=Q y=${b[1]} f            f y=Q
//	r[1]=Q y=${r[1]} f            f y=Q
//	r[1]=Q typeset y=${b[1]}      y=Q
//
// so the entry is the target's element, seen by the entries behind it under
// either name, as a write to `b[1]` is.
func (r *Runner) readsPrefixSubscriptInTurn(a *syntax.Assign) bool {
	if !prefixIsSubscripted(a) || r.subscriptedPrefixDropped(a) {
		return false
	}
	if len(a.Leading) > 0 || a.IsArray || a.Members != nil || a.Member != "" ||
		a.IndexFlags != nil || a.IndexRange != nil || a.EmptySubscript {
		return false
	}
	if wholeArraySubscript(a.IndexText) || pairIsWritten(a.IndexText) {
		return false
	}
	if strings.Contains(a.Name, ".") {
		return false
	}
	name := a.Name
	if r.isNameref(a.Name) {
		target, cycle, aimed := r.namerefWalk(a.Name)
		if cycle || !aimed || !isNameLike(target) || strings.Contains(target, ".") {
			return false
		}
		name = target
	}
	return !r.attrHas(name, attrReadonly)
}

// inTurnName is the name a subscripted entry the walk reads in turn writes
// an element of: the name itself, or the plain name a reference lands on.
// The side-effect-free walk, since the store warns about a cycle and the walk
// must not say it a second time.
func (r *Runner) inTurnName(a *syntax.Assign) string {
	if target, cycle, aimed := r.namerefWalk(a.Name); aimed && !cycle {
		return target
	}
	return a.Name
}

// prefixSubscriptReadFor is what the walk has read of this entry's subscript,
// or nil. A scan, on the terms prefixTraceAssigns gives.
func (r *Runner) prefixSubscriptReadFor(a *syntax.Assign) *prefixSubscriptRead {
	for _, s := range r.prefixSubscripts {
		if s.assign == a {
			return s
		}
	}
	return nil
}

// readPrefixSubscriptBeforeTheValue is a walk arriving at a prefix entry:
// where the entry reads its subscript in turn and the dialect expands an
// element write's subscript before its value, the words are read now. Reports
// whether the entry reads its subscript in turn at all, so the walk knows to
// place it once the value is in, and whether the words that were read
// expanded — false is a failure that has been said, and the value is not
// reached.
func (r *Runner) readPrefixSubscriptBeforeTheValue(a *syntax.Assign) (inTurn, expanded bool) {
	return r.readPrefixSubscriptBeforeTheValueFor(a, false)
}

// readPrefixSubscriptBeforeTheValueFor is readPrefixSubscriptBeforeTheValue
// for a walk that knows whether the element goes into a fresh array of the
// command's own, whose words are an indexed name's. See
// interp/prefixfresharray.go.
func (r *Runner) readPrefixSubscriptBeforeTheValueFor(a *syntax.Assign, fresh bool) (inTurn, expanded bool) {
	if !r.readsPrefixSubscriptInTurn(a) {
		return false, true
	}
	if r.subscriptExpandsBeforeTheValue(a) {
		return true, r.readPrefixSubscriptWords(a, fresh) != nil
	}
	return true, true
}

// readPrefixSubscriptWords expands the subscript's words, once, and records
// them. Nil where they would not expand, which has been said.
//
// The words are read the way the store reads them — a table's key through
// Runner.assocAssignKey, an indexed name's expression through
// Runner.indexedAssignSubscriptText — so the store taking the record and the
// store reading for itself cannot come to different text.
//
// fresh says the element goes into a fresh array of the command's own, so the
// words are an indexed name's even over a table — see
// interp/prefixfresharray.go.
func (r *Runner) readPrefixSubscriptWords(a *syntax.Assign, fresh bool) *prefixSubscriptRead {
	if s := r.prefixSubscriptReadFor(a); s != nil {
		return s
	}
	// Located as a value of the prefix is, which is the command's to say.
	// See interp/prefixfailurelocation.go.
	defer r.speakForAPrefixValue()()
	s := &prefixSubscriptRead{assign: a}
	if !fresh && r.assocDeclared(r.inTurnName(a)) {
		key, ok := r.assocAssignKey(r.inTurnName(a), a.Subscript())
		if !ok {
			return nil
		}
		s.text, s.keyed = key, true
	} else {
		text, ok := r.indexedAssignSubscriptText(a)
		if !ok {
			return nil
		}
		s.text = text
	}
	r.prefixSubscripts = append(r.prefixSubscripts, s)
	return s
}

// placePrefixSubscript finishes reading the subscript once the value is in:
// the words, if they were not read ahead of it, and an indexed name's
// arithmetic. A failure is reported as the store reports it, ends the walk,
// and is false.
//
// Then the warning the store will make under a table's empty key, which is
// written here — ahead of the entry's line, where the reference writes it —
// and, where this shell is the one that will make the store, owed to it. A
// program's prefix is stored by its child, which this engine never makes, so
// nothing is owed there.
func (r *Runner) placePrefixSubscript(a *syntax.Assign, storedHere bool) bool {
	s := r.readPrefixSubscriptWords(a, false)
	if s == nil || s.placed {
		return s != nil
	}
	// The arithmetic's failure and the store's warning are located as a
	// value's failure is: the shell's for a store it keeps, the builtin's
	// where the prefix is the builtin's environment. See
	// interp/prefixfailurelocation.go.
	defer r.speakForAPrefixValue()()
	if !s.keyed {
		idx, ok := r.indexedAssignPosition(a, s.text)
		if !ok {
			return false
		}
		s.idx = idx
		if r.prefixElementIsBeforeTheFront(r.inTurnName(a), idx) {
			r.failedSubscript("%s\n", Wording(r.diag().BadArraySubscript,
				"%[1]s[%[2]s]: bad array subscript", a.Name, s.text))
			return false
		}
	}
	s.placed = true
	if !s.keyed || s.text != "" || r.diag().EmptyTableKeyTraced == "" || !r.tracing() {
		return true
	}
	r.writeEmptyTableKeyWarning()
	if storedHere {
		r.oweTheEmptyKeyWarning("")
	}
	return true
}

// prefixSubscriptTraced is the subscript an entry's trace line writes, where
// the walk has read it and the dialect writes what a subscript resolved to:
// the key, or the position — counted from the front, as a bare element
// write's line counts it (Runner.tracedElementPosition).
func (r *Runner) prefixSubscriptTraced(a *syntax.Assign) (string, bool) {
	s := r.prefixSubscriptReadFor(a)
	if s == nil || !s.placed {
		return "", false
	}
	if !r.ask(r.sem().TraceElementSubscriptIsEvaluated,
		"a traced subscript written as what it resolved to") {
		return "", false
	}
	if s.keyed {
		return s.text, true
	}
	return itoa(r.tracedElementPosition(r.inTurnName(a), s.idx)), true
}

// holdPrefixElement holds what a subscripted entry writes for the entries
// behind it: the array or table under the name, copied, with part — the
// entry's own expansion, before an append joins it — placed where the walk
// read the subscript to point. The element is written the way the store
// writes it: an append joins the element's own value, a string reaches the
// first element of a nested one (stringWritten), and a string the dialect's
// subscript names a character of is spliced (holdPrefixSplice).
//
// Only where the walk has read the whole subscript, so nothing is evaluated a
// second time and the place is the one the store takes. A subscript left to
// the store holds nothing, which is what every entry held before. And only
// the plain write: a name whose letters fold the value (#7591), a produced
// array or table, a nested keyed element, and a place the array does not have
// are left to the store, which owns the fold, the producer's hook and the
// refusal — and to which a hold that guessed at any of them would be a second
// answer.
func (r *Runner) holdPrefixElement(h *heldPrefix, a *syntax.Assign, part string) {
	s := r.prefixSubscriptReadFor(a)
	name := r.inTurnName(a)
	if s == nil || !s.placed {
		return
	}
	if !s.keyed && !a.Append && r.prefixHoldFolds(h, a, name) &&
		r.subscriptSplicesCharacters(name) && !r.spanIsBelowTheFirstElement(s.idx, s.idx) {
		// A numeric name has no characters to splice: the subscript is
		// ignored and the value replaces the whole name, folded by the
		// letter (#7591). See Runner.numericSlice and
		// interp/prefixheldfold.go.
		r.holdPrefixFolded(h, a, name, part)
		return
	}
	if r.foldsElements(name) {
		// Rewritten by the array's letters, where the store keeps them. See
		// interp/prefixheldfold.go (#7017).
		r.holdPrefixElementFolded(h, a, name, s, part)
		return
	}
	r.holdPrefixElementAt(h, a, name, s.keyed, s.text, s.idx, part)
}

// holdPrefixElementAt is holdPrefixElement once the place is known: the key
// where keyed, the index otherwise. Shared with an entry written through a
// reference aimed at an element, whose place the reference holds rather than
// a subscript the walk read (Runner.holdPrefixThroughAnElementReference).
func (r *Runner) holdPrefixElementAt(h *heldPrefix, a *syntax.Assign, name string, keyed bool, key string, idx int,
	part string,
) {
	if keyed {
		if _, produced := r.dynamicAssocWriters[name]; produced {
			return
		}
		table := r.assocsAt(name)
		was := table[key]
		if was.Nested != nil {
			return
		}
		if a.Append {
			part = was.scalar() + part
		}
		held := make(AssocArray, len(table)+1)
		maps.Copy(held, table)
		held[key] = Scalar(part)
		h.holdTable(r, name, held)
		return
	}
	if _, stored := r.arraysLookup(name); !stored {
		// A produced array and the pipeline record are the producer's, and a
		// subscript counting back over a string being promoted is a question
		// the store asks.
		if r.arrayDeclared(name) {
			return
		}
		if r.subscriptSplicesCharacters(name) {
			r.holdPrefixSplice(h, a, idx, part)
			return
		}
		if idx < 0 {
			return
		}
	}
	arr := r.elementsOfName(name, idx).clone()
	pos, within := r.elemPos(arr, idx)
	if !within {
		return
	}
	was := arr.Get(pos)
	if a.Append {
		part = was.scalar() + part
	}
	arr.Set(pos, stringWritten(was, part))
	h.holdPlaced(r, name, arr)
}

// holdPrefixSplice is holdPrefixElement for a string the dialect's subscript
// names a character of: the string the store will splice, held as a scalar.
// Measured 2026-10-29 on zsh 5.9.2, `s=str; s[1]=Q typeset z=$s` is `z=Qtr`
// and so is a program's `y` behind `s[1]=Q y=$s`. A numeric name, whose
// subscript is ignored, and a character before the first, which is refused,
// are left to the store.
func (r *Runner) holdPrefixSplice(h *heldPrefix, a *syntax.Assign, idx int, part string) {
	name := r.inTurnName(a)
	if _, numeric := r.floatPrecision[name]; numeric || r.spanIsBelowTheFirstElement(idx, idx) {
		return
	}
	h.hold(r, name, r.characterSpanSpliced(name, idx, idx, part, a.Append))
}

// takePrefixSubscriptRead hands the route's store what the walk read, so the
// store neither expands the words nor evaluates the expression a second
// time. See Runner.subscriptReadAhead and Runner.indexReadAhead.
func (r *Runner) takePrefixSubscriptRead(e *expandedAssign) {
	s := r.prefixSubscriptReadFor(e.assign)
	if s == nil || !s.placed {
		return
	}
	e.subscriptAhead, e.subscriptAheadSet = s.text, true
	if !s.keyed {
		e.indexAhead, e.indexAheadSet = s.idx, true
	}
}

// takeThePrefixWalkFrom keeps what a prefix walk made in the copy of this
// shell it expanded in — the values, the joins, the matches and the
// subscripts it read, which the route reads back rather than expanding again
// — together with a failure the walk ran into. Nothing else of the copy comes
// back: a side effect in a value or a subscript is the child's.
func (r *Runner) takeThePrefixWalkFrom(ex *Runner) {
	if ex == r {
		return
	}
	r.prefixTraceAssigns, r.prefixTraceValues = ex.prefixTraceAssigns, ex.prefixTraceValues
	r.prefixTraceJoins, r.prefixGlobMatches = ex.prefixTraceJoins, ex.prefixGlobMatches
	r.prefixSubscripts, r.prefixHeldFolds = ex.prefixSubscripts, ex.prefixHeldFolds
	r.takeThePrefixChildsFailure(ex)
}

// prefixElementIsBeforeTheFront reports whether an indexed entry's position
// counts back past the first element of the array the store will write, which
// the store refuses. The walk refuses it instead, where it places the
// subscript, so the refusal comes ahead of the entry's trace line and ahead of
// a program the prefix is in front of.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01 (`/bin/ksh`), script files under
// `env -i PATH=/usr/bin:/bin` with `b=(x y z)` first: `set -x; b[-9]=Q :` is
// `S: line 2: b: subscript out of range` with no trace line and the script
// ended at 1, and `b[-9]=Q /bin/echo ran; echo st=$?` is the same sentence and
// `st=1`, with `ran` never written. `b[-1]=Q` places, as before (#6990).
//
// Only the shape the store would refuse, read from the elements the store
// starts from (Runner.elementsOfName): an array, a scalar the write promotes
// and an unset name alike, so `s=str; s[-1]=Q /usr/bin/true` and `unset n;
// n[-1]=Q /usr/bin/true` are refused as they are at a special builtin. Not in
// a dialect that places such an element in front, and not for a string whose
// subscript names a character — those stay the store's.
func (r *Runner) prefixElementIsBeforeTheFront(name string, idx int) bool {
	if idx >= 0 || r.subscriptSplicesCharacters(name) {
		return false
	}
	if _, ok := r.elemPos(r.elementsOfName(name, idx), idx); ok || r.unspecified {
		return false
	}
	return !r.ask(r.sem().NegativeSubscriptPastTheStartInserts,
		"a negative subscript past the first element placing one in front of it")
}
