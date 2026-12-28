// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strconv"
	"strings"

	"github.com/blairham/sh/syntax"
)

// literalElem is one element of `a=(…)` as it was written.
//
// Two shapes share the parentheses: `[sub]=value` names where the value goes,
// and a bare word takes the next position going. The shape is decided on the
// word before any expansion, for the reason `assocElem` gives — expanding
// first would hand `[2]=c` to the pattern matcher, where it is a character
// class.
type literalElem struct {
	// sub and value are the two halves of a `[sub]=value` element, each
	// already expanded as an assignment's value: no splitting and no globbing,
	// so `a=([2]=$x)` is one element however many words `$x` holds.
	sub, value string
	// subscripted distinguishes the shapes. A bare element's fields are in
	// `fields` and both strings are empty.
	subscripted bool
	// appendValue marks the `[sub]+=value` spelling, which joins what the
	// element already holds rather than replacing it. Only ever true
	// alongside subscripted: the append spelling of a *bare* element is not
	// a shape a literal has.
	appendValue bool
	// fields is what a bare element expanded to, which may be any number of
	// words: an array is built from a command's output that way.
	fields []string
	// nested is the value a literal standing in an element's place built, and
	// nil where the element is an ordinary one. One element whatever the
	// literal held, and not a list: `a=( (1 2) (3 4) )` is two elements, each
	// an array, which is the whole of what makes it a dimension rather than a
	// splice.
	nested *Element
	// members is the **compound variable's body** a literal standing in an
	// element's place was written as, and nil for every other element —
	// `nested` included, since the same parentheses hold the two constructs
	// and the first word decides which was written. See
	// [syntax.Parser.nestedArrayLiteral].
	//
	// Carried rather than run, which is what separates it from `nested`: a
	// compound's members are ordinary names spelled with the element's own
	// subscript in front, so the body cannot be run until the placement below
	// has said which element this is. `nested` has no such need and is built
	// where it is read.
	members []*syntax.SimpleCmd
	// operand marks an element expanded as a **declaration utility's operand**
	// rather than as an assignment of its own, which is the one thing a refusal
	// about it words differently: a declaration names the value the element came
	// to and an assignment names the text. See
	// Diagnostics.BareElementInASubscriptedTableLiteralOperand for the rows.
	operand bool
	// written is the element as the **source** wrote it, which is what a
	// refusal about it names.
	//
	// The text and not the expansion, measured: with `k=zz`, bash's
	// `m=([a]=1 $k)` is `m: $k: must use subscript when assigning associative
	// array`, naming the two characters the script holds rather than the value
	// they came to. Empty for an element with no word of its own — a nested
	// literal standing alone — which is the one shape no refusal here reaches.
	//
	// Kept as the word and printed when a refusal asks, through
	// writtenText: only a keyed literal ever reads it, and printing every
	// element of every literal for it was a measurable share of F-Sy-H's
	// highlighter, which builds its reply a literal at a time (#6423).
	written *syntax.Word
	// subPlaced marks a subscript whose arithmetic has been read already,
	// and subAt is the index it came to. See Runner.literalSubscriptIndex.
	subPlaced bool
	subAt     int
}

// literalSubscriptIndex is the index a subscripted element's subscript comes
// to, read through its arithmetic once.
//
// Once, because a literal can be placed twice for one assignment: an
// assignment prefix places it for the entries behind it to read — see
// Runner.holdPrefixEntry — and the route then stores it for real. A subscript
// with a side effect in it, `x=([i++]=a) cmd`, must move `i` once, so the
// first placement records what it read and the second takes the record.
func (r *Runner) literalSubscriptIndex(e literalElem) (int, error) {
	if e.subPlaced {
		return e.subAt, nil
	}
	return r.subscriptValue(e.sub)
}

// literalElemPos is the position a subscripted literal element is placed at,
// and reports the refusal where there is none. value is what the refusing
// column quotes after the subscript: the element's value, or nothing for a
// nested literal or a compound body.
//
// One function for the three kinds of element literalInto places, so that
// they cannot come to disagree about which subscripts are refused.
func (r *Runner) literalElemPos(name string, a Array, e literalElem, value string) (int, bool) {
	idx, empty, err := r.literalSubscriptIndexOrEmpty(e)
	if err != nil {
		// The last of the places a subscript is read, and the one #649
		// missed: it kept a wording of its own and carried on, where the
		// two shells that evaluate a literal's subscript report the
		// arithmetic failure and end the script. The third reads the text
		// as a key and never reaches this.
		r.failedSubscript("%s\n", r.subscriptFailure(e.sub, err))
		return 0, false
	}
	if r.unspecified {
		return 0, false
	}
	pos, ok := r.elemPos(a, idx)
	if ok && idx < 0 && r.ask(r.sem().NegativeSubscriptInAnIndexedLiteralIsBad,
		"a negative subscript inside an indexed array literal being refused") {
		// Counting back from the end found an element, and the column that
		// refuses every subscript below the first element in a literal
		// refuses this one too, the way it refuses `[0]=v` (#7322). Asked
		// only here: one that counts back past the start is refused by
		// either reading.
		ok = false
	}
	if r.unspecified {
		return 0, false
	}
	if !ok || empty {
		// Before the first element, or a subscript that expanded to nothing
		// where that is refused. Refused as the plain form is — and worded
		// apart from it by both shells that get here: one names the element
		// as written and the other the subscript. What it costs is what
		// failedSubscript says, which is not the `-c` give-up an arithmetic
		// failure has (#6835).
		wording := r.diag().BadArrayLiteralSubscript
		if wording == "" {
			wording = r.diag().BadArraySubscript
		}
		// A declaration's status as well as the line's: `declare -a
		// q=([-5]=x)` leaves 1 in bash 5.3.20, where this left 0.
		r.assignFailed = true
		r.literalPlacementRefused = true
		r.failedSubscript("%s\n", Wording(wording,
			"%[1]s[%[2]s]: bad array subscript", name, e.sub, value))
		return 0, false
	}
	return pos, true
}

// literalSubscriptIndexOrEmpty is literalSubscriptIndex with a literal's own
// reading of a subscript that expanded to nothing put first — see
// Semantics.EmptySubscriptInAnIndexedLiteralIsBad. empty reports the refusal
// for the caller to word.
func (r *Runner) literalSubscriptIndexOrEmpty(e literalElem) (idx int, empty bool, err error) {
	if e.subPlaced || strings.TrimSpace(e.sub) != "" {
		idx, err = r.literalSubscriptIndex(e)
		return idx, false, err
	}
	bad := r.sem().EmptySubscriptInAnIndexedLiteralIsBad
	if bad == Unspecified {
		if r.ask(bad, "an array literal element whose subscript expanded to nothing") {
			bad = Yes
		} else {
			bad = No
		}
		if r.unspecified {
			return 0, false, nil
		}
	}
	if bad == Yes && e.sub == "" {
		return 0, true, nil
	}
	if bad == Yes {
		// Blanks rather than nothing, which the refusing column reads as
		// an expression like any other subscript.
		idx, err = r.literalSubscriptIndex(e)
		return idx, false, err
	}
	// Element zero, empty and blank alike, and not the math error the same
	// text is elsewhere in the column that refuses that.
	return 0, false, nil
}

// writtenText is the element as the source wrote it. See literalElem.written.
func (e literalElem) writtenText() string {
	if e.written == nil {
		return ""
	}
	return syntax.PrintWord(e.written)
}

// literalElems expands an array literal's elements once, and reports whether
// the expansion is one the assignment may be made from.
//
// Once matters: the value of an element may have side effects — `[$((i++))]=v`
// — so deciding the shape and then re-expanding to place it would run them
// twice.
//
// The second result is the whole of #1568, and it is a bool rather than a
// check inside each caller because the compiler is what makes the three of
// them agree. An element list is a *heading* in exactly the sense
// Runner.failedHeading means: it is expanded before the construct decides
// what to store, so a failure in it costs the store rather than one element
// of it. Measured 2026-09-08 in a directory where nothing matches, with
// `reply=(keep); eval "reply=(nomatch*)"; typeset -p reply`:
//
//	zsh 5.9.2            `no matches found: nomatch*`, and `reply` is `( keep )`
//	bash 5.3.15, failglob `no match: nomatch*`,          and `reply` is `([0]="keep")`
//
// — the *whole* assignment abandoned in both shells that call an unmatched
// pattern an error, not the failing element alone: `reply=(keep); eval
// "reply=(readable.sh nomatch* readable.sh)"` leaves `( keep )` in zsh and
// `([0]="keep")` in bash, and from an unset name zsh does not create `reply`
// at all — `typeset -p reply` is `no such variable`. We reported the miss and
// then stored the unexpanded pattern, which is what `~/.zi/bin/zi.zsh` then
// handed to `.` four times in a real startup.
//
// Not a dialect axis. Whether an unmatched pattern is an error already is one
// — Semantics.GlobNoMatchIsError, asked in Runner.glob — and every column that
// answers yes abandons the store. The consequence is core; only the trigger
// is dialectal.
//
// And not the glob alone, which is what makes this the store's rule rather
// than the matcher's. The same three lines with `$((1/0))` or, under `set
// -u`, `$NOPEVAR` where the pattern was leave `reply` holding `keep` in zsh,
// bash and ksh93 alike, and left us holding the words that *did* expand — at
// status 0 for the division, so the shell reported a value it had just said
// it could not compute and called it success.
// readsSubscripts says whether a `[sub]=value` element names where its value
// goes or is an ordinary word with a bracket in front of it. True everywhere
// but one dialect; see [Runner.literalReadsSubscripts], which is the whole of
// what decides it and where it is measured.
//
// bareIsOneValue says the elements that carry no such head are each **one**
// field rather than as many as their expansion comes to — the keyed literal's
// reading, and the whole of Semantics.BareElementsInATableLiteralAreEachOneValue.
// See [Runner.bareLiteralElementIsOneValue], which is where the question is
// put and which is the only thing that ever passes this true.
func (r *Runner) literalElems(elems []*syntax.ArrayElem, readsSubscripts, bareIsOneValue bool) ([]literalElem, bool) {
	if parsed, operands, ok := r.takeExpandedElements(elems); ok {
		// Already expanded, by the caller that is about to trace what they
		// came to, or by the declaration utility whose operand this is. See
		// Runner.assignAll and Runner.expandArrayOperands.
		if r.expanded.elemsFailed {
			// And that expansion failed partway: what it read is what a
			// failed list hands back.
			return parsed, false
		}
		if !operands {
			return parsed, true
		}
		marked := make([]literalElem, len(parsed))
		for i, e := range parsed {
			e.operand = true
			marked[i] = e
		}
		return marked, true
	}
	// A literal's words are not a bare assignment's value, whatever the
	// literal is assigned by: `a=(${q?b})` at a prompt leaves 1 where
	// `x=${q?b}` leaves 5. See Runner.paramErrorInABareAssignment.
	if r.inABareAssignment {
		r.inABareAssignment = false
		defer func() { r.inABareAssignment = true }()
	}
	out := make([]literalElem, 0, len(elems))
	// The literal is one word list for `cshnullglob`. See
	// interp/cshnullglob.go.
	endGlobUnit := r.beginGlobUnit()
	defer endGlobUnit()
	// And one list for a refused pattern, raised once every element has
	// been expanded. See Runner.holdPathnameRefusal (#6677).
	defer r.openWordList()()
	failedBefore := r.expansionHasFailed()
	// And one list for the pathname stage, which runs once every element
	// is expanded: the positions in out whose fields wait for it. See
	// interp/pathnamestage.go (#6768).
	var waiting0 [8]int
	waiting := waiting0[:0]
	for _, el := range elems {
		if r.expansionFailedHere(failedBefore) {
			// An element that would not expand ends the list where it
			// stands: the elements after it are not expanded, so their side
			// effects do not run. Measured 2026-10-15 under `-c` and from a
			// file, `a=(5 $(echo SIDE >&2) $((1/0)) $(echo AFTER >&2))`
			// writes `SIDE` and the complaint and nothing else in bash
			// 5.3.20, zsh 5.9.2 and ksh93u+ alike — and so do `a+=(…)`, a
			// subscripted literal, a table's pairs and a declaration's
			// operand. We went on to the end and asked only then (#6606).
			//
			// An expansion's failure and not an unmatched pattern's, which
			// is a different stop: those shells expand every word before
			// they raise that one. See Runner.holdPathnameRefusal (#6677).
			break
		}
		if el.Nested != nil {
			if el.Nested.Members != nil {
				// The parentheses held a compound variable's body rather than
				// an array's elements. Carried to the placement, which is
				// where the element it lands in — and so the name its members
				// hang under — is known. See literalElem.members.
				if el.Word == nil {
					out = append(out, literalElem{members: el.Nested.Members})
					continue
				}
				sub, _, appends, ok := r.assocElem(el.Word)
				if !ok {
					return nil, false
				}
				out = append(out, literalElem{
					sub: sub, subscripted: true, appendValue: appends,
					members: el.Nested.Members,
				})
				continue
			}
			// A literal of its own, which becomes one element holding what it
			// built rather than words spliced in around it. Built through the
			// same placement every literal uses, so a nested one with a
			// subscript in it leaves the same gap the outer spelling leaves.
			value, ok := r.nestedLiteral("", el.Nested.Elems)
			if !ok {
				return nil, false
			}
			if el.Word == nil {
				out = append(out, literalElem{nested: &value})
				continue
			}
			// A `[sub]=` head with the literal as its value, which places
			// what it built where the subscript says rather than at the next
			// position. The head's own halves are read by the same split
			// every other subscripted element takes.
			sub, _, appends, ok := r.assocElem(el.Word)
			if !ok {
				return nil, false
			}
			out = append(out, literalElem{
				sub: sub, subscripted: true, appendValue: appends, nested: &value,
			})
			continue
		}
		w := el.Word
		written := w
		// Asked before the element is read rather than after it, so that an
		// element the shape has made a word is expanded once and not twice.
		// A discarded reading is not free: `i=0; a=(p [$((i++))]=v)` is two
		// words in the dialect that reads it that way and leaves `i` at 1,
		// measured — splitting the halves, expanding them and then throwing
		// them away for the word would leave it at 2.
		if readsSubscripts {
			if sub, value, appends, ok := r.assocElem(w); ok {
				out = append(out, literalElem{
					sub: sub, value: value, subscripted: true,
					appendValue: appends, written: written,
				})
				continue
			}
		}
		if bareIsOneValue {
			// Expanded as an assignment's value: no splitting, no pathname
			// expansion, and a null result kept as a field rather than
			// removed. One word in, one field out, whatever the expansion
			// came to.
			out = append(out, literalElem{
				fields: []string{r.expandAssignValue(w)}, written: written,
			})
			continue
		}
		if v, ok := r.plainQuotedValue(w); ok {
			// `( "$line" )`: one field, the text, and nothing for the
			// pathname stage to match, so it does not wait for it. See
			// plainquoted.go.
			out = append(out, literalElem{fields: []string{v}, written: written})
			continue
		}
		// An element of an array literal is not a tilde context however it
		// is shaped, in the column with the narrow rule and in the column
		// with the wider one alike. See interp/equalscontextposition.go.
		out = append(out, literalElem{fields: r.expandLiteralElement(w), written: written})
		waiting = append(waiting, len(out)-1)
	}
	r.keepEmptyBareElements(out, waiting)
	r.matchLiteralElements(out, waiting)
	if !r.expansionFailedHere(failedBefore) {
		r.raiseHeldRefusal()
	}
	if r.expansionFailedHere(failedBefore) && len(out) > 0 {
		// The element that failed is the last one read; what is left is
		// what came before it, which is what the one column that keeps a
		// failed literal's earlier elements keeps. Every other caller
		// stores nothing on a failure. See Runner.keepWhatAFailedLiteralStored.
		out = out[:len(out)-1]
	}
	return out, !r.failedHeading()
}

// bareLiteralElementIsOneValue reports whether this literal's bare elements
// are each one field, which is a question only a **keyed** literal asks.
//
// The name is what decides whether the literal is keyed, and it is asked of
// the same two things every other seam here asks: the table already declared,
// and the table letter written on the command this literal is an operand of.
// The second is what makes `typeset -A m=($k $v)` answer the same as
// `typeset -A m; m=($k $v)`, which it must — the letter and the literal being
// on one command is the ordinary spelling and the one a script writes.
//
// tableLetterAhead is that second reading at the one seam that cannot look it
// up: an operand's elements are expanded **before** the utility runs, so
// Runner.tableLetterHere has not been written yet and the letter has to come
// from the command's own words. See Runner.expandArrayOperands.
//
// An indexed literal never reaches the axis at all, which is the control the
// axis's own comment records: `a=($k)` is four fields in every column.
func (r *Runner) bareLiteralElementIsOneValue(name string, elems []*syntax.ArrayElem, tableLetterAhead bool) bool {
	if name == "" || (!tableLetterAhead && !r.assocDeclared(name) && !r.tableLetterHere[name]) {
		return false
	}
	if r.sem().BareElementsInATableLiteralEndTheScript {
		// The dialect that refuses a bare element in a table literal outright
		// never reaches this question — see the axis's own doc comment, and
		// indexArrayIntoATable, which is where that refusal is made. Asking
		// here would refuse `typeset -A m=($e)` there with the wrong
		// sentence and at the wrong status.
		return false
	}
	if !aBareElementCanDiffer(elems) {
		// Asked at the disagreement and not on the common path. A literal
		// whose every element names its key does not put the question at
		// all, and neither does one whose bare elements are plain words:
		// `typeset -A m=(k v)` is the same table under both readings, so
		// asking there would refuse the ordinary spelling in every dialect
		// that has no answer.
		return false
	}
	return r.ask(r.sem().BareElementsInATableLiteralAreEachOneValue,
		"each bare element of a keyed literal being one field rather than a word list")
}

// aBareElementCanDiffer reports whether any element of the literal carries no
// `[key]=` head **and** could come to other than exactly one field.
//
// The first half is read off the written word for the reason
// indexArrayIntoATable reads it that way: the shape is decided before
// anything expands.
//
// The second half is what keeps the axis off the common path. The two
// readings of a bare element part company only where an ordinary word
// expansion would split it, drop it or match it against the directory, and a
// word made of literal text with no pattern character in it does none of
// those — `typeset -A m=(k v)` is one table under both readings, and a
// question put there would refuse the ordinary spelling in the four dialects
// that have no answer to it.
func aBareElementCanDiffer(elems []*syntax.ArrayElem) bool {
	for _, el := range elems {
		if el.Nested != nil || (el.Word != nil && syntax.SubscriptedElement(el.Word)) {
			continue
		}
		if el.Word == nil || wordCanSplitOrMatch(el.Word) {
			return true
		}
	}
	return false
}

// wordCanSplitOrMatch reports whether a word holds anything an ordinary
// expansion could split, remove or match with: a span that is not literal
// text, or unquoted literal text carrying a pattern character.
func wordCanSplitOrMatch(w *syntax.Word) bool {
	for _, s := range w.Spans {
		if s.Kind != syntax.Literal {
			return true
		}
		if s.Quoting == syntax.Unquoted && strings.ContainsAny(s.Value, "*?[") {
			return true
		}
	}
	return false
}

// takeExpandedElements is an element list somebody has already expanded for
// this very assignment, and it may be taken exactly once.
//
// The identity of the *slice* is what matches, not the name or the length: the
// list handed over came out of this assignment's own tree, so the words are
// the same words. A nested literal reached while this assignment is under way
// carries a list of its own and does not match, which is what the identity
// check is for — comparing by name would have handed the outer list to
// `a=(p q)`'s namesake inside a substitution.
//
// Marked taken on the way out rather than cleared, because the trace may still
// be waiting for it: a dialect that writes one line for a whole assignment
// list cannot write it until the last value is known, which is after every
// store has run. The mark is what keeps a *nested* literal with no elements in
// it — the one shape whose slice cannot be told from the cached one — from
// taking the outer list a second time.
func (r *Runner) takeExpandedElements(elems []*syntax.ArrayElem) ([]literalElem, bool, bool) {
	e := r.expanded
	if e == nil || !e.elemsSet || e.elemsTaken || !sameWordList(e.assign.Elems, elems) {
		return nil, false, false
	}
	e.elemsTaken = true
	return e.elems, e.elemsAreOperands, true
}

// sameWordList reports whether two element lists are the same slice.
func sameWordList(a, b []*syntax.ArrayElem) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

// literalReadsSubscripts reports whether this compound literal's elements name
// where their values go, or are plain words that happen to open with a
// bracket.
//
// Everywhere but one dialect they always do, and an element carrying no
// `[sub]=` head simply takes the next position going, so the two shapes mix
// freely: `a=(x [3]=y z)` is three elements in bash and in zsh.
//
// Two facts are asked here, and they are different kinds of fact even though
// one flag gates both.
//
// The first is the **grammar's**, and belongs to the flag it is read from:
// the literal is either subscripted throughout or a word list, and its first
// element settles which — see
// [syntax.Dialect.ArrayLiteralShapeFollowsTheFirstElement], where the
// measurement is and where the parser refuses the mixture outright. Nothing
// here can be reached by a literal the parser called a syntax error, so what
// is left of that half is only the word-list reading.
//
// The second is the **store's**, and it is why this is not simply the
// parser's answer carried down. An append whose name is already holding an
// indexed array cannot turn it into a keyed one, and rather than complaining
// the shell gives the subscripted reading up and keeps the elements as the
// words they were written as. Measured 2026-09-14 on ksh93u+ 2012-08-01,
// each read back with `typeset -p a`:
//
//	unset a; a+=([1]=Z [2]=Y)      typeset -A a=([1]=Z [2]=Y)
//	a=one;   a+=([1]=Z)            typeset -A a=([0]=one [1]=Z)
//	a=(p q r); a+=([1]=Z)          typeset -a a=(p q r '[1]=Z')
//	a=(p q r); a+=([5]=Z)          typeset -a a=(p q r '[5]=Z')
//	a=(p q r); a+=([1]+=Z)         typeset -a a=(p q r '[1]+=Z')
//	typeset -A m=([k]=v); m+=([j]=w)   typeset -A m=([j]=w [k]=v)
//
// — so it is the *indexed array* that refuses, and not the append: an unset
// name, a scalar and a keyed table all read the subscripts. This is the
// reachable consequence #2505 was filed for. We marked the name associative
// and stored the keyed reading over the top, so `a=(p q r); a+=([1]=Z)`
// answered `typeset -A a=([1]=Z)` — three elements gone, silently, at status
// 0, with a plausible array standing where the script's own was.
//
// The keyed name is not reached from here at all: a declared associative
// array takes the assoc path above, which is the last row and which already
// agreed.
//
// What refuses is an indexed array **holding an element**, though, and not
// any indexed array. One that never held one reads the subscripts, and reads
// them as the indexed array's own — expressions placing values, the name left
// indexed — rather than as keys. Measured 2026-11-02 from a script file under
// `env -i PATH=/usr/bin:/bin` on ksh93u+ 2012-08-01:
//
//	typeset -a e; e+=([3]=y)              typeset -a e=([3]=y)
//	typeset -a e; e+=([3]=y [5]=z)        typeset -a e=([3]=y [5]=z)
//	typeset -a e; e+=([1+1]=y)            typeset -a e=([2]=y)
//	typeset -a e; e+=([k]=y)              typeset -a e=(y)
//	typeset -a e=(); e+=([3]=y)           typeset -a e=([3]=y)
//	typeset -a e; e+=([3]=y); e+=([5]=z)  typeset -a e=([3]=y [4]='[5]=z')
//	e=(7); unset 'e[0]'; e+=([3]=y)       typeset -a e=([1]='[3]=y')
//	typeset -a e; e+=(x [3]=y)            typeset -a e=(x '[3]=y')
//
// So the key is the array's history and not its count: the seventh row's
// `${#e[@]}` is 0 too, and it keeps the text, because an array that has held
// an element and lost it is the third state attrHeldAnElement records. The
// sixth row is the same rule a second time, and the last is the grammar half
// above, which no store rule reaches (#7323).
func (r *Runner) literalReadsSubscripts(name string, elems []*syntax.ArrayElem, appendTo bool) bool {
	if !r.lang().ArrayLiteralShapeFollowsTheFirstElement {
		return true
	}
	if !r.literalShapeReadsSubscripts(elems) {
		return false
	}
	if !appendTo {
		return true
	}
	// arrayToAppendTo rather than the store, for the reason the append
	// itself reads it that way: a *produced* array is holding elements too,
	// and they are as much in the way of a keyed reading as stored ones.
	old, indexed := r.arrayToAppendTo(name)
	return !indexed || old.Len() == 0 && !r.attrHas(name, attrHeldAnElement)
}

// literalShapeReadsSubscripts is the grammar half of the question above, and
// the whole of it for every literal that is not an append.
//
// Its own function because three other seams read a literal — a declared
// keyed name, an element given a literal of its own, and the nested literal
// that splices — and the shape rule reaches all four. Measured on ksh93u+
// 2012-08-01: `a[1]=(p [2]=z)` is `typeset -a a=([1]=(p '[2]=z') )`, a word
// list inside the element, and `a[1]=([2]=z p)` is the same syntax error the
// whole-array spelling gives. What those three do *not* share is the store
// half, which is about what an append may turn an indexed array into.
func (r *Runner) literalShapeReadsSubscripts(elems []*syntax.ArrayElem) bool {
	if !r.lang().ArrayLiteralShapeFollowsTheFirstElement {
		return true
	}
	// A nested literal is not a subscripted element, and the dialect that
	// asks this question has no nested literals to meet.
	return len(elems) > 0 && elems[0].Word != nil && syntax.SubscriptedElement(elems[0].Word)
}

// assignArrayLiteral is `a=(…)` and `a+=(…)` on a name with no associative
// attribute.
//
// A subscripted element places its value where it says rather than becoming
// one, which is the ordinary way to build a sparse array: `a=([2]=c [0]=a)`
// is two elements, at 0 and 2, with nothing between them. It used to keep the
// text — `${a[0]}` answered the six characters `[2]=c` — and nothing reported
// it, so the array looked populated and was not.
// A literal whose *subscript* the shell refuses stores the elements placed
// before it, and starts the name over first where the literal is not an
// append. That is a **stream** where the rest of this path is all-or-nothing,
// and the difference is deliberate: Runner.failedHeading names three ways a
// heading can fail, and only one of them is the element's own.
//
// Measured 2026-09-23, one statement per line because the refusal ends the
// rest of a list, on bash 5.3.20, bash 5.3.15 and bash 3.2.57 — which agree
// on every row:
//
//	unset v; v=( [1+]=x )                     declare -a v=()
//	v=(a b); v=( [1+]=x )                     declare -a v=()
//	w=scalar; w=( [1+]=x )                     declare -a w=()
//	x=(a b); x=( [0]=z [1+]=bad [2]=q )        declare -a x=([0]="z")
//	unset u; u+=( [1+]=x )                     declare -a u=()
//	y=(a b); y+=( [1+]=bad )                   declare -a y=([0]="a" [1]="b")
//
// A subscript that evaluates and comes to no place the array has — a position
// before the first, or nothing where that is refused — is refused where it
// would go and streams the same way: `b=(7); b=(1 [-5]=x 3)` is `([0]="1")`
// and `a=([$(true)]=x)` is `declare -a a=()` (#6852). Both are asked of the
// dialect once the refusal is made, because one column places all or nothing
// — see Semantics.RefusedPlacementKeepsWhatTheLiteralPlaced.
//
// The `x=` row is what says it is a stream and not simply a clear: the
// element before the refusal survives. And one more row says the clear does
// **not** come before the words are expanded, which is what keeps the
// ordinary spelling working: `v=(a b); v=( "${v[@]}" c )` is `(a b c)` in
// every column, here included. So the order is words first, then the name
// started over, then placement one element at a time, stopping at the first
// refusal.
//
// # Why this narrows #1568's guard rather than removing it
//
// The early return this replaces is #1568's fix — Runner.failedHeading's own
// comment records the defect as "the assignment was made from" a list the
// shell had refused. That guard is intact for the two causes it was written
// for. A heading can fail because an **axis nothing answered** refused it, and
// because an expansion raised a **fatal error of its own** that unwound; in
// both of those the elements are not evidence about anything and nothing is
// stored, exactly as before. What is separated out is the third: a subscript
// that would not evaluate, which Runner.badSubscript has recorded as its own
// cause since #3502 precisely because the give-up it leads to differs. The
// flag is read rather than re-derived, so there is one answer to "was it the
// subscript" and not two.
//
// startOver is what re-creating the name takes off it, where the dialect
// re-creates it — nil where it does not. It runs once the words have
// expanded and before anything is placed, so the words still see the name as
// it was and a literal that fails takes nothing off it. Measured 2026-11-01
// from a file on ksh93u+ 2012-08-01 and zsh 5.9.2 under -f, the two columns
// that re-create: `typeset -i b=5; b=(1 $((1/0)) 3)` leaves `typeset -i b=5`
// in both, as do `-x`, `-l`, `-u`, `-F`, `-R`, `-L` and `-Z`, and a valueless
// `typeset -i b` stays `typeset -i b` in ksh93 — where taking the letters
// first had left the value without them and the valueless name gone (#7317).
// The words see the letters too: `export b=s; b=("$(printenv b)")` stores
// `s` in both.
func (r *Runner) assignArrayLiteral(name string, elems []*syntax.ArrayElem, appendTo bool, startOver func()) {
	if !r.scopeWarningsAreOff() {
		// The array half of the two opt-in scope lints, and it is here rather
		// than at the store because the store is shared with every element
		// write and with the scalar view it keeps in step. Before the
		// elements are read, so the question is about the state the
		// assignment found. See interp/scopewarnings.go.
		r.warnAboutTheScope(r.throughNameref(name), scopeWarningArray)
	}
	readsSubscripts := r.literalReadsSubscripts(name, elems, appendTo)
	parsed, ok := r.literalElems(elems, readsSubscripts, r.bareLiteralElementIsOneValue(name, elems, false))
	if !ok {
		// The elements were not read, so there is nothing to store and the
		// name keeps whatever it was holding — except in the column that
		// builds a subscripted literal as it goes. Before
		// literalSubscriptIsAKey, because a half-expanded list is not
		// evidence about the shape either.
		r.keepWhatAFailedLiteralStored(name, elems, parsed, failedLiteral{appendTo: appendTo})
		return
	}
	// The slots the name held, which outlive the literal. See
	// slotsOutliveTheLiteral.
	before, _ := r.arraysLookup(name)
	if startOver != nil {
		startOver()
	}
	if r.literalSubscriptIsAKey(name, parsed, appendTo && readsSubscripts) {
		// The subscript is text rather than an expression, and a literal
		// written with one declares a keyed array — one concept with two
		// consequences, so the elements go where a declared name's would.
		if appendTo {
			r.keyedLiteralOverAScalar(name)
		}
		r.markAssoc(name)
		// Not the subscripted reading: this is the *indexed* name's route, and a
		// literal reaches the keyed branch of it by every element carrying a
		// head — which is what made the subscript a key. So there is no bare
		// element here for Semantics.MixedTableLiteral to be about, and the axis
		// is deliberately not asked on a path none of its rows reach.
		r.assignAssocElems(name, parsed, appendTo, false)
		return
	}

	a := NewArray(literalLen(parsed))
	next := 0
	if appendTo {
		// arrayForWrite rather than the store, so an append to a *produced*
		// array goes after the elements the producer reports rather than
		// after nothing: `set -- a b c; argv+=(d)` leaves four parameters.
		switch old, haveOld := r.arrayToAppendTo(name); {
		case haveOld:
			a = old
			if r.sem().RefusedPlacementKeepsWhatTheLiteralPlaced != Yes && placesBySubscript(parsed) {
				// The placement goes into the stored array, so a refusal
				// partway would leave the elements before it in place — in
				// the column where a refused literal places nothing. A copy
				// only where an element names its place, since that is the
				// only element that can be refused there.
				a = old.clone()
			}
			// After the highest subscript rather than after the count:
			// appending to `a[0]=x a[5]=y` puts the next element at 6, which
			// is where the end is.
			next = old.pastTheEnd()
			// Not where the array holds slots, whose end is past the
			// highest of them already: measured, `typeset -a a; : ${a[3]=x};
			// a+=(z)` is `([4]=z)` in ksh93u+ (#7852).
			if old.Len() == 0 && old.slotCount() == 0 && r.attrHas(name, attrHeldAnElement) &&
				r.sem().AppendToAnEmptiedArrayStartsPastTheFirstPosition == Yes {
				// An array that held an element and lost every one of them
				// still has its first position taken, in the column that
				// lists it as `([0]=)`: the append starts at the second
				// however many elements went and wherever they stood (#7393).
				// Read rather than asked, since an unanswered vector reaches
				// this on the common path of every list a script empties and
				// refills, and the first position is what the other columns
				// and a core with no shell chosen both answer.
				next = 1
			}
			if len(parsed) > 0 && !parsed[0].subscripted && placesBySubscript(parsed) &&
				r.ask(r.sem().AppendingSubscriptedLiteralStoresFromTheFirstPosition,
					"an appending literal with a subscripted element storing from the first position") {
				// Unless the literal names a place for any of its elements,
				// in the column that reads such a literal as a run of element
				// stores into the array: the bare elements in front of the
				// first subscripted one then start at the first position.
				// Asked only where a bare element leads, since a literal that
				// opens with a subscript places the same either way (#7079).
				next = 0
			}
		default:
			a, next = r.appendedOverAScalar(name)
		}
	}
	outerRefused := r.literalPlacementRefused
	r.literalPlacementRefused = false
	built, ok := r.literalInto(name, a, next, parsed, true)
	refused := r.badSubscript || r.literalPlacementRefused
	r.literalPlacementRefused = outerRefused
	if !ok {
		if !refused {
			return
		}
		if !r.ask(r.sem().RefusedPlacementKeepsWhatTheLiteralPlaced,
			"an array literal whose element was refused keeping what it had placed") {
			// Nothing placed, and the name an array all the same: one that
			// held one keeps it and any other is left an empty one.
			if _, isArray := r.arrayToAppendTo(name); !isArray && !r.unspecified {
				r.storeArray(name, NewArray(0))
			}
			return
		}
	}
	// A refused *subscript* stores what was placed before it, which is the
	// one of failedHeading's three causes that streams — in the columns that
	// stream, which is a question asked only once a placement has been
	// refused. See the note at the head of this function.
	if !appendTo && nestingRetypesTheLiteral(parsed) && !r.declarationLineSaysIndexed() {
		r.storeRetypedNestedLiteral(name, built)
		return
	}
	if !appendTo {
		slotsOutliveTheLiteral(before, built)
	}
	r.storeArray(name, built)
}

// placesBySubscript reports whether any of a literal's elements names the
// place it goes.
func placesBySubscript(parsed []literalElem) bool {
	for _, e := range parsed {
		if e.subscripted {
			return true
		}
	}
	return false
}

// literalLen is how many positions the bare elements of a literal fill, which
// is the room an array built from it wants up front: a literal built from a
// long expansion otherwise grows its store a doubling at a time (#6362). A
// subscripted element is not counted, since where it lands is not known
// until its subscript is read; the count is a capacity, never a length.
func literalLen(parsed []literalElem) int {
	n := 0
	for _, e := range parsed {
		switch {
		case e.subscripted:
		case e.members != nil || e.nested != nil:
			n++
		default:
			n += len(e.fields)
		}
	}
	return n
}

// nestingRetypesTheLiteral reports whether a literal holding an element that
// is a literal of its own leaves a **keyed table** rather than an indexed
// array.
//
// Measured on ksh93u+ 2012-08-01, 2026-09-19, a script file under
// `env -i PATH=/usr/bin:/bin LC_ALL=C` with stdin on /dev/null:
//
//	a=( (1 2) (3 4) )      typeset -a a=((1 2) (3 4) )
//	a=( (1 2) x (3 4) )    typeset -a a=((1 2) x (3 4) )
//	a=( (1 2) x y )        typeset -a a=((1 2) x y)
//	a=( x (1 2) )          typeset -A a=([0]=x [1]=(1 2) )
//	a=( x y (1 2) )        typeset -A a=([0]=x [1]=y [2]=(1 2) )
//	a=( "" (1 2) )         typeset -A a=([0]='' [1]=(1 2) )
//	a=( x y )              typeset -a a=(x y)
//
// So it is the **first** element that decides, and nothing else: a literal
// whose first element is a literal of its own stays indexed however many
// plain elements follow it, and one whose first element is plain becomes a
// table as soon as any element nests. The last row is the control that keeps
// it about nesting rather than about the elements.
//
// The keys are the positions written out, so nothing a script reads moves —
// `${#a[@]}`, `${!a[@]}`, `${a[@]}` and `${a[1][0]}` answer the same either
// way. What changes is the attribute a listing shows and what a later
// non-numeric subscript may do: `a=( x (1 2) y ); a[zz]=Q` puts a key in
// there, where an indexed array would refuse it.
//
// No axis: only the dialect with nested literals can reach this at all.
func nestingRetypesTheLiteral(parsed []literalElem) bool {
	if len(parsed) == 0 || elementIsAValueOfItsOwn(parsed[0]) {
		return false
	}
	for _, e := range parsed {
		if elementIsAValueOfItsOwn(e) {
			return true
		}
	}
	return false
}

// elementIsAValueOfItsOwn reports whether an element was written as its own
// pair of parentheses, whichever of the two constructs they held.
//
// The rule above counts both, measured in the same run: `a=( x (p=1 q=2) )`
// is `typeset -A a=([0]=x [1]=(p=1;q=2))` on ksh93u+ 2012-08-01 exactly as
// `a=( x (1 2) )` is `typeset -A a=([0]=x [1]=(1 2) )`, and
// `a=( (p=1) (q=2) )` stays `typeset -a` exactly as `a=( (1 2) (3 4) )` does.
// So what retypes the literal is the parentheses and not what they were
// found to hold (#3864).
func elementIsAValueOfItsOwn(e literalElem) bool {
	return e.nested != nil || e.members != nil
}

// storeRetypedNestedLiteral stores what the rule above decided: the same
// elements, under their positions written out as keys.
func (r *Runner) storeRetypedNestedLiteral(name string, a Array) {
	r.markAssoc(name)
	table := make(AssocArray, a.Len())
	for _, i := range a.subscripts() {
		table[strconv.Itoa(i)] = a.Get(i)
	}
	r.ownAssocs()
	r.assocsPut(name, table)
	r.markCompoundForAllexport(name)
	r.sweepElementCompounds(name)
	// Written to, so the name leaves the declared-only set and its scalar
	// view comes back — the same two notes every keyed write makes, and for
	// the same reasons. See setAssocElem.
	r.compoundWasAssigned(name)
	r.nameIsBack(name)
}

// appendedOverAScalar is what `name+=(…)` starts from where the name is not
// holding an array: the value it *is* holding becomes the first element, and
// the literal's words go after it.
//
// Core rather than an axis, and it is one of the few places the whole panel
// agrees on something this implementation was getting wrong. Measured
// 2026-09-08 with `a=1; a+=(2); typeset -p a`:
//
//	bash 5.3.15          declare -a a=([0]="1" [1]="2")
//	bash 5.3.15 as sh    declare -a a=([0]="1" [1]="2")
//	bash 3.2.57          declare -a a=([0]="1" [1]="2")
//	ksh93                typeset -a a=(1 2)
//	zsh 5.9.2            typeset -a a=( 1 2 )
//
// dash has no arrays at all and reports the parenthesis as a syntax error,
// which is the absence rather than a sixth answer. We built the array from
// the literal's words alone and answered `2`, at status 0 with a plausible
// array standing where the script's own value had been.
//
// The value lands at the *base* — the first element, whichever number that
// dialect calls it — which is what the store's positions already mean and
// what the panel says: `a=1; a+=(2); echo "[${a[0]}][${a[1]}]"` is `[1][2]`
// in bash and ksh93 and `[][1]` in zsh, and `${a[1]}` is `2` in the first
// two and `1` in the third. One rule, two spellings of it, and nothing here
// has to ask which.
//
// An empty scalar counts as a value and an unset name does not, which is the
// distinction the store already draws for us: `a=; a+=(2)` is two elements
// with an empty one in front, `unset a; a+=(2)` is the one element. The
// inherited environment counts too — `a=1 sh -c 'a+=(2)'` is `1 2` in every
// column — so the question asked is what the name *reads back as*, which is
// getVar, and not what this runner happens to have stored.
//
// Deliberately not at storeArray and not on assignForm. #1390 is the converse
// fault — a scalar written over an array leaving the array standing — and its
// fix belongs on the caller's intent, because the callers of the scalar store
// genuinely differ about whether they mean to replace the name. Here they do
// not: every route to an array-literal append wants the value kept, and what
// is being decided is what the *operator* means over a scalar. Putting this
// at the store would also promote the whole-array form `a=(2)`, which
// replaces and is already right. The two issues are converse faults on one
// pair of stores and they take their fixes at different layers.
//
// `set -A name value` is not this, though it also writes an array over a
// scalar: measured, `a=1; set -A a Q` and `a=1; set +A a Q` are both `(Q)` in
// ksh93 and zsh, the two shells with the letter. The promotion belongs to the
// append operator and not to "an array store finding a scalar", which is why
// this is a helper called from one place rather than a rule inside
// storeArray. See setArrayOperands.
// getVar rather than the two tables under it, and that choice is deliberate
// beyond the environment: a *produced* parameter is holding a value too, and
// bash promotes it — `RANDOM+=(2)` lists as `declare -ai RANDOM=([0]="19721"
// [1]="2")`, two elements. No corpus row records it, because the value is a
// new random number every run and there is nothing stable to record; a
// mutation run reading `Vars` plus `inheritedValue` instead therefore survives
// every test in the package, and it is left surviving rather than pinned with
// a test that would have to know what the generator said. Everything else that
// mutant changes is already covered: `unset` reaches the environment through
// inheritedEnv, so the two spellings agree there.
func (r *Runner) appendedOverAScalar(name string) (Array, int) {
	if r.isCompoundVariable(name) {
		// ksh93's fourth kind is holding a value and it is not one an
		// element write builds on: the base is occupied — `${#c[@]}` is 1 —
		// but nothing lands there. `c=(a=1); c+=(x y)` is
		// `typeset -a c=([1]=x [2]=y)` with element 0 absent, and
		// `c=(a=1); c[1]=z` is `typeset -a c=([1]=z)` rather than the tree's
		// rendering in front of it. The one place both routes pass through,
		// so the transition is stated once — see compoundVariableSubscripted
		// for what the members do and why the call belongs here.
		r.compoundVariableSubscripted(name)
		return NewArray(0), 1
	}
	v, held := r.getVar(name)
	if !held {
		return NewArray(0), 0
	}
	return ArrayOf(Scalar(v)), 1
}

// keyedLiteralOverAScalar is appendedOverAScalar's question asked on the other
// route out of assignArrayLiteral: `a+=([1]=Z)` rather than `a+=(2)`.
//
// One operator over one scalar, and the only thing that sends the two
// spellings down different paths is whether the literal's first element
// carries a subscript — so the value the name was holding has to survive both.
// It did not: the keyed path went straight to markAssoc, which builds an empty
// table, and the scalar went with it at status 0 (#2785). Measured 2026-09-14
// on ksh93u+ 2012-08-01, the only dialect whose literal subscripts are keys:
//
//	a=one; a+=([1]=Z); typeset -p a    typeset -A a=([0]=one [1]=Z)
//	a=one; a+=([k]=Z); typeset -p a    typeset -A a=([0]=one [k]=Z)
//	a=one; a+=(2);     typeset -p a    typeset -a a=(one 2)
//	unset a; a+=([1]=Z)                typeset -A a=([1]=Z)
//	a=;      a+=([1]=Z)                typeset -A a=([0]='' [1]=Z)
//
// So an empty scalar counts as a value and an unset name does not, which is
// the distinction getVar already draws and the reason this asks it rather than
// reading Runner.Vars — see appendedOverAScalar for the environment half of
// the same argument.
//
// The base is spelled `0` because a table has no positions: it is a key like
// any other, and it is the same key the *declared* route writes — `a=one;
// typeset -A a` is `typeset -A a=([0]=one)` in both promoting columns. That is
// why this reads ScalarUnderATableDeclaration rather than inventing an axis
// beside it. The append declares the table, and what a table declaration does
// to a scalar already has an answer; a second axis would be the same fact
// written down twice, free to drift. Only ksh93 reaches this route today —
// ArrayLiteralSubscriptIsAKey is no in bash and zsh — and its answer to that
// axis is the promoting one, which is what the rows above show.
//
// The compound variable is **not** this, and is deliberately left alone.
// `a=(b=1); a+=([1]=Z)` is `typeset -A a=([0]=() [1]=Z)` there — an *emptied
// compound* standing at the base, whose `${a[0]}` reads back as the two lines
// `(` and `)` — which is a value kind this engine's tables have no way to
// hold. Recorded rather than modeled, as the same shape is on the indexed
// route in appendedOverAScalar.
func (r *Runner) keyedLiteralOverAScalar(name string) {
	if r.sem().ScalarUnderATableDeclaration != ScalarUnderACompoundBecomesTheFirstElement {
		return
	}
	if r.isCompoundVariable(name) {
		return
	}
	if _, ok := r.arrayToAppendTo(name); ok {
		// Appending to an array, not over a scalar. The indexed store is
		// asked through arrayToAppendTo rather than Runner.Arrays so a
		// *produced* array counts as one here exactly as it does there.
		return
	}
	if r.assocDeclared(name) {
		// The name is already a table, so there is no scalar under it: the
		// literal's elements join the ones it holds.
		return
	}
	v, held := r.getVar(name)
	if !held {
		return
	}
	r.markAssoc(name)
	r.setAssocElem(name, "0", v)
}

// literalInto places a literal's elements into an array, starting at next.
//
// Taken out of assignArrayLiteral because a second construct builds the same
// value: `a[i]=(p q)` is that literal, spliced in where the subscript points,
// and it has to expand and place exactly as the whole-array spelling does —
// `a[2]=([3]=p)` fills three positions in the shell that has it, the same
// three `a=([3]=p)` fills. Folded rather than written twice, so a rule about
// what a literal *is* cannot come to differ between the two spellings.
//
// The second result is false where the placement was refused, in which case
// the script has already been ended and nothing should be stored.
func (r *Runner) literalInto(name string, a Array, next int, parsed []literalElem, folds bool) (Array, bool) {
	// The positions this literal writes, which are not always every position
	// the array ends up with: an *appending* literal is handed the elements
	// the name is already holding and adds to them. The name's folding
	// attributes reach what a write introduces and leave the rest alone —
	// measured 2026-09-20, `b=(p q r); typeset -i b; b+=(7)` is `p q r 7` in
	// bash 5.3.20 and was `0 0 0 7` here, because the fold used to be taken
	// at the store over whatever array it was handed (#3888). See the loop
	// at the end, and elementValueFolded, which is the same question the
	// one-element spelling asks.
	//
	// **folds is false where the literal is not a write to this name.** A
	// nested literal and a splice's word list are built through here too,
	// and a nested literal's words are measurably not values the name's
	// attribute reaches: `typeset -i a; a[1]=(5+5)` is
	// `typeset -a -i a=([1]=(5+5) )` on ksh93u+, unevaluated, where the same
	// attribute *arriving* over it folds to `([1]=(10) )`. The splice hands
	// its words back to a store that asks for itself.
	// Recorded only where a fold could change something: on a name with no
	// folding attribute the loop at the end leaves every value as it found
	// it, and a map entry per element was most of what a long literal
	// allocated — `x=("${(@kv)h}")` over 30,000 pairs spent a sixth of its
	// time growing this map and nothing ever read it (#6362).
	folds = folds && r.foldsElements(name)
	var wrote map[int]bool
	if folds {
		wrote = map[int]bool{}
	}
	mark := func(pos int) {
		if folds {
			wrote[pos] = true
		}
	}
	// Each placement is traced as it lands, for a literal operand holding a
	// compound element; see interp/compoundelementinturn.go.
	for i, e := range parsed {
		if e.members != nil && !e.subscripted {
			// A compound variable's body standing where an element goes, at
			// the next position going. The body is run only now, because the
			// members hang under the element's own subscripted spelling and
			// this is where the subscript is settled.
			value, ok := r.literalElementCompound(name, itoa(next), e.members)
			if !ok {
				return nil, false
			}
			a.Set(next, value)
			mark(next)
			r.traceElementPlacedAtItsTurn(name, parsed, &parsed[i], next, a)
			next++
			continue
		}
		if e.nested != nil {
			// A literal of its own becomes **one** element holding what it
			// built, wherever the next position is. Not spliced: that is the
			// whole of what makes `a=( (1 2) (3 4) )` two elements rather
			// than four, and `${a[1][0]}` reach the `3`.
			a.Set(next, *e.nested)
			mark(next)
			r.traceElementPlacedAtItsTurn(name, parsed, &parsed[i], next, a)
			next++
			continue
		}
		if !e.subscripted {
			for _, f := range e.fields {
				a.Set(next, Scalar(f))
				mark(next)
				r.traceElementPlacedAtItsTurn(name, parsed, &parsed[i], next, a)
				next++
			}
			continue
		}
		if e.members != nil {
			// A subscripted head whose value is a compound body — `a=([1]=(p=1
			// q=2))` — placed where the subscript says. The same arithmetic
			// the nested-array spelling below reads, so the two readings of
			// one syntax cannot disagree about which element is meant.
			pos, ok := r.literalElemPos(name, a, e, "")
			if !ok {
				return a, false
			}
			value, ok := r.literalElementCompound(name, itoa(pos), e.members)
			if !ok {
				return nil, false
			}
			a.Set(pos, value)
			mark(pos)
			r.traceElementPlacedAtItsTurn(name, parsed, &parsed[i], pos, a)
			if pos >= next {
				next = pos + 1
			}
			continue
		}
		if e.nested != nil {
			// A subscripted head whose value is a literal, placed where the
			// subscript says. Read below by the same arithmetic every other
			// subscripted element uses.
			pos, ok := r.literalElemPos(name, a, e, "")
			if !ok {
				return a, false
			}
			a.Set(pos, nestedAppended(a.Get(pos), *e.nested, e.appendValue))
			mark(pos)
			r.traceElementPlacedAtItsTurn(name, parsed, &parsed[i], pos, a)
			if pos >= next {
				next = pos + 1
			}
			continue
		}
		pos, ok := r.literalElemPos(name, a, e, e.value)
		if !ok {
			return a, false
		}
		value := e.value
		if e.appendValue {
			// `a=(p q r); a+=( [1]+=Z )` joins the element rather than
			// replacing it, and through appendedValue rather than with `+`
			// because the name's attribute decides which join this is —
			// `typeset -ia n=(1 2 3); n+=( [1]+=5 )` is 7 and not 25, the
			// same answer `n[1]+=5` gives on its own line.
			//
			// The value joined is the one this literal has put there, which
			// for `a=(…)` is whatever the literal itself wrote — the array
			// started empty — and for `a+=(…)` is the element that was
			// already standing. Unanimous in the panel's indexed arrays, and
			// not the question KeyedLiteralAppendJoinsTheReplacedValue asks:
			// see keyedLiteralAppend, where one column reads the replaced
			// table instead.
			v, ok := r.appendedValue(name, a.Get(pos).scalar(), value)
			if !ok {
				return nil, false
			}
			value = v
		}
		a.Set(pos, Scalar(value))
		mark(pos)
		r.traceElementPlacedAtItsTurn(name, parsed, &parsed[i], pos, a)
		// A bare element after a subscripted one continues from there rather
		// than from where the count had reached: `a=(x [3]=y z)` puts z at 4.
		// Measured in both shells that accept the mixture, and it follows the
		// *written* subscript through the base, so the same literal fills the
		// same positions whichever number the first element answers to.
		next = pos + 1
	}
	// And what the name's attributes make of each value this literal put
	// there. Here rather than at the store, which is handed the elements the
	// name was already holding as well: a fold taken there re-read them, so
	// one appended word zeroed an array of text under `typeset -i` (#3888).
	//
	// A nested array is passed over for the reason compoundElemsFolded gives:
	// a literal's words are not the name's values on a *write*, measured
	// `typeset -i a; a[1]=(5+5)` keeping `5+5` on ksh93u+ where the same
	// attribute *arriving* over it folds.
	if !folds {
		return a, true
	}
	for pos := range wrote {
		if a.Get(pos).Nested != nil || a.Get(pos).Kind == ElementHoldsACompound {
			continue
		}
		v, ok := r.elementValueFolded(name, a.Get(pos).scalar())
		if !ok {
			// The evaluation failed and has said so, or the axis went
			// unanswered. Either way nothing is stored.
			return nil, false
		}
		a.Set(pos, Scalar(v))
	}
	return a, true
}

// literalSubscriptIsAKey asks whether a subscript inside a literal is the text
// between the brackets or an expression to evaluate.
//
// A subscript spelled as a plain decimal numeral evaluates to itself, so
// `a=([2]=c)` fills slot 2 under either reading — but only the *slot* is the
// same, and that is as far as the old shortcut here was right. It skipped the
// axis entirely for a decimal subscript, which cost the shells that answer
// yes the one thing the answer decides: what kind of array the literal
// *creates*. Measured 2026-09-12 against ksh93u+ 2012-08-01, where the
// letter and the keys move together:
//
//	a=([5]=q)        typeset -A a=([5]=q)        ${a[05]} empty, ${a[5]} is q
//	a=([05]=q)       typeset -A a=([05]=q)       ${a[05]} is q, ${a[5]} empty
//	a=([0]=x [1]=y)  typeset -A a=([0]=x [1]=y)  ${a[01]} empty
//	a[5]=q           typeset -a a=([5]=q)        ${a[05]} is q
//
// — so the literal is what builds the association, not the gap in it. #1659
// was filed reading the first row as a *listing* rule about sparseness, and
// it is neither: the third row is dense and still `-A`, the fourth is sparse
// and still `-a`, and a rule keyed on the gap prints the wrong letter for
// both. The subscript being a key is the whole of it, and the letter follows
// from having keys rather than the other way round.
//
// So an answered axis decides every subscripted literal, decimal or not, and
// only an *unanswered* one still leans on the shortcut: a core that has
// chosen no shell keeps `a=([2]=c)` usable rather than diagnosing it, and
// complains where the two readings visibly part — `[1+1]`, `[i]`, `[k]`.
//
// appendRead is whether the literal is `+=` and literalReadsSubscripts read its
// subscripts: one that did so over an indexed array leaves the array indexed.
func (r *Runner) literalSubscriptIsAKey(name string, parsed []literalElem, appendRead bool) bool {
	answer := r.sem().ArrayLiteralSubscriptIsAKey
	if r.indexedLetterHere[name] {
		// `typeset -a a=([5]=q)` — the indexed letter on the same command as
		// the literal, which is the one route that puts the subscript back to
		// being an expression. Not the attribute: a *replacing* literal over
		// an already-indexed name still reads the subscripts as keys.
		return false
	}
	if appendRead && r.lang().ArrayLiteralShapeFollowsTheFirstElement &&
		len(parsed) > 0 && !elementIsAValueOfItsOwn(parsed[0]) {
		// The other route, and the append's own: `typeset -a e; e+=([1+1]=y)`
		// is `typeset -a e=([2]=y)`, in the column whose literal shape gives
		// an indexed array's subscripts up — where an append that read them
		// has found the array holding none (#7323). The first element decides
		// here as it does for nesting: one that is a literal of its own still
		// builds a table, so `typeset -a e; e+=([3]=(p q) [4]=y)` is
		// `typeset -A` and `e+=([3]=y [4]=(p q))` is `typeset -a`. Measured
		// 2026-11-02 on ksh93u+ 2012-08-01.
		if _, indexed := r.arrayToAppendTo(name); indexed {
			return false
		}
	}
	return r.literalSubscriptsAreKeys(answer, parsed)
}

// literalSubscriptsAreKeys is literalSubscriptIsAKey's question asked of the
// literal alone, with nothing about a name to change the answer: the reading a
// literal standing in one element's place takes too. See
// interp/nestedtable.go (#6778).
func (r *Runner) literalSubscriptsAreKeys(answer Answer, parsed []literalElem) bool {
	for _, e := range parsed {
		if !e.subscripted {
			continue
		}
		if answer == Unspecified && isDecimalSubscript(e.sub) {
			continue
		}
		return r.ask(answer,
			"a subscript inside an array literal being a key rather than an expression")
	}
	return false
}

// isDecimalSubscript reports whether the text is a plain decimal integer, and
// so means the same thing read either way.
func isDecimalSubscript(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

// arrayToAppendTo is what `name+=(…)` adds to, and whether the name holds an
// array at all. A produced array counts as one — its elements are what an
// append goes after, exactly as a stored array's are.
func (r *Runner) arrayToAppendTo(name string) (Array, bool) {
	if a, stored := r.arraysLookup(name); stored {
		return a, true
	}
	if _, produced := r.arrayProducersLookup(name); produced {
		return r.arrayForWrite(name), true
	}
	return nil, false
}

// expandLiteralElement is expandWordEscaped for one bare element of an array
// literal, in the position that is not an assignment's value however the
// element is shaped. See interp/equalscontextposition.go. The pathname stage
// is the literal's, once every element is expanded: see matchLiteralElements.
func (r *Runner) expandLiteralElement(w *syntax.Word) []string {
	defer r.outsideTheEqualsContextWord()()
	return r.expandWordEscaped(w)
}

// keepEmptyBareElements gives each bare element at the given positions of out
// that expanded to no word at all one empty word instead, in a literal that
// places by subscript and in the column that keeps it there — see
// Semantics.EmptyBareElementOfASubscriptedLiteralTakesAPosition (#7321).
//
// Before the pathname stage, which is what still removes a pattern that
// matched nothing under `nullglob`: the element came to its word, and the
// match took it away afterwards. Asked only of a literal holding both shapes
// and an element that came to nothing, which is the one literal the two
// readings place differently.
func (r *Runner) keepEmptyBareElements(out []literalElem, waiting []int) {
	if len(waiting) == 0 || !placesBySubscript(out) {
		return
	}
	for _, at := range waiting {
		if len(out[at].fields) != 0 {
			continue
		}
		if !r.ask(r.sem().EmptyBareElementOfASubscriptedLiteralTakesAPosition,
			"an empty bare element of a subscripted array literal taking a position") {
			return
		}
		out[at].fields = []string{""}
	}
}

// matchLiteralElements runs the pathname stage over a literal's bare elements,
// the ones at the given positions of out, in order. One stage over one list,
// the same way a command's words are matched. See interp/pathnamestage.go
// (#6768).
func (r *Runner) matchLiteralElements(out []literalElem, waiting []int) {
	for _, at := range waiting {
		el := &out[at]
		// Each element is a run of its own, so the stage's loop is written
		// out here rather than through a list that would have to be built
		// for it: a literal is on the path a highlighter rebuilds on every
		// keystroke, and an allocation per element was measured there
		// (see dialect/zsh's TestALiteralDoesNotPrintItsElements).
		el.fields = r.globFieldsUnlessSuppressed(el.fields, r.pathnameStageStopped())
	}
}
