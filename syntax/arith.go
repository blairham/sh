// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package syntax

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The arithmetic expression tree, from docs/spec/grammar/arithmetic.md.
//
// Operators are held as their source spelling rather than as an enum. There
// are around thirty of them, they are already unambiguous strings, and every
// consumer either switches on them or prints them; a parallel set of constants
// would be a second thing to keep in step for no gain.

// ArithExpr is a node in an arithmetic expression.
//
// The arithmetic parser reads an expression's text as one string and places
// every node it builds at the position the expression itself started, so Pos
// and End of any node in one expression both report that same position.
type ArithExpr interface {
	Node
	arithNode()
}

// ArithNum is a numeric literal, kept as written.
//
// The text is not converted here, because what it means is a dialect
// question: a leading zero is octal everywhere but zsh, where `0100` is one
// hundred rather than sixty-four. Converting at parse time would bake one
// answer into the tree.
type ArithNum struct {
	Text string
	// Tail is the expression's text from this numeral's first byte to the
	// end of it, so it is Text plus whatever was written after — the spaces
	// before a closing `))` included.
	//
	// Kept for one diagnostic, the way [ArithCall].Within is: the shell that
	// reads only part of a numeral too large for the machine word quotes the
	// *tail* back rather than the digits it read. Measured 2026-09-16 on zsh
	// 5.9.2, which is the only column that says anything at all:
	//
	//	$(( 9223372036854775808 + 1 ))   … digits: 9223372036854775808 + 1
	//	$(( 9223372036854775808 ))       … digits: 9223372036854775808
	//	$((9223372036854775808))         … digits: 9223372036854775808
	//
	// Recorded by the parser rather than found by the evaluator, which
	// cannot: a search for the digits blames the first of two identical
	// numerals twice, and the trailing blank in the middle row is exactly
	// the kind of difference a search cannot see.
	Tail  string
	Start Pos
	Stop  Pos
}

// Pos returns the position of the expression the numeral is in; see
// [ArithExpr].
func (n *ArithNum) Pos() Pos { return n.Start }

// End returns the same position as Pos; see [ArithExpr].
func (n *ArithNum) End() Pos   { return n.Stop }
func (n *ArithNum) arithNode() {}

// ArithVar is a bare name, which inside arithmetic is a variable reference.
// An unset one is zero rather than an error.
type ArithVar struct {
	Name string
	// Special is a special parameter standing as an operand — `?`, `$` or
	// `#` — which is a value and not a name a script may assign. See
	// Dialect.ArithSpecialParameterOperands.
	Special bool
	Start   Pos
	Stop    Pos
}

// Pos returns the position of the expression the name is in; see
// [ArithExpr].
func (n *ArithVar) Pos() Pos { return n.Start }

// End returns the same position as Pos; see [ArithExpr].
func (n *ArithVar) End() Pos   { return n.Stop }
func (n *ArithVar) arithNode() {}

// ArithCharCode is the character-code operator: `#name` is the code of the
// first character of that parameter's value, and `##c` the code of the
// character written out.
//
// Not a unary operator, because its operand is not an expression: `#b` reads
// the *parameter* b rather than b's arithmetic value, and `##a` reads a
// character where an expression would read a name. It is a primary, and the
// two spellings differ in how the operand is read rather than in what the
// result means.
type ArithCharCode struct {
	// Op is `#`, `##` or `''`, kept because it decides how Char is read:
	// `$((##\n))` is a newline and `$((#\n))` the letter n. `''` is the
	// character *constant* rather than an operator — `$(( 'a' ))` — and reads
	// its character the way `##` does, escapes and all.
	Op string
	// Name is the parameter whose first character is taken, empty when the
	// operand is a character or when there is no operand at all. A `#` with
	// nothing it can read is zero rather than a refusal, measured.
	Name string
	// Char is the character the operand spells out, as written — `a`, `\n`,
	// `\x41`. The escapes are decoded where Op says they are, which is done
	// against the dialect's table rather than here.
	Char string
	// Subscripted records a `[…]` written after the name. The shell reads it
	// and then finds nothing under the whole of it, so `$((#a[1]))` is zero
	// however `${a[1]}` reads — measured, and a fact about that shell rather
	// than a rule anything derives.
	Subscripted bool
	Start       Pos
	Stop        Pos
}

// Pos returns the position of the expression the operator is in; see
// [ArithExpr].
func (n *ArithCharCode) Pos() Pos { return n.Start }

// End returns the same position as Pos; see [ArithExpr].
func (n *ArithCharCode) End() Pos   { return n.Stop }
func (n *ArithCharCode) arithNode() {}

// ArithOutput is the bracketed output-format specifier — `[#16]`, `[##16]`,
// `[#16_4]`, `[#_]` — which says the base the expression's *result* is
// written in and how its digits are grouped.
//
// One node, at the top of the tree, however many specifiers the text held and
// wherever they stood. That is not a simplification: the construct is lexical
// in the dialect that has it, so it takes effect from a branch that is never
// evaluated and from a position after the value it formats, and the textually
// last one wins. A node where the specifier was written would answer all three
// of those wrongly. See [Dialect.ArithOutputFormat] for the measurements.
//
// The value of the node is the value of X, unchanged — the format is a
// side-channel to whoever writes the answer down and is not arithmetic. It
// reaches two of them: the text an arithmetic expansion produces, and the text
// an assignment inside the expression stores.
type ArithOutput struct {
	// Base is the base the result is written in, and Based says one was
	// written at all: `[#_]` groups decimal digits and names no base, which
	// is not the same as naming zero — `[#0]` is a base out of range and is
	// refused. Two fields rather than a sentinel because the refusal has to
	// quote the number back.
	//
	// Whether a base is one the dialect can spell is not decided here: the
	// range is a property of the alphabet a shell renders in, so it is
	// checked where that alphabet is, and a base out of range is a *runtime*
	// failure rather than a parse one.
	Base  int
	Based bool
	// Prefixed says the `base#` is written in front of the digits, which is
	// the single `#` spelling: `[#16] 255` is `16#FF` and `[##16] 255` is
	// `FF`. Base ten writes no prefix under either spelling.
	Prefixed bool
	// Group is how many digits stand between `_` separators, and 0 for no
	// grouping. A bare `_` with no number after it is three.
	Group int
	// Text is the specifier as written, brackets included, for a diagnostic
	// that quotes it back.
	Text string
	// X is the expression, and nil when the text held nothing but the
	// specifier: `$(( [#16] ))` is `16#0`, not a failure.
	X     ArithExpr
	Start Pos
	Stop  Pos
}

// Pos returns the position of the expression the format was written in; see
// [ArithExpr].
func (n *ArithOutput) Pos() Pos { return n.Start }

// End returns the same position as Pos; see [ArithExpr].
func (n *ArithOutput) End() Pos   { return n.Stop }
func (n *ArithOutput) arithNode() {}

// ArithUnary is a prefix or postfix operator.
type ArithUnary struct {
	Op string // + - ~ ! ++ --
	// Postfix distinguishes `x++` from `++x`, which differ in what they
	// evaluate to even though they have the same effect.
	Postfix bool
	X       ArithExpr
	Start   Pos
}

// Pos returns the position of the expression the operator is in; see
// [ArithExpr].
func (n *ArithUnary) Pos() Pos { return n.Start }

// End returns the operand's End, which is the same position; see [ArithExpr].
func (n *ArithUnary) End() Pos   { return n.X.End() }
func (n *ArithUnary) arithNode() {}

// ArithBinary is any infix operator, including the sequence operator.
type ArithBinary struct {
	Op   string
	X, Y ArithExpr
	// YStart is the byte offset, within the expression's own text, where the
	// right operand was written — after the operator and after the blanks
	// behind it.
	//
	// It is here because the tree cannot answer the question a diagnostic
	// asks. A shell that blames a division by zero blames the *divisor as
	// written*, parentheses and sign included — `1/((0))` names `((0))` and
	// `1/-0` names `-0` — and the tree records what an operand is rather than
	// the characters it was spelled with, so a parenthesised divisor has no
	// text of its own to name and a signed one has the wrong text. Searching
	// the expression for the operand's leaf text answers neither, and answers
	// `0/0` with the dividend. The offset is the only thing that does.
	YStart int
	// TailStart is the byte offset, within the expression's own text, where
	// the text a failed exponent blames begins. It is set on `**` alone.
	//
	// **Where the right operand ends decides it.** The blame starts at the
	// first token written after the exponent, and where nothing is, at the
	// exponent's own last token. Measured 2026-12-28 on bash 5.3.20, five
	// runs a row, every run identical (#7970):
	//
	//	11 + 2**-1 + 3   error token is "+ 3"
	//	1+2**-1*3        "*3"
	//	(2**-1)+5        ")+5"
	//	2**-1?3:4        "?3:4"
	//	2**-1            "1"
	//	1 + 2**-1        "1"
	//	2**-(1)          ")"
	//	2**-a[0]         "a[0]"
	//	2**-x++          "++"
	//
	// The leaf's spelling cannot answer it: `1 + 2**-1` holds a `1` before
	// the one that failed, and `2**-(1)` names a parenthesis no leaf has.
	TailStart int
}

// Pos returns the left operand's Pos; see [ArithExpr].
func (n *ArithBinary) Pos() Pos { return n.X.Pos() }

// End returns the right operand's End; see [ArithExpr].
func (n *ArithBinary) End() Pos   { return n.Y.End() }
func (n *ArithBinary) arithNode() {}

// ArithCond is `c ? a : b`.
type ArithCond struct {
	Cond, Then, Else ArithExpr
}

// Pos returns the condition's Pos; see [ArithExpr].
func (n *ArithCond) Pos() Pos { return n.Cond.Pos() }

// End returns the End of the expression after the `:`; see [ArithExpr].
func (n *ArithCond) End() Pos   { return n.Else.End() }
func (n *ArithCond) arithNode() {}

// ArithIndex is `name[expr]` inside an arithmetic expression.
//
// The subscript is an expression of its own — `a[i+1]` — and neither the name
// nor the subscript is written with a `$`, which is what makes this a node
// rather than an expansion: `${a[1]}` is substituted before the expression is
// read, and `a[1]` is read as part of it.
type ArithIndex struct {
	Name string
	// Index is the subscript read as an expression, and nil when the text
	// will not read as one — `m[.accept-line]`, whose brackets hold a key and
	// not a sum. That is not a parse failure, because whether it is a key or
	// an expression depends on an attribute of the name, which the parser
	// cannot see: see Sub, and subscript. Nil also when the brackets held
	// nothing: see Empty.
	Index ArithExpr
	// Sub is the subscript exactly as it was written, brackets excluded.
	//
	// Kept beside the parsed expression because a subscript is only an
	// expression when the name is an indexed array. On an associative one it
	// is a key — `m[k]` is the element stored under the two characters, not
	// the one at whatever `k` evaluates to — and which of the two a name is
	// cannot be known until it runs. Measured unanimous in the three shells
	// with the attribute, whitespace included: `m[ k ]` is a different key
	// from `m[k]`, in an expression exactly as in `${m[ k ]}`.
	Sub string
	// SubMarked is Sub with the value marks still on it, so a reader that
	// has to tell a quote the *script* wrote from one a value carried can.
	//
	// Sub is what a diagnostic quotes back and what an expression is read
	// out of, and neither of those wants a mark in it. An associative
	// array's key is the one reading that does: quote removal is performed
	// over a subscript there, and it has to leave a value's own quote
	// characters alone. Measured 2026-09-16 from a script file with
	// `typeset -A a; a["'q'"]=21; a[q]=22; k="'q'"`, `$(( a[$k] ))` is 21 in
	// bash 5.3.20 and in ksh93u+ 2012-08-01 — the value's quotes are two
	// characters of the key and not a quotation — where the same two
	// characters written in the source name the element under `q`.
	//
	// Empty when the brackets held nothing, exactly as Sub is. See
	// syntax.ArithValueMark for what the marks are and who puts them on.
	SubMarked string
	// Empty says the brackets were written with nothing at all between
	// them — `a[]` — which is what `a[$w]` becomes when `$w` holds the empty
	// string, because an arithmetic expansion substitutes its parameters
	// before the expression is read. Index is nil and Sub is empty then, and
	// neither of those alone would say it: a node with no subscript at all is
	// an ArithVar and never reaches here.
	//
	// Accepted by the grammar rather than refused, because every shell in the
	// panel with subscripts parses it and answers at run time — bash reports
	// a bad subscript and carries on with zero, ksh93 is silently zero, zsh
	// makes it depend on whether the name exists — and three run-time answers
	// are a semantics axis and not a parse error. It is refused in one
	// position still: an *assignment target*, `(( a[] = 9 ))`, where the same
	// three shells part again and part differently.
	Empty bool
	// Flags is the parenthesized flag group the subscript opened with, where
	// the dialect has them — `$(( a[(r)20] ))` is the element whose value is
	// `20`, exactly as `${a[(r)20]}` is.
	//
	// Index is nil when a group is present and Sub still holds the whole
	// subscript as written, group included, so a diagnostic quotes back what
	// the source said. The operand behind the group is Flags.Arg, and it is
	// a *literal* word: an arithmetic expression has already been expanded
	// once by the time it is parsed, so a `$` left in it is a `$` and not
	// the start of anything.
	//
	// The group is carried here rather than resolved in the parser for the
	// reason Sub is: what a group selects depends on whether the name is an
	// association, which the parser cannot see.
	Flags *SubscriptFlags
	// UnclosedQuote says the brackets were found only once the scan gave up
	// on a quotation that never closed.
	//
	// A subscript's brackets are scanned *through* quotations where the
	// dialect has them, so a `]` written inside quotes is a character of a
	// key and closes nothing — see Dialect.ArithSubscriptQuoting. A
	// quotation that never closes is not one, and the brackets are then
	// found by scanning again with the quoting ignored, which is how
	// `a[q'r]` comes to name the three-character key it looks like.
	//
	// The panel parts over whether that second scan is allowed to produce a
	// subscript at all, so the fact that it was needed is recorded here
	// rather than decided here: the parser cannot see the option a session
	// carries and cannot see which dialect's answer is wanted. See
	// interp.Semantics.ArithSubscriptQuotationMustClose.
	//
	// It is only ever reachable from text that arrived **already expanded**.
	// A quotation a script writes inside an arithmetic subscript is closed
	// before the word is lexed or the word itself is unterminated, so
	// `(( a[q'r]++ ))` written out is `unexpected EOF while looking for
	// matching \`''` in bash 5.3.20 and `'' unmatched` in ksh93u+ — measured
	// 2026-09-20 — and never reaches a subscript scan at all.
	UnclosedQuote bool
	Start         Pos
	Stop          Pos
}

// Pos returns the position of the expression the element is named in; see
// [ArithExpr].
func (n *ArithIndex) Pos() Pos { return n.Start }

// End returns the same position as Pos; see [ArithExpr].
func (n *ArithIndex) End() Pos   { return n.Stop }
func (n *ArithIndex) arithNode() {}

// ArithCall is `name(args)` inside an arithmetic expression: a *math
// function*, whose value is produced by running a shell function.
//
// Two shells in the panel have the construct — zsh through `functions -M`,
// and ksh93 through a built-in table it needs no registration for — so the
// grammar is a dialect's, [Dialect.ArithFunctionCall], and where it is off
// the `(` after a name is a leftover operator, which is the complaint bash,
// dash and ash make about `mf(5)`. ksh93 was in that list until 2026-09-12
// and does not belong in it: `$(( sqrt(4) ))` is `2` there. See
// Dialect.ArithFunctionCall for the run.
//
// The name is not resolved here and does not have to exist: an unregistered
// name is a runtime failure with its own sentence, not a parse error, which is
// measured in both columns — `$(( nosuchmf(1) ))` is `unknown function:
// nosuchmf` in zsh 5.9.2 and `nosuchmf(1) : unknown function` in ksh93u+, and
// never a syntax complaint in either.
//
// The two word it over different extents, which is why the sentence cannot be
// written from one of them. zsh names the name; ksh93 names the expression
// from the first byte of the name to the *end of the expression*, so
// `$(( 1 + nosuchmf(1) + 2 ))` is `nosuchmf(1) + 2 : unknown function` and a
// subscript, being its own expression, is `$(( x[nosuchmf(1)] ))` →
// `nosuchmf(1): unknown function`. Measured 2026-09-12; see
// interp.Diagnostics.MathFunctionUnknown, whose second verb is that tail and
// which Within and Offset below are what answer.
type ArithCall struct {
	Name string
	// Args are the arguments, each an expression of its own. `mf()` with
	// none is a call and not a name: zsh registers a math function with a
	// minimum of zero and takes `$(( mf() ))`.
	Args []ArithExpr
	// Text is the call exactly as it was written, from the first byte of
	// the name through the closing parenthesis.
	//
	// Kept because the one shell with the construct quotes it back verbatim
	// when the count of arguments is wrong: measured 2026-09-08,
	// `$(( mf( 5 , 6 ) ))` against a one-argument registration is
	// `wrong number of arguments: mf( 5 , 6 )`, spaces and all, so the
	// sentence is the source text rather than a rendering of the tree.
	Text string
	// ArgumentsAreText says the text between the parentheses is not an
	// argument list this reader could make sense of, so Args is empty and
	// Text is all there is.
	//
	// **The registration is what decides, and it does not exist yet.** A
	// string math function takes that text raw and unevaluated — `sf( a , b
	// c )` passes the one argument ` a , b c ` — and the registration that
	// says so is made by a builtin at run time, several hundred lines after
	// the program was read. So the reader cannot refuse here without
	// refusing a program the shell it models runs, and it cannot accept
	// silently either: a name that turns out *not* to be registered that way
	// still owes a complaint. Keeping the text and saying that it is text is
	// what lets the evaluator answer both.
	//
	// Both columns with the construct defer in exactly this way, so it is
	// not a dialect's question. Measured 2026-09-26 from a script file with
	// a `print` on the line in front: `$(( sqrt( a , b c ) ))` is
	// `arithmetic syntax error` at run time in ksh93u+ and `unknown
	// function: sqrt` in zsh 5.9.2, and both print the line before it — so
	// the file is read either way, and the name is resolved before the
	// argument text is weighed at all.
	ArgumentsAreText bool
	// Within is the whole expression the call was written in, and Offset the
	// byte position of the call's first byte inside it — so `Within[Offset:]`
	// is the text from the name to the end of the expression.
	//
	// Both are here because the other shell with the construct words its two
	// sentences over extents *larger* than the call: the tail for a name it
	// does not know, and the expression entire, blanks and all, for a call
	// whose argument count is wrong. Measured 2026-09-13 on ksh93u+
	// 2012-08-01:
	//
	//	$(( 1 + nosuchmf(1) + 2 ))   nosuchmf(1) + 2 : unknown function
	//	$((nosuchmf(1)))             nosuchmf(1): unknown function
	//	$(( atan(1,2) ))              atan(1,2) : function has wrong number
	//	                             of arguments
	//
	// Recorded by the parser rather than reconstructed by the evaluator,
	// which cannot: a subscript is parsed as an expression of its own, so
	// `$(( x[nosuchmf(1)] ))` blames `nosuchmf(1)` and not the brackets
	// around it, and only the parser knows which source each tree came from.
	// Both are slices of that source and neither copies it.
	Within string
	Offset int
	Start  Pos
	Stop   Pos
}

// Pos returns the position of the expression the call is in; see
// [ArithExpr].
func (n *ArithCall) Pos() Pos { return n.Start }

// End returns the same position as Pos; see [ArithExpr].
func (n *ArithCall) End() Pos   { return n.Stop }
func (n *ArithCall) arithNode() {}

// ArithAssign is `x = e` and its compound forms.
//
// It is a separate node rather than a binary operator because its effect
// outlives the expression — `$((x=5))` leaves x set — which combined with
// short-circuiting makes evaluation order part of the specification.
type ArithAssign struct {
	Name string
	// Index is the subscript when the target is an array element, as in
	// `(( a[0] = 9 ))`, and nil when the target is a plain name.
	Index ArithExpr
	// Sub is the subscript as written, for the reason ArithIndex.Sub is.
	Sub string
	// SubMarked is Sub with the value marks still on it, for the reason
	// ArithIndex.SubMarked is: `(( a[$k] = 5 ))` stores under the key a
	// value's quote characters are part of, not under the one quote removal
	// would leave behind.
	SubMarked string
	// Flags is the group the subscript opened with, for the reason
	// ArithIndex.Flags is: `(( a[(r)20] = 9 ))` writes the element the same
	// search reads.
	Flags *SubscriptFlags
	// Empty says the brackets held nothing — `(( m[] = 4 ))` — which Index
	// and Sub cannot say between them, a plain name having neither either.
	// The same field ArithIndex carries and for the same reason: an
	// arithmetic expansion substitutes its parameters before it parses, so
	// `(( m[$w] = 4 ))` with an empty `$w` *is* this by the time the
	// expression exists.
	//
	// Carried rather than refused while parsing, which is a change: the pair
	// was a parse error in this one position while `$(( a[] ))` beside it was
	// carried, on the grounds that the three shells with the construct part
	// over the write as well as over the read. They do — and each of the
	// three writes is the same shell's *read* answer wearing a different
	// sentence, which is what makes it one axis and two wordings rather than
	// a refusal (#1764).
	Empty bool
	// UnclosedQuote is the same fact on the write side, carried so that a
	// target names the element a read of it names. See
	// ArithIndex.UnclosedQuote.
	UnclosedQuote bool
	Op            string // = += -= *= /= %= <<= >>= &= ^= |=
	Value         ArithExpr
	Start         Pos
}

// Pos returns the position of the expression the assignment is in; see
// [ArithExpr].
func (n *ArithAssign) Pos() Pos { return n.Start }

// End returns the assigned expression's End; see [ArithExpr].
func (n *ArithAssign) End() Pos   { return n.Value.End() }
func (n *ArithAssign) arithNode() {}

// arithLevel is one rung of the precedence ladder: the operators that bind at
// it, and whether it is the rung `**` occupies.
//
// The exponent rung is in the table rather than being the innermost call it
// used to be, because one dialect puts it in the middle of the ladder — see
// [ArithPrecedenceShiftsAndBitwiseBindTighter], where the bitwise operators
// bind *tighter* than `**`. Hard-coding it as the tightest binary level made
// that order unsayable.
type arithLevel struct {
	// ops are the operator spellings at this rung, left-associative.
	ops []string
	// exponent marks the rung as `**`, which is right-associative and is
	// present only where the dialect has the operator at all.
	exponent bool
}

// arithLaddersC is the binary operators by precedence, loosest first, in ISO
// C's order — which POSIX defers to and five of the six panel columns use.
var arithLaddersC = []arithLevel{
	{ops: []string{"||"}},
	{ops: []string{"&&"}},
	{ops: []string{"|"}},
	{ops: []string{"^"}},
	{ops: []string{"&"}},
	{ops: []string{"==", "!="}},
	{ops: []string{"<=", ">=", "<", ">"}},
	{ops: []string{"<<", ">>"}},
	{ops: []string{"+", "-"}},
	{ops: []string{"*", "/", "%"}},
	{exponent: true},
}

// arithLadderShiftsAndBitwiseFirst is the other order, loosest first: the
// shifts are the tightest binary rung and the three bitwise operators sit
// between `**` and the shifts. Everything else is where C leaves it.
var arithLadderShiftsAndBitwiseFirst = []arithLevel{
	{ops: []string{"||"}},
	{ops: []string{"&&"}},
	{ops: []string{"==", "!="}},
	{ops: []string{"<=", ">=", "<", ">"}},
	{ops: []string{"+", "-"}},
	{ops: []string{"*", "/", "%"}},
	{exponent: true},
	{ops: []string{"|"}},
	{ops: []string{"^"}},
	{ops: []string{"&"}},
	{ops: []string{"<<", ">>"}},
}

// arithLaddersCWithXor is C's order in the one dialect that also has the
// logical exclusive-or, which takes a rung of its own between `||` and `&&`
// there. Measured 2026-09-18 on zsh 5.9.2 under `setopt c_precedences`:
// `1 || 1 ^^ 1` is 1, so `^^` binds tighter than `||`, and `1 ^^ 0 && 0` is
// 1, so `&&` binds tighter than `^^`.
var arithLaddersCWithXor = withXorRung(arithLaddersC)

// arithLadderShiftsAndBitwiseFirstWithXor is that dialect's own order, where
// the operator shares the `||` rung instead. Measured the same day with no
// option set: `1 ^^ 1 || 1` is 1, which is the left-associative reading of
// one rung — a looser `^^` would give `1 ^^ (1 || 1)`, which is 0.
var arithLadderShiftsAndBitwiseFirstWithXor = withXorOnTheLooseRung(arithLadderShiftsAndBitwiseFirst)

// The assignment spelling is a rung op as well as an assignment operator, and
// that is measured rather than belt-and-braces: it stores nothing, so what it
// does to an expression whose left side cannot be a target is still to yield
// the exclusive-or. `x=0; $(( 1 || x ^^= 1 ))` is 0 in zsh 5.9.2, which is
// `(1 || x) ^^ 1`; the assignment reading is what `x ^^= 1 || 1` takes, and
// that one goes through assignOps before the ladder is reached at all.
//
// withXorRung is the C ladder with `^^` inserted as its own rung below `||`.
func withXorRung(base []arithLevel) []arithLevel {
	out := make([]arithLevel, 0, len(base)+1)
	out = append(out, base[0], arithLevel{ops: []string{"^^=", "^^"}})
	return append(out, base[1:]...)
}

// withXorOnTheLooseRung is the other ladder with `^^` added to the loosest
// rung, which is `||`.
func withXorOnTheLooseRung(base []arithLevel) []arithLevel {
	out := make([]arithLevel, len(base))
	copy(out, base)
	out[0] = arithLevel{ops: []string{"||", "^^=", "^^"}}
	return out
}

var assignOps = []string{"<<=", ">>=", "*=", "/=", "%=", "+=", "-=", "&=", "^=", "|=", "="}

// assignOpsWithXor is the same list with the logical exclusive-or's
// assignment spelling in front of `^=`, so the longer operator wins.
var assignOpsWithXor = append([]string{"^^="}, assignOps...)

// assignOpsWithPow and assignOpsWithXorAndPow are those two with `**=`, which
// is [Dialect.ArithExponentAssign]'s and one shell's.
//
// It sits in front of `*=` for the same reason `^^=` sits in front of `^=`,
// and in neither case is the order what does the work: a prefix read of `*=`
// against `**=` fails on the second character either way. The order is where
// a reader looks for the answer, so the longer spelling is written first and
// the claim is not made for it.
//
// **`**=` is an assignment operator and never a rung op**, which is where it
// parts from `^^=` — that one is both, because it stores nothing and so still
// has a value where its left side cannot be a target. Measured 2026-09-26 on
// zsh 5.9.2, `x=2; $(( 1 || x **= 3 ))` is `lvalue required` where
// `$(( 1 || x ^^= 1 ))` is 0. So this list is the whole of the addition and
// no ladder gains a rung.
var (
	assignOpsWithPow       = withPowAssign(assignOps)
	assignOpsWithXorAndPow = withPowAssign(assignOpsWithXor)
)

func withPowAssign(base []string) []string {
	return append([]string{"**="}, base...)
}

// arithParser is a precedence-climbing parser over one expression's text.
type arithParser struct {
	src  string
	off  int
	at   Pos
	p    *Parser
	dial Dialect
	// blame is where the text a leftover failure names begins: the cursor
	// after the whitespace in front of it, but *before* any double quote the
	// dialect steps over.
	//
	// The two part only in the dialect that skips a quote, and there the
	// measurement says they must: `$(( "1" "2" ))` is reported against
	// ``" "2" `` in zsh 5.9.2 — the quote it read through is in the sentence
	// — while `$(( 1 2 ))` is reported against `2 ` with the space gone. So
	// the reader consumes the whitespace after a token and stops at a quote,
	// and blaming from the cursor alone would have dropped a quote from every
	// such sentence.
	blame int
	// conditionals counts how many `?` frames are open, so that the byte the
	// dialect reads as a token wherever it stands is still the conditional's
	// where a conditional is waiting for one.
	conditionals int
	// format is the output specifier the text held, and the *last* one when
	// it held several: `$(( [#16] 255 + [#8] 1 ))` is written in base 8.
	// Kept on the parser rather than built into the tree where it was read,
	// because the construct is lexical — see ArithOutput.
	format *ArithOutput
	// expanded says the text arrived already expanded, so the substitutions
	// written in it have happened once and a `$` still standing is a
	// character of the result. A subscript and a substring's range are the
	// two texts that reach the reader that way — see
	// [Parser.ParseArithExpanded] — and there a `$` begins no operand, which
	// is what the panel is measured to say (#3047).
	expanded bool
	// stopped is where the last skip ended, which makes space idempotent:
	// several frames ask for it at the same cursor on the way down, and only
	// the first of them may move blame. Without it the second call would
	// re-blame from *after* a quote the first had stepped over. -1 rather
	// than 0 so that the first call at the start of the text still runs.
	stopped int
	// lastToken is where the token the cursor last stepped past began: space
	// sets it to the previous stop on its way to the next one. It is what an
	// exponent's failure blames when nothing was written after the exponent
	// — see [ArithBinary].TailStart.
	lastToken int
}

// arithLadder is the ladder this dialect reads binary operators with.
func (a *arithParser) arithLadder() []arithLevel {
	if a.dial.ArithPrecedence == ArithPrecedenceShiftsAndBitwiseBindTighter {
		if a.dial.ArithLogicalXor {
			return arithLadderShiftsAndBitwiseFirstWithXor
		}
		return arithLadderShiftsAndBitwiseFirst
	}
	if a.dial.ArithLogicalXor {
		return arithLaddersCWithXor
	}
	return arithLaddersC
}

// assignOps is the compound-assignment spellings this dialect has.
func (a *arithParser) assignOps() []string {
	switch {
	case a.dial.ArithLogicalXor && a.dial.ArithExponentAssign:
		return assignOpsWithXorAndPow
	case a.dial.ArithLogicalXor:
		return assignOpsWithXor
	case a.dial.ArithExponentAssign:
		return assignOpsWithPow
	}
	return assignOps
}

// hasExpansion reports whether an arithmetic expression contains something
// that has to be expanded before the expression can be read.
//
// `$(( $x$y ))` with x=`1+` and y=`2` is 3 in every shell in the panel: the
// text is substituted first and the *result* is the expression. So an
// expression with a `$` or a backtick in it has no tree until it runs, and a
// tree built now would be built from something that is not the program.
func hasExpansion(src string) bool {
	if strings.IndexByte(src, ArithValueMark) < 0 {
		return strings.ContainsAny(src, "$`")
	}
	return UnmarkedExpansion(src)
}

// UnmarkedExpansion reports whether text holds a `$` or a backtick the
// *script* wrote, as against one a value carried.
//
// A marked byte is a character of a value and begins nothing. Measured
// 2026-09-15 and recorded on [Parser.ParseArithExpanded]: `k='$(cmd)';
// a[$k]=V` runs nothing in any column, so a `$` that arrived inside a
// subscript's brackets is not an expansion waiting to happen. The same text
// arriving with the *brackets* — `e='a[$k]'; $(( $e ))` — has no mark on it
// and is expanded once, which is what every column with arrays does (#3303).
//
// Exported for the interpreter, which asks the same question of a subscript
// before deciding whether to expand it. See ArithValueMark.
func UnmarkedExpansion(src string) bool {
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case ArithValueMark:
			i++
		case '$', '`':
			return true
		}
	}
	return false
}

// MarkedExpansion reports whether text holds a `$` or a backtick a *value*
// carried, which is the half UnmarkedExpansion does not count.
//
// Exported for the same reader and for the conservative half of its rule: a
// subscript holding both is read as it stands rather than half expanded.
func MarkedExpansion(src string) bool {
	for i := 0; i+1 < len(src); i++ {
		if src[i] == ArithValueMark {
			if src[i+1] == '$' || src[i+1] == '`' {
				return true
			}
			i++
		}
	}
	return false
}

// parseArithLater is parseArith for the places where the text is read as part
// of reading the file, and where a failure is not the file's to report.
//
// No shell in the panel refuses a program for an expression it cannot read.
// `bash -n` takes `((echo hi))`, and so do ksh93 and zsh; the complaint comes
// when the command runs, so a branch that never runs never raises it and
// `false && ((echo hi)); echo reached` reaches the echo in all six. Ours
// refused the whole program instead — a parse-time answer to a run-time
// question, and the one on the conformance list for that reason.
//
// The tree a *successful* read builds is still kept, because it is the same
// tree the run would build and building it once is free. A failure is
// discarded along with the error it recorded, which leaves nil beside the raw
// text — the state an expression with an expansion in it has always been in,
// and the state [Runner.arithTree] already reads: expand, then parse, then
// evaluate. So there is nothing new on the far side of this.
//
// Rolling the error back rather than not looking is what keeps it to one
// question. The read has to happen either way for the tree, and the error is
// the only part of it that was ever wrong.
func (p *Parser) parseArithLater(src string, at Pos) ArithExpr {
	if p.dialect.BadSubstitutionAtParseTime {
		// The one exception to deferring: the dialect that refuses an
		// unreadable `${...}` while reading refuses one inside an
		// expression too, before the expression's own reading is put off.
		// Measured 2026-10-03 on ksh93u+: `if false; then echo $(( ${a b}
		// )); fi; echo r` is `syntax error at line 1: ` ' unexpected` and
		// prints nothing, as `(( ${a b} ))` and `$(( ${${a}} ))` (naming
		// `!`) are, while `$(( ${$x} ))` waits for the run like `${$x}`
		// does outside one.
		p.readExpansionsIn(src, at)
	}
	saved := p.err
	e := p.parseArith(src, at)
	if p.err != saved { //nolint:errorlint // identity: whether a new failure was recorded, not a match against a kind of error.
		p.err = saved
		return nil
	}
	return e
}

// parseArith parses the text inside `$(( … ))` or `(( … ))`.
//
// An expression containing an expansion is left alone: nil, with the raw text
// still beside it, for the interpreter to expand and read when it runs. That
// is the only thing that can — `$#` is not an operand until something knows
// what the parameters are.
//
// A failure here is recorded on the parser, which is right for the one caller
// that is reading an expression *as* the program — the interpreter, through
// [Parser.ParseArithFor], at the moment the command runs. Everything reading
// an expression while reading a file goes through parseArithLater instead.
func (p *Parser) parseArith(src string, at Pos) ArithExpr {
	return p.parseArithIn(src, at, false, true)
}

// parseArithIn is parseArith told whether the text has already been expanded,
// and whether the dialect's double-quote removal is its to run.
//
// The two readings differ in one thing and it is the first line: text that is
// still a *program's* waits for its expansions, and text that is already a
// *result* does not get a second round of them. See
// [Parser.ParseArithExpanded] for which callers are which and for the rows
// (#3047).
//
// dequote is the second question and it is a different one, because the
// removal below is a rule about **text a script wrote inside `(( … ))`** and
// about nothing else. Measured 2026-09-20, `env -i PATH=/usr/bin:/bin LC_ALL=C
// <shell> f.sh` over a script file with standard input on the null device,
// with the same four characters reached four ways:
//
//	                          bash 5.3.20                      ksh93u+  zsh 5.9.2
//	(( x = 1"0" ))            10                               refused  refused
//	let 'x = 1"0"'            arithmetic syntax error          refused  refused
//	e='x = 1"0"'; let "$e"    arithmetic syntax error          refused  refused
//	e='1"0"'; (( x = $e ))    arithmetic syntax error          refused  refused
//	x='1"0"'; (( y = x ))     arithmetic syntax error          refused  refused
//
// Row one is the whole of the removal and rows two to five are what it does
// not reach — unanimously, since the two columns without the removal refuse a
// quote wherever it came from. So a result is read with the quote standing,
// and this shell answered 10 to all five (#3941).
func (p *Parser) parseArithIn(src string, at Pos, expanded, dequote bool) ArithExpr {
	if !expanded && hasExpansion(src) {
		return nil
	}
	if dequote && p.dialect.ArithDoubleQuote == ArithDoubleQuoteRemoved {
		// Removed before anything reads the text, which is the whole of that
		// reading: it is what makes `1"0"` the number 10, and what makes the
		// text a failure quotes back the one without the quotes in it.
		//
		// A quote a value carried is not one of these. Measured 2026-09-16,
		// `declare -A a; a['"q"']=33; k='"q"'` makes `$(( a[$k] ))` 33 in
		// bash 5.3.20: the two characters are part of the key, so removing
		// them here reached the wrong element. See ArithValueMark.
		src = removeUnmarkedDoubleQuotes(src)
	}
	a := &arithParser{src: src, at: at, p: p, dial: p.dialect, stopped: -1, expanded: expanded}
	e := a.expr()
	a.space()
	if e != nil && a.off < len(a.src) {
		a.failArith(a.leftover())
	}
	if a.format != nil {
		// Lifted to the top rather than left where it was written, and over
		// the whole expression rather than over the operand beside it: the
		// specifier formats the answer, and the answer is the whole of it.
		a.format.X, a.format.Start, a.format.Stop = e, at, at
		return a.format
	}
	return e
}

// leftover is the refusal for text left over where an operator belonged —
// after a complete expression, or inside a group that read a value and did
// not close. Its kind is [arithParser.leftoverKind]'s, refined by what the
// dialect's reader has already taken, and its token is what that kind names.
func (a *arithParser) leftover() (ErrorKind, string) {
	kind := a.leftoverKind()
	// The two operand and operator failures name everything from here to
	// the end of the expression; the byte's own verdict names the byte.
	token := a.src[a.blame:]
	if kind == ErrArithIllegalByte {
		token = a.src[a.off : a.off+1]
	}
	if kind == ErrArithOperator && a.dial.ArithLeftoverOperandReadsTheNextToken {
		// The reader has already taken the token behind the operand,
		// and a byte it could not read refuses first. See
		// [Dialect.ArithLeftoverOperandReadsTheNextToken].
		if at, ok := a.unreadableByteBehindAnOperand(a.off); ok {
			kind, token = ErrArithBadOperator, a.src[at:]
		}
	}
	return kind, token
}

// leftoverKind tells the three ways an expression can have something left
// over apart: an operand where an operator belonged, a byte the dialect's
// reader refuses outright, or text that could be neither.
//
// Only one shell in the panel words all three differently, but the
// distinction is the parser's to make — it is about what the text could have
// been, which is a grammar question and not a wording one.
func (a *arithParser) leftoverKind() ErrorKind {
	c := a.src[a.off]
	switch {
	case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z',
		c == '_', c == '(', c == '$',
		// A unary operator begins an operand as much as a name does, so
		// what is left over is an operand where an operator belonged and
		// not a byte that could be neither. Measured 2026-10-16, bash
		// 5.3.20: `$(( 1 ~ 2 ))` and `$(( 1 ! 2 ))` are `arithmetic syntax
		// error in expression`, the sentence of `$(( 1 a ))`, where
		// `$(( 1 ; 2 ))` is `invalid arithmetic operator`; and inside a group
		// `(1 ~)` is ``missing `)'`` with `(1 a)` where `(1 ;)` is the
		// invalid operator. zsh 5.9.2 says `operator expected` for all four
		// of `1 ~`, `1 !`, `(1 ~)` and `(1 a)`, and `illegal character` and
		// `')' expected` for the `;` (#6803). `-` and `+` cannot be left
		// over: after an operand they are the binary operators.
		c == '~', c == '!':
		return ErrArithOperator
	case c == ')':
		// A parenthesis that closes nothing. See
		// [ErrArithUnmatchedCloseParen].
		return ErrArithUnmatchedCloseParen
	case c == ':':
		// A `:` reaches here only where the dialect does *not* take it as a
		// math token, and it is text left over rather than a byte the reader
		// refuses — the byte being an operator in every shell that has a
		// conditional. It is nonetheless its own kind, because one shell
		// words a stray colon in a shape no other leftover gets: ksh93u+
		// writes `:: invalid character in expression -  1 : ` where `1 2`
		// and `1 ]` are the ordinary `<expression>: <reason>`, measured
		// 2026-09-12 over every printable byte (#2224). Two dialects have
		// no sentence for it and fall back to the leftover one, which is
		// what they said before this kind reached them.
		//
		// Wherever the colon stands: after a complete conditional as much as
		// with no `?` at all — `$(( 1 ? 2 : 3 : 4 ))` is the same shape
		// there — and inside a subscript, which is an expression like any
		// other.
		return ErrArithColonWithoutQuestion
	}
	// Where an operator belonged is one of the two positions the byte's own
	// verdict stands at, the expression having read a complete value and been
	// able to stop.
	if a.refusedOutright() {
		return ErrArithIllegalByte
	}
	if a.dial.ArithBadByteAfterAGroupWantsAnOperand && a.followsAGroup() {
		// See [Dialect.ArithBadByteAfterAGroupWantsAnOperand].
		return ErrArithOperand
	}
	return ErrArithBadOperator
}

// followsAGroup reports whether the last byte before the cursor, blanks
// passed over, closed a parenthesized group.
func (a *arithParser) followsAGroup() bool {
	i := a.off
	for i > 0 && isArithSpace(a.src[i-1]) {
		i--
	}
	return i > 0 && a.src[i-1] == ')'
}

// unreadableByteBehindAnOperand passes over the operand that begins at i — a
// name with any subscripts, or a numeral — and the blanks after it, and
// reports where the next byte stands if it is one that can begin no token.
// See [Dialect.ArithLeftoverOperandReadsTheNextToken].
func (a *arithParser) unreadableByteBehindAnOperand(i int) (int, bool) {
	src := a.src
	start := i
	for i < len(src) && (src[i] == '_' || src[i] >= '0' && src[i] <= '9' ||
		src[i] >= 'a' && src[i] <= 'z' || src[i] >= 'A' && src[i] <= 'Z') {
		i++
	}
	if i == start {
		return 0, false
	}
	if c := src[start]; c < '0' || c > '9' {
		// A name may carry subscripts; a numeral may not.
		for i < len(src) && src[i] == '[' {
			depth := 0
			for i < len(src) {
				if src[i] == '[' {
					depth++
				} else if src[i] == ']' {
					depth--
					if depth == 0 {
						i++
						break
					}
				}
				i++
			}
			if depth != 0 {
				return 0, false
			}
		}
	}
	for i < len(src) && isArithSpace(src[i]) {
		i++
	}
	if i >= len(src) || strings.IndexByte(arithOperatorStarts, src[i]) >= 0 {
		return 0, false
	}
	c := src[i]
	if c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
		return 0, false
	}
	return i, true
}

// arithOperatorStarts are the bytes an arithmetic operator or a group begins
// with — everything a reader looking for the next token can take.
const arithOperatorStarts = "+-*/%<>=!&|^~?:,()"

// refusedOutright reports whether the byte at the cursor is one this dialect's
// arithmetic reader refuses as part of no token.
func (a *arithParser) refusedOutright() bool {
	return a.off < len(a.src) &&
		strings.IndexByte(a.dial.ArithBytesRefusedOutright, a.src[a.off]) >= 0
}

// nothingReadYet reports whether the expression has consumed nothing but
// whitespace, which is the *other* position a refused byte's own verdict
// stands at.
//
// Asked of the text rather than kept as a flag, and that is deliberate: the
// question is "could this expression have stopped here", and the answer is a
// property of what has been consumed, not of which of the seven frames that
// consume an operator happened to recurse last. A flag would have to be set
// at every one of them and would be wrong the first time one was added —
// `$((  @  ))` is `illegal character` in that shell, so the cursor being at
// offset zero is not the test either.
func (a *arithParser) nothingReadYet() bool {
	return strings.TrimLeft(a.src[:a.off], " \t\n") == ""
}

// failArith records an arithmetic failure with the whole expression and the
// part of it that failed.
//
// It is not p.fail: a shell does not call this a syntax error. All four report
// it the way they report a division by zero — the expression quoted, and a
// reason — so it travels as its own kind and is worded by the same vector.
func (a *arithParser) failArith(kind ErrorKind, token string) {
	if a.p.err != nil {
		return
	}
	a.p.err = &Error{
		Pos: a.at, Kind: kind, Expr: a.src, Token: token,
		Msg: "arithmetic expression: " + a.src,
	}
}

// space skips what stands between tokens: blanks, the double quote the
// dialect reads through, and the output-format specifier.
//
// The specifier is skipped *here*, with the blanks, rather than parsed as an
// operand, and that is the whole of how the construct is positioned: it is a
// token that produces no value, so it may stand anywhere one may — before an
// operand, after one, in a branch that is never taken — and every one of those
// is measured. See [Dialect.ArithOutputFormat].
func (a *arithParser) space() {
	if a.off == a.stopped {
		return
	}
	a.lastToken = max(a.stopped, 0)
	for {
		a.blanks()
		if !a.outputFormat() {
			break
		}
	}
	a.stopped = a.off
}

// blanks is the whitespace half of space, kept apart so that a specifier
// consumed between two runs of it does not leave blame pointing at itself.
func (a *arithParser) blanks() {
	for a.off < len(a.src) && isArithSpace(a.src[a.off]) {
		a.off++
	}
	a.blame = a.off
	if a.dial.ArithDoubleQuote == ArithDoubleQuoteSkipped {
		for a.off < len(a.src) && (isArithSpace(a.src[a.off]) || a.src[a.off] == '"') {
			a.off++
		}
	}
}

// outputFormat reads one `[#…]` specifier, reporting whether there was one to
// read. A bracketed group the dialect cannot read is consumed and refused, so
// the failure names the specifier rather than leaving a `[` to be blamed as a
// missing operand.
func (a *arithParser) outputFormat() bool {
	if !a.dial.ArithOutputFormat || a.off >= len(a.src) || a.src[a.off] != '[' {
		return false
	}
	end := strings.IndexByte(a.src[a.off:], ']')
	if end < 0 {
		// No closing bracket at all. Unreachable from `$(( ))`, whose word
		// scanner never hands over text with an unbalanced `[` in it, and
		// still answered here rather than left to the operand failure: the
		// text begins a specifier and the sentence should say so.
		a.failArith(ErrArithBadOutputFormat, a.src[a.off:])
		a.off = len(a.src)
		return true
	}
	text := a.src[a.off : a.off+end+1]
	a.off += end + 1
	n, ok := parseOutputFormat(text)
	if !ok {
		// All digits inside the brackets is the one shape worded apart, and
		// the two are one character from each other.
		kind := ErrArithBadOutputFormat
		if body := text[1 : len(text)-1]; body != "" && isAllArithDigits(body) {
			kind = ErrArithBadBaseSyntax
		}
		a.failArith(kind, text)
		return true
	}
	// The textually last specifier decides, so a later one simply replaces
	// what an earlier one said.
	a.format = n
	return true
}

// parseOutputFormat reads the inside of a specifier: `#`, an optional second
// `#`, an optional base, and an optional `_` with an optional group size.
//
// At least one of the base and the `_` has to be there — `[#]` and `[##]` are
// both refused — and nothing may follow, so a blank anywhere in it is a
// failure rather than something to skip.
func parseOutputFormat(text string) (*ArithOutput, bool) {
	body, ok := strings.CutPrefix(text[1:len(text)-1], "#")
	if !ok {
		return nil, false
	}
	n := &ArithOutput{Text: text, Prefixed: true}
	if rest, ok := strings.CutPrefix(body, "#"); ok {
		n.Prefixed, body = false, rest
	}
	digits := leadingArithDigits(body)
	body = body[len(digits):]
	grouped := false
	if rest, ok := strings.CutPrefix(body, "_"); ok {
		grouped = true
		// A bare `_` is three, which is how a decimal thousands separator is
		// written; `_0` is the way to turn grouping off again.
		n.Group = 3
		size := leadingArithDigits(rest)
		body = rest[len(size):]
		if size != "" {
			g, err := strconv.Atoi(size)
			if err != nil {
				return nil, false
			}
			n.Group = g
		}
	}
	if body != "" || (digits == "" && !grouped) {
		return nil, false
	}
	if digits != "" {
		b, err := strconv.Atoi(digits)
		if err != nil {
			return nil, false
		}
		n.Base, n.Based = b, true
	}
	return n, true
}

func leadingArithDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

func isAllArithDigits(s string) bool { return leadingArithDigits(s) == s }

func isArithSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' }

func (a *arithParser) has(s string) bool {
	return strings.HasPrefix(a.src[a.off:], s)
}

func (a *arithParser) take(s string) bool {
	if a.has(s) {
		a.off += len(s)
		return true
	}
	return false
}

// expr is the loosest level: the sequence operator, when the dialect has it.
func (a *arithParser) expr() ArithExpr {
	x := a.assign()
	if x == nil {
		return nil
	}
	for {
		a.space()
		if !a.has(",") || !a.dial.ArithComma {
			return x
		}
		at := a.off
		a.off++
		y := a.assign()
		if y == nil {
			if a.dial.ArithCommaMayEndTheExpression {
				return x
			}
			// Nothing after the comma, which is an operand that ran out at
			// the operator, worded the way any other is; where what follows
			// was refused in words of its own — `3,, 4` — those stand, the
			// first failure being the one reported. See
			// [Dialect.ArithCommaMayEndTheExpression].
			a.failArith(ErrArithOperandEnd, a.src[at:])
			return x
		}
		x = &ArithBinary{Op: ",", X: x, Y: y}
	}
}

// assign handles assignment, which is right-associative and only valid with a
// name on the left.
func (a *arithParser) assign() ArithExpr {
	save := a.off
	a.space()
	start := a.at
	if name, ok := a.name(); ok {
		// `a[0] = 9` assigns to an element, so the subscript belongs to the
		// target rather than being a value of its own.
		// The empty subscript is carried rather than refused here, because
		// this is a *guess* that the name begins an assignment and the guess
		// is taken back below when no operator follows: refusing inside the
		// bracket read would make `$(( a[] ))` a parse error on the strength
		// of an assignment that is not there, which is what it was.
		sub := a.subscript(true)
		a.space()
		for _, op := range a.assignOps() {
			// `==` is equality, not assignment, so it must not be taken here.
			if op == "=" && a.has("==") {
				break
			}
			at := a.off
			if a.take(op) {
				// An assignment *target* with nothing between the brackets is
				// carried rather than refused, exactly as a read one is. The
				// three shells with the construct part over it — `not an
				// identifier: a[]`, `not a valid identifier` with the store
				// dropped, and a silent write to element zero — and each of
				// the three is that shell's own answer to the *read* wearing
				// a sentence of its own, so it is one axis and two wordings.
				// A question for whoever evaluates it, which is the only
				// place the answer is knowable. See ArithAssign.Empty and
				// Semantics.EmptyArithSubscript (#1764).
				v := a.assign()
				if v == nil {
					a.failArith(ErrArithOperandEnd, a.src[at:])
					return nil
				}
				return &ArithAssign{
					Name: name, Index: sub.Index, Sub: sub.Text, SubMarked: sub.Marked,
					Flags: sub.Flags, Empty: sub.Empty, UnclosedQuote: sub.UnclosedQuote,
					Op: op, Value: v, Start: start,
				}
			}
		}
	}
	a.off = save
	x := a.ternary()
	if x != nil {
		a.assignedToNonPlace()
	}
	return x
}

// assignedToNonPlace refuses an assignment operator standing after something
// that is not a place: `$(( 7=4 ))`, `$(( 1+2=3 ))`, `$(( (1)=2 ))`.
//
// The value has already been read when this is asked, so what is left is the
// operator and everything behind it — which is the text every shell in the
// panel names. Before this it was leftover text that could not be an operator,
// and every dialect said so with the sentence it keeps for `1 @`.
func (a *arithParser) assignedToNonPlace() {
	if a.p.err != nil {
		return
	}
	a.space()
	if a.off >= len(a.src) {
		return
	}
	for _, op := range a.assignOps() {
		// `==` is equality and `<=`, `>=` and `!=` are comparisons, none of
		// which the ladder left behind — but `=` is a prefix of the first, so
		// the same guard the target path uses is needed here.
		if op == "=" && a.has("==") {
			continue
		}
		if a.has(op) {
			a.failArith(ErrArithAssignToNonPlace, a.src[a.off:])
			return
		}
	}
}

// ternary reads `cond ? then : else`, and the three ways it can be
// incomplete.
//
// Each of the three is a kind of its own rather than a sentence written here,
// because the panel words them apart in two different places — bash parts a
// conditional's missing value from an ordinary one, and ksh93 parts the
// *then* from the *else* — and because a bare string here reaches no dialect
// at all, which is what `expected : in an arithmetic conditional` was.
//
// The token blamed is the last thing read, in every case, which is what bash
// names: `?` for a missing then, the then itself for a missing colon, and `:`
// for a missing else.
func (a *arithParser) ternary() ArithExpr {
	cond := a.binary(0)
	if cond == nil {
		return nil
	}
	a.space()
	question := a.off
	if !a.take("?") {
		return a.colonWithoutQuestion(cond)
	}
	a.space()
	thenAt := a.off
	// The colon this conditional is waiting for belongs to it and not to a
	// stray-colon reading: the then-expression is parsed at the assignment
	// level, which recurses through here, and a nested frame that took the
	// `:` for itself would break every `a ? b : c` in the dialect that reads
	// the byte as a token.
	a.conditionals++
	then := a.conditionalBranch(a.dial.ArithConditionalThenLevel)
	a.conditionals--
	if then == nil {
		a.failArith(ErrArithConditionalThen, a.src[question:])
		return cond
	}
	a.space()
	colon := a.off
	if !a.take(":") {
		if a.dial.ArithConditionalThenLeftoverIsAnOperand && a.off < len(a.src) &&
			a.leftoverKind() == ErrArithOperator {
			a.failArith(ErrArithOperator, a.src[a.off:])
			return cond
		}
		a.failArith(ErrArithConditionalColon, a.src[thenAt:])
		return cond
	}
	a.space()
	els := a.conditionalBranch(a.dial.ArithConditionalElseLevel)
	if els == nil {
		a.failArith(ErrArithConditionalElse, a.src[colon:])
		return cond
	}
	return &ArithCond{Cond: cond, Then: then, Else: els}
}

// conditionalBranch reads one branch of a conditional, at whichever level the
// dialect reads that branch.
//
// The two branches take a level each rather than sharing one, which is
// measured rather than assumed: C's grammar puts the then branch at
// `expression` and the else branch at `conditional-expression`, and each end
// of that is parted from by one column of the panel. A branch read below
// assignment refuses a bare store with a sentence that depends on which end it
// was at — in the then the `=` stands where the colon was looked for, and in
// the else the conditional itself is left standing as the target of the `=`,
// which is the ordinary non-place refusal. See
// [Dialect.ArithConditionalThenLevel].
func (a *arithParser) conditionalBranch(level ArithConditionalBranchLevel) ArithExpr {
	switch level {
	case ArithConditionalBranchConditional:
		return a.ternary()
	case ArithConditionalBranchAssignment:
		return a.assign()
	default:
		return a.expr()
	}
}

// colonWithoutQuestion is a `:` standing where no `?` opened a conditional, in
// the dialect whose reader takes the byte as a math token wherever it is
// written — see Dialect.ArithColonIsAToken.
//
// It is read *and then* complained about, which is the whole of the
// difference: `$(( 1 : ))` runs out of input looking for the value after the
// colon and earns the ordinary end-of-input sentence, and `$(( 1 : 2 ))`
// finds one and earns a sentence of its own. A reader that stopped at the
// byte would give the same complaint to both.
func (a *arithParser) colonWithoutQuestion(cond ArithExpr) ArithExpr {
	if a.conditionals > 0 || !a.dial.ArithColonIsAToken || !a.has(":") {
		return cond
	}
	colon := a.off
	a.off++
	a.space()
	if a.off >= len(a.src) {
		a.failArith(ErrArithOperandEnd, a.src[colon:])
		return cond
	}
	if a.assign() == nil {
		return cond
	}
	a.failArith(ErrArithColonWithoutQuestion, a.src[colon:])
	return cond
}

func (a *arithParser) binary(level int) ArithExpr {
	ladder := a.arithLadder()
	if level >= len(ladder) {
		return a.unary()
	}
	if ladder[level].exponent {
		return a.power(level)
	}
	x := a.binary(level + 1)
	if x == nil {
		return nil
	}
	for {
		a.space()
		op := ""
		for _, cand := range ladder[level].ops {
			if !a.has(cand) {
				continue
			}
			// Longest match: `<` must not be taken out of `<<` or `<=`, and
			// `&` not out of `&&`.
			if longer := a.longerOperator(cand); longer {
				continue
			}
			op = cand
			break
		}
		if op == "" {
			return x
		}
		at := a.off
		a.off += len(op)
		a.space()
		yStart := a.off
		y := a.binary(level + 1)
		if y == nil {
			a.failArith(ErrArithOperandEnd, a.src[at:])
			return x
		}
		x = &ArithBinary{Op: op, X: x, Y: y, YStart: yStart}
	}
}

// longerOperator reports whether a longer operator starts here, so a shorter
// one at a looser level is not taken by mistake.
func (a *arithParser) longerOperator(cand string) bool {
	if cand == "^" && a.dial.ArithLogicalXor && a.has("^^") {
		// The logical exclusive-or, where the dialect has it: the bitwise
		// operator must not be taken out of the front of it. Where the flag
		// is off there is no longer operator to take it out of, and `a ^^ b`
		// is a bitwise xor whose right operand is missing — which is what
		// every column without the operator reports.
		return true
	}
	for _, longer := range []string{"<<=", ">>=", "&&", "||", "<<", ">>", "<=", ">=", "==", "!="} {
		if len(longer) > len(cand) && a.has(longer) && strings.HasPrefix(longer, cand) {
			return true
		}
	}
	// A compound assignment is not its operator with an `=` behind it. The
	// target path takes `x += 1` before the ladder ever sees it, so what
	// reaches here is an assignment to something that cannot hold a value —
	// and the panel blames the whole operator, not the half the ladder would
	// have left: bash 5.3.20 names `+=4 ` for `$(( 7+=4 ))`, measured
	// 2026-09-22. See arithParser.assignedToNonPlace.
	for _, longer := range a.assignOps() {
		if len(longer) > len(cand) && a.has(longer) && strings.HasPrefix(longer, cand) {
			return true
		}
	}
	// `x =` after an operator candidate like `<` is fine; only compound
	// assignment matters, and those are caught above.
	//
	// `**` is here only when the dialect has it: where it does not, the
	// first `*` is a multiplication and the second fails as an operand,
	// which is how the shell without the operator reports it.
	return cand == "*" && a.dial.ArithExponent && a.has("**")
}

// power is `**`, when the dialect has it. Measured across the three shells
// that parse it: looser than unary (`-2**2` is 4 — the sign is part of the
// base) and right-associative (`2**3**2` is 512), which the recursion on the
// right encodes.
//
// Where it sits among the binary operators is the dialect's, so the rung it
// occupies is passed in rather than assumed to be the tightest one: it is
// immediately above `*` in C's order and below the three bitwise operators in
// the other, and `level` is that rung either way. The operands come from the
// rung below, which is `unary` when this is the last one.
func (a *arithParser) power(level int) ArithExpr {
	x := a.binary(level + 1)
	if x == nil {
		return nil
	}
	a.space()
	at := a.off
	// `**=` is an assignment and not this operator with an `=` behind it, so
	// the ladder leaves it alone and the assignment's own refusal names the
	// whole operator. Every other compound spelling is held back from its
	// rung by arithParser.longerOperator, which this rung does not consult —
	// it has one operator and no candidate list to choose from.
	//
	// The refusal that follows is the one real zsh makes: measured
	// 2026-09-26 on 5.9.2, `$(( 1 **= 2 ))` and `$(( 1 + x **= 3 ))` are both
	// `lvalue required`, where taking the `**` here reports a missing operand
	// instead. See arithParser.assignedToNonPlace.
	if a.dial.ArithExponentAssign && a.has("**=") {
		return x
	}
	if !a.dial.ArithExponent || !a.take("**") {
		return x
	}
	a.space()
	yStart := a.off
	y := a.power(level)
	if y == nil {
		a.failArith(ErrArithOperandEnd, a.src[at:])
		return x
	}
	a.space()
	tail := a.off
	if tail >= len(a.src) {
		tail = a.lastToken
	}
	return &ArithBinary{Op: "**", X: x, Y: y, YStart: yStart, TailStart: tail}
}

func (a *arithParser) unary() ArithExpr {
	a.space()
	start := a.at
	switch {
	// A dialect without the operators does not read the doubled sign as a
	// token it then refuses: the two characters are two unary signs, so
	// `$(( --x ))` is `-(-x)` and comes to x's own value, and `$(( -- ))` is
	// a sign with nothing behind it. Measured 2026-09-17 on dash 0.5.12, the
	// one panel column without them: `x=5; echo $(( --x ))` is `5` there and
	// `$(( -- ))` is `expecting primary`. Refusing the pair outright made
	// both a sentence of ours instead (#3475).
	case a.dial.ArithIncDec && (a.has("++") || a.has("--")):
		op := a.src[a.off : a.off+2]
		at := a.off
		a.off += 2
		if a.dial.ArithIncDecNeedsAPlace && !a.placeAhead() {
			// The dialect has the operator but not against a literal, so
			// the two characters are two signs: `$(( ++7 ))` is 7 and
			// `$(( --7 ))` is 7, exactly as in the dialect with no operator
			// at all. Read as one sign here and one in the recursion rather
			// than built by hand, so the failure a missing operand earns is
			// the ordinary one and the blamed text is the second sign.
			a.off = at + 1
			x := a.unary()
			if x == nil {
				return nil
			}
			return &ArithUnary{Op: op[:1], X: x, Start: start}
		}
		x := a.unary()
		if x == nil {
			// Nothing to increment is the same refusal a sign with nothing
			// behind it gets, one branch down: `$((--))` and `(( ++ ))` are
			// refused in bash 5.3.20, zsh 5.9.2 and ksh93u+ alike, and were
			// an empty expression here that came to 0 at status 0.
			//
			// The blamed text starts one character in, which is measured
			// rather than tidy: bash names `-` for `$((--))` and `- ` for
			// `(( -- ))` — the first sign read as an operator of its own,
			// with nothing behind the second.
			a.failArith(ErrArithOperandEnd, a.src[at+1:])
			return nil
		}
		return &ArithUnary{Op: op, X: x, Start: start}
	case a.has("+"), a.has("-"), a.has("~"), a.has("!"):
		at := a.off
		op := a.src[a.off : a.off+1]
		a.off++
		x := a.unary()
		if x == nil {
			a.failArith(ErrArithOperandEnd, a.src[at:])
			return nil
		}
		return &ArithUnary{Op: op, X: x, Start: start}
	}
	return a.postfix()
}

func (a *arithParser) postfix() ArithExpr {
	x := a.primary()
	if x == nil {
		return nil
	}
	a.space()
	if (a.has("++") || a.has("--")) && a.dial.ArithIncDec {
		if a.dial.ArithIncDecNeedsAPlace && !isArithPlace(x) {
			// Not an operator here, so the first character is left to the
			// binary ladder and the second to the sign it then wants an
			// operand for: `$(( 7++ ))` is `operand expected` blamed on
			// `+ `. See [Dialect.ArithIncDecNeedsAPlace].
			return x
		}
		op := a.src[a.off : a.off+2]
		a.off += 2
		return &ArithUnary{Op: op, Postfix: true, X: x, Start: x.Pos()}
	}
	return x
}

// isArithPlace reports whether an expression is something a value can be
// stored in — a name, or an element of one.
//
// The parser's half of the question interp answers with arithPlaceOf: it is
// asked here only where a dialect refuses to read `++` as an operator against
// anything else, which is [Dialect.ArithIncDecNeedsAPlace].
func isArithPlace(x ArithExpr) bool {
	switch x.(type) {
	case *ArithVar, *ArithIndex:
		return true
	}
	return false
}

// placeAhead reports whether what stands at the cursor could begin a name,
// which is the only thing a prefix `++` can be applied to where the dialect
// wants a place.
//
// A look at the first character rather than a parse that is taken back: a
// place begins with a name and nothing else does, so the character settles it
// without the parser having to unwind a failure it caused itself.
func (a *arithParser) placeAhead() bool {
	off := a.off
	for off < len(a.src) && (a.src[off] == ' ' || a.src[off] == '\t' || a.src[off] == '\n') {
		off++
	}
	if off >= len(a.src) {
		return false
	}
	c := a.src[off]
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func (a *arithParser) primary() ArithExpr {
	a.space()
	start := a.at
	if a.off >= len(a.src) {
		return nil
	}
	if a.take("(") {
		x := a.expr()
		a.space()
		if !a.take(")") {
			// A group that read a value and then met text it could use for
			// neither an operator nor a close is an *arithmetic* failure and
			// not a parse one. Every shell in the panel quotes the expression
			// back and carries the ordinary arithmetic status; `expected ) in
			// arithmetic` was this parser's prose about a production standing
			// where a diagnostic about the script belonged, and it took one
			// dialect down at a syntax error's status besides (#3071).
			first := a.p.err == nil
			a.failArith(ErrArithMissingCloseParen, a.src[a.blame:])
			if first && a.off < len(a.src) {
				// And what the leftover would have drawn had the group
				// closed, which two dialects word instead of the group's
				// own sentence for some leftovers. See [Error.GroupLeftover].
				if se, ok := errors.AsType[*Error](a.p.err); ok {
					se.GroupLeftover, se.GroupLeftoverToken = a.leftover()
				}
			}
			return nil
		}
		return x
	}
	if a.dial.ArithCharacterCode && a.src[a.off] == '#' {
		return a.charCode(start)
	}
	if a.dial.ArithCharacterConstant && a.src[a.off] == '\'' {
		return a.charConstant(start)
	}
	if c := a.src[a.off]; c >= '0' && c <= '9' {
		return a.number(start)
	}
	// A literal may begin with its point where the dialect has floats: `.5`
	// is a number there and is an operator followed by one everywhere else,
	// which is why the two shells without floats blame the `.5` rather than
	// the `1.5` it was part of.
	if a.dial.ArithFloat && a.src[a.off] == '.' && a.off+1 < len(a.src) &&
		a.src[a.off+1] >= '0' && a.src[a.off+1] <= '9' {
		return a.number(start)
	}
	begin := a.off
	if name, ok := a.name(); ok {
		// A `(` *touching* the name is a call, and one with a space before
		// it is not: measured, `$(( mf ( 5 ) ))` against a live registration
		// is `bad math expression: operator expected at `( 5 ) '` where
		// `$(( mf(5) ))` runs the function. So the test is the very next
		// byte, before any space is skipped.
		if a.dial.ArithFunctionCall && a.off < len(a.src) && a.src[a.off] == '(' {
			return a.call(name, start, begin)
		}
		if sub := a.subscript(true); sub.Present {
			return &ArithIndex{
				Name: name, Index: sub.Index, Sub: sub.Text, SubMarked: sub.Marked,
				Empty: sub.Empty, Flags: sub.Flags, UnclosedQuote: sub.UnclosedQuote,
				Start: start, Stop: start,
			}
		}
		return &ArithVar{Name: name, Start: start, Stop: start}
	}
	// A `$` here is a parameter expansion the lexer left in place; both
	// spellings work, so it is read as the same variable reference.
	//
	// Except in text that is already expanded, where the `$` is a character
	// of the result rather than an expansion waiting to happen and begins no
	// operand at all. Measured 2026-09-15 from a script file: `k='$i'; i=2;
	// a[$k]=V` is `$i: arithmetic syntax error: operand expected` in bash
	// 5.3.20 and bash 3.2.57, `$i: arithmetic syntax error` in ksh93u+, and
	// the operand sentence in zsh 5.9.2 — none of the four reads the `i`
	// behind it. A bare `k='i'` still names the element in all four, because
	// that is the evaluator resolving a name and not an expansion (#3047).
	if a.dial.ArithSpecialParameterOperands {
		// `?`, and a `$` with no name after it: the special parameters. See
		// Dialect.ArithSpecialParameterOperands.
		//
		// In text that is already expanded the `$` is the parameter even
		// with a name behind it, because nothing there is an expansion
		// waiting to happen: measured 2026-10-03 on zsh 5.9.2, `k='$i';
		// echo $(( $k ))` and `[[ $k -eq 7 ]]` are both `operator expected
		// at `i'`, the `$` having been read as the process id and the name
		// left over, and `k='$'; echo $(( $k ))` is the process id.
		if c := a.src[a.off]; c == '?' ||
			c == '$' && (a.expanded || a.off+1 >= len(a.src) || !nameByte(a.src[a.off+1], 0, a.dial.DottedName)) {
			a.off++
			return &ArithVar{Name: string(c), Special: true, Start: start, Stop: start}
		}
	}
	if !a.expanded && a.take("$") {
		if name, ok := a.name(); ok {
			return &ArithVar{Name: name, Start: start, Stop: start}
		}
	}
	// Nothing here could begin a value, which is a missing *operand* and not
	// a leftover operator: `$((.5))` in a dialect without floats is blamed
	// for wanting a number, where `$((1 @))` is blamed for the `@`. Both
	// shells without floats word the two apart.
	//
	// There *is* text here, which is the half that separates this from a
	// caller's ErrArithOperandEnd. Running out is not reported at all —
	// primary returns nil at the top with no error, so the frame that wanted
	// the operand names the operator it was left holding. The two are the
	// same failure to two of the panel and different failures to the other
	// two, and this is the only place the parser can tell them apart.
	//
	// Unless the byte itself is one this dialect refuses and nothing has been
	// read yet, which is the start of the expression: there is no operator to
	// have been left wanting an operand, so the byte answers for itself. The
	// token is the byte alone rather than the rest of the text, because that
	// is what the sentence names.
	if a.refusedOutright() && a.nothingReadYet() {
		a.failArith(ErrArithIllegalByte, a.src[a.off:a.off+1])
		return nil
	}
	a.failArith(ErrArithOperand, a.src[a.off:])
	return nil
}

// call reads `name(a, b)`, the math-function call form, with the name already
// read and begin the offset it started at.
//
// Arguments are parsed at the assignment level rather than through expr,
// because the comma here separates arguments and is not the sequence
// operator: `mf(1,2)` is two arguments in the dialect that also reads
// `$(( 1,2 ))` as a sequence, so the two readings of `,` are told apart by
// which of them is inside the parentheses.
func (a *arithParser) call(name string, start Pos, begin int) ArithExpr {
	open := a.off // the `(`
	// The reader's state before any of the arguments were tried, so that a
	// failure can be taken back and the same bytes kept as text. Only the
	// *first* failure is recorded, so putting this back restores whatever
	// the caller was already carrying — which is nothing, or a complaint
	// this call is not allowed to have replaced.
	held := a.p.err
	a.off++
	n := &ArithCall{Name: name, Start: start, Stop: start}
	a.space()
	if !a.has(")") {
		for {
			arg := a.assign()
			if arg == nil {
				return a.callText(n, held, open, begin)
			}
			n.Args = append(n.Args, arg)
			a.space()
			if a.take(",") {
				a.space()
				// A trailing comma before the `)` is allowed and adds no
				// argument: measured, `mf(5,)` passes one argument and
				// `mf(5,6,)` two. A comma with nothing *before* it is a
				// different matter — `mf(,)` and `mf(5,,6)` are both an
				// operand expected — which is what the loop's shape already
				// says, because an argument is read before every comma.
				if a.has(")") {
					break
				}
				continue
			}
			break
		}
	}
	a.space()
	if !a.take(")") {
		return a.callText(n, held, open, begin)
	}
	n.Text = a.src[begin:a.off]
	n.Within, n.Offset = a.src, begin
	return n
}

// callText takes back a failed argument list and keeps the bytes instead, for
// the evaluator to decide about once it knows what the name is registered as.
//
// held is the complaint the reader was carrying before the arguments were
// tried, open the offset of the `(` and begin the offset of the name.
//
// The scan is parentheses alone, counted, which is what a reader with no
// grammar left to apply can do — and it is enough, because the text it hands
// over is passed to a shell function verbatim rather than read again.
// Where the parentheses do not balance there is nothing to hand over and the
// original complaint stands, which is the one shape that is still a parse
// failure: `$(( sf( a b ))` has no closing parenthesis for the call at all.
func (a *arithParser) callText(n *ArithCall, held error, open, begin int) ArithExpr {
	depth, off := 0, open
	for off < len(a.src) {
		switch a.src[off] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				a.p.err = held
				a.off = off + 1
				a.stopped = -1
				n.Args = nil
				n.ArgumentsAreText = true
				n.Text = a.src[begin:a.off]
				n.Within, n.Offset = a.src, begin
				return n
			}
		}
		off++
	}
	if a.p.err == nil {
		a.p.fail("expected ) in arithmetic")
	}
	return nil
}

// number reads a literal without converting it, including the `base#digits`
// form where the dialect has it.
func (a *arithParser) number(start Pos) ArithExpr {
	begin := a.off
	if a.dial.ArithNumeralEndsAtABadDigit {
		a.numberInItsOwnBase()
		return &ArithNum{Text: a.src[begin:a.off], Tail: a.src[begin:], Start: start, Stop: start}
	}
	// Every character the base-64 alphabet knows, whatever base the literal
	// turns out to be in: `1abc`, `0y`, `1@2` and `1_` are one numeral each
	// in bash, which reads them all and then reports a digit its base does
	// not have. Which digits a base really allows is decided at conversion,
	// where the number is read.
	//
	// Except a byte the dialect refuses outright, which is no part of any
	// token: `@` is digit 62 of the alphabet and is `illegal character` in
	// the dialect that refuses it, so the two rules would otherwise disagree
	// about the same byte.
	for a.off < len(a.src) && isBaseDigit(a.src[a.off]) && !a.refusedOutright() {
		a.off++
	}
	if a.dial.ArithHexFloat && hexPrefixed(a.src[begin:a.off]) {
		// A hexadecimal literal is not a based one for this dialect: it may
		// carry a point and a signed `p` exponent, and neither the point nor
		// the sign is a digit the run above would have taken. See
		// hexFloatTail.
		a.hexFloatTail(begin)
	} else if a.dial.ArithFloat && !isBasedLiteral(a.src[begin:a.off]) {
		a.floatTail(begin)
	}
	if a.off < len(a.src) && a.src[a.off] == '#' && a.dial.ArithExplicitBase {
		a.off++
		for a.off < len(a.src) && isBaseDigit(a.src[a.off]) {
			a.off++
		}
	}
	return &ArithNum{Text: a.src[begin:a.off], Tail: a.src[begin:], Start: start, Stop: start}
}

// decimalDigitsGoOn reports whether the decimal digits at the cursor go on
// into what makes them decimal whatever they begin with: a fraction or an
// exponent where the dialect has floats, or the `#` that makes them a base.
func (a *arithParser) decimalDigitsGoOn() bool {
	j := a.off
	for j < len(a.src) && a.src[j] >= '0' && a.src[j] <= '9' {
		j++
	}
	if j >= len(a.src) {
		return false
	}
	switch a.src[j] {
	case '.', 'e', 'E':
		return a.dial.ArithFloat
	case '#':
		return a.dial.ArithExplicitBase
	}
	return false
}

// numberInItsOwnBase reads a numeral the way the dialect that stops at a
// character its base cannot use reads one — see
// Dialect.ArithNumeralEndsAtABadDigit.
//
// The base is known from the text: a radix prefix names it, a `base#` names
// it, and otherwise it is ten. So the reader can stop where the shell stops,
// which is what makes `$(( 1abc ))` two tokens there and one everywhere else.
func (a *arithParser) numberInItsOwnBase() {
	begin := a.off
	base := 10
	switch {
	case a.hasPrefixAt("0x") || a.hasPrefixAt("0X"):
		a.off += 2
		base = 16
	case a.dial.ArithBinaryLiteral && (a.hasPrefixAt("0b") || a.hasPrefixAt("0B")):
		a.off += 2
		base = 2
	case a.dial.ArithLeadingZeroNamesOctalDigits && a.hasPrefixAt("0") && !a.decimalDigitsGoOn():
		// A leading zero names the base here too, which is the third way a
		// numeral can carry its own. Not consumed, unlike the two prefixes
		// above: the `0` is a digit of the number as well as the thing that
		// says what base it is in, so `$(( 010 ))` is three octal digits and
		// eight. See Dialect.ArithLeadingZeroNamesOctalDigits.
		//
		// Not where the digits go on into a fraction or an exponent, which
		// is a float and decimal, nor into a `#`, which makes them a base
		// written in decimal: measured 2026-10-02 on zsh 5.9.2 under
		// `setopt octalzeroes`, `$(( 09.5 ))` is 9.5, `$(( 07.5 ))` 7.5,
		// `$(( 01e2 ))` 100. and `$(( 08#77 ))` 63, where `$(( 010 ))` is 8
		// (#5145).
		base = 8
	}
	a.digitsIn(base)
	if base != 10 {
		return
	}
	if a.dial.ArithFloat {
		before := a.off
		a.floatTail(begin)
		if a.off != before {
			return
		}
	}
	if a.off >= len(a.src) || a.src[a.off] != '#' || !a.dial.ArithExplicitBase {
		return
	}
	// The digits read so far are the base, in decimal — and a base of zero is
	// read as ten, which is what the shell that has this reader does with it:
	// `$(( 0#5 ))` is 5 there and `$(( 0#z ))` stops at the `z`.
	named, err := strconv.Atoi(a.digitSeparatorsOff(a.src[begin:a.off]))
	if err != nil {
		return
	}
	a.off++
	if named == 0 {
		// Zero is the base this reader goes *through*: what follows is read
		// as an ordinary constant, radix prefix and all, so `0#0x10` is one
		// token. Whether it comes to anything is the evaluator's question —
		// see Semantics.ArithBaseZeroReadsTheDigitsAsWritten.
		a.numberInItsOwnBase()
		return
	}
	if named == 1 {
		// One is the other end of the same off-by-one, and it is the one
		// case where stopping at a bad digit cannot be done at all: base one
		// has no digits, so the run after the `#` is empty however the
		// numeral is spelled and the digits are left standing where an
		// operator belongs. This shell then complained about the *digit* —
		// ``operator expected at `5'`` for `$(( 1#5 ))` — which sends a
		// reader to look at their digits rather than at their base (#2575).
		//
		// Measured on zsh 5.9.2, 2026-09-13, `env -i PATH=/usr/bin:/bin`:
		// `1#5`, `1#z`, `1#@`, `1#0`, `1#` and `1#5*2` are all `invalid base
		// (must be 2 to 36 inclusive): 1`, the same sentence `37#5` gets.
		// The base is refused where it is read and the digits are never
		// consulted — so `1#0` matching here was luck rather than agreement,
		// zero being the one byte whose value is below one.
		//
		// The range itself stays with the evaluator, which is where it
		// already is and where the dialect's own bound lives: ksh93 counts
		// to 64 and zsh stops at 36. All the reader has to do is hand the
		// evaluator a numeral to complain about, so it takes the whole run
		// the widest alphabet allows and lets parseNum name the base.
		a.digitsIn(baseAlphabetWidth)
		return
	}
	a.digitsIn(named)
}

// digitsIn consumes the run of characters the base can use, and the
// separators standing among them where the dialect has one.
//
// The separator is skipped at the top of each turn rather than at the bottom,
// which is what makes a *trailing* one part of the numeral: `1_` is one token
// and `1_ 2` is `operator expected at \`2'` on the shell with the separator,
// so the underscore belongs to the numeral it follows. It is also what makes
// `0x_1` and `2#_10` read — a separator may stand where the first digit
// would.
func (a *arithParser) digitsIn(base int) {
	for a.off < len(a.src) {
		a.skipDigitSeparators()
		if a.off >= len(a.src) {
			return
		}
		v, known := baseDigitValue(a.src[a.off], base)
		if !known || v >= base {
			return
		}
		a.off++
	}
}

// skipDigitSeparators steps over the separators standing at the offset, where
// the dialect has one. A no-op everywhere else, so no caller has to ask.
func (a *arithParser) skipDigitSeparators() {
	if !a.dial.ArithDigitSeparator {
		return
	}
	for a.off < len(a.src) && a.src[a.off] == '_' {
		a.off++
	}
}

// digitSeparatorsOff is the cleaned text a conversion reads, for the one place
// in the parser that converts: the base in front of a `base#digits`. `1_#5` is
// `invalid base … : 1` on the shell with the separator, so the base is read
// from the cleaned text and not from what was written.
func (a *arithParser) digitSeparatorsOff(text string) string {
	if !a.dial.ArithDigitSeparator {
		return text
	}
	return strings.ReplaceAll(text, "_", "")
}

func (a *arithParser) hasPrefixAt(p string) bool {
	return strings.HasPrefix(a.src[a.off:], p)
}

// baseDigitValue is the base-64 alphabet: 0-9, then letters — one case as good
// as the other through 36, and apart above it, where a-z is 10..35, A-Z 36..61,
// `@` 62 and `_` 63. The second result says the byte is a digit somewhere in
// that alphabet even where this base cannot reach it.
func baseDigitValue(c byte, base int) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 10, true
	case c >= 'A' && c <= 'Z':
		if base <= 36 {
			return int(c-'A') + 10, true
		}
		return int(c-'A') + 36, true
	case c == '@':
		return 62, true
	case c == '_':
		return 63, true
	}
	return 0, false
}

// floatTail extends a literal over the point and exponent a float may carry.
//
// Only where the dialect has floats: `1.5` is one number there and two tokens
// with an operator between them in the shells that do not, which is the
// difference their diagnostics show.
//
// A sign is taken only straight after the exponent letter, so `1e-3` is one
// literal and `1-3` stays a subtraction.
//
// The exponent needs care because the digit scan before this one accepts `e`
// as a hex digit, so `1e-3` arrives with the `e` already consumed and only the
// `-3` left to find.
func (a *arithParser) floatTail(begin int) {
	if a.off < len(a.src) && a.src[a.off] == '.' {
		a.off++
		a.decimalDigits()
	}
	next := a.off
	switch {
	case a.off < len(a.src) && (a.src[a.off] == 'e' || a.src[a.off] == 'E'):
		next++
	case a.off > begin && (a.src[a.off-1] == 'e' || a.src[a.off-1] == 'E'):
		// Already swallowed by the digit scan, which reads `e` as hex.
	default:
		return
	}
	if next < len(a.src) && (a.src[next] == '+' || a.src[next] == '-') {
		next++
	}
	// A separator may stand in front of the exponent's digits — `1e_2` is 100
	// on the shell that has one — but it does not stand *for* them: `1e_` is
	// `operator expected` there, the numeral having ended at the `1`. So the
	// separators are stepped over to look and the exponent is taken only if a
	// digit is what they were hiding.
	after := next
	for a.dial.ArithDigitSeparator && after < len(a.src) && a.src[after] == '_' {
		after++
	}
	if after < len(a.src) && a.src[after] >= '0' && a.src[after] <= '9' {
		a.off = after
		a.decimalDigits()
		return
	}
	if a.dial.ArithEmptyExponentIsConsumed {
		// The letter and its sign are the numeral's even with no digit
		// behind them — see Dialect.ArithEmptyExponentIsConsumed.
		a.off = next
	}
}

// decimalDigits consumes a run of decimal digits with the dialect's separators
// among them.
// hexPrefixed reports whether a literal states base sixteen with the `0x`
// prefix — the only spelling the hexadecimal float has, since `16#1p4` is a
// syntax error in the shell that reads `0x1p4`.
func hexPrefixed(text string) bool {
	return strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X")
}

// hexFloatTail takes the part of a hexadecimal literal that makes it a float:
// a point with its digits, and a `p` exponent.
//
// The exponent's digits may be missing where the letter is present — `0x1p`,
// `0x1p+` and `0x1p-` are 1 in ksh93, so the letter and a sign are consumed
// whether or not a digit follows. That is the opposite of the decimal
// exponent's rule in floatTail, where `1e` ends the numeral at the `1`, and it
// is measured rather than assumed: a reader that put the two the same way
// answers `1-1` for `$(( 0x1p-1 ))` instead of 0.5.
func (a *arithParser) hexFloatTail(begin int) {
	if a.off < len(a.src) && a.src[a.off] == '.' {
		a.off++
		a.digitsIn(16)
	}
	switch {
	case a.off < len(a.src) && (a.src[a.off] == 'p' || a.src[a.off] == 'P'):
		a.off++
	case a.off > begin && (a.src[a.off-1] == 'p' || a.src[a.off-1] == 'P'):
		// Already swallowed by the digit run, which reads `p` as a hex digit
		// — the same thing floatTail has to allow for its `e`. So the
		// exponent's *sign* is what is left to take, and taking it is the
		// whole reason this branch exists: without it `$(( 0x1p-1 ))` parses
		// as `0x1p` minus one and answers 0 rather than 0.5.
	default:
		return
	}
	if a.off < len(a.src) && (a.src[a.off] == '+' || a.src[a.off] == '-') {
		a.off++
	}
	a.decimalDigits()
}

func (a *arithParser) decimalDigits() {
	for a.off < len(a.src) {
		a.skipDigitSeparators()
		if a.off >= len(a.src) || a.src[a.off] < '0' || a.src[a.off] > '9' {
			return
		}
		a.off++
	}
}

// isBasedLiteral reports whether a literal states its own base, which takes it
// out of the float rules: `0x1e` is a hex integer whose digits include an `e`,
// not a number with an exponent.
func isBasedLiteral(text string) bool {
	return strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") ||
		strings.Contains(text, "#")
}

// baseAlphabetWidth is how many digits the alphabet a `base#digits` literal
// draws on has, which is also the widest base any shell in the panel counts
// in. A base past it names no alphabet at all, and one below two names an
// empty one; both are the evaluator's to refuse, and reading a numeral in
// this base is how the reader hands one over — see numberInItsOwnBase.
const baseAlphabetWidth = 64

// isBaseDigit is the base-64 alphabet a `base#digits` literal may draw on:
// 0-9, both letter cases, `@` and `_`.
func isBaseDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') || c == '@' || c == '_'
}

// arithSubscript is what a bracketed subscript after a name came to.
//
// It is a record rather than a list of results because the four facts it
// carries are not independent, and a caller that reads only some of them gets
// the wrong answer: `a[]` and `a[.k]` both have no expression, and only one of
// them is empty.
type arithSubscript struct {
	// Present says there was a bracket pair at all. Everything else is
	// meaningless when it is false — a bare name has no subscript, and so
	// does `a[1` , whose bracket never closes.
	Present bool
	// Index is the expression the text parses as, and nil when it does not
	// parse as one. See Text.
	Index ArithExpr
	// Text is the subscript exactly as written, brackets excluded.
	Text string
	// Marked is Text with the value marks still on it. See ArithIndex.Sub
	// and ArithIndex.SubMarked.
	Marked string
	// Empty says the brackets held nothing at all. See ArithIndex.Empty.
	Empty bool
	// Flags is the parenthesized flag group the subscript opened with, where
	// the dialect has them. See ArithIndex.Flags.
	Flags *SubscriptFlags
	// UnclosedQuote says the brackets were found only after the scan gave
	// up on the quotation it was reading. See ArithIndex.UnclosedQuote.
	UnclosedQuote bool
}

// ArithValueMark stands in front of a byte that arrived in a **value** and
// must not be read again as subscript syntax.
//
// An arithmetic expression is expanded before it is parsed — `$(( $x$y ))`
// with `1+` and `2` is 3 in every shell in the panel, so the text the parser
// reads is the text the expansions produced. That is right for the expression
// and wrong for a *subscript*: an associative array's key is a string, and a
// shell that has just expanded one does not hand the result back to the
// bracket scanner. Measured 2026-09-13, `key='x],b['; m[$key]=1; (( m[$key]++
// ))` increments the element in bash 5.3.15 and under `sh`, where reading the
// expanded `m[x],b[++` back as syntax finds a subscript of `x`, a comma, and a
// second name with an empty subscript (#2581).
//
// So the marks are put on by whoever expanded the text, over the bytes that
// came from a value and only inside brackets the *source* wrote. A bracket the
// script wrote still delimits, and a bracket a value carries does not — which
// is the same distinction markWrittenBars draws for a pattern's alternation,
// and drawn here for the same reason: the two cannot be told apart once the
// text exists.
//
// NUL because no source text holds one and no shell value is supposed to. A
// mark in front of a mark is a NUL that was data, so a bare one can only be
// this.
const ArithValueMark = '\x00'

// removeUnmarkedDoubleQuotes takes out the double quotes a *script* wrote,
// leaving the ones a value carried — which are characters of a key and not
// quotation at all. See ArithValueMark.
func removeUnmarkedDoubleQuotes(s string) string {
	if !strings.ContainsAny(s, `"`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ArithValueMark:
			b.WriteByte(s[i])
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '"':
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// RemoveArithDoubleQuotes is removeUnmarkedDoubleQuotes for the caller that
// has to perform the removal **before** the text is expanded rather than
// after, which is where the one dialect with the removal performs it.
//
// The quotes come off the text a script wrote inside `(( … ))`, and the
// expansions in it are performed over what is left — so a quote a value
// carries arrives after the removal has run and is a character of the result.
// Measured 2026-09-22 from a script file under `LC_ALL=C` on bash 5.3.20,
// with `i=1`:
//
//	$(( 1"0" + $i ))                   11
//	q='"'; $(( 1${q}0${q} + $i ))      refused, `1"0" + 1` quoted back
//
// The same text either way once it is joined, so only the order of the two
// steps parts them. See ArithValueMark for the other half of the same rule.
func RemoveArithDoubleQuotes(s string) string { return removeUnmarkedDoubleQuotes(s) }

// UnmarkArithValue takes the marks back off, leaving the text a value
// actually held. Exported for whoever put them on: text that never became a
// subscript still has to be shown without them.
func UnmarkArithValue(s string) string { return unmarkArithValue(s) }

// EscapeArithValue is UnmarkArithValue for a dialect that writes a value's
// bytes back with a backslash in front of them.
//
// The marks say which bytes an expansion put inside brackets the script
// wrote, and one shell shows exactly those escaped when it quotes the
// expression back: measured 2026-09-22 on bash 5.3.20, `declare -A assoc;
// key='x],b[$(echo 9)'; (( 'assoc[$key]++' ))` names
// `'assoc[x\],b\[\$(echo 9)]++'`. So this is the same text UnmarkArithValue
// produces with the marks turned into backslashes rather than dropped; which
// of the two a dialect wants is interp.Diagnostics.ArithValueShownEscaped.
func EscapeArithValue(s string) string {
	if strings.IndexByte(s, ArithValueMark) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == ArithValueMark && i+1 < len(s) {
			b.WriteByte('\\')
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// unmarkArithValue takes the marks back off, leaving the text a value
// actually held.
func unmarkArithValue(s string) string {
	if strings.IndexByte(s, ArithValueMark) < 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == ArithValueMark && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// subscript reads `[…]` after a name.
//
// The inside is read as an expression, because on an indexed array that is
// what it is: `a[i+1]` counts from the value of i. It is *not* refused when it
// will not read as one, and that is the whole point of the record this
// returns. A subscript is only an expression when the name is an indexed
// array; on an associative one it is a key, read exactly as `${m[k]}` reads
// it — and the parser cannot know which the name is, because the name need not
// exist yet or at all. So the text is kept, the expression is left nil, and
// the question is handed to whoever evaluates it, which is the only place the
// answer is knowable.
//
// Refusing here is what `$(( m[.accept-line] ))` used to meet: a key that is
// not an expression, on a name the parser had no way to know was associative.
// Measured, bash 5.3 and zsh 5.9.2 both answer that with the element and not
// with a complaint.
//
// emptyOK says the caller can carry a `[]` written with nothing between the
// brackets. Where it is false the empty pair is the parse failure it has
// always been; where it is true Empty says so and Index is nil, which is a
// question for whoever evaluates it. See ArithIndex.Empty.
func (a *arithParser) subscript(emptyOK bool) arithSubscript {
	// The same flag that admits `${a[1]}`: one question about whether the
	// dialect has subscripts at all, asked in the two places that need it.
	// Where it is off, `a[0]` is a name followed by text that cannot be an
	// operator, and is reported as that.
	if !a.dial.ArraySubscript {
		return arithSubscript{}
	}
	if a.off >= len(a.src) || a.src[a.off] != '[' {
		return arithSubscript{}
	}
	open := a.off
	closeAt, unclosed, ok := a.subscriptCloser(open)
	if !ok {
		// No closing bracket: not a subscript at all, so the name stands
		// alone and whatever follows is the caller's problem to report.
		return arithSubscript{}
	}
	marked := a.src[open+1 : closeAt]
	inner := unmarkArithValue(marked)
	a.off = closeAt + 1
	if inner == "" && emptyOK {
		return arithSubscript{Present: true, Empty: true}
	}
	if a.dial.ArraySubscriptFlags {
		// A group decides how the subscript is *read*, so it is
		// taken off before anything tries to read the text as an
		// expression — `(r)20` is a search and not a sum, and
		// leaving it to the expression reader is what made the
		// whole group silently part of a key (#1986).
		//
		// The operand is a literal word rather than a lexed one:
		// an arithmetic expression is expanded whole before it is
		// parsed, so there is nothing left in it to expand and a
		// second pass would perform a substitution twice.
		if g, rest, ok := scanSubscriptFlags(inner); ok {
			g.Arg = literalWord(rest, a.at)
			return arithSubscript{Present: true, Text: inner, Marked: marked, Flags: g, UnclosedQuote: unclosed}
		}
	}
	// The inner parser shares the outer one's error slot, so a
	// text that is not an expression would leave a refusal behind
	// even though this is no longer a refusal. Put back what was
	// there before it read, which is nil on the ordinary path and
	// an earlier failure on the path where one is already
	// recorded — either way the state the caller had.
	held := a.p.err
	// The subscript arrives in the same condition the expression did, so a
	// `$` standing in it is a character of a result there too — and a reader
	// that took it for a variable reference would answer `m[$key]` with the
	// element `key` names rather than with the one the panel expands to.
	sub := &arithParser{src: inner, at: a.at, p: a.p, dial: a.dial, stopped: -1, expanded: a.expanded}
	e := sub.expr()
	sub.space()
	// Whether it read the text at all, and not only whether it came back
	// with a tree: `1+` leaves a partial tree *and* a refusal, and the
	// restore below used to happen on the other branch alone — so that
	// refusal escaped as the whole expansion's parse failure while `b c`,
	// which comes back with no tree, was left to the evaluator. Two readings
	// of one failure, and the run-time one is the one the panel words:
	// measured, bash 5.3.20 and 3.2.57 give a `-c` string up whole for
	// `$(( a[1+] ))` exactly as they do for `$(( a[b c] ))`, which is what a
	// failure reported here rather than at the subscript cannot see (#3502).
	refused := a.p.err != held //nolint:errorlint // identity: whether a new failure was recorded, not a match against a kind of error.
	a.p.err = held
	if e == nil || refused || sub.off < len(sub.src) {
		return arithSubscript{Present: true, Text: inner, Marked: marked, UnclosedQuote: unclosed}
	}
	return arithSubscript{Present: true, Index: e, Text: inner, Marked: marked, UnclosedQuote: unclosed}
}

// subscriptCloser is where the bracket opened at open closes, and false when
// nothing closes it.
//
// The scan reads quotations, which is the whole of what a subscript's
// brackets are: a `]` inside one is a character of the key and ends nothing.
// Measured 2026-09-16 from a script file with `typeset -A a; a[']']=5`,
// `$(( a[']'] ))` is 5 in bash 5.3.20, under bash as `sh` and in ksh93u+
// 2012-08-01, and this shell alone stopped at the first bracket and was left
// holding a `'] ` it could not read as an operator (#3302). A quote a *value*
// carried is not a quotation, and the marks are how that is known — the same
// distinction the bracket already draws, drawn over the same alphabet. See
// ArithValueMark.
//
// A quotation that never closes is not one, and the brackets are then found
// the way they were found before there was any quoting to see. That is this
// shell's reading of the switch bash spells `assoc_expand_once`: the option
// says whether a subscript's expanded text is read *again* as syntax, and
// this shell has never performed that second reading — so once the brackets
// are found, what they hold is a key. Measured 2026-09-16, `declare -A a;
// b="80's"; a["80's"]=4; shopt -s assoc_expand_once; let ++a[$b]` leaves 5 in
// bash 5.3.20 and the same line with the option unset is `a[80's]: bad array
// subscript` twice and `let: `a[80's]': not a valid identifier`. Refusing
// here would be the *other* answer to that option, and it cost a line of
// bash's own `assoc` file when it was tried.
//
// The option itself has a name in the engine now — interp.Runner
// .ExpandsAnOperandsSubscriptAgain, which #3298 wired over the four builtin
// operands it was measured to move — and this reading is deliberately not one
// of the surfaces it reaches. So the divergence above is unchanged and is now
// a stated one rather than an absent capability: the option-off answer is
// what this shell does not have, at this surface alone.
func (a *arithParser) subscriptCloser(open int) (int, bool, bool) {
	for pass, quoted := range [...]bool{a.dial.ArithSubscriptQuoting, false} {
		var scan ArithBracketScan
		for i := open; i < len(a.src); i++ {
			switch b := a.src[i]; {
			case b == ArithValueMark:
				// The byte behind the mark came from a value, so it is text
				// and not a bracket or a quotation however it is spelled.
				i++
			case quoted && scan.Content(b):
				// Inside a quotation, or the quote that opened or closed
				// one: content either way, and never a bracket.
			case b == '[':
				scan.Depth++
			case b == ']':
				scan.Depth--
				if scan.Depth == 0 {
					// The second pass is only ever reached because the
					// first one ran out inside a quotation, so a bracket
					// found there is one the giving-up found. That is the
					// fact the evaluator needs and cannot recover: see
					// ArithIndex.UnclosedQuote.
					return i, pass > 0, true
				}
			}
		}
	}
	return 0, false, false
}

// ArithBracketScan is the quoting state a subscript's bracket scan carries:
// which quotation it is inside, whether a backslash is holding the next byte,
// and how deep the brackets are.
//
// A type rather than two locals because the same state has to be carried
// across the *literal spans* of a text that is still being expanded — an
// expansion can sit inside a quotation the source opened before it, and a `]`
// the source wrote inside one closes no subscript there either. Exported for
// that second reader: the interpreter decides which bytes to mark while it is
// walking the spans, and has to draw the boundary the parser will draw. One
// type rather than two, so the two readings cannot part.
//
// Marks are the caller's to skip. Only the bytes a scan is shown reach here,
// and a byte behind a mark is content whatever it spells, so a caller passes
// it nothing it has already decided about. See ArithValueMark.
type ArithBracketScan struct {
	// Depth is the bracket nesting, counting only brackets that are not
	// content.
	Depth int
	// quote is the quotation being scanned through and 0 outside one.
	//
	// A backslash is not one of these, and that is measured rather than
	// overlooked: a backslash a *script* writes in an arithmetic expression
	// is taken off before the brackets are scanned, so it protects nothing
	// — `$(( a[\]] ))` is `] : arithmetic syntax error` in bash 5.3.20,
	// whose own diagnostic quotes the expression back as `a[]] ` with the
	// backslash already gone — and a backslash a *value* carries is content
	// by its mark, which is a byte this never sees. What is left for a
	// backslash to do here is nothing.
	quote byte
}

// Content reports whether b is a character of the text rather than syntax,
// advancing the state over it.
//
// It returns false for the two brackets and for nothing else, so a caller can
// switch on it and then on the bracket: a quote opens or closes a quotation
// and is content in either case, and so is every byte inside one.
func (s *ArithBracketScan) Content(b byte) bool {
	switch {
	case s.quote != 0:
		if b == s.quote {
			s.quote = 0
		}
		return true
	case b == '\'' || b == '"':
		s.quote = b
		return true
	}
	return b != '[' && b != ']'
}

// Unclosed reports whether the text ran out inside a quotation.
func (s *ArithBracketScan) Unclosed() bool { return s.quote != 0 }

// Quote is the quotation the scan is inside, and 0 outside one.
//
// Exported for the reader that has to tell an apostrophe's contents from a
// double quotation's: one dialect performs the expansion a double quotation
// holds inside a subscript and not the one an apostrophe holds, which is a
// question about *which* quotation rather than about being inside one. See
// interp.Semantics.WrittenSubscriptQuotationStopsItsExpansion.
func (s *ArithBracketScan) Quote() byte { return s.quote }

// charCode reads `#name`, `#\c` and `##c`, where the dialect has them.
//
// The operand is not an expression and is read here rather than by recursing:
// `#b` names the parameter b, and the reading stops at the name. Measured on
// zsh 5.9.2, which is the whole panel for this — bash 5.3, bash 3.2, bash as
// `sh`, ksh93 and dash all call `$((#b))` an arithmetic syntax error, and the
// grammar without the flag reaches the same refusal by the same route.
func (a *arithParser) charCode(start Pos) ArithExpr {
	n := &ArithCharCode{Op: "#", Start: start, Stop: start}
	a.off++
	if a.off < len(a.src) && a.src[a.off] == '#' {
		n.Op = "##"
		a.off++
	}
	begin := a.off
	switch {
	case n.Op == "##" || (a.off < len(a.src) && a.src[a.off] == '\\'):
		// One character, and exactly one: `$((##ab))` is the code of `a` with
		// a `b` left over, which the caller then refuses as an operator it
		// cannot read. An escape counts as the character it stands for, so
		// `$((##\x41x))` is the same shape.
		size := charCodeOperandLen(a.src[a.off:], n.Op == "##", a.dial.ArithCharacterEscapes)
		if size == 0 {
			a.p.failKind(ErrArithCharacterMissing, "character missing after %s", n.Op)
			return nil
		}
		a.off += size
		n.Char = a.src[begin:a.off]
	default:
		// A parameter, which here includes the positional ones: `$((#1))` is
		// the first character of `$1` and `$((#0))` of the shell's own name,
		// so the scan takes digits as readily as letters.
		for a.off < len(a.src) && isCharCodeNameByte(a.src[a.off]) {
			a.off++
		}
		n.Name = a.src[begin:a.off]
		if n.Name == "" && n.Op == "#" && a.dial.ArithSpecialParameterOperands &&
			(a.off >= len(a.src) || a.src[a.off] != '[') {
			// No name after it, so it is the parameter: `$(( # ))` is `$#`.
			// See Dialect.ArithSpecialParameterOperands.
			return &ArithVar{Name: "#", Special: true, Start: start, Stop: start}
		}
		if a.off < len(a.src) && a.src[a.off] == '[' {
			if end := closingBracket(a.src[a.off:], a.p.dialect.SubscriptQuoteProtectsTheClosingBracket); end > 0 {
				a.off += end + 1
				n.Subscripted = true
			}
		}
	}
	n.Stop = start
	return n
}

// charConstant reads `'c'`, the character constant, where the dialect has it.
//
// It builds the same node the `##c` spelling does rather than one of its own,
// because it is the same question: the code of one character, with the escapes
// the dialect's table decodes. A second node would be a second place for the
// escape rules to drift apart.
//
// The closing quote is optional and is measured that way — `$(( 'a ))` is 97
// and `$(( ” ))` is 39, the second quote read as the character with nothing
// left to close it. Only one character is read, so `'ab'` leaves `b'` standing
// where an operator belongs and the caller reports it, which is the syntax
// error that shell gives.
func (a *arithParser) charConstant(start Pos) ArithExpr {
	a.off++ // the opening quote
	size := charCodeOperandLen(a.src[a.off:], true, a.dial.ArithCharacterEscapes)
	if size == 0 {
		a.failArith(ErrArithOperandEnd, "'")
		return nil
	}
	n := &ArithCharCode{
		Op: "''", Char: a.src[a.off : a.off+size], Start: start, Stop: start,
	}
	a.off += size
	if a.off < len(a.src) && a.src[a.off] == '\'' {
		a.off++
	}
	return n
}

// isCharCodeNameByte reports whether a byte can stand in the parameter name
// the character-code operator reads.
func isCharCodeNameByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// charCodeOperandLen is how many bytes the one character after the operator
// occupies, 0 when there is nothing there.
//
// Shapes and not meanings: what an escape *stands for* is the dialect's table,
// decoded where the value is taken, and all this has to know is where the
// operand ends. `escapes` is false for the single-`#` spelling, where a
// backslash takes the next character as itself rather than beginning an escape
// — measured, `$((#\n))` is the letter n where `$((##\n))` is a newline.
//
// `caret` is the one part of the table that is not shared: `\C` and `\M`
// reach past themselves, by a different distance in each of the two shells
// that have them, and an operand cut short there is not a wrong character but
// a syntax error — the bytes the escape should have taken are left standing
// where an operator belongs. See [Dialect.ArithCharacterEscapes].
func charCodeOperandLen(s string, escapes bool, caret ArithCharacterEscapes) int {
	if s == "" {
		return 0
	}
	if s[0] != '\\' {
		_, size := utf8.DecodeRuneInString(s)
		return size
	}
	if len(s) == 1 {
		return 0
	}
	if !escapes {
		_, size := utf8.DecodeRuneInString(s[1:])
		return 1 + size
	}
	switch c := s[1]; {
	case c == 'x':
		return 2 + baseDigits(s[2:], 16, 2)
	case c == 'u':
		return 2 + baseDigits(s[2:], 16, 4)
	case c == 'U':
		return 2 + baseDigits(s[2:], 16, 8)
	case c >= '0' && c <= '7':
		return 1 + baseDigits(s[1:], 8, 3)
	case caret == ArithCharacterEscapesMaskedCaretMeta && (c == 'C' || c == 'M'):
		// The separator is optional and the argument may itself be an
		// escape, which is what makes `\M-\C-a` one operand: the inner span
		// is read by this same function rather than by a copy of it, so a
		// nesting is as deep as it is written.
		n := 2
		if n < len(s) && s[n] == '-' {
			n++
		}
		if inner := charCodeOperandLen(s[n:], true, caret); inner > 0 {
			return n + inner
		}
		// Nothing after it at all, so the escape is the whole of what is
		// there and the caller decides what an empty argument means.
		return n
	case caret == ArithCharacterEscapesFoldedCaret && c == 'C':
		// One argument, which may be a further escape, and no dash in the
		// spelling — so `\C-` is the escape applied to the `-`.
		if inner := charCodeOperandLen(s[2:], true, caret); inner > 0 {
			return 2 + inner
		}
		return 2
	case caret == ArithCharacterEscapesFoldedCaret && c == 'M':
		// `\M-` is a complete escape taking no argument, and a `\M` without
		// the dash is not an escape at all — so it falls past this to the
		// reading below, which takes the `M` and leaves what follows.
		if len(s) > 2 && s[2] == '-' {
			return 3
		}
	}
	_, size := utf8.DecodeRuneInString(s[1:])
	return 1 + size
}

// baseDigits counts how many of the first max bytes are digits in the base.
func baseDigits(s string, base, limit int) int {
	n := 0
	for n < len(s) && n < limit {
		c := s[n]
		var v int
		switch {
		case c >= '0' && c <= '9':
			v = int(c - '0')
		case c >= 'a' && c <= 'f':
			v = int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v = int(c-'A') + 10
		default:
			return n
		}
		if v >= base {
			return n
		}
		n++
	}
	return n
}

// name reads a parameter's name, or reports that what stands here is not one.
//
// The point is a name byte in one dialect — `${.sh.version}` and a compound
// variable's members are the same lexical rule, see [Dialect.DottedName] — and
// it reaches arithmetic too: `$(( .sh.version ))` is that shell's version
// number, `$(( .k ))` is an unset parameter and so zero, and `$(( x.y ))` is a
// member of `x`. Measured 2026-09-15 on ksh93u+ 2012-08-01.
//
// A leading point is a name only where a *digit* does not follow it, which is
// the one place the two readings collide: `$(( .5 ))` is a half there and
// `$(( .k ))` is a parameter, so the byte after the point is what decides.
func (a *arithParser) name() (string, bool) {
	if a.off >= len(a.src) {
		return "", false
	}
	dot := a.dial.DottedName
	if !nameByte(a.src[a.off], 0, dot) && a.dial.wideNameAt(a.src[a.off:]) == 0 {
		return "", false
	}
	if a.src[a.off] == '.' && a.off+1 < len(a.src) &&
		a.src[a.off+1] >= '0' && a.src[a.off+1] <= '9' {
		// A floating literal written without its whole part, which the
		// numeral reader takes.
		return "", false
	}
	begin := a.off
	a.off += a.dial.nameLength(a.src[a.off:])
	return a.src[begin:a.off], true
}

// readExpansionsIn reads every `${...}` in an expression's text the way the
// word it would have been is read, so a refusal the dialect makes while
// reading is made here too. What is built is thrown away: the expression is
// still expanded and read when it runs.
func (p *Parser) readExpansionsIn(src string, at Pos) {
	for i := 0; i+1 < len(src) && p.err == nil; i++ {
		switch src[i] {
		case '\\':
			i++
			continue
		case '\'':
			if j := strings.IndexByte(src[i+1:], '\''); j >= 0 {
				i += j + 1
			}
			continue
		}
		if src[i] != '$' || src[i+1] != '{' {
			continue
		}
		end := closingBrace(src, i+2)
		if end < 0 {
			return
		}
		p.parseParamExp(src[i+2:end], at, Unquoted, false)
		i = end
	}
}

// closingBrace is the index of the `}` that closes a `${` whose body starts
// at from, counting the braces of nested expansions and stepping over quoted
// text, or -1 where nothing closes it.
func closingBrace(src string, from int) int {
	depth := 1
	for i := from; i < len(src); i++ {
		switch src[i] {
		case '\\':
			i++
		case '\'':
			j := strings.IndexByte(src[i+1:], '\'')
			if j < 0 {
				return -1
			}
			i += j + 1
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
