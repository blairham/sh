// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/blairham/sh/syntax"
)

// `set -x` printing.
//
// Every simple command is written to stderr before it runs, with its words
// already expanded. That much is unanimous. What is *not* true, and was
// asserted here until #2126, is that compound commands are never traced:
// every shell that has `[[ … ]]` prints it, every shell that has `(( … ))`
// prints that, bash and zsh each print something for `case`, and the three
// parts of a `for ((;;))` header are traced as arithmetic commands of their
// own. The rule that holds is narrower — a `while`, `until` or `if` header,
// a `( )` subshell and a `{ }` group are printed by nobody.
//
// The difference is not cosmetic. A trace that drops a whole command kind
// reads as a script that did not reach those lines, which is how a gap in
// gitstatus's own xtrace log became a wrong diagnosis; and `emulate -L sh`
// legitimately turning xtrace off for the rest of a function means some gaps
// really are real, so a spurious one has cover.
//
// Everything else about it is decoration, and all four shells decorate
// differently — seventeen divergences at the last count, which
// docs/spec/semantics.md enumerates.

// TraceStyle is how a shell introduces a traced command.
type TraceStyle int

const (
	// TracePlain is `+ `, which dash, bash and ksh93 all use.
	TracePlain TraceStyle = iota
	// TraceNameLine is zsh's `+zsh:1> `, naming the script and the line —
	// and the function and 0 when inside one.
	TraceNameLine
)

// TraceForHeader is what a `for` loop prints at each iteration under
// `set -x`. Three answers, all measured, which is why it is a type of its own
// rather than a bool: dash and ksh93 print nothing and go straight to the
// body, bash reprints the header as written, and zsh prints neither but shows
// the assignment the iteration performed.
type TraceForHeader int

const (
	// TraceForNone prints nothing for the loop itself, only its body. dash
	// and ksh93, and the substrate's own.
	TraceForNone TraceForHeader = iota
	// TraceForSource reprints the header as written, once per iteration:
	// `+ for i in $x` — unexpanded, quotes and all. bash.
	TraceForSource
	// TraceForAssign prints the assignment the iteration made, `+ i=1`,
	// which is the one thing the header does not say. zsh.
	TraceForAssign
)

// TraceArrayLiteral is how `set -x` renders the parenthesized list of
// `a=(1 2)`.
//
// Measured 2026-09-11 with `set -x; a=(1 2)`:
//
//	bash 5.3.15, bash 3.2.57	a=(1 2)
//	ksh93, zsh 5.9.2        	a=( 1 2 )
//	dash                    	no array syntax
//
// It is the words and not the source text, which is what makes one rule
// rather than a slice of the script: `a=(1    2` with `3)` on the next line
// traces `a=(1 2 3)` in bash and `a=( 1 2 3 )` in the other two, so every
// shell that has the construct rebuilds the list from the elements and only
// the spacing inside the parentheses is in dispute.
//
// Decoration, so it is on Diagnostics rather than on Semantics for the
// reason TraceStyle and TraceQuoting are: it decides what is *written* and
// not what happens.
type TraceArrayLiteral int

const (
	// TraceArrayTight writes the list with nothing between the parentheses
	// and the elements: bash, and the substrate's own.
	TraceArrayTight TraceArrayLiteral = iota
	// TraceArraySpaced writes a space inside each parenthesis: ksh93 and
	// zsh, which trace `a=( 1 2 )` and an empty literal as `a=( )`.
	TraceArraySpaced
)

// TraceCondition is how a shell traces `[[ … ]]`.
//
// Measured 2026-09-12 on bash 5.3.15, bash 3.2.57, ksh93 and zsh 5.9.2 with
// `set -x; [[ -n a && -n b && -n c ]]`. Every shell that has the construct
// traces it — which is the whole of #2126, since we traced none of it — and
// they part company only on how many lines one condition is worth:
//
//	bash, bash 3.2, ksh93	three lines, `[[ -n a ]]` `[[ -n b ]]` `[[ -n c ]]`
//	zsh                  	one line, `[[ -n a && -n b && -n c ]]`
//
// Both print only what was *evaluated*: `[[ -n a || -n b ]]` is one line in
// every column, because the right-hand operand never ran. And both drop a
// `( )` group — `[[ ( -n a ) && -n b ]]` traces without the parentheses
// everywhere — while `!` stays attached to the primary it negates.
type TraceCondition int

const (
	// TraceCondPrimary writes one line per primary as it is evaluated: bash,
	// ksh93, and the substrate's own.
	TraceCondPrimary TraceCondition = iota
	// TraceCondWhole writes one line for the condition once it has finished,
	// holding the primaries that were reached and the operators between
	// them: zsh.
	TraceCondWhole
)

// TraceArithSpelling is how a traced arithmetic expression is wrapped.
//
// Measured 2026-09-12 with `set -x; ((n))` and `set -x; (( n + 1 ))`, which
// separate the two readings: a shell that adds a space of its own writes
// `((  n + 1  ))` for the second, and one that reprints the text between the
// parentheses writes `(( n + 1 ))`.
//
//	bash 5.3.15, bash 3.2.57, zsh 5.9.2	`(( n ))`	`((  n + 1  ))`
//	ksh93                              	`((n))`  	`(( n + 1 ))`
//
// The text is the expression *after* expansion and before evaluation —
// `n=3; (( $n + 1 ))` traces `3 + 1` in all three — so the trace is written
// from the string the evaluator was handed rather than from the source, and
// nothing is expanded a second time to print it.
type TraceArithSpelling int

const (
	// TraceArithSpaced writes `(( ` and ` ))` around the text: bash, zsh, and
	// the substrate's own.
	TraceArithSpaced TraceArithSpelling = iota
	// TraceArithTight writes `((` and `))` with nothing added: ksh93.
	TraceArithTight
	// TraceArithBare writes the text with no parentheses at all. zsh's answer
	// for the three parts of `for ((init; cond; post))` and for nothing else:
	// the same shell wraps a `(( ))` *command* in spaced parentheses, so the
	// two sites are separate fields rather than one.
	TraceArithBare
)

// TraceCaseHeader is what `case` prints under `set -x`.
//
// Three answers, the same shape `for` divides into and measured the same way
// — 2026-09-12 with `set -x; y="a b"; case $y in "a b") : ;; esac`:
//
//	dash, ksh93	nothing at all; only the commands in the arm that ran
//	bash       	`case $y in`, once, as written and unexpanded
//	zsh        	`case a b (a\ b)`, once per arm it tries, with the subject
//	           	expanded and the arm's patterns joined by ` | `
//
// zsh stops at the arm that matched, so the line count says how far down the
// arms the subject got — which is the half of the trace a reader of a third
// party log is actually using it for.
//
// The subject is printed bare — `a b`, unquoted, even holding a space — and
// the patterns come from the strings the matcher was handed, so a
// metacharacter that was quoted carries a backslash. zsh escapes a quoted
// *space* there as well, which is recorded in the corpus and not reproduced;
// see xtrace/case-header-diverges.
type TraceCaseHeader int

const (
	// TraceCaseNone prints nothing for the construct, only the commands in
	// the arm that ran: dash, ksh93, and the substrate's own.
	TraceCaseNone TraceCaseHeader = iota
	// TraceCaseSource prints the header as written, once: bash.
	TraceCaseSource
	// TraceCaseArm prints the expanded subject and the patterns of each arm
	// as it is tried: zsh.
	TraceCaseArm
)

// TraceAssignmentOperand is how `set -x` writes a declaration utility's
// `name=value` operand: as one word, or as the target and the value the way
// the same shell writes an assignment of its own.
//
// It is not TraceQuoting reached a second time, and the difference is visible
// in one shell with one quoting value. Measured 2026-09-18, a script file with
// `set -x` on line 1, under `env -i PATH=/usr/bin:/bin LC_ALL=C`:
//
//	written            bash 5.3.20        zsh 5.9.2
//	typeset x="a b"    typeset 'x=a b'    typeset x='a b'
//	typeset x=a=b      typeset x=a=b      typeset x='a=b'
//	typeset x=*        typeset 'x=*'      typeset x='*'
//	echo x=a=b         echo x=a=b         echo 'x=a=b'
//
// The last row is the control: the same word after a command that is no
// declaration utility is one word in both columns, so this is a question about
// what stands in front of the operand rather than about the operand.
//
// dash and BusyBox ash quote nothing at all here (`+ export e=a b`), so the
// field is not asked of them; ksh93 writes a declaration's assignment on a
// line of its own and is a different shape again — see
// Diagnostics.TraceDeclarationOperand and #3567.
//
// **How far it reaches** is part of the answer, and it is not "every operand".
// Measured 2026-09-19 on zsh 5.9.2, over one quoted word that is a `name=`
// only after it has expanded:
//
//	typeset "y=a b"        	typeset 'y=a b'
//	typeset "y=a b" x=1    	typeset 'y=a b' x=1
//	typeset x=1 "y=a b"    	typeset x=1 y='a b'
//
// The same word, written both ways in the same shell, so the rendering runs
// from the first operand that was *written* as an assignment to the end of
// the line. See Runner.declarationOperandsFrom. ksh93 renders one even where
// nothing on the line was written as an assignment — `typeset "y=a b"` is
// `typeset y='a b'` there — which is a third answer to this field and is
// measured and not modeled.
type TraceAssignmentOperand uint8

const (
	// TraceAssignmentOperandWhole quotes the operand as one word, target and
	// all. The zero value, bash's answer and the substrate's own.
	TraceAssignmentOperandWhole TraceAssignmentOperand = iota

	// TraceAssignmentOperandValue writes everything up to the first `=`
	// bare and quotes only what follows it, which is how the same shell
	// writes an assignment of its own. zsh's answer.
	TraceAssignmentOperandValue
)

// TraceEscape is how a shell spells, inside the `$'…'` a trace reaches for,
// a byte it will not write as itself.
//
// A separate question from TraceQuoting: that one is which device the word
// goes into, this one is what the bytes inside it look like, and the panel
// splits differently on the two. Measured 2026-09-22, one `set -x` line per
// byte for the word `a<byte> b` under `LC_ALL=en_US.UTF-8`; the escape
// functions themselves carry the byte-by-byte tables.
//
// Which words reach the device at all is a third question and rides on this
// enum — see TraceEscape.consultsTheLocale.
type TraceEscape int

const (
	// TraceEscapeOctal is bash: seven named escapes, `\E` for escape, and
	// three-digit octal for everything else. The substrate's own, and the
	// spelling that shell's `%q` already uses — measured against each other
	// byte for byte, they agree.
	TraceEscapeOctal TraceEscape = iota
	// TraceEscapeHex is ksh93: the same names minus `\v`, `\E` for escape,
	// and two-digit lower-case hexadecimal for the rest.
	TraceEscapeHex
	// TraceEscapeControlNotation is zsh: `\C-A`, `\C-[`, `\C-?`, with `\M-`
	// in front for a byte above ASCII, and only tab and newline named.
	TraceEscapeControlNotation
)

// consultsTheLocale says whether the *decision* to reach for `$'…'` is the
// locale's as well as the byte's.
//
// It rides on the spelling because the panel does: measured 2026-09-22 on the
// word `café` in UTF-8 bytes, `set -x; : "$v"`, bash 5.3.20 writes it bare
// under `LC_ALL=en_US.UTF-8` and `$'caf\303\251'` under `LC_ALL=C`, ksh93u+
// writes it bare and `$'caf\xc3\xa9'`, and zsh 5.9.2 writes it bare under
// both. So the two shells that number their bytes ask what the locale can
// print, and the one that names them does not.
func (e TraceEscape) consultsTheLocale() bool { return e != TraceEscapeControlNotation }

// traceEscapeByte is one unwritable byte under one of the three spellings.
func traceEscapeByte(c byte, e TraceEscape) string {
	switch e {
	case TraceEscapeHex:
		return kshControlEscape(c)
	case TraceEscapeControlNotation:
		return zshControlEscape(c)
	}
	return bashControlEscape(c)
}

// TraceQuoting is how a shell renders a word that needs quoting. *Which*
// words need it is a separate question with a separate answer — see
// TraceMetacharacters, and the two are separate because the panel does not
// split the same way on them: bash and zsh share this enum's value and
// disagree about `!`, `=` and where a `~` counts.
type TraceQuoting int

const (
	// QuoteNever prints the expanded word as it is: dash. `echo 'a b'`
	// traces as `+ echo a b`, which cannot be told from two arguments.
	QuoteNever TraceQuoting = iota
	// QuoteShell single-quotes anything with a space or a quote in it, and
	// falls back to `$'…'` for a control character: bash.
	//
	// It writes the empty `''` segments that closing and reopening leaves —
	// `''\'''` for the word `'` — with one exception measured 2026-09-13 on
	// bash 5.3.15 and **not** present in 3.2.57: a word that is exactly one
	// quote traces as `\'`. The word `''` keeps its pairs in both, so that
	// is a special case in the newer shell rather than the lazy rule
	// QuoteShellLazy names.
	QuoteShell
	// QuoteDollar reaches for `$'…'` for an embedded quote where bash and
	// zsh write `'it'\''s'`. It was ksh93's until #6582 showed that shell
	// writes a word with its listing's rules, which is QuoteAsListed; no
	// preset holds this one now, and the interp tests that model the
	// `$'…'` spelling on its own still do.
	QuoteDollar
	// QuoteSingleOnly is BusyBox ash, which has no `$'…'` in its trace at
	// all: a single quote is the only device it reaches for.
	//
	// Three consequences, and each is a separate measurement rather than a
	// restatement of the others (2026-09-13, BusyBox v1.37.0, script file
	// under `env -i PATH=/usr/bin:/bin`):
	//
	//	x="it's"; echo "$x"    + echo 'it'"'"'s'
	//	a tab in the word      + echo 'a<TAB>b' — the byte, inside the quotes
	//	echo ''                + echo — with nothing where the argument was
	//
	// The first is the spelling this value is named for: where bash closes
	// the quote, backslash-escapes one and reopens, this shell closes the
	// quote and puts the run inside *double* quotes. See traceSingleQuote
	// for why a run and not one at a time.
	QuoteSingleOnly
	// QuoteShellLazy is zsh: the same `'…'`-and-`\'` spelling as QuoteShell,
	// with every empty `''` segment dropped — at the front of a word, at the
	// end, and between two adjacent quotes.
	//
	// It shared QuoteShell until #2695, on a corpus row using `it's`, which
	// is the one shape the two agree on: both write `'it'\''s'`. They part
	// wherever a quote touches an end. Measured 2026-09-13, bash 5.3.15 and
	// zsh 5.9.2, `env -i` over a script file:
	//
	//	word    bash            zsh
	//	'       \'              \'          agree, for different reasons
	//	ab'     'ab'\'''        'ab'\'
	//	'ab     ''\''ab'        \''ab'
	//	a''b    'a'\'''\''b'    'a'\'\''b'
	//
	// The first row agrees by coincidence: it is a special case in bash and
	// falls out of the general rule in zsh, which is why the second and
	// third rows are the ones that pin this value.
	QuoteShellLazy
	// QuoteAsListed writes a word exactly as the dialect lists a value back,
	// and as its `printf %q` writes one: ksh93, whose trace, `%q`, `whence`'s
	// name and `typeset -p` are one quoting function. Measured 2026-10-15 on
	// ksh93u+ 2012-08-01 over 96 words, each written all four ways, and the
	// four agreed on every one — including the three shapes a quoter of its
	// own got wrong (#6582):
	//
	//	word        all four ways
	//	st=1 [4]    st='1 [4]'      a leading `name=` stands bare
	//	a=b=c       a='b=c'         and an `=` anywhere else is quoted
	//	16#ff       16#ff           a `#` after a non-name is bare
	//	a=é         a=$'\u[e9]'     the listing's spelling of a character
	//
	// So it is not a fourth spelling to keep in step with the listing's: it
	// is the listing's, reached from here. See Runner.wordAsListed.
	QuoteAsListed
)

// TraceMetacharacters is the characters that make an expanded word need
// quoting in a trace, beyond traceAlwaysQuoted, which every quoting shell
// agrees on.
//
// Two fields rather than one set, because the panel has a *position* rule and
// not only a wider alphabet: bash quotes `~a` and `#a` and leaves `a~b` and
// `a#b` bare, where ksh93 and zsh quote all four. A single `ContainsAny`
// cannot express that with any alphabet at all, which is why this replaced
// one (#2141).
type TraceMetacharacters struct {
	// Anywhere makes a word need quoting wherever in it one of these
	// appears.
	Anywhere string
	// Leading makes a word need quoting only when its first byte is one of
	// these.
	Leading string
}

// TraceBareBracket is how much of a `[ … ]` command escapes the quoting the
// same characters get anywhere else.
//
// It exists because the exemption is real and is *not* "a command word is
// never quoted": a command word that is the literal `a*b` is quoted in bash,
// ksh93 and zsh alike, and a command word that is `]` is quoted in all three
// as well. What is exempt is the `[` that opens a test, and in one shell the
// `]` that closes it.
type TraceBareBracket int

const (
	// TraceBracketQuotedLikeAnyWord is bash: `[ 1 -lt 2 ]` traces as
	// `'[' 1 -lt 2 ']'`, with no exemption at all.
	TraceBracketQuotedLikeAnyWord TraceBareBracket = iota
	// TraceBracketCommandWordBare is zsh: the opening `[` is bare and the
	// closing `]` is an argument like any other — `[ 1 -lt 2 ']'`.
	TraceBracketCommandWordBare
	// TraceBracketPairBare is ksh93: both ends of the test are bare —
	// `[ 1 -lt 2 ]`. Only the *final* operand, measured: an interior `]`
	// is quoted, so `[ -n "]" ]` traces as `[ -n ']' ]`.
	TraceBracketPairBare
)

// traceCommand writes one command's trace line.
//
// One question the line asks is about the command and not about any word of
// it: whether a `name=value` word is an *assignment* here, which decides both
// how it is quoted and — in two columns — whether it is written on this line
// at all. The expansion already answered it, word by word, and left the
// answer in Runner.declarationOperands rather than being asked again here.
func (r *Runner) traceCommand(words []string) {
	if !r.tracing() || len(words) == 0 {
		return
	}
	if r.precommandTraceScan(words).runsNothing {
		// A modifier that leaves nothing to run has no line, in the dialect
		// that writes the command the scan left. See
		// interp/xtraceprecommand.go (#7097).
		return
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	if r.disablesTrace(words) && !r.ask(r.sem().TraceShowsItsOwnDisabling, "whether `set +x` traces itself") {
		// ksh93 applies the change before printing the command that makes
		// it, so `set +x` leaves no trace of itself. The other three print
		// it and then stop.
		return
	}
	d := r.diag()
	for _, line := range r.traceOperandsBefore(words, d) {
		// The column that takes a declaration's operands off the command
		// line writes them ahead of it, one line each. See
		// interp/xtracedeclaration.go.
		r.traceLine(line, d)
	}
	if d.TraceDeclarationArrayOperand == TraceOperandSplitBefore {
		// And an operand whose value is a parenthesized list is a question
		// of its own, because one column moves it and leaves a scalar where
		// it was written. See interp/xtracearrayoperand.go. One operand at
		// a time, because the column that stores its operands in turn
		// writes a store's warning in front of that element's own line.
		table := tableLetterAmongTheOptions(words)
		for _, op := range r.arrayOperands {
			if op.traced {
				continue
			}
			r.writeArrayOperandLines(op, table, d)
		}
	}
	tail := []string{r.tracePrefix() + strings.Join(r.traceCommandWords(words, d), " ") + "\n"}
	for _, line := range r.traceOperandsAfter(words, d) {
		// And the column that leaves them where they were writes them again
		// behind it, for two utilities and no others.
		tail = append(tail, r.traceLineText(line, d))
	}
	if r.holdCommandTrace(tail) {
		// A compound-variable operand is performed in front of the command
		// rather than behind it, so the command's own line waits for it. See
		// interp/compoundoperandorder.go.
		return
	}
	defer r.tracingAChildsCommand(words)()
	for _, line := range tail {
		r.tracef("%s", line)
	}
}

// tracingAChildsCommand marks the trace line about to be written as a
// command's that runs in a child, for the open line written ahead of it, and
// answers with what clears the mark. See Runner.writeOpenTraceLineAhead.
func (r *Runner) tracingAChildsCommand(words []string) func() {
	r.traceLineForAChild = !r.commandRunsInThisShell(words)
	return func() { r.traceLineForAChild = false }
}

// traceCommandWords is one command's words, quoted for a trace. Split out of
// traceCommand because a prefixed command's line is built elsewhere and has
// to quote its words the same way — see Runner.tracePrefixAndCommand.
func (r *Runner) traceCommandWords(words []string, d *Diagnostics) []string {
	quoted := make([]string, len(words))
	split := r.traceOperandSplitsBefore(words, d)
	from := r.declarationOperandsFrom()
	for i, w := range words {
		if traceBracketIsBare(d.TraceBareBracket, words, i) {
			quoted[i] = w
			continue
		}
		if word, ok := r.traceArrayOperandWord(i, d); ok {
			// An array-literal operand reaches the utility as the bare name,
			// so this position holds a word the script did not write. What
			// stands here instead is the dialect's — the name alone where
			// the assignment was written in front, and the whole assignment
			// where it was not.
			quoted[i] = word
			continue
		}
		if i > 0 && split && r.declarationOperandIndex(i) {
			// The assignment was written on its own line in front, and what
			// is left here is the name. Only the words that were *read* as
			// assignments move: see Runner.declarationOperandIndex.
			quoted[i] = traceOperandCommandWord(w)
			continue
		}
		if i > 0 && from >= 0 && i >= from &&
			d.TraceAssignmentOperand == TraceAssignmentOperandValue {
			if operand, ok := r.traceAssignmentOperand(w, d); ok {
				quoted[i] = operand
				continue
			}
		}
		meta := d.TraceMetacharacters
		if slices.Contains(d.TraceQuotesReservedWords, w) {
			// A word the dialect quotes for being a reserved word rather
			// than for any character in it: an alphabet of the word's own
			// characters is what makes it need quoting. See
			// Diagnostics.TraceQuotesReservedWords.
			meta = TraceMetacharacters{Anywhere: w}
		}
		quoted[i] = r.traceQuote(w, d.TraceQuoting, meta)
	}
	// And the modifier words out of the line, in the dialect that writes the
	// command the scan left. See interp/xtraceprecommand.go.
	t := r.precommandTraceScan(words)
	if t.out > 0 || t.named {
		quoted = quoted[t.out:]
		if t.named && len(quoted) > 0 {
			quoted[0] = r.traceQuote(t.name, d.TraceQuoting, d.TraceMetacharacters)
		}
	}
	if !t.named && t.out < len(words) && len(quoted) > 0 && d.TraceLeavesOutPrecommandModifiers {
		// And the name ARGV0 gives a program, in the dialect where an
		// exported one names it. See Runner.argv0TraceName.
		if name, ok := r.argv0TraceName(words[t.out], t.throughCommand); ok {
			quoted[0] = r.traceQuote(name, d.TraceQuoting, d.TraceMetacharacters)
		}
	}
	return quoted
}

// traceAssignmentOperand spells a declaration utility's operand as the target
// and the value, and reports whether the word is one.
//
// The split is at the **first** `=`, which is what leaves an append's `+` and
// an element's brackets on the bare side: measured 2026-09-18 under zsh
// 5.9.2, `typeset x=a=b` traces as `typeset x='a=b'` and `typeset x+="a b"`
// as `typeset x+='a b'`. An empty value goes through the same
// TraceEmptyAssignmentValueIsBare the shell's own assignment line asks, which
// that column answers no — `typeset x=` is `typeset x=”` there.
//
// **The target is quoted too, and by the same rule the value is**, where the
// dialect is the one that writes the two halves apart. "Bare up to the `=`"
// was read off targets that are plain names and none of them needed quoting.
// Measured 2026-09-19 under zsh 5.9.2, a script file under
// `env -i PATH=/usr/bin:/bin LC_ALL=C` with standard input on the null
// device:
//
//	typeset a[1]=q   	`typeset 'a[1]'=q`
//	typeset a[1]="p q"	`typeset 'a[1]'='p q'`
//	typeset a[1]+=q  	`typeset 'a[1]+'=q`
//	typeset x=1      	`typeset x=1`
//
// So the halves are quoted independently and the last row is why nothing
// noticed: a target that needs no quoting comes out of traceQuote unchanged.
// The column that writes the operand on a **line of its own** is a different
// rendering again and keeps its target bare — ksh93 writes `+ a[1]=q` and
// quotes inside the brackets, `+ m['a b']=v` — so the quoting is gated on the
// field that says the halves are written apart rather than applied here for
// everyone.
func (r *Runner) traceAssignmentOperand(w string, d *Diagnostics) (string, bool) {
	// The split the utility makes, so a key holding `=` stays on the target:
	// `typeset m[e=f]=y` is `typeset 'm[e=f]'=y` in zsh 5.9.2 (#6896).
	target, value, ok := r.cutDeclarationOperand(w)
	if !ok || target == "" {
		return "", false
	}
	if d.TraceAssignmentOperand == TraceAssignmentOperandValue {
		target = r.traceQuote(target, d.TraceQuoting, d.TraceMetacharacters)
	}
	if value == "" && d.TraceEmptyAssignmentValueIsBare {
		return target + "=", true
	}
	return target + "=" + r.traceQuote(value, d.TraceQuoting, d.TraceMetacharacters), true
}

// traceAssignments writes one trace line for a run of assignments.
//
// The *value* is quoted and the name is not: every shell that quotes at all
// writes `x='hello wor'` rather than `'x=hello wor'`, which reads as a
// command name with a space in it.
//
// How many assignments a line holds is not decided here. A shell that writes
// one line each writes it as soon as that value is known, so the split is about
// *when* as much as about how many, and only the caller performing them knows
// when — see Runner.assignAll.
func (r *Runner) traceAssignments(assigns []*syntax.Assign, values []string, prepared []*expandedAssign) {
	if !r.tracing() || len(assigns) == 0 {
		return
	}
	d := r.diag()
	words := make([]string, 0, len(assigns))
	var elementLines []string
	for i, a := range assigns {
		// Under the variable it lands in, where the dialect writes it so, as
		// the reference stood before the store. See interp/xtracenameref.go.
		if p := prepared[i]; p != nil && p.tracedAs != nil {
			a = p.tracedAs
		}
		if p := prepared[i]; p != nil && p.tracesAfterTheStore && a.Index != nil && !p.subscriptSet {
			// The line waits for the store to resolve its subscript, and
			// nothing resolved one: the assignment was refused. That column
			// writes no line for it — `a[1/0]=v` and a frozen name are both
			// silent there — which is what having nothing to put in the
			// brackets comes to.
			continue
		}
		if a.Members != nil {
			// A compound literal writes no word here: it is traced as the
			// member assignments its body performs, one line each, which is
			// what the shell that has the construct does — see
			// Runner.assignCompoundMember. So `c=(a=1 b=2)` is two lines and
			// not one, and `b=()` is none at all.
			continue
		}
		if lines, ok := r.traceNestedTableStore(a, prepared[i], d); ok {
			// An element that came to hold a table, written as the element
			// writes into it, one line each. See interp/nestedtable.go.
			elementLines = append(elementLines, lines...)
			continue
		}
		if lines, ok := r.traceLiteralAsElementWrites(a, prepared[i], d); ok {
			// A literal whose elements name where their values go, in the
			// column that traces it as the writes it performs rather than as
			// the literal it was written as. Its own lines, so an assignment
			// beside it on the same line still gets a word — see
			// Semantics.TraceSubscriptedArrayLiteralIsElementAssignments.
			elementLines = append(elementLines, lines...)
			continue
		}
		words = append(words, r.traceAssign(a, values[i], prepared[i], d))
	}
	if len(elementLines) > 0 {
		r.awaitTraceTurn()
		for _, line := range elementLines {
			r.traceLine(line, d)
		}
		r.releaseTraceTurn()
	}
	if len(words) == 0 {
		// Every assignment on the line wrote its own lines, or wrote none.
		// A `+ ` with nothing after it is not what the shell writes.
		return
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	r.traceLine(strings.Join(words, " "), d)
}

// traceAssign spells one assignment: the target as the script wrote it, and
// then the value.
//
// The *target* comes from the tree and the *value* from the expansion, which
// is the split every shell that has these constructs makes. An element write
// keeps its subscript, an append keeps its `+=`, and an array literal keeps
// its elements — `a=(1 2)`, `a[0]=z` and `x+=b` traced as `a=”`, `a=z` and
// `x=b` while this was built from the name and one scalar, which is three
// different wrong answers to "what did the script do" and no diagnostic
// (#1937).
//
// Unexpanded is a fact about the subscript and not a shortcut. Measured
// 2026-09-11 with `i=2; a[$i]=hello`: bash 5.3.15, bash 3.2.57 and zsh 5.9.2
// all trace `a[$i]=hello`, where ksh93 traces `a[2]=hello` — so two of the
// three print what was typed, and printing what it came to is one shell's
// answer rather than the rule. ksh93's reading is recorded in the corpus and
// deliberately not modeled: evaluating the subscript here would evaluate it a
// second time, with `a[$((i++))]=v` incrementing twice, which is exactly the
// double run #1915 fixed for a scalar's value. Tracked as #1959.
func (r *Runner) traceAssign(a *syntax.Assign, value string, e *expandedAssign, d *Diagnostics) string {
	if e != nil && e.nested != nil {
		sub := e.subscript
		if len(e.chain) > 1 {
			// A chain, every link as it resolved. See Runner.resolvedChain.
			links := make([]string, len(e.chain))
			for i, link := range e.chain {
				links[i] = r.traceQuote(link, d.TraceQuoting, d.TraceMetacharacters)
			}
			sub = strings.Join(links, "][")
		}
		return r.traceNestedElementWrite(a.Name, sub, a.Append, *e.nested, d)
	}
	var b strings.Builder
	b.WriteString(traceAssignTarget(a, e, func(key string) string {
		return r.traceQuote(key, d.TraceQuoting, d.TraceMetacharacters)
	}, r.traceWordLayout(d)))
	if a.IsArray {
		b.WriteString(r.traceArrayLiteral(a.Elems, expandedElemsOf(e),
			d.TraceArrayLiteral, d, r.traceWordLayout(d)))
		return b.String()
	}
	if e != nil && e.fieldsSet && len(e.fields) > 1 {
		// A **scalar** assignment whose value matched more than one name,
		// under the option behind Semantics.ScalarAssignmentValueIsGlobbed.
		// The name became an array, and the line says what the script did
		// rather than what it typed: measured on zsh 5.9.2, 2026-09-26,
		// `setopt globassign xtrace; a=*.txt` writes `a=( a.txt b.txt c.txt
		// )` — the same element list a written literal gets, from a line
		// with no parentheses in it. One match writes the value bare and no
		// match writes `''`, which the ordinary rendering below already
		// gives.
		fields := make([]string, 0, len(e.fields))
		for _, f := range e.fields {
			fields = append(fields, r.traceQuote(f, d.TraceQuoting, d.TraceMetacharacters))
		}
		b.WriteString(wrapArrayLiteral(strings.Join(fields, " "), d.TraceArrayLiteral))
		return b.String()
	}
	if value == "" && d.TraceEmptyAssignmentValueIsBare {
		// The name, the operator and nothing — one column's answer for an
		// empty *value*, where the same column writes `''` for an empty
		// argument. See the field.
		return b.String()
	}
	b.WriteString(r.traceQuote(value, d.TraceQuoting, d.TraceMetacharacters))
	return b.String()
}

// traceAssignTarget is the part of an assignment's trace word before its
// value: the name, the subscript, and the operator. Its own function because
// one dialect writes it before the value has been expanded — see
// interp/xtraceopenline.go — and the two halves must agree with the word
// traceAssign writes whole.
//
// quote is how a resolved subscript is written, which is a word written back
// like any other: measured 2026-10-15 on ksh93u+ 2012-08-01, `m["a b"]=w`
// traces as `m['a b']=w` and `m["k=1 2"]=v` as `m[k='1 2']=v`, the same
// spelling `typeset -p m` gives the keys, where this wrote them raw (#6582).
// A subscript as written is the script's own text and is not quoted again,
// and it is written through layout, which is how this dialect writes a word
// back as written — see Runner.traceWordLayout.
func traceAssignTarget(a *syntax.Assign, e *expandedAssign, quote func(string) string, layout syntax.Layout) string {
	var b strings.Builder
	b.WriteString(a.Name)
	switch {
	case len(a.Leading) > 0 && e != nil && e.subscriptSet && len(e.chain) == len(a.Leading)+1:
		// A chain, in the column that writes each link as what it came to:
		// `a[$(echo 1)][k]=v` is `a[1][0]=v` there. See Runner.resolvedChain.
		for _, link := range e.chain {
			b.WriteString("[" + quote(link) + "]")
		}
	case len(a.Leading) > 0:
		for _, link := range a.Leading {
			b.WriteString("[" + syntax.PrintSubscriptWith(link.Index, layout) + "]")
		}
		fallthrough
	case a.Index != nil:
		b.WriteString("[")
		if e != nil && e.subscriptSet {
			// What the store resolved it to, in the one column that writes
			// that — see Semantics.TraceElementSubscriptIsEvaluated.
			b.WriteString(quote(e.subscript))
		} else {
			b.WriteString(syntax.PrintSubscriptWith(a.Index, layout))
		}
		b.WriteString("]")
	}
	if a.Append {
		b.WriteString("+")
	}
	b.WriteString("=")
	return b.String()
}

// traceLiteralAsElementWrites renders a subscripted array literal as the
// element assignments it performs, one line each, and reports whether this
// dialect writes it that way.
//
// Asked here rather than in traceAssign because the answer is a *line count*
// and not a rendering: the one column that gives it writes `a=([2]=c [0]=a)`
// as two lines, where every other assignment shape is one word on one line.
//
// The element list is the one prepareTracedAssign expanded, which is why this
// needs no expansion of its own — and why the subscript is the value it came
// to rather than the text, with `a=([$((i++))]=c)` stepping `i` exactly once.
// See Semantics.TraceSubscriptedArrayLiteralIsElementAssignments.
func (r *Runner) traceLiteralAsElementWrites(a *syntax.Assign, e *expandedAssign, d *Diagnostics) ([]string, bool) {
	if !a.IsArray || e == nil || !e.elemsSet || len(e.elems) == 0 {
		return nil, false
	}
	for _, el := range e.elems {
		if !el.subscripted {
			// A literal the dialect read as plain words, or a mixed one:
			// measured, `a=(p [2]=c)` is one line in that column too, with
			// the bracketed word quoted as the word it is.
			return nil, false
		}
	}
	if !r.ask(r.sem().TraceSubscriptedArrayLiteralIsElementAssignments,
		"a subscripted array literal traced as the element writes it performs") {
		return nil, false
	}
	lines := make([]string, 0, len(e.elems))
	for _, el := range e.elems {
		// The literal's own `+=` is not written: `a+=([5]=z)` performs the
		// element write `a[5]=z`, and that is what the line says. An append
		// on the *element* is kept, for the same reason.
		if el.nested != nil {
			// A value that is an array of its own, written as the element
			// write that stores one is. See traceNestedElementWrite.
			lines = append(lines, r.tracedNestedLines(a.Name, el.sub, el.appendValue, *el.nested, d)...)
			continue
		}
		op := "="
		if el.appendValue {
			op = "+="
		}
		// The key is quoted by the rule traceAssignTarget quotes a resolved
		// subscript by, since that is what each line is: measured 2026-10-15
		// on ksh93u+ 2012-08-01, `a=(["a b"]=1 [""]=3)` traces `a['a b']=1`
		// and `a['']=3`, where this wrote the keys raw — `a[]=3` (#6609).
		lines = append(lines, a.Name+"["+
			r.traceQuote(el.sub, d.TraceQuoting, d.TraceMetacharacters)+"]"+op+
			r.traceQuote(el.value, d.TraceQuoting, d.TraceMetacharacters))
	}
	return lines, true
}

// traceArrayLiteral renders `(1 2)` from the elements as they were written.
//
// From the words rather than from the value stored, because the trace stands
// in front of the assignment: bash traces `a=($(echo x))` and *then* runs the
// substitution, measured 2026-09-11, so the list it prints cannot be the one
// the name came to hold.
//
// ksh93 and zsh do print the expanded elements — `x='p q'; a=("$x" r)` traces
// `a=( 'p q' r )` in both — and that half is recorded in the corpus and not
// modeled here, for the reason traceAssign gives about the subscript:
// expanding the elements to print them would expand them twice. Tracked as
// #1959.
func (r *Runner) traceArrayLiteral(elems []*syntax.ArrayElem, parsed []literalElem, style TraceArrayLiteral,
	d *Diagnostics, l syntax.Layout,
) string {
	var words []string
	for i, e := range elems {
		if e.Word == nil {
			// A literal standing where an element goes traces as it was
			// written, which is the same answer the `[sub]=value` shape gets
			// below: what it expanded to is a value with a shape, and a trace
			// is a line of words.
			words = append(words, syntax.PrintArrayElemWith(e, l))
			continue
		}
		w := e.Word
		if i >= len(parsed) || parsed[i].subscripted {
			// The words as written, which is one dialect's whole answer —
			// and, in the dialect that prints the values, the fallback for a
			// `[sub]=value` element, whose own shape is #2866's.
			words = append(words, syntax.PrintWordWith(w, l))
			continue
		}
		// A bare element is however many *fields* it expanded to, which is
		// why this is not one word each: `x="p q"; a=($x)` is two elements in
		// the column that splits and one in the column that does not, and
		// each of them traces its own count.
		for _, f := range parsed[i].fields {
			words = append(words, r.traceQuote(f, d.TraceQuoting, d.TraceMetacharacters))
		}
	}
	return wrapArrayLiteral(strings.Join(words, " "), style)
}

// wrapArrayLiteral puts the parentheses around an element list, in the two
// shapes the panel writes them. Its own function because a declaration's
// operand renders the list a second way and wraps it the same way — see
// interp/xtracearrayoperand.go.
func wrapArrayLiteral(joined string, style TraceArrayLiteral) string {
	if style != TraceArraySpaced {
		return "(" + joined + ")"
	}
	if joined == "" {
		return "( )"
	}
	return "( " + joined + " )"
}

// expandedElemsOf is the element list prepareTracedAssign expanded, or nil
// where this dialect's trace prints the words as written.
func expandedElemsOf(e *expandedAssign) []literalElem {
	if e == nil || !e.elemsSet || e.elemsFailed {
		// A list that failed partway is shorter than the words it is drawn
		// beside, so the literal is drawn as written.
		return nil
	}
	return e.elems
}

// traceLine writes one trace line.
// traceForIteration prints what the dialect prints when a `for` loop takes
// another turn, which is a different thing in three of the four shells.
//
// It does not go through traceLine: zsh appends a space to an assignment that
// stands alone as a command and does not append one here, and this records
// that rather than tidying it away.
// traceForNames is traceForIteration for a loop that may bind more than one
// name on a pass.
//
// The two wordings differ in how many lines a pass is worth, which is why this
// is here rather than a call in a loop: the shell that quotes the *header*
// writes it once per pass however many names were bound, and the shell that
// writes the assignments writes one line each — measured, `set -x; for a b (
// 1 2 3 4 ) { : }` in zsh 5.9.2 gives `a=1`, `b=2`, `:`, `a=3`, `b=4`, `:`.
// Calling the single-name form per name would have repeated the header.
func (r *Runner) traceForNames(header string, names, items []string, at int) {
	if !r.tracing() {
		return
	}
	if r.diag().TraceForHeader == TraceForSource {
		r.traceForIteration(header, "", "")
		return
	}
	for j, name := range names {
		value := ""
		if at+j < len(items) {
			value = items[at+j]
		}
		r.traceForIteration(header, name, value)
	}
}

func (r *Runner) traceForIteration(header, name, value string) {
	if !r.tracing() {
		return
	}
	d := r.diag()
	var line string
	switch d.TraceForHeader {
	case TraceForSource:
		line = header
	case TraceForAssign:
		if name == "" {
			// `for ((init; cond; post))` binds no name, so the shell that
			// reports the *assignment* an iteration made has nothing to
			// report and prints nothing — measured, zsh 5.9.2 traces the
			// three arithmetic parts and no iteration line at all. This
			// wrote `=''` once per pass, which reads as an assignment to a
			// nameless parameter.
			return
		}
		line = name + "=" + r.traceQuote(value, d.TraceQuoting, d.TraceMetacharacters)
	default:
		return
	}
	if line == "" {
		return
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	r.tracef("%s%s\n", r.tracePrefix(), line)
}

// condTrace is what a `[[ … ]]` has traced so far.
//
// It exists because the two readings need different amounts of state: a shell
// that writes a line per primary needs none, and one that writes a line for
// the whole condition has to hold the primaries it reached until the
// condition is over. One accumulator serves both, because the line-per-primary
// reading is the same accumulator flushed at every primary.
type condTrace struct {
	// whole is TraceCondWhole: hold the parts and write one line at the end.
	whole bool
	// parts are the rendered primaries and the operators between them.
	parts []string
	// pending are the `!`s read since the last primary. They belong to the
	// primary they negate under both readings — `[[ ! -z a ]]` is one line in
	// every column — so they wait for it rather than standing as parts.
	pending []string
	// written is the front of the line a complaint wrote while it was held
	// open, so the line written at the end goes on from there. See
	// Runner.holdConditionLine.
	written string
}

// beginConditionTrace starts tracing one `[[ … ]]` and returns the function
// that ends it.
//
// The previous tracer is restored rather than cleared, because an operand may
// hold a command substitution that runs a condition of its own: `[[ -n
// $(f) ]]` where `f` tests something is a condition inside a condition, and
// the inner one must not flush its primaries into the outer one's line.
func (r *Runner) beginConditionTrace() func() {
	if !r.tracing() {
		return func() {}
	}
	prev := r.condTrace
	t := &condTrace{whole: r.diag().TraceCondition == TraceCondWhole}
	r.condTrace = t
	return func() {
		// Written while this condition is still the one being traced, so the
		// line can go on from where a complaint left it. See
		// Runner.holdConditionLine.
		if t.whole && len(t.parts) > 0 {
			r.traceConditionLine(strings.Join(t.parts, " "))
		}
		r.condTrace = prev
	}
}

// traceConditionPrimary records one evaluated test.
//
// It is called once the operands have been expanded and before the test is
// answered, which is where the shells put it: a substitution in an operand
// traces its own commands first, and the line reporting the test sits under
// them holding what they came to.
func (r *Runner) traceConditionPrimary(words ...string) {
	// And kept for the primary's own DEBUG firing, where it has one. See
	// condFiring.
	r.keepTheConditionPrimary(words)
	t := r.condTrace
	if t == nil {
		return
	}
	text := strings.Join(append(t.pending, words...), " ")
	t.pending = nil
	if t.whole {
		t.parts = append(t.parts, text)
		return
	}
	r.traceConditionLine(text)
}

// traceConditionNot records a `!`, which prints with the primary it negates.
func (r *Runner) traceConditionNot() {
	if t := r.condTrace; t != nil {
		t.pending = append(t.pending, "!")
	}
}

// traceConditionOp records a `&&` or `||` that the evaluation went *through*.
//
// Called on the way to the right-hand side rather than on the way in, so a
// short-circuited operator leaves nothing behind — which is what makes the
// line say what ran. The line-per-primary reading has nowhere to put it and
// drops it, as its shells do.
func (r *Runner) traceConditionOp(op string) {
	if t := r.condTrace; t != nil && t.whole {
		t.parts = append(t.parts, op)
	}
}

// traceConditionLine writes one `[[ … ]]` line, or the rest of it where a
// complaint wrote its front. See Runner.holdConditionLine.
func (r *Runner) traceConditionLine(text string) {
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	line := r.tracePrefix() + "[[ " + text + " ]]"
	if t := r.condTrace; t != nil && t.written != "" {
		line = strings.TrimPrefix(line, t.written)
		t.written = ""
	}
	r.tracef("%s\n", line)
}

// holdConditionLine holds the `[[ … ]]` line open as far as the evaluation
// has got, while an operand expands, and hands back what closes it. more is
// the part of the primary already reached.
//
// This is the dialect whose trace stream is buffered, so a substitution in an
// operand runs in a child holding a copy of the line so far, and writes that
// copy ahead of its own line; and a complaint writes it ahead of itself. The
// whole line is written once the condition is done, as before. Measured
// 2026-10-30 on zsh 5.9.2 under `-f -c` (#6711):
//
//	[[ -n $(echo a) ]]            `+zsh:1> [[+zsh:1> echo a`, then `+zsh:1> [[ -n a ]]`
//	[[ -n a && -n $(echo b) ]]    `+zsh:1> [[ -n a &&+zsh:1> echo b`, then the line
//	[[ a == $(echo a) ]]          `+zsh:1> [[ a == +zsh:1> echo a`,
//	                              `+zsh:1> [[ a == a+zsh:1> echo a`, the line
//	[[ ! a == $(echo a) ]]        the same, from `[[ ! a == `
//	x=$( [[ a == $(echo a) ]] )   the same, each behind `+zsh:1> x=`
//	[[ -n ${q?b} ]]               `+zsh:1> [[` and then the complaint
//
// So an operand that is a value is held behind what came before its primary,
// and a pattern behind its own left operand and operator; the second row of a
// pattern is Semantics.TracedConditionPatternIsExpandedTwice. A child's handed
// text is carried as a `case` arm's line carries it — see
// Runner.openTraceLineCarryingTheInherited.
//
// Read on the same answer as the assignment list's line written as it goes,
// Semantics.TraceAssignmentListIsWrittenAsItGoes, which is the buffered stream
// both of them are about.
func (r *Runner) holdConditionLine(more string) func() {
	t := r.condTrace
	if t == nil || !t.whole || r.sem().TraceAssignmentListIsWrittenAsItGoes != Yes {
		return func() {}
	}
	text := r.tracePrefix() + "[["
	if len(t.parts)+len(t.pending) > 0 {
		text += " " + strings.Join(append(append([]string(nil), t.parts...), t.pending...), " ")
	}
	text += more
	line := r.openTraceLineCarryingTheInherited(text)
	outer := r.openTrace
	r.openTrace = line
	return func() {
		if line.pending == "" && t.written == "" {
			// A complaint wrote the line so far, and the line goes on from
			// there.
			t.written = text
		}
		r.openTrace = outer
	}
}

// holdArithCommandLine holds an arithmetic command's line open as `((` while
// its expression expands, and hands back what closes it, which reports the
// front of the line a complaint wrote, or nothing.
//
// The same buffered stream as the `[[ … ]]` line's above, with less on the
// line: nothing of the expression is written until it has expanded. Measured
// 2026-11-02 on zsh 5.9.2 under `-f -c`, both streams on one pipe (#7108):
//
//	(( $(echo 1) ))                  `+zsh:1> ((+zsh:1> echo 1`, then
//	                                 `+zsh:1> ((  1  ))`
//	(( $(echo 1) + $(echo 2) ))      `+zsh:1> ((+zsh:1> echo 1`,
//	                                 `+zsh:1> ((+zsh:1> echo 2`, the line
//	x=$( (( $(echo 1) )) )           each behind `+zsh:1> x=`, in a group too
//	(( $((1/0)) ))                   `+zsh:1> ((`, the complaint, `   ))`
//	(( ${q?b} ))                     `+zsh:1> ((` and the complaint, and the
//	                                 shell ends there
//
// A child's handed text is carried as a `case` arm's line carries it — see
// Runner.openTraceLineCarryingTheInherited. Read on
// Semantics.TraceAssignmentListIsWrittenAsItGoes, as the `[[` line is.
func (r *Runner) holdArithCommandLine() func() string {
	if !r.tracing() || r.sem().TraceAssignmentListIsWrittenAsItGoes != Yes {
		return func() string { return "" }
	}
	text := r.tracePrefix() + "(("
	line := r.openTraceLineCarryingTheInherited(text)
	outer := r.openTrace
	r.openTrace = line
	return func() string {
		r.openTrace = outer
		if line.pending == "" {
			return text
		}
		return ""
	}
}

// traceCondOperand renders a condition operand that is a value rather than a
// pattern.
//
// Its own quoting rather than the command trace's, because bash uses two:
// `x="a b"; echo "$x"` traces `echo 'a b'` and `[[ $x == y ]]` traces
// `[[ a b == y ]]`, measured 2026-09-12 on 5.3.15. ksh93 and zsh quote in both
// places, in their own spellings.
func (r *Runner) traceCondOperand(s string) string {
	if s == "" {
		// Unanimous, and not the same answer the quoting gives on its own:
		// `[[ -z "" ]]` traces `[[ -z '' ]]` in bash 5.3.15, bash 3.2.57,
		// ksh93 and zsh 5.9.2 alike, including in the shell that quotes
		// nothing else here. An operand rendered as nothing at all would
		// leave `[[ -z ]]`, which is a condition no shell would accept.
		return "''"
	}
	return r.traceQuote(s, r.diag().TraceConditionQuoting, r.diag().TraceMetacharacters)
}

// traceArithCommand writes the line for a traced arithmetic expression.
//
// The text is the expression as the evaluator received it — expanded, not the
// source — because that is what the shells print and because it is already in
// hand: expanding it again to print it would run a substitution in it twice.
func (r *Runner) traceArithCommand(text string, spelling TraceArithSpelling) {
	r.traceArithCommandBehind("", text, spelling)
}

// traceArithCommandBehind is traceArithCommand for a line whose front a
// complaint has written already, so the line goes on from there. See
// Runner.holdArithCommandLine.
func (r *Runner) traceArithCommandBehind(written, text string, spelling TraceArithSpelling) {
	if !r.tracing() {
		return
	}
	if r.diag().TraceArithSubscriptQuotesRemoved {
		text = traceArithSubscriptsUnquoted(text)
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	var line string
	switch spelling {
	case TraceArithTight:
		line = "((" + text + "))"
	case TraceArithBare:
		line = text
	default:
		line = "(( " + text + " ))"
	}
	r.tracef("%s\n", strings.TrimPrefix(r.tracePrefix()+line, written))
}

// traceCaseHeader writes what `case` prints before it tries its arms.
func (r *Runner) traceCaseHeader(header string) {
	if !r.tracing() || r.diag().TraceCaseHeader != TraceCaseSource || header == "" {
		return
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	r.tracef("%s%s\n", r.tracePrefix(), header)
}

// traceCaseArm writes what `case` prints for one arm it is about to try.
//
// The patterns are the strings the matcher was handed — expanded, with the
// parts that were quoted carrying a backslash, which is the rendering the one
// shell that prints them uses: `p='a*'; case $y in $p) …` traces `(a\*)`,
// where the same two characters written out trace `(a*)`. Taken from the very
// strings the match used, so that nothing is expanded twice.
func (r *Runner) traceCaseArm(subject string, patterns []string) {
	if !r.tracing() || r.diag().TraceCaseHeader != TraceCaseArm {
		return
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	shown := make([]string, len(patterns))
	for i, p := range patterns {
		shown[i] = r.tracePattern(p)
	}
	r.tracef("%scase %s (%s)\n", r.tracePrefix(), subject, strings.Join(shown, " | "))
}

// traceCaseArmRest writes what traceCaseArm would have, less the part of the
// line already written ahead of a complaint.
func (r *Runner) traceCaseArmRest(subject string, patterns []string, written string) {
	shown := make([]string, len(patterns))
	for i, p := range patterns {
		shown[i] = r.tracePattern(p)
	}
	line := r.tracePrefix() + "case " + subject + " (" + strings.Join(shown, " | ") + ")"
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	r.tracef("%s\n", strings.TrimPrefix(line, written))
}

// tracePattern is how a pattern the matcher was handed is written in a trace:
// as it stands, or with its text marked — Diagnostics.TracePatternEscapesLiterals.
func (r *Runner) tracePattern(pat string) string {
	if !r.diag().TracePatternEscapesLiterals {
		return pat
	}
	return tracePatternLiteralsEscaped(pat)
}

// tracePatternLiteralsEscaped renders a matcher's pattern — a backslash before
// each character that was quoted — the way the dialect that marks its text
// writes one. Measured 2026-10-01 on zsh 5.9.2, a character at a time, each
// written quoted (`[[ a == 'x?y' ]]`) and where it can be, bare:
//
//	\ marked when quoted     space # $ ( ) * < > ? [ \ ] ^ | ~
//	marked first             =, however it arrived
//	written bare however     ! " % & ' + , - . / : ; @ _ ` { }
//	marked however written   space and $, which a bare pattern cannot hold
//	                         live: `v='a b'; [[ a == $v ]]` is `a\ b`
//	as $'…'                  tab, newline and return; other bytes as they are
//	bare where live          # ^ ~ = <1-2> [!a-c], with or without extendedglob
//
// The matcher's own marks are a wider set and not this one — they include `-`
// and `!`, which this writes bare, and leave out `>`, which it marks — so a
// mark is read as "this was quoted" and the character is then written by the
// table. `>` is the one the matcher's string cannot tell apart, since it never
// marks one, and it is marked unless it closes a live `<`: `<1-2>'>'` is
// `<1-2>\>` and `'<'1-2'>'` is `\<1-2\>`.
func tracePatternLiteralsEscaped(pat string) string {
	const marked = " #$()*<>?[\\]^|~"
	var b strings.Builder
	openRange := false
	write := func(c byte, quoted, first bool) {
		switch {
		case c == '\t':
			b.WriteString(`$'\t'`)
		case c == '\n':
			b.WriteString(`$'\n'`)
		case c == '\r':
			b.WriteString(`$'\r'`)
		case c == ' ' || c == '$':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '>' && !quoted && openRange:
			openRange = false
			b.WriteByte(c)
		case c == '>':
			b.WriteString(`\>`)
		case first && c == '=':
			// Marked wherever it came from, a value included: `v='=x';
			// [[ a == $v ]]` is `\=x`. A live one is an equals expansion
			// and never reaches here, except under `unsetopt equals`, where
			// zsh writes it bare and this does not (recorded, not modeled).
			b.WriteString(`\=`)
		case quoted && strings.IndexByte(marked, c) >= 0:
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			if c == '<' && !quoted {
				openRange = true
			}
			b.WriteByte(c)
		}
	}
	for i := 0; i < len(pat); i++ {
		first := b.Len() == 0
		if pat[i] == '\\' && i+1 < len(pat) {
			i++
			write(pat[i], true, first)
			continue
		}
		write(pat[i], false, first)
	}
	return b.String()
}

func (r *Runner) traceLine(line string, d *Diagnostics) {
	r.tracef("%s", r.traceLineText(line, d))
}

// traceLineText is the text traceLine would write, without choosing a moment
// for it. Split out because a line that is held has to be rendered where it
// stands and written somewhere else — see interp/compoundoperandorder.go.
func (r *Runner) traceLineText(line string, d *Diagnostics) string {
	if d.TraceStyle == TraceNameLine {
		// zsh puts a space after an assignment-only line and nowhere else.
		// Measured rather than reasoned about; it is decoration, and this
		// records it rather than tidying it away.
		line += " "
	}
	return r.tracePrefix() + line + "\n"
}

// tracePrefix renders what comes before the command.
//
// `PS4` decides it wherever the shell has one, which is every shell in the
// panel — measured 2026-09-11, `PS4="XX "; set -x; :` traces `XX :` in bash
// 5.3.15, bash 3.2.57, dash, ksh93 and zsh alike, whether the parameter was
// assigned in the shell or inherited from the environment. This drew the
// built-in `+ ` in every case until #1454.
//
// Each dialect's front end seeds the parameter with its default before any
// script runs. What a script's own `unset PS4` then draws is
// Semantics.UnsetPS4TracesNoPrefix: nothing in four columns, the dialect's own
// prefix again in ksh93. A runner nobody seeded draws the dialect's prefix.
// sourceTraceWord is what stands where a traced command's words would go on
// the line a sourced file's entry writes. A literal, because the event is not
// a command and there is nothing of the script to render there.
const sourceTraceWord = "<sourcetrace>"

// traceSourcedFile writes the one line Runner.TracesEachSourcedFile promises,
// at the moment the shell has entered the file and before anything in it has
// run.
//
// The line is set to the file's first rather than left at the caller's,
// because the prefix *is* a location in the dialect that has this switch —
// the name comes off the borrowed stack this caller has already pushed, and
// the number has to be the file's own 1. Restored immediately, so nothing
// after this sees a line the file has not reached.
//
// Independent of `xtrace`: the two options are separate names for separate
// events, and measured, either one traces with the other off.
func (r *Runner) traceSourcedFile() {
	if !r.tracesEachSourcedFile {
		return
	}
	was := r.line
	r.line = 1 + r.lineBase + r.lineOrigin
	prefix := r.tracePrefix()
	r.line = was
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	r.tracef("%s%s\n", prefix, sourceTraceWord)
}

func (r *Runner) tracePrefix() string {
	if v, ok := r.getVar("PS4"); ok {
		return r.tracePrefixDepth(r.renderTracePrefix(v))
	}
	if r.attrHas("PS4", attrRemoved) && r.ask(r.sem().UnsetPS4TracesNoPrefix, "an unset PS4 tracing with no prefix") {
		// The default was a value, and the script took it away. Only where
		// the script did: a runner nothing seeded never had one to take,
		// and draws the dialect's prefix. See Semantics.UnsetPS4TracesNoPrefix.
		return ""
	}
	if r.diag().TraceStyle == TraceNameLine {
		// This dialect's prefix *is* a location, so it is the one a
		// diagnostic from the same line carries — see
		// [Runner.locationNameAndLine], which is the reader for both. No
		// builtin is ever speaking in a trace prefix, so the function rule
		// always applies here.
		name, line, _ := r.locationNameAndLine(true)
		if line < 0 {
			// A body written above the line its `f() {` is on cannot happen
			// from a parse, and a negative offset would read as a location.
			line = 0
		}
		// And the nought is written where a diagnostic leaves it out.
		// Measured 2026-09-12, zsh 5.9.2: `f(){ echo in; }` traces
		// `+f:0> echo in` and a diagnostic from that same line is `f: …`
		// with no number at all.
		return "+" + name + ":" + itoa(line) + "> "
	}
	return r.tracePrefixDepth("+ ")
}

// renderTracePrefix turns the value of `PS4` into the text to write, the same
// way this dialect turns a prompt parameter's value into a prompt.
//
// **It is the prompt language**, and that is measured rather than assumed:
// with `PS4='<\u>'` bash 5.3.15 and bash 3.2.57 both trace `<bhamilton>`,
// ksh93 drops the backslash and traces `<u>`, dash has no table and traces
// `<\u>` unchanged, and zsh reads its own `%` escapes there instead —
// `PS4='%n '` traces the user name in zsh and the two characters everywhere
// else. Those are exactly each dialect's PromptStyle, so this asks the value
// the prompt drawer asks rather than growing a second table — #1090's rule,
// one reader further down.
//
// It is the only route to a prompt escape that needs no terminal, which is
// what makes it worth having beyond the trace itself: the corpus can reach
// it, where every other escape this shell draws is pinned only by a test
// that builds a session.
//
// The expansion is the same question again. Three shells expand `PS4` at
// every trace — `PS4='+$LINENO '` follows the line — and zsh does not unless
// a script has turned its prompt-substitution option on, which is precisely
// what PromptStyle.Expand answers and why that is a function rather than a
// bool.
//
// So this is the prompt drawer's render minus its history pass: whether a `!`
// in a trace prefix becomes the history number is not measured yet, and
// drawing one would be inventing it. Both passes and their order are
// [RenderPromptValue], which the drawer and `${v@P}` call too — a refusal
// there is left where it was written, because a diagnostic about a trace
// prefix belongs even less in the middle of a trace than the decoration does.
func (r *Runner) renderTracePrefix(v string) string {
	if v == "" {
		return ""
	}
	style := r.promptStyle
	if style.TraceTakesNoEscapes {
		// The prompt's expansion and none of its table: see
		// PromptStyle.TraceTakesNoEscapes.
		style.Escape, style.Codes, style.Sequences = 0, nil, nil
	}
	out, _, _ := RenderPromptValue(style, r, v, r.tracePromptField, r.promptQuantity)
	return out
}

// tracePromptField is the trace's resolver: the Runner's own answers, and the
// *drawer's* policy for a code it has none for.
//
// A prompt has to draw something and so does a trace prefix, where a script's
// `${(%)…}` refuses an escape it cannot answer by name. Refusing here would
// put a diagnostic about the decoration in the middle of the trace, so this
// falls through to whatever this dialect does with an escape that is in no
// table — which is measured and is three different things: bash keeps both
// characters, ksh93 drops the backslash and draws `u` for `\u`, and zsh drops
// the pair. See PromptStyle.Unknown, and repl's promptField, which is the
// same fallthrough one reader over.
func (r *Runner) tracePromptField(f PromptField, arg string, braced bool) (string, bool) {
	if v, ok := r.promptField(f, arg, braced); ok {
		return v, true
	}
	return r.promptStyle.UnknownText(arg), true
}

// tracePrefixDepth repeats the prefix's first character once per level of
// indirection, where the dialect does that.
//
// bash alone, and measured 2026-09-11: `set -x; eval :` traces `+ eval :` and
// then `++ :`, a second `eval` inside that reaches `+++ :`, and a sourced file
// and a command substitution each count as one level the same way. A function
// call and a subshell do not — `f(){ :; }; f` and `(:)` stay at one `+` — so
// what counts is *text being read again* rather than the depth of the stack.
//
// A trap body counts too, and EXIT's does not: measured 2026-09-14, a DEBUG,
// ERR, RETURN or signal action traces at `++ ` in a run whose own commands
// trace at `+ `, and an EXIT action traces at `+ ` beside them (#2781). The
// level is added by Runner.enterTrapBody, which holds the probes.
//
// The first character of the prefix and not the whole of it: with `PS4='XY '`
// bash traces `XY eval :` and then `XXY :`.
func (r *Runner) tracePrefixDepth(prefix string) string {
	if r.indirection == 0 || prefix == "" || !r.diag().TracePrefixRepeatsAtIndirection {
		return prefix
	}
	first, _ := utf8.DecodeRuneInString(prefix)
	return strings.Repeat(string(first), r.indirection) + prefix
}

// traceAlwaysQuoted is the part of the question no shell that quotes at all
// disagrees about: whitespace, the quoting characters, and the operators that
// would reparse as something other than one word. Everything past this is the
// dialect's, in TraceMetacharacters.
const traceAlwaysQuoted = " \t'\"$`\\|&;<>()"

// traceNeedsQuoting reports whether one non-empty expanded word would come
// back as something else if it were read again — which is the question `set
// -x` asks before it quotes, and which the shells answer with three different
// character sets and two different position rules.
//
// Split from traceQuote because the *decision* is the dialect's and the
// *spelling* is TraceQuoting's: a shell that writes `$'…'` where another
// writes `'…'` is still quoting the same words, and one enum cannot hold
// both questions. See the table in docs/spec/xtrace.md.
func traceNeedsQuoting(s string, meta TraceMetacharacters) bool {
	if strings.ContainsAny(s, traceAlwaysQuoted) {
		return true
	}
	if meta.Anywhere != "" && strings.ContainsAny(s, meta.Anywhere) {
		return true
	}
	// A byte and not a rune: every character in either set is ASCII, and the
	// first byte of a multi-byte rune can never match one.
	return meta.Leading != "" && strings.IndexByte(meta.Leading, s[0]) >= 0
}

// traceBracketIsBare reports whether this word of this command is one of the
// brackets a `[ … ]` test is written with, and so escapes the quoting the
// same character gets everywhere else.
//
// Measured 2026-09-12 on ksh93u+ and zsh 5.9.2, and every clause below is a
// row that separates this rule from a simpler one that would have fit some of
// the evidence:
//
//	'a[b' x       both quote it — a command word is not exempt as such
//	']' z         both quote it — the character is not exempt as such
//	'[' 1 -lt 2 x both leave the `[` bare with no closer in sight, so it is
//	              the word and not the construct being matched
//	[ -n "]" ]    ksh93 is `[ -n ']' ]` — the *final* `]` only
//	v='['; $v 1 -lt 2 ']'
//	              both behave as if it were written, so it is the expanded
//	              word rather than the source
func traceBracketIsBare(p TraceBareBracket, words []string, i int) bool {
	if p == TraceBracketQuotedLikeAnyWord || words[0] != "[" {
		return false
	}
	if i == 0 {
		return true
	}
	return p == TraceBracketPairBare && i == len(words)-1 && words[i] == "]"
}

// NamedWord is a word a runtime diagnostic names, written the way the dialect
// writes it: see Diagnostics.DiagnosticNamesAWordEscaped for the trigger and
// the panel.
//
// Exported for the reason Runner.NameReportWord is: a dialect's own builtin
// naming a word has to reach the same rendering rather than grow a second
// one.
func (r *Runner) NamedWord(s string) string {
	if r.diag().DiagnosticNamesAWordVisibly {
		return r.visibleWord(s)
	}
	if !r.diag().DiagnosticNamesAWordEscaped || !traceHoldsAnUnwritableByte(s, r.eachTraceUnit) {
		return s
	}
	return dollarQuote(s, r.diag().TraceEscape, r.eachTraceUnit)
}

// visibleDiagnostic is a diagnostic's sentence as the dialect that names
// words visibly writes it: every character in it that cannot be printed in
// visibleWord's notation, and the newline that ends it as it is.
//
// The whole sentence rather than the word it names, because that dialect
// renders every piece of text a diagnostic quotes — a pattern, a parameter's
// message, an option or a signal name — and quoting text is what the
// sentence's own words never need. Measured 2026-10-15 on zsh 5.9.2 `-f -c`,
// with `\x01` written `^A`: `no matches found: zz^Aq*` (and `zz\tq*`,
// `zz\nq*`, and `[ab](e:true\nfalse:)` for code on two lines), `x: bo^Aom`
// for `${x?…}`, `unknown file attribute: ^A`, `no such option: no^Aopt`,
// `not valid in this context: a^Ab`, `a^Ab: invalid parameter name`,
// `integer expression expected: a^A`, `%^A: invalid directive`, `undefined
// signal: SIGNO^A`, `unknown signal: SIGX^A`, `no such builtin: no^A`,
// `no^Afn: function definition file not found` and `no such file or
// directory: /nonexistent/f^A` for a redirection and for `source`. One
// sentence per call, which is what lets the newline that ends it be told
// from one inside the text: no diagnostic is written two lines at a time.
// bash writes every one of those bytes raw, and is not this dialect.
func (r *Runner) visibleDiagnostic(msg string) string {
	if !r.diag().DiagnosticNamesAWordVisibly {
		return msg
	}
	body, nl := strings.CutSuffix(msg, "\n")
	if isPrintableASCII(body) {
		return msg
	}
	body = r.visibleWord(body)
	if nl {
		body += "\n"
	}
	return body
}

// visibleDiagnosticLines is visibleDiagnostic over a message of one or more
// lines, each rendered as its own sentence, location and all.
//
// It is how a parse failure is written in the dialect that names words
// visibly, on the routes that write one other than through diagf: a parse
// failure quotes the script's own text, and what a byte past ASCII is depends
// on the locale, which the table that words the sentence does not have. The
// whole line rather than the quoted text, because that dialect renders the
// script's name in the location too: measured 2026-10-16 on zsh 5.9.2, a
// script named `n<0x01>m.zsh` holding `{ echo; } x` is `n^Am.zsh:1: parse
// error near `x'` (#6786). A newline *inside* the quoted text has already
// been written `\n` by the table, so every newline left here ends a line.
func (r *Runner) visibleDiagnosticLines(msg string) string {
	if !r.diag().DiagnosticNamesAWordVisibly || isPrintableASCII(strings.ReplaceAll(msg, "\n", "")) {
		return msg
	}
	lines := strings.SplitAfter(msg, "\n")
	for i, l := range lines {
		lines[i] = r.visibleDiagnostic(l)
	}
	return strings.Join(lines, "")
}

// VisibleDiagnostic is visibleDiagnosticLines for a front end writing a parse
// failure of its own: the program it could not read, a startup file, or a
// line typed at the prompt. See Runner.visibleDiagnosticLines.
func (r *Runner) VisibleDiagnostic(msg string) string {
	return r.visibleDiagnosticLines(msg)
}

// parseErrf writes a parse failure through visibleDiagnosticLines, for the
// routes that write one with errf rather than diagf.
func (r *Runner) parseErrf(format string, args ...any) {
	r.errf("%s", r.visibleDiagnosticLines(fmt.Sprintf(format, args...)))
}

// visibleWord is a word with each character that cannot be printed written
// in the caret notation niceRangeChar spells, the way
// Diagnostics.DiagnosticNamesAWordVisibly names one. A byte that begins no
// character of the locale's is `\M-` and the low half's form; under a locale
// whose characters are not counted, only 0x80 to 0x9f are.
func (r *Runner) visibleWord(s string) string {
	if isPrintableASCII(s) {
		// The common case, answered without the walk; the walk gives the
		// same text for it, so a mutant dropping this survives by design.
		return s
	}
	chars := !isASCII(s) && r.countsTheLocalesCharacters()
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			b.WriteString(niceRangeChar(rune(c)))
			i++
			continue
		}
		if chars {
			if u, n := utf8.DecodeRuneInString(s[i:]); u != utf8.RuneError || n > 1 {
				b.WriteString(visibleRune(u))
				i += n
				continue
			}
			b.WriteString(`\M-` + niceRangeChar(rune(c-0x80)))
			i++
			continue
		}
		if c <= 0x9f {
			b.WriteString(`\M-` + niceRangeChar(rune(c-0x80)))
		} else {
			b.WriteByte(c)
		}
		i++
	}
	return b.String()
}

// isPrintableASCII reports whether every byte of s is printable ASCII, which
// is every word a diagnostic usually names and the one shape visibleWord can
// return untouched without walking it.
func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// eachTraceUnit walks a value the way a trace reads it: bytes that stand
// alone, and whole characters the shell will write as themselves.
//
// The locale decides which is which, and it decides only for the two dialects
// whose spelling numbers its bytes — see TraceEscape.consultsTheLocale for
// the measurement. Where the locale is consulted and has no multi-byte
// characters, every byte above ASCII stands alone and is therefore
// unwritable, which is what makes `café` trace as `$'caf\303\251'` under
// `LC_ALL=C`.
//
// The locale question is put only for a value that actually holds a byte
// above ASCII, which is the discipline countsCharacters keeps for a length:
// an ASCII word reads the same under every locale, so an ordinary trace line
// asks nothing.
func (r *Runner) eachTraceUnit(v string, one func(int, byte), run func(int, string)) {
	if isASCII(v) || !r.diag().TraceEscape.consultsTheLocale() || r.countsTheLocalesCharacters() {
		eachQuotableByte(v, one, run)
		return
	}
	for i := 0; i < len(v); i++ {
		one(i, v[i])
	}
}

// traceHoldsAnUnwritableByte is the question that sends a word into `$'…'`:
// does it hold a byte this shell will not write as itself.
//
// **Not only the C0 controls**, which is what it used to ask. DEL and every
// byte above it count too, unless the walk hands them over as a character —
// measured 2026-09-22, the word `a<0xff> b` traces as `$'a\377 b'` in bash
// 5.3.20, `$'a\xff b'` in ksh93u+ and `$'a\M-\C-? b'` in zsh 5.9.2, where
// this shell wrote the raw byte and no quotes at all.
func traceHoldsAnUnwritableByte(s string, units func(string, func(int, byte), func(int, string))) bool {
	found := false
	units(s, func(_ int, c byte) {
		if unwritableByte(c) {
			found = true
		}
	}, func(int, string) {})
	return found
}

// traceQuote renders one expanded word the way the dialect would.
//
// units is the locale's reading of the value — see Runner.eachTraceUnit — and
// is handed in rather than read here so that the decision and the spelling
// stay one walk.
func (r *Runner) traceQuote(s string, q TraceQuoting, meta TraceMetacharacters) string {
	e := r.diag().TraceEscape
	units := r.eachTraceUnit
	if q == QuoteNever {
		return s
	}
	if q == QuoteAsListed {
		return r.wordAsListed(s)
	}
	if s == "" {
		// An empty field is `''` in the three shells that have a `$'…'` and
		// nothing at all in the one that does not: `echo ''` traces as
		// `+ echo ` in BusyBox ash, so the argument leaves no mark. Measured
		// 2026-09-13 on `echo '' a` and `echo a '' b` as well, which is what
		// says it is an empty field and not a dropped one.
		if q == QuoteSingleOnly {
			return ""
		}
		return "''"
	}
	if traceHoldsAnUnwritableByte(s, units) {
		// The one place a shell without `$'…'` has to write the byte itself.
		if q == QuoteSingleOnly {
			return traceSingleQuote(s)
		}
		return dollarQuote(s, e, units)
	}
	if !traceNeedsQuoting(s, meta) {
		return s
	}
	if strings.Contains(s, "'") && q == QuoteDollar {
		return dollarQuote(s, e, units)
	}
	if q == QuoteSingleOnly {
		return traceSingleQuote(s)
	}
	// A single quote cannot appear inside single quotes, so it is closed,
	// escaped and reopened — which is what `'it'\''s'` is.
	if q == QuoteShellLazy {
		return traceShellQuote(s, true)
	}
	// One shell writes a lone quote bare rather than between two empty
	// pairs, and **only** a lone one: measured 2026-09-13, bash 5.3.15
	// traces the word `'` as `\'` and the word `''` as `''\'''\'''`, so this
	// is a special case in that shell and not the lazy rule below. bash
	// 3.2.57 writes `''\'''` for both, which is what the general walk gives
	// (#2695).
	if s == "'" {
		return `\'`
	}
	return traceShellQuote(s, false)
}

// traceShellQuote renders a word for a shell that escapes an embedded quote
// as `'\”` — closing the single-quoted run, writing an escaped quote, and
// reopening.
//
// lazy says the empty `”` segments that leaves are dropped: at the front, at
// the end, and between two adjacent quotes. That is the whole of the
// difference between the two shells sharing this spelling, measured
// 2026-09-13 (#2695):
//
//	word    eager           lazy
//	'       ''\'''          \'
//	ab'     'ab'\'''        'ab'\'
//	'ab     ''\''ab'        \''ab'
//	a''b    'a'\'''\''b'    'a'\'\''b'
//	a'b     'a'\''b'        'a'\''b'      the common case, which both agree on
//
// The last row is why a rule tested only on `it's` cannot tell them apart,
// and it is the only shape the corpus had before this.
func traceShellQuote(s string, lazy bool) string {
	var b strings.Builder
	open := false
	openRun := func() {
		if !open {
			b.WriteByte('\'')
			open = true
		}
	}
	closeRun := func() {
		if open {
			b.WriteByte('\'')
			open = false
		}
	}
	if !lazy {
		openRun()
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			closeRun()
			b.WriteString(`\'`)
			if !lazy {
				openRun()
			}
			continue
		}
		openRun()
		b.WriteByte(s[i])
	}
	if !lazy {
		openRun()
	}
	closeRun()
	return b.String()
}

// traceSingleQuote renders a word the way a shell with no `$'…'` does: single
// quotes, and a run of single quotes smuggled through inside double quotes.
//
// A run and not one quote at a time, and the segments emitted lazily — both
// measured 2026-09-13 on BusyBox v1.37.0, and both separate a rule that
// replaces each quote with a fixed string from the one this shell has:
//
//	it's      'it'"'"'s'    the common case, which either rule gets right
//	a''b      'a'"''"'b'    two quotes share one pair of double quotes
//	ab'       'ab'"'"       nothing reopens after the last run
//	'ab       ''"'"'ab'     but the first segment is opened even when empty
//	'         ''"'"         both of the above at once
func traceSingleQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	open := true
	for i := 0; i < len(s); {
		if s[i] != '\'' {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] == '\'' {
			j++
		}
		b.WriteString(`'"`)
		b.WriteString(s[i:j])
		b.WriteByte('"')
		open = false
		if j < len(s) {
			b.WriteByte('\'')
			open = true
		}
		i = j
	}
	if open {
		b.WriteByte('\'')
	}
	return b.String()
}

// dollarQuote renders a word with `$'…'`, where a byte the shell will not
// write as itself has a readable spelling.
//
// **Every** such byte and not only the three that used to be named here: a
// word reaching this function because it holds one control character was
// written with the other bytes raw, so `$'a\001b'` came out as `$'a` — the
// byte itself — `b'`, which is not what any shell writes and does not read
// back. Measured 2026-09-22, the word `a<0x01> b`: bash 5.3.20 writes
// `$'a\001 b'`, ksh93u+ `$'a\x01 b'` and zsh 5.9.2 `$'a\C-A b'`.
//
// units is the walk over the value — which bytes stand alone and which are a
// character written as itself — and it is the caller's because it is the
// locale's; see Runner.eachTraceUnit.
func dollarQuote(s string, e TraceEscape,
	units func(string, func(int, byte), func(int, string)),
) string {
	var b strings.Builder
	b.WriteString("$'")
	units(s, func(_ int, c byte) {
		switch {
		case c == '\'' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case unwritableByte(c):
			b.WriteString(traceEscapeByte(c, e))
		default:
			b.WriteByte(c)
		}
	}, func(_ int, raw string) { b.WriteString(raw) })
	b.WriteString("'")
	return b.String()
}

// disablesTrace reports whether a command is the `set` that turns tracing off.
func (r *Runner) disablesTrace(words []string) bool {
	if len(words) == 0 || words[0] != "set" {
		return false
	}
	for _, w := range words[1:] {
		if strings.HasPrefix(w, "+") && strings.Contains(w, "x") {
			return true
		}
	}
	return false
}

// awaitTraceTurn blocks until the element before this one has traced.
//
// Pipeline elements run at the same time, so without this their trace lines
// come out in whatever order the scheduler chose — `+ cat` before `+ echo a`
// as often as not. Real shells print them left to right because they fork in
// that order, and a corpus cannot record a coin flip.
func (r *Runner) awaitTraceTurn() {
	if r.traceWait != nil {
		<-r.traceWait
	}
}

// releaseTraceTurn lets the next element print.
func (r *Runner) releaseTraceTurn() {
	if r.traceDone == nil || r.traceOnce == nil {
		return
	}
	r.traceOnce.Do(func() { close(r.traceDone) })
}

// tracing is whether this command is written out as it runs, which is the
// `set -x` option **or** the mark on the function the shell is standing in.
//
// One reader for the two, because they are one answer with two sources and a
// site that asked only the option would trace nothing inside a marked
// function. They are separate *fields* because they are not one state: the
// option is the shell's and outlives every call, and the mark is one body's
// and does not reach what that body calls — measured on ksh93u+, `function g
// { echo g; }; function f { g; echo f; }; typeset -ft f; f` writes `+ g` for
// the call in f's body and nothing for g's own. See
// Runner.SetTracedFunctions.
func (r *Runner) tracing() bool { return r.xtrace || r.xtraceByMark }

// SetTraceSink says where an `xtrace` line goes, and nil — the default —
// is standard error.
//
// The seam exists because one shell in the panel lets a script move the whole
// stream while it runs: bash reads `BASH_XTRACEFD` and writes every trace line
// to the descriptor it names, so a script can keep its trace out of the
// stderr a caller is reading. Which parameter, and what a value naming nothing
// costs, are that dialect's — the core is asked only for a writer, at the
// moment of the write, so an `exec 4>f` after the assignment is honored and an
// `unset` puts the stream back with no second call.
//
// It is read per line rather than resolved once for the same reason: the
// descriptor the parameter names is a *number in the script's table*, and that
// table moves under it.
func (r *Runner) SetTraceSink(pick func(*Runner) io.Writer) { r.traceSink = pick }

// tracef writes one trace line to wherever the trace goes.
//
// Not r.errf where the sink has moved: the hold that lets a `printf`
// conversion finish before a diagnostic lands is about the *error* stream's
// ordering, and a trace going to a descriptor of the script's own is not in
// that ordering at all.
func (r *Runner) tracef(format string, args ...any) {
	// A substitution body's first line is what says it has reached a command,
	// for the sake of the order the lines arrive in. Here rather than at the
	// one caller that matters, because that is true of every kind of line it
	// writes and of every runner it clones. See
	// interp/procsubtracestart.go.
	defer r.bodyTraceStart.mark()
	if inherited := r.takeInheritedTraceLine(); inherited != "" {
		// A child's copy of the line its parent was writing goes first. See
		// Runner.prefixLineForAChild.
		format = "%s" + format
		args = append([]any{inherited}, args...)
	} else if ahead, ok := r.writeOpenTraceLineAhead(); ok {
		// And this shell's own open line, ahead of a line a command run in
		// the middle of it writes. See Runner.writeOpenTraceLineAhead.
		format = "%s" + format
		args = append([]any{ahead}, args...)
	}
	if r.traceTo != nil {
		_, _ = fmt.Fprintf(r.traceTo, format, args...)
		return
	}
	if r.traceAheadTo != nil {
		// Where the trace went before a declaration's operand opened its
		// redirections. See interp/declarationredirsahead.go.
		_, _ = fmt.Fprintf(r.traceAheadTo, format, args...)
		return
	}
	if r.traceSink != nil {
		if w := r.traceSink(r); w != nil {
			_, _ = fmt.Fprintf(w, format, args...)
			return
		}
	}
	r.noticef(format, args...)
}

// traceWordLayout is how a word is written into a trace line where it is
// written as the script wrote it rather than as the value it came to.
//
// Empty for every dialect but the one that decodes a `$'…'` there — see
// Diagnostics.TraceArrayLiteralDecodesAnsiCQuoting, and
// syntax.Layout.AnsiCQuotedWordIsItsValue for why the decoder has to be
// handed over rather than named.
//
// A command substitution in it is written the way the function listing
// writes one, which is the same text: bash keeps a word as the text it parsed,
// and the text it keeps for a `$( … )` is the body read and laid out again.
// Measured 2026-10-15 on bash 5.3.20 from a file and with -c,
// `set -x; a[$(echo 1 >&2; echo 1)]=x` traces `+ a[$(echo 1 1>&2; echo
// 1)]=x`, and `a=([$(a;b)]=x)` traces `+ a=([$(a; b)]=x)` — in double quotes,
// inside a `${ … }` and inside arithmetic alike, and `declare -f` lists every
// one of those the same way. A backquoted body is written as written there
// too. The dialects that write a substitution back as written leave the
// listing's readers nil, so this copies nothing for them (#6679).
func (r *Runner) traceWordLayout(d *Diagnostics) syntax.Layout {
	l := r.wordAsWrittenLayout()
	if d.TraceArrayLiteralDecodesAnsiCQuoting {
		l.AnsiCQuotedWordIsItsValue = r.AnsiCValue
	}
	return l
}

// WordAsWrittenLayout is wordAsWrittenLayout for a dialect's own renderer of
// a command written back, `$BASH_COMMAND` being the one that asks (#6739).
func (r *Runner) WordAsWrittenLayout() syntax.Layout { return r.wordAsWrittenLayout() }

// wordAsWrittenLayout is the arrangement a word is written back with where a
// diagnostic or a trace quotes it as the script wrote it: nothing but the
// function listing's readers for the bodies of substitutions, which is all
// that the shell that has them changes about such a word.
func (r *Runner) wordAsWrittenLayout() syntax.Layout {
	return syntax.Layout{
		CommandSubstitutionIsReprinted: r.functionLayout.CommandSubstitutionIsReprinted,
		ParameterExpansionIsReprinted:  r.functionLayout.ParameterExpansionIsReprinted,
		ArithmeticIsReprinted:          r.functionLayout.ArithmeticIsReprinted,
	}
}

// traceEmptyCommand is xtrace's line for a command that has nothing left to
// run and nothing to assign. See Semantics.EmptyCommandTrace.
func (r *Runner) traceEmptyCommand() {
	if !r.tracing() {
		return
	}
	var line string
	switch r.sem().EmptyCommandTrace {
	case EmptyCommandTracesThePrefix:
		line = r.tracePrefix() + "\n"
	case EmptyCommandTracesABareLine:
		line = "\n"
	default:
		return
	}
	r.awaitTraceTurn()
	defer r.releaseTraceTurn()
	r.tracef("%s", line)
}

// traceNestedElementWrite is an element write whose value is an array of its
// own, written from what was stored: the subscript as it resolved, unquoted,
// and the words between the parentheses quoted as values.
//
// Measured 2026-10-15 on ksh93u+ 2012-08-01, the one column that nests, from
// script files under `set -x`: `typeset -A a; a[k]=(x y)` is `+ a[k]=( x y
// )`, `a["p q"]=("1 2" z)` is `+ a[p q]=( '1 2' z )`, `a[""]=(x y)` is `+
// a[]=( x y )` after the empty-key warning, `a[n]+=(w)` is `+ a[n]+=( w )`
// and `x[3]=(p q)` on an indexed array is `+ x[3]=( p q )` — so the key is
// not quoted on this route as it is for a string value. The same element
// written inside a table literal, `a=([k]=(x y))`, is the same line. This
// wrote no line at all for the first five (#6684).
func (r *Runner) traceNestedElementWrite(name, sub string, appended bool, value Element, d *Diagnostics) string {
	op := "="
	if appended {
		op = "+="
	}
	var words []string
	if value.Nested != nil {
		for _, el := range value.Nested.All() {
			words = append(words, r.traceQuote(r.elemText(el), d.TraceQuoting, d.TraceMetacharacters))
		}
	}
	return name + "[" + sub + "]" + op + wrapArrayLiteral(strings.Join(words, " "), d.TraceArrayLiteral)
}

// traceArithSubscriptsUnquoted is an arithmetic expression with the quotes
// taken off every subscript in it and a bracket left in a key escaped, for the
// dialect that traces it so. See Diagnostics.TraceArithSubscriptQuotesRemoved.
// A subscript whose quotation does not close is left as written.
func traceArithSubscriptsUnquoted(text string) string {
	if !strings.ContainsAny(text, `'"\$`) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] != '[' || i == 0 || !isNameByte(text[i-1]) {
			b.WriteByte(text[i])
			continue
		}
		end := subscriptCloser(text, i+1)
		if end < 0 {
			b.WriteString(text[i:])
			break
		}
		inner := text[i+1 : end]
		if bare, removed := subscriptQuoteRemoval(inner, func(body string) string { return body }); removed {
			inner = strings.NewReplacer("[", `\[`, "]", `\]`).Replace(bare)
		}
		b.WriteString("[" + inner + "]")
		i = end
	}
	return b.String()
}

// subscriptCloser is where the subscript opened just before from closes,
// stepping over quotations and nested brackets, or -1.
func subscriptCloser(s string, from int) int {
	depth := 0
	for i := from; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			if i > 0 && s[i-1] == '$' {
				end := indexUnescaped(s[i+1:], '\'')
				if end < 0 {
					return -1
				}
				i += end + 1
				continue
			}
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return -1
			}
			i += end + 1
		case '"':
			end := indexUnescaped(s[i+1:], '"')
			if end < 0 {
				return -1
			}
			i += end + 1
		case '[':
			depth++
		case ']':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}
