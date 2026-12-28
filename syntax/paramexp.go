// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

import (
	"errors"
	"strings"
)

// ParamOp is the operator inside `${ … }`.
type ParamOp uint8

// The ParamOp values. A comment that names two or more of them describes each
// one it names.
const (
	// ParamNone is a plain reference, `${x}`.
	ParamNone ParamOp = iota
	// ParamDefault is `-`: substitute the word when the test fires.
	ParamDefault
	// ParamAssign is `=`: assign the word, then substitute it. The only
	// expansion with a side effect.
	ParamAssign
	// ParamError is `?`: write the word as an error and exit.
	ParamError
	// ParamAlternate is `+`: substitute the word when the test does *not*
	// fire.
	ParamAlternate
	// ParamTrimPrefix is `#`, ParamTrimPrefixLong `##`. Doubling the
	// operator is what selects the longer match; there is no greediness
	// syntax inside the pattern.
	ParamTrimPrefix
	ParamTrimPrefixLong
	// ParamTrimSuffix is `%`, ParamTrimSuffixLong `%%`.
	ParamTrimSuffix
	ParamTrimSuffixLong
	// ParamReplace is `/`, with All and Anchor saying which spelling.
	ParamReplace
	// ParamSubstring is `${x:off:len}`.
	ParamSubstring
	// ParamUpperFirst is `^`, ParamLowerFirst `,` and ParamToggleFirst `~`:
	// the first character only, and only when it matches the operator's
	// pattern. `${x^b}` on `abc` is `abc`, because the first character is
	// not a `b`.
	ParamUpperFirst
	ParamLowerFirst
	ParamToggleFirst
	// ParamToggle is `~~`, which swaps the case of every character the
	// pattern matches, as ParamUpper and ParamLower do in one direction.
	ParamToggle
	// ParamUpper is `^^` and ParamLower `,,`. bash alone, so they are
	// rejected unless the dialect has them.
	ParamUpper
	ParamLower
	// ParamZip is `:^` and ParamZipCycle `:^^`: interleave this parameter
	// with the array the operand names, taking one element from each in
	// turn. `:^` stops when the shorter runs out and `:^^` cycles it
	// instead — `(1 2):^(x y z w)` is `1 x 2 y` and `:^^` is
	// `1 x 2 y 1 z 2 w`.
	//
	// Like the two set operators below, the operand is the **name** of
	// another array rather than a pattern. zsh alone, so it is rejected
	// unless the dialect has it.
	ParamZip
	ParamZipCycle
	// ParamExclude is `:#`, ParamKeepOnly its inverse under a flag, and
	// ParamSetDifference `:|` and ParamSetIntersection `:*`. All four choose
	// which *elements* survive, where ParamSubstring chooses which
	// characters do — and the `:` is shared, which is the whole difficulty:
	// `${a:#p}` is an exclusion in one grammar and an offset of `#p` in
	// another, so the character after the colon decides which construct was
	// written before any of it can be evaluated.
	//
	// ParamExclude takes a pattern, matched against a whole element.
	// ParamSetDifference and ParamSetIntersection take the *name* of another
	// array, and compare elements for equality rather than by pattern.
	ParamExclude
	ParamSetDifference
	ParamSetIntersection
	// ParamTransform is `@` followed by one letter naming a transformation
	// of the value — `${x@Q}` quotes it for reuse as input. The letter rides
	// on [ParamExpr.Transform]; the set is fixed, and a letter outside it is
	// a bad substitution rather than a shape of its own.
	ParamTransform
	// ParamAssignAlways is `::=`: assign the word and substitute it, with no
	// test at all.
	//
	// It is not ParamAssign with a second colon. ParamAssign *asks* — is the
	// parameter unset, or unset-or-empty when a colon was written — and
	// substitutes the parameter when the answer is no; this operator asks
	// nothing, so [ParamExpr.Colon] has no meaning on it and there is no
	// non-firing side for the parameter's own value to be returned on.
	//
	// One grammar in the panel has it. The rest read the same characters as
	// a substring whose offset is empty and whose length is `=word`, and
	// fail in arithmetic — `${v::=rst}` is `operand expected at \`=rst'` in
	// bash 5.3, bash 3.2 and ksh93, and a bad substitution in dash.
	ParamAssignAlways
	// ParamElementReplace is `:/`: the elements a pattern matches **whole**
	// are replaced by the word after the second slash and the rest are left
	// exactly as they were.
	//
	// The fourth member of ParamExclude's family and the only one that
	// writes rather than only choosing, so it shares that one's
	// disambiguation — the single character after the colon — and not
	// ParamReplace's reading, which substitutes a matching *span* inside a
	// value. `${x:/foo/Z}` on `foobar` is `foobar` where `${x/foo/Z}` is
	// `Zbar`.
	//
	// The operands are ParamReplace's: Arg is the pattern up to the first
	// unquoted slash and Arg2 the replacement, which is everything after it
	// however many slashes that holds. Omitting the slash is the empty
	// replacement rather than a shape of its own.
	ParamElementReplace
)

func (o ParamOp) String() string {
	switch o {
	case ParamDefault:
		return "-"
	case ParamAssign:
		return "="
	case ParamAssignAlways:
		return "::="
	case ParamError:
		return "?"
	case ParamAlternate:
		return "+"
	case ParamTrimPrefix:
		return "#"
	case ParamTrimPrefixLong:
		return "##"
	case ParamTrimSuffix:
		return "%"
	case ParamTrimSuffixLong:
		return "%%"
	case ParamReplace:
		return "/"
	case ParamSubstring:
		return ":"
	case ParamExclude:
		return ":#"
	case ParamZip:
		return ":^"
	case ParamZipCycle:
		return ":^^"
	case ParamSetDifference:
		return ":|"
	case ParamSetIntersection:
		return ":*"
	case ParamElementReplace:
		return ":/"
	case ParamUpperFirst:
		return "^"
	case ParamLowerFirst:
		return ","
	case ParamToggleFirst:
		return "~"
	case ParamToggle:
		return "~~"
	case ParamUpper:
		return "^^"
	case ParamLower:
		return ",,"
	case ParamTransform:
		return "@"
	}
	return ""
}

// paramTransformLetters is the fixed set a `@` operator may carry. Measured on
// bash 5.3, which has no others: `${x@Z}` is a bad substitution there exactly
// as `${x@Q}` is in a dialect without the family.
const paramTransformLetters = "QEPAaKkLUu"

// ParamExpr is a parsed `${ … }`.
type ParamExpr struct {
	// Name is the parameter: a name, a digit, or a special such as @ * # ?.
	Name string
	// Index is the `[…]` subscript, nil when absent. Its base is a dialect
	// question — bash and ksh93 count from 0, zsh from 1 — so nothing here
	// interprets it.
	Index *Word
	// EnclosedInDoubleQuotes records that the expansion was written inside
	// double quotes, which the subscript word above cannot say: it is read
	// again from the raw text between the brackets, so a `\"` in it is the
	// same span either way.
	//
	// The difference is the outer quoting's, and one reading of a subscript
	// sees it. Measured 2026-10-01 on zsh 5.9.2, a script file under `env -i`
	// with both `a"b` and `a\"b` planted as keys: `"${h[a\"b]}"` looks up
	// `a"b` and `${h[a\"b]}` looks up `a\"b`, while the search
	// `"${a[(r)a\"b]}"` still finds `a\"b` — so the double quotes spend the
	// escape for a key and not for a pattern. bash 5.3.20 and ksh93u+ look up
	// `a"b` both ways (#5270).
	EnclosedInDoubleQuotes bool
	// InsideASubscript records that the expansion was written inside another
	// expansion's subscript, where a `\"` in its own subscript is spent
	// before that subscript is read as a key, as double quotes spend it. Its
	// search pattern is spent too where the expansion around it is also
	// inside double quotes, which neither of the two does on its own.
	// Measured 2026-10-02 on zsh 5.9.2 (`-f`, `LC_ALL=C`), with both `k"m`
	// and `k\"m` planted as keys of `h` holding `A` and `B`, and `A` and `B`
	// as keys holding `fromA` and `fromB`:
	//
	//	$h[k\"m]            B       the escape kept, at the top
	//	$h[$h[k\"m]]        fromA   and spent one level in
	//	"$h[$h[k\"m]]"      fromA   quoted or not
	//	"$h[(i)k\"m]"       k\"m    a pattern at the top keeps it
	//	"$h[$h[(i)k\"m]]"   A       and one level in, quoted, does not
	//	$h[$h[(i)k\"m]]     B       while unquoted it still does
	//	$h[$h[k\\m]]        fP      no other escape moves: `\\`, `\a` and `\$`
	//	                            read one level in as they do at the top
	//
	// See SubscriptFlags.PatternSpendsAnEscapedQuote, the fact for the
	// pattern.
	InsideASubscript bool
	// BareIndexText is that same subscript read as *text*: the `[`, whatever
	// stands between the brackets, and the `]`, lexed as a word in the
	// expansion's own quoting. Nil unless the expansion was written without
	// braces and carried a subscript at all.
	//
	// Two readings of one span, kept side by side because nothing here can
	// choose between them. A grammar with BareSubscript reads `$a[1]` as an
	// element; the same grammar can be told at run time that an unbraced
	// name's brackets are ordinary characters, and then the same text is the
	// parameter followed by three of them. Measured on the shell with the
	// construct: the answer is the one in force when the word is *expanded*
	// and not when it was read — a function body written under one answer
	// and called under the other takes the caller's.
	//
	// So the parser records both and the run picks, which is also why this
	// is a word rather than a string: the brackets are text, and text in a
	// word is expanded, split and matched like any other.
	BareIndexText *Word
	// Bare records that the expansion was written **without braces** — `$x`
	// and `$7` rather than `${x}` and `${7}`. It is [Span.Bare] kept on the
	// node, because one diagnostic is decided by the spelling and reaches
	// the node alone: bash writes the `$` back in front of a parameter whose
	// name is not a name — `$7: unbound variable`, `$!: unbound variable` —
	// and drops it for the braced spelling of the very same parameter.
	//
	// False on a node this package did not parse, which is the reading a
	// synthesized reference wants: nothing constructs one for a positional.
	Bare bool
	// Length is `${#x}`.
	Length bool
	// Indirect is `${!x}`. bash alone means indirection by it; ksh93 means
	// something else and does not error, so a dialect that lacks it must
	// refuse rather than guess.
	Indirect bool
	// Prefix is `${!name@}` or `${!name*}`, which yields the *names* of the
	// variables beginning with name rather than any value. It carries the
	// `@` or the `*`, which differ exactly as `$@` and `$*` do: one field
	// each, or one field joined.
	Prefix byte
	// Member is the dotted member path written after the subscript's closing
	// bracket — the `.p` of `${a[1].p}` — with its leading dot, and empty
	// where none was written.
	//
	// The construct is one dialect's compound variable held in an array
	// element: `a[1]=(p=1 q=2)` there, and the member reads back as the
	// ordinary name `a[1].p`, which is what that shell's own `${!a[1].@}`
	// answers and what its whole-shell listing writes beside the array.
	// Before a `]` no field is needed, because `.` is a name byte where the
	// dialect has the construct and `c.p` is one Name; after one the dot has
	// no reading, which is the gap this fills. See [Dialect.DottedName] and
	// [Assign.Member], the same field on the writing side.
	//
	// A lone `.` is a member path too, and it is the one `${!a[1].@}` needs:
	// the names *under* the element, exactly as `${!c.@}` reads the names
	// under `c` with the dot on the end of the Name.
	Member string

	// Inner is the expansion standing where a name would — the `${v}` of
	// `${${v}#a}` — and is nil for the ordinary shape. Name is empty when it
	// is set, because the inner expansion is the whole of that position:
	// `${x${v}}` is a bad substitution rather than a name with one appended.
	//
	// A *word* rather than a ParamExpr, so the shape says only "an expansion
	// stands here" — the inner may be a parameter expansion, a command
	// substitution or an arithmetic one, and all three were measured
	// accepted in the same position.
	Inner *Word

	Op ParamOp
	// Colon records the `:` that extends the test from "unset" to "unset or
	// empty". It is the whole difference between the two rows of
	// conditionals.
	Colon bool

	// Arg is the operand: the word for `-=?+`, the pattern for `#%/`, the
	// offset for a substring. It is a *word* and not a string, because it is
	// itself expanded — `${u:-$(echo sub)}` yields sub.
	Arg *Word
	// Arg2 is the replacement for `/`, or the length for a substring.
	Arg2 *Word
	// ArgText and Arg2Text are the two operands of a substring range as they
	// were **written** — the raw source between the braces, before the lexer
	// took a quote character off anything.
	//
	// Set for that operator alone, because a modifier list is the only
	// operand in the grammar that reads its own *text* rather than a value,
	// and the shell it belongs to reads a brace's body raw. Measured on zsh
	// 5.9.2, 2026-09-12, from a script file so the outer quoting is not what
	// is being tested (#1860):
	//
	//	x="a'.'b"; ${x:s/'.'/:/}   a:b     the pattern is the three
	//	                                   characters `'.'`, and matches
	//	y='a.b';   ${y:s/'.'/:/}   a.b     so it misses a bare dot
	//	w='aQb';   ${w:s/'Q'/X/}   aQb     with no metacharacter in sight
	//	v="a'b";   ${v:s/'/X/}     aXb     one quote is one character
	//	r='a$b';   ${r:s/'$'/X/}   a$b     and a `$` between them is text
	//	a=X; x=aXb; ${x:s/$a/Q/}   aXb     as is a `$` without them
	//	u='a  b';  ${u:s/'  '/_/}  a  b
	//
	// Rows one and two are each other's control: the pattern the quotes are
	// part of matches the value that holds them and misses the one that does
	// not. Row six is the sharper claim — the text is not expanded either,
	// so a word joined from spans is wrong in a second way — and it is why
	// this is the source rather than a reconstruction with the delimiters
	// written back.
	//
	// Empty for a node the parser did not fill, where the reconstruction is
	// all there is. See interp/modifier.go.
	//
	// The two set operators and the two zips fill ArgText too: their operand
	// is the name of an array, and a name that is not one is refused in the
	// characters it was written in — `${x:^ y}` names ` y`, space and all.
	// See interp/arrayzip.go.
	ArgText, Arg2Text string
	// OperandUnreadable is the failure of the operand's **second read**, kept
	// here instead of refusing the file, and nil for every expansion anybody
	// writes.
	//
	// A `${ … }` written inside double quotes is read twice. The scan for the
	// closing brace honors the quotes inside the braces, so `"${v-'$('}"`
	// closes at its own `}` and the line parses; the operand between the `-`
	// and the `}` is then read *again*, and in that read the two single
	// quotes are characters rather than quoting, so the `$(` is a command
	// substitution with nothing to close it. That the quotes stop quoting on
	// the second read is not new and is not this: `"${v+'bar}"` is the same
	// complaint here and in bash alike.
	//
	// What is this is **when** the second read happens. Measured 2026-09-12
	// against bash 5.3.15 and bash 3.2.57, from a script file and through
	// `-c` alike:
	//
	//	v=SET; echo "${v-'$('}"        SET, and nothing is said
	//	unset v; echo "${v-'$('}"      the complaint, and the line is given up
	//	f() { echo "${v-'$('}"; }      defined, silently
	//	bash -n                        takes both
	//
	// So the operand is read when the expansion **reaches** it, and a branch
	// nothing takes is never read at all. A failure there is not the file's
	// to report — the same rule [Parser.parseArithLater] applies to an
	// expression, one operand over — and the run reports it as the failed
	// expansion it is.
	//
	// The panel does not divide on this, because only one column gets far
	// enough to ask: bash 5.3 and bash 3.2 defer, and zsh, ksh93 and dash
	// end the expansion at the first `}` instead, so the construct is a
	// stray quote to them long before an operand exists. bash in POSIX mode
	// is the same three-way — it does not honor the quotes in the brace
	// scan either, and refuses the file at parse time.
	//
	// The error is kept rather than the text re-read later because nothing
	// expands in between: the second read of the same characters cannot come
	// out any other way, so recording it is the whole of the deferral.
	OperandUnreadable error

	// Arg2Enclosed is the *replacement* operand read a second way: as
	// content of the quoting around the expansion, rather than as a word of
	// its own. Nil unless the two readings could differ, which is what makes
	// it the question rather than an alternative to Arg2.
	//
	// Both readings are kept for the reason ArithIndex.Sub keeps the raw text
	// beside the parsed expression: which of the two applies is not a
	// property of the text. The panel divides on it — bash 5.3, that build as
	// `sh` and ksh93 read the operand as a word, so `"${s/a/'$v'}"` is
	// `x$vy`, while bash 3.2 and zsh read it as double-quoted content, where
	// the quotes are two characters of the result and the `$v` between them
	// is still substituted, giving `x'VAL'y`. Unquoted, all five agree with
	// the first reading, which is what says the disagreement belongs to the
	// enclosing context. Answered by
	// interp.Semantics.ReplacementOperandTakesTheEnclosingQuoting (#1209).
	//
	// The pattern operand never takes it: its quotes quote in every column,
	// unanimously, which is why only Arg2 has a second reading.
	Arg2Enclosed *Word

	// RawTail is the source from this expansion's `${` to the end of the word
	// it stands in, kept so that the run can divide that word again.
	//
	// Where a `}` ends a `${ … }` is a grammar question — see
	// [Dialect.QuoteProtectsTheClosingBrace] — and POSIX mode moves the
	// answer in one dialect. The mode is a run-time state, and the word may
	// have been read long before it was entered: one function body, parsed
	// once, answers `[Vx}y]` and then `[Vx}yb'}]` as `set -o posix` moves
	// under it. So the reading cannot be settled while the word is cut, and
	// the text has to survive the cut.
	//
	// It is a *tail* and not a second tree because the re-read is bounded by
	// the word. Measured 2026-09-14: the leftover characters join the
	// enclosing word rather than re-tokenizing it, so `"${v-'a}" x "'}"`
	// stays one argument under both modes and a `;` swallowed into it never
	// becomes a statement. The tree's shape is a fact about the parse in bash
	// too; only one already-cut word's internal division is the run's.
	//
	// Set only where the dialect has somewhere to move to — see
	// [Dialect.QuoteProtectsTheClosingBraceInPosixMode] — and only for an
	// expansion whose body holds a quote the scan had to rule on, so the
	// dialects with no POSIX mode carry nothing. Empty everywhere else, and
	// [interp] reads it only when the run's reading differs from RawTailRead.
	//
	// On [ParamExpr] rather than on [Span] or [Word] for a priced reason:
	// syntax/nodesize_test.go budgets Word at 48 bytes and Span at 64, and
	// one measured interactive startup keeps 149,937 Words and 185,748 Spans,
	// so a 16-byte string on Span is 3.0MB of resident memory (#2073). ArgText
	// and Arg2Text are here for the same kind of reason. The string is a slice
	// of the input and allocates nothing (#2604).
	RawTail string
	// RawTailRead is the reading RawTail was cut under, which is what says
	// whether the run has to cut it again.
	//
	// Kept beside the text rather than derived from the dialect, because the
	// dialect field it would be derived from is the one POSIX mode replaces:
	// a word parsed *inside* the mode and expanded outside it moves back, and
	// there would be nothing left to compare against. Measured — bash answers
	// that case with the default reading, and the corpus row
	// core/a-quoted-brace-in-a-word-operand-parsed-in-posix-mode-and-expanded-outside-it
	// is where it is recorded. Meaningless where RawTail is empty.
	RawTailRead BraceQuotePolicy

	// All is `//`, replacing every match rather than the first.
	All bool
	// Anchor is '#' for `/#` or '%' for `/%`, and 0 otherwise. It is
	// independent of All: `${v//#a/X}` carries both, because one shell reads
	// an anchor after the global spelling too and the rest read the
	// character as the pattern's first byte — see
	// interp.Semantics.GlobalReplacementAnchors, which is where the two
	// readings are told apart.
	Anchor byte
	// Transform is ParamTransform's letter — one of Q E P A a K k L U u.
	// It is a byte rather than a word because it is part of the operator:
	// nothing expands it, and `${x@$op}` is a bad substitution.
	Transform byte

	// HasFlags marks a parenthesized flag group at the front of the
	// expansion — `${(U)x}` — which one dialect's grammar has and the rest
	// call a bad substitution. It is a marker of its own because the group
	// may legally be empty: `${()x}` is `${x}`.
	HasFlags bool
	// Flags is the group's letters, in written order, with any separator
	// arguments stripped: `${(Uq)x}` carries "Uq" and `${(s.:.)x}` "s".
	//
	// The `+` or `-` a `q` ate is stripped too, into QuoteModifier, so that
	// every `-` left in here is the sort flag and nothing has to ask which
	// reading a given one had.
	Flags string
	// QuoteModifier is the `+` or `-` the group's `q` ate — `q-` for minimal
	// quoting and `q+` for the extended form — and 0 when the group has
	// neither. It is not in Flags, because the same two characters name a
	// flag apiece there: `-` is the signed-numeric sort, and `+` is nothing
	// at all.
	//
	// Which of the two readings a written `-` had is settled here, once, by
	// scanParamFlags. Measured on zsh 5.9.2, 2026-09-08, with
	// `b=(-1 -10 -3 2 10)`:
	//
	//	${(o-)b}     -10 -3 -1 2 10   signed, so a lone `-` is a sort flag
	//	${(oq-)b}    -1 -10 -3 10 2   lexical: the `q` ate the `-`
	//	${(oq--)b}   -10 -3 -1 2 10   signed: the *second* `-` is the flag
	//	${(oq+-)b}   -10 -3 -1 2 10   signed: a `q+` had already taken it
	//	${(qU-)v}    A\ B             adjacency is literal, not associative
	//
	// The character is always the one directly behind the group's first `q`;
	// the scan refuses it anywhere else. So a reading that needs its
	// position has it as one past that `q` rather than as a second copy of
	// this rule.
	QuoteModifier byte
	// SplitSep and JoinSep are the arguments of the `s` and `j` flags. An
	// empty SplitSep with an `s` in Flags is meaningful — it splits into
	// characters — which HasFlags plus the letter already distinguish from
	// no `s` at all.
	SplitSep string
	JoinSep  string
	// PadLeft and PadRight are the arguments of the `l` and `r` flags, which
	// pad a word out to a width. Whether either flag was written at all is
	// Flags' question, exactly as it is for `s`: a group may name a width of
	// zero, and a zero width is not the same as no padding — see ParamPad.
	PadLeft  ParamPad
	PadRight ParamPad
	// ShellSplitOpts is the option letters the shell-word split runs with:
	// what the `Z` flag's delimited arguments came to, `${(Z+Cn+)v}`
	// carrying "Cn".
	//
	// It is the *accumulated* set rather than one argument's text, because
	// the group may write the flag more than once and may write its
	// argumentless spelling, `z`, in among them. Measured on zsh 5.9.2, the
	// one shell with the flag, on `$'a # h\nb'`:
	//
	//	${(Z+C+Z+n+)v}   a  b          two `Z` arguments union
	//	${(Z+n+Z+C+)v}   a  b          in either order
	//	${(zZ+n+)v}      a # h  b      a `Z` behind a `z` still counts
	//	${(Z+n+z)v}      a # h ; b     but a `z` behind it clears the set
	//	${(Z+C+zZ+n+)v}  a # h  b      clearing what stands before it only
	//	${(Z+n+Z::)v}    a # h  b      and an empty argument adds nothing
	//
	// So `z` is not "the `Z` flag with no letters" written once and for all:
	// it is a reset, and the reset happens where it is written. Reading the
	// last argument alone — which is what one assignment per `Z` came to —
	// answers the first two rows with `n` only and loses the dropped
	// comment.
	//
	// Empty is meaningful and is not the same as no split at all. `${(Z::)v}`
	// on `a  b` is the value unchanged, double space and all, where
	// `${(z)v}` is `a b` — so an empty option list leaves the flag doing
	// nothing, while `z` splits with no options set. Which of the two a
	// group means is Flags' question: a `z` in it splits, a `Z` in it splits
	// when this is non-empty.
	ShellSplitOpts string
	// MatchIndex is the `I` flag's argument as written — an arithmetic
	// expression naming which match a substring search or a substitution
	// acts on — and empty where the group wrote none. The last one written
	// is the one read.
	MatchIndex string
	// EscapeOpts is the option letters the `g` flag's escape reading runs
	// with: `o` for octal escapes that need no leading zero, `e` for the
	// `\M-x` family, and `c` for `^X`. `${(g:oe:)v}` carries "oe" and the
	// bare `${(g::)v}` carries nothing at all.
	//
	// Accumulated rather than assigned, for the reason ShellSplitOpts is:
	// a group may write the flag twice and the sets union. Measured on zsh
	// 5.9.2, the one shell with the flag, on `X\EY` and `X\101Y`:
	//
	//	${(g::g:e:)v}   the escape character   an empty argument adds none
	//	${(g:e:g::)v}   the escape character   and takes none away
	//	${(g:o:g::)w}   A                      so `o` survives the second
	//
	// Empty is meaningful and is not the same as no `g` at all: `${(g::)v}`
	// reads escapes with no option set, where a group with no `g` reads none.
	// Which of the two it is, is Flags' question.
	EscapeOpts string
	// FlagsErrPos is the 1-based position, counted from the `$`, of the
	// first character the flag group could not read, and 0 when it read
	// cleanly. The error is the interpreter's to report — reached in a
	// branch never taken, it is no error at all, which is measured — so the
	// node carries the position and Src carries the text.
	FlagsErrPos int

	// BareIndexUnclosed says an unbraced `$name` was written with a `[`
	// directly behind it that the word never closes, so the lexer gave the
	// brackets back as text. Set only where the dialect has the construct
	// and the name could carry one.
	//
	// It is a fact about the *word*, not about the expansion, which is why
	// the parser fills it rather than the lexer: a `[` is unclosed only once
	// the word has ended, and scanBareParam has not seen the end of the word
	// when it gives the characters back.
	//
	// The run decides what it means, because the run decides whether the
	// brackets were a subscript at all — see interp.Semantics's
	// BareSubscriptIsASubscript. Measured on zsh 5.9.2, 2026-09-12, with
	// `setopt noglob` so a bad pattern cannot be what is reported, and
	// `a=(xx yy zz)`:
	//
	//	$a[1 2]      invalid subscript   the word ends at the blank
	//	$a[          invalid subscript
	//	x$a[1        invalid subscript   mid-word, so not about the head
	//	"$a[1"       invalid subscript   nor about quoting
	//	$nosuch[1    invalid subscript   nor about the value
	//	${a}[1       `xx yy zz[1`        braced, so not this construct
	//	$a]1[        `xx yy zz]1[`       nothing directly behind the name
	//	$a[$(: ]; echo 2)]  text         a `]` later in the word closes it
	//	setopt ksharrays; $a[   `xx[`    the brackets are not a subscript
	//
	// Rows one to five and row nine are the pair that says it is the axis
	// and the word between them, and row eight is why the test is "the word
	// closes it" rather than "the lexer took it": the lexer gives those
	// characters back too, and that one is not an error in any column.
	BareIndexUnclosed bool

	// FlagsErrTail is the source of the *word* the group stands in, from
	// this expansion's `$` to the end of that word, and is set only where
	// FlagsErrPos is. It is what the report quotes.
	//
	// Measured on zsh 5.9.2, 2026-09-12, and it is the word rather than the
	// line — which is what the issue behind it had recorded (#1647):
	//
	//	print -r -- "[${(Z:x:)v}]"   `${(Z:x:)v}]"`     to the end of the word
	//	echo ${(g:x:)v} tail         `${(g:x:)v}`       and no further
	//	echo A${(Z:x:)v}B ; echo n   `${(Z:x:)v}B`      through the literal
	//	echo "${(!)v}"$'q'tail       `${(!)v}"$'q'tail` across three quotings
	//	echo $( echo ${(!)v} in )    `${(!)v}`          the inner word's end
	//
	// Row two is the discriminating one: a line would have carried ` tail`
	// with it, and a bare expansion would have carried nothing in rows one,
	// three and four.
	//
	// Empty where the word could not be recovered — a word the grammar
	// supplied rather than one a script wrote has no source to slice, and an
	// alias body is lexed apart from the input these offsets count in. The
	// report falls back to the expansion alone, which is what it always said.
	FlagsErrTail string

	// IndexFlags is the parenthesized flag group the subscript opened with,
	// nil when there was none. Index keeps the subscript as written, and the
	// operand behind the group is IndexFlags.Arg — see Subscript, which is
	// what a reading should use.
	IndexFlags *SubscriptFlags

	// IndexRange is the subscript read as a *pair* whose ends each carry a
	// flag group of their own, and nil for every other subscript — including
	// a pair of plain arithmetic ends, which is read from the subscript's
	// text at the run as it always was. IndexFlags is nil where this is set,
	// because the group at the front belongs to the pair's first end rather
	// than to the subscript as a whole.
	//
	// Index still keeps the whole subscript as written. See SubscriptRange.
	IndexRange *SubscriptRange

	// IndexDots is the subscript read as the two ends of a `lo..hi` range,
	// split at the first `..` the source wrote, and nil for every other
	// subscript. Only a grammar with [Dialect.SubscriptDotRange] fills it.
	//
	// Split while reading rather than at the run because the separator has to
	// have been *written*: measured on ksh93u+ 2012-08-01, `x=1..3;
	// ${a[$x]}` is the arithmetic refusal `invalid character in expression`,
	// where `${a[1..3]}` and `${a["1..3"]}` are both the range. Index still
	// keeps the whole subscript, so any reading that does not know the range
	// sees the text it always saw. See interp/dotrange.go.
	IndexDots *SubscriptRange

	// IndexText is the subscript as it was written, before any expansion —
	// the text between the brackets, and empty where there were none.
	//
	// The same field Assign carries and for the same reason: a refusal that
	// quotes a subscript back quotes what was *typed*, and by the time it is
	// known the word has been expanded. See Assign.IndexText.
	//
	// The last subscript's, as Index is. A chain's earlier links are in
	// Leading and none of them reaches a refusal that names one.
	IndexText string

	// Leading holds the subscripts written *before* Index, in written order,
	// where the grammar lets several be chained: `${m[k][2]}` carries `k`
	// here and `2` in Index.
	//
	// Index is the last one and not the first, which looks backwards and is
	// the whole point. Every question anything asks about a subscripted
	// expansion — whether it is the whole array, whether it is a range, how
	// many fields it makes, whether `${#…}` is a count or a width — is a
	// question about the *final* subscript, because that is the one whose
	// result the expansion is. The leading ones only say what it is read
	// against. Keeping the final one where a single subscript has always
	// lived means every one of those readings answers a chain correctly
	// without being told chains exist; putting the first one there would
	// have needed each of them found and changed, and the one that was
	// missed would have answered a plausible value.
	Leading []LeadingIndex

	// TildeFlags is how many `~` characters were written between the `${`
	// and the rest of the expansion — `${~x}` carries 1 and `${~~x}` carries
	// 2. Zero is the ordinary expansion.
	//
	// A count and not a bool because parity is the meaning: an odd number
	// makes the result eligible for tilde expansion and filename generation
	// and an even one refuses it, both regardless of the option that would
	// otherwise decide, which is measured. Keeping the count also lets the
	// printer write the span back exactly as written.
	TildeFlags int

	// SplitFlags is how many `=` characters were written in the same slot —
	// `${=x}` carries 1 and `${==x}` carries 2. Zero is the ordinary
	// expansion.
	//
	// A count for the same reason TildeFlags is one: parity is the meaning.
	// An odd number splits the substituted value into words on `IFS` and an
	// even one refuses to, both regardless of the option that would
	// otherwise decide, which is measured.
	//
	// Separate from TildeFlags rather than one run of "flag characters",
	// because the two decide different questions and a script writes both:
	// `${=~g}` and `${~=g}` are the same expansion, and each half has to be
	// counted on its own for parity to mean anything.
	SplitFlags int

	// RcExpandFlags is how many `^` characters were written in the same
	// slot — `${^x}` carries 1 and `${^^x}` carries 2. Zero is the ordinary
	// expansion.
	//
	// A count for the reason TildeFlags and SplitFlags are counts: parity is
	// the meaning. An odd number distributes the word the expansion stands
	// in over the elements the expansion came to — `a=(1 2); x${^a}y` is
	// `x1y x2y` where `x${a}y` is `x1 2y` — and an even one refuses to, both
	// regardless of the `RC_EXPAND_PARAM` option that would otherwise
	// decide, which is measured.
	//
	// Its own field rather than a third `~`/`=` counter for the reason those
	// two are separate from each other: the three decide three different
	// questions and a script writes more than one of them, `${=^a}` and
	// `${^=a}` being the same expansion, so each has to be counted on its
	// own for parity to mean anything.
	RcExpandFlags int

	// SetTest marks a `+` written between the `${` and the parameter —
	// `${+name}` — which asks whether the parameter is set and substitutes
	// `1` or `0` rather than its value.
	//
	// A bool and not a count, where TildeFlags is a count: `${++x}` is a bad
	// substitution, measured, so there is no doubled spelling for a parity
	// to be about.
	//
	// It is only the answer when the expansion carries no operator.
	// Measured: `${+v#a}` on `abc` is `bc`, `${+v:-x}` on an unset `v` is
	// `x`, and `${+v=w}` assigns — with an operator written the `+` has no
	// effect at all rather than being refused.
	SetTest bool

	// Bad marks an expansion whose operator the grammar did not recognize,
	// in a dialect that diagnoses that when the expansion is reached rather
	// than when it is read. Src holds the inside of the braces for the
	// report; every other field on a Bad node is meaningless — except Name
	// and Index, which are read before the operator is and stay filled in.
	Bad bool
	// BadTransform narrows Bad to the `@` family in a grammar that *has* the
	// family: the operator was read as `@` and what followed it is not one
	// of the letters. Every other unreadable operator leaves this false,
	// including `@` in a grammar without the family, where the whole
	// construct is unknown rather than the letter.
	//
	// The distinction is not cosmetic. Where the family exists, a bad letter
	// is a failure of the *expansion* — checked against the value, at the
	// point the value is read — and it carries the status a failed expansion
	// carries, while every other unreadable operator is a failure to read
	// the word. Measured: the two exit differently from the same invocation.
	BadTransform bool
	// Src is the raw text between the braces, kept for the diagnostic.
	Src string

	// RefusedAtExpansion is a *parse* failure this dialect raises when the
	// word is expanded rather than while the word is read.
	//
	// Bad next door is the other deferral and a different one: that node is
	// an expansion the grammar could not read, reported by the runner in the
	// shell's own bad-substitution wording. This one is the failure the
	// parser already built — kind, token, tail and all — carried past the
	// parse so that the same sentence is written at the same shape, one
	// stage later.
	//
	// Asked only of a flag group in the one dialect that defers it; see
	// Dialect.FlagGroupRefusedAtExpansion for the measurement and for why
	// every *other* unreadable expansion in that shell is refused while
	// reading.
	RefusedAtExpansion *Error

	Start Pos
	Stop  Pos
}

// Pos returns where the expansion starts.
func (p *ParamExpr) Pos() Pos { return p.Start }

// End returns where the expansion ends.
func (p *ParamExpr) End() Pos { return p.Stop }

// ParamPad is one padding flag's arguments: the width and the two optional
// fill strings of `${(l:expr::string1::string2:)x}` and of its `r` mirror.
//
// The two Set fields are the reason this is a struct rather than three
// strings. Whether a fill was *written* is a distinction the shell keeps,
// measured on zsh 5.9.2 with `v=ab` and `IFS=.`:
//
//	${(l:5:)v}         `   ab`   no string1: the padding is spaces
//	${(l:5:::)v}       `...ab`   string1 written empty: IFS's first character
//	${(l:5::x:::)v}    `xx.ab`   string2 written empty: the same character,
//	                             inserted once against the value
//	${(l:5::x:)v}      `xxxab`   no string2: nothing is inserted
//
// So an absent fill and an empty one are different answers, and only under a
// default IFS do they agree.
//
// The slots survive a flag written twice, which is also measured: with
// `v=ab`, `${(l:3::x::y:l:5:)v}` is `xxyab` and `${(l:3::x::y:l:5::z:)v}` is
// `zzyab`. So a later `l` sets the width always and each fill only where it
// wrote one — the fields are three slots the group fills in, rather than one
// argument list the last flag replaces.
type ParamPad struct {
	// Width is the field width as written. It is an arithmetic expression
	// rather than a number — `${(l:COLUMNS-1:)x}` and `${(l:$n:)x}` are both
	// in reach on this machine — so the text is kept and evaluated when the
	// expansion runs.
	Width string
	// Fill is `string1`, repeated as often as needed to fill the space.
	Fill string
	// Insert is `string2`, laid once directly against the word before Fill
	// produces the rest.
	Insert string
	// FillSet and InsertSet report whether the group wrote that argument at
	// all, empty or not.
	FillSet   bool
	InsertSet bool
}

// specialParams are the one-character parameters that are not names.
const specialParams = "@*#?-$!0123456789"

// refuseAFlagGroup refuses the flag group src opens, in a grammar without the
// group. The whole expansion is a bad substitution there, and *when* that is
// said follows the same split every other unreadable expansion follows: one
// dialect refuses while reading, the rest defer to the run — measured, a flag
// group in a branch never taken is never diagnosed there.
func (p *Parser) refuseAFlagGroup(e *ParamExpr, src string, start Pos) {
	if !p.dialect.BadSubstitutionAtParseTime {
		e.Bad, e.Src = true, src
		return
	}
	first := p.err == nil
	p.failKind(ErrBadSubstitution, "unknown operator in ${%s}", src)
	pe, isErr := errors.AsType[*Error](p.err)
	if !isErr || !first {
		return
	}
	pe.Token = "("
	// The dialect that refuses here quotes the rest of the
	// word back rather than the `(`, and only newWord knows
	// where the word ends — see Error.FlagGroupWordTail.
	//
	// The word's *first* group and no later one: what that
	// shell quotes back runs from the first group's `)` and
	// carries every later group in it as text, so `${(U)x}${(U)y}`
	// is `x}${(U)y}` and never `y}`. The refusal was carried
	// past the parse, so nothing else says a group has been
	// seen in this word — flagGroupAt does.
	if p.flagGroupAt == 0 {
		p.flagGroupAt = start.Offset + 1
		p.blameTheFlagGroup(pe, src, start)
	}
	if p.dialect.FlagGroupRefusedAtExpansion {
		// The same failure, carried past the parse instead
		// of ending it: the shell that defers this one still
		// refuses every other unreadable expansion where it
		// stands, so the deferral is the group's and not the
		// brace's. See
		// Dialect.FlagGroupRefusedAtExpansion for the rows
		// and for the branch-never-taken control.
		e.RefusedAtExpansion, p.err = pe, nil
	}
}

// blameTheFlagGroup settles what the refusal of the first flag group in a word
// is blamed on: the token its text stopped at, where that shell cannot read
// the text, and otherwise the rest of the word from the group's `)`.
func (p *Parser) blameTheFlagGroup(pe *Error, src string, start Pos) {
	n := flagGroupClose(src)
	if n < 0 {
		return
	}
	// And a group whose text that shell cannot read
	// is blamed on the token it stopped at instead.
	if tok := flagGroupBodyRefusal(src[1:n]); tok != "" {
		pe.Token = tok
	} else {
		p.flagTailFrom = start.Offset + int32(len("${")+n+1)
	}
}

// refuseIndirection refuses `${!name}` in a dialect without indirection.
// Refused rather than guessed: ksh93 accepts this and means something else, so
// a dialect without it cannot pretend.
func (p *Parser) refuseIndirection(e *ParamExpr, src string) {
	if p.dialect.IndirectionRefusedAtExpansion {
		// Carried past the parse instead of ending it, which is
		// what every other unreadable expansion in this grammar
		// does — measured with `set -n`, where `{ echo "${!x}"; }`
		// is silent and `echo "${!x}"` is not. See
		// [Dialect.IndirectionRefusedAtExpansion].
		e.Bad, e.Src = true, src
		return
	}
	p.failKind(ErrBadSubstitution, "${!name} is not available in this dialect")
}

// refuseAMissingName refuses an expansion with no parameter name in it, where
// nothing in front of the name lets it be absent. s is what stands where the
// name belonged.
func (p *Parser) refuseAMissingName(e *ParamExpr, src, s string) {
	if !p.dialect.BadSubstitutionAtParseTime {
		// The majority defers an unreadable expansion to the run, the
		// same way an unknown operator is deferred: a `${%x}` in a
		// branch never taken is not an error at all.
		e.Bad, e.Src = true, src
		return
	}
	first := p.err == nil
	p.failKind(ErrBadSubstitution, "expected a parameter name in ${%s}", src)
	// Only the failure this raised: an earlier one in the same word has
	// already said what the line is refused for, and naming this one's
	// character on it put the last refusal's token on the first one's
	// sentence — `"${:-a}${%x}"` blamed `%` where ksh93 blames `:`.
	if pe, isErr := errors.AsType[*Error](p.err); isErr && first {
		// The character standing where the name belonged, for the one
		// dialect that words this as a syntax error naming the token —
		// left empty, it printed `' unexpected.
		//
		// With nothing at all between the braces the character standing
		// there is the brace that closed them: measured, `${}` in ksh93
		// is `syntax error at line 1: `}' unexpected`, naming the `}`
		// rather than the nothing in front of it.
		pe.Token = "}"
		if s != "" {
			pe.Token = firstRune(s)
		}
	}
}

// paramSubscripts reads the subscripts written at the front of s into e and
// answers what is left. See parseParamExp.
func (p *Parser) paramSubscripts(e *ParamExpr, s string, start Pos, q Quoting, bare bool) string {
	// A loop rather than one read, because a grammar with
	// ChainedSubscript writes several: `${m[k][2]}` is the value under
	// `k` and then the second character of it. Without the flag the loop
	// runs once and the second bracket is left unconsumed, which is what
	// makes the whole expansion a bad substitution in the four grammars
	// that call it one.
	for strings.HasPrefix(s, "[") {
		i := closingBracket(s, p.dialect.SubscriptQuoteProtectsTheClosingBracket)
		if i <= 0 {
			break
		}
		inner := s[1:i]
		// A `<(` between the brackets is the arithmetic `<` and a
		// grouping rather than a substitution, which the *text* reading
		// below deliberately does not do: see BareIndexText, and
		// ProcSubstInSubscriptAsText for the rows.
		idx := ProcSubstInSubscriptAsText(
			p.wordFrom(inner, start, Unquoted),
			true,
			p.dialect.ProcSubstInSubscriptIsReprinted,
		)
		g, rng := p.paramSubscriptFlags(inner, start)
		if e.Index != nil {
			// The one already read is not the last after all — see
			// Leading, which is where every subscript but the final one
			// goes.
			e.Leading = append(e.Leading, LeadingIndex{
				Index: e.Index, Flags: e.IndexFlags,
				Range: e.IndexRange, Text: e.IndexText,
			})
		}
		e.Index, e.IndexFlags, e.IndexRange, e.IndexText = idx, g, rng, inner
		markInsideASubscript(idx, e.EnclosedInDoubleQuotes)
		if g != nil {
			markInsideASubscript(g.Arg, e.EnclosedInDoubleQuotes)
		}
		e.IndexDots = nil
		if p.dialect.SubscriptDotRange && rng == nil && g == nil {
			e.IndexDots = dotRangeOf(idx)
		}
		if bare {
			// The same brackets read the other way: as the text they
			// would be if nothing here had taken them for a subscript.
			// Both readings are kept because the choice between them is
			// not the grammar's — see the field.
			//
			// Lexed in the expansion's own quoting, so what is inside is
			// performed exactly as the surrounding word would perform
			// it: `$a[$b]` where the brackets are text still expands the
			// `$b` between them, measured.
			e.BareIndexText = p.wordFrom(s[:i+1], start, q)
		}
		s = s[i+1:]
		if !p.dialect.ChainedSubscript {
			break
		}
	}
	return s
}

// paramSubscriptFlags reads the flag group or the pair of ends at the front of
// a subscript's text, in a grammar that has them.
func (p *Parser) paramSubscriptFlags(inner string, start Pos) (*SubscriptFlags, *SubscriptRange) {
	if !p.dialect.ArraySubscriptFlags {
		return nil, nil
	}
	// The pair is asked about first, because the group at the
	// front of `(r)l,(r)o` is the *first end's* and reading it
	// as the whole subscript's is what left the second one
	// inside its operand.
	if pair, isPair := p.subscriptRange(inner, start); isPair {
		return nil, pair
	}
	if group, rest, isGroup := scanSubscriptFlags(inner); isGroup {
		// The operand is lexed as a word of its own, so a
		// substitution inside it is performed exactly as one in
		// the subscript would be: `${path[(re)${ZPFX}/bin]}` is
		// the whole of why this construct is worth having.
		group.Arg = p.wordFrom(rest, start, Unquoted)
		return group, nil
	}
	return nil, nil
}

// elementMemberPath reads the dotted member path written after an element's
// last subscript into e and answers what is left of s.
func elementMemberPath(e *ParamExpr, s string) string {
	if member, rest := memberPath(s, true); member != "" {
		e.Member = member
		return rest
	}
	if e.Indirect && strings.HasPrefix(s, ".") && (s == ".@" || s == ".*") {
		// `${!a[1].@}` — the names under the element, where the dot
		// is the whole path and the `@` is the prefix form. The
		// memberPath scan declines a dot with nothing readable after
		// it, which is right for an assignment and is exactly this
		// row on the reading side.
		e.Member = "."
		return s[1:]
	}
	return s
}

// parseParamExp parses the text between `${` and `}`.
//
// The lexer already found the matching brace, tracking quoting so a `}` inside
// quotes did not end it early, so src here is exactly the inside.
//
// bare says the expansion was written without braces, which is Span.Bare. It
// is read for two things: the subscript such an expansion carries is recorded
// as text as well as as a subscript, because a run-time answer decides which
// of the two it is (see ParamExpr.BareIndexText), and the spelling itself is
// kept on the node, because one refusal writes the `$` back only for it (see
// ParamExpr.Bare).
func (p *Parser) parseParamExp(src string, start Pos, q Quoting, bare bool) *ParamExpr {
	e := &ParamExpr{Start: start, Stop: start, Bare: bare, EnclosedInDoubleQuotes: q == DoubleQuoted}
	s := src

	if strings.HasPrefix(s, "(") {
		if !p.dialect.ParamExpansionFlags {
			p.refuseAFlagGroup(e, src, start)
			return e
		}
		s = p.scanParamFlags(e, src)
		if e.FlagsErrPos > 0 {
			return e
		}
	}

	// A run of `~`, `=` and `^` stands between the flag group and everything
	// else, which is where the shell that has them puts them: `${(U)~g}`
	// reads, `${~(U)g}` is a bad substitution, and `${(U)~#g}` is a length —
	// so after the group and in front of the `#` below. The three characters
	// share the slot and are interchangeable within it, measured: `${=~g}`
	// and `${~=g}` are the same expansion, and so are `${=^a}` and `${^=a}`.
	//
	// In front of the `#` is what keeps `${#=word}` the assignment it is in
	// that shell — `$#` with a default assigned to it — rather than a
	// length with a flag inside it.
scan:
	for s != "" {
		switch {
		case p.dialect.ParamTildeFlag && s[0] == '~':
			e.TildeFlags++
		case p.dialect.ParamSplitFlag && s[0] == '=':
			e.SplitFlags++
		case p.dialect.ParamRcExpandFlag && s[0] == '^':
			e.RcExpandFlags++
		default:
			break scan
		}
		s = s[1:]
	}

	// A `+` stands after that run and in front of everything else: measured,
	// `${~+x}` reads and `${+~x}` does not, `${(t)+x}` reads and `${+#x}`
	// does not — and `${#+x}` is not this construct at all but the `$#`
	// parameter with an alternate word.
	//
	// What may follow it is a name or a positional and nothing else, which
	// is checked here rather than after the name scan: `${+#v}` would
	// otherwise be read as a length over a set test, and the shell that has
	// the construct calls it a bad substitution. Deferred to the run like
	// every other unreadable expansion in this grammar — measured, `${+?}`
	// inside a branch never taken is no error at all.
	if p.dialect.ParamSetTestFlag && strings.HasPrefix(s, "+") {
		e.SetTest = true
		s = s[1:]
		if !p.setTestNameStarts(s) {
			e.Bad, e.Src = true, src
			return e
		}
	}

	switch {
	case strings.HasPrefix(s, "#") && len(s) > 1 &&
		!hashIsTheParameter(s[1:], p.dialect.NamelessParamExpansion,
			p.dialect.ParamLengthOverASpecialNameIsFinal,
			p.dialect.ParamLengthBareOperatorIsTheParameter):
		e.Length = true
		s = s[1:]
	case strings.HasPrefix(s, "!") && len(s) > 1 && p.bangNameCarriesOn(s[1:]):
		// Only a `!` that could begin a name is indirection: with an
		// operator right after it, the `!` is the parameter — `${!:+set}`
		// is `$!` with `:+` applied, in every column of the panel.
		//
		// Which characters carry a name on is the dialect's to say and not
		// this file's, and the set used to be written here as `:-+=?`, which
		// was one partition standing in for three. See
		// [Dialect.ParamBangNameContinues] for the seven columns measured a
		// character at a time (#3966).
		if !p.dialect.ParamIndirection {
			p.refuseIndirection(e, src)
			return e
		}
		e.Indirect = true
		s = s[1:]
	}

	// What may stand here is decided in one place, and it is not this one:
	// scanNestedExpansion returns false for anything that is not a
	// substitution. A prefix test here as well was a second copy of the same
	// rule, and mutants that widened *this* one were unobservable because
	// the other still refused — which is how the duplication was found.
	// Whether a quote was *written* in front of the inner, which the span's
	// own Quoting cannot say: an inner inherits the quoting of whatever
	// encloses the whole expansion, so `"${#${v}}"` and `${#"${v}"}` both
	// carry DoubleQuoted and only the source text tells them apart.
	innerQuoteWritten := s != "" && (s[0] == '"' || s[0] == '\'')
	if p.dialect.NestedParamExpansion {
		if inner, rest, ok := p.scanNestedExpansion(s, start, q); ok {
			// Src as well as the node: a diagnostic about a nested expansion
			// names the text it was written as, and there is no parameter
			// name here for it to name instead.
			e.Inner, s, e.Src = inner, rest, src
		}
	}

	if e.Inner == nil {
		e.Name, s = scanParamName(s, &p.dialect)
	}

	// A length over `$!` is a shape one dialect will not have, even though
	// `$!` reads there and every other special name behind the same `${#`
	// does too. Checked here rather than in hashIsTheParameter because there
	// is no second reading to choose between: the `#` is the length prefix
	// under both values of the flag, and what the flag decides is whether the
	// expansion exists at all. Deferred to the run like every other
	// unreadable expansion in this grammar — measured, `${#!}` inside a
	// branch never taken is no error at all in the shell that refuses it.
	// See [Dialect.ParamLengthRefusesTheBangName].
	if p.dialect.ParamLengthRefusesTheBangName && e.Length && e.Name == "!" {
		e.Bad, e.Src = true, src
		return e
	}
	// A length over a *quoted* inner is refused, where the same inner without
	// the quotes is measured. Only the one grammar with nested expansions can
	// write it, so this is a rule of the construct rather than a flag: it is
	// not a disagreement anybody else has an answer to.
	//
	// Measured on zsh 5.9.2, 2026-09-12, with `v=abc`:
	//
	//	${#${v}}            3   the inner unquoted
	//	${#$(echo a b)}     2   a substitution, and a *count* of its fields
	//	${#"${v}"}          bad substitution
	//	${#"$(echo ab)"}    bad substitution
	//	${#"${v[@]}"}       bad substitution
	//	${(@f)"$(echo ab)"} ab  and the idiom the quotes exist for is fine
	//
	// Deferred to the run like every other unreadable expansion in this
	// grammar, which is measured too: the same characters inside an `if
	// false` branch are no error at all there. This shell answered `3` and
	// `1` to the refused rows, which is a plausible value at status 0 and is
	// the shape this surface's refusals exist to prevent (#2326).
	// The quote has to have been *written* here: an inner inherits the
	// quoting of whatever encloses the expansion, so a span's Quoting would
	// refuse `"${#${v}}"` as well — which zsh answers with `3`.
	if e.Length && e.Inner != nil && innerQuoteWritten {
		e.Bad, e.Src = true, src
		return e
	}
	if e.Name == "" && !e.HasFlags && e.TildeFlags == 0 && e.SplitFlags == 0 &&
		e.RcExpandFlags == 0 && e.Inner == nil && !p.dialect.NamelessParamExpansion {
		p.refuseAMissingName(e, src, s)
		return e
	}
	// With a flag group the name may be empty — `${(U)}` is an empty string
	// and `${(%):-%x}` is all operator — so an operator may still follow.
	// A tilde run relaxes it the same way, and so do an `=` run and a `^`
	// run: `${~}`, `${=}` and `${^}` are the empty string too.
	//
	// NamelessParamExpansion relaxes it with none of those in front of it,
	// which is what the group was standing in for: `${(%):-%x}` read here
	// only because the group happened to be present, and `${:-%x}` did not,
	// so the group was gating a reading it has nothing to do with. With the
	// flag the name may simply be absent, and the group is back to deciding
	// only how the result is rendered — measured, `${(U):-abc}` is `ABC` and
	// `${:-abc}` is `abc`, the same reading with and without it.

	// `${!name@}` and `${!name*}` are the names beginning with name, not a
	// value at all. Only after `!`, and only when the whole rest is the one
	// character — `${!name@U}` is an operator on an indirection and not this.
	if e.Indirect && p.dialect.ParamIndirectionPrefixListing && (s == "@" || s == "*") {
		e.Prefix = s[0]
		return e
	}

	// A subscript after a nested expansion is read here and refused by name
	// at the run, rather than left unconsumed: leaving it would make the
	// operator scan fail and call the whole thing a bad substitution, which
	// says the grammar cannot read what the grammar plainly can.
	if p.dialect.ArraySubscript && strings.HasPrefix(s, "[") &&
		(e.Inner != nil || p.subscriptableName(e.Name)) {
		s = p.paramSubscripts(e, s, start, q, bare)
		// A dotted member path after the last subscript names a member of
		// the compound the element holds — `${a[1].p}`. Read here rather
		// than in the name scan because the name scan is long since past:
		// `a` ended at the `[`, and the dot behind the `]` has nothing left
		// to run on. See Member.
		if e.Index != nil && p.dialect.DottedName {
			s = elementMemberPath(e, s)
		}
	}
	// The prefix form again, now that a subscript and a member path have been
	// taken off: `${!a[1].@}` reaches here with the `@` alone left, where
	// `${!a@}` reached the test above with it. One rule, asked at both places
	// a name can end — the dialect flag included, or the spelling would be
	// half there for the shell that has the indirection and not this.
	if e.Indirect && p.dialect.ParamIndirectionPrefixListing && (s == "@" || s == "*") {
		e.Prefix = s[0]
		return e
	}
	if s == "" {
		return e
	}

	op, rest, ok := p.scanParamOp(s, e)
	if ok && e.Length && !p.dialect.ParamLengthTakesAnOperator {
		// `${#v#a}` is a bad substitution in four of the five: the length
		// takes no operator there. Marked and deferred rather than failed,
		// in every dialect — measured, none of the four decides this while
		// reading, so `${#v#a}` in a branch never taken is not an error at
		// all. That includes the one grammar that *does* refuse an unknown
		// operator early, which is why BadSubstitutionAtParseTime is not
		// consulted here; the `@` family above is deferred by it for the
		// same measured reason.
		//
		// After the operator scan rather than before it, so a `#` that is
		// not an operator at all cannot be mistaken for one: `${#v}` never
		// reaches this, and neither does `${#a[@]}`.
		e.Bad, e.Src = true, src
		return e
	}
	if !ok {
		if !p.dialect.BadSubstitutionAtParseTime || s[0] == '@' ||
			p.dialect.BadSubstitutionAfterAFixedNameIsDeferred && fixedNameDefers(e, s[0]) {
			// The majority defers: the node is kept, marked, and diagnosed
			// only if the expansion is ever reached — an unrecognized
			// operator in a branch never taken is not an error at all.
			//
			// The `@` family is deferred even by the one grammar that
			// otherwise refuses while reading. Measured: ksh93 reads
			// `${x@Q}` in a branch never taken without complaint and calls
			// it `${x@Q}: bad substitution` only when the expansion is
			// reached, while `${x^^}` in the same branch is a parse-time
			// syntax error there.
			//
			// A grammar that *has* the family marks the narrower failure on
			// the node as well: there the letter is the only thing wrong,
			// and the run decides what to do about it against the value.
			e.Bad, e.Src = true, src
			e.BadTransform = p.dialect.ParamTransformations && s[0] == '@'
			return e
		}
		// The operator itself travels with the failure: one dialect does not
		// call this a bad substitution at all, but a syntax error naming the
		// character it could not read.
		first := p.err == nil
		p.failKind(ErrBadSubstitution, "unknown operator in ${%s}", src)
		// Only the failure this raised, as above.
		if pe, isErr := errors.AsType[*Error](p.err); isErr && first {
			pe.Token = firstRune(s)
			// And whether what stood in the name position was a second
			// expansion, which one dialect blames a character of its own
			// for. Recognized *here* rather than from `src` because the
			// name scan is what says the `$` was taken as the parameter:
			// `${${v}}` leaves a `{` where an operator belongs and
			// `${x${v}}` does not reach this at all with the same two
			// characters in it. See Error.NestedInTheNamePosition.
			pe.NestedInTheNamePosition = e.Name == "$" && strings.HasPrefix(s, "{")
		}
		return e
	}
	e.Op = op
	p.fillParamArgs(e, rest, start, q)
	return e
}

// subscriptableName reports whether the parameter just named may carry a
// subscript in this grammar.
//
// A name always may, where the grammar has subscripts at all. A parameter that
// is *not* a name — `@`, `*`, `0`, a positional digit, `?`, `-`, `$` — needs
// the flag: one shell reads `${@[1]}` as a positional parameter and the rest
// of the panel refuse the expansion outright. Leaving the bracket unconsumed
// is what produces that refusal, in each grammar's own words and at each
// grammar's own moment.
//
// A name that *begins* with a dot is a name too, in the grammar where a dot is
// a name character: `${.sh.match[1]}` is the second capture of the last `=~`
// and `${#.sh.pipestatus[@]}` a count, and both are ordinary subscripted
// expansions in ksh93u+ 2012-08-01, as is `${.[0]}`. isParamName looks only at
// the first byte, so a dotted name read as a name everywhere else and as a
// special parameter here, and the bracket was left for the word to refuse as
// a syntax error (#2916). A name a dot *follows* — `${c.a[0]}` — already read.
func (p *Parser) subscriptableName(name string) bool {
	// And a name opening with a letter past ASCII, where the dialect lets a
	// name hold one (#7996): measured on ksh93u+ under `LC_ALL=en_US.UTF-8`,
	// `typeset -a é=(2 3); echo ${é[1]}` is `3` where this was a syntax error.
	if isParamName(name) || (p.dialect.DottedName && strings.HasPrefix(name, ".")) ||
		p.dialect.wideNameAt(name) > 0 {
		return true
	}
	return p.dialect.SpecialParamSubscript
}

// isParamName reports whether a parameter was spelled as a name rather than as
// one of the specials or a positional number. `${10[1]}` is a positional
// parameter in the shells that read two digits there, so a run of digits is
// not a name however long it is.
func isParamName(name string) bool {
	if name == "" {
		return false
	}
	c := name[0]
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// paramFlagArgs says how many delimited arguments a flag letter may read:
// the separators of `s` and `j`, the width and two fills of the padding
// pair, and the argument groups of the grouping flags — scanned so the
// group's closing parenthesis is still found even for the letters the
// interpreter refuses.
var paramFlagArgs = map[byte]int{
	's': 1, 'j': 1, 'g': 1, 'I': 1, 'Z': 1, '_': 1, 'l': 3, 'r': 3,
}

// paramFlagChars is every character the flag group may carry, taken from the
// vendor manual's inventory. Reading the full alphabet and refusing the
// unimplemented members at run time keeps the two failure shapes apart: a
// character outside this set is an "error in flags" with a position, which
// is measured, and a letter inside it that this interpreter does not carry
// is refused by name.
//
// `x` is not in it either. No zsh 5.9.2 flag has that letter: `${(x)a}` is
// `error in flags near position 4` there, and `${(l:3:x:)a}` is position 8,
// the `x`, because a fill has to follow the width's closing delimiter
// directly. With `x` in the set, the first was refused by name as
// unimplemented, and the second blamed the `:` after it (#6114).
//
// `=` and `^` are not in it, though they are expansion modifiers outside the
// group (`${=x}`, `${^x}`): measured 2026-10-04 on zsh 5.9.2, `${(=)x}` and
// `${(^)x}` are both `error in flags near position 4`, and `${(v=2; echo x)}`
// is position 5 — the `=` — where reading it as a flag moved the blame on to
// the `2`.
const paramFlagChars = "#%@AabcCDefFgiIjklLmMnNoOpPqQrRsStuUvVwWXzZ0~*BE-+_"

// scanParamFlags reads the parenthesized group src opens with, filling the
// flag fields, and returns the text after the closing parenthesis.
//
// On a character it cannot read it records the 1-based position counted
// from the `$` — position 4 is the first character inside the parentheses —
// because the report belongs to the run and not to the read: a bad flag in
// a branch never taken is diagnosed nowhere, which is measured. Running out
// of text before the closing parenthesis is the same failure at the
// position just past the end, which is where the expansion's `}` stands.
// Measured 2026-10-05 on zsh 5.9.2 (#6114): `${(Q}` errors at 5, `${(Qz}` at
// 6, `${(j.a.}` at 8 and `${(l:3:}` at 8, each the `}`.
func (p *Parser) scanParamFlags(e *ParamExpr, src string) string {
	e.HasFlags = true
	e.Src = src
	i := 1
	// The state the `q` modifier's grammar needs, carried as the group is
	// read: the last flag character and where it stood, how many `q` have
	// been seen, and whether a `q-` has been taken.
	//
	// Measured on zsh 5.9.2, 2026-09-08, every row of it — the accepted
	// spellings and the refused ones alike, since a grammar is only pinned
	// by what it turns away:
	//
	//	${(q-)v}    minimal      the modifier is the character behind the `q`
	//	${(q+)v}    extended
	//	${(oq-)b}   minimal      and the `q` need not open the group
	//	${(-q-)v}   minimal      a `-` in front of it is the sort flag
	//	${(qU-)v}   plain `q`    adjacency is literal, not associative
	//	${(q--)v}   minimal      the second `-` is the sort flag
	//	${(q+-)w}   extended     and so is the one behind a `q+`
	//	${(+)v}     error at 4   a `+` on its own is no flag at all
	//	${(U+)v}    error at 5   nor is one behind any other letter
	//	${(q-+)v}   error at 6   nor one behind the modifier
	//	${(qq-)v}   error at 5   only the group's *first* `q` takes one,
	//	${(qq+)v}   error at 5   and the position reported is that `q`'s
	//	${(qoq-)v}  error at 6   wherever in the group it stands
	//	${(q-q)v}   error at 6   a `q-` group takes no further `q`,
	//	${(q-Uq)v}  error at 7   adjacent or not
	//	${(q+q)v}   read         where a `q+` group does — which is the one
	//	${(q+Uq)v}  read         asymmetry, and it is measured, not derived
	//
	// The two `q+` rows the scan lets through are answered by that shell
	// with a spelling that does not read back — `${(q+q)u}` on `has'quote`
	// is `'has'quote'` — so the interpreter refuses them by name rather
	// than reproducing them. This scan's job is the grammar; what a legal
	// group means is not its question.
	prev, prevAt, qSeen, minusTaken, bSeen := byte(0), 0, 0, false, false
	for i < len(src) {
		c := src[i]
		if c == ')' {
			return src[i+1:]
		}
		if strings.IndexByte(paramFlagChars, c) < 0 {
			e.FlagsErrPos = i + 3
			return ""
		}
		switch c {
		case '+', '-':
			switch {
			case prev == 'q' && qSeen == 1:
				// The modifier. It is kept off Flags so that every `-` left
				// there is the sort flag and no later reading has to ask.
				e.QuoteModifier = c
				minusTaken = minusTaken || c == '-'
				prev, prevAt = c, i
				i++
				continue
			case prev == 'q':
				e.FlagsErrPos = prevAt + 3
				return ""
			case c == '+':
				e.FlagsErrPos = i + 3
				return ""
			}
			// Anywhere else a `-` is the signed-numeric sort flag.
		case 'q':
			if minusTaken || bSeen {
				e.FlagsErrPos = i + 3
				return ""
			}
			qSeen++
		case 'b':
			// `b` and `q` are one family and a group may write one member of
			// it once. Measured on zsh 5.9.2, 2026-09-10, and the position
			// reported is always the *second* member's own:
			//
			//	${(bq)v}    error at 5   the `q` behind a `b`
			//	${(qb)v}    error at 5   the `b` behind a `q`
			//	${(bb)v}    error at 5   a second `b`
			//	${(bUq)v}   error at 6   adjacency has nothing to do with it
			//	${(qUb)v}   error at 6
			//	${(bUb)v}   error at 6
			//	${(q-b)v}   error at 6   a modifier does not spend the `q`
			//	${(q+b)v}   error at 6
			//	${(qqqb)v}  error at 7   nor does a repeat
			//	${(j:x:bq)a} error at 9  the count is of source characters
			//	${(bQ)v}    read         `Q` is not in the family
			//	${(b-)v}    read         and the `-` behind a `b` is the sort
			//	                         flag, exactly as it is anywhere else
			//
			// Reported here rather than by the interpreter because it is the
			// grammar that turns it away: the group means nothing, which is
			// this scan's kind of failure and not a refusal by name.
			if bSeen || qSeen > 0 {
				e.FlagsErrPos = i + 3
				return ""
			}
			bSeen = true
		}
		e.Flags += string(c)
		prev, prevAt = c, i
		if c == 'z' {
			// The argumentless spelling of the shell-word split *clears* the
			// option letters written in front of it, which is measured and is
			// the whole reason this stands in the letter loop rather than
			// being read off Flags later: only here is the written order of a
			// `z` and a `Z` argument still known. See ShellSplitOpts.
			e.ShellSplitOpts = ""
		}
		i++
		argMax := paramFlagArgs[c]
		var open string
		for n := 0; n < argMax && i < len(src); n++ {
			if n == 0 {
				if src[i] == ')' {
					// An argument-taking flag with no argument: the group
					// cannot mean anything, and the failure points at the
					// parenthesis that arrived instead.
					e.FlagsErrPos = i + 3
					return ""
				}
				open = src[i : i+p.flagDelimiterLength(src[i:])]
			} else if !strings.HasPrefix(src[i:], open) {
				// The optional later arguments arrive only behind the same
				// delimiter again.
				break
			}
			// A delimiter of more than one byte — the locale's character —
			// closes itself; the bracket pairs are all one byte.
			closing := open
			if len(open) == 1 {
				closing = string(matchingFlagDelimiter(open[0]))
			}
			j := strings.Index(src[i+len(open):], closing)
			if j < 0 {
				e.FlagsErrPos = i + 3
				return ""
			}
			arg := src[i+len(open) : i+len(open)+j]
			switch c {
			case 's':
				e.SplitSep = arg
			case 'j':
				e.JoinSep = arg
			case 'I':
				e.MatchIndex = arg
			case 'l', 'r':
				// Three slots filled in by position, and only where the
				// group wrote one. See ParamPad for why a fill written
				// empty and a fill not written at all are kept apart, and
				// for the measurement that says a second `l` replaces the
				// width without clearing the fills.
				pad := &e.PadLeft
				if c == 'r' {
					pad = &e.PadRight
				}
				switch n {
				case 0:
					pad.Width = arg
				case 1:
					pad.Fill, pad.FillSet = arg, true
				default:
					pad.Insert, pad.InsertSet = arg, true
				}
			case 'g':
				if k := strings.IndexFunc(arg, notAnEscapeOpt); k >= 0 {
					// The same shape the `Z` argument's letters have, and
					// measured the same way: `${(g:x:)v}` is `error in flags
					// near position 6`, the position of the `x`, on the one
					// shell that has the flag.
					e.FlagsErrPos = i + len(open) + k + 3
					return ""
				}
				// Unioned, as `Z`'s letters are. See EscapeOpts.
				e.EscapeOpts += arg
			case 'Z':
				if k := strings.IndexFunc(arg, notAShellSplitOpt); k >= 0 {
					// An option letter the flag does not have is an error
					// *in the flags*, at the letter, rather than a refusal
					// when the expansion is reached — which is the opposite
					// of how an unknown flag letter is handled and is
					// measured that way: `${(Z:x:)v}` is `error in flags
					// near position 6`, the position of the `x`, on the one
					// shell that has the flag.
					e.FlagsErrPos = i + len(open) + k + 3
					return ""
				}
				// Unioned rather than assigned: a second `Z` adds its
				// letters to the first one's. See ShellSplitOpts.
				e.ShellSplitOpts += arg
			}
			i += len(open) + j + len(closing)
		}
	}
	// Past the end: i+3 for an i of len(src), the same count every other
	// position here uses. This said len(src)+2 and blamed the last flag, one
	// short of zsh (#6114).
	e.FlagsErrPos = len(src) + 3
	return ""
}

// paramShellSplitOpts are the option letters the `Z` flag's argument may
// carry, established by trying the whole alphabet one letter at a time
// against the shell that has the flag: `c`, `C` and `n`, and nothing else —
// every other letter, digit and punctuation mark is an error in the flags at
// its own position.
const paramShellSplitOpts = "cCn"

func notAShellSplitOpt(r rune) bool {
	return !strings.ContainsRune(paramShellSplitOpts, r)
}

// paramEscapeOpts are the option letters the `g` flag's argument may carry,
// established the way paramShellSplitOpts was — the whole alphabet, one
// letter at a time, against the shell that has the flag: `o`, `e` and `c`,
// and nothing else, every other letter being an error in the flags at its own
// position.
const paramEscapeOpts = "oec"

func notAnEscapeOpt(r rune) bool {
	return !strings.ContainsRune(paramEscapeOpts, r)
}

// matchingFlagDelimiter is the character that closes a flag argument: the
// partner for the four matched pairs, and the same character again for
// everything else.
// flagDelimiterLength is how many bytes the delimiter at the front of s
// takes: one, or the whole of a character of the locale's where the dialect
// was handed a way to say so. Measured 2026-10-02 on zsh 5.9.2 under
// `LC_ALL=en_US.UTF-8`, `foo=bar; ${(r£5££X£)foo}` is `barXX` and
// `${(l«10««Y««HI«)foo}` is `YYYYHIbar` (#5153).
func (p *Parser) flagDelimiterLength(s string) int {
	if s[0] < 0x80 || p.dialect.CharacterLength == nil {
		return 1
	}
	if n := p.dialect.CharacterLength(s); n > 1 && n <= len(s) {
		return n
	}
	return 1
}

func matchingFlagDelimiter(open byte) byte {
	switch open {
	case '(':
		return ')'
	case '[':
		return ']'
	case '{':
		return '}'
	case '<':
		return '>'
	}
	return open
}

// scanParamName reads the parameter, which is either a name or one of the
// single characters that are parameters in their own right.
// setTestNameStarts reports whether s begins the only thing `${+` may be
// followed by: a name, or a positional parameter's digits.
//
// Every other parameter is refused, which is measured and is not what the
// name "is it set" suggests — `${+@}`, `${+*}`, `${+#}`, `${+?}`, `${+$}`,
// `${+!}` and `${+-}` are bad substitutions in the shell that has the
// construct, and so is `${+}` with nothing after it at all.
// hashIsTheParameter reports whether the `#` at the front of an expansion is
// the parameter `$#` rather than the length prefix — so `${#=w}` is `$#` with
// a default assignment on it and not the length of anything.
//
// The same shape the `!` above uses: a prefix that could begin a name is the
// prefix, and one that cannot is the parameter itself. What decides it is the
// *operator*, and the set is measured rather than reasoned, because the two
// readings are not separated by anything as tidy as "an operator follows".
// Measured 2026-09-07 on zsh 5.9.2 with `set -- p q`, so `$#` is 2 and `$-`
// is five characters:
//
//	${#=w}    2       the parameter, with `=w` never firing since `$#` is set
//	${#:=w}   2       and the same
//	${#+w}    w       the parameter, and its alternate does fire
//	${#:+w}   w
//	${#:?w}   2
//	${#-w}    bad substitution  — the *length* of `$-`, then a stray `w`
//	${#?w}    bad substitution  — the length of `$?`, then a stray `w`
//	${#:-w}   1       the length of the nameless `${:-w}`, which is `w`
//
// So `-` and `?` are names and stay lengths, and `:-` is a third reading
// again — the nameless expansion, which is `nameless`'s whole job here. The
// operators that read `#` as the parameter and are not in this set are filed
// rather than carried: `${##2}`, `${#%2}`, `${#/2/X}` and `${#:0:1}` are all
// `$#` there, and `${##}` is the *length* of `$#`, which is the same two
// characters resolved the other way — a backtracking parse rather than a
// lookahead, and not a set this can express.
//
// nameless is NamelessParamExpansion, and `:-` is the only place it changes
// the answer. Measured 2026-09-08 with `set -- p q`: `${#:-w}` is `2` in the
// five shells without the nameless form and `1` in the one with it, while
// `${#:+w}` is `w`, `${#:=w}` is `2` and `${#:?w}` is `2` in all six — so
// the divergence is `:-` alone and not the colon.
func hashIsTheParameter(s string, nameless, lengthFinal, bareOperator bool) bool {
	switch {
	case s == "":
		return false
	case s[0] == '=' || s[0] == '+':
		// Neither can begin a name, so there is no length reading to
		// compete: `${#=w}` and `${#+w}` are `$#` in all six shells.
		//
		// With an operand, which is the shape every other row of this table
		// asks for and the shape those two measurements have. Bare, five of
		// the six refuse the whole expansion — the `+` or `=` is scanned as
		// the name the length is over, no name comes out of it, and
		// `${#+}` is a bad substitution. See
		// [Dialect.ParamLengthBareOperatorIsTheParameter] for the panel and
		// for the one shell that keeps the parameter reading here.
		return len(s) > 1 || bareOperator
	case s[0] == ':':
		// Every `:` operator, and `:-` as well in a grammar with no nameless
		// expansion to be a length over: there `${#:-w}` is `$#` with a
		// default that never fires, and the five answer `2`.
		//
		// Where the nameless form exists, `:-` is the exception rather than
		// a rule about the colon: `${#:-w}` is the length of `${:-w}`, which
		// is `1`. Nothing else in the colon family moves with it — `${#:+w}`
		// is `w` and `${#:=w}` and `${#:?w}` are `2` in all six — so the
		// exception is exactly one operator wide.
		return len(s) > 1 && (!nameless || s[1] != '-')
	case s[0] == '%' || s[0] == '/':
		// With an operand. `${#%2}` and `${#/2/X}` are `$#` trimmed and
		// replaced in every shell that has the operator, while a bare
		// `${#%}` is a bad substitution in five of the six.
		return len(s) > 1
	case s[0] == '#':
		// The same, and the reason the operand is required: `${##2}` is `$#`
		// with a `2` stripped off its front, and `${##}` is the *length* of
		// `$#` — the same two characters resolved the other way, unanimously.
		return len(s) > 1
	case s[0] == '-' || s[0] == '?':
		// The two that are an operator *and* a name. Bare, they are the name
		// in all six — `${#-}` is the length of `$-` and `${#?}` the length
		// of `$?` — so the operand is required here as it is above. With one,
		// five shells fall back and read the `#` as the parameter, which
		// makes `${#-w}` and `${#?:-x}` an operator on `$#`; the shell that
		// does not keeps the name, and either applies the operator to *it* or
		// refuses the stray word. See
		// [Dialect.ParamLengthOverASpecialNameIsFinal].
		return len(s) > 1 && !lengthFinal
	}
	// Anything else begins a name, including the specials that are not also
	// operators: `${#$w}` and `${#!w}` are a length with a stray word after
	// it in all six, because there is no second reading to fall back to.
	return false
}

// bangNameCarriesOn reports whether c, standing immediately after `${!`,
// carries a name on — so the expansion is an indirection rather than the
// parameter `!` with an operator behind it.
//
// A name character is one in every column that has the construct, and the
// dialect supplies the rest. See [Dialect.ParamBangNameContinues].
//
// rest is what follows the `!`. A letter past ASCII carries a name on where
// the dialect lets a name hold one (#7996): measured on ksh93u+ under
// `LC_ALL=en_US.UTF-8`, `é=v; echo ${!é*}` is the list of names and not a
// syntax error.
func (p *Parser) bangNameCarriesOn(rest string) bool {
	c := rest[0]
	return nameByte(c, 0, p.dialect.DottedName) ||
		strings.IndexByte(p.dialect.ParamBangNameContinues, c) >= 0 ||
		p.dialect.wideNameAt(rest) > 0
}

// setTestNameStarts reports whether s begins a name or a positional
// parameter's digits, the only things `${+` may be followed by. A letter past
// ASCII starts a name where the dialect lets one (#7996): measured on zsh 5.9.3 under `LC_ALL=en_US.UTF-8`, `é=1; print
// ${+é} ${+ü}` is `1 0`.
func (p *Parser) setTestNameStarts(s string) bool {
	return s != "" && (isNameStart(s[0]) || (s[0] >= '0' && s[0] <= '9') || p.dialect.wideNameAt(s) > 0)
}

func scanParamName(s string, d *Dialect) (name, rest string) {
	if s == "" {
		return "", ""
	}
	if strings.IndexByte(specialParams, s[0]) >= 0 && !isNameStart(s[0]) {
		// A digit may begin a multi-digit positional parameter.
		if s[0] >= '0' && s[0] <= '9' {
			i := 0
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				i++
			}
			return s[:i], s[i:]
		}
		return s[:1], s[1:]
	}
	i := d.nameLength(s)
	return s[:i], s[i:]
}

// SubscriptClosingBracket is where the `]` that closes a subscript stands, counting from
// the `[` the text starts with, or -1 where there is none.
//
// Exported for the same reason SubscriptComma and SubscriptExpressionEnd are:
// the question is asked in the parser, over source, and at the run, over the
// **string** a builtin's operand carries — `unset "a['x]y']"`, where the
// quotes reached the builtin because the shell's own quoting had already been
// taken off. Two copies of the scan is two answers to one question, and this
// family has grown a second helper that omitted the first one's fix before.
//
// Which quoting holds a `]` back is the caller's to supply: the parser reads
// Dialect.SubscriptQuoteProtectsTheClosingBracket, and the builtin's operand
// reads an answer of its own, because the panel does not answer the two alike.
//
// looseQuotes is the one thing beyond the quoting set that differs, and it is
// why this takes a flag rather than being the same call: with it an
// **unterminated** quote is an ordinary character rather than a run to the
// end of the text. It belongs to an operand whose brackets the *parser*
// read — `unset m[$k]` with `$k` holding `80's`, where the apostrophe came
// out of a value and is a byte of the key with nothing further along the
// line to close against. In source, and in an operand the shell was handed
// as one string, the same byte opens a run that goes on past the `]` and,
// measured, refuses the whole script for an unmatched quote. The unquoting
// half of the operand's answer, Runner.operandSubscriptUnquoted, has always
// read a lone quote as a character; this is the scanning half, told when to
// agree with it.
func SubscriptClosingBracket(s string, quoting SubscriptQuoting, looseQuotes bool) int {
	return closingBracketScan(s, quoting, looseQuotes)
}

// closingBracket finds the `]` that closes the subscript s opens with, or -1.
//
// Matched rather than *last*, which is what this used to take. A colon-less
// operator whose value holds another subscripted expansion —
// `${tags[@]+${tags[@]}}`, the standard way to expand a possibly-empty array
// under `set -u` — put a second `]` in the string, and taking the last one
// swallowed everything between. The simple `${a[@]+x}` worked, which is why
// it went unnoticed until a real script used the nested form.
//
// Depth counting, because a subscript may itself hold one: `${a[b[0]]}`.
//
// Quoting is stepped over where the dialect says it protects the bracket, so
// `${m['a]b']}` reads the key back that `m['a]b']=v` wrote — the write side
// has always quoted, being the lexer's word boundary, and the read side is a
// different scanner that used to stop at the quoted `]` and hand the rest to
// the operator scan, which called the whole expansion a bad substitution. See
// Dialect.SubscriptQuoteProtectsTheClosingBracket for which constructs each
// dialect counts.
//
// An unterminated quote returns -1 over **source**, the same as an unclosed
// bracket: the run goes on past the end of this text and there is no closing
// `]` in what is left, so the caller leaves the brackets alone.
//
// Over a builtin's **operand** it does not, which is the one place the two
// scans part — see SubscriptClosingBracket.
func closingBracket(s string, quoting SubscriptQuoting) int {
	return closingBracketScan(s, quoting, false)
}

// closingBracketScan is the scan both spellings share. looseQuotes is whether
// an unterminated quoting construct is an ordinary byte — true for a
// builtin's operand, false for source.
func closingBracketScan(s string, quoting SubscriptQuoting, looseQuotes bool) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if quoting.Has(SubscriptBackslashQuotes) {
				if i+1 >= len(s) {
					if looseQuotes {
						continue
					}
					return -1
				}
				i++
			}
		case '\'':
			if quoting.Has(SubscriptSingleQuotes) {
				end := strings.IndexByte(s[i+1:], '\'')
				if end < 0 {
					if looseQuotes {
						continue
					}
					return -1
				}
				i += end + 1
			}
		case '"':
			if quoting.Has(SubscriptDoubleQuotes) {
				end := closingDoubleQuote(s[i+1:])
				if end < 0 {
					if looseQuotes {
						continue
					}
					return -1
				}
				i += end + 1
			}
		case '$':
			// `$'…'` is one construct and not a `$` beside a quote, and only
			// the dialect that steps over it reads the escapes in it.
			//
			// Where the dialect does not, this scan still steps over the
			// quoted run, because the `'` behind the `$` is the single quote
			// the case above handles and refusing to see it would take
			// `${a[$'k']}` — the ordinary spelling, with no `]` in it —
			// away from every dialect that has `$'…'` at all. What that
			// costs is one measured cell, recorded rather than modeled: bash
			// decodes the escapes *before* it looks for the bracket, so a
			// `]` written inside `$'…'` ends the subscript there and
			// `${a[$'x]y']}` is a bad substitution against `${a[x]y]}` with
			// the quoting already gone, where this scan reads the whole run.
			// Both answers disagree with the key the assignment wrote, and
			// the disagreement is the same size before and after this scan
			// learned to quote.
			if quoting.Has(SubscriptDollarSingleQuotes) && i+1 < len(s) && s[i+1] == '\'' {
				end := closingSingleQuoteAfterEscapes(s[i+2:])
				if end < 0 {
					if looseQuotes {
						continue
					}
					return -1
				}
				i += end + 2
			}
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// closingDoubleQuote is the index of the `"` that ends a run s begins inside,
// with a backslash quoting the byte behind it, or -1.
func closingDoubleQuote(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

// closingSingleQuoteAfterEscapes is the index of the `'` that ends a `$'…'`
// run s begins inside, where a backslash quotes the byte behind it, or -1.
func closingSingleQuoteAfterEscapes(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			return i
		}
	}
	return -1
}

func isNameStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isNameByte(c byte, i int) bool {
	return nameByte(c, i, false)
}

// nameByte is isNameByte with [Dialect.DottedName]'s answer carried in.
//
// The dot is a name byte at every index rather than only after the first,
// which is measured: `${.sh.version}` and `${.}` both read, so a name may
// *begin* with one. That is the whole of the lexical rule, and it is what
// makes the `.sh` namespace and a compound variable's member one grammar —
// see [Dialect.DottedName].
func nameByte(c byte, i int, dot bool) bool {
	if dot && c == '.' {
		return true
	}
	return isNameStart(c) || (i > 0 && c >= '0' && c <= '9')
}

// scanParamOp reads the operator and reports the text after it.
func (p *Parser) scanParamOp(s string, e *ParamExpr) (ParamOp, string, bool) {
	// The colon-prefixed conditionals first, so `:-` is not read as a
	// substring whose offset begins with a minus.
	if len(s) >= 2 && s[0] == ':' && strings.IndexByte("-=?+", s[1]) >= 0 {
		e.Colon = true
		return condOp(s[1]), s[2:], true
	}
	switch {
	// `::=` is the always-assign operator, and it has to be read before the
	// substring below: there, `${v::=w}` is an offset of nothing and a
	// length of `=w`, which is the arithmetic error `operand expected at
	// \`=w'` — the whole of #1369, eighteen lines of one real startup. It
	// cannot collide with the colon-prefixed conditionals ahead of the
	// switch: their second character is one of `-=?+` and this one's is
	// another colon.
	//
	// Only `=` gets the reading. Measured 2026-09-07 on zsh 5.9.2:
	// `${v::-new}` and `${v::+new}` are substrings and answer empty, and
	// `${v::?new}` is `bad math expression: operator expected at \`new'` —
	// so the second colon opens an operator for exactly one character and a
	// substring for the rest.
	case p.dialect.ParamAssignAlways && strings.HasPrefix(s, "::="):
		return ParamAssignAlways, s[3:], true
	// A `:` followed by one of these three is an operator rather than the
	// start of an offset, and that one character is the whole
	// disambiguation. Before the substring case, because everything here
	// would otherwise be read as arithmetic — which is exactly what a
	// grammar without the flag does, and what the error `operand expected
	// at \`#fig_precmd\'` was.
	// The zip pair, before the element selection and the substring for the
	// same reason they are before the substring: `:^` would otherwise be an
	// offset of `^name`, handed to arithmetic, which is the refusal
	// `operand expected at ` + "`" + `^fg'` + "`" + ` was (#2112). The longer spelling is
	// tested first so `:^^` is one operator rather than `:^` and a caret.
	case p.dialect.ParamArrayZip && strings.HasPrefix(s, ":^^"):
		return ParamZipCycle, s[3:], true
	case p.dialect.ParamArrayZip && strings.HasPrefix(s, ":^"):
		return ParamZip, s[2:], true
	// The exclusion has four spellings, the trims' own: `:#`, `:##`, `:%`
	// and `:%%` all drop the elements the pattern matches whole, and the
	// doubled character is spent by the operator rather than left at the
	// front of the pattern. See [Dialect.ParamElementSelection].
	case p.dialect.ParamElementSelection && len(s) >= 3 && s[0] == ':' &&
		(s[1] == '#' || s[1] == '%') && s[2] == s[1]:
		return ParamExclude, s[3:], true
	case p.dialect.ParamElementSelection && len(s) >= 2 && s[0] == ':' &&
		strings.IndexByte("#|*%", s[1]) >= 0:
		return elementSelectOp(s[1]), s[2:], true
	// `:/` is the same rule again, one flag further along: the whole-element
	// replacement, whose operands are the replacement's and whose reading is
	// the element family's. It cannot take input from the substring below,
	// because no arithmetic expression begins with a division — `${x:3/2}`
	// is an offset of `3/2` and `${x: /2}` is the error that says so.
	case p.dialect.ParamWholeElementReplace && len(s) >= 2 && s[0] == ':' &&
		s[1] == '/':
		return ParamElementReplace, s[2:], true
	// The colon before a trim is ignored in one shell, so the operator is
	// the trim it would have been without it. After the element-selection
	// case above, which is the other reading of `:#`; no shell sets both,
	// and the order makes the pair defined rather than accidental.
	//
	// Read by dropping the colon and scanning again rather than by naming
	// the four operators here, so `##` against `#` and `%%` against `%` stay
	// decided in one place. The recursion cannot run away: it is entered
	// only when the next character is `#` or `%`, and both of those return
	// on the following pass.
	case p.dialect.ParamColonBeforeTrimIsIgnored && len(s) >= 2 &&
		s[0] == ':' && (s[1] == '#' || s[1] == '%'):
		return p.scanParamOp(s[1:], e)
	case s[0] == ':':
		if !p.dialect.ParamSubstring {
			return 0, "", false
		}
		return ParamSubstring, s[1:], true
	case strings.IndexByte("-=?+", s[0]) >= 0:
		return condOp(s[0]), s[1:], true
	case strings.HasPrefix(s, "##"):
		return ParamTrimPrefixLong, s[2:], true
	case s[0] == '#':
		return ParamTrimPrefix, s[1:], true
	case strings.HasPrefix(s, "%%"):
		return ParamTrimSuffixLong, s[2:], true
	case s[0] == '%':
		return ParamTrimSuffix, s[1:], true
	case s[0] == '/':
		if !p.dialect.ParamSubstitution {
			return 0, "", false
		}
		rest := s[1:]
		// The two spellings are read one after the other rather than as
		// alternatives, which is what lets `${v//#a/X}` carry both. They
		// used to be the arms of one switch, and an anchor after the global
		// `//` was therefore never seen at all: zsh reads one there, and
		// measured on 5.9.2 with `v=abcabc`, `${v//#a/X}` is `Xbcabc`
		// (#3307).
		//
		// What the character then *means* is not settled here. Every column
		// accepts both spellings — bash and ksh93 read the `#` after a `//`
		// as the pattern's own first byte, BusyBox ash reads it that way
		// after a single `/` too — so acceptance is not what differs, and a
		// grammar flag would have had to claim one shell's reading for the
		// core. interp.Semantics.ReplacementAnchors and
		// GlobalReplacementAnchors are where the two readings live, and
		// interp's readAnchor puts the character back on the front of the
		// pattern for a column that does not take it.
		if strings.HasPrefix(rest, "/") {
			e.All = true
			rest = rest[1:]
		}
		if strings.HasPrefix(rest, "#") || strings.HasPrefix(rest, "%") {
			e.Anchor = rest[0]
			rest = rest[1:]
		}
		return ParamReplace, rest, true
	case s[0] == '@':
		if !p.dialect.ParamTransformations {
			return 0, "", false
		}
		// One letter from the fixed set and nothing after it: `${x@}`,
		// `${x@QQ}` and `${x@ Q}` are bad substitutions in the shell that
		// has the family, measured, so the grammar refuses exactly what the
		// runtime there refuses.
		if len(s) != 2 || strings.IndexByte(paramTransformLetters, s[1]) < 0 {
			return 0, "", false
		}
		e.Transform = s[1]
		return ParamTransform, "", true
	case strings.HasPrefix(s, "^"), strings.HasPrefix(s, ","), strings.HasPrefix(s, "~"):
		if !p.dialect.ParamCaseChange {
			return 0, "", false
		}
		// Doubled is every character, single is the first — and what follows
		// either is a *pattern* saying which characters count, so the rest is
		// handed on rather than required to be empty.
		if len(s) > 1 && s[1] == s[0] {
			switch s[0] {
			case '^':
				return ParamUpper, s[2:], true
			case ',':
				return ParamLower, s[2:], true
			}
			return ParamToggle, s[2:], true
		}
		switch s[0] {
		case '^':
			return ParamUpperFirst, s[1:], true
		case ',':
			return ParamLowerFirst, s[1:], true
		}
		return ParamToggleFirst, s[1:], true
	}
	return 0, "", false
}

// fixedNameDefers reports whether the character c, standing right after the
// parameter an expansion names, leaves the refusal for the run in the grammar
// that otherwise refuses an unreadable expansion while reading. See
// Dialect.BadSubstitutionAfterAFixedNameIsDeferred for the measurement: it is
// a letter, or a parenthesis, after a special or positional parameter, and a
// letter or an underscore after a subscript — and nothing after a name that
// could have gone on.
func fixedNameDefers(e *ParamExpr, c byte) bool {
	letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	if e.Index != nil {
		return letter || c == '_'
	}
	n := e.Name
	if n == "" || !letter && c != '(' {
		return false
	}
	if len(n) == 1 && strings.IndexByte("$-?#!@*", n[0]) >= 0 {
		return true
	}
	for i := 0; i < len(n); i++ {
		if n[i] < '0' || n[i] > '9' {
			return false
		}
	}
	return true
}

func condOp(c byte) ParamOp {
	switch c {
	case '-':
		return ParamDefault
	case '=':
		return ParamAssign
	case '?':
		return ParamError
	}
	return ParamAlternate
}

// elementSelectOp names the operator the character after the colon asked for.
func elementSelectOp(c byte) ParamOp {
	switch c {
	case '|':
		return ParamSetDifference
	case '*':
		return ParamSetIntersection
	}
	return ParamExclude
}

// patternFrom is wordFrom for an operand read as a *pattern*, which has one
// refusal a word operand does not: a `(` standing first in it, in the dialect
// that will not take one. See [Dialect.GroupOpeningAPatternOperandIsRefused],
// where the measurement is.
func (p *Parser) patternFrom(text string, at Pos) *Word {
	if p.dialect.GroupOpeningAPatternOperandIsRefused && strings.HasPrefix(text, "(") {
		p.failGroupOpeningAPatternOperand(at)
		return &Word{Start: at, Stop: at}
	}
	return p.patternWordFrom(text, at)
}

// patternWordFrom reads a pattern's text, keeping a quote that never closes as
// an ordinary character of the pattern rather than dropping it.
//
// Only one route arrives here with an unbalanced quote, and it is the reason
// this exists: where Dialect.QuoteProtectsTheClosingBrace leaves a pattern
// operand's quote unread, the scan ends at the `}` between the quotes and the
// half-quote left behind is the pattern's. `s=a}b; printf '[%s]' "${s#'a}'}"`
// is `a}b'}` in zsh 5.9.2 — the pattern `'a` matching nothing — where dropping
// the quote makes it `a`, strips it, and answers `}b'}` with no diagnostic
// anywhere. A lexer reading a word is right to call a quote with no closer
// unterminated; an operand that a closing brace already ended is not that.
func (p *Parser) patternWordFrom(text string, at Pos) *Word {
	i := p.unterminatedQuote(text)
	if i < 0 {
		return p.wordFrom(text, at, Unquoted)
	}
	w := &Word{Start: at, Stop: at}
	w.Spans = append(w.Spans, p.wordFrom(text[:i], at, Unquoted).Spans...)
	w.Spans = append(w.Spans, Span{Kind: Literal, Value: text[i : i+1], Pos: at})
	w.Spans = append(w.Spans, p.patternWordFrom(text[i+1:], at).Spans...)
	return w
}

// unterminatedQuote is the offset of a quote in text that nothing closes, or
// -1 when every quote in it is balanced.
//
// Lexed rather than counted, because a quote written inside a substitution
// belongs to the program that substitution holds: `"${x%"$( echo 'a"b' )"}"`
// has four quote characters and no unbalanced one, and a counter reading them
// as text pairs the wrong two.
func (p *Parser) unterminatedQuote(text string) int {
	// Only a quote character can be the answer, so text without one has
	// none, and is spared a lexer: every pattern operand comes through here,
	// and a lexer is a kilobyte to allocate and clear (#6354).
	if !strings.ContainsAny(text, `'"`) {
		return -1
	}
	l := newLexer(text, p.operandDialect())
	for !l.eof() {
		switch c := l.peek(); c {
		case '\\':
			l.advance()
			if !l.eof() {
				l.advance()
			}
		case '\'', '"':
			at := l.off
			l.skipQuoted(c, c == '"')
			// It stops at the closing quote or at the end of the text, and
			// the last byte it consumed is which. The length guard is the
			// lone quote, where the byte before the end is the opener.
			if l.off-1 <= at || l.src[l.off-1] != c {
				return at
			}
		case '`':
			l.skipBackticks()
		case '$':
			if l.skipSubstitution() {
				continue
			}
			if l.peekAt(1) == '{' {
				l.scanBraces(Unquoted)
				continue
			}
			if l.dialect.DollarSingleQuote && l.peekAt(1) == '\'' {
				// `$'…'` is one construct, and its backslash quotes the
				// quote behind it. Left to the `'` case above — which reads
				// a plain run, where a backslash is ordinary — the run of
				// `$'\''` ends at the backslashed quote, the one after it
				// looks like an opener nothing closes, and the pattern is
				// cut in two at a character that was never a quote: the
				// operand of `${v/$'\''/x}` came out as the escape's text
				// followed by a stray `'`, so it matched nothing and the
				// subject came back unreplaced (#4169).
				l.advance() // $
				l.skipQuoted('\'', true)
				continue
			}
			l.advance()
		default:
			l.advance()
		}
	}
	return -1
}

// fillParamArgs splits the operand text according to the operator.
func (p *Parser) fillParamArgs(e *ParamExpr, rest string, start Pos, q Quoting) {
	// Only a *word* operand takes the enclosing quoting; a pattern does not.
	// Measured 2026-09-07, unanimous across the panel with `s=xay`:
	// `"${s#'x'}"` is `ay`, so the quotes in a pattern quote and are removed,
	// while `"${u:-'$v'}"` is `'VAL'`, where they are two characters of the
	// result and the `$v` between them is still substituted. The two readings
	// are the same characters and different rules, and asking which operand
	// this is is the only way to tell them apart.
	word := q
	switch e.Op {
	case ParamReplace, ParamElementReplace:
		// The separator is an unquoted slash, so a slash inside quotes or
		// after a backslash belongs to the pattern.
		i := indexUnquoted(rest, '/', p.dialect.DollarSingleQuote)
		if p.dialect.ReplacementSlashIgnoresQuotes {
			i = indexUnescaped(rest, '/')
		}
		if i >= 0 {
			// The cut can fall inside a quote, and the two readers already
			// take a quote left open the way the field says. See it.
			pattern, replacement := rest[:i], rest[i+1:]
			e.Arg = p.patternFrom(pattern, start)
			e.Arg2 = p.wordFrom(replacement, start, Unquoted)
			// And the same text read as content of the quoting around the
			// expansion, where that could come to something else. See
			// ParamExpr.Arg2Enclosed.
			if q == DoubleQuoted && replacementReadingsCanDiffer(rest[i+1:]) {
				e.Arg2Enclosed, e.OperandUnreadable = p.operandWordFrom(rest[i+1:], start, q)
			}
		} else {
			// Omitting the replacement deletes the match.
			e.Arg = p.patternFrom(rest, start)
		}
	case ParamSubstring:
		// The two operands are kept as source as well as as words: a
		// modifier list reads its own text and a substring's offset reads a
		// value, and the same characters are both until the run decides.
		// See ParamExpr.ArgText.
		if i := p.rangeSeparator(rest); i >= 0 {
			e.Arg = p.wordFrom(rest[:i], start, Unquoted)
			e.Arg2 = p.wordFrom(rest[i+1:], start, Unquoted)
			e.ArgText, e.Arg2Text = rest[:i], rest[i+1:]
		} else {
			e.Arg = p.wordFrom(rest, start, Unquoted)
			e.ArgText = rest
		}
	case ParamUpper, ParamLower, ParamToggle,
		ParamUpperFirst, ParamLowerFirst, ParamToggleFirst:
		// What follows is the pattern saying which characters to convert.
		// Empty means every one of them, which is what `?` would say.
		if rest != "" {
			e.Arg = p.wordFrom(rest, start, Unquoted)
		}
	case ParamTrimPrefix, ParamTrimPrefixLong, ParamTrimSuffix, ParamTrimSuffixLong,
		ParamExclude, ParamSetDifference, ParamSetIntersection,
		ParamZip, ParamZipCycle:
		if rest != "" {
			e.Arg = p.patternFrom(rest, start)
		}
		if e.Op == ParamSetDifference || e.Op == ParamSetIntersection || e.Op == ParamZip || e.Op == ParamZipCycle {
			// The operand is a name, and refused as written when it is not
			// one. See ParamExpr.ArgText.
			e.ArgText = rest
		}
	default:
		if rest != "" {
			e.Arg, e.OperandUnreadable = p.operandWordFrom(rest, start, word)
		}
	}
}

// replacementReadingsCanDiffer reports whether reading a replacement operand
// as a word of its own and reading it as double-quoted content could produce
// different text — which is what decides whether the axis is asked at all.
//
// Three characters part them, and the list is measured rather than reasoned
// out. With `s=xay` inside double quotes, the word reading (bash 5.3, that
// build as `sh`, ksh93) against the enclosing one (zsh):
//
//	'q'      q          against  'q'      a single quote quotes, or is a character
//	\q       q          against  \q       a backslash escapes, or stands before one
//	~        the home   against  ~        a leading tilde expands, or does not
//	"q"      q          against  q        the same either way
//	*        *          against  *        the same
//	{p,q}    {p,q       against  {p,q     the same
//	p~q      p~q        against  p~q      the same — only a leading tilde expands
//
// So a `"`, a glob, a brace group and a tilde that is not at the front are
// answered alike by both readings and must not reach the axis: a core that
// refused `"${s/a/b}"` would be refusing where the whole panel agrees.
//
// bash 3.2 answers the first three the way zsh does and keeps the `"` as a
// character besides, which is a further difference inside the keeping group.
// No dialect here targets that build, so it is recorded in the corpus rather
// than modeled.
//
// A backslash is the one of the three that has to be looked *past*, because
// it parts the readings only before a character the enclosing reading does
// not escape itself. Measured 2026-09-10 with `s=xay`, bash 5.3.15, that
// build as `sh`, ksh93u+ and zsh 5.9.2:
//
//	"${s/a/\$v}"   x$vy    unanimous — both readings escape a dollar
//	"${s/a/\\}"     x\y     and a backslash
//	"${s/a/\"}"    x"y     and a double quote
//	"${s/a/\`}"    x`y     and a backtick
//	"${s/a/\}}"    x}y     and, since #1966, the closing brace
//	"${s/a/\{}"    x{y against x\{y   here they part
//	"${s/a/\q}"    xqy against x\qy   and here
//
// So the question is the *next* character, and it is asked of operandEscapes
// rather than of a second list beside it — which is what keeps this in step
// with the escape set the enclosing reading actually applies. Asking it of
// the backslash alone refused `"${s/a/A\}B}"` by name in the core, where all
// five shells agree on `xA}By`.
func replacementReadingsCanDiffer(text string) bool {
	if strings.HasPrefix(text, "~") || strings.ContainsRune(text, '\'') {
		return true
	}
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' {
			continue
		}
		// Nothing after it is not a character the two readings agree on.
		if i+1 >= len(text) || strings.IndexByte(operandEscapes, text[i+1]) < 0 {
			return true
		}
		i++
	}
	return false
}

// rangeSeparator is where a substring's range is cut into an offset and a
// length, or -1 where the whole of it is the offset.
//
// The first unquoted colon, except that one dialect does not count a colon at
// the very *front*: there it belongs to the offset's own expression and
// `${x::2}` reads `:2` rather than an empty offset and a length of two. See
// [Dialect.ParamSubstringOffsetTakesALeadingColon].
//
// Looking past a leading colon is safe without carrying the quoting state
// with it, because the character being skipped is itself an unquoted colon —
// nothing about the quoting at index one depends on it.
func (p *Parser) rangeSeparator(rest string) int {
	i := indexUnquoted(rest, ':', p.dialect.DollarSingleQuote)
	if i != 0 || !p.dialect.ParamSubstringOffsetTakesALeadingColon {
		return i
	}
	if j := indexUnquoted(rest[1:], ':', p.dialect.DollarSingleQuote); j >= 0 {
		return j + 1
	}
	return -1
}

// indexUnquoted finds c outside quotes and not backslash-escaped.
//
// dollarSingle says the dialect has `$'…'`, where a backslash quotes the byte
// behind it and the run therefore ends at the first *unescaped* quote. Read as
// a plain `'…'` run instead, the run ends at the backslashed quote, the one
// behind it opens a second run, and that one swallows everything left —
// separator included. Measured 2026-09-22 under `LC_ALL=C` from a script file,
// with a variable holding one quote:
//
//	v="'"; printf '[%s]' ${v/$'\''/x}
//
// is `[x]` in bash 5.3.20, zsh 5.9.2 and ksh93u+ alike — the pattern is the
// one quote and it matches — where this shell found no separator, took the
// whole operand for a pattern, matched nothing and handed the subject back as
// `[']` (#4169). The same shape one escape along, `$'\x27'`, was right all
// along, which is what says the defect is in finding the run's end and not in
// decoding it.
func indexUnquoted(s string, c byte, dollarSingle bool) int {
	var quote byte
	for i := 0; i < len(s); i++ {
		switch ch := s[i]; {
		case ch == '\\' && quote != '\'':
			i++
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case dollarSingle && ch == '$' && i+1 < len(s) && s[i+1] == '\'':
			// One construct and not a `$` beside a quote, so the scan steps
			// over it whole rather than letting the `'` open an ordinary run.
			i = endOfDollarSingle(s, i+1)
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == c:
			return i
		}
	}
	return -1
}

// endOfDollarSingle returns the offset of the quote closing the `$'…'` whose
// opening quote stands at i, or the end of the text where nothing closes it.
//
// A backslash quotes whatever follows, the closing quote included, which is
// the one rule that separates this from a plain single-quoted run.
func endOfDollarSingle(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\'':
			return j
		}
	}
	return len(s)
}

// wordFrom lexes text as a word, so an operand keeps its structure: the word
// in `${x:-word}` is itself expanded, and `${u:-$(echo sub)}` yields sub.
// operandWordFrom is wordFrom for an operand of `${ … }`, where a failure
// belongs to the expansion rather than to the file.
//
// Same shape as parseArithLater and for the same reason: the read has to
// happen either way — a successful one builds the word the run will expand —
// and the error is the only part of it that was ever the file's. See
// ParamExpr.OperandUnreadable for what the run does with it.
//
// Rolling back rather than not looking is also what keeps this to one
// question. An operand that reads cleanly is indistinguishable from one that
// never came through here.
//
// Unconditional, and it was gated on a dialect flag for one release: the
// columns that refuse `"${v-'$('}"` outright refuse it **upstream of any
// operand**, in the scan for the closing brace, where a quote that does not
// quote leaves the `$(` for the scan itself to run out on. That is
// Dialect.QuoteProtectsTheClosingBrace, and with it measured the gate was
// recording one construct's mechanism twice (#2399).
func (p *Parser) operandWordFrom(text string, at Pos, q Quoting) (*Word, error) {
	saved := p.err
	w := p.wordFrom(text, at, q)
	if p.err != saved { //nolint:errorlint // identity: whether a new failure was recorded, not a match against a kind of error.
		err := p.err
		p.err = saved
		return nil, err
	}
	return w, nil
}

func (p *Parser) wordFrom(text string, at Pos, q Quoting) *Word {
	if text == "" {
		return &Word{Start: at, Stop: at}
	}
	if p.depth >= maxParamDepth {
		p.fail("expansions nested too deeply")
		return &Word{Start: at, Stop: at}
	}
	p.depth++
	defer func() { p.depth-- }()

	if q == DoubleQuoted {
		return p.quotedWordFrom(text, at)
	}

	// Nothing here was hidden from the script's read: an operand outside
	// double quotes is read with the same quoting the scan for the closing
	// brace used, so the two readings see the same openers. Set rather than
	// left alone, because an operand of an operand must not be measured
	// against the enclosing fragment's offsets. See
	// Parser.hiddenFromTheScriptsRead.
	outerQuoted := p.quotedInTheScriptsRead
	p.quotedInTheScriptsRead = nil
	defer func() { p.quotedInTheScriptsRead = outerQuoted }()

	if plainOperandShortcut && plainOperand(text) {
		// What the lexer below makes of it, without the lexer: one word of
		// one literal span, at the operand's own first byte. See
		// plainOperand.
		at1 := Pos{Offset: 0, Line: 1, Col: 1}
		return p.newWord(placeLinesIn([]Span{{Kind: Literal, Value: text, Quoting: Unquoted, Pos: at1}}, at), at, at)
	}

	sub := newLexer(text, p.operandDialect())
	// An operand is not a command, so no arithmetic command begins in one.
	// See Lexer.inOperand: the `((` reading is also a *lossy* one, so an
	// operand that reached it came back with its parentheses missing
	// (#1408).
	sub.inOperand = true
	w := &Word{Start: at, Stop: at}
	// Whatever the lexer stepped over between two tokens is text here, not a
	// separator: `${u:-a b}` is the two words `a b` and not `ab`. A lexer
	// reading a command is right to drop the blank between two words, and an
	// operand is not a command — everything up to the closing brace belongs
	// to it. The gap is put back by offset rather than guessed at, so a run
	// of spaces, a tab, or a `#` the lexer read as a comment all survive as
	// what they were.
	last := 0
	gap := func(upto int) {
		if upto > last && last >= 0 && upto <= len(text) {
			w.Spans = append(w.Spans, Span{Kind: Literal, Value: text[last:upto], Pos: at})
		}
	}
	for {
		t := sub.Next()
		if t.Kind == TokEOF {
			gap(len(text))
			break
		}
		gap(int(t.Pos.Offset))
		last = int(t.End.Offset)
		if t.Kind == TokWord {
			// Through newWord, so a nested ${ } in an operand is parsed too.
			nested := p.newWord(placeLinesIn(t.Spans, at), at, at)
			w.Spans = append(w.Spans, nested.Spans...)
			continue
		}
		// An operator inside an operand is ordinary text there — `${x:-a>b}`
		// has no redirection in it — so it is kept as a literal span rather
		// than being dropped.
		w.Spans = append(w.Spans, Span{Kind: Literal, Value: t.Text, Pos: at})
	}
	return w
}

// plainOperandShortcut is off only in the test that holds the shortcut to the
// lexer's answer, which reads every operand both ways.
var plainOperandShortcut = true

// plainOperand reports whether an unquoted operand's text is made only of
// characters no dialect's lexer gives a meaning to in a word, so that reading
// it is a formality: one word, one literal span.
//
// It is the commonest operand there is — the `value` of `${a#value}`, the
// `default` of `${x:-default}` — and lexing it cost a fresh [Lexer] each time,
// which is a kilobyte to allocate and clear for a handful of letters. That
// was a third of everything a parse allocated over a script of expansions
// (#6354). The set is deliberately narrow: no blank, quote, backslash, `$`,
// backquote, glob, brace, bracket, parenthesis, tilde, `#`, `=`, `!`, `^`,
// `%`, `@`, `<`, `>`, `|`, `&` or `;`, so nothing in it can open a construct
// or end a word in any dialect. TestPlainOperandsReadAsTheLexerReadsThem
// holds the shortcut to the lexer's answer in every dialect.
func plainOperand(text string) bool {
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '_', c == '.', c == '-', c == '/', c == ',', c == ':', c == '+':
		default:
			return false
		}
	}
	return true
}

// quotedWordFrom is wordFrom for an operand that stands inside double quotes.
//
// Its text is read as double-quoted *content* rather than as a word, because
// that is what the enclosing quotes made it. The difference shows on a single
// quote: there it is an ordinary character rather than a quote, and what is
// written between two of them is still substituted. Measured 2026-09-07,
// unanimous across bash 5.3.15, bash 3.2.57, that build invoked as `sh`, dash,
// ksh93u+ and zsh 5.9.2:
//
//	v=VAL; printf '[%s]' "${u:-'$v'}"          ['VAL']
//	printf '[%s]' "${u:-'$(echo hi)'}"         ['hi']
//	printf '[%s]' "${u:-''}"                   ['']
//	printf '[%s]' "${u:-'a$(b'}"               a substitution that never closes
//
// So the substitution inside the quotes is *recognized and performed*, not
// merely scanned past for a delimiter — the first two rows are what separate
// those two readings, and the last is the same fact reaching the parse: with
// the `'` an ordinary character there is nothing to end the `$(` and every
// shell in the panel refuses the line.
//
// There is no closing quote to find, because the one that opened the context
// is outside this text: running out of input is the end of the operand rather
// than an unterminated quote.
func (p *Parser) quotedWordFrom(text string, at Pos) *Word {
	sub := newLexer(text, p.operandDialect())
	// Whether the quoting around this operand is a pair of quotes somebody
	// wrote or a body's mark. See Parser.inRawBody.
	sub.inRawBody = p.inRawBody
	spans := sub.scanDoubleBody(at, false)
	if err := sub.Err(); err != nil && p.err == nil {
		p.err = err
	}
	// What this read is about to find that the first one could not: the `'`
	// runs the scan for the closing brace stepped over. Only a reader that
	// asks *when* a body is parsed consults them, so they are gathered only
	// for one. See Parser.hiddenFromTheScriptsRead.
	outerQuoted := p.quotedInTheScriptsRead
	if p.dialect.SubstitutionBodyRead != SubstitutionBodyReadWhenItRuns &&
		p.dialect.AQuotedOperandHidesASubstitutionFromItsLine {
		p.quotedInTheScriptsRead = p.singleQuotedRunsIn(text)
	} else {
		p.quotedInTheScriptsRead = nil
	}
	defer func() { p.quotedInTheScriptsRead = outerQuoted }()
	// Through newWord, so a nested ${ } in the operand is parsed too — and
	// parsed knowing it is in this same quoting, since the spans carry it.
	return p.newWord(placeLinesIn(spans, at), at, at)
}

// singleQuotedRunsIn is the byte ranges of a `${ … }` operand's text that the
// scan for the closing brace read as single-quoted, opener and closer
// included.
//
// The same walk Parser.unterminatedQuote makes, and for the same reason: it
// is the first read's own reading of the text rather than a second opinion
// about it. A `"` run yields nothing, because an expansion inside double
// quotes is live in both readings; a `$( … )` and a backquoted body are
// stepped over whole, so a `'` written inside one quotes that body and not
// this operand.
func (p *Parser) singleQuotedRunsIn(text string) [][2]int {
	var runs [][2]int
	l := newLexer(text, p.operandDialect())
	for !l.eof() {
		switch c := l.peek(); c {
		case '\\':
			l.advance()
			if !l.eof() {
				l.advance()
			}
		case '\'', '"':
			at := l.off
			l.skipQuoted(c, c == '"')
			if c == '\'' {
				runs = append(runs, [2]int{at, l.off})
			}
		case '`':
			l.skipBackticks()
		case '$':
			if l.skipSubstitution() {
				continue
			}
			if l.peekAt(1) == '{' {
				l.scanBraces(Unquoted)
				continue
			}
			if l.dialect.DollarSingleQuote && l.peekAt(1) == '\'' {
				// `$'…'` is one construct, and its backslash quotes the
				// quote behind it. Left to the `'` case above — which reads
				// a plain run, where a backslash is ordinary — the run of
				// `$'\''` ends at the backslashed quote, the one after it
				// looks like an opener nothing closes, and the pattern is
				// cut in two at a character that was never a quote: the
				// operand of `${v/$'\''/x}` came out as the escape's text
				// followed by a stray `'`, so it matched nothing and the
				// subject came back unreplaced (#4169).
				l.advance() // $
				l.skipQuoted('\'', true)
				continue
			}
			l.advance()
		default:
			l.advance()
		}
	}
	return runs
}

// firstRune is the one character a diagnostic names when the operator it
// could not read is longer than one — `${x^^}` is `^` unexpected.
func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}

// operandDialect is the grammar an expansion's operand is read under.
//
// It is the dialect itself but for one question: whether `<(cmd)` opens a
// process substitution here. bash says yes and ksh93, zsh and dash say no —
// measured, and the three that say no have process substitution everywhere
// else — so the answer belongs to the position and is applied by handing the
// operand's lexer a grammar that has been told.
//
// The grammar is made once a parser and shared by every operand's lexer,
// which never writes to it: a copy each was most of what an operand's lexer
// cost (#6381). Parser.SetDialect forgets it.
func (p *Parser) operandDialect() *Dialect {
	if p.dialect.ProcessSubstitutionInParamOperand || !p.dialect.ProcessSubstitution {
		return &p.dialect
	}
	if p.operand == nil {
		d := p.dialect
		d.ProcessSubstitution = false
		p.operand = &d
	}
	return p.operand
}

// scanNestedExpansion peels one substitution off the front of s, for the
// grammar where an expansion may stand where a parameter name would.
//
// The extent is measured by lexing rather than by counting braces here: the
// lexer already knows that a `}` inside quotes does not close one and that
// `$(` ends at its own parenthesis, and a second counter beside it would be a
// second answer to the same question. What comes back has to be exactly one
// substitution span at the front — anything else is not this shape, and the
// caller then reads the text the ordinary way and fails the ordinary way.
//
// The quoting the outer expansion was written in is carried in, because the
// inner one is written inside it and the lexer's answers depend on it. A
// fresh lexer with no quoting read `"${${:-${w::=%F{070\}}}+}"` as if the
// word stood bare, which turns BareBraceNestsInExpansion back on for the
// inner: the `{` of `%F{` opened a level, the expansion then ran past the
// `}` that closes it, and what was left over came out as the literal text
// `}+`. Measured on zsh 5.9.2 — quoted, that whole word is the empty string
// and `$w` is `%F{070}` — and it is what powerlevel10k's prompt is built
// out of (#2048).
func (p *Parser) scanNestedExpansion(s string, at Pos, q Quoting) (inner *Word, rest string, ok bool) {
	if p.depth >= maxParamDepth {
		p.fail("expansions nested too deeply")
		return nil, "", false
	}
	p.depth++
	defer func() { p.depth-- }()

	// A *braced* parameter expansion, or a substitution written with
	// parentheses. Measured: `${$v}` and `${$v#a}` are a bad substitution in
	// the shell with the grammar, where `${${v}}` and `${${v}#a}` are not, so
	// the braces are part of the shape rather than decoration — and `${$}` is
	// the parameter named `$`, which is not this at all. `${$'x'}` opens with
	// a dollar and is not a substitution either: the quoting carries it, and
	// the span is literal text.
	// Or the same substitution in double quotes, which is what `${(@f)"$(cmd)"}`
	// is written with and is a *different program* from the unquoted one:
	// quoted, the inner comes to one field and the outer flags split that;
	// unquoted, it is split on IFS first and the flags then see several.
	// Measured on zsh 5.9.2 — `${(@f)"$(printf "a b\nc")"}` is two fields
	// and `${(@f)$(printf "a b\nc")}` is three.
	//
	// Only double quotes, and only around a substitution: `${"abc"}`,
	// `${'$(cmd)'}` and `${"$v"}` are all a bad substitution there, so what
	// the quotes may hold is exactly what they may hold without them.
	quoted := strings.HasPrefix(s, `"`)
	body := s
	if quoted {
		body = s[1:]
	}
	if !strings.HasPrefix(body, "${") && !strings.HasPrefix(body, "$(") {
		return nil, "", false
	}
	// Which is also the whole of the test, for the quoted spelling as much as
	// the bare one. A kind check on the span behind it could not be reached:
	// those two prefixes lex to a substitution and nothing else does, so a
	// guard on the kind was a branch no mutation could tell from its absence
	// — and a check that the span came back *double*-quoted is unreachable
	// for the same reason, because the only quote stripped above is a `"`.
	// The single-quoted spelling is refused by that strip and by nothing
	// else, which is where to look if `${(@f)'$(cmd)'}` ever starts parsing.
	sub := newLexer(s, &p.dialect)
	// Where the substitution ended: the next span's start, or the whole of
	// what was read when it was the only one. A span records where it began
	// and not where it stopped, and the neighbor's position is the same fact
	// read from the other side.
	var spans []Span
	var end int
	if q == DoubleQuoted {
		// The same reader quotedWordFrom uses, for the same reason: it is
		// the one that knows this text stands in double quotes, and a
		// second spelling of that knowledge beside it would be a second
		// answer to the same question.
		spans = sub.scanDoubleBody(at, false)
		end = sub.off
	} else {
		t := sub.Next()
		if t.Kind != TokWord {
			return nil, "", false
		}
		spans, end = t.Spans, int(t.End.Offset)
	}
	if len(spans) == 0 {
		return nil, "", false
	}
	if len(spans) > 1 {
		end = int(spans[1].Pos.Offset)
	}
	if end > len(s) {
		return nil, "", false
	}
	return p.newWord(spans[:1], at, at), s[end:], true
}

// flagGroupClose is the index in an expansion's inner source of the `)` that
// closes the flag group it opens with, or -1 where the scan cannot reach one.
//
// The scan is deliberately shallow: it honors a backslash and stops at a
// nested `(`, which is what the shell whose refusal reads this does.
// Measured on ksh93u+, 2026-09-12: `${(s.:.)x}` and `${(ps:\):)x}` both name
// the text after their group's `)`, and `${(l(3))x}` goes back to naming the
// `(` — so a group with a `(` inside it is one this cannot read either.
func flagGroupClose(src string) int {
	for i := 1; i < len(src); i++ {
		switch src[i] {
		case '\\':
			i++
		case '(':
			return -1
		case ')':
			return i
		}
	}
	return -1
}

// flagGroupTailExpandable are the characters that make the shell reading this
// tail keep the word as written rather than flatten it: the two that begin an
// expansion, the four that make it a pattern, and the one that begins a brace
// range. See Error.FlagGroupWordTail.
const flagGroupTailExpandable = "$`*?[(){"

// flagGroupTailEnd is how far into a refused flag group's word tail the
// quoted-back text reaches. The tail is the rest of the *word*, but the
// shell reading it stops at an operator character even inside quotes, and at
// a `(` that stands where a function definition's would.
//
// Measured on ksh93u+ 2012-08-01, 2026-09-12, `env -i` with a scratch HOME,
// `-c`:
//
//	echo "${(U)a|b}"      a       and the same for & ; < > and a blank
//	echo "${(U)a)b}"      a       a `)` with no `(` of its own
//	echo "${(U)a(b}"      a       a `(` after a name character
//	echo "${(U)a-(b)c}"   a-(b)c}""  one that is not, and its `)`
//	echo "${(U)a@(b)c}"   a@(b)c}""  the pattern spellings likewise
//
// Row four is the discriminating one: `(` alone would have cut `a-(b)c` at
// the paren, and "balanced parens are fine" would have kept `a(b)c`.
//
// None of it reaches inside a substitution the tail carries. `${(@f)"$(printf
// "a b")"}` quotes the whole tail back, blank and all, and so does
// `${(U)`printf a b`}` — which is why the scan tracks a paren depth and a
// backtick rather than stopping at the first operator character it sees.
// flagGroupTailStopsBeforeParen are the characters other than a name's that
// stop a tail at a `(` written straight after them. Measured 2026-10-04 on
// ksh93u+ 2012-08-01, `echo "${(U)x}aC(b)c"` for each C:
//
//	stops at the (     ] [ . / : = , ^ #
//	reads on past it   } % ~ + * ? ! - @ $
//
// so `"${(S)str[(i)X]}"` is quoted back as `str[` and `${(S)w##(a|ab)}` as
// `w##`.
const flagGroupTailStopsBeforeParen = "[]./:=,^#"

func flagGroupTailEnd(src string) int {
	depth, tick := 0, false
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '\\':
			i++
		case '`':
			tick = !tick
		case '|', '&', ';', '<', '>', ' ', '\t', '\n':
			if depth == 0 && !tick {
				return i
			}
		case '(':
			if depth > 0 || tick {
				depth++
				continue
			}
			// The same name test the rest of this file reads, with the
			// index given as an interior one: a digit counts here, since
			// what is being asked is whether the character before the `(`
			// could have ended a function's name.
			if i > 0 && (isNameByte(src[i-1], 1) || strings.IndexByte(flagGroupTailStopsBeforeParen, src[i-1]) >= 0) {
				return i
			}
			depth++
		case ')':
			if depth == 0 {
				if tick {
					continue
				}
				return i
			}
			depth--
		}
	}
	return len(src)
}

// flagGroupTail is the text a refused flag group's word tail is quoted back
// as. See Error.FlagGroupWordTail for the measurement, and for the shapes
// this does not reproduce.
func flagGroupTail(src string) string {
	src = src[:flagGroupTailEnd(src)]
	if strings.ContainsAny(src, flagGroupTailExpandable) {
		// Something in the tail keeps the word from being flattened, so the
		// quotes stay as written — and where the tail holds an *unmatched*
		// one, which is what a group written inside a quoted word leaves
		// behind, the shell writes that closing quote a second time.
		if strings.Count(src, `"`)%2 == 1 {
			return src + `"`
		}
		return src
	}
	return strings.Map(func(r rune) rune {
		if r == '\'' || r == '"' {
			return -1
		}
		return r
	}, src)
}

// placeLinesIn re-numbers spans read out of a fragment of the script — an
// expansion's operand, a subscript — so that the lines they carry are the
// file's.
//
// A fragment is lexed on its own, so a span it yields is numbered from the
// fragment's first line and not from the file's. That number reaches a
// reader: a `$( … )` refused inside a `${ … }` operand was located at line 1
// wherever in the script it stood, in every dialect, where every reference
// shell names the line it is on (#3810). The fragment's first line is the
// line the expansion opens on, because a `${` and the operand inside it are
// separated by an operator and never by a newline.
//
// **The line alone**, and the offset and the column are left as the fragment
// counted them. Those two would have to be measured from where the operand's
// text begins inside the braces, which nothing here knows — every literal
// span an operand yields is already given the expansion's own position
// rather than one of its own, so they were never the fragment's to state.
//
// A no-op for an expansion on the first line, which is the whole of what
// keeps this off the common path.
func placeLinesIn(spans []Span, at Pos) []Span {
	if at.Line <= 1 {
		return spans
	}
	out := make([]Span, len(spans))
	copy(out, spans)
	for i := range out {
		if out[i].Pos.Line > 0 {
			out[i].Pos.Line += at.Line - 1
		}
	}
	return out
}

// markInsideASubscript marks the expansions written directly in a subscript's
// word as being there, and quoted says the expansion the subscript belongs to
// was inside double quotes. See ParamExpr.InsideASubscript. Those further in
// are marked by the subscript they stand in, which was read first.
func markInsideASubscript(w *Word, quoted bool) {
	if w == nil {
		return
	}
	for _, s := range w.Spans {
		if s.Kind != ParamExp || s.Param == nil {
			continue
		}
		s.Param.InsideASubscript = true
		if s.Param.IndexFlags != nil && quoted {
			s.Param.IndexFlags.PatternSpendsAnEscapedQuote = true
		}
	}
}

// indexUnescaped is the first c in s that no backslash protects.
func indexUnescaped(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case c:
			return i
		}
	}
	return -1
}

// flagGroupBodyRefusal is the token the dialect with no flag groups blames
// when the text inside a group's parentheses is one it cannot read, or ""
// where that text reads and the rest of the word is quoted back instead.
//
// That shell reads the parentheses after `${` as a list of commands, and
// a word ending in `:` at the start of a command as a label that a command
// must follow. So the refusals are the ones a list makes: an operator with
// no command in front of it, a pipe with none after it, and a label with
// nothing to label. Measured 2026-10-04 on ksh93u+ 2012-08-01, `echo
// ${GROUPx}y` under `-c`:
//
//	(|)  (|a)  (j:|:)  (a:|b)  (a: |b)  (a.b:|c)   `|' unexpected
//	(||a)  (j:||:)  (a:||b)                        `||' unexpected
//	(&&a)  (a:&&b)                                 `&&' unexpected
//	(a|;b)  (a:;b)                                 `;' unexpected
//	(a;|b)                                         `|' unexpected
//	()  (a|)  (a||)  (a&&)  (a:)  (a: )  (&)  (a:&)   `)' unexpected
//
// and the tail as before for `(a|b)`, `(a||b)`, `(a | b)`, `(:|a)`,
// `(a:b|c)`, `(a:b:|c)`, `('a:'|b)`, `(a\:|b)`, `(x a:|b)`, `(a&b)`,
// `(&a)`, `(a&)`, `(a:&b)`, `(a;)`, `(;)`, `(a&;)` and `(a&|b)`. A label is
// a name, dots allowed, then the colon, at the start of a command: `a:b:`
// is a word, and so is anything quoted.
//
// The shapes the table does not settle — `(;|a)` reads where `(a;|b)` does
// not, and `&` is let through in places a pipe is not — are answered with
// "" rather than guessed, which leaves them on the tail they had before.
func flagGroupBodyRefusal(body string) string {
	const (
		atStart   = iota // nothing yet
		afterWord        // a command has a word
		needsCmd         // after |, || or &&
		afterSemi        // after a ; that followed a command
		afterAmp         // after a & that followed a command
		startAmp         // after a & with nothing in front of it
		label            // after a label
	)
	state := atStart
	for i := 0; i < len(body); {
		c := body[i]
		switch c {
		case ' ', '\t':
			i++
			continue
		case '|', '&', ';':
			op := string(c)
			if i+1 < len(body) && body[i+1] == c && c != ';' {
				op += string(c)
			} else if c == ';' && i+1 < len(body) && body[i+1] == ';' {
				return ""
			}
			i += len(op)
			switch op {
			case "|", "||", "&&":
				switch state {
				case afterWord:
					state = needsCmd
				case atStart, label, afterSemi:
					return op
				case needsCmd:
					return op
				default:
					return ""
				}
			case ";":
				switch state {
				case afterWord:
					state = afterSemi
				case needsCmd, label:
					return ";"
				default:
					return ""
				}
			case "&":
				switch state {
				case afterWord:
					state = afterAmp
				case atStart:
					state = startAmp
				case label:
				default:
					return ""
				}
			}
			continue
		}
		// A word, up to a blank or an operator.
		start := i
		quoted := false
		for i < len(body) && !strings.ContainsRune(" \t|&;", rune(body[i])) {
			switch body[i] {
			case '\\':
				quoted = true
				i++
			case '\'', '"':
				quoted = true
				if j := strings.IndexByte(body[i+1:], body[i]); j >= 0 {
					i += j + 1
				}
			}
			i++
		}
		word := body[start:min(i, len(body))]
		switch state {
		case atStart, needsCmd, afterSemi, startAmp:
			if !quoted && isFlagGroupLabel(word) {
				state = label
				continue
			}
		case label:
			// A second label, or a word after one, is a shape the table
			// does not hold apart from a command. Answer nothing.
			if !quoted && isFlagGroupLabel(word) {
				return ""
			}
		}
		state = afterWord
	}
	switch state {
	case atStart, needsCmd, label, startAmp:
		return ")"
	}
	return ""
}

// isFlagGroupLabel reports a word that is a name, dots allowed, then a colon.
func isFlagGroupLabel(w string) bool {
	name, ok := strings.CutSuffix(w, ":")
	if !ok || name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c != '.' && !isNameByte(c, i) {
			return false
		}
	}
	return true
}
