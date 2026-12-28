// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// fillAfterTheRead is everything a `read` does once the segment is in hand:
// the status the end it reached reports, the names judged in the order they
// are filled, and the filling — whole, counted, exact, into an array or split
// across the names. It returns the builtin's status.
//
// A `read` that fails still assigns. All four shells clear the variables at
// end of input rather than leaving what was there, and the reason is the loop
// everyone writes: `while read -r l` leaves `l` behind, and a stale value
// after the loop reads as the last line rather than as nothing. Assigning
// happens before the status is decided, not instead of it.
func (c *readCall) fillAfterTheRead() int {
	r := c.r
	if code, stop := c.statusAtTheEnd(); stop {
		return code
	}
	if len(c.args) == 0 && c.array == "" {
		// Three shells set REPLY; dash wants a variable name and says so.
		if r.ask(r.sem().ReadRequiresAVariableName, "a bare `read` with no variable") {
			r.diagf("%s\n", Wording(r.diag().ReadArgCount, "read: arg count"))
			return 2
		}
		if r.unspecified {
			return 2
		}
		c.args = []string{"REPLY"}
		// Not a name the script wrote, which one status rule turns on: see
		// Runner.readFrozenStatus.
		c.defaulted = true
	}
	// The names, judged in the order they are filled. The array goes first
	// because it is filled first: `read -a 1bad` in bash refuses and leaves
	// the array untouched, while ksh93's `read -A a 1bad` fills a and *then*
	// refuses the operand after it.
	if c.letterA {
		// Here rather than in a step of its own, because the wording it may
		// choose is put back when the builtin returns, and not before the
		// fill below has used it.
		if aimed, is := r.namerefTarget(c.array); is {
			if spoken := c.arraySpokenAs(aimed); spoken != "" {
				defer func(was string) { r.refusalSpokenAs = was }(r.refusalSpokenAs)
				r.refusalSpokenAs = spoken
			}
			c.array = aimed
		}
		if !isPlainName(c.array) {
			if r.unspecified {
				return 2
			}
			return r.badReadName(c.array)
		}
	}
	if c.named && !r.isReadName(c.array) {
		if r.unspecified {
			return 2
		}
		return r.badReadName(c.array)
	}
	if code, stop := c.judgeTheNames(); stop {
		return code
	}
	if c.keepsComplete {
		return r.readKeepingCompleteFields(
			c.args,
			c.fill,
			c.complete,
			c.status,
			c.echo,
			c.defaulted,
			&c.refused,
			c.badName,
			c.bad,
		)
	}
	if c.count >= 0 && (c.array != "" || len(c.args[:c.fill]) > 1 || !c.exact) {
		// Asked only where the answer could show: an array to fill, a second
		// name to split into, or a `-n` whose one name would be trimmed —
		// `read -n 4 x <<< "  pq"` keeps the blanks in ksh93u+. `-N` into one
		// name is whole either way. See
		// Semantics.ReadCountFillsTheFirstNameWhole.
		if r.ask(r.sem().ReadCountFillsTheFirstNameWhole,
			"a counted `read` filling its first name with everything it took") {
			return r.readCountedWhole(
				c.array,
				c.args[:c.fill],
				c.text,
				c.status,
				c.echo,
				c.defaulted,
				&c.refused,
				c.badName,
				c.bad,
			)
		}
		if r.unspecified {
			return 2
		}
	}
	if c.exact {
		return c.fillExactly()
	}
	return c.fillSplit()
}

// arraySpokenAs is the name a refusal of bash's `-a` array names when the
// array is a reference to aimed, or "" for the name the refusal would use
// anyway.
//
// The `-a` array's name is a **plain** name, where an ordinary operand may
// carry a subscript — `read B[1]` writes one element and is right. Judged on
// the letter rather than through an axis, for the reason above: the two
// spellings are two shells' and they answer this differently.
//
// Measured 2026-09-17 from script files under `env -i`:
//
//	read -a 'A[0]' <<< "x y"     bash 5.3.20  `A[0]': not a valid
//	                             identifier, 1, no A afterwards
//	read -A 'A[0]' <<< "x y"     ksh93u+      0, and A is (x y) — the
//	                             element dropped and the array filled
//	                             from its first element, which is
//	                             Runner.readArrayIntoAnIndexedElement
//
// Here the bash spelling answered 0 and made a parameter *called* `A[0]`
// holding the words, so `declare -p A` said the array the script meant was
// not found. `-A` keeps the subscript for its store to read.
//
// Through a reference first, if the name is one, so the judgement is on what
// the fill would reach: `declare -n e=XXX[0]; read -a e` is the same refusal
// in bash, and here it made `XXX[0]` the same way. That is the route mapfile
// already takes — see mapfileTarget and #3478, where this shape was closed
// for `mapfile`, `readarray` and `unset` and `read` was the writer left out. A
// reference aimed at a plain name fills the target and always did.
func (c *readCall) arraySpokenAs(aimed string) string {
	// Asked only of a target that will refuse, so an ordinary fill through a
	// reference reaches no axis.
	if !c.r.nameIsFrozen(aimed) {
		return ""
	}
	// The refusal a freeze on the target makes names the reference as
	// written, in the column that does: measured 2026-10-27 on bash 5.3.20,
	// `a=(1 2); readonly a; typeset -n r=a; read -a r` is `r: readonly
	// variable` where `read r` is `a: readonly variable`, and ksh93u+ names
	// `a` for both (#6887). Chosen before the name is resolved, since the
	// written one is gone after this.
	return c.r.containerWriteSpokenAs(c.array)
}

// statusAtTheEnd settles the status the end the read reached reports, and
// whether a read that ended short keeps only its complete fields. It reports
// the status to return where the builtin stops there.
func (c *readCall) statusAtTheEnd() (int, bool) {
	switch c.end {
	case endTimeout:
		if code, stop := c.statusAtTheDeadline(); stop {
			return code, true
		}
	case endEOF:
		if code, stop := c.statusAtTheEndOfInput(); stop {
			return code, true
		}
	}
	if c.buffered && c.named {
		// `read -z` into an **array** reports 1 whatever it read, which is
		// measured and is not the empty-stack answer wearing another shape:
		// with two entries pushed, `read -z -A arr` fills `arr` from the
		// newest and still answers 1, and the second entry is still there for
		// the next read — which also answers 1. Measured 2026-09-28 on zsh
		// 5.9.2, four rows, against `read -z l m` on the same stack answering
		// 0.
		//
		// So it is the letter and the array together rather than anything
		// about what was found, and it is written here rather than folded
		// into the switch above because `end` is not what decides it.
		c.status = 1
	}
	return 0, false
}

// statusAtTheDeadline is statusAtTheEnd for a read whose deadline passed.
func (c *readCall) statusAtTheDeadline() (int, bool) {
	r := c.r
	c.status = orDefault(r.diag().ReadTimeoutStatus, 1)
	// A deadline is not an end of input, and two of the three shells with the
	// letter treat it as no read at all: no name is touched, not even
	// cleared, so whatever the variable held survives. The third assigns the
	// short read — which looks like clearing only because the usual way to
	// reach a timeout is with nothing having arrived.
	if r.ask(r.sem().ReadTimeoutKeepsWhatArrived,
		"an expired `read -t` assigning what did arrive") {
		return 0, false
	}
	if r.unspecified {
		return 2, true
	}
	// Except, in one of them, the fields whose separator arrived. Asked only
	// where there is one ahead of the last name, which is the one place
	// keeping them and keeping nothing differ.
	if c.array != "" || c.exact || len(c.args) < 2 {
		return c.status, true
	}
	c.complete = r.readCompleteFields(c.text, c.lits)
	if r.unspecified {
		return 2, true
	}
	if len(c.complete) == 0 || !r.ask(r.sem().ReadEndedShortKeepsOnlyCompleteFields,
		"a `read` that ends short keeping only the fields whose separator arrived") {
		if r.unspecified {
			return 2, true
		}
		return c.status, true
	}
	c.keepsComplete = true
	return 0, false
}

// statusAtTheEndOfInput is statusAtTheEnd for a read that reached the end of
// its input, or was given up for a trapped signal.
func (c *readCall) statusAtTheEndOfInput() (int, bool) {
	r := c.r
	c.status = 1
	givenUp := false
	if sig := r.readAbandonedBy; sig != 0 {
		givenUp = true
		// Given up for a trapped signal rather than at the end of the input,
		// which one dialect reports as the signal: 256 plus its number. See
		// Semantics.ReadAbandonedReportsTheSignal.
		r.readAbandonedBy = 0
		if r.sem().ReadAbandonedReportsTheSignal == Yes {
			c.status = 256 + int(sig)
		}
		// And what it keeps, which is what arrived in two of the three
		// columns that give a read up and only its complete fields in the
		// third. Asked ahead of the counts below, which are about an input
		// that ended rather than a read that was given up, and only in a
		// dialect that gives a read up for a trapped signal: one that does not
		// gives a read up only for a death from outside, which the shell is
		// about to die of. See outsidedeath.go.
		if c.array == "" && !c.exact && r.sem().ReadIsAbandonedByATrappedSignal == Yes {
			if r.ask(r.sem().ReadEndedShortKeepsOnlyCompleteFields,
				"a `read` that ends short keeping only the fields whose separator arrived") {
				c.complete = r.readCompleteFields(c.text, c.lits)
				if r.unspecified {
					return 2, true
				}
				c.keepsComplete = true
				return 0, false
			}
			if r.unspecified {
				return 2, true
			}
		}
	}
	switch {
	case c.exact:
		return c.shortExactRead(givenUp)
	case c.count >= 0 && c.text != "":
		// A full count and a wholly empty input answer the same way
		// everywhere; only the partial fill asks.
		if r.ask(r.sem().ReadPartialCountSucceeds,
			"a short `read -n` counting as a success") {
			c.status = 0
		}
	}
	return 0, false
}

// shortExactRead is statusAtTheEndOfInput for a `-N` read that ended short;
// givenUp says a trapped signal ended it rather than the input.
func (c *readCall) shortExactRead(givenUp bool) (int, bool) {
	r := c.r
	// Given up for a trapped signal, what it took may be the next read's, in
	// the dialect that keeps it: `read -r -N 4 -u3 l` over `ab` with INT is
	// 258 there, l empty, and the next `read -u3` has `abcd` (#7177). Asked
	// only where a signal gave a `-N` read up having taken something.
	if givenUp && c.text != "" && c.coprocSource < 0 && !c.readsKeys && !c.buffered &&
		r.sem().ReadIsAbandonedByATrappedSignal == Yes {
		if r.ask(r.sem().ReadExactCountGivenUpKeepsWhatItTook,
			"a `read -N` a trapped signal gave up keeping what it took for the next read") {
			r.keepRead(c.readFd, c.stream, c.text+c.left)
		}
		if r.unspecified {
			return 2, true
		}
	}
	// Short at the end of the input, what it took may be given back, in the
	// dialect that does: a regular file moves back to where the read began,
	// and any other stream keeps the bytes on the number for its next read
	// (#7220). See Runner.giveBackAShortExactRead.
	if !givenUp && c.text != "" && c.coprocSource < 0 && !c.readsKeys && !c.buffered {
		r.giveBackAShortExactRead(c.in, c.readFd, c.stream, c.text, c.left)
		if r.unspecified {
			return 2, true
		}
	}
	// Both shells with the letter report the short read; whether the partial
	// text survives into the variable splits them.
	if c.text != "" && !r.ask(r.sem().ReadExactCountKeepsPartial,
		"a short `read -N` keeping what did arrive") {
		c.text = ""
	}
	return 0, false
}

// judgeTheNames finds where the filling stops: at the first bad operand, which
// is reported after the names in front of it are set and leaves the ones
// behind it as they were. The list keeps its full length on purpose: the last
// name takes the remainder of the line only when the line held more fields
// than there are *names*, and that count is the one the script wrote —
// `printf 'X Y Z\n' | { read a 1bad c; }` gives a=X in all six shells, not the
// whole line.
//
// Only the -A spelling touches the operands after the array: it took its name
// from among them and clears the rest, where bash's -a leaves the names after
// its argument exactly as they were — both measured with `x=keep`.
//
// Which operands are judged at all rides the array letter rather than an
// axis, because the letters differ and no shell has both. bash's `-a` takes
// the array's name in the option's argument and then **ignores the operands
// after it entirely**: measured 2026-09-07, `read -a arr good 1bad` answers 0
// with the array filled and no word said about `1bad`, and `b=keep; read -a
// arr b` leaves b as keep. Only the first operand is still judged, by the
// check in front of the read — `read -a arr 1bad` is `not a valid identifier`
// there. ksh93's `-A` takes its name from among the operands and judges the
// rest: the same line spelled `-A` refuses `1bad` with the array filled
// behind it. So a walk over the operands here would refuse a line bash
// accepts.
func (c *readCall) judgeTheNames() (int, bool) {
	r := c.r
	c.clearRest = strings.Contains(c.opts, "A")
	judgesTheOperands := c.array == "" || c.clearRest
	c.fill = len(c.args)
	for i, name := range c.args {
		if !judgesTheOperands || r.isReadName(name) {
			continue
		}
		if r.unspecified {
			return 2, true
		}
		// A count changes who is judged past the first name: bash carries on
		// and ksh93 stops. Asked here rather than in front of the walk, so
		// that it is asked only when there is a bad name past the first for
		// it to decide about — the two dialects that have no count that
		// reaches this leave it unanswered.
		// `i > 0 || array != ""` rather than `i > 0`: with an array the first
		// name filled is the array's, so every operand beside it is already
		// past the first. Measured — `read -A -N 3 arr 1bad b` is quiet in the
		// shell a count releases, where `read -A arr 1bad b` is not.
		if (i > 0 || c.array != "") && c.count >= 0 && !r.ask(r.sem().ReadCountJudgesTheNamesAfterTheFirst,
			"`read` with a count judging the names after the first") {
			if r.unspecified {
				return 2, true
			}
			// The filling still stops here, and only the complaint is
			// withheld: measured, `b=keep; read -n 3 a 1bad b` leaves b as
			// keep in the shell that says nothing, so the bad name ends the
			// list there as surely as it does where it is reported.
			c.fill = i
			break
		}
		c.fill, c.badName, c.bad = i, name, true
		break
	}
	return 0, false
}

// fillExactly is the fill of a `-N` read, which hands the text over whole:
// `read -N 5 x y` on `a b c` puts all five characters in x and nothing in y,
// measured in both shells with the letter.
func (c *readCall) fillExactly() int {
	r := c.r
	names := c.args[:c.fill]
	if c.array != "" {
		elems := exactElems(c.text)
		if st, stop := r.readStoreTheArray(c.array, elems, c.status, c.echo, len(names), c.defaulted, &c.refused); stop {
			return st
		}
		return c.clearTheRest()
	}
	for i, name := range names {
		v := ""
		if i == 0 {
			v = c.text
		}
		if st, stop := r.readFill(name, v, c.fill-i-1, c.defaulted, &c.refused, c.echo); stop {
			return st
		}
	}
	return r.readRefusedOrStatus(c.refused, c.status, c.badName, c.bad)
}

// clearTheRest clears the names after an array the -A spelling filled, and is
// the end of a fill into an array.
func (c *readCall) clearTheRest() int {
	r := c.r
	if c.clearRest {
		for i, name := range c.args[:c.fill] {
			if st, stop := r.readFill(name, "", c.fill-i-1, c.defaulted, &c.refused, c.echo); stop {
				return st
			}
		}
	}
	return r.readRefusedOrStatus(c.refused, c.status, c.badName, c.bad)
}

// fillSplit is the fill of a read whose line is split into fields.
//
// Splitting sees the escapes: an escaped separator is data and does not
// split, which is why the mask rides along rather than the processing being a
// pre-pass over the string.
func (c *readCall) fillSplit() int {
	r := c.r
	ifs, set := r.ifs()
	space := r.ifsSpace(ifs)
	fields, at, _ := splitFieldsAt(c.text, c.lits, nil, ifs, space, set, false, false, r.countsTheLocalesWideUnits)
	if c.array != "" {
		// An array target takes the fields *as* fields, so the tail of the
		// splitting rule is live here: `IFS=:; read -A a` on `a:b:` fills
		// three elements in the shell where a trailing separator delimits and
		// two in the rest of the panel. The mask goes with it, because an
		// escaped separator is data — `a\:` is one element `a:` in both
		// readings.
		fields = r.readFieldsTail(fields, c.text, c.lits, ifs, set)
		if len(fields) == 0 && r.ask(r.sem().ReadNoFieldsIsOneEmptyElement,
			"`read` into an array leaving one empty element where the line had no fields") {
			// A line that splits into nothing at all: two of the three shells
			// with the letter leave one empty element and bash leaves none.
			// After the tail above rather than before it, because the shell
			// that opens a field on a closing whitespace run has a field by
			// then and is not asking this — measured, `read -A r` on a line of
			// spaces is one element there and not two.
			fields = []string{""}
		}
		if r.unspecified {
			return r.status
		}
		names := len(c.args[:c.fill])
		if st, stop := r.readStoreTheArray(c.array, fields, c.status, c.echo, names, c.defaulted, &c.refused); stop {
			return st
		}
		return c.clearTheRest()
	}
	// The last name takes the remainder of the *line* from where its own
	// field began — the text as it was read, separators and all. Rebuilding it
	// from the fields and joining them on a hard space is the wrong answer all
	// six shells disagree with, and a silent one: `IFS=: read -r user rest` on
	// a passwd line gave the right number of words with every colon replaced
	// by a space, at status 0 (#1208). Only the closing run of IFS
	// *whitespace* comes off it, which is why the offset rather than the field
	// is what this needs.
	//
	// It is a remainder only where the line held more fields than there were
	// names. One field per name means the last name takes its own field, so
	// `IFS=: read x y` on `a:b:` gives `b` and not `b:` — and that is where
	// the tail of the splitting rule becomes visible through `read`'s names:
	// the shell that opens a field on a trailing separator has one field more
	// than there are names, reaches the remainder, and keeps the colon the
	// other five absorb.
	//
	// Asked at that count and nowhere else on this path, which is the whole
	// of where the two readings differ. Past the names the extra empty field
	// changes no value — the remainder is the same text either way — and
	// short of them the name it would fill is the empty string it was going
	// to be given anyway.
	if len(fields) == len(c.args) {
		// trailingSeparatorField and not readFieldsTail: `read`'s own question
		// about a closing *whitespace* run is not asked here, because nothing
		// on this path can answer differently for it. readRemainder takes the
		// closing run of IFS whitespace off the remainder anyway, so `read x`
		// on `a  ` is `a` and `read x y` on `a b  ` is `a` and `b` under
		// either answer — and an axis reported where it decides nothing is a
		// refusal a script cannot act on.
		fields = r.trailingSeparatorField(fields, c.text, c.lits, ifs, set, false, false)
	}
	// `at` is the splitter's own list and is one short of `fields` exactly
	// when the answer above added one. The short entry is never the one read:
	// an offset is read only for the name at len(args)-1, and the field that
	// was added sits at len(args). Reaching the remainder at all means either
	// the splitter found more fields than there are names — so `at` is longer
	// than `args` — or the tail answer carried a count that was equal, which
	// leaves `at` exactly as long.
	for i, name := range c.args[:c.fill] {
		v, code, stop := c.fieldFor(i, fields, at, ifs, space)
		if stop {
			return code
		}
		if st, stop := r.readFill(name, v, c.fill-i-1, c.defaulted, &c.refused, c.echo); stop {
			return st
		}
	}
	return r.readRefusedOrStatus(c.refused, c.status, c.badName, c.bad)
}

// fieldFor is the value the i'th name of a split read is filled with, and
// the status to return where asking for it ends the builtin.
func (c *readCall) fieldFor(i int, fields []string, at []int, ifs, space string) (string, int, bool) {
	r := c.r
	var v string
	switch {
	case i >= len(fields):
		v = ""
	case i == len(c.args)-1 && len(fields) > len(c.args):
		v = r.readRemainderValue(c.text, at, fields, i, ifs, space)
	case i == len(c.args)-1:
		v = r.readLastFieldValue(fields[i], ifs, space)
	default:
		v = fields[i]
	}
	// The shell's own name is not an operand in every column: two of the four
	// that have one hand it the record as it came and two trim it the way the
	// value above was trimmed. See Semantics.BareReadTakesTheLineWhole.
	//
	// Asked here, with both readings in hand, because the guard is the
	// comparison itself: where the split gave back the line unchanged there
	// is nothing to decide, and that is every record with no leading or
	// trailing IFS whitespace on it — which is what keeps the question off
	// `while read; do`.
	if c.defaulted && v != c.text {
		if r.ask(r.sem().BareReadTakesTheLineWhole,
			"a bare `read` handing its default name the record whole") {
			v = c.text
		} else if r.unspecified {
			return "", 2, true
		}
	}
	return v, 0, false
}
