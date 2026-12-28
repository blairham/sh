// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// The width attributes — `typeset -L`, `-R` and `-Z`.
//
// Three letters and one rule, which is why they are one file and one field on
// the runner: each names a width, and what the name holds is presented in
// that many characters. `-L` keeps the left of the value and pads on the
// right, `-R` and `-Z` keep the right and pad on the left, and `-Z` fills
// with zeros instead of blanks where the value begins with a digit.
//
// Measured 2026-09-12 against zsh 5.9.2 and ksh93u+, `env -i` with a scratch
// HOME, ZDOTDIR and HISTFILE, from a script file. Both shells agree on every
// value below:
//
//	typeset -L 5 a=ab          [ab   ]
//	typeset -R 5 b=ab          [   ab]
//	typeset -Z 4 c=7           [0007]
//	typeset -Z 4 d=abc         [ abc]     no leading digit, so blanks
//	typeset -L 5 e=abcdefgh    [abcde]    truncated from the right
//	typeset -R 3 f=abcdefgh    [fgh]      truncated from the left
//	typeset -Z 5 g=-7          [   -7]    a sign is not a digit
//	typeset -Z 5 h=1.5         [001.5]
//	typeset -L 3 i="  x"       [x  ]      leading blanks go before the pad
//	typeset -L 4 j; j=xy       [xy  ]     the attribute outlives its own line
//
// **Two shells have them, and they do not agree about what `Z` is.** Measured
// 2026-09-18 on ksh93u+ 2012-08-01 and zsh 5.9.2, a script file under `env -i
// PATH=/usr/bin:/bin LC_ALL=C` with a scratch HOME and standard input on
// /dev/null. Every *value* above is the same in both columns; these are not:
//
//	written              ksh93 value  ksh93 listing         zsh value  zsh listing
//	typeset -Z 4 d=7     0007         typeset -Z 4 -R 4 d   0007       typeset -Z4 d
//	typeset -ZR 5 p=7    00007        typeset -Z 5 -R 5 p   00007      typeset -Z5 p
//	typeset -ZL 5 q=7    7·····       typeset -Z 5 -L 5 q   00007      typeset -Z5 q
//	typeset -LZ 5 r=7    7·····       typeset -Z 5 -L 5 r   7·····     typeset -L5 r
//	typeset -LZ 5 i=0012 12····       typeset -Z 5 -L 5 i   0012·      typeset -L5 i
//	typeset -LR 5 t=7    ····7        typeset -R 5 t        7·····     typeset -L5 t
//	typeset -RL 5 u=7    7·····       typeset -L 5 u        ····7      typeset -R5 u
//
// (`·` for a blank, so a trailing pad can be seen.) Three separate facts, and
// each is a field on the semantics vector rather than a branch here:
//
//   - `Z` is a **zero-fill flag riding on a justification** in ksh93, `R` by
//     default, and a *third exclusive letter* in zsh — see
//     Semantics.DeclareZeroFillLetter. The listing follows: ksh93 writes the
//     justification the flag rode in on beside it, which is where the
//     `-Z 4 -R 4` pair comes from.
//   - Where the flag rides on `L` there is no left-hand pad to fill, and
//     ksh93 spends it the other way: the value's **leading zeros come off**.
//     Measured a value at a time — `0012` is `12`, `00ab` is `ab`, `0.5` is
//     `.5`, `0` and `000` are nothing at all, and `-07` is untouched because
//     it does not begin with one.
//   - Where a declaration writes both justification letters, the **last**
//     wins in ksh93 and the **first** in zsh, across words as well as inside
//     one — `typeset -L -R 5 a=7` is `····7` there. See
//     Semantics.WidthJustificationPrecedence.
//
// ksh93 also stores the padded text where zsh keeps the raw, which is the
// split Semantics.CaseAttributeFoldsWhenRead already records for `-l` and
// `-u` and answers the same way for these; that half needed no new axis. See
// #1461 and #2859.
//
// `-E` is deliberately not here. It is a *format* rather than a width and the
// two shells do not share one: `typeset -E 3 y=3.14159` is `3.14e+00` in zsh
// and `3.14` in ksh93, which is `%.*e` with n-1 places against `%.*g` with n.
// That is an axis and a second rendering, and it belongs with ksh's float
// letters rather than with these three.

// fieldWidth is the width attribute a name carries: which letter named it and
// how wide.
//
// One struct rather than two maps because the two facts are never wanted
// apart — a letter with no width and a width with no letter are both
// meaningless — and because a shadow has one thing to save and put back.
type fieldWidth struct {
	// letter is 'L', 'R' or 'Z': the justification, and the letter a listing
	// writes back for it. 'Z' stands here only in the column where the
	// zero-fill letter is a justification of its own — see
	// Semantics.DeclareZeroFillLetter — and in the other column the
	// justification is 'L' or 'R' with zeroFill saying the letter was
	// written beside it.
	//
	// **Zero with zeroFill set is a fill that has lost its justification**,
	// which is a state only a plus form can reach and only in the column
	// where the fill rides on one: `typeset -Z5 -L5 v=7; typeset +L v` lists
	// as `typeset -Z 5 v='7    '` on ksh93u+ and presents nothing at all
	// from there on — a later `v=9` reads `9`. Zero with zeroFill clear is
	// no attribute and the name carries no entry. See
	// widthLettersTakenOffRiding (#4841).
	letter byte
	// zeroFill is the `Z` letter under the reading where it **rides on** a
	// justification rather than being one. Its own field rather than a third
	// value of letter because the two facts are independent there: the
	// listing writes `typeset -Z 5 -L 5` and `typeset -Z 5 -R 5`, so a name
	// carries both at once and a shadow has both to put back.
	zeroFill bool
	// width is how many characters the value is presented in. Zero means the
	// letter was written with no number and none has been learned yet: the
	// width then comes from the first value stored, which both shells record
	// as if it had been written — `typeset -L f=xy` lists as `typeset -L2
	// f=xy` and `typeset -Z h=7` as width 1.
	//
	// A written zero is the same thing rather than a width of nothing:
	// measured, `typeset -L 0 i=abcd` lists as `typeset -L4 i=abcd` and
	// leaves `abcd` whole.
	width int
}

// widthLearned records the width a name's first value teaches it, for the
// letter written with no number of its own.
//
// On the way in rather than on the way out, and that is the whole reason it
// is separate from widthPadded: the width becomes part of the *declaration* —
// `typeset -L f=xy` lists back as `typeset -L2 f=xy` — so a shell that
// computed it at print time would answer that listing right and every later
// read wrong, once the name held something shorter.
func (r *Runner) widthLearned(name, value string) {
	w, ok := r.fieldWidth[name]
	if !ok || w.width != 0 {
		return
	}
	n := len(strings.TrimLeft(value, " \t"))
	if n == 0 {
		// Nothing to learn from, and zero is not a width: `typeset -L 3 j`
		// with no value keeps the 3 it was given, and a letter with neither
		// a number nor a value waits for one. Measured, `typeset -L 3 j;
		// j=abcd` is `abc`.
		return
	}
	w.width = n
	r.fieldWidth[name] = w
}

// widthPadded is what the width attribute makes of one value.
//
// The leading blanks come off before anything else, which is measured and is
// not the same as trimming the result: `typeset -L 3 k="  x"` is `x  ` in
// both shells, where padding the value as written would give `  x`.
func (r *Runner) widthPadded(name, value string) string {
	w, ok := r.fieldWidth[name]
	if !ok || w.width == 0 {
		return value
	}
	_, float := r.floatPrecision[name]
	if w.zeroFilling() && (r.attrHas(name, attrInteger) || float) && len(value) < w.width &&
		r.sem().ZeroFillGoesAfterAnIntegersSign == Yes {
		// A float the same way: `typeset -F 3 -Z 10 f=-3.14159` is
		// `-00003.142`, measured the same day.
		// An integer fills after its sign and its base, which are not
		// digits of the number: measured 2026-10-02 on zsh 5.9.2 at width
		// ten, `-42` is `-000000042`, `16#FF` is `16#00000FF` and `-16#FF`
		// is `-16#0000FF` (#5142).
		prefix := 0
		if strings.HasPrefix(value, "-") {
			prefix = 1
		}
		if at := strings.IndexByte(value[prefix:], '#'); at > 0 && isAllDigits(value[prefix:prefix+at]) {
			prefix += at + 1
		} else if rest := value[prefix:]; strings.HasPrefix(rest, "0x") || strings.HasPrefix(rest, "0X") {
			// And the C spelling of the base: under `cbases`, `integer -Z 10
			// -i 16 n=42` is `0x0000002A` and `n=-42` is `-0x000002A`.
			prefix += 2
		}
		if prefix > 0 {
			return value[:prefix] + strings.Repeat("0", w.width-len(value)) + value[prefix:]
		}
	}
	if w.zeroFilling() && r.sem().ZeroFillKeepsLeadingBlanks == Yes && len(value) <= w.width {
		// The fill goes in after the blanks the value begins with. See
		// Semantics.ZeroFillKeepsLeadingBlanks.
		rest := strings.TrimLeft(value, " \t")
		if lead := value[:len(value)-len(rest)]; lead != "" && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return lead + strings.Repeat("0", w.width-len(value)) + rest
		}
	}
	value = strings.TrimLeft(value, " \t")
	if w.zeroFill && w.letter == 'L' {
		// The zero-fill letter riding on the *left* justification has no
		// left-hand pad to fill, so it spends itself the other way and the
		// leading zeros come off. Measured 2026-09-18 on ksh93u+ at width
		// six: `0012` reads `12`, `00ab` reads `ab`, `0.5` reads `.5`, `0`
		// and `000` read as nothing at all, and `-07` is untouched, a sign
		// not being a zero. The width is learned before this runs, which is
		// why `typeset -LZ p=0012` is a width of four holding `12`.
		value = strings.TrimLeft(value, "0")
	}
	n := w.width
	switch {
	case len(value) > n && (w.letter == 'L' || w.letter == 0):
		// Truncated from the far side of the one that is kept, which is the
		// same rule as the padding: `-L` keeps the left. A fill with no
		// justification left under it truncates that way too — measured,
		// `typeset -Z3 -L3 v=7; typeset +L v; v='  abcd'` reads `abc`.
		return value[:n]
	case len(value) > n:
		return value[len(value)-n:]
	}
	if w.letter == 0 {
		// And lays nothing down: the width still cuts the value to size and
		// the leading blanks still come off, but there is no justification
		// to pad on either side. Measured on ksh93u+ 2012-08-01, `typeset
		// -Z5 -L5 v=7; typeset +L v; v=9` reads `9` and lists `typeset -Z 5
		// v=9`. See fieldWidth.letter (#4841).
		return value
	}
	pad := strings.Repeat(" ", n-len(value))
	if w.zeroFilling() && value != "" && value[0] >= '0' && value[0] <= '9' {
		// Zeros only where the value begins with a digit, so a sign or a
		// word is blank-filled: `typeset -Z 5 g=-7` is `   -7` and
		// `typeset -Z 4 d=abc` is ` abc`. The test is the first character
		// and not whether the whole value is a number — `1.5` fills with
		// zeros, `001.5` — and it is unanimous across the two columns that
		// have the letter, measured a value at a time at width six: `1a`,
		// `1e3`, `0x1f` and `1 2` all fill with zeros, `.5` and `+7` with
		// blanks.
		pad = strings.Repeat("0", n-len(value))
	}
	if w.letter == 'L' {
		return value + pad
	}
	return pad + value
}

// zeroFilling reports whether the pad this width lays down is zeros rather
// than blanks, which the two readings of the letter reach by different roads:
// under one it is the justification itself, and under the other it is a flag
// riding on the right-hand justification. Riding on the left-hand one fills
// nothing — there is no left-hand pad — and strips instead.
func (w fieldWidth) zeroFilling() bool {
	return w.letter == 'Z' || (w.zeroFill && w.letter == 'R')
}

// zeroFillLetter reports whether the name carries the zero-fill letter at
// all, which is not the same question as whether the pad is zeros: a fill
// standing beside a *left* justification lays down blanks and strips the
// value's leading zeros instead, and both columns that have the letter spell
// it back in that case — `typeset -L5 -Z5` here, `typeset -Z 5 -L 5` there.
// The type word is the reader that wants this one: zsh 5.9.2 answers
// `scalar-left-right_zeros` for a name carrying both.
func (w fieldWidth) zeroFillLetter() bool {
	return w.letter == 'Z' || w.zeroFill
}

// DeclareZeroFillLetterPolicy is what the `Z` letter of a declaration **is**.
//
// Two readings, and neither contains the other: under one the letter names a
// justification of its own and cannot stand beside `L` or `R`, under the other
// it names a fill and has to have one of them underneath it. The same line
// comes out a different attribute under each, and a name declared under the
// second carries two facts where the first carries one.
type DeclareZeroFillLetterPolicy int

const (
	// DeclareZeroFillLetterUnspecified is no answer, which the dialects with
	// no width letters at all hold and never reach: a declaration there
	// cannot write the letter.
	DeclareZeroFillLetterUnspecified DeclareZeroFillLetterPolicy = iota

	// DeclareZeroFillLetterCombinesWithTheLeftJustification makes `Z` a
	// letter that is exclusive with `R` and a **combination** with `L`: the
	// two stand together, the listing writes both, and `${(t)}` names both.
	// On its own it is a right justification with a zero fill and one letter
	// is written for it.
	//
	// Measured 2026-09-27 on zsh 5.9.2 (aarch64-apple-darwin25.4.0), `-f`
	// from a script file under `env -i PATH=/usr/bin:/bin`, each row read
	// back three ways — `typeset -p`, `${(t)v}` and the value, with `·` for
	// a blank:
	//
	//	typeset -L5 -Z5 v=7      typeset -L5 -Z5  scalar-left-right_zeros  7····
	//	typeset -Z5 -L5 v=7      typeset -L5 -Z5  scalar-left-right_zeros  7····
	//	typeset -L -Z v=7        typeset -L1 -Z1  scalar-left-right_zeros  7
	//	typeset -L5 -Z5 v=00700  typeset -L5 -Z5  scalar-left-right_zeros  700··
	//	typeset -L5 -Z5 v=ab     typeset -L5 -Z5  scalar-left-right_zeros  ab···
	//	typeset -Z5 v=7          typeset -Z5      scalar-right_zeros       00007
	//	typeset -L5 -R5 v=7      typeset v=7      scalar                   7
	//
	// So the value is left-justified with its **leading zeros removed**,
	// which is the same thing the other reading does where its fill rides on
	// a left justification and has no pad to lay down — the two columns
	// part on the listing and on `R` rather than on the value.
	//
	// **The width is the justification's**, which is the one sub-rule the
	// letters do not carry on their own. Measured in the same run:
	//
	//	typeset -L5 -Z3 v=7      typeset -L5 -Z5
	//	typeset -Z3 -L5 v=7      typeset -L5 -Z5
	//	typeset -L -Z5 v=7       typeset -L5 -Z5
	//	typeset -Z5 -L v=7       typeset -L5 -Z5
	//	typeset -Z5 -L3 -Z1 v=7  typeset -L3 -Z3
	//	typeset -L5 -Z3 -L1 v=7  typeset -L1 -Z1
	//	typeset -Z5 -Z3 v=7      typeset -Z3
	//
	// — the last number an `L` or an `R` named, and where neither named one
	// the last number written at all. The other reading takes the **first**
	// number written whichever letter carried it, which is a difference this
	// engine does not model yet: see declaredWidthNumber.
	//
	// **This value replaces one that no column held.** The axis used to read
	// `a justification of its own` here — `Z` exclusive with `L` as well as
	// with `R` — and every row that was measured on is a one-word spelling
	// with a *detached* number, where the second letter is never read at all
	// because DeclareNumberDetachedOnlyAtTheWordEnd discards the rest of the
	// word. `typeset -ZL 5 q=7`, `typeset -LZ 5 r=7` and `typeset -LZ 5
	// i=0012` are produced identically by both readings, so they were never
	// evidence about `Z`; they still agree and are the controls (#4798).
	DeclareZeroFillLetterCombinesWithTheLeftJustification

	// DeclareZeroFillLetterRidesOnTheJustification makes `Z` a fill that
	// needs a justification under it — `R` where the declaration names none.
	// ksh93u+, measured the same day: `typeset -Z 4 d=7` lists as `typeset
	// -Z 4 -R 4 d=0007`, naming both, and `typeset -ZL 5 q=7` as `typeset -Z
	// 5 -L 5 q='7    '`, where the fill has nothing to fill and the value's
	// leading zeros come off instead.
	//
	// The default is what makes this more than a listing difference: under
	// the other reading `-LZ` is `L` alone, and here it is `L` **and** the
	// fill, so `typeset -LZ 5 i=0012` is `12   ` here and `0012 ` there.
	DeclareZeroFillLetterRidesOnTheJustification
)

func (p DeclareZeroFillLetterPolicy) String() string {
	switch p {
	case DeclareZeroFillLetterCombinesWithTheLeftJustification:
		return "a combination with the left justification"
	case DeclareZeroFillLetterRidesOnTheJustification:
		return "a fill riding on the justification"
	}
	return "unspecified"
}

// WidthJustificationPrecedencePolicy is which width letter a declaration
// writing more than one ends up with.
//
// The same two readings NumericTypeLetterPrecedencePolicy draws for the
// numeric letters, and the opposite answers from the same two shells, which
// is why it is a second field and not a reuse of the first: one shell ranks
// the numeric letters and takes the *last* width letter, and the other takes
// the first of both.
type WidthJustificationPrecedencePolicy int

const (
	// WidthJustificationPrecedenceUnspecified is no answer, held by the
	// dialects that cannot write one width letter, let alone two.
	WidthJustificationPrecedenceUnspecified WidthJustificationPrecedencePolicy = iota

	// WidthJustificationFirstWrittenWins is zsh's, and it is the reading the
	// parse falls into on its own: the letter read first sets the attribute
	// and the ones behind it find it already set. Measured 2026-09-18 on zsh
	// 5.9.2 — `typeset -LR 5 t=7` lists as `typeset -L5 t=7`, `-RL` as
	// `typeset -R5`, `-ZRL` as `typeset -Z5` and `-LRZ` as `typeset -L5`.
	WidthJustificationFirstWrittenWins

	// WidthJustificationLastWrittenWins is ksh93's, and it holds across
	// words as well as inside one. Measured in the same run, each read back
	// with `typeset -p`:
	//
	//	typeset -LR 5 t=7     typeset -R 5 t='    7'
	//	typeset -RL 5 u=7     typeset -L 5 u='7    '
	//	typeset -ZRL 5 c=7    typeset -Z 5 -L 5 c='7    '
	//	typeset -LRZ 5 d=7    typeset -Z 5 -R 5 d=00007
	//	typeset -L -R 5 a=7   typeset -R 5 a='    7'
	//	typeset -R -L 5 b=7   typeset -L 5 b='7    '
	//
	// The last two are what say this is the *order written* and not the
	// order of one word's characters: there both letters are really read,
	// and the later one still wins.
	WidthJustificationLastWrittenWins

	// WidthJustificationConflictLeavesNoWidth is zsh's, and it is neither of
	// the two above: where the `R` letter is really read beside an `L` or a
	// `Z`, the name ends up with **no width attribute at all** — silently,
	// at status 0, with the value unpadded.
	//
	// Measured 2026-09-27 on zsh 5.9.2 (aarch64-apple-darwin25.4.0), `-f`
	// from a script file under `env -i PATH=/usr/bin:/bin`, each row read
	// back with `typeset -p`, `${(t)v}` and the value:
	//
	//	typeset -L5 -R5 v=7    typeset v=7    scalar    7
	//	typeset -Z5 -R5 v=7    typeset v=7    scalar    7
	//	typeset -R5 -L5 v=7    typeset v=7    scalar    7
	//	typeset -R -Z v=7      typeset v=7    scalar    7
	//	typeset -LR5 v=7       typeset v=7    scalar    7
	//	typeset -RZ5 v=7       typeset v=7    scalar    7
	//	typeset -L5 -R5 -L5 v=7  typeset v=7  scalar    7
	//
	// The last row is what makes it sticky rather than a precedence: a third
	// letter does not undo it. Two controls say it reaches the width alone —
	// `typeset -i -L5 -R5 v=7` is `typeset -i v=7` and `typeset -u -L5 -R5
	// v=ab` is `typeset -u v=AB` — and a third says it does not reach an
	// attribute the **name already had**: `typeset -L5 v; typeset -L5 -R5 v`
	// leaves `typeset -L5 v` standing, so the conflicting declaration
	// contributes nothing rather than removing something.
	//
	// **It is keyed on the `R` letter and not on "two letters".** `L` and
	// `Z` written together are a *combination* in this column — `typeset -L5
	// -Z5 v=00700` is `700  `, left-justified with the leading zeros off,
	// and `${(t)v}` is `scalar-left-right_zeros` — which this engine does not
	// record and which is #4798. Repeating one letter is the last width
	// written: `typeset -L5 -L3` is `typeset -L3`.
	//
	// The one-word spellings with a **detached** number are not this and
	// still answer first-letter-wins, because the second letter is never
	// read: `typeset -LR 5 t=7` is `typeset -L5`, `-RL 5` is `typeset -R5`
	// and `-LRZ 5` is `typeset -L5`. That is
	// DeclareNumberDetachedOnlyAtTheWordEnd discarding the rest of the word,
	// which is why those five rows agreed all along and this one did not.
	WidthJustificationConflictLeavesNoWidth
)

func (p WidthJustificationPrecedencePolicy) String() string {
	switch p {
	case WidthJustificationFirstWrittenWins:
		return "the first letter written"
	case WidthJustificationLastWrittenWins:
		return "the last letter written"
	case WidthJustificationConflictLeavesNoWidth:
		return "no width at all where the letters conflict"
	}
	return "unspecified"
}

// WidthNumberPrecedencePolicy is which of a declaration's width **numbers**
// the name ends up with, where more than one letter carried one.
//
// A separate question from WidthJustificationPrecedence, and the two point in
// opposite directions in one column, which is why they are two fields: ksh93
// takes the **last letter** written and the **first number** written, so
// `typeset -R3 -L5 v=7` is `typeset -L 3` there — the `L` from the second
// option word and the `3` from the first.
//
// A written zero names no number under either reading: it is the spelling
// that leaves the width to be learned from the first value — `typeset -L 0
// i=abcd` lists as `typeset -L4 i=abcd` in both columns — so it neither takes
// the first-written slot nor is taken as one.
type WidthNumberPrecedencePolicy int

const (
	// WidthNumberPrecedenceUnspecified is no answer, held by the dialects
	// that have no width letters to carry a number.
	WidthNumberPrecedenceUnspecified WidthNumberPrecedencePolicy = iota

	// WidthNumberLastWrittenWins is zsh's: each number written replaces the
	// one before it, and the name ends up with the last. Measured 2026-09-27
	// on zsh 5.9.2 (aarch64-apple-darwin25.4.0), `-f` from a script file
	// under `env -i PATH=/usr/bin:/bin LC_ALL=C`, read back with
	// `typeset -p`:
	//
	//	typeset -L5 -L3 v=7     typeset -L3
	//	typeset -R5 -R3 v=7     typeset -R3
	//	typeset -Z5 -Z3 v=7     typeset -Z3
	//	typeset -L4 -L0 v=ab    typeset -L2   the zero leaves it to the value
	//	typeset -L0 -L4 v=ab    typeset -L4
	//
	// Which number the *pair* `L`/`Z` takes is a rule on top of this one and
	// not a second reading of it — there the justification's number is the
	// one that counts, whether or not it was written last. See
	// declaredWidthNumber.
	WidthNumberLastWrittenWins

	// WidthNumberFirstWrittenWins is ksh93's: the first number written on the
	// declaration is the one the name keeps, whichever letter carried it and
	// whatever is written after it.
	//
	// Measured 2026-09-27 on ksh93u+ 2012-08-01 (`sh (AT&T Research) 93u+
	// 2012-08-01`), a script file under `env -i PATH=/usr/bin:/bin LC_ALL=C`,
	// read back with `typeset -p` and `·` for a blank:
	//
	//	typeset -L5 -Z3 v=7      typeset -Z 5 -L 5 v='7····'
	//	typeset -Z3 -L5 v=7      typeset -Z 3 -L 3 v='7··'
	//	typeset -R5 -Z3 v=7      typeset -Z 5 -R 5 v=00007
	//	typeset -Z3 -R5 v=7      typeset -Z 3 -R 3 v=007
	//	typeset -L5 -L3 v=7      typeset -L 5 v='7····'
	//	typeset -R5 -R3 v=7      typeset -R 5 v='····7'
	//	typeset -Z5 -Z3 v=7      typeset -Z 5 -R 5 v=00007
	//	typeset -R3 -L5 v=7      typeset -L 3 v='7··'
	//	typeset -L5 -Z3 -L1 v=7  typeset -Z 5 -L 5 v='7····'
	//	typeset -L3 -L5 -L7 v=7  typeset -L 3 v='7··'
	//
	// The last four are what say the two rules are one each rather than one
	// between them: the **letter** is the last written throughout — see
	// WidthJustificationLastWrittenWins — and the number is not.
	//
	// The zero rows and the letters written bare are the controls, and they
	// agreed before this value existed:
	//
	//	typeset -L0 -L4 v=ab     typeset -L 4 v='ab··'
	//	typeset -L4 -L0 v=ab     typeset -L 4 v='ab··'
	//	typeset -L -Z5 v=7       typeset -Z 5 -L 5 v='7····'
	//	typeset -Z5 -L v=7       typeset -Z 5 -L 5 v='7····'
	//	typeset -L3 -R v=7       typeset -R 3 v='··7'
	//	typeset -L4 -L v=abcd    typeset -L 4 v=abcd
	//
	// — a letter with no number of its own takes the standing one under
	// either reading, so those rows are produced identically by both and are
	// evidence about neither.
	WidthNumberFirstWrittenWins
)

func (p WidthNumberPrecedencePolicy) String() string {
	switch p {
	case WidthNumberLastWrittenWins:
		return "the last number written"
	case WidthNumberFirstWrittenWins:
		return "the first number written"
	}
	return "unspecified"
}

// widthNumberIsSettled reports whether a width number already written on this
// declaration is the one the name keeps, so a later one is not read.
//
// The zero is here rather than at the call site because it is the same fact
// on both sides of the rule: a written zero names no width, so it does not
// settle the question and it does not answer it either.
func (r *Runner) widthNumberIsSettled(f *declareFlags, n int) bool {
	if r.sem().WidthNumberPrecedence != WidthNumberFirstWrittenWins {
		return false
	}
	return f.widthNamed || n == 0
}

// recordWidthLetter is one width letter arriving on a declaration.
//
// Three letters, two questions and one field, which is why the whole of it is
// here rather than inline in the option loop: what `Z` is, and which of the
// justifications survives where a declaration writes both.
//
// It reads no number. The width is the option loop's, because a detached one
// is a rule about *words* — see Semantics.DeclareNumberDetachedOnlyAtTheWordEnd
// — and a letter that lost the precedence still consumed its digits.
func (r *Runner) recordWidthLetter(f *declareFlags, c byte) {
	if c == 'Z' && r.sem().DeclareZeroFillLetter == DeclareZeroFillLetterRidesOnTheJustification {
		f.widthZeroFill = true
		if f.widthLetter == 0 {
			// The fill has to have a justification under it and the
			// declaration named none, so it takes the one the shell writes
			// back for it: `typeset -Z 4 d=7` lists as `typeset -Z 4 -R 4`.
			// A justification written *later* replaces this, which is the
			// last-written rule doing the work rather than a second one:
			// `typeset -ZL 5 q=7` is `-Z 5 -L 5`.
			f.widthLetter = 'R'
		}
		return
	}
	if r.sem().DeclareZeroFillLetter == DeclareZeroFillLetterCombinesWithTheLeftJustification &&
		!f.widthConflicted {
		// The one pair this column stands together, and it stands together
		// whichever order it was written in: the `L` is the justification and
		// the `Z` is a fill beside it. See
		// DeclareZeroFillLetterCombinesWithTheLeftJustification, where the
		// rows are. `R` is not this and falls through to the conflict below.
		switch {
		case c == 'Z' && f.widthLetter == 'L':
			f.widthZeroFill = true
			return
		case c == 'L' && f.widthLetter == 'Z':
			f.widthLetter, f.widthZeroFill = 'L', true
			return
		}
	}
	if f.widthConflicted {
		// A conflict already seen on this declaration, and a later letter
		// does not undo it: `typeset -L5 -R5 -L5 v=7` is `typeset v=7`.
		return
	}
	if f.widthLetter != 0 && f.widthLetter != c &&
		r.sem().WidthJustificationPrecedence == WidthJustificationConflictLeavesNoWidth &&
		(c == 'R' || f.widthLetter == 'R') {
		// Two letters that cannot stand together, so the name carries
		// neither. Keyed on the `R` letter because that is what was
		// measured: `L` beside `Z` is a combination in this column rather
		// than a conflict, and is left at the first letter — the answer that
		// gets the value right — until #4798 records it. See
		// WidthJustificationConflictLeavesNoWidth.
		f.widthLetter, f.widthConflicted = 0, true
		return
	}
	if f.widthLetter == 0 ||
		r.sem().WidthJustificationPrecedence == WidthJustificationLastWrittenWins {
		f.widthLetter = c
	}
}

// widthLetterCompany reports whether a declaration wrote the integer letter
// and one of the three width letters both.
//
// Read off the letters as written rather than off the flags, for the reason
// numericTypeLetterCompany is: the parse has already discarded a loser by
// order, and the number a losing letter read went with the winner — `typeset
// -iL 5` leaves an integer with a base of five in the column that takes the
// pair, so a test on the flags could no longer say a width letter had been
// written at all.
//
// The **sign is not read**, which is the same rule attributeOverFrozenRefused
// follows: what the refusal is about is the letters standing on one
// declaration, and a plus is still a letter written.
func widthLetterCompany(f declareFlags) bool {
	return strings.ContainsRune(f.letters, 'i') &&
		strings.ContainsAny(f.letters, "LRZ")
}

// widthUnwound takes the standing width attribute's presentation back off the
// value a name is holding, for the declaration that is about to replace it.
//
// The store is the presentation in this column, so a second declaration that
// read what it found there would be reading its own predecessor's pad.
// Measured 2026-09-18 on ksh93u+ 2012-08-01, each line a declaration and then
// a second one over the same name:
//
//	typeset -L 4 u=ab;    typeset -R 4 u    '  ab'
//	typeset -R 4 v=ab;    typeset -L 4 v    'ab  '
//	typeset -L 4 e=ab;    typeset -L 6 e    'ab    '
//	typeset -L 4 d=ab;    typeset -Z 4 d    '  ab'
//	typeset -L 4 e=12;    typeset -Z 4 e    0012
//	typeset -R 4 f=12;    typeset -Z 4 f    0012
//	typeset -Z 4 a=0012;  typeset -L 4 a    '12  '
//	typeset -Z 4 h=7;     typeset -Z 6 h    000007
//	typeset -LZ 5 c=0012; typeset -R 5 c    '   12'
//	typeset -L 4 t=0012;  typeset -L 4 t    0012
//
// The last line is the control and is why this is an unwind rather than a
// trim: nothing about the value changes, so the re-read has nothing to say
// and the leading zeros this one *did* write stay where they are.
//
// Asked only of the column that stores the presentation. Where the width acts
// on the read instead, the store is the text the assignment carried and there
// is nothing to unwind — see Semantics.CaseAttributeFoldsWhenRead.
func (r *Runner) widthUnwound(name string) {
	w, ok := r.fieldWidth[name]
	if !ok || r.caseFoldsOnRead() {
		return
	}
	v, ok := r.varsLookup(name)
	if !ok {
		return
	}
	if w.letter == 'L' {
		r.varsPut(name, strings.TrimRight(v, " \t"))
		return
	}
	v = strings.TrimLeft(v, " \t")
	if w.zeroFilling() {
		v = strings.TrimLeft(v, "0")
	}
	r.varsPut(name, v)
}

// widthZerosUnwound is the narrower half, for the declaration that takes the
// attribute **off** rather than replacing it.
//
// Only the zeros there, and that asymmetry is measured rather than
// convenient. Same run:
//
//	typeset -Z 4 d=7;  typeset +Z d    7        the fill comes off
//	typeset -R 5 b=ab; typeset +R b    '   ab'  the blanks do not
//	typeset -L 5 a=ab; typeset +L a    'ab   '  nor these
//
// A blank pad is left where it stands because nothing is going to lay one
// down again, and the shell has no raw text to fall back on; a zero pad is
// not, because zeros read as part of the value rather than as spacing.
func (r *Runner) widthZerosUnwound(name string) {
	if w, ok := r.fieldWidth[name]; !ok || !w.zeroFilling() {
		return
	}
	r.widthUnwound(name)
}

// declaredWidthNumber is which of a declaration's width numbers the name ends
// up with, where more than one letter carried one.
//
// Where the fill **combines** with the left justification the number is the
// justification's — the `Z` is a fill beside a letter that already has a
// width, and the listing writes that one width onto both letters. Measured
// 2026-09-27 on zsh 5.9.2 (aarch64-apple-darwin25.4.0), `-f` from a script
// file under `env -i PATH=/usr/bin:/bin`:
//
//	typeset -L5 -Z3 v=7      typeset -L5 -Z5
//	typeset -Z3 -L5 v=7      typeset -L5 -Z5
//	typeset -L -Z5 v=7       typeset -L5 -Z5
//	typeset -Z5 -L v=7       typeset -L5 -Z5
//	typeset -Z5 -L3 -Z1 v=7  typeset -L3 -Z3
//	typeset -L5 -Z3 -L1 v=7  typeset -L1 -Z1
//	typeset -Z5 -Z3 v=7      typeset -Z3
//
// — the last number an `L` or an `R` named, and the last number written at
// all where neither named one, which is the last two rows.
//
// **Which number is standing at all is asked one step earlier**, in
// readOptionNumber, because it is a rule about the option words and not about
// the letters a name ends up with: ksh93 keeps the **first** number written
// and zsh the last. See Semantics.WidthNumberPrecedence, where the rows are.
// The branch above is on top of that one rather than a second reading of it —
// it picks the justification's number out of a declaration that wrote two,
// and only the column where the fill stands beside a justification has two to
// pick from (#4827).
func (r *Runner) declaredWidthNumber(f *declareFlags) (int, bool) {
	if f.justificationNamed &&
		r.sem().DeclareZeroFillLetter == DeclareZeroFillLetterCombinesWithTheLeftJustification {
		return f.justificationWidth, true
	}
	return f.width, f.widthNamed
}

// widthLettersAreSeparable reports whether the letters a name carries come off
// and go on **one at a time**.
//
// The same fact DeclareZeroFillLetter records, asked of the name rather than
// of the declaration: where `Z` combines with `L` the name can carry two width
// letters at once, so a second declaration writing the other one has something
// to join and a plus form naming one has something to leave behind. Where the
// fill rides on a justification the two are one attribute, and there is no
// second letter for either question to be about.
//
// Measured 2026-09-27 on zsh 5.9.2 (aarch64-apple-darwin25.4.0), `-f` from a
// script file under `env -i PATH=/usr/bin:/bin LC_ALL=C`, and on ksh93u+
// 2012-08-01 in the same run:
//
//	typeset -L5 v=7; typeset -Z5 v   typeset -L5 -Z5 v=7   typeset -Z 5 -R 5 v=00007
//	typeset -Z5 v=7; typeset -L5 v   typeset -L5 -Z5 v=7   typeset -L 5 v='7    '
//
// — the pair joining on the left and the second declaration replacing on the
// right, which is what says the two columns part here and that they part for
// the reason the axis already records (#4828).
func (r *Runner) widthLettersAreSeparable() bool {
	return r.sem().DeclareZeroFillLetter == DeclareZeroFillLetterCombinesWithTheLeftJustification
}

// widthArriving is the width attribute a declaration leaves a name with, given
// what the name was already carrying.
//
// Replacing is the answer almost everywhere and is what a name carrying one
// letter can do: a second declaration's letter stands where the first one did.
// The exception is the pair, which **joins**. Measured in the run above, each
// row a declaration and then a second one over the same name:
//
//	typeset -L5 v=7;  typeset -Z5 v      typeset -L5 -Z5 v=7  scalar-left-right_zeros
//	typeset -Z5 v=7;  typeset -L5 v      typeset -L5 -Z5 v=7  scalar-left-right_zeros
//	typeset -L5 v=7;  typeset -Z3 v      typeset -L3 -Z3 v=7
//	typeset -L5 v=7;  typeset -Z v       typeset -L5 -Z5 v=7
//	typeset -Z5 v=7;  typeset -L3 v      typeset -L3 -Z3 v=7
//	typeset -L5 v=7;  typeset -Z5 v; typeset -Z3 v   typeset -L3 -Z3 v=7
//
// So the number is the arriving declaration's where it wrote one and the
// standing one where it did not — which is the rule this function already
// found at the call site — and it reaches **both** letters, which is why the
// join cannot be done by leaving the old entry alone.
//
// `R` is not part of it in either direction, and those rows are the controls:
//
//	typeset -L5 v=7; typeset -R3 v   typeset -R3 v=7
//	typeset -Z5 v=7; typeset -R3 v   typeset -R3 v=7
//	typeset -R5 v=7; typeset -Z3 v   typeset -Z3 v=7
//	typeset -R5 v=7; typeset -L3 v   typeset -L3 v=7
//
// — a declaration writing `R` replaces whatever stood, and one arriving over a
// standing `R` replaces that. Which is the same keying
// WidthJustificationConflictLeavesNoWidth has on one declaration, reached from
// the other side.
func (r *Runner) widthArriving(f *declareFlags, had fieldWidth, hadOne bool) fieldWidth {
	w := fieldWidth{letter: f.widthLetter, zeroFill: f.widthZeroFill, width: had.width}
	if !hadOne || !r.widthLettersAreSeparable() ||
		had.letter == 'R' || w.letter == 'R' {
		return w
	}
	left := had.letter == 'L' || w.letter == 'L'
	zeros := had.zeroFillLetter() || w.zeroFillLetter()
	switch {
	case left && zeros:
		w.letter, w.zeroFill = 'L', true
	case left:
		w.letter, w.zeroFill = 'L', false
	case zeros:
		w.letter, w.zeroFill = 'Z', false
	}
	return w
}

// widthLettersRemoved is the width letters a declaration wrote with a **plus**
// sign.
//
// Read off the letters as written rather than off the flags, for the reason
// widthLetterCompany is: recordWidthLetter has already folded the letters into
// one attribute, so `typeset +L +Z v` reaches the store as the pair and no
// longer says that two letters were each named for removal.
func widthLettersRemoved(f *declareFlags) string {
	var out []byte
	for i := 0; i < len(f.letters) && i < len(f.letterSigns); i++ {
		if f.letterSigns[i] == '+' && strings.IndexByte("LRZ", f.letters[i]) >= 0 {
			out = append(out, f.letters[i])
		}
	}
	return string(out)
}

// widthLettersTakenOff is a plus form in the column where the letters come off
// one at a time: it removes the letters it **names** and leaves the rest of
// what the name was carrying standing.
//
// Measured 2026-09-27 on zsh 5.9.2 (aarch64-apple-darwin25.4.0), `-f` from a
// script file under `env -i PATH=/usr/bin:/bin LC_ALL=C`, read back with
// `typeset -p`, `${(t)v}` and the value:
//
//	typeset -L5 -Z5 v=7; typeset +Z v   typeset -L5 v=7  scalar-left        7····
//	typeset -L5 -Z5 v=7; typeset +L v   typeset -Z5 v=7  scalar-right_zeros 00007
//	typeset -L5 -Z5 v=7; typeset +R v   typeset -L5 -Z5 v=7
//	typeset -L5 v=7;     typeset +Z v   typeset -L5 v=7
//	typeset -L5 v=7;     typeset +R v   typeset -L5 v=7
//	typeset -Z5 v=7;     typeset +L v   typeset -Z5 v=7
//	typeset -Z5 v=7;     typeset +R v   typeset -Z5 v=7
//	typeset -R5 v=7;     typeset +L v   typeset -R5 v=7
//	typeset -R5 v=7;     typeset +Z v   typeset -R5 v=7
//	typeset -L5 v=7;     typeset +L v   typeset v=7
//	typeset -Z5 v=7;     typeset +Z v   typeset v=7
//	typeset -R5 v=7;     typeset +R v   typeset v=7
//
// (`·` for a blank.) The second row is the sharp one: the value comes back
// through whichever attribute is left, so `7····` becomes `00007` when the
// `L` goes and the `Z` stays. The last three are what keep this a removal
// rather than a no-op — a letter the name really carries does come off — and
// the six above them say a letter it does not carry takes nothing with it.
//
// The width is untouched throughout: what is left keeps the number the pair
// shared.
func (r *Runner) widthLettersTakenOff(name, letters string) {
	w, ok := r.fieldWidth[name]
	if !ok {
		return
	}
	for i := 0; i < len(letters); i++ {
		switch letters[i] {
		case 'L':
			switch {
			case w.letter != 'L':
			case w.zeroFill:
				// The fill standing beside it becomes the whole attribute,
				// and the value is right-justified with zeros from here on.
				w.letter, w.zeroFill = 'Z', false
			default:
				w.letter = 0
			}
		case 'Z':
			switch {
			case w.zeroFill:
				w.zeroFill = false
			case w.letter == 'Z':
				w.letter = 0
			}
		case 'R':
			if w.letter == 'R' {
				w.letter = 0
			}
		}
	}
	if w.letter == 0 {
		// Nothing left to present the value in. The zeros a fill laid down
		// are not taken back here, because this column never stored them —
		// the store is the text the assignment carried. See widthUnwound.
		delete(r.fieldWidth, name)
		return
	}
	r.fieldWidth[name] = w
}

// widthLettersTakenOffRiding is a plus form in the column where the fill
// **rides** on a justification: it clears the attributes each letter names
// and leaves whatever is left standing.
//
// The letters are not the attributes one for one there, which is the whole of
// why this is not widthLettersTakenOff next door. The name carries a left
// justification, a right one and a fill, and `-Z` writes the fill *and* the
// right justification — so `+Z` takes both back off, and a bare `R` goes with
// a fill it was never written beside.
//
// Measured 2026-09-27 on ksh93u+ 2012-08-01 (`sh (AT&T Research) 93u+
// 2012-08-01`), a script file under `env -i PATH=/usr/bin:/bin LC_ALL=C`,
// read back with `typeset -p` and `·` for a blank:
//
//	typeset -L5 v=7;     typeset +Z v   typeset -L 5 v='7····'
//	typeset -Z5 v=7;     typeset +L v   typeset -Z 5 -R 5 v=00007
//	typeset -Z5 -L5 v=7; typeset +Z v   typeset -L 5 v='7····'
//	typeset -Z5 -L5 v=7; typeset +L v   typeset -Z 5 v='7····'
//	typeset -L5 -Z5 v=7; typeset +R v   typeset -Z 5 -L 5 v='7····'
//	typeset -Z5 v=7;     typeset +R v   typeset -Z 1 v=7
//
// The controls, and all four agreed before this existed — a letter that names
// every attribute the name has still takes the whole thing off, and a blank
// pad is not taken back where a zero one is:
//
//	typeset -Z4 v=7;  typeset +Z v    v=7
//	typeset -R5 v=7;  typeset +Z v    v='····7'
//	typeset -R5 v=ab; typeset +R v    v='···ab'
//	typeset -L5 v=ab; typeset +L v    v='ab···'
//
// **`+R` over a fill resets the width**, which is measured and is the one
// part that is not a bit being cleared. Same run, each row a `-Z` declaration
// and then `typeset +R`:
//
//	typeset -Z5 v=1a     0001a  typeset -Z 2 v=1a
//	typeset -Z5 v=1      00001  typeset -Z 1 v=1
//	typeset -Z3 v=1      001    typeset -Z 1 v=1
//	typeset -Z5 v=12345  12345  typeset -Z 5 v=12345
//	typeset -Z5 v=ab     ···ab  typeset -Z 5 v=ab
//	typeset -Z5 v=-7     ···-7  typeset -Z 5 v=-7
//
// — the width becomes the length of the value with its fill taken off where
// that value **begins with a digit**, and stands where it does not. The last
// two rows are what say it is the digit and not the unwinding: both of those
// values lose a pad and keep their width, because the pad they lost was
// blanks. It is the same first-character test widthPadded already makes for
// whether the pad is zeros at all.
//
// `+L` is the control for that half and is measured in the fourth row above:
// it leaves the width where it found it and does not unwind, so the value
// keeps the blanks its left justification laid down.
func (r *Runner) widthLettersTakenOffRiding(name, letters string) {
	had, ok := r.fieldWidth[name]
	if !ok {
		return
	}
	w := had
	unwind, relearn := false, false
	for i := 0; i < len(letters); i++ {
		switch letters[i] {
		case 'Z':
			// The letter writes the fill and a right justification both, so
			// it takes both back — which is why a bare `R` goes with it and
			// a bare `L` does not.
			unwind = unwind || w.zeroFilling()
			if w.letter == 'R' || w.letter == 'Z' {
				w.letter = 0
			}
			w.zeroFill = false
		case 'L':
			if w.letter == 'L' {
				w.letter = 0
			}
		case 'R':
			if w.letter != 'R' {
				break
			}
			w.letter = 0
			// The fill outlives its justification, and the width is taken
			// again from what the value is left holding.
			unwind, relearn = unwind || w.zeroFill, w.zeroFill
		}
	}
	if unwind {
		// Before the entry moves, because the unwind reads the attribute it
		// is undoing.
		r.widthUnwound(name)
	}
	if w.letter == 0 && !w.zeroFill {
		delete(r.fieldWidth, name)
		return
	}
	if v := r.varsAt(name); relearn && v != "" && v[0] >= '0' && v[0] <= '9' {
		w.width = len(v)
	}
	r.fieldWidth[name] = w
}
