// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package ksh answers the substrate's questions the way ksh93 does.
package ksh

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// Dialect is what ksh93 parses.
//
//nolint:funlen // data table: one entry per measured fact, so the length is the table's
func Dialect() syntax.Dialect {
	d := syntax.Core()
	// ksh93 expands them in a script too, on every route and with no option
	// to turn on.
	// A `:` written straight after the substring's own belongs to the offset
	// expression here, so `${x::2}` is the expression `:2` and a refusal
	// rather than an offset of nothing (#2818).
	d.ParamSubstringOffsetTakesALeadingColon = true
	// A `(` after a command's only word is refused at the line of the token
	// after it — `echo (` and two blank lines is line 3. See the field.
	d.ParenAfterANameIsRefusedWhereTheNextTokenStands = true
	// And a comment that runs out with the input ends a line of its own.
	d.CommentRunningOutCountsANewline = true
	// A backslash inside a `"` run written in an operand that itself stands
	// in double quotes escapes whatever follows it: with `u` unset,
	// `"${u-"A\pB"}"` is `ApB` here as in bash, and `A\pB` in dash, zsh and
	// BusyBox ash. Measured 2026-09-22 against ksh93u+. See
	// syntax.Dialect.NestedQuoteInAQuotedOperandEscapesAnything.
	d.NestedQuoteInAQuotedOperandEscapesAnything = true
	d.AliasesExpandUnlessTold = true
	// An alias standing where a function name is being defined is declined
	// where the `(` is immediately after the word, and expanded where a
	// blank separates them. Measured 2026-09-18, script files under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C`: with `alias zz='typeset -n'`,
	// `zz() { :; }` is silent at 0 and `zz () { :; }` is
	// `syntax error at line 2: \`(' unexpected` at 3.
	//
	// It is what the preset aliases cost here rather than a curiosity: this
	// shell ships eight whose values are declaration words, so
	// `nameref() { :; }` and `float() { :; }` were a parse error costing
	// every line of the file (#3643).
	d.AliasAtAFunctionName = syntax.AliasSuppressedWhereTheParenIsAdjacent
	d.ExpandAliasesInProgramText = syntax.RouteOnEveryRoute
	// And a body's newlines are lines of the program: `$LINENO` after a
	// two-line body reads one more than the physical line.
	d.AliasBodyCountsLines = true
	// A backslash an alias body ends with reaches the newline after the
	// alias word, where it is an ordinary line continuation and joins the
	// next line to the word. zsh and bash 3.2 are the columns that do not.
	// See syntax.Dialect.AliasBodyBackslashJoinsTheNextLine (#2710).
	d.AliasBodyBackslashJoinsTheNextLine = true
	// A reserved word an alias supplied is still the reserved word behind an
	// assignment prefix, where a written-out one is an ordinary name there:
	// `alias g="{ :; }"; v=x g` quotes the `{` and `v=x { :; }` quotes the
	// `}`. See [syntax.Dialect.AliasedReservedWordStandsBehindAnAssignmentPrefix]
	// for the five rows (#2888).
	d.AliasedReservedWordStandsBehindAnAssignmentPrefix = true
	// A subscript written at command position runs to its matching `]`:
	// `m[foo bar]=v` is the element keyed `foo bar`, read back here as
	// `typeset -A m=(['foo bar']=v)`. Measured 2026-09-12 on 93u+ beside
	// bash, against zsh 5.9.2, which refuses the text. See
	// [syntax.Dialect.SubscriptSpansSeparators].
	d.SubscriptSpansSeparators = true
	// `a= (x y)` is the array literal here, blanks and all — see
	// [syntax.Dialect.ArrayLiteralAfterABlank].
	d.ArrayLiteralAfterABlank = true
	// And every quoting construct holds a `]` back from ending a `${a[ … ]}`
	// subscript on the way back out, `$'…'` included — the widest row of the
	// panel, and the one cell where this shell and bash part. Measured
	// 2026-09-15 on 93u+ 2012 with `a=(9 8 7); echo "[${a[$'0]'+1]}]"`: an
	// arithmetic error naming `0]+1` here, and the text `[1]]` in bash, whose
	// subscript ended at the bracket inside the quotes. See
	// [syntax.Dialect.SubscriptQuoteProtectsTheClosingBracket] (#2299).
	d.SubscriptQuoteProtectsTheClosingBracket = syntax.SubscriptBackslashQuotes |
		syntax.SubscriptSingleQuotes | syntax.SubscriptDoubleQuotes |
		syntax.SubscriptDollarSingleQuotes
	// And a compound literal is one shape or the other rather than a
	// mixture, which is what says where a subscript may be read at all here:
	// `a=([1]=A [2]=B)` is subscripted throughout, `a=(p [1]=A)` is a word
	// list and keeps the brackets, and `a=([1]=A p)` is a syntax error
	// naming `p`. The first element decides. Measured 2026-09-14 on 93u+;
	// see [syntax.Dialect.ArrayLiteralShapeFollowsTheFirstElement] for the
	// whole table and for the store rule that rides beside it (#2505).
	d.ArrayLiteralShapeFollowsTheFirstElement = true
	// A name on the left of an assignment may carry more than one subscript,
	// and the later ones reach *into* what the earlier one named:
	// `a[1][2]=v` is `typeset -a a=([1]=([2]=v) )` with one element, which is
	// the same value `a[1]=([2]=v)` builds. Measured 2026-09-14 on 93u+; the
	// other columns refuse the operand or declare an empty array under the
	// base name, and this is the grammar for the one that nests (#2491).
	d.ChainedAssignSubscript = true
	// `a[]=6` is refused while the program is read here, so the refusal
	// reaches a branch that is never taken — measured, and the reason this
	// is a grammar flag rather than only a runtime axis.
	d.EmptyAssignSubscriptIsASyntaxError = true
	// A here-document left open inside an open construct is what is named.
	// See the flag (#6599).
	d.UnterminatedHeredocOutranksItsConstruct = true
	// And the read half of the same nesting: `${a[1][2]}` was a parse error
	// here while the write built a value only `typeset -p` could show. The
	// grammar is shared with the other shell that writes the text and the
	// *reading* is not — see Semantics.ChainedSubscriptReadsANestedValue
	// (#2830).
	d.ChainedSubscript = true
	// `${a[lo..hi]}` is a range of elements rather than one arithmetic
	// subscript: `a=(a b c d e); ${a[1..3]}` is `b c d`, three fields when
	// quoted. bash and zsh hand the same text to the arithmetic and refuse
	// it. Measured 2026-09-16 on 93u+; the rules for what the range names are
	// in interp/dotrange.go (#3408).
	d.SubscriptDotRange = true
	// A backslash the input ends immediately after is kept only where it is
	// the first thing in the word: `printf "[%s]" \` is `[\]` here and
	// `printf "[%s]" x\` is `[x]`, where bash 5.3 keeps both and zsh drops
	// both. Measured 2026-09-13; see [syntax.EndOfInputBackslash] (#2680).
	d.BackslashAtEndOfInput = syntax.EndOfInputBackslashIsLiteralOnlyAtAWordStart
	// And in a redirection's target, where the panel splits three-to-one
	// against it: `> m[foo bar] echo hi` writes one file here and two words
	// in every bash. Measured 2026-09-13 on 93u+; see
	// [syntax.Dialect.SubscriptSpansSeparatorsInRedirect] for the positions
	// it does and does not reach — `echo hi > m[foo bar]` splits, because an
	// argument stood in front of the redirection.
	d.SubscriptSpansSeparatorsInRedirect = true
	// ksh93 has neither `local` nor `declare`, so `local a=(x)` is the same
	// syntax error there that `echo a=(x)` is — the rule follows the name
	// into the shell that has it.
	d.DeclarationUtilities = map[string]bool{
		"typeset": true, "export": true, "readonly": true,
	}
	// And the words that open a *compound variable's* body when they stand
	// first inside `c=( … )`. A superset of the utilities above, because this
	// shell spells three of `typeset`'s letters as words of their own —
	// `integer` is `typeset -l -i`, `float` is `typeset -l -E`, `compound` is
	// `typeset -C` — and `nameref` is `typeset -n`. `declare`, `local`, `set`
	// and every ordinary builtin are *not* in it: `c=(declare x=1)` is an
	// indexed array of the two words there, which is what says the set is
	// closed rather than "anything that looks like a command". Measured
	// 2026-09-13 on 93u+; the rows are in
	// [syntax.Dialect.CompoundVariableDeclarators] (#2620).
	d.CompoundVariableDeclarators = map[string]bool{
		"typeset": true, "export": true, "readonly": true,
		"integer": true, "float": true, "compound": true, "nameref": true,
	}
	// A `!` with no pipeline after it is a pipeline of its own here, and this
	// shell is the union of the other two answers: it reaches a statement
	// terminator and a `&` the way bash does, and every closer and an and-or
	// operator the way zsh does. Measured 2026-09-12 over all ten positions
	// (#948).
	d.BareNegationReach = syntax.BareNegationAtEitherPlace
	// `namespace NAME { … }`, this shell's alone: the other five refuse the
	// brace group outright. See [syntax.Dialect.NamespaceBlock] for the panel
	// and for why the word stays an ordinary name everywhere else.
	d.NamespaceBlock = true
	// And a second `!` inverts the first, as in bash: `! ! true` answers 0.
	d.RepeatedNegationToggles = true
	// And a `!` after a pipe bar toggles the whole pipeline's negation. See
	// syntax.Dialect.NegationAfterABarTogglesThePipeline (#5272).
	d.NegationAfterABarTogglesThePipeline = true
	// A process substitution stands only where a command takes a word — an
	// argument, or a file redirection's target. In a `[[ ]]` operand, a
	// `case` subject or pattern, a loop header's list, an array literal or a
	// here-string it is `` `<(' unexpected `` while reading, before anything
	// in the input has run. See
	// syntax.Dialect.ProcessSubstitutionOnlyWhereACommandTakesAWord for the
	// rows, and for why this is a grammar flag and not the condition axis
	// that answers zsh (#930).
	d.ProcessSubstitutionOnlyWhereACommandTakesAWord = true
	// And a substitution running against its redirection is refused the same
	// way: `: <> >(cat)` is `>(' unexpected. See
	// syntax.Dialect.ProcessSubstitutionAgainstTheRedirectionIsRefused (#5514).
	d.ProcessSubstitutionAgainstTheRedirectionIsRefused = true
	// And a substitution is a word of its own: `echo a<(true)x` is three
	// fields (#6813). See syntax.Dialect.ProcessSubstitutionIsAWordOfItsOwn.
	d.ProcessSubstitutionIsAWordOfItsOwn = true
	d.ParamIndirection = true
	// And the prefix spelling: `${!ZQ_@}` is `ZQ_a ZQ_b` here, measured
	// beside bash in the corpus. See
	// syntax.Dialect.ParamIndirectionPrefixListing.
	d.ParamIndirectionPrefixListing = true
	// And it begins at a name and nowhere else, which is why
	// ParamBangNameContinues is left empty here rather than given bash's set:
	// letters, `_` and this dialect's dotted names are the whole of what
	// carries on after `${!`, so `${!#}` and `${!?}` are `$!` with an operator
	// behind them, `${!.}` answers `.`, and a **digit** is a parse failure —
	// `${!1}` is `` `1' unexpected `` and the script ends where bash indirects
	// through `$1`. See syntax.Dialect.ParamBangNameContinues (#3966).
	// A C-style `for` header may hold more than the two separators its three
	// expressions need, as in zsh: the leftover text belongs to the third
	// expression and is refused as arithmetic if the loop ever evaluates it,
	// so `for ((;;;)); do echo body; break; done` prints `body` here and
	// `for ((;;;)); do :; done` stops on its first pass with an arithmetic
	// complaint. bash refuses the whole script instead. Measured 2026-09-12
	// across the panel (#2225).
	d.ForArithExtraSeparators = true
	// A single `;` written where a command belongs is stepped over — `; b`,
	// `a ; ; b`, `a & ; b`, `a |& ; b`, `a && ; b` and `a || ; b` all run —
	// and it is stepped over rather than standing in for anything: `false ||
	// ; echo two` prints `two` where `true || ; echo two` prints nothing, so
	// the command after it is the operator's own right-hand side.
	//
	// Both limits are measured, and both separate this shell from zsh, which
	// takes every one of them: a *second* one is refused, `a || ; ; b` being
	// `` `;' unexpected ``, and it is refused after a **bar**, `a | ; b`
	// being the same — while `a |& ; b` is taken, because that spelling
	// terminates a command here rather than joining two (#1141). That last
	// pair is the same asymmetry #1115 found, and it is what says the bar is
	// a separate question from the and-or rather than one rule about control
	// operators.
	d.SeparatorWhereACommandBelongs = syntax.OneSeparatorExceptAfterABarOrBeforeACondition
	// And the one place that reading does not reach: the body of a `$( … )`
	// or a `${ …;}`, where only an and-or's missing operand still takes one.
	// Measured 2026-09-17 over fourteen shapes — `echo a; ;` runs at the top
	// level and inside backquotes and is `` `;' unexpected `` inside either
	// newer spelling, while `v=$(false || ; echo b)` runs and leaves `b`
	// (#3333).
	d.SubstitutionBodyRefusesASteppedOverSeparator = true
	// And where a separator was stepped over and nothing came after it at
	// all, an empty command stands there and succeeds: `false || ;` answers
	// 0 here and 1 in zsh, which drops the operator instead. The `&&` row
	// agrees in both — 1 either way, because the left-hand side failed — so
	// the `||` is the only shape that tells the two readings apart.
	d.AbsentAndOrOperandIsAnEmptyCommand = true
	// And where a separator was stepped over and the construct closed right
	// after it, that separator is the whole body: `{ ; }`, `( ; )`,
	// `if :; then ; fi`, `while :; do ; done` and the rest all run here. The
	// control is `{ }`, which is refused — so this is not zsh's
	// EmptyCompoundBody, which takes both — and `{ ; ; }`, refused by the
	// count above (#775, #2231).
	d.SteppedOverSeparatorIsABody = true
	// An `&` standing where a body or a condition must have something in it
	// is refused at the token *after* it, where the rest of the panel names
	// the `&`. Measured 2026-09-14 with `-n` over a script file: `if & then
	// :; fi` is `` `then' unexpected ``, `while & do :; done` is `` `do' ``,
	// `if & fi` is `` `fi' ``, `{ & }` is `` `}' ``, `( & )` is `` `)' ``,
	// `case x in x) & ;; esac` is `` `;;' `` and `if & ; then :; fi` is
	// `` `;' `` — the next token whatever kind it is, with nothing stepped
	// over. It is the reverse of what the same shell does with a `;` there,
	// which names the `;` (#2023), so whatever it does with an empty command
	// before a terminator is not one rule over both of them.
	//
	// The set is `&` alone. `|`, `|&`, `&&`, `||`, `;;` and `;&` in the same
	// positions all name themselves here (#2235).
	d.EmptyBodyBlame = syntax.BlameTheTokenAfterIt
	d.EmptyBodyBlamed = map[syntax.Kind]bool{syntax.TokAmp: true}
	// `esac` written straight after a `case`'s `in`, with no newline between
	// them, is the first arm's pattern here rather than the terminator:
	// `case esac in esac) echo hit;; esac` prints `hit`, and `case x in esac`
	// on one line is refused as a consequence. A newline gives the word back
	// its reservation — `case x in⏎esac` runs — which is what says this is
	// not "a case must have an arm" (#773).
	d.CaseTerminatorIsAPatternAfterTheHeader = true
	// A single `;` may end an array literal's element list: `a=( x; )` and
	// `a=( x y; )` run here, and so do `a=( x ⏎ ; )` and `a=( x; ⏎ )`. It is a
	// terminator rather than a separator, and every part of that is measured:
	// `a=( x; y )` is `` `y' unexpected ``, so it does not stand between two
	// elements; `a=( ; )` is `` `;' unexpected ``, so it needs one in front of
	// it; and `a=( x; ; )` is `` `;' unexpected ``, so it may be written once.
	// zsh takes all four, which is the reading the other value records (#1162).
	d.SemicolonInAnArrayLiteral = syntax.OneSemicolonEndsTheArrayElements
	// A parenthesized element inside a literal is a literal of its own, which
	// is this shell's multi-dimensional array: `a=( (1 2) (3 4) )` leaves two
	// elements and `${a[1][0]}` is `3`. bash and dash refuse the paren and
	// zsh reads it as a glob qualifier, so the construct is this column's
	// alone (#3410).
	d.NestedArrayLiteral = true
	// And this shell has the brace spelling of a `case` header too, with the
	// two words **paired**: `case x { … }` and `case x in … esac` run, while
	// `case x { … esac` and `case x in … }` are both `` `case' unmatched ``.
	// zsh takes all four, which is the split the spelling records. The other
	// three rows that differ between the two are other flags showing through:
	// `case x {x)` needs the blank here because OpenBraceNeedsNoBlank is off,
	// `case x { x) echo hit }` needs the `;;` because CloseBraceAlwaysReserved
	// is, and `case esac { esac) … }` prints `hit` because the rule above
	// follows the header's position rather than the word `in` (#1928).
	d.CaseBraceBody = syntax.CaseBraceBodyPairsWithItsOpener
	// A loop's variable may be written with quoting or an escape in it, and
	// the quoting comes off before the word is read as a name: `for "i" in a
	// b` binds `i` here and is refused by the other four. `for 'i'`,
	// `for i""`, `for "i"x` and `for \i` too, so the escape travels with the
	// quotes. A name out of an *expansion* is refused here as everywhere,
	// which is why this is the quoting half alone (#1076).
	d.ForNameMayBeQuoted = true
	// And the same removal in front of a function definition's parentheses:
	// `'q'() { echo q; }` defines and calls `q` here, where this parser
	// refused the line at the `(`. The quoting is the whole of it and the
	// name is read *expanded* — `a\ b() { :; }` is `a b:
	// invalid function name`, naming the two words and not the backslash, so
	// the check the definition then meets is the one it already had. Measured
	// 2026-09-10: zsh and this shell take the quoted name where the three
	// bash columns refuse the word as written and dash refuses to parse it,
	// which is a two-against-four split and not the one-against-five a name
	// holding a space gives. See syntax.Dialect.FunctionNameIsAnyWord for the
	// six columns (#1561).
	d.FunctionNameIsAnyWord = true
	// And a word that is not a name at all parses, the complaint coming when
	// the loop is reached — so `ksh -n` accepts a script this used to refuse.
	// interp.Semantics.ForNameWhenTheLoopRuns is what happens then (#1110).
	d.ForNameCheckedWhenTheLoopRuns = true
	// The same stage for a function definition's name: `function _p_${w} { …
	// }` parses and the complaint — `_p_${w}: invalid function name`, naming
	// the word as it was written — comes when the definition is reached, and
	// stops the script. interp.Semantics.FunctionNameWhenTheDefinitionRuns is
	// what happens then (#1296).
	d.FunctionNameCheckedWhenTheDefinitionRuns = true
	// And the same stage for a name this shell keeps for itself. A function
	// may not be named after a *special* builtin here — `export() { :; }` is
	// `export: invalid function name` and the script stops at 1 — and the
	// set is this shell's own rather than POSIX's list: `times` is a preset
	// alias here rather than a builtin and is an ordinary name, while
	// `alias`, `enum`, `hash`, `login`, `newgrp`, `typeset` and `unalias`
	// are special and are refused. Regular builtins are not: `true`, `read`
	// and `cd` all define. `.` and `:` are special too and are left out,
	// because PunctuatedFunctionNameIsRefused already refuses them and says
	// so in this shell's own two wordings — a dot names a discipline
	// function here, which is a different complaint. Both spellings of a
	// definition reach the set, and the stage is what
	// separates this from dash — the `printf` in front of the definition
	// runs, a definition in a branch nothing takes is never refused, and one
	// inside a subshell ends the subshell alone. Measured 2026-09-15 on all
	// three routes; see syntax.Dialect.FunctionNamesRefused (#2932).
	// A `]]` standing where a condition **term** belongs is an ordinary
	// word here, so the closer is only a closer once the condition has
	// something to close over. Measured 2026-09-18: `[[ ]] ]]` is 0, the
	// two-character word being non-empty; `[[ ]] == x ]]` is 1, comparing it
	// with `x`; and `[[ ]]` alone is `` `[[' unmatched `` at the end of the
	// input, the condition never having closed. bash and zsh refuse the
	// token in every one of those. An **operand**'s position is a separate
	// question and this shell answers it the way they do — `[[ -n ]]` and
	// `[[ x == ]]` are `` `]]' unexpected `` here too (#2964).
	d.ConditionCloserIsAWordWhereATermBegins = true
	// A redirection written in front of a *parenthesized* command belongs to
	// it here — `>/dev/null ( echo hi )` and `>/dev/null (( 1 ))` both run —
	// and in front of nothing else: the brace group, the loops, the `if`,
	// the `case` and the `[[` are all refused. zsh takes one before every
	// compound it has. See syntax.RedirectionBeforeACompoundPolicy (#3560).
	d.RedirectionBeforeACompound = syntax.RedirectionMayPrecedeAParenthesizedCommand
	d.FunctionNamesRefused = map[string]bool{
		"alias": true, "break": true, "continue": true, "enum": true,
		"eval": true, "exec": true, "exit": true, "export": true,
		"hash": true, "login": true, "newgrp": true, "readonly": true,
		"return": true, "set": true, "shift": true, "trap": true,
		"typeset": true, "unalias": true, "unset": true,
	}
	// And a definition keeps the characters it was written with, because this
	// shell's `typeset -f` says them back rather than laying the tree out:
	// `f(){    echo     a   ;   }` lists with every one of those blanks, a
	// comment inside the body survives, and the listing ends with the `;`
	// that ended the statement. See syntax.FuncDecl.SourceText for the
	// measurement and Diagnostics.FunctionListingIsSourceText for the half
	// that writes it (#2610).
	d.FunctionDefinitionIsSourceText = true
	// A colon written before a trim is ignored here: `${v:#hel*}` is
	// `${v#hel*}` and comes to `lo`, where zsh reads the same six characters
	// as an element exclusion and bash refuses them as arithmetic. All four
	// trims, measured — `:#`, `:##`, `:%` and `:%%` — and nothing else: the
	// replacement, the case changes and a colon with a space after it stay
	// arithmetic errors, and `${v:2}` is still an offset.
	d.ParamColonBeforeTrimIsIgnored = true
	// A bare `{` inside an unquoted `${…}` opens a nesting level here, the
	// same as in zsh and unlike the three bash-family columns. Measured
	// 2026-09-10 with `unset u; printf "[%s]" ${u:-{a,q}.z}`: this shell
	// answers `[a.z][q.z]`, so the operand ran to `.z` and the group was
	// then expanded, where bash 5.3, bash 3.2 and dash answer the single
	// field `[{a,q.z}]`.
	d.BareBraceNestsInExpansion = true
	// And inside double quotes as well, in a *pattern* operand alone:
	// `s=x{y}z; echo "[${s#x{y}}]"` is `[z]` here and `[}z}]` in the four
	// other columns, while a word operand stops at the first `}` in all five.
	// See syntax.Dialect.BareBraceNestsInAQuotedPatternOperand (#4936).
	d.BareBraceNestsInAQuotedPatternOperand = true
	// A line continuation inside `${ }` is removed only once a name has
	// begun: `${x\⏎}` is the value and `${\⏎x}`, `${#\⏎x}`, `${1\⏎}` and
	// `${@\⏎}` are ``syntax error at line 1: `\' unexpected`` here, where the
	// other four read them all. See the flag for the rows.
	d.ParamContinuationNeedsAName = true
	// A line continuation written between a `$` and what it introduces stops
	// the `$` at a bare parameter and at a parenthesis outside quotes, and at
	// everything inside double quotes. Measured 2026-09-16 from script files
	// with `x=5` and `set -- a b`: `$\⏎x` is the text `$x` here where the
	// other four expand it, `$\⏎(echo hi)` is `` `(' unexpected `` because
	// the `$` stayed behind as text and a `(` cannot begin a word, and
	// `"$\⏎{x}"` and `"$\⏎1"` are `${x}` and `$1`. The two it does not stop
	// at outside quotes are the brace and `$'…'`: `$\⏎{x}` is 5 and
	// `$\⏎'a\tb'` decodes, both as in the rest of the panel. `$[…]` is not
	// a form this shell has, so nothing here is a measurement of it.
	//
	// One shape is measured and deliberately not modeled: outside quotes a
	// *pattern* character standing earlier in the same word takes the stop
	// away, so `[$\⏎x]`, `{$\⏎x`, `*$\⏎x` and `?$\⏎x` all expand here
	// while `a$\⏎x` and `!$\⏎x` do not. Reading it would make the lexer's
	// `$` depend on glob characters it has already passed, which is a
	// question about the *word* and not about the delimiter this field is
	// for. See #3523.
	d.ContinuationStopsADollarAt = syntax.DollarBareParameter | syntax.DollarParens
	d.ContinuationStopsADollarAtInDoubleQuotes = syntax.EveryDollarForm
	// A line continuation between either pair of an arithmetic expansion's
	// delimiters parts them here, so the construct is a command substitution
	// holding a subshell. Measured 2026-09-16 from script files: both
	// `echo "[$(\⏎( 1 + 2 ))]"` and `echo "[$(( 1 + 2 )\⏎)]"` say `1: not
	// found` and expand to nothing, where bash 5.3, bash 3.2 and dash read
	// both as arithmetic and answer 3.
	d.ContinuationPartsTheArithmeticOpener = true
	d.ContinuationPartsTheArithmeticCloser = true
	// And a continuation directly behind the `((` of an arithmetic *command*
	// opens nothing at all here: the two parentheses and the pair are
	// consumed and no command is produced, so `echo pre⏎((\⏎echo hi⏎echo b`
	// prints all three lines at status 0 and `false⏎((\⏎echo "rc=$?"` prints
	// `rc=1`. See the flag for the refusals that shape produces, each of
	// which is the text that followed being read on its own.
	d.ContinuationEndsTheArithmeticCommandOpener = true
	// The scan that looks for an arithmetic command's `))` is blind to
	// quoting here too: `((echo "a)b"))` and `((echo 'a)b'))` print `a)b` as
	// two groupings. One row of that measurement is left standing —
	// `((echo "(" ))` is `` `"' unmatched `` at 3 in this shell and two
	// groupings printing `(` here — because it is a fact about where that
	// shell resumes after giving the reading up rather than about the scan.
	// See the flag for the five rows.
	d.ArithCommandScanIgnoresQuoting = true
	// A sequence may end at its comma: `echo $(( 3, ))` writes 3. Measured
	// 2026-10-02 on 93u+ 2012-08-01 (#5145).
	d.ArithCommaMayEndTheExpression = true
	// And the same at the `$((` fallback, which is a second field because
	// the two scans were measured separately: `echo $(( '0)' + 1 ))` runs a
	// command named `0)` here where the bash columns refuse the expression
	// (#3530).
	d.ArithSubstScanIgnoresQuoting = true
	// The **else** branch of `c ? t : e` is read at the assignment level here,
	// where every other column in the panel reads it below one. Measured
	// 2026-09-27 on ksh93u+ 2012-08-01: `$(( 1 ? 2 : x = 3 ))` is 2 and
	// `$(( 0 ? 2 : x = 3 ))` is 3, against `attempted assignment to
	// non-variable` in bash 5.3.20 and 3.2.57, `lvalue required` in zsh 5.9.2
	// and an arithmetic syntax error in dash 0.5.12 and BusyBox ash 1.37.0.
	// The store in the branch nobody takes does not happen — `y` is still 9
	// after `y=9; : $(( 1 ? 2 : y = 3 ))` — so this is where the branch is
	// *read* and not a store made eagerly. The then branch is the core's
	// sequence level, which this column shares with the bash ones:
	// `$(( 1 ? 2 , 3 : 4 ))` is 3 (#4775, #4776).
	d.ArithConditionalElseLevel = syntax.ArithConditionalBranchAssignment
	// And a pattern character earlier in the word takes away the stop a
	// continuation behind a `$` puts on it: `echo [$\⏎x]` is `[5]` here,
	// which is the shape a reader is most likely to write (#3523).
	d.PatternCharacterUndoesTheContinuationStop = true
	// A `name=( … )` operand keeps the array reading through *quoting* of the
	// command word here: `'typeset' a=(x y)`, `\typeset a=(x y)` and
	// `type"set" a=(x y)` all set the array, where bash 5.3 refuses each as a
	// syntax error and zsh 5.9.2 reads a glob qualifier on the word `a=`.
	// Measured 2026-09-16 from script files. An *expansion* takes it away
	// here too — `cmd=typeset; $cmd a=(x y)` is `` `(' unexpected `` — which
	// is the line between this reading and the core's.
	d.DeclarationArrayFromTheCommandWord = syntax.DeclarationArrayFromAWrittenWord
	// And behind `command`, written the same way: `command typeset c=(a=1)`
	// declares where bash refuses it and zsh reads a glob qualifier.
	// Measured 2026-12-28 on 93u+ (#8054).
	d.DeclarationThroughCommand = true
	// A function body that is not compound may carry no redirection here:
	// `f() echo hi` runs and `f() >out`, `f() echo hi >out` and `f() x=1
	// >out` are all a syntax error at the operator. A braced body is not
	// this rule — `f() { :; } >out` is accepted.
	d.FuncBodyTakesNoRedirection = true
	// The `function` keyword's body is a brace group here and nothing else.
	// Measured 2026-09-11 over a file holding `function a`, the body and a
	// call: `echo B` is ``syntax error at line 2: `echo' unexpected``,
	// `(( 1 ))` is the same sentence at `((`, `( echo B )` at `(` and a `for`
	// loop at `for`, all at status 3, where `{ echo B; }` runs. The
	// parenthesized form is the rule above and is *wider* than this one, so
	// the two spellings need two flags.
	d.FunctionKeywordBodyMustBeBraceGroup = true

	// Words after the keyword's name are a list of name references: they are
	// read and discarded, so `function a b { … }` defines `a` alone and
	// leaves `b` not found. See
	// syntax.Dialect.FunctionKeywordReferenceList (#2014).
	d.FunctionKeywordReferenceList = true
	// `$"..."`, the locale-translatable string: with no catalog it is a
	// plain double-quoted string with the `$` stripped. Not core, because
	// dash and zsh keep the `$` as a literal.
	d.DollarDoubleQuote = true
	// ksh93 alone refuses an unrecognized ${...} operator while reading the
	// script; the other three wait until the expansion is reached.
	d.BadSubstitutionAtParseTime = true
	// Except right after a special, a positional or a subscripted name, which
	// is refused when reached. See Dialect.BadSubstitutionAfterAFixedNameIsDeferred.
	d.BadSubstitutionAfterAFixedNameIsDeferred = true
	// A `.` is a name character here, which is how `${.sh.version}` is
	// spelled and how a compound variable's member is addressed. One rule
	// covering both — see syntax.Dialect.DottedName for the probes (#2620).
	d.DottedName = true
	// `~(E)pat` and its family: a `(` after a `~` belongs to the word here,
	// which is what makes this shell's only spelling for a regular
	// expression writable. See syntax.Dialect.TildeGroup (#2621).
	d.TildeGroup = true
	// `${ cmd;}`, a command substitution that runs in the current shell
	// so that what it assigns survives. The space after the brace is the
	// whole of the grammar: `${x}` is a parameter and `${ x}` is not.
	d.CurrentShellSubstitution = true
	// And that body ends at a `}` which begins a *token*, in argument
	// position as well as command position, which is where this shell parts
	// from the other one that has the construct: `${ echo } ;}` is refused
	// here and hands `echo` a literal brace there. See
	// syntax.Dialect.BraceProgramBodyEnd for the seven rows (#2724).
	d.BraceProgramBodyEnd = syntax.BraceProgramBodyEndsAtATokenStart
	// And inside a `$( )` body a `}` that begins any word is a group's
	// closer, so with no group open it is `}' unexpected`: `echo $(echo })`
	// is refused where `echo }` and `` `echo }` `` print the brace. See
	// syntax.Dialect.CloseBraceStartingAWordIsReservedInACommandSubstitution
	// (#6960).
	d.CloseBraceStartingAWordIsReservedInACommandSubstitution = true
	// The read that finds where an unquoted `$( )` ends with its line takes
	// a `case` for one only by the words in front of it, so `echo $(if :;
	// then case x in x) echo y;; esac; fi)` closes the substitution at the
	// arm's `)` and is `;;' unexpected`, where `then :; case …` runs. See
	// syntax.Dialect.CaseInACommandSubstitutionIsReadByItsPosition (#7106).
	d.CaseInACommandSubstitutionIsReadByItsPosition = true
	// A `<( )` body goes with the read that holds it, where a `$( )` body
	// waits for the run: `echo pre; echo <(fi)` prints nothing, and a `<( )`
	// inside a `$( )` is read when that substitution runs, under the brace
	// rule above. See syntax.Dialect.ProcessSubstitutionBodyReadWithItsLine
	// (#7106).
	d.ProcessSubstitutionBodyReadWithItsLine = true
	// `${(list)}`, whose body is the parenthesized subshell and whose `}` has
	// to sit directly behind the matching `)`. Not the form above with a `(`
	// for an opener: `${(echo a); echo b;}` is refused while reading here and
	// the blank spelling of the same body runs both commands. See
	// syntax.Dialect.SubshellSubstitution for the six rows (#2615).
	d.SubshellSubstitution = true

	// A flag group written for another shell is refused when the word
	// expands here, where every other unreadable expansion is refused while
	// the line is read. Measured 2026-09-18 on ksh93u+ 2012-08-01, a script
	// file under `env -i PATH=/usr/bin:/bin LC_ALL=C` with standard input on
	// /dev/null, each body as `echo one; echo "[<body>]"; echo two`:
	// `${(f)x}`, `${(qq)x}` and `${(j:|:)x}` all write `one` first and then
	// refuse at 3, while `${%%%}`, `${~x}`, `${=x}` and `${+x}` refuse
	// before `one` runs. `if false; then echo "${(f)x}"; fi` writes nothing
	// and exits 0, where the same line with `${%%%}` in it is still refused
	// — which is what says the deferral reaches the *expansion* and not
	// merely the line. See syntax.Dialect.FlagGroupRefusedAtExpansion
	// (#3013).
	d.FlagGroupRefusedAtExpansion = true
	// `${((expr))}`, a second spelling for an arithmetic expansion — and not
	// the form above with a subshell inside it: `${((echo hi))}` is an
	// arithmetic syntax error here where a subshell body would have printed
	// `hi`, and one space, `${( (1+2) )}`, is what turns it back into a
	// command nobody has. See syntax.Dialect.BracedArithmeticExpansion (#2725).
	d.BracedArithmeticExpansion = true
	// A here-document inside parentheses that hold a program ends at the
	// closing one: `v=$(cat <<EOF` / `a` / `EOF)` is accepted and `v` is `a`.
	// dash and zsh read the body from the whole input instead, so the `)`
	// goes into it and the construct is never closed (#963).
	d.HeredocEndsAtClosingParen = true
	// And a here-document whose body is *not* inside the substitution is
	// refused rather than left empty: `echo $(cat <<EOF)` with the body on
	// the lines after it is a syntax error here where four of the five other
	// columns leave the substitution empty and run those lines as commands.
	// See syntax.Dialect.HeredocBodyMustBeInsideTheSubstitution for the panel
	// (#3361).
	d.HeredocBodyMustBeInsideTheSubstitution = true
	// And a `$( )` written in a here-document's *delimiter*, quoted or not.
	// `$((1))`, a backquote and `${v}` are all taken there. See
	// syntax.HeredocDelimiterSubstitution for the panel (#4691).
	d.HeredocDelimiterSubstitutions = syntax.HeredocDelimiterRefusesACommandSubstitution
	// And the process substitution is not refused but *read*: `cat <(cat
	// <<EOF)` with the body after it prints the body there, silently, which
	// is bash 5.3's answer without bash's warning. Measured 2026-09-20; see
	// syntax.Dialect.HeredocBodyFromAfterTheCommand (#3711).
	d.HeredocBodyFromAfterTheCommand = syntax.HeredocBodyAfterProcessSubstitution
	// And a body line that took a continuation is never the delimiter here,
	// however it joined — which is the core answer and is written out because
	// it is measured rather than inherited (#2430). The measured build also
	// declines to join at all when the text before the backslash is a
	// non-empty prefix of the delimiter, which is recorded in the corpus and
	// not modeled: it reads as an incremental matcher failing to back out
	// rather than as a rule, and it costs only the spelling of the body.
	d.HeredocDelimiterAcrossAContinuation = syntax.NoHeredocDelimiterAcrossAContinuation
	// And a body line that only starts the delimiter keeps its continuation.
	// Measured 2026-10-03; see the field.
	d.HeredocPrefixLineKeepsItsContinuation = true
	// And a delimiter's double-quoted expansion keeps its quotes. Measured
	// 2026-10-03; see the field.
	d.HeredocDelimiterKeepsAQuotedExpansion = true
	// And `f==(a b)` is the array `f=(a b)`. Measured 2026-10-03; see the
	// field.
	d.ArrayLiteralAfterRepeatedEquals = true
	// A `<<-` delimiter written with leading tabs has them stripped the way
	// the body lines do, so `EOF` ends a `<tab>EOF` document. zsh agrees;
	// bash and dash do not. See syntax.HeredocDelimiterTabs.
	d.StrippedHeredocDelimiter = syntax.HeredocDelimiterTabsAreStrippedToo
	// The measured ksh93 is 93u+ 2012, which has no `&>`. Later ksh93u+m
	// does, twelve years apart under the same name — which is the divergence
	// syntax.Dialect's own comment names as the reason its fields are called
	// after constructs rather than after shells. A dialect built for the
	// newer build sets this back to true; the panel measures the older one.
	d.AmpersandRedirect = false
	// And no `&>>` either: `( echo O; echo E >&2 ) &>> out` is a background
	// job and an emptied `out` there, measured 2026-10-01 (#5135).
	d.AmpersandAppendRedirect = false
	// `>;` writes to a temporary file beside the target and renames it over
	// the target only if the command succeeded. Measured 2026-09-14 on
	// ksh93u+ 2012-08-01, where it is unique in the panel: `echo new >; f`
	// replaces `f`, and `{ printf X; false; } >; f` leaves the old contents
	// alone at status 1. bash 5.3.15, zsh 5.9.2 and dash all refuse the text
	// at the `;`.
	//
	// This is where `echo <->` comes from: with `>;` in the grammar, that
	// text is `echo` with `<-` and a `>;` whose target is the next word, and
	// `echo <->; echo done` therefore runs nothing and reaches nothing after
	// it (#918).
	d.RenameOnSuccessRedirect = true
	d.TruncateOnSuccessRedirect = true
	// `<#((expr))` and `>#((expr))`, the file-position redirections — the
	// other half of what this shell alone does to a descriptor. Measured
	// 2026-09-16 on ksh93u+ 2012-08-01 (#3034).
	d.SeekRedirect = true
	// And an arithmetic command takes no redirection at all: `(( 1 ))
	// >/dev/null` is a syntax error naming the operator, where `[[ … ]]` in
	// the same place is read. Measured 2026-10-15 on ksh93u+ (#6528); see the
	// flag for the table.
	d.ArithCommandTakesNoRedirection = true
	d.RedirectionOnlyCommandNamesTheTokenAfterIt = true
	// A `case` arm's open list is numbered at its `case`, and an `elif` is
	// named by its `if` (#6681, #6682). See the two fields.
	d.UnclosedCaseArmIsNumberedAtItsCase = true
	d.ElifIsNamedByItsIf = true
	// `times` is a reserved word here, so `times foo` is a syntax error
	// rather than a builtin ignoring an argument — the one place in the panel
	// where which builtin a shell has changes what parses.
	d.TimesIsReserved = true
	// Floating point, which POSIX has not and these two do.
	d.ArithFloat = true
	// A `))` that arrives with a `[` still open is a syntax error:
	// `(( a[1 ))` is `)' unexpected.
	d.ArithUnbalancedBracketIsRefused = true
	// And a `}` inside a `$((` ends the construct there, with nothing in
	// it: `$(( exec {v}</dev/null; echo $v ) | cat)` is `)' unexpected, the
	// `)` being what comes after the brace (#6918).
	d.CloseBraceEndsADollarDoubleParen = true
	// An exponent letter with no digit behind it is the numeral's and says
	// nothing: `$(( 1.e ))` is 1 and `$(( 3e+ ))` is 3.
	d.ArithEmptyExponentIsConsumed = true
	// And C's hexadecimal spelling of one, which this shell alone reads:
	// `$(( 0x1p4 ))` is 16 and `$(( 0x1.8 ))` is 1.5, while `$(( 0x1e5 ))`
	// stays the integer 485 because `e` is a hexadecimal digit.
	d.ArithHexFloat = true
	// `name(args)` inside an expression is a call to a math function, and
	// this shell needs nothing registered for it: it ships sixty-one of them
	// built in, which is what mathfunc.go holds. Measured 2026-09-13 on
	// ksh93u+ 2012-08-01, `$(( sqrt(4) ))` is 2 and `$(( pow(2,10) ))` is
	// 1024, where a name it does not know is `nosuchmf(1) : unknown
	// function` — never a syntax complaint. The grammar and the table are
	// one change, because either alone answers worse than neither.
	d.ArithFunctionCall = true
	// A double quote inside an arithmetic expression is stepped over
	// wherever a token may begin. Measured 2026-09-10 on ksh93u+: with
	// `n=5`, `$(( "1" + 1 ))` is 2, `$(( "n" + 1 ))` is 6 and
	// `$(( 1 + "2" ))` is 3, while `$(( 1"0" ))` is an arithmetic syntax
	// error — the quote ends the number rather than vanishing from the
	// text, which is the line between this reading and bash's (#1223).
	d.ArithDoubleQuote = syntax.ArithDoubleQuoteSkipped
	// A quotation inside a subscript holds its brackets here too: measured
	// on ksh93u+ 2012-08-01, `typeset -A a; a[']']=5; (( r = a[']'] ))` is
	// 5, which is bash's answer and not zsh's. See
	// syntax.Dialect.ArithSubscriptQuoting (#3302).
	d.ArithSubscriptQuoting = true
	// `'c'` is the code of the character between the quotes, the way C
	// reads one, and this is the only shell in the panel with it: measured
	// 2026-09-10, `$(( '1' + 1 ))` is 50 and `$(( 'a' ))` is 97 where the
	// other five answer with a diagnostic. Nothing about the double quote
	// predicts it — three of the four shells that read through one refuse
	// this (#1223).
	d.ArithCharacterConstant = true
	// Its escapes are this shell's own, and `\C` spans differently from zsh's:
	// one argument, no dash in the spelling, and `\M-` a complete escape that
	// takes none. Measured 2026-09-26 on ksh93u+ 2012-08-01: `$(( '\Ca' ))`
	// and `$(( '\CA' ))` are 1, `$(( '\C-' ))` is 109, and `$(( '\C-a' ))`,
	// `$(( '\M-x' ))` and `$(( '\Mx' ))` are each an arithmetic syntax error
	// — the escape ends before the quote does, leaving a character where an
	// operator belongs. See interp.DollarSingleCaretMetaFoldedWithNoDash, the
	// same table seen from the decoding end.
	d.ArithCharacterEscapes = syntax.ArithCharacterEscapesFoldedCaret
	// Extended patterns wherever a pattern may stand.
	d.ExtendedPattern = true
	// And inside `[[ ]]`, which is the only place bash reads them.
	d.ExtendedPatternInCondition = true
	// And a repetition count written in braces in front of a group, which is
	// this shell's alone: `{2,3}(a)` matches `a` two or three times. See
	// syntax.Dialect.CountedPatternGroup (#4931).
	d.CountedPatternGroup = true
	// And a balanced `( … )` run standing immediately behind a pattern group
	// stays in the word, where it ends the word in bash and dash alike:
	// `echo A@(a)(b)B` writes `A@(a)(b)B` here and is
	// ``syntax error near unexpected token `('`` there. See
	// syntax.Dialect.ParenRunAfterPatternGroupIsText, which carries the rows
	// and the two that bound it (#4972).
	d.ParenRunAfterPatternGroupIsText = true
	// And an expansion whose operand has begun and then ran out of input ends
	// at the end of the input and runs, where bash, zsh and dash all refuse
	// the script: `s=abc; echo "${s#x"` writes `abc` here and is a refusal
	// there. See syntax.Dialect.UnterminatedExpansionOperandIsAValue, which
	// carries the eleven rows and the two controls (#4973). On a command
	// string only — `-c` and `eval` — because a script file and standard input
	// refuse the same text with `` `{' unmatched `` (#5717).
	d.UnterminatedExpansionOperandIsAValue = syntax.RouteFromCommandString
	// And a `|` standing outside every group is an alternation of the whole
	// pattern, **however it arrived** — which is a different reading from
	// the one zsh has, not a wider setting of the same one (#2528).
	//
	// Measured 2026-09-13, ksh93u+ 2012-08-01, `env -i PATH=/usr/bin:/bin`
	// over a script file, `v=abc` and `L='a|ab'`. `${v#a|ab}` and `${v#$L}`
	// both answer `bc`, so provenance is not asked; `w='a|b'; ${w#a|b}`
	// answers `|b`, the value declining to match its own text, which is what
	// says the bar is syntax here rather than one more character.
	//
	// It does not reach the filesystem, and that is measured against a
	// control rather than assumed: in a directory holding `aa` and `ab`,
	// `S='a*'` and `B='a?'` each expand to two fields while `P='aa|b'` stays
	// one, so it is the bar that stops at pathname expansion and not the
	// value failing to be a pattern. `[[ ab == $L ]]` is also `n`.
	d.PatternTopLevelAlternation = syntax.TopLevelAlternationWhereverWritten
	// A **bare** group is not one of them, and in an expansion's pattern
	// operand it is refused while reading: `${v#(a)}` is `syntax error at
	// line 1: ` + "`" + `(' unexpected` here and takes the script with it, where
	// `${v#@(a)}` — this shell's own spelling of a group — is read (#1430).
	d.GroupOpeningAPatternOperandIsRefused = true
	// `[[ -v name ]]`. Measured on ksh93u+, which has the operator and reads
	// fewer kinds of name through it than the other two; see
	// interp.Semantics.ParameterIsSetSeesPositionals.
	d.ParameterIsSetTest = true
	d.NameReferenceTest = true
	// A bare `|` in a `=~` operand belongs to the regular expression.
	d.RegexTakesAlternation = true
	// And a `)` that closes nothing stays inside the operand here, where bash
	// and zsh end the word on it and refuse the condition. Measured 2026-09-23:
	// `[[ x =~ ) ]]` and `[[ x =~ a) ]]` both run and print the line after them
	// in this shell alone. See syntax.Dialect.RegexKeepsAnUnbalancedCloser.
	d.RegexKeepsAnUnbalancedCloser = true
	// `cmd |&` is this shell's coprocess: an operator that terminates a
	// command, not the pipe carrying both streams that bash and zsh spell
	// the same way. PipeBothStreams stays off, which is what keeps the two
	// readings from ever both applying — see syntax.Dialect.
	d.CoprocPipeOperator = true
	// `time -p`, the POSIX report format, which bash also reads and zsh
	// does not.
	d.TimePosixFlag = true
	// The end of a *command string* closes a quote here: `ksh -c 'echo "abc'`
	// prints abc, and so does `eval "echo \"abc"`. The old backquote form
	// behaves the same way and the substitutions do not.
	//
	// The command string and nothing else. A script file, a file read by
	// `.`, and a program on standard input are all refused — ``syntax error
	// at line N: `"' unmatched`` — which is what the other five shells say
	// on every route including this one. Answering the whole shell yes let a
	// truncated script run under our ksh with status 0 and no diagnostic
	// (#1424).
	d.CloseQuotesAtEOF = syntax.RouteFromCommandString
	// And the older substitution's body is a command string for that
	// purpose, whatever route the script came by: `echo `echo "abc`` from a
	// file prints abc here. See syntax.Dialect.BackquotedBodyIsACommandString
	// (#5717).
	d.BackquotedBodyIsACommandString = true
	// `exec {a[1]}>&-`: the name inside the braces may be a subscripted one.
	// Measured — this shell closes the descriptor the element holds, as bash
	// does and zsh does not.
	d.FdVariableSubscript = true
	// And any brace word there, refused at run time when it is not a name:
	// `echo {a-b}</dev/null` is `a-b: invalid variable name` (#6522). See
	// syntax.Dialect.FdVariableAnyBraceWord.
	d.FdVariableAnyBraceWord = true
	return d
}

// Semantics is what ksh93 means where the shells conflict.
//
//nolint:funlen // data table: one entry per measured fact, so the length is the table's
func Semantics() interp.Semantics {
	s := interp.PosixSemantics()
	// `unset PS4` does not take the trace prefix away here: `+ ` comes
	// back. Measured 2026-10-04 on 93u+; see the field.
	s.UnsetPS4TracesNoPrefix = interp.No
	// The command that named a `>(cmd)` does not wait for its body, which is
	// bash's answer and not zsh's — measured as an ordering, `AFTER[PIPE]`
	// against zsh's `[PIPE]AFTER` (#2197).
	// A command word beginning with `%` is an ordinary command name here,
	// looked up and not found: measured 2026-09-29, `%prep` is `%prep: not
	// found` at 127, where bash and zsh run `fg` on it. See
	// interp.Semantics.JobSpecCommandWord.
	s.JobSpecCommandWord = interp.JobSpecCommandWordIsNotOne
	// See Semantics.UnterminatedHeredocLoneBackslash (#6286).
	s.UnterminatedHeredocLoneBackslash = interp.LoneBackslashDropped

	s.WritingSubstitutionIsWaitedForAtTheCommand = interp.No
	// `<>` onto a process substitution this command made: `<> <(…)` opens the path and is refused, as in bash; `<> >(…)` does not parse (#5514).
	s.ReadWriteRedirectionTakesTheSubstitutionsEnd = interp.No
	// And `<>` with no number in front of it is standard output: `echo hi
	// <>f` writes into `f`, measured 2026-10-31 (#7178). See
	// interp.Semantics.BareReadWriteRedirectionIsStandardOutput.
	s.BareReadWriteRedirectionIsStandardOutput = interp.Yes
	// And it names the path under /dev/fd wherever it runs, which is bash's
	// answer again: measured 2026-09-21, `echo <(true)` is `/dev/fd/3` in
	// the pinned Linux image, where /proc/self/fd exists and zsh prefers it
	// (#3986).
	s.SubstitutionPathPrefersProcSelfFd = interp.No
	// A builtin's write into a pipe nobody is reading, with SIGPIPE
	// disarmed, leaves the command at status 0 here -- silently, where the
	// same shell reports 1 just as silently for `echo hi >&-`. The two errnos
	// are one answer in five of the panel, and this shell and zsh split them
	// in opposite directions (#770).
	s.BrokenPipeWriteErrorFailsTheCommand = interp.No
	// And a closed descriptor fails only the three builtins whose output is
	// the point of running them: `echo`, `print` and `printf` are 1, and
	// `pwd`, `export`, `readonly` and every other listing are 0 in silence.
	// Measured 2026-10-03; see Semantics.BuiltinWriteErrorFailsOnlyThese.
	s.BuiltinWriteErrorFailsOnlyThese = "echo print printf"
	// But past `ulimit -f` or onto a full disk, the others end the shell:
	// `typeset -p x > f` says `ksh: write to 1 failed [File too large]` and
	// the shell exits 1. Measured 2026-12-25; see
	// Semantics.UnlistedBuiltinWriteFailureIsAFatalError (#7230).
	s.UnlistedBuiltinWriteFailureIsAFatalError = interp.Yes
	// An unquoted list is its elements taken one at a time, never their
	// join: `IFS=:; set -- "x:" y; printf "[%s]" $@` is `[x][y]` here and
	// `[x][][y]` in bash, which joins to `x::y` first.
	s.UnquotedListJoinsOnIFS = interp.No
	// The boundary between two elements is a field break the split cannot
	// see past, so a separator written beside it writes a field of its own.
	// Measured 2026-09-26 on ksh93u+ 2012-08-01: `IFS=:; set -- b ':';
	// w x$@y` is `[xb] [] [y]` here against `[xb] [y]` in dash and BusyBox
	// ash.
	s.UnquotedListBoundaryIsIFSWhitespace = interp.No
	// And the last element of an unquoted list leaves a field behind when it
	// produced none, which is this column alone: `IFS=:; set -- 2 ''; w $@`
	// is `[2] []` here and `[2]` in dash, and `set -- '' ''` is one field
	// here where bash reaches the same answer through its join. See
	// Semantics.TrailingElementWithNoFieldLeavesOne for the grid.
	s.TrailingElementWithNoFieldLeavesOne = interp.Yes
	// And a quoted empty word written behind a separator in the word a `-`
	// or `+` substitutes is not a field here: `set -- a b; v=x; printf
	// "[%s]" ${v:+"$@" ""}` is `[a][b]`, where bash 5.3.20, dash and BusyBox
	// ash all write a third, empty one. See
	// interp.Semantics.EmptyQuotesAfterASeparatorAreAField.
	s.EmptyQuotesAfterASeparatorAreAField = interp.No
	// `${1:=abc}` is `${1:=abc}: bad substitution` — the whole expansion
	// refused, exactly as `${@:=abc}` is, so the positional is not a name
	// an assignment through an expansion may reach (#1541).
	s.AssignThroughExpansionMayNameAPositional = interp.No
	// The one shell with `=~` that takes an empty right operand: `[[ abc =~
	// "" ]]` reports a match and exits 0, where bash and zsh both refuse it
	// as an empty subexpression. It is not that a regex which will not
	// compile is quietly a non-match here — `[[ "a[" =~ [ ]]` is status 1
	// and no match, so an unbalanced bracket does fail — the empty pattern
	// simply is not one of the failures (#2043).
	s.EmptyRegexOperandIsAnError = interp.No
	// The one shell whose `=~` reaches its **own** regular expression
	// library rather than the C library's, which is visible on one escape:
	// `\d` is a digit class there and the letter `d` in bash 5.3.20, zsh
	// 5.9.2 and BusyBox ash 1.38.0. Measured 2026-09-27 as a pair, since a
	// class reading and a literal reading agree on half of all subjects —
	// `[[ za1b =~ za\db ]]` is a match here and not there, and
	// `[[ zadb =~ za\db ]]` the other way round, with
	// `[[ za1b =~ za[0-9]b ]]` as the control that says every column reaches
	// an engine at all (#4932).
	s.RegexDigitClassEscape = interp.Yes
	// And the wider fact that one is the narrow case of: a written backslash
	// in a `=~` operand belongs to this shell's own regular expression
	// library rather than coming off during quote removal, so `za\wb` is a
	// class here where it is the letter `w` in the other three columns and
	// `a\.b` is a literal dot rather than a live one. See
	// syntax — interp.Semantics.RegexKeepsAWrittenBackslash (#4976).
	s.RegexKeepsAWrittenBackslash = interp.Yes
	// And a backslash written inside **double quotes** is a character of its
	// own here rather than a quote: `[[ 'za\db' =~ "za\db" ]]` is the only
	// one of the three subjects that matches. What stands behind it keeps
	// its regex meaning, so `"a\+b"` is one or more backslashes. See
	// interp.Semantics.RegexDoubleQuotedBackslashStands (#4977).
	s.RegexDoubleQuotedBackslashStands = interp.Yes
	// A failed `=~` leaves the record of the last match alone here, and a
	// group that took no part is left out of it entirely, so the groups
	// after it move down a place: `[[ abcd =~ (b)(z)?(c) ]]` is three
	// elements here and four in bash (#2916). Both measured 2026-09-18.
	s.RegexMatchSurvivesAFailedMatch = interp.Yes
	s.RegexMatchOmitsGroupsThatDidNotMatch = interp.Yes
	// And a successful *pattern* match writes that same record, with nothing
	// in the pattern having asked: `[[ abcd == a*d ]]` leaves `abcd` and
	// `v=hello; ${v#he}` leaves `he`. Measured 2026-09-19 on 93u+
	// 2012-08-01; see interp/patternrecord.go for the whole set and for what
	// is outside it.
	s.PatternMatchWritesTheMatchRecord = interp.Yes
	// An associative array's subscript is a quoting context here, as it is
	// in bash: `m["k"]=W` stores under `k`.
	s.SubscriptIsAQuotingContext = interp.Yes
	// An indexed subscript keeps its quoting for the arithmetic: `${a['2']}` is `z`: the quoting comes off first (#5562).
	s.IndexedSubscriptKeepsItsQuoting = interp.No
	// bash's answer on the other join, against its own on the one above:
	// `IFS=-; a=(x y z); v=${a[@]}` is `x y z` here where zsh gives
	// `x-y-z`. The two axes partition the panel differently, which is why
	// neither can stand in for the other.
	s.UnsplitAtListJoinsOnIFS = interp.No
	// And the separator a join uses is the first **byte** of `IFS` here, not
	// its first character — this shell alone, and at odds with its own
	// multibyte reading everywhere else. Measured 2026-09-22 under
	// `LC_ALL=en_US.UTF-8` with `IFS` assigned after the locale,
	// `set -- a b c; printf '%s' "$*"` is `61 c3 62 c3 63` in 93u+
	// 2012-08-01, half of the two-byte separator between each pair of words,
	// where bash 5.3.20 and zsh 5.9.2 write both its bytes.
	s.JoinTakesTheFirstCharacterOfIFS = interp.No
	// ksh93u+ prints `e1: a:b:c` for `${e1?$*}` under `IFS=:`.
	s.DiagnosticWordIsFields = interp.No
	s.CommandNotFoundStatusIsNotFound = interp.No
	// The one shell in the panel that does what POSIX asks of `command -v`
	// for a pathname operand: `command -v ./bb/tool` is the working directory
	// with the operand stuck on the end. Measured 2026-09-14 against 93u+ —
	// the `./` survives in the middle, `cd /` gives `//./bin/ls`, and
	// `command -v /bin/./ls` comes back untouched, so the rule is a prefix
	// join and never a cleaning. `whence -p` and `whence -a` answer the same
	// way, which is why the shaping is in one place (#2931).
	//
	// Written out rather than left to PosixSemantics, which already holds
	// Yes: this is the column the axis was measured on, and a reader looking
	// for the measurement should find it beside the shell that makes it.
	s.APathnameOperandIsReportedAbsolute = interp.Yes
	s.SetFTurnsOffGlobbing = interp.Yes
	// Neither editing mode is selected on its own, interactive or not.
	// Measured 2026-09-11 in a session at a real terminal: `set -o` reports
	// `emacs off` and `vi off` there, with `viraw on` beside them.
	s.InteractiveSelectsEmacs = interp.No
	// The end of the input at a prompt without a terminal ends the line the
	// prompt was drawn on. See Semantics.PromptEndOfInputEndsTheLine (#6330).
	s.PromptEndOfInputEndsTheLine = true
	// And an unterminated last line has the continuation prompt drawn. See
	// Semantics.PromptAgainForAnUnterminatedLine (#6331).
	s.PromptAgainForAnUnterminatedLine = interp.ContinuationPromptForAnUnterminatedLine
	// And a backslash the input ends on is a word, not a continuation. See
	// Semantics.PromptBackslashTheInputEndsOnIsLiteral (#6337).
	s.PromptBackslashTheInputEndsOnIsLiteral = true
	// And `-B` is this shell's `braceexpand` too — measured 2026-09-11,
	// `set +B; echo {a,b}` writes `{a,b}` and `$-` loses the letter (#1856).
	s.SetBTurnsOffBraceExpansion = interp.Yes
	// `set -t`, and the letter is the whole of it here: this shell has no
	// long name for the option at all, so `set -o onecmd` is `bad option(s)`
	// where the letter is taken. Measured on a script file, on standard input
	// and at the invocation.
	s.SetHasTheTLetter = interp.Yes
	// `set -r`, and the restricted mode behind it — which is this shell's own
	// and not bash's under another name. Measured 2026-09-22 on ksh93u+
	// 2012-08-01 from a script file with a scratch HOME, one spelling at a
	// time: the refusals are one word, `restricted`, where bash writes a
	// sentence apiece; three of them end the script where none of bash's does;
	// the frozen names are PATH, SHELL, ENV and FPATH against bash's PATH,
	// SHELL, ENV, BASH_ENV and HISTFILE; and `set +r` hands the whole mode
	// back where bash refuses the word. See
	// Semantics.SetHasTheRestrictedLetter, which is one question about the
	// letter and the mode together, and #4205.
	s.SetHasTheRestrictedLetter = interp.Yes
	// And the mode is a switch rather than a door that locks: `set -r; set +r`
	// is silent at 0, `$-` loses the letter, and `cd /`, `PATH=/bin` and
	// `/bin/echo hi` are each taken again. The **long** spelling is refused all
	// the same — `set +o restricted` is `set: restricted: restricted` and ends
	// the script — so the two doors are not one.
	s.RestrictedModeIsLeftByTheLetter = interp.Yes
	// And the frozen names are not readonly names here, which a script can see
	// two ways: the refusal is `PATH: restricted` rather than `PATH: is read
	// only`, and `readonly -p` in the mode lists nothing at all where bash
	// lists `declare -r ENV`.
	s.RestrictedFreezeIsAReadonly = interp.No
	// A local of a frozen name with a value is refused here as in zsh —
	// `function f { typeset PATH=x; }; f` is `f: line 2: PATH: restricted`
	// and f ends at 1 — but one with no value is taken: `function g {
	// typeset PATH; }; g` and `export PATH` are both silent at 0. Measured
	// 2026-10-02 from a script file (#5485). Which attribute letters ksh93
	// refuses on these names is #5506.
	s.RestrictedFreezeRefusesAValuelessDeclaration = interp.No
	// But a letter that would change the frozen name is refused: `readonly
	// PATH`, `typeset +x PATH` and `typeset -x ENV` are, `export PATH` and
	// `typeset +x ENV` are not. Measured 2026-10-02 (#5506); the grid is in
	// Runner.restrictedLetterChangesTheName.
	s.RestrictedFreezeRefusesALetterThatChangesTheName = interp.Yes
	// And `echo a > >(cat)` is refused in the mode, at 1, as bash refuses it.
	s.RestrictedRedirectTakesAProcessSubstitution = interp.No
	// A refused declaration ends the script at 1, whatever the operands after
	// it: `typeset PATH=/x`, `readonly PATH` and `export PATH=/x HOME` all exit
	// 1. Measured 2026-10-02 (#5515).
	s.RestrictedRefusalEndsWithTheBuiltinsStatus = interp.No
	// And three of the refusals end the script: `.`, `exec` and `command -p`.
	// The other five report 1 and carry on, which is measured rather than
	// assumed — see Semantics.RestrictedBuiltinRefusalIsFatal, where the table
	// also says why this is not the special-builtin rule wearing a hat.
	s.RestrictedBuiltinRefusalIsFatal = interp.Yes
	// `. ./x` is refused, and `command -p` ends the script with the other
	// two. See Semantics.RestrictedDotRefusesAPath, measured 2026-10-02.
	s.RestrictedDotRefusesAPath = interp.Yes
	s.RestrictedCommandOptionRefusalIsFatal = interp.Yes
	// And it reaches the command string too, which bash's does not: a two-line
	// `-c` string that turns the option on writes nothing after it.
	s.OneCommandStopsACommandString = interp.Yes
	// unanswered CommandTrackingStartsOn: the letters spell it here too, and
	// this shell could not answer with a constant even where they did not.
	// Its startup letters are `hB` for a script and `imBE` at a prompt — the
	// `h` is gone — and `set -o` follows, reporting `trackall on` for the
	// script and off at a terminal, measured 2026-09-12. A default written
	// down once would be wrong for one of those two, which is why
	// Runner.commandTracking derives it from the letters and never reaches
	// this axis in this dialect.

	// `-c` and `-s` together: `-s` names the operands here, so `sh -sc CMD
	// name a` keeps the shell in `$0` and makes both operands parameters.
	// bash and dash let the command string name them instead.
	s.StdinOptionNamesTheOperands = interp.Yes
	// And the sign of the `c` is not decoration here: `sh +c CMD name a`
	// keeps CMD in `$0` and makes both operands parameters, where the other
	// three read `+c` as `-c` and name `$0` from the first operand. All four
	// run the command string either way.
	s.PlusSignedCommandStringIsDollarZero = true
	// Measured from a script file, where `echo $-` reports `hB`. The
	// letters describing the route come from Runner.Route.
	s.DefaultOptionLetters = "hB"
	// And `imBE` for `-i script.sh`, which is why this axis replaces rather
	// than appends: the `h` is *gone*. Measured 2026-09-05 — `set -o`
	// reports `trackall on` for a script and off when interactive, which is
	// that letter, while `rc on` appears only when interactive, which is the
	// `E`.
	//
	// The `m` in that row is not written here and must not be: it is a
	// monitor that is really on — `set -o` says `monitor on` under `-i
	// script.sh` in this shell and off in the other two — so the letter has
	// to come from the runner or not at all. That this shell turns job
	// control on there and the front end does not is measured, recorded in
	// docs/spec/invocation.md, and a separate question.
	s.InteractiveOptionLetters = "B"
	// ksh93 has a history expander and starts with it **off**, at a prompt as
	// well as in a script — the one shell in the panel that does, and the
	// reason the second half of this is an axis rather than a constant.
	// Measured 2026-09-15 through a pseudo-terminal with a two-row prompt:
	// `echo !!` at a fresh prompt prints the two characters, `set -H` is
	// taken silently, and `echo !!` after it expands and echoes the expanded
	// line. So the letter is not in InteractiveOptionLetters above either.
	s.HistoryExpansion = interp.Yes
	// And a `^` where a range's **end** is written stays ordinary text here
	// rather than naming word one: measured 2026-09-18 at the same prompt
	// over `echo a b c d e`, `!!:1-^` is `a b c d^` — the range `1-` and
	// then a character nothing read — where bash and zsh both answer `a`.
	// See Semantics.HistoryFirstWordEndsARange.
	s.HistoryFirstWordEndsARange = interp.No
	// `set -k` and `set -o keyword`, and this is the column that leaves a
	// declaration's own operand where it stands: measured 2026-09-16, `set
	// -k; export E1=e1` exports `E1` here where bash lists and exports
	// nothing. ksh93 also decides the option at *parse* time, which
	// keywordassign.go records rather than models.
	s.KeywordAssignments = interp.Yes
	s.KeywordPromotesADeclarationsOperand = interp.No
	// A declaration utility is recognized from the command word as it was
	// written, quoting and all — `\typeset v=$b`, `'typeset' v=$b`,
	// `"typeset" v=$b` and `typese't' v=$b` all keep the value whole — but
	// not from a word an expansion produced: `cmd=typeset; $cmd v=$b` and
	// `e=; $e typeset v=$b` split it. Measured 2026-09-16 on ksh93u+
	// 2012-08-01 with `b='x y'`, for typeset, export and readonly. See #3340.
	s.DeclarationCommandWord = interp.DeclarationByWrittenWord
	// `command typeset v=$b` keeps the value whole, and so do `\command
	// typeset v=$b` and `command command typeset v=$b`. `command -p typeset
	// v=$b` splits it, which the reading above accounts for: the flag is not
	// the prefix as written. Measured the same day. See #3341.
	s.CommandPrefixKeepsADeclaration = interp.Yes
	s.HistoryExpansionAtAPrompt = interp.No
	// Login-ness written out, in both spellings. Measured 2026-09-05 with a
	// scratch home directory: `ksh -l -c cmd` and `ksh --login -c cmd` each
	// read `~/.profile`, which is the file the POSIX preset already names.
	// The interactive file stays `$ENV` and the escape hatches stay empty —
	// this shell has none, so a startup file that breaks it is escaped by
	// moving the file, which is measured and is what it does.
	s.StartupFileOptions = interp.StartupFileOptions{Login: "-l --login"}
	// And Semantics.SystemStartupFiles stays at the POSIX preset's
	// `/etc/profile`, measured for this shell too: with a dashed argv[0] and
	// a command string, `~/.profile` reports `path_helper`'s `${PATH%%:*}`
	// rather than the inherited one, so the system file ran in front of it.
	// The panel's odd one out: this shell names its version on standard
	// error and exits 2 for having been asked. Measured 2026-09-11.
	s.VersionOption = interp.VersionOption{
		Spellings:       "--version",
		Text:            versionLine,
		ToStandardError: true,
		Status:          2,
	}
	// `ksh -c 'echo $-'` reports `chsB` — both route letters, where bash
	// shows `c` alone and dash and zsh show neither. Read down its rows and
	// ksh93's rule for `s` is "no script file was named" where the other
	// three's is "the program came from standard input"; this is the one
	// invocation where those two differ.
	// `+i` takes the prompt back. Measured 2026-09-16 on ksh93u+ 2012-08-01
	// with the program on a pipe: `ksh -i +i -c 'echo $-'` and `ksh +i -c
	// 'echo $-'` both report `chsB`, where `ksh -i -c` reports `icmsBE`.
	s.PlusSignedInteractiveLetterStillPrompts = interp.No
	s.CommandStringShowsCInDollarDash = interp.Yes
	s.LoginShowsLInDollarDash = interp.Yes
	s.CommandStringShowsSInDollarDash = interp.Yes
	// And the order: `i` and `c` lead, the rest of the lowercase letters are
	// sorted, then the uppercase ones, and `l` comes last of all. Measured
	// 2026-09-12, the interactive rows through a pseudo-terminal with a
	// scratch home directory:
	//
	//	set -f; set -u; set -e   cefhsuB
	//	set -C                   chsBC
	//	set -a                   cahsB
	//	-l -c                    chsBl
	//	-i -c                    icmsBE
	//	-il -c                   icmsBEl
	//	-i -Cc                   icmsBCE
	//
	// Two of those are why this is not simply "sorted, capitals last": `i`
	// stands in front of a `c` it sorts after, and `l` stands behind
	// capitals it sorts before. Both are stable across runs and both differ
	// from every other member of the panel.
	// `r` sits between `i` and `c`, measured three ways because the two
	// invocation letters cannot be had together: `set -r` in a script is
	// `rhB`, `ksh -c 'set -r; …'` is `rchsB` and `ksh -i` with `set -r` is
	// `irmsBE` (#4205).
	s.DollarDashLetterOrder = "ircaefhkmnstuvxBCEHTl"
	s.ArithIntegerOperatorRefusesFloat = interp.Yes
	// And a compound assignment hands back what the target's type made of the
	// number rather than the number: `typeset -i n=1` makes `$(( n += 0.5 ))`
	// 1 here, where zsh answers 1.5 and leaves `n` at 1 just the same.
	// Measured 2026-09-26 on ksh93u+ 2012-08-01, with `$(( n = n + 0.5 ))` —
	// 1 in both columns — as the control that says the split is the compound
	// operator's and not the store's (#4606).
	s.CompoundArithAssignmentConvertsItsValue = interp.Yes
	// And a declaration that changes a float name's *letter* re-reads the
	// rendering the name is holding, where one that changes only its
	// *precision* keeps the number. Measured 2026-09-26 with
	// `x=3.14159265358979`: `typeset -F1 f=$x; typeset -E10 f` reads `3.1`
	// here and `typeset -E3 f=$x; typeset -F17 f` reads `3.14000000000000000`,
	// against `typeset -F1 f=$x; typeset -F17 f`, which keeps every digit. The
	// control beside them is `typeset -E3 f=$x; print $(( f ))`, which is
	// still 3.14159265358979 — so this is the letter and not a rounding on
	// assignment (#4486).
	s.FloatLetterChangeRereadsTheRendering = interp.Yes
	// A numeral a double cannot hold is lost rather than saturated:
	// `$((1e400))` is `-0` here where the same value *computed*,
	// `$((1e300*1e300))`, is `inf`. The zero is the negative one and the
	// unary minus applies to it, so `$((-1e400))` is `0`.
	s.ArithFloatOverflowIsZero = interp.Yes
	// An expression reading a missing key adds it, empty: `: $(( m[x] ))` leaves `x` in `${!m[@]}`.
	s.ArithKeyReadCreatesTheElement = interp.Yes
	// See interp.Semantics.ArithStoreIntoAFrozenTableIsTaken (#6826).
	s.ArithStoreIntoAFrozenTableIsTaken = interp.No
	// Every writer the freeze refuses under a table's key leaves the key
	// behind, declared and holding nothing: `typeset -A a; readonly a; let
	// 'a[k]=5'` lists `typeset -r -A a=([k]=)`. See
	// interp.Semantics.RefusedTableStoreKeepsTheKey (#6847).
	s.RefusedTableStoreKeepsTheKey = interp.Yes
	// `=` and `?` reach a table's element as a place, so a missing key is
	// made, declared and holding nothing, before the test: `typeset -A a;
	// : ${a[k]=x}` lists `typeset -A a=([k]=)` and assigns nothing, and
	// `${a[k]?m}` is quiet. See
	// interp.Semantics.AssignOrErrorOperatorDeclaresTheKey (#7187).
	s.AssignOrErrorOperatorDeclaresTheKey = interp.Yes
	// And on an indexed array's missing element they leave a counted slot:
	// `a=(p q); : ${a[3]=x}` counts 3 and lists `([0]=p [1]=q)`. See
	// interp.Semantics.AssignOrErrorOperatorLeavesACountedSlot (#7208).
	s.AssignOrErrorOperatorLeavesACountedSlot = interp.Yes
	// `typeset -A m=([x]=p [y]=q [z]=r); echo "${m[@]: -1}"` is `q r`. See
	// interp.Semantics.NegativeTableSliceOffsetIsItsMagnitude (#7839).
	s.NegativeTableSliceOffsetIsItsMagnitude = interp.Yes
	// `${x[@]:1}` over a table of one key is empty. See
	// interp.Semantics.TableSliceCountsFromOne (#7982).
	s.TableSliceCountsFromOne = interp.No
	// Not the expression's refusal alone, so not this question: the trace is
	// the key above for a table, and for an indexed array a count no
	// subscript lists (#7186). See
	// interp.Semantics.ArithStoreRefusedByAFreezeSetsTheArray.
	s.ArithStoreRefusedByAFreezeSetsTheArray = interp.No
	// An element literal is stored through the freeze — `b=(x y); readonly
	// b; b[1]=(p)` is `(x (p) )` at 0 — everywhere but directly under a
	// table's missing key. See
	// interp.Semantics.FrozenContainerTakesAnElementLiteral (#6833).
	s.FrozenContainerTakesAnElementLiteral = interp.Yes
	// See interp.Semantics.ArithSubscriptDollarSingleIsDecoded (#6773).
	s.ArithSubscriptDollarSingleIsDecoded = interp.No
	// A negative exponent is a float answer here, not a refusal: `2**-1`
	// is 0.5.
	s.ArithNegativeExponentIsError = interp.No
	s.ArrayScalarIsTheWholeArray = interp.No
	// And the one element a plain `$m` on a keyed table gives is the one
	// keyed `0`, which is nothing at all where no such key was written.
	s.KeyedTableScalarIsTheFirstValue = interp.No
	s.ArrayNameWithoutSubscriptIsTheList = interp.No
	// No, with nothing here to ask otherwise — no `${^spec}` flag and no
	// `RC_EXPAND_PARAM`. Measured 2026-09-25 on ksh93u+ 2012-08-01,
	// `v='p q'; x${v}y` is the two words `xp` and `qy` rather than `xpy`
	// and `xqy`, and `set -- A B; x$@y` is `xA` and `By` (#4549).
	s.ParamExpansionDistributesOverTheWord = interp.No
	// A plain assignment's right-hand side is text and not a pattern.
	// Measured 2026-09-26 on ksh93u+ 2012-08-01 in a directory holding
	// `a.txt b.txt c.txt`: `a=*.txt; echo "[$a]"` is `[*.txt]`, beside an
	// `echo *.txt` that prints the three names. Only zsh has a switch for
	// the other reading (#4638).
	s.ScalarAssignmentValueIsGlobbed = interp.No
	// A subscript inside a literal is the text between the brackets, and a
	// literal written with one declares a keyed array: `typeset -p` answers
	// `-A` and `${a[2]}` does not find what `[1+1]=c` stored.
	s.ArrayLiteralSubscriptIsAKey = interp.Yes
	// A `[k]+=` element joins what the literal has built, not the table it
	// replaced: `typeset -A m; m[k]=v; m=([k]+=x)` is `x`.
	s.KeyedLiteralAppendJoinsTheReplacedValue = interp.No
	// `typeset -A m[k]=v` — see Semantics.TableLetterReachesItsOwnOperandsSubscript.
	s.TableLetterReachesItsOwnOperandsSubscript = interp.No
	// ksh93 globs a result but will not let one build a group — see
	// Semantics.ExpansionResultSuppliesGroupSyntax.
	s.ExpansionResultSuppliesGroupSyntax = interp.No
	s.SelectLayout = interp.SelectMenuVertical
	s.SelectPromptNeedsTerminal = interp.Yes
	s.AliasParsesOptions = interp.Yes
	s.AliasHasPrintOption = interp.Yes
	// And the other letter of its own usage line, `Usage: alias [-ptx]
	// [name[=value]...]`: `-x` marks an entry and narrows a listing to
	// the marked ones. It was refused here while that line advertised it,
	// which is the paired tables apart (#2927).
	s.AliasHasExportOption = interp.Yes
	// Its extra letters are `-t` and `-x`, not these two: `alias -g` is
	// `unknown option` on ksh93u+.
	s.GlobalAliases = interp.No
	s.SuffixAliases = interp.No
	s.AliasListsAsDefinitions = interp.No
	s.AliasRestrictsToRegularKind = interp.No
	s.AliasOperandsCanBePatterns = interp.No
	s.AliasPlusPrintsNamesOnly = interp.No
	s.TypeNamesAnAliasOnlyWhenExpanded = interp.No
	// It complains about `alias nope` and says nothing about `unalias nope`,
	// which is why these are two questions.
	s.AliasReportsNotFound = interp.Yes
	s.UnaliasReportsNotFound = interp.No
	s.AliasNotFoundStatusCounts = interp.Yes
	// Alone in the panel, a name this shell's `alias` has *named* stays
	// in the table with no value, so `unalias h` succeeds a second and a
	// third time where the other four report there was nothing to
	// remove. Naming is enough — a failed `alias z` leaves the name
	// behind — and `unalias -a` clears them (#2926).
	s.AliasRemembersTheNamesItNames = interp.Yes
	// An option word in front of an operand ends the *lookup* here, not
	// only the option reading: `alias -p zz`, `alias -t zz`, `alias -x zz`
	// and `alias -- zz` are all silent at 0 where `alias zz` writes the
	// line, and `alias -p nosuch` is silent at 0 where `alias nosuch` is
	// `not found` at 1. A definition behind one still defines. Measured
	// 2026-09-18; it was read from the separator alone until the letters
	// were put to it (#3677).
	s.AliasOptionEndsTheLookup = interp.Yes
	// And that is a different rule from the one bash's `-p` follows, which
	// is why this is No rather than a second spelling of the line above:
	// there `alias -p zz` writes the *whole table* and here it writes
	// nothing at all, the held name included (#3701).
	s.AliasPrintOptionIgnoresItsOperands = interp.No
	// A command word that is exactly `-` is a command name here and is
	// reported as one: `- echo hi` is `command not found` at 127 and the
	// script carries on. zsh is the column that throws the word away (#3236).
	s.UnaliasAllRefusesOperands = interp.No
	s.AliasQuoting = interp.ListingQuoteWhenNeededDollar
	s.AliasListingQuotesTheName = interp.No
	s.TrapQuoting = interp.ListingQuoteWhenNeededDollar
	// `typeset -p` writes `typeset -x -r n=5` — separate flags — and a name
	// with no attributes as a bare `v=1`; a missing name is passed over in
	// silence, status 0, which is measured rather than a shortcut.
	s.DeclareListing = interp.DeclareListingBareAssignments
	// A listing with no operands writes the produced parameters with their
	// readings, and re-reads the producer to get them. Measured 2026-09-13,
	// ksh93u+ 2012-08-01, `env -i PATH=/usr/bin:/bin` with a scratch HOME,
	// over a script file: `typeset -i LINENO=1`, `typeset -i RANDOM=18168`,
	// `typeset -F 3 SECONDS=0.003`, with no reference to any of them first.
	//
	// It re-reads rather than repeating a stored one, and that is observable
	// rather than inferred — two listings a line apart in the same shell hold
	// `RANDOM=9218` then `RANDOM=14475`, and `SECONDS=0.009` then
	// `SECONDS=0.011`. So a listing here differs from itself, which is the
	// hazard interp/localbuiltin.go warns about and is this column's real
	// behavior rather than a defect to design around (#2518).
	s.ProducedParameterListing = interp.ProducedListingWithValue
	s.DeclareValueQuoting = interp.ListingQuoteWhenNeededDollar
	// And a `#` in a listed value is left bare unless a name stands in front
	// of the first one: `16#ff`, `99#zz` and `1a#b` all list unquoted here
	// and `a#b` and `#lead` do not (#1271).
	s.ListedHashIsBareAfterANonName = interp.Yes
	// And not the weaker position rule bash has: `a#b` is quoted here,
	// which is what says the leading text is judged and not the offset.
	s.ListedHashIsBareUnlessItOpensTheValue = interp.No
	// And neither of bash's position rules applies to a `~`: `a~b`, `b~`,
	// `~b` and the keys `['a~b']` and `['b~']` are all quoted here.
	// Measured 2026-09-17 over `set` and a keyed `typeset -p` (#2298).
	s.ListedTildeIsBareWhereItCannotExpand = interp.No
	// The subscript's leading tilde *is* expanded here, as it is in bash:
	// `typeset -A m; m[~/k]=v` stores under `$HOME/k` and `${m[~/k]}` reads
	// it back. Measured 2026-09-17 on ksh93u+ 2012-08-01 (#2298).
	s.SubscriptKeyExpandsALeadingTilde = interp.Yes
	// Semantics.TildeWithNoHome keeps the base's answer here, and the
	// departure is recorded rather than modeled. Measured 2026-09-23 on
	// ksh93u+ 2012-08-01, `env -i PATH=… ksh -c`: a `~` with no `HOME`
	// becomes the word `root` — not a home but the session's *login name*,
	// the same string `logname` prints, so `cd ~` is
	// `cd: root: [No such file or directory]`. It follows whoever owns the
	// controlling terminal rather than anything about the shell, so a
	// dialect answering it would be pinning a value no run could reproduce
	// (#4179).
	s.ListingControlEscape = interp.ControlEscapeHex
	// The column that leaves `^` bare, and the only one: `v=^` and `v=a^b`
	// list unquoted here where bash and zsh write `'^'` and `'a^b'`.
	// Measured 2026-09-14 over `set`, a keyed `typeset -p` and an alias
	// listing, which agree (#2820).
	// And `!`, which zsh leaves bare too and bash does not.
	s.ListedBangIsOrdinary = interp.Yes
	s.ListedCaretIsOrdinary = interp.Yes
	// The character and not the escape, which is this shell's answer in every
	// locale but `C` — the same shape bash's answer to this axis has, and
	// measured the same way. 2026-09-27 on ksh93u+ 2012-08-01 from a script
	// file, one binary, the locale the only thing that moved:
	//
	//	                       LC_ALL=C             LC_ALL=en_US.UTF-8
	//	u=é; typeset -p u      u=$'\xc3\xa9'        u=é
	//	w=$'\xc3\xa9'          w=$'\xc3\xa9'        w=é
	//	alias al=é; alias al   al=$'\xc3\xa9'       al=é
	//	m[é]=é; typeset -p m   [$'\xc3\xa9']=$'…'   [é]=é
	//	v=$'\xc3'; typeset -p v  v=$'\xc3'          v=$'\xc3'
	//
	// The last row is the control and it is why this is `Yes` rather than a
	// third answer: a high byte that is **not** a character is spelled out
	// in both locales, which is exactly the distinction #4521 drew for the
	// two columns that already answered `Yes`. A stray byte is not ordinary
	// here either.
	//
	// It used to say `No`, with `in every locale` as the reason — and that
	// was recorded from the `LC_ALL=C` the corpus harness pins, where the
	// answer really is `No`. The corpus keeps recording that cell; this
	// shell carries the reading a person's terminal sees, which is the
	// choice dialect/bash states for the identical split (#4770).
	//
	// One row of the issue's table is **not** closed by this and is #4807: a
	// word that needs quoting *and* holds such a character is `$'a \u[e9]
	// b'` here — a code-point form nothing in this engine writes — where
	// this shell now writes `'a é b'`. The axis decides whether the byte is
	// bare; what a `$'...'` spells it as is a second question.
	s.ListedNonAsciiIsOrdinary = interp.Yes
	// And `ordinary` is narrower here than in the two columns that also
	// answer `Yes`: only a character this shell calls **alphabetic** stands
	// bare, and every other one above ASCII takes `$'...'` whatever is
	// around it. Measured 2026-09-27 under `LC_ALL=en_US.UTF-8` — `é`, `µ`,
	// `中`, `٣`, `ʰ`, `Ⅷ` and `Ⓐ` are bare where `€`, `°`, `²`, `½`, `×`, a
	// non-breaking space, a soft hyphen, a combining acute and an emoji are
	// not. The reading is `[[:alpha:]]` and it is measured rather than
	// inferred: a sweep of 683 code points across twenty blocks agrees with
	// this shell's own class on every one of them, where the nearest
	// alternatives miss between 63 and 78. See
	// interp.Semantics.ListedNonAsciiIsBareOnlyWhenAlphabetic (#4829).
	s.ListedNonAsciiIsBareOnlyWhenAlphabetic = interp.Yes
	// And inside a `$'...'` the character is a **code point** — `\u[e9]`,
	// lower-case hexadecimal with no leading zeros — where bash and zsh write
	// the character itself. Measured 2026-09-27 on `/bin/ksh`, Version AJM
	// 93u+ 2012-08-01, from a script file under `env -i PATH=/usr/bin:/bin
	// LC_ALL=en_US.UTF-8`: `z=$'\xc3\xa9\xff'` lists as `$'\u[e9]\xff'`,
	// the character as a code point and the stray byte as a byte (#4807).
	s.ListedNonAsciiIsSpelledAsACodePoint = interp.Yes
	// And the form is *reached* for such a character whenever the text in
	// front of it is not a name, which is a rule the other two columns do not
	// have: `a-é` is `$'a-\u[e9]'` here and bare in both of them, where `aé`,
	// `a9é` and `é-a` are bare in all three. Measured in the same run — see
	// Semantics.ListedNonAsciiTakesTheDollarFormAfterANonName for the grid.
	s.ListedNonAsciiTakesTheDollarFormAfterANonName = interp.Yes
	// `=` is not an ordinary byte here. What is bare is a leading `name=`,
	// with the rest quoted on its own: `a=b` bare, `a='b c'`, `x='y=z'`,
	// `'=x'` and `'1=2'`, keys included — `[a=b]` and `[x='y=z']`.
	s.ListedEqualsIsOrdinary = interp.No
	s.ListedAssignmentPrefixIsBare = interp.Yes
	s.ExportListing = interp.DeclareListingCommandWord
	s.ReadonlyListing = interp.DeclareListingCommandWord
	// And the bare form is not the `-p` form here: the command word goes and
	// what is left is a plain assignment — `export` writes `V='a b'` where
	// `export -p` writes `export V='a b'`. Measured; zsh does the same.
	s.BareDeclarationListing = interp.DeclareListingPlainAssignment
	// The opposite of the other two: every letter must hold. Measured
	// 2026-09-10 — `typeset -xi` and `typeset +xi` alike write the one name
	// that is both exported and an integer, and `typeset -ir` writes nothing
	// where the same table gives bash ten rows.
	s.DeclarationListingFilter = interp.DeclarationFilterEveryLetter
	s.DeclarePrintReportsAMissingName = interp.No
	s.DeclarePrintReportsAMissingFunctionName = interp.No
	// `typeset -p s=5` writes `s=5` and leaves 5 behind, carrying none of
	// the line's letters — measured 2026-09-20 on ksh93u+ 2012-08-01. See
	// interp/declareprintoperand.go.
	s.DeclarePrintPerformsItsOperand = interp.DeclarePrintOperandIsDeclaredWithoutLetters
	// The `-p` letter on `export` and `readonly` is inert once operands are
	// written, which is bash's answer and not this shell's reading of
	// `typeset -p`: measured 2026-09-20 on ksh93u+ 2012-08-01, `export -p
	// w=8` writes nothing and leaves `w` at 8 and exported, and `export -p
	// nosuch` declares `nosuch` exported. See interp/exportprintoperand.go.
	s.ExportOrReadonlyPrintWithOperands = interp.ExportPrintLetterIsInert
	// The standard's listing writes every kind here: measured 2026-10-02 on
	// ksh93u+, `export -p` writes `export a=(1 2)` and `export h=([k]=v)`
	// beside `export s=1`, and `readonly -p` the frozen array. See
	// Semantics.CommandWordListingNeedsAKindLetter.
	s.CommandWordListingNeedsAKindLetter = interp.No
	s.TrapActionIsParsedWhenSet = interp.No
	s.TrapParseFailureNamesWhereItFired = interp.Yes
	// An arm's patterns are tried from the last. See the axis.
	s.CaseTriesTheLastAlternativeFirst = interp.Yes
	s.SymbolicMaskTakesMoreThanOneOperator = interp.Yes
	s.SymbolicMaskWhoAloneSetsIt = interp.Yes
	s.SymbolicMaskOmittedWhoHonorsTheMask = interp.No
	s.SymbolicMaskTakesTheSetuidLetter = interp.Yes
	// The letter but not the copy, which is why the two are two axes:
	// `umask g=u` is `bad format` here and `umask u=X` is taken.
	s.SymbolicMaskTakesAPermissionCopy = interp.No
	// unanswered ExportContainerLetterNeedsAValue: `export` takes no container
	// letter here, which Semantics.ExportOptions is the statement of — it is
	// empty in this dialect, so `export -A` is a bad option and the question has
	// no line to be about. Measured 2026-09-23.
	// unanswered MixedTableLiteral: a table literal mixing `[key]=` heads with
	// bare words is refused while the program is *read* here —
	// syntax.Dialect.ArrayLiteralShapeFollowsTheFirstElement is what does it —
	// so no run reaches the question. Measured 2026-09-23, `typeset -A a;
	// a=([zero]=5 four)` is `syntax error at line 3: `four' unexpected` and
	// nothing runs; re-measured 2026-10-15, `typeset -A m=([x]=1 2)` is still
	// `` `2' unexpected`` at 3.
	//
	// An **empty key** in an all-subscripted literal is stored, the reading
	// zsh gives. This preset used to leave it unanswered on a note that
	// `[""]=` was refused the same way as the mixture, and on ksh93u+
	// 2012-08-01 it is not: measured 2026-10-15 by script file and by `-c`,
	// `typeset -A a; a=([""]=1 [b]=2)` lists `typeset -A a=(['']=1 [b]=2)`
	// at 0, and `[$e]=` with `e` empty, `['']=`, the `+=` spelling and a
	// repeated `[""]=` (the last one wins) all store it. Brackets written
	// with nothing between them are another matter — `g=([]=x)` is refused
	// while the program is read, which
	// syntax.Dialect.EmptyAssignSubscriptIsASyntaxError carries. The bare
	// shape never gets here: BareElementsInATableLiteralEndTheScript below
	// refuses it first (#6607).
	s.EmptyKeyInATableLiteral = interp.EmptyKeyInATableLiteralAccepted
	// unanswered UmaskPermissionCopyBesideLetters: a copy is `bad format`
	// here whatever is beside it — the line above is that refusal — so a
	// clause holding a copy and a letter never reaches the question.
	// TestUmaskRefusesAPermissionCopy pins the refusal.
	s.SymbolicMaskTakesTheConditionalExecuteLetter = interp.Yes
	s.SymbolicMaskTakesTheStickyLetter = interp.Yes
	// Every dash word is an option here, digits and all: `shift -1` and
	// `shift -0` are both refused as options this shell does not have, which
	// is why a negative count is only reachable after the marker.
	s.ShiftOptionWords = interp.ShiftOptionWordsAny
	s.ShiftDoubleDashEndsOptions = interp.Yes
	// The marker is taken in front of a numeric operand too, so
	// `break -- 1` ends the loop and `return -- 3` returns 3.
	s.NumericOperandDoubleDashEndsOptions = interp.Yes
	// The count is taken and the rest of the line is not read.
	s.ExtraNumericOperand = interp.ExtraNumericOperandIgnored
	// unanswered ShiftFromTheEndLetter: this shell reads every dash word
	// under `shift` as an option and has no `-p` among them, so the letter
	// is refused as an unknown option before any direction is chosen, in
	// this shell's own words. Measured 2026-09-26 on ksh93u+ 2012-08-01.
	s.ShiftNamesAreArrays = interp.No
	s.ShiftNegativeIsOutOfRange = interp.Yes
	s.ShiftCountTakesASign = interp.Yes
	s.WaitReadsOptions = interp.Yes
	// Job specs by command text, a second match taken rather than refused.
	// A `wait` whose spec names nothing says nothing at all and reports 0;
	// there is no -n, and disown only shields a job from a HUP this shell
	// has no way to ask for — it has no `huponexit` and no `hup` — so the
	// listing keeps it.
	s.JobSpecsByName = interp.Yes
	s.AmbiguousJobNameIsRefused = interp.No
	s.WaitReportsAMissingJob = interp.No
	// Measured 2026-10-01: a finished job leaves the table once the shell has
	// reaped a foreground child — `(exit 4) & /bin/sleep 0.3; wait %%` is 0,
	// the silent miss, where the builtin `sleep` reaps nothing and leaves it
	// there at 4. See Semantics.FinishedJobLeavesTheTable (#5302).
	s.FinishedJobLeavesTheTable = interp.Yes
	// Whether a job builtin writes a finished job's notice first, with the
	// monitor on and no prompt (#6064). See
	// Semantics.FinishedJobIsReportedByAJobBuiltin.
	s.FinishedJobIsReportedByAJobBuiltin = interp.No
	// A file `.` reads from a startup file numbers on from the `.`, and the startup file's later lines move by the file's length (#6013). See
	// Semantics.SourcedFileContinuesTheStartupLineCount.
	s.SourcedFileContinuesTheStartupLineCount = interp.Yes
	// A startup file given up over a fatal error: ksh93 under `-E` leaves `$?` as it was before the failing command: `(exit 7)` and then `${unset?boom}` leaves 7 (#6046).
	// See Semantics.StartupFileGivenUpLeavesTheStatusBefore.
	s.StartupFileGivenUpLeavesTheStatusBefore = interp.Yes
	// A failed expansion in a command's words: ksh93 sets 1 (#6067).
	// See Semantics.FailedExpansionInACommandKeepsAFailingStatus.
	s.FailedExpansionInACommandKeepsAFailingStatus = interp.No
	// A fatal error in an interactive shell's program: ksh93 gives up the line of a `-c` string or a script under `-i` (#6073).
	// See Semantics.InteractiveProgramErrorWhenInteractive.
	s.InteractiveProgramErrorWhenInteractive = interp.InteractiveProgramErrorCostsTheLine
	// At a prompt, ksh93 numbers each typed input from 1: `echo $LINENO` is 1 every time (#6074). See Semantics.PromptNumbersEachInputFromOne.
	s.PromptNumbersEachInputFromOne = interp.Yes
	// And a standard input it can rewind is read as a script, not at a
	// prompt (#6659).
	s.InteractiveRewindableStdinIsAScript = interp.Yes
	// A fatal error in `.` or `eval` text: an interactive ksh93 gives up the text (#6057).
	// See Semantics.BorrowedTextErrorWhenInteractiveCostsTheLine.
	s.BorrowedTextErrorWhenInteractiveCostsTheLine = interp.No
	// A fatal error in an interactive shell's startup file: ksh93 gives up the line and runs the rest of `$ENV` (#6009).
	// See Semantics.StartupFileErrorWhenInteractive.
	s.StartupFileErrorWhenInteractive = interp.StartupErrorCostsTheLine
	// A job started before `set -m`, under a terminal: ksh93 refuses it in silence at 1 (#5927). See
	// Semantics.JobStartedWithoutTheMonitorIsRefused.
	s.JobStartedWithoutTheMonitorIsRefused = interp.Yes
	// And it is the one column that keeps nothing once a job is reported:
	// `wait %1; wait "$p"` is 127 there where it is the job's status in
	// every other column measured.
	s.WaitRemembersAReapedJob = interp.No
	// But it remembers one a `jobs` listing reported, under the monitor.
	s.WaitRemembersAListedJob = interp.Yes
	// A finished job has left the table before a bare `wait` reaches it, so
	// the wait has none to keep (#7679).
	s.BareWaitKeepsTheLastJobThatEndedBeforeIt = interp.No
	// And it says so in a sentence of its own — see
	// Diagnostics.WaitSignalNotice.
	s.WaitReportsTheSignalThatEndedTheJob = interp.Yes
	s.WaitNextJob = interp.WaitNextJobAbsent
	// `wait -p` is not ksh93's either: `wait: -p: unknown option`, beside
	// its own usage line. Measured 2026-09-13.
	s.WaitPNamesTheFinishedJob = interp.No
	// The lone divergence on an interrupted wait: a bare one reports this
	// shell's own 256 plus the signal, and one that names a job — `wait $!`
	// or `wait %1` — reports a plain 1 instead.
	s.WaitForAJobFailsWhenInterrupted = interp.Yes
	s.DisownRemovesTheJob = interp.No
	// And every call answers 1 and says nothing, found or not: six
	// spellings, six silent 1s, with and without job control, and the job
	// it can list is still listed afterwards (#3187). Measured 2026-09-18.
	s.DisownAlwaysFails = interp.Yes
	// Both Yes, re-measured with a letter ksh93 does not own (-q): the first
	// probes used -x and -a, which are real ksh93 options, and recorded No
	// off ksh93's own features.
	s.CommandRejectsUnknownOption = interp.Yes
	// Whether `command -v` answers for every name it was given, and what
	// decides the status when it found some of them. See
	// interp.Semantics.CommandReportsEveryOperand for the split.
	s.CommandReportsEveryOperand = interp.Yes
	s.CommandCountsAMissingOperand = interp.Yes
	// And whether a `command` reached through an expansion keeps the power
	// to run what it names (#3369).
	s.ExpandedCommandOnlyReports = interp.Yes
	// What a `command -p` search resolved is **not** remembered here: with
	// an unusable PATH, a `command -p ls` and a plain `ls` after it, the
	// second is 127 in this column and 0 in bash. See
	// interp.Semantics.DefaultPathSearchIsRemembered (#2975).
	s.DefaultPathSearchIsRemembered = interp.No
	// And the word is a boundary: `eval 'export -q; echo INNER'` stops the
	// script here, and `command eval '…'` abandons the `eval`'s text, reports
	// 2 and carries on. The special-builtin row is what answers for this
	// shell — the three expansion producers cannot, because its `eval` is
	// already a boundary for those (FatalErrorEndsBorrowedTextOnly).
	s.FatalErrorEndsAtTheCommandWord = interp.Yes
	// Except for a declaration's value refused by a freeze, which is the
	// assignment's refusal and not the builtin's: `readonly x=0; function f
	// { command readonly x=5; echo in; }; f` ends `f` with no `in`, while
	// `command readonly 1y` in the same body reports and carries on
	// (#6962). See
	// interp.Semantics.FrozenOperandRefusalOutlivesTheCommandWord.
	s.FrozenOperandRefusalOutlivesTheCommandWord = interp.Yes
	s.GetoptsRejectsUnknownOption = interp.Yes
	s.ShiftCountIsArithmetic = interp.Yes
	s.TrapBodyRunsWhatParsed = interp.No
	s.ReportsAKilledCommandInACommandSubstitution = interp.Yes
	// A substitution's body is a subshell environment and holds the
	// shell's options with it, `-e` included: measured 2026-09-15,
	// `set -e; echo "end[$(false; echo no)]"` is `end[]` here, and `$-`
	// inside the body still carries `e`.
	s.ErrExitEntersACommandSubstitution = interp.Yes
	// And the shared-state spelling is a boundary for a *stop* even though
	// it is not a subshell. Measured 2026-09-16 from a script file: `x=${
	// echo pre; exit 7; }` is `[pre]` at status 7 with the next line of the
	// script still run here, where bash 5.3.20 — the only other column with
	// the construct — ends the shell at 7. It holds for an error the shell
	// reported too (`q: is read only`, `shift: 99: bad number`, `nope:
	// parameter not set`), and however deep the raise is: a function called
	// from the body that runs `exit 4` leaves the substitution at 4 and no
	// more. Only `break` and `continue` still leave, which they do in bash
	// as well.
	s.CurrentShellSubstitutionBoundsAnUnwind = interp.Yes
	// And a body that is nothing but `<file` is that file, exactly as
	// `$(<file)` is. Measured 2026-09-16: `${ <f ;}` is the file's text here
	// and the empty string in bash 5.3.20, with `${ <f ; echo t; }` and
	// `${ echo h; <f ; }` answering alike in both — so what this shell reads
	// is the whole body being the one redirection.
	s.CurrentShellSubstitutionReadsAFile = interp.Yes
	// And the body is *not* a variable scope here, which is the half of the
	// spelling the two columns that have it split on. Measured 2026-09-16:
	// `x=outer; v=${ typeset x=in; printf %s "$x"; }` leaves `x` as `in`
	// here and as `outer` in bash 5.3.20 — the declaration writes the
	// shell's own name, which is what "the body runs in this shell" means
	// taken all the way. Said out loud rather than inherited, because this
	// is one of only two shells that can be asked.
	s.CurrentShellSubstitutionBodyIsAScope = interp.No
	// The listing runs the other way here: descending by signal number,
	// which puts EXIT last where the other six put it first.
	s.TrapListingOrder = interp.TrapListingHighestFirst
	s.TrapBodyLine = interp.TrapBodyLineOffsetFromWhereItFired
	// And the same for the two conditions that fire at a command: this
	// shell counts every trap body from where it fired, so the second
	// question has the same answer as the first.
	s.CommandTrapBodyLine = interp.TrapBodyLineOffsetFromWhereItFired
	s.ExitTrapFiresPastTheEnd = interp.No
	s.ExitTrapFiresWhereTheScriptStopped = interp.No
	// A `kill -CHLD` naming the shell runs nothing: the condition is a child
	// of this shell changing state, and a signal the script sent is not that.
	// Measured 2026-09-26 over a script file, `trap 'echo C' CHLD` /
	// `kill -CHLD $$; echo a` / `echo b` reads `a b` (#4756).
	s.SelfAimedChildSignalRunsTheTrap = interp.No
	// A background job alone raises the condition: a foreground external
	// command, a pipeline element, a substitution and a subshell each reap a
	// child here and none of them is a job. Measured 2026-09-27 over script
	// files, `trap 'echo C' CHLD` and then `/bin/echo x`, a pipeline,
	// `v=$(/bin/echo x)` or `( /bin/echo x )`, each followed by `echo a`:
	// only `/bin/echo x & wait` runs the handler (#4780).
	s.ChildConditionCountsEveryReapedChild = interp.No
	// And a `WINCH` aimed the same way runs between commands like every other
	// signal. Measured 2026-09-26 over a script file, `trap 'echo W' WINCH` /
	// `kill -WINCH $$; echo a` / `echo b` reads `W a b` (#4755).
	s.SelfAimedWindowChangeWaitsForInputOrAChild = interp.No
	// A call of `function g { … }` is a scope for the trap table and a call
	// of `g() { … }` is not, which is the third answer to the locality
	// question and the only one keyed on how the function was *written*. It
	// takes the EXIT trap with it: an EXIT trap set inside a `function` body
	// fires at that call's return and the caller's comes back, where the
	// POSIX-form call beside it replaces the shell's outright.
	//
	// Measured 2026-09-16 on AT&T 93u+ 2012-08-01 — `trap 'echo O' USR1;
	// function g { trap 'echo I' USR1; }; g; kill -USR1 $$` is `O` and the
	// same body written `g() { … }` is `I` (#2345).
	s.FunctionLocalTraps = interp.TrapsGoBackAtTheReturnOfAKeywordFunction
	// The option table is the same word's third scope, and it is a *restore*
	// where the trap table is a reset: the body is handed the caller's
	// options exactly as they stand and the whole table goes back at the
	// return. Measured 2026-09-16 on AT&T 93u+ 2012-08-01 — `set -o noglob;
	// function g { set +o noglob; }; g` leaves noglob **on**, and the same
	// body written `g() { … }` leaves it off (#3308).
	s.FunctionLocalOptions = interp.OptionsGoBackAtTheReturnOfAKeywordFunction
	// And the same word turns two of them off on the way *in*, which the
	// restore above cannot say: `set -e; function f { false; echo after; }; f;
	// echo tail` writes `after` and `tail` here and nothing in bash or zsh,
	// and `set -x` leaves a keyword body untraced. Measured 2026-09-20 on AT&T
	// 93u+ 2012-08-01, a letter at a time — `e` and `x` alone (#3860).
	s.KeywordFunctionSuspendsErrexitAndXtrace = interp.Yes
	// And a fatal error in a keyword body ends the call, not the script:
	// `readonly y; function f { y=1; echo in; }; f; echo st=$?` writes `st=1`
	// and exits 0. Measured 2026-10-02 on 93u+ 2012-08-01 (#5508).
	s.FatalErrorEndsAtAKeywordFunctionCall = interp.Yes
	// A subscript an element is named by in text — `unset 'a[$i]'`, `read
	// 'a[$i+1]'`, a reference aimed at `a[$i]` — is read as it arrived, so
	// its `$` is refused by the arithmetic (#5578).
	s.ReferencedSubscriptIsExpanded = interp.No
	s.SelectEofEndsPromptLine = interp.No
	s.SelectEofIsSuccess = interp.No
	s.SelectTakesUnterminatedReply = interp.No
	// A refused `select` store ends the loop at 1 and the shell carries on,
	// where `a=2` and `for a in 1` over the same frozen name end it: measured
	// 2026-12-27 on ksh93u+, `-c`, `readonly a; select a in c; do :; done
	// <<< 1; echo "end $?"` writes the refusal and `end 1` (#7913).
	s.SelectRefusedStoreEndsOnlyTheLoop = interp.Yes
	// Never asked, since the store above is forgiven and the loop ends at 1
	// (#7942).
	s.SelectRefusedStoreKeepsTheStatus = interp.No
	s.SelectEofPrintsNewline = interp.No
	// hash is an alias for `alias -t` here, and a name that resolves to
	// nothing is a silent success.
	s.HashReportsAMissingName = interp.No
	// And an operand written with a slash is not passed over: it is a
	// command name this shell can resolve without PATH, so the tracked
	// alias it makes points at itself. Measured 2026-09-21: `hash /bin/ls;
	// hash` is `/bin/ls=/bin/ls` at 0, alone in the panel — bash, dash and
	// BusyBox ash remember nothing and say nothing, zsh complains (#4064).
	s.HashIgnoresAnOperandWithASlash = interp.No
	// And a `PATH=… cmd` prefix leaves the table alone: the new PATH goes
	// to the child and to the search this shell makes, and never to the
	// shell's own PATH, so nothing empties the table. Measured 2026-09-13
	// with two copies of one name on PATH, the first hashed: the prefixed
	// run takes the second copy and the table still holds the first.
	s.APrefixedPathEmptiesTheCommandHash = interp.No
	// And the entry does not stand in front of the search. A copy that has
	// appeared in a directory earlier on PATH is found on the next call with
	// no assignment to PATH in between, and the entry is repointed at it —
	// measured 2026-09-15 and ksh93's alone in a panel of six. See
	// [interp.Semantics.HashedPathShadowsAnEarlierDirectory] (#2936).
	s.HashedPathShadowsAnEarlierDirectory = interp.No
	// Which failed candidate a PATH search names, which a probe with one PATH
	// entry could not see: this shell keeps the failure of the **last entry it
	// really searched** rather than the first interesting one, so the same two
	// entries in the two orders answer differently — `$dir:$empty` is `zzcmd:
	// not found` at 127 and `$empty:$dir` is `cannot execute [Is a directory]`
	// at 126. See [interp.PathCandidateReport] for the seven rows (#3249).
	s.PathCandidateReported = interp.LastSearchedEntry
	s.TildePlusMinusExpands = interp.Yes
	// It closes an ordinary word's tilde prefix at a colon as bash does, and
	// unlike bash it does not care what else the word holds: `echo ~:x"y"` is
	// the home and a colon here where bash keeps the tilde.
	s.TildeColonEndsAnOrdinaryWordsPrefix = interp.TildeColonAlwaysEndsAPrefix
	// A tilde's name is read through quotes and expansions, as far as a slash
	// the word writes. See Semantics.TildeNameEndsOnlyAtAWrittenSlash, which
	// carries the measurement, and the table on
	// Semantics.TildePrefixStopsAtAQuoteOrAnExpansion it corrects (#5689).
	s.TildePrefixStopsAtAQuoteOrAnExpansion = interp.No
	s.TildeNameEndsOnlyAtAWrittenSlash = interp.Yes
	// And a bare `wait` leaves its jobs for one more listing. See the field
	// (#5687).
	s.BareWaitLeavesJobsForTheListing = interp.Yes
	s.BareWaitReportsASignalDeath = interp.BareWaitReportsASignalDeathUnderTheMonitor
	s.ForegroundReapAnnouncesASignalDeath = interp.Yes
	// This shell has `$_`, and the row that said it did not was measured
	// through a `;`-list — the one shape where a shell with the parameter
	// and a shell without it give the same empty answer. `echo one two`
	// and `echo "[$_]"` on their own lines read `two` here (#3134).
	s.UnderscoreTracksTheLastArgument = interp.Yes
	// The same reading one step earlier: the parameter is there before any
	// command has written it, so `${_+x}` is non-empty and `set -u` reads an
	// empty string rather than stopping. That is what separates this column
	// from dash and BusyBox ash, which the `;`-list probe could not.
	s.UnderscoreIsAParameterAtAll = interp.Yes
	// And it moves under a rule nothing else in the panel has: only a simple
	// command standing alone on a line at the top level of the input writes
	// it. A `;`-list, an `&&` chain, a pipeline, a backgrounded command and
	// everything inside a loop, a branch, a group, a subshell, a function
	// body or an `eval` all leave it where it stood — and so does a bare
	// assignment, which in the other two empties it.
	s.UnderscoreMovesOnlyBetweenInputCommands = interp.Yes
	// A function body opens with what the caller had, as bash's does. It
	// then stays there for the whole body, which the rule above is what
	// says: nothing inside a body is at the input level.
	s.UnderscoreMovesBeforeAFunctionBody = interp.No
	// Written for the vector's sake and never read: `$_` here moves only
	// between the commands the shell reads, so nothing inside an `eval`'s
	// text or a sourced file wrote to it and there is no record to hold.
	// See UnderscoreMovesOnlyBetweenInputCommands, and the guard in
	// Runner.underscoreAcrossABuiltinsOwnCommands that skips the question.
	s.UnderscoreHoldsTheCallAcrossEvalAndSource = interp.Yes
	// ksh93 answers zero, which is neither of the numbers it was holding.
	// Same probe, entered at 4 with the action's last command at 123.
	s.TrapReturnStatus = interp.TrapReturnIsZero
	// A defined f-g stops the script; a.b is an invalid discipline function.
	s.PunctuatedFunctionNameIsRefused = interp.Yes
	// And `a.get` is not: a dotted name whose suffix is one of this shell's
	// four variable events defines a *hook* on the variable in front of the
	// dot. Measured 2026-09-15 against AT&T ksh93u+ 2012-08-01 — `function
	// g.get`, `g.set`, `g.append` and `g.unset` all define, whether or not
	// `g` exists yet, where `function ns.thing` is refused exactly as it is
	// here. The refusal and its fatality were already right; the set of
	// names they fired on was four suffixes too wide (#3033). See
	// interp/discipline.go for what each event carries.
	s.DisciplineFunctionIsAVariableHook = interp.Yes
	// Every arithmetic value is a C double here — `$(( 9007199254740993 ))`
	// is 9007199254740992 and `$(( big * 2 ))` is 1.84467440737096e+19 — and a
	// value that names another variable is chased until it is a number.
	//
	// This was `ArithOverflowSaturates`, recorded from `$(( big + 1 ))` alone.
	// That row is the maximum under either reading, so it could not tell a
	// clamp from a double; `$(( big * 2 ))` can, and it is not a clamp.
	s.ArithValuesAreCarriedInAFloat = interp.Yes
	// A negative substring length is nothing at all here.
	//
	// A quoted `"${a[@]}"` is not next to it any more. This shell was the
	// one column recorded as handing the quotes one empty field there, on
	// the strength of `a=(); set -- "${a[@]}"` counting `n=1` — but `a=()`
	// is no array literal here at all. It builds a *compound* variable, and
	// the field that row counted held the text `(`, newline, `)` rather than
	// nothing. Asked with `set -A a`, which is this shell's way to declare
	// an array, there is no field; and `set -A a` on an array that already
	// has elements leaves the name unset, so there is no declared-and-empty
	// state to answer for either. Measured 2026-09-07 against 93u+
	// 2012-08-01. The yes here gave every `f "${a[@]}"` on a name nothing
	// had filled yet one spurious empty argument.
	s.SubstringNegativeLengthIsEmpty = interp.Yes
	// unanswered SubstringEndBehindTheStart: the line above is what makes
	// the question unputtable here. A negative length is answered with
	// nothing before any end is computed, so the bound the other columns
	// disagree about is never reached and both readings produce the same
	// bytes. Measured 2026-09-27 against 93u+ 2012-08-01 with `v=abcdef`:
	// `${v:1:-9}`, whose end falls behind the offset, and `${v:1:-2}`,
	// whose end is well inside the value, are each `[]` at 0 — and it is
	// the second that says the emptiness is the other axis's and not this
	// one's, since every column that reaches this axis at all answers that
	// row `bcd`.
	// `${!ab@}` and `${!ab*}` list the names *extending* the prefix here:
	// with `ab=1; abc=2; abd=3` the answer is `abc abd`, and `ab` — which
	// is set, and which every other column with the operator lists — is
	// left out. Measured 2026-09-13 against 93u+ 2012-08-01 (#2619).
	// A substring's offset and length have their pattern characters
	// protected before the range is read, so every one of them is an
	// arithmetic syntax error here: `${s:(-2)}` is `\(-2\): arithmetic
	// syntax error` where bash and zsh both slice the last two characters.
	// Measured 2026-09-13 against 93u+ 2012-08-01 (#2618).
	s.SubstringRangeQuotesPatternCharacters = interp.Yes
	s.NamePrefixListingExcludesTheExactName = interp.Yes
	// `${s[@]:off:len}` on a name holding one string slices a *list of one*
	// here, alone in the panel: measured 2026-09-11 against 93u+
	// 2012-08-01, `h="a b"; ${h[@]:0:1}` is `a b` and `${h[@]:1}` is
	// nothing, where bash 3.2, bash 5.3 and zsh all answer with the value's
	// characters. The length is not the same split — `${#h[@]}` is 1 here
	// and in both bashes, and 3 only in zsh — which is why the two are
	// separate axes.
	s.WholeSubscriptOnAScalarSlicesIt = interp.No
	// `[ n -eq 5 ]` holds with `n=5` here, and so does `[ 1+1 -eq 2 ]`: the
	// single-bracket builtin reads its comparison operands as arithmetic the
	// way `[[ ]]` does, which is what makes `[ a -eq 1 ]` a silent false
	// rather than an integer complaint — the name is zero.
	s.TestBuiltinComparisonOperandsAreArithmetic = interp.Yes
	// `f -nt missing` holds when f exists, and `-t x` is a plain false
	// rather than dash's and bash's integer complaint.
	s.MissingFileIsOlder = interp.Yes
	s.TerminalTestRequiresANumber = interp.No
	// And not as an arithmetic expression either: measured,
	// `x=0; [[ -t x++ ]]` leaves `x=0` here and `[[ -t / ]]` is a silent 1
	// the script runs on from (#5058).
	s.TerminalTestOperandIsArithmetic = interp.No
	// A `-t` descriptor is read at the width of a C `int` — `[ -t 4294967296 ]`
	// asks about descriptor 0 — and -1, which is where every conversion too
	// wide to hold lands, holds whatever the shell is holding.
	s.TerminalTestDescriptorNarrowsToThirtyTwoBits = interp.Yes
	s.TerminalTestMinusOneIsATerminal = interp.Yes
	// And a lone `-t` is `-t 1` rather than a non-empty string: `[ -t ]
	// >/dev/null` is 1 here and 0 in dash and bash, while the same line on a
	// pseudo-terminal is 0 in all six.
	s.BareTerminalTestIsDescriptorOne = interp.Yes
	// And `test -R r` asks whether the name is a reference: measured
	// 2026-09-22 on ksh93u+ 2012-08-01, `typeset -n r=v; test -R r` is 0 and
	// `test -R v` is 1.
	s.TestHasTheNameReferenceOperator = interp.Yes
	// A name-shaped value is looked up in turn here as it is in bash and
	// zsh — `y=5; x=y; $((x+1))` is 6, and `y=z; z=7; x=y` is 8 — measured
	// 2026-09-11 against 93u+ 2012-08-01. The axis comment in interp said
	// this shell errored instead, which was a mistake about *this* field
	// rather than about the preset; see #1629 and the next line, which is
	// the difference it was describing.
	s.ArithNameValueRecurses = interp.Yes
	// And a fixed depth is what stops it, as in bash: a chain of sixty
	// distinct names ending in a number is `recursion too deep`. Measured
	// 2026-09-18 (#3416).
	s.ArithRecursionBound = interp.ArithRecursionBoundedByDepth
	// `typeset +A` and `+a` are refused whatever the name holds — a scalar and
	// a name that does not exist included — the sentence names the letter set
	// rather than the variable, and the script is given up over it. See
	// interp.Semantics.ArrayAttributeRemoval (#4241).
	s.ArrayAttributeRemoval = interp.ArrayAttributeRemovalEndsTheScript
	// And an unset name reached that way is a refusal rather than a zero:
	// `x=abc; $((x+1))` is `abc: parameter not set` at status 1 and the
	// script stops, with nounset off. A name written in the expression
	// itself is still zero — `$((nosuch+1))` is 1 here as everywhere.
	s.ArithRecursedNameMustBeSet = interp.Yes
	// A name inside a subscript is a *parameter* here and an unset one is
	// refused, where the same name outside the brackets is zero (#2817).
	s.ArithSubscriptNameMustBeSet = interp.Yes
	// And with nounset on the same refusal reaches every name an expression
	// reads, subscript or not: `set -u; : $((b))` is `b: parameter not set`.
	// Not fatal of itself — it is the expression's failure, and the
	// construct holding it answers, which is why `(( b ))` ends the input
	// here (ArithCommandErrorIsFatal) and `let "x=b"` reports and returns 1
	// (#3574).
	s.ArithUnsetNameUnderNounsetIsRefused = interp.Yes
	s.ArithNounsetRefusalIsFatal = interp.No
	// This shell has no `local`, and it answers all the same: `typeset` in a
	// *keyword*-defined function is a local here — see
	// TypesetLocalNeedsKeywordFunction — and the shadow it declares over a
	// frozen name is a writable one, as in zsh. Measured 2026-09-07:
	//
	//	typeset -r x=1
	//	function f { typeset x=2; echo "in=[$x]"; }
	//	f; echo "st=$? out=[$x]"
	//	→ in=[2], st=0 out=[1]
	//
	// Written `f() { … }` instead there is no scope to shadow into, so the
	// same `typeset` is an ordinary assignment to the frozen global and is
	// fatal — which is TypesetLocalNeedsKeywordFunction and
	// ReadonlyReassignmentFatal doing their jobs, and not an answer to this.
	// Reading that fatality as this axis's answer is what put `No` here, and
	// it made a keyword function refuse a declaration this shell takes
	// (#1177).
	s.DeclarationMayShadowAReadonly = interp.Yes
	// unanswered DeclarationMayShadowAnEnclosingScopesReadonly: zsh's reason
	// exactly — the narrower question is behind a `no` to the one above, and
	// this shell takes every shadow. Measured 2026-09-21 with a keyword
	// function, which is the spelling that declares a local here.
	// unanswered ValuelessLocalKeepsAFrozenBinding: asked only behind a
	// `no` to the field above;
	// a valueless `typeset a` in a keyword function is a fresh empty local
	// here, measured 2026-12-25 on ksh93u+ (#7552).
	// And the keyword is what carries `$0` too. Measured 2026-09-15 from a
	// script, and each line is a separate claim:
	//
	//	function kf { echo "$0"; . ./inc.sh; }   → kf, then kf again
	//	pf() { echo "$0"; }                      → the script
	//	. ./inc.sh at the top level              → the script
	//	function outer { pf; }                   → outer, from inside pf
	//
	// So a sourced file never answers here, a `name()` function never
	// answers here, and neither of them hides the keyword function that
	// called it — which is a different frame from the innermost call zsh
	// names, not the same rule with a filter on it. The axis was an Answer
	// until #2345 and its doc said this shell keeps the script's name inside
	// a function, which is what the `name()` spelling alone had been asked.
	s.DollarZeroNames = interp.DollarZeroIsTheInnermostKeywordFunction
	// An assignment prefix to a frozen name is answered by the kind of
	// command it stands in front of, and by the kind the word *resolves*
	// to: `command` is transparent here. Measured 2026-09-11 with
	// `readonly x=1` and `x=2 <cmd>; echo after`:
	//
	//	/bin/echo RAN      complains, never runs it, 1, reaches `after`
	//	true, echo E       says nothing at all, runs it, 0
	//	command true       says nothing at all, 0
	//	command /bin/echo  complains, never runs it, 1
	//	an alias for true  says nothing at all, 0
	//	: and a function   complains and ends the script at 1
	//
	// So the silence is the *regular builtin*'s, whichever way the word
	// reached one, and the fatality is the two kinds that would have kept
	// the assignment. An earlier reading of this held `true` fixed
	// throughout and got five of those rows backwards (#1219).
	s.PrefixToARegularBuiltinIsRefused = interp.No
	// And a regular builtin's prefix is a cell of its own, which no name
	// reference reaches either: measured 2026-12-25, `typeset -n u=IFS; u=,
	// read a b <<< "p,q"` reads `a=p,q`, and `b=(x y z); typeset -n u=b[1];
	// u=Z true` leaves `x y z` with `u` still reading `y`. The same prefix in
	// front of `:` goes through the reference (#7650).
	s.PrefixToARegularBuiltinFollowsAReference = interp.No
	// The panel's holdout on both halves of a prefix to a *function*, and it
	// is the same departure twice: the assignment is made to this shell
	// rather than handed to the call, so it is still there afterwards and no
	// child is ever told about it. Measured 2026-09-12 in 93u+ 2012-08-01:
	// `f(){ env | grep "^v="; }; v=1; v=9 f; echo "[$v]"` prints nothing
	// from the child and `[9]` after, where the other six print `v=9` and
	// `[1]`. It holds for a body that assigns over the name as well —
	// whatever the function leaves is what the caller reads. And the
	// attribute is taken *off* rather than merely withheld: `export v=1;
	// f(){ typeset -p v; }; v=9 f` prints a plain `v=9` here against bash's
	// `declare -x v="9"`, so a name the script had exported reaches no child
	// during the call and none after it either (#2407).
	// And `command` in front of a special builtin does **not** take that
	// persistence away here, which is where this shell parts from the other
	// two that persist anything. Measured 2026-09-18 from a script file under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C`: `s=base; s=C command :` leaves
	// `C`, `s=E command eval :` leaves `E`, and the subscripted spelling
	// `arr=(x y z); arr[1]=A command :` leaves `A`. `s=Q command true` is
	// `base`, which is the control: a regular builtin's prefix never
	// persisted, so the word is being looked through rather than ignored
	// (#3448).
	s.CommandKeepsASpecialBuiltinsPrefix = interp.Yes
	s.AssignmentPrefixPersistsAfterAFunction = interp.Yes
	// A prefix to a `function` body's own local, in front of a builtin or a
	// function, is kept and exported: `function f { typeset y=1; y=2 true;
	// typeset -p y; }; f` lists `typeset -x y=2` (#7997). See
	// Semantics.PrefixToTheCallsOwnLocalPersists.
	s.PrefixToTheCallsOwnLocalPersists = interp.Yes
	s.PrefixToAFunctionIsExported = interp.No
	// And a prefix in front of a `function`-form function belongs to the
	// call: measured 2026-09-18, `s=base; function kf { print "[$s]"; };
	// s+=5 kf` shows the body `5` — a fresh cell with nothing to append to
	// — and leaves `base` behind, where the POSIX-form `pf` above keeps the
	// 5. The same split this shell makes for a `typeset` inside the body,
	// read from the prefix's side (#3161).
	s.PrefixToAKeywordFunctionIsScopedToTheCall = interp.Yes
	// And where such a function is marked `typeset -ft`, the prefix is worked
	// through ahead of the call as a POSIX-form call's is, persisting, and
	// then again as the call's own: measured 2026-11-01, `function g { echo
	// "in x=$x"; }; typeset -ft g; x=$(echo s >&2) g; echo "after x=$x"`
	// writes `s` twice, and `n=0; x=$((n+=1)) g` shows the body `2` and
	// leaves `1` (#7092).
	s.PrefixToATracedKeywordFunctionIsWorkedTwice = interp.Yes
	// And a prefix in front of `typeset` inside such a body, which persists
	// because `typeset` is special here, is the body's own local: measured
	// 2026-10-29, `function g { echo "g v=$v"; }; function f { v=new typeset
	// y=1; echo "in v=$v"; g; }; v=old; f; echo "out v=$v"` is `in v=new`,
	// `g v=old`, `out v=old`. In front of `readonly` or `export` it stays an
	// ordinary assignment, and so does a POSIX-form body's (#7002).
	s.PrefixToALocalDeclarationIsALocal = interp.Yes
	// An array literal written as a prefix is the array: measured 2026-10-15
	// on ksh93u+, `f(){ typeset -p x; }; x=(a b) f` lists `typeset -a
	// x=(a b)` and `x=(a b) printenv x` finds no `x` (#6547).
	s.PrefixArrayLiteralIsAnArray = interp.Yes
	// A prefix in front of a POSIX-form function writes the binding the name
	// already has, elements and letters and all. Measured 2026-09-21 on
	// ksh93u+ 2012 from a script file under `env -i` with a scratch HOME:
	// `foo=(asdf fdsa); ff() { print "[${foo[*]}]"; }; foo=bar ff` shows the
	// body `[bar fdsa]`, and `typeset -u foo=abc; foo=bAr ff` lists `typeset
	// -u foo=BAR` — the case letter still folding the prefix's word. The
	// integer row is neither answer here and is not this axis: `typeset -i
	// foo=7; foo=bar ff` shows the body `bar` where every other letter is
	// kept, and hands a *child* `foo=0` where the fresh-cell column hands it
	// `foo=bar`. It wants its own measurement (#4087).
	s.AssignmentPrefixMakesAFreshCell = interp.No
	// And the prefix of an external command is expanded in its child, so a
	// side effect in it never reaches this shell: measured 2026-10-16, `i=1;
	// y=$((i++)) /usr/bin/true; echo $i` is 1 (#6784).
	s.PrefixExpandsInTheExternalCommandsChild = interp.Yes
	// But a prefix that persists makes a name carrying a numeric or width
	// letter a plain scalar, export and all: measured 2026-10-16, `typeset -i
	// v=1; v=2+2 :; typeset -p v` is `v=2+2` (#6750).
	s.PersistingPrefixMakesATypedNameAPlainScalar = interp.Yes
	// The same direction at a builtin, and the same reading: a prefix is an
	// ordinary assignment to this shell, so a name that had the export
	// attribute *loses* it for the length of the command. `export z=1; z=2
	// typeset -p z` reads a bare `z=2` here against bash's `declare -x z="2"`,
	// and the child of `z=2 eval env` is told nothing. Measured 2026-09-16 in
	// 93u+ 2012-08-01 (#3437).
	// The prefix is worked through before the redirections are opened, as in
	// bash: measured 2026-09-18, `w=$(echo S >&2) f > /nope/x` writes `S` and
	// then `cannot create` (#3449).
	// …and only where the assignment is a real store: an external command and
	// a regular builtin open the redirections first here, which is exactly
	// the set whose prefix this shell does not keep. Measured 2026-09-18 —
	// `f` and `eval :` write their letter, `/usr/bin/true`, `true` and
	// `print` write none.
	s.PrefixExpandedBeforeTheRedirections = interp.PrefixExpandedBeforeRedirectionsWhereItPersists
	// And stored there too, as the plain assignment it is: measured
	// 2026-11-02, `x=0; x=5 f >/nope/x; echo $x` writes the complaint and
	// then 5, `x=5 : >/nope/x` leaves 5 for an EXIT trap, and `x=0; x=5 f
	// >out_$x` writes `out_5` (#6986).
	s.PersistingPrefixStoredBeforeTheRedirections = interp.Yes
	// And a declaration's operands, in the cell the declaration makes, with
	// only the attributes left behind them: measured 2026-12-28, `x=0;
	// command typeset x=1 >/nope/x; echo $x` is 1, `command typeset -A
	// m=(p=1) >/nope/x` leaves the table and `command typeset -i n=1+1
	// >/nope/x` leaves `n=1+1` (#8053). `export` too, and an export letter
	// over a compound stores the whole line before the utility refuses it:
	// `command export c=(a=1) d=2` leaves both, d exported (#8064).
	s.DeclarationStoredBeforeTheRedirections = interp.Yes
	// But every word is expanded before a redirection opens: measured
	// 2026-12-28 on ksh93u+, `typeset c=$((1/0)) 2>/dev/null` writes the
	// complaint and `typeset c=$(echo s >&2) 2>/dev/null` writes `s` (#8089).
	s.RedirectionsOpenAtADeclarationsFirstAssignment = interp.No
	// A declaration's plain words expand ahead of its assignment operands
	// and its prefix, wherever each is written: measured 2026-12-28 on
	// ksh93u+, `typeset c=$(echo A >&2) $(echo W >&2)w` writes W then A, as
	// `typeset $(echo W >&2)w c=$(echo A >&2)` does (#8100).
	s.DeclarationPlainWordsExpandFirst = interp.Yes
	// A prefix's trace follows the command's redirections: measured
	// 2026-12-28 on ksh93u+, `set -x; v=$(echo t >&2) true 2>err` writes
	// `+ echo t` and `+ v=''` to err (#8099).
	s.PrefixTraceStaysAheadOfTheRedirections = interp.No
	// Whether a command's trace line waits for its redirections. See
	// interp.Semantics.TraceLineFollowsTheRedirections (#5547).
	s.TraceLineFollowsTheRedirections = interp.No
	// See interp.Semantics.TraceRedirectionsOnALineOfTheirOwn (#5558).
	s.TraceRedirectionsOnALineOfTheirOwn = interp.Yes
	// ksh93 writes an assignment's line once it is made (#5546).
	// See interp.Semantics.TraceLineFollowsTheStore.
	s.TraceLineFollowsTheStore = interp.Yes
	// And the prefix is worked through before a declaration utility's operand
	// too, which is a separate measurement rather than the same one read
	// again: measured 2026-09-19, `PRE=$(echo PRE >&2) export s=$(echo OP
	// >&2)` writes `PRE` and then `OP`, and so does the same line with
	// `typeset a=($(echo OP >&2))` — a utility this shell does not keep a
	// prefix for, so the split above is not what decides it (#3814).
	s.PrefixExpandedBeforeADeclarationsOperand = interp.Yes
	// And a failure that ends the shell leaves the entries already assigned:
	// measured 2026-10-30, `trap 'echo $v' EXIT; v=old; v=new w=${q?boom} :`
	// writes `new` (#7004).
	s.PrefixEntriesStayWhenAFailureEndsTheShell = interp.Yes
	// And so does one an interactive shell carries on past, in front of a
	// special builtin or a function: measured 2026-11-02 under `-i` with the
	// script on standard input, `v=old`, then `v=new w=${q?boom} :`, then
	// `echo "v=$v"` writes `v=new` (#7098).
	s.PrefixEntriesStayWhenAnInteractiveShellCarriesOn = interp.Yes
	// Off at every builtin but `export`, which exports its own prefix as it
	// is assigned and leaves it exported: measured 2026-10-30, `v=old;
	// v=new export y=1; printenv v` is `new`, and `v=new w=$(printenv v)
	// export y=1` leaves `w=new` (#7003).
	s.PrefixExportAtABuiltin = interp.PrefixExportAtABuiltinOffExceptAtExport
	// And a listing with no operand walks the **environment** the command
	// was handed, so the prefix's entry is in it and counts as exported
	// whatever that row just did to the attribute: `m=1; m=9 export -p`
	// writes `export m=9` for a name nothing ever exported, on the same line
	// whose `m=9 typeset -p m` writes the unexported `m=9`. Measured
	// 2026-09-18 (#3446).
	s.PrefixInAWholeTableListing = interp.PrefixInAWholeTableListingIsTheCommandsEnvironment
	// Nothing to keep: a prefix persists on a special builtin here by the
	// axis above, and `typeset` keeps it too — `x=1; x=2 typeset x` reads `2`
	// and so does `i=2 typeset -i i`, whatever letters are written. So every
	// row the promoting shell is measured on already reads the prefix's value
	// here, for a reason that is not this one (#3437).
	s.DeclarationPromotesThePrefixEntry = interp.No
	// A subscripted name in a prefix writes the element, and the write is
	// given back exactly where a scalar prefix's is: `arr=(x y z); arr[1]=P
	// read -r j </dev/null` leaves `x` here and `P` in zsh, while a function,
	// `:` and `eval` keep it in both. Measured 2026-09-16 on ksh93u+
	// 2012-08-01 (#3433).
	s.SubscriptedAssignmentPrefix = interp.SubscriptedPrefixStoresTheElement
	s.SubscriptedPrefixIsTakenBack = interp.Yes
	// And a program behind an element write is handed the array's name,
	// with what the array reads as once the prefix is written: measured
	// 2026-12-25, `b=(x y z); b[1]=Z /usr/bin/printenv b` is `x`, `b[0]=Z`
	// is `Z`, and `typeset -A h=([k]=v [j]=w); h[j]=Z /usr/bin/printenv h`
	// is `Z`, with nothing exported afterwards (#7669).
	s.SubscriptedPrefixHandsAProgramItsArray = interp.Yes
	// And the element a regular builtin is handed is one of a fresh indexed
	// array in the builtin's own scope, not the shell's: with `typeset -A a;
	// a[z]=old`, `set -x; a[k]=1 echo hi` writes `+ a[0]=1`, `a["p q"]=1
	// echo hi` is an arithmetic syntax error that costs the command, and the
	// table is `([z]=old)` after both. Measured 2026-11-02 on ksh93u+
	// 2012-08-01 (#6982).
	s.SubscriptedPrefixToABuiltinIsAFreshArray = interp.Yes
	s.PrefixRefusalFatality = interp.PrefixRefusalFatalOnASpecialBuiltinOrFunction
	s.PrefixRefusalCostsTheCommand = interp.Yes
	// The attribute cannot come off, though, which is where this shell parts
	// from zsh and why the two are separate questions: `typeset +r x` on a
	// frozen name is `typeset: x: is read only` and ends the script.
	s.ReadonlyAttributeCanBeRemoved = interp.No
	s.DeclaredNameWithoutValueIsEmpty = interp.No
	// And nothing is recorded either: `typeset xyz; typeset -p xyz` writes
	// nothing at 0 and a bare `typeset` does not name it. An *attributed*
	// valueless operand does list — `typeset -i xyz` comes back as itself —
	// so this is the unattributed one alone. Measured 2026-09-15 on ksh93u+
	// under `env -i PATH=/usr/bin:/bin` (#2999).
	s.ValuelessDeclarationRecordsTheName = interp.No
	// Nor by the other route, and that is measured rather than argued from
	// this shell's lack of a `local`: `function f { typeset v; unset v;
	// typeset -p v; }` is the spelling that scopes here, it reaches the
	// route, and it writes nothing at 0 — with `${v-UNSET}` firing its
	// default inside the call and the outer value back after it, so the
	// shadow really is standing. Measured 2026-09-27 on ksh93u+ under
	// `env -i PATH=/usr/bin:/bin`, from a file (#4787).
	s.UnsetOfALocalRecordsTheName = interp.No
	// Either answer is right here: this shell says nothing at 0 for a name
	// it has never heard of either, so the missing-name route and the
	// silent one meet. `No` is the one that says what it holds.
	s.ValuelessRecordIsStillAName = interp.No
	// Either answer again, and for the same reason: `unset RANDOM; typeset
	// -p RANDOM` is nothing at 0 here and so is a name nothing has heard of,
	// so the silent route and the missing-name route meet. `No` is what it
	// holds. Measured 2026-09-27 on ksh93u+ (#4896).
	s.RemovedShellOwnParameterIsStillAName = interp.No
	// A table the letters merely declared *is* among the names a prefix
	// listing comes to: `typeset -A q1; typeset -a q2; echo "[${!q@}]"` is
	// `[q1 q2]` here, where bash 5.3 answers `[]`. Measured 2026-09-16 on
	// ksh93u+ under `env -i PATH=/usr/bin:/bin LC_ALL=C`, from a file.
	s.PrefixListingNamesADeclaredOnlyCompound = interp.Yes
	// And an array with no elements is unset to the `-`/`+` test, as it is
	// in bash: `set -A e; echo "[${e[@]+S}]"` is `[]` and `${e[@]-D}` is
	// `[D]`. Measured with `set -A` rather than `e=()`, which this shell
	// reads as a compound variable — the confound
	// Semantics.UnsetNameAtIsOneEmptyField records. 2026-09-16 on ksh93u+
	// (#2298).
	s.EmptyArrayIsSet = interp.No
	// And `[[ -v a[@] ]]`, set from this shell's *table* row: measured
	// 2026-09-18, `typeset -A n; n[k]=v; [[ -v n[@] ]]` is false, so the
	// subscript names an element and the key `@` is not one. The indexed rows
	// are not modeled — this shell evaluates an array subscript
	// arithmetically and `[[ -v e[@] ]]` is `@: arithmetic syntax error`,
	// which ends the script — so what is answered here is the half that can
	// be asked (#3436).
	s.ConditionWholeArraySubscript = interp.ConditionWholeArraySubscriptIsArithmetic
	// The colon-less `${a[i]?word}` reaches only the element a bare read of
	// the name means here: with `a=(x y z)`, `${a[9]?m}`, `${nope[1]?m}` and
	// `${m[q]?m}` on a declared table are all `[]` at 0, where bash 5.3.20
	// and zsh 5.9.2 refuse all three. `${nope?m}` and `${nope[0]?m}` are the
	// controls and refuse here too — so the operator is aimed rather than
	// switched off by brackets — and `${a[9]-D}` and `${a[9]+S}` are the
	// sharper ones: those two do see the missing element, in this column as
	// in the others. Measured 2026-09-18 on ksh93u+ 2012-08-01 under
	// `env -i HOME=… PATH=/usr/bin:/bin LC_ALL=C`, from a script file with
	// each row in a subshell (#3241).
	s.ErrorOperatorSeesOnlyTheBareElement = interp.Yes
	// And when the subscript of `${x[sub]?word}` or `${x[sub]:?word}` came
	// to that bare element, it is evaluated again, and a second answer
	// naming any other element is refused outright with the subscript as
	// written: `i=0; : ${x[i++]:?}` is `x[i++]: parameter not set` with
	// `i=2`, even over `x=(a b c)`, where `i=0; : ${x[i]:?}` is
	// `x: parameter not set` and `i=5; : ${x[i++]:?}` leaves `i=6`.
	// Measured 2026-12-25 on ksh93u+ 2012-08-01 under `-c` (#7197).
	s.ErrorOperatorReadsABareSubscriptAgain = interp.Yes
	// The same second read under `=` and `:=`, ending in `bad substitution`
	// rather than `parameter not set` — `i=0; echo ${x[i++]:=v}` is
	// `${x[i++]:=v}: bad substitution` at 1 with `i=2`, over `x=(a b c)` as
	// well — and a read that landed anywhere else is stored to where it
	// landed, without evaluating the brackets again: `i=1; echo
	// ${x[i++]:=v} $i` is `v 2` with `[1]=v`, where bash 5.3.20 and zsh
	// 5.9.3 leave `i=3`. Measured 2026-12-25 on ksh93u+ 2012-08-01 under
	// `-c` (#7652).
	s.AssignOperatorStoresWhereTheReadLanded = interp.Yes
	// And the **colon** form of the same operator tests the array's first
	// element alone, however many non-empty elements follow it:
	// `a=("" c); "${a[@]:-x}"` is `[x]` and `"${a[@]:+y}"` is `[]`, where
	// bash 5.3.20 and zsh 5.9.2 both keep the two elements. `b=(c "")` is
	// the control and is `[c][]` in every column. The `[*]` spelling answers
	// with the `[@]` one here, which is where it parts from zsh. Measured
	// 2026-09-18 on ksh93u+ 2012-08-01 under `env -i HOME=…
	// PATH=/usr/bin:/bin LC_ALL=C`, from a script file (#3425).
	s.WholeArrayColonTest = interp.WholeArrayColonTestReadsTheFirstElement
	// A keyword-defined function's `typeset -x` is local like any other
	// declaration; the POSIX-style function that leaks it has no scope to
	// leak out of, which TypesetLocalNeedsKeywordFunction already answers.
	s.ExportLetterDeclaresAGlobal = interp.No
	// A valueless `typeset` of a standing name is silent here.
	s.ValuelessDeclarationOfAHeldNameListsIt = interp.No
	// And a plain word over a name holding an array is taken.
	s.ScalarOverACompoundIsAnInconsistentType = interp.No
	// An array letter given a plain word: see
	// interp.Semantics.ArrayLetterWithAWordDeclaresAScalar (#5630).
	s.ArrayLetterWithAWordDeclaresAScalar = interp.Yes
	// A plus-only line's value, and the letters it takes off: see
	// interp.Semantics.PlusLetterComesOffAfterTheValueLands (#5663).
	s.PlusLetterComesOffAfterTheValueLands = interp.Yes
	// A `-p` listing whose first option word is plus-signed: see
	// interp.Semantics.PlusSignedPrintListsNoValues (#5642).
	s.PlusSignedPrintListsNoValues = interp.Yes
	// A frozen name refuses a declaration's array literal here, which is the
	// answer every column but one gives: measured 2026-09-12, `readonly q=1;
	// typeset -g q=(b)` is `q: is read only` at 1, where zsh replaces the
	// scalar with an array and carries on.
	s.ArrayLiteralOperandRetypesAFrozenScalar = interp.No
	// A declaration's value that came out as `( … )` stays the characters
	// here. Measured 2026-09-21 under `env -i` on ksh93u+, `typeset -a
	// a="(1 2)"` then `echo "n=${#a[@]} zero=[${a[0]}]"` is `n=1
	// zero=[(1 2)]`, and `typeset -A m="([k]=v)"` lists as
	// `typeset -A m=([0]='([k]=v)')` — one element holding the text, with no
	// diagnostic either way (#2298).
	s.DeclarationRereadsAParenthesizedValue = interp.No
	// The letter half of the same rule, and the same answer — which is the
	// column #2539 was filed not knowing, since the word `integer` is this
	// shell's own and nothing had asked it. Measured 2026-09-12 under
	// `env -i` on ksh93u+, `readonly q=1; typeset -i q=4` is `q: is read
	// only` and so are the `-F` and `export -i` spellings, with the name
	// left at 1 (#2539).
	s.NumericTypeLetterRetypesAFrozenName = interp.No
	// The valueless half is the other way, and that is the split: a letter
	// alone over a frozen name is taken here, silently and at 0. Measured
	// 2026-09-13 under `env -i` on ksh93u+, `readonly q=1; typeset -i q`
	// lists `typeset -r -i q=1` and `typeset -u q` lists `typeset -r -u
	// q=1`, where bash 5.3 refuses both (#2561).
	s.AttributeOverAFrozenNameIsRefused = interp.No
	// But the same letter over a frozen name holding **nothing** is
	// refused: measured 2026-09-20, `readonly c; typeset -i c` is
	// `typeset: c: is read only` at 1 and the script ends, where the same
	// line after `c=1; readonly c` is taken in silence. The complement of
	// the axis above rather than a restatement of it — `typeset -u c` and
	// `typeset -a c` are taken over the valueless frozen name, so it is the
	// type letters alone (#3937).
	s.TypeLetterOverAFrozenNameWithNoValueIsRefused = interp.Yes
	// And the mirror of it: a keyed cell over a frozen name that *does*
	// hold a value. Measured 2026-09-20, `c=1; readonly c; typeset -A c`
	// and the same with `-C` are `typeset: c: is read only` at 1 and the
	// script ends, where `typeset -a c` and `typeset -i c` beside them are
	// taken — an indexed array can keep the scalar and a keyed cell cannot
	// (#3965).
	s.KeyedLetterOverAFrozenNameHoldingAValueIsRefused = interp.Yes
	// An exported name whose declaration named a numeric type reaches a
	// child as `0`, even though the shell itself reads the name as unset:
	// `typeset -ix Z; env` hands over `Z=0` where `${Z+set}` is empty.
	s.NumericTypeWithNoValueReachesAChildAsZero = interp.Yes
	// So is a type letter with an array literal: `typeset -ia z=(1 2)` is
	// `typeset -a -i z=(1 2)`, and `typeset -Fa z=(1 2)` is the float
	// spelling of the same line.
	s.TypeLetterAndAnArrayLiteralIsAnInconsistentType = interp.No
	// A container letter and a numeric one stand together: `typeset -ia z` is
	// `typeset -a -i z`, an array of integers.
	s.NumericAttributeReplacesTheArrayAttribute = interp.No
	// But an array literal *assigned* to a name the array letter was never
	// written for re-creates it, dropping the letter and storing the words
	// unread: `typeset -i a; a=(5+5 6+6)` is `typeset -a a=(5+5 6+6)`, where
	// `typeset -a -i c; c=(5+5 6+6)` is `typeset -a -i c=(10 12)`.
	s.ArrayLiteralOverANameNotDeclaredAnArrayStartsItOver = interp.Yes
	// An **append** over the same name keeps it, which is the half that
	// makes the two separate axes: `typeset -i p=3; p+=(5+5)` is `typeset -a
	// -i p=(3 10)`, the scalar promoted and the join evaluated.
	s.AppendedArrayLiteralOverANameNotDeclaredAnArrayStartsItOver = interp.No
	// A name carries one letter saying what its values are, and the last one
	// written speaks: `typeset -l z; typeset -i z` is `typeset -i z=1`, and
	// `typeset -i y; typeset -l y` is `typeset -l y=1`. This is the one
	// column that answers both directions yes.
	s.NumericAttributeReplacesTheCaseAttribute = interp.Yes
	// Within one declaration both case letters record beside the numeric one
	// alike. Measured 2026-09-12, `typeset -li v=4` lists `typeset -l -i
	// v=4` and `typeset -ui v=4` lists `typeset -u -i v=4` — which is also
	// what this shell's own `integer` word lists as, since it is `typeset
	// -li` (#2541).
	s.UpperCaseLetterBesideANumericTypeLetterRecordsNothing = interp.No
	// And two case letters on one declaration do not cancel here: the later
	// one wins and folds. Measured 2026-09-12, `typeset -lu z=Ab` reads `AB`
	// and `typeset -ul z=Ab` reads `ab` (#2541).
	s.TwoCaseLettersOnOneDeclarationCancel = interp.No
	// And the listing of the two letters is kept apart from their fold: see
	// interp.Semantics.CaseListingAndFoldAreSeparate (#5671).
	s.CaseListingAndFoldAreSeparate = interp.Yes
	s.CaseAttributeReplacesTheNumericAttribute = interp.Yes
	// But an attribute added to a name that already holds a value re-reads
	// that value at once: `FOO=bar; typeset -i FOO` stores 0 over the text,
	// and `d=MiXeD; typeset -u d` stores MIXED. bash waits for the next
	// assignment.
	s.AttributeRereadsTheValueItFinds = interp.Yes
	s.InheritedValueSurvivesADeclaredType = interp.No
	s.CompoundElementsGoThroughTheAttribute = interp.Yes
	// And an element a float table gains after its letter is listed at a
	// precision of 0 of its own, which a read does not see: measured
	// 2026-12-25, `typeset -F2 -A m; m[a]=1.256` lists `([a]=1)` while
	// `${m[a]}` is `1.26`, and `typeset -p 'm[a]'` is `typeset -F 0
	// m[a]=1`. An element standing when the letter arrived keeps the
	// name's precision (#7668).
	s.KeyedFloatElementIsListedAtPrecisionZero = interp.Yes
	// The case attributes fold on the way in here as they do in bash, and
	// the listing writes what the store holds: `typeset -l lo=AB` is
	// `typeset -l lo=ab`.
	s.CaseAttributeFoldsWhenRead = interp.No
	s.CompoundAttribute = interp.CompoundAttributeFoldsEveryElement
	// The two array letters answer the converse differently here, which is
	// the whole reason it is two axes. `b=1; typeset -a b` converts nothing
	// and records nothing — `typeset -p b` is `b=1`, and a bare `typeset -a`,
	// which lists every name carrying the attribute, prints nothing — while
	// `a=1; typeset -A a` is `typeset -A a=([0]=1)`. Measured 2026-09-08.
	//
	// Staying a scalar is invisible to `${b[0]}` and `${#b[@]}` in this
	// shell, because a scalar answers both as an array of one would; the
	// listing is what tells it from bash's promotion, and a one-element array
	// of this shell's own making does carry the letter — `b=(1)` lists as
	// `typeset -a b=(1)`.
	// The kind letters accumulate, and this shell writes them both out:
	// measured 2026-09-27 on ksh93u+ 2012-08-01, `typeset -i q; typeset -a q`
	// lists `typeset -a -i q`. See
	// interp.Semantics.KindLetterReplacesTheKind (#4881).
	s.KindLetterReplacesTheKind = interp.No
	s.ScalarUnderAnArrayDeclaration = interp.ScalarUnderACompoundStaysAScalar
	s.ScalarUnderATableDeclaration = interp.ScalarUnderACompoundBecomesTheFirstElement
	// A name holding a compound reaches a child as its **first value**:
	// measured 2026-09-12, `typeset -x a=(p q)` puts `a=p` in a child's
	// environment and an exported table puts its first value there. The
	// only column that hands a child anything for a compound (#1380).
	s.ExportedCompoundReachesAChildAsItsFirstValue = interp.Yes
	// And a subscripted operand's letters land on the name: `typeset -x
	// a[1]=v` lists `typeset -x -a a=([1]=v)` here (#1380).
	s.SubscriptedOperandCarriesTheAttributes = interp.Yes
	// `a=(1 2); a+=x` is `typeset -a a=(1x 2)`: the first element joined, the
	// rest standing, two elements.
	s.ScalarAppendedToAnArrayBecomesANewElement = interp.No
	// `a=(1 2 3); a=x` is `typeset -a a=(x 2 3)`: the first element
	// written and the array kept, and `m=x` over a table is
	// `typeset -A m=([0]=x [k]=v)`.
	s.ScalarAssignedOverACompoundReplacesTheName = interp.No
	// An array holding the scalar a plain store gave it: see
	// interp.Semantics.ScalarHeldUnderTheArrayLetterListsAsAScalar (#5643).
	s.ScalarHeldUnderTheArrayLetterListsAsAScalar = interp.Yes
	// And nothing refuses the store ahead of that. Measured 2026-09-26 on
	// ksh93u+ 2012-08-01, `typeset -A h=([one]=1); h=string; typeset -p h` is
	// `typeset -A h=([0]=string [one]=1)` at 0 with the line after it run,
	// and `h+=string` answers the same — which is the row `ksharrays` was
	// found to be a faithful copy of on the append beside this one. See
	// Semantics.ScalarStoredOverATableIsRefused.
	s.ScalarStoredOverATableIsRefused = interp.No
	s.ArrayLiteralAssignmentStartsTheNameOver = interp.Yes
	// echo reads -n and -e; a word carrying -E is an operand. \e expands,
	// \x does not.
	s.EchoOptions = "ne"
	// `\E` is the escape character here and `\e` is two characters — the
	// opposite of zsh, which is why one axis could not answer for both.
	// No `\u` and no `\U`: `echo 'a\u0041Z'` writes the characters as they
	// stand in 93u+, where the two shells that have the escape write `aAZ`.
	s.EchoExpandsUnicodeEscapes = interp.No
	s.EchoExpandsEscEscape = interp.No
	s.EchoExpandsCapitalEscEscape = interp.Yes
	// read takes -r and -s plus -A, whose array is the first operand where
	// bash's -a takes it as the option's argument, and the same -d, -n, -N,
	// -t and -u. -p is a bare flag naming the coprocess as the source —
	// not bash's prompt — and there is no coprocess to name: ksh93's `|&`
	// is not in this grammar, so the letter always answers `no query
	// process` and 1, the variables untouched. A short -n is a success
	// here; a short -N reports 1 and leaves the variable empty.
	// unanswered ReadEchoLettersWriteTheValues: neither letter is in the set
	// above, so the axis has no site here. Measured 2026-09-28 on ksh93u+
	// 2012-08-01, `read -e v` and `read -E v` are both `unknown option`
	// with the usage line after them, at 2 (#4963).
	s.ReadOptions = "rspAd:n:N:t:u:"
	// Measured 2026-10-01: `read` drops a NUL; a command substitution ends its value at the first one. See Semantics.NulInAValue.
	s.NulInAValue = interp.NulCutInASubstitution
	// ksh93 takes `-n` and refuses `-m`, with its own usage line after it.
	s.UnsetOptions = "vfn"
	// `readonly` keeps POSIX's single letter, and this shell says so
	// itself: measured 2026-09-12, `readonly -a zz` is `readonly: -a:
	// unknown option` followed by `Usage: readonly [-p] [name[=value]...]`.
	// `-A`, `-f` and `-n` are refused the same way. It is the reason
	// ReadonlyRecordsTheCompoundAttribute is not answered here — the letter
	// that raises the question does not exist, so the axis cannot be
	// reached rather than being left undecided (#2277).
	// unanswered ReadonlyReferenceLetter: `readonly -n` is refused here, so
	// the letter never reaches the axis. Measured 2026-09-18 under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C`: `readonly -n zz` is `readonly: -n: unknown option`
	// with the builtin's usage block.
	//
	// ReadonlyOptions has no `n`, which is what keeps the question off
	// this column rather than answered wrongly.
	s.ReadonlyOptions = "p"
	// `readonly` in a `function`-defined function freezes a local of its
	// own and gives the value to the caller. Measured 2026-10-15 under
	// `env -i PATH=/usr/bin:/bin`, `-c`: `function f { readonly x; }; f;
	// x=1` takes the write, and `x=0; function f { readonly x=5; echo
	// "${x-u}"; }; f; echo $x` writes `u` and then `5` (#6466). See
	// Semantics.ReadonlyFreezeStaysWithTheCall.
	s.ReadonlyFreezeStaysWithTheCall = interp.Yes
	// Measured 2026-09-12: `x=1; unset -n x` leaves `x` gone at 0, which is
	// what `unset x` does — the letter changes nothing for a name that is not
	// a reference, where bash removes nothing at all (#932).
	s.UnsetReferenceLetterRemovesANonReference = interp.Yes
	// A name reference that would reach itself is refused at the
	// *declaration* here, however long the loop. Measured 2026-09-15 on
	// ksh93u+, `env -i` with a scratch HOME: `typeset -n r=r` and the pair
	// `typeset -n a=b; typeset -n b=a` are both `typeset: …: invalid self
	// reference` at 1 — the second on the declaration that closes the loop —
	// where bash makes the pair and warns at the read. See
	// Semantics.NamerefCycleIsRefused.
	s.NamerefCycleIsRefused = interp.Yes
	// And a write that would aim a reference at a word that is no name ends
	// the shell, whichever route made it. Measured 2026-11-01 on ksh93u+
	// 2012-08-01 from script files: `typeset -n m; m=1` and `x=0; typeset -n
	// m=x; for m in 1; do :; done` each write `p.sh: line 1: 1: invalid
	// variable name` and the next line never runs; inside `( … )` only the
	// subshell ends (#7085). See interp.Semantics.RefusedReferenceAimIsFatal.
	s.RefusedReferenceAimIsFatal = interp.Yes
	// And the array refusal comes **before** both of those, on a name that
	// really holds an array rather than one merely carrying the attribute:
	// measured 2026-09-16 on ksh93u+, `r=(a b); typeset -n r='not a name'`
	// and `r=(a b); typeset -n r=r` are both `r: reference variable cannot
	// be an array`, while a bare `typeset -a r` — which this shell's own
	// listing writes with no `=` after it — takes `typeset -n r=v` at 0.
	// The associative attribute does make an object, `typeset -A m=()`, and
	// is refused (#3103).
	s.NamerefArrayRefusal = interp.NamerefArrayCheckedFirstOnTheContents
	// And a declaration operand carrying a **subscript** leaves the
	// reference standing: measured 2026-09-23 on ksh93u+, `array=(p q);
	// typeset -n xref=array; typeset -a xref[1]=one` writes through it and
	// leaves `typeset -a array=(p one)` with `xref` still the reference,
	// where bash takes the attribute off and lands the element on `xref`.
	// A reference with nothing to point at has no name for the element and
	// is `xref: no reference name`, which ends the script at 1 — the
	// ordinary cost of an unaimed use here (#4178).
	s.NamerefDroppedByASubscriptedOperand = interp.No
	// And an array letter over an unaimed reference leaves both letters
	// standing here: measured 2026-09-22 on ksh93u+, `typeset -n foo;
	// typeset -a foo` lists `typeset -n -a foo` and `foo[0]=7` is then
	// `foo: no reference name` — the name is still a reference and the
	// write has nowhere to go. bash drops the reference instead. See
	// Semantics.ArrayLetterOverAnUnaimedReferenceDropsIt.
	s.ArrayLetterOverAnUnaimedReferenceDropsIt = interp.No
	// And the `n` letter is read **alone** or not at all. Measured
	// 2026-09-18 on ksh93u+ 2012-08-01, `env -i` with a scratch HOME, from
	// a file: `typeset -n r=v` is the reference at 0, while `-rn`, `-ni`,
	// `-nx`, `-nu`, `-na`, `-nl`, `-nt`, the two-word `-n -i` and `-i -n`,
	// and even `+n -i` are each the builtin's bare usage block at 2 with
	// the script ending there. `typeset -Q r=v` is the control: an option
	// this shell has not got writes `typeset: -Q: unknown option` in front
	// of the same block, and the pair writes no such line — the parser is
	// refusing the company rather than a letter (#3171).
	s.NamerefLetterStandsAlone = interp.Yes
	// And the target is settled **at the declaration**: measured 2026-09-18,
	// `a=(x y z); i=2; typeset -n r=a[i]` lists `typeset -n r='a[2]'` and
	// goes on reading `z` after `i=0`, `typeset -n s=u; typeset -n s2=s`
	// lists `s2=u` and stays there when `s` is re-aimed, and `typeset -n
	// r=a[@]` is `@: arithmetic syntax error` with the script ending —
	// because `@` is not an expression and this shell has no target text to
	// keep (#3124, #3172).
	s.NamerefTargetResolvedWhenAimed = interp.Yes
	// And a refusal through a reference names the cell the write would have
	// landed in, whether or not the declaration carried a value: measured
	// 2026-09-18, `u=1; readonly u; typeset -n s=u; typeset s=9` is `u: is
	// read only` here (#3173).
	s.DeclarationThroughAReferenceNamesTheOperand = interp.No
	// The element and array writes beside it, measured 2026-10-16 (#6763): see
	// interp.Semantics.ContainerWriteThroughAReferenceNamesTheReference.
	s.ContainerWriteThroughAReferenceNamesTheReference = interp.No
	// And a `function` body's declaration through its own reference writes
	// the target the reference reaches rather than a local of it: measured
	// 2026-11-02, `x=0; function f { typeset -n m=x; typeset m=3; }; f`
	// leaves `x=3` (#7352). See
	// interp.Semantics.DeclarationThroughAReferenceMakesTheTargetLocal.
	s.DeclarationThroughAReferenceMakesTheTargetLocal = interp.No
	// A value written to a reference whose chain ends at one aimed at nothing
	// aims that one: measured 2026-11-02, `typeset -n m; typeset -n l=m; l=y`
	// lists `typeset -n m=y` and traces `+ m=y` (#7114). See
	// interp.Semantics.ValueThroughAReferenceAimsTheUnaimedEnd.
	s.ValueThroughAReferenceAimsTheUnaimedEnd = interp.Yes
	// And a `function` body's own unaimed reference, named like a global,
	// takes no aim at anything of the call's own: measured 2026-12-27, `x=5;
	// function f { typeset -n x; x=nosuch; }; f` is `x: global reference
	// cannot refer to local variable` and the call ends at 1 (#7951). See
	// interp.Semantics.GlobalNamedReferenceAimsOnlyOutward.
	s.GlobalNamedReferenceAimsOnlyOutward = interp.Yes
	// And a program's prefix that would aim that reference at the call's
	// own is refused, the program not run and the status 1: measured
	// 2026-12-28, `x=5; function f { typeset -n x; x=x /bin/echo RAN; echo
	// st=$?; }; f` (#8004). See
	// interp.Semantics.ProgramsPrefixAimingTheCallsOwnReferenceIsRefused.
	s.ProgramsPrefixAimingTheCallsOwnReferenceIsRefused = interp.Yes
	// And a plain `unset` of a `function` body's own self reference removes
	// the shell's own name and leaves the reference aimed: measured
	// 2026-12-27, `x=5; function f { typeset -n x=x; unset x; x=9; }; f; echo
	// ${x-unset}` prints 9, and without `x=9` prints `unset` (#7961). See
	// interp.Semantics.UnsetThroughASelfReferenceReachesTheShellsOwnName.
	s.UnsetThroughASelfReferenceReachesTheShellsOwnName = interp.Yes
	// And a write through a reference aimed at that self reference lands
	// there too: measured 2026-12-27, `x=5; function f { typeset -n x=x;
	// typeset -n z=x; z=3; }; f; echo $x` prints 3 (#7979). See interp.
	// Semantics.WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName.
	s.WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName = interp.Yes
	// And a bare `typeset -n m` over an aimed `m` declares what `m` reaches:
	// measured 2026-11-02, `x=0; typeset -n m=x; typeset -n m` is `typeset: 0:
	// invalid variable name` and the shell ends (#7115). See
	// interp.Semantics.BareReferenceLetterFollowsTheReference.
	s.BareReferenceLetterFollowsTheReference = interp.Yes
	// And an element written through a reference aimed at an element is the
	// chain the two subscripts spell: measured 2026-11-02, `typeset -A a;
	// typeset -n e='a[x]'; e[k]=1` lists `typeset -A a=([x]=(1) )` and traces
	// `+ a[x][0]=1` (#7113). See
	// interp.Semantics.ElementWriteThroughAnElementReferenceNests.
	s.ElementWriteThroughAnElementReferenceNests = interp.Yes
	// Measured 2026-10-16 (#6781): see
	// interp.Semantics.DeclarationOperandSplitsAfterTheSubscript.
	s.DeclarationOperandSplitsAfterTheSubscript = interp.Yes
	// And `export` and `readonly` over a reference aimed at one **element**
	// are taken in silence, with the letter on the container: measured
	// 2026-09-20 on ksh93u+, with `a=(p q r); nameref b='a[1]'`, `export b=Z`
	// is 0, leaves `a` as `p Z r` and lists `typeset -x -a a`, and `readonly
	// b=Y` leaves `p Y r` with `a` frozen — a later `a[2]=N` is `a: is read
	// only`. A table answers the same way, `typeset -x -A m` (#3881).
	s.ExportOrReadonlyTakesAReferenceToAnElement = interp.Yes
	s.ReadZeroTimeout = interp.ReadZeroTimeoutTakesWhatIsWaiting
	// The array letter with no name to apply to is not an array at all
	// here: measured 2026-09-26 on ksh93u+ 2012-08-01, `read -A <<<'a b c'`
	// leaves `typeset -p REPLY` saying `REPLY='a b c'` — one scalar holding
	// the line, as a bare `read` leaves — with `${#REPLY[@]}` at 1, and a
	// pre-set `reply` untouched. `reply` is zsh's parameter and not one this
	// shell has ever heard of.
	s.ReadArrayDefault = interp.ReadArrayDefaultIsAPlainRead
	// `b=(x y); read -A 'b[1]' <<< 'p q'` is `(p q)`: the element dropped and
	// the array filled from the first. See
	// interp.Semantics.ReadArrayIntoAnElementRefillsTheArray (#6869).
	s.ReadArrayIntoAnElementRefillsTheArray = interp.Yes
	// A second operand is read on rather than refused here: `read -A a b`
	// fills `a` and clears `b` at 0, where the other shell with the letter
	// declines the line. Measured 2026-09-26 on ksh93u+ 2012-08-01 (#4622).
	s.ReadArrayTakesOneNameOnly = interp.No
	s.ReadPartialCountSucceeds = interp.Yes
	// A count of zero takes nothing from the stream: after `read -n 0 v`
	// on `ab\ncd\n` the next `read` takes `ab`. What lands in v is bytes
	// that were never read, different on every run, so the value is not
	// modeled and the stream is what this answers. Measured 2026-10-31 on
	// ksh93u+ 2012-08-01. See interp.Semantics.ReadCountOfZeroIsNoCount
	// (#7036).
	s.ReadCountOfZeroIsNoCount = interp.No
	s.ReadExactCountKeepsPartial = interp.No
	// A `read -n 4 -u3` of a pipe or a fifo `exec` put at 3 answers 1 with
	// the name empty and the line still in the pipe — `cat <&3` prints it —
	// where an inherited 3, the read's own `3<&0`, -u0, -u2, -N, a plain read
	// and a regular file read it. And a `-n` read that found the end, that
	// way or really, sticks the number: every later `read -u3` answers 0
	// with nothing, until 3 is opened again. Measured 2026-10-31 on ksh93u+
	// 2012-08-01, ten runs a row. See
	// interp.Semantics.ReadCountOfAPipeExecOpenedFindsItsEnd and
	// ReadCountAtTheEndSticksTheDescriptor (#7179).
	s.ReadCountOfAPipeExecOpenedFindsItsEnd = interp.Yes
	s.ReadCountAtTheEndSticksTheDescriptor = interp.Yes
	// A NUL a counted read takes ends its value, and a `-n` read of a regular
	// file that stops on its count turns the next newline the shell holds of
	// it into a NUL: `exec 3<f; read -r -n 4 -u3 a; read -r -u3 m` over
	// `abcdef\nxyz\n` is m=efxyz. Measured 2026-12-26 on ksh93u+ 2012-08-01.
	// See interp.Semantics.CountedReadEndsItsValueAtANul and
	// CountedReadStopTurnsTheNextNewlineIntoANul (#7216).
	s.CountedReadEndsItsValueAtANul = interp.Yes
	s.CountedReadStopTurnsTheNextNewlineIntoANul = interp.Yes
	// A `read -N 4 -u3` a trapped signal gives up with `ab` taken answers 258
	// with the name empty, and the next `read -u3` has `abcd`: the shell kept
	// the two bytes, and `dd bs=1 count=2 <&3` after the give-up has what
	// came after them. Measured 2026-10-31 on ksh93u+ 2012-08-01, ten runs a
	// row. See interp.Semantics.ReadExactCountGivenUpKeepsWhatItTook (#7177).
	s.ReadExactCountGivenUpKeepsWhatItTook = interp.Yes
	s.ReadTimeoutKeepsWhatArrived = interp.No
	s.ReadTimeoutBoundsReadability = interp.No
	// The escape is a byte's here, not a character's: `read` without -r takes
	// the second byte of a multibyte character as a backslash and rescues the
	// separator behind it. Measured 2026-09-23 under `LC_ALL=zh_TW.Big5`,
	// `read a b c` over the Big5 spelling of U+03B1 followed by ` b c` — `a`
	// comes back holding the lead byte, a space and `b`, and `c` is never
	// assigned. bash 5.3.20 and zsh 5.9.2 both hand the character over whole.
	//
	// The program text is the other way round here, taken a character at a
	// time: see interp.Semantics.MultibyteCharacterIsReadWhole, which this
	// shell answers Yes by inheriting the preset.
	s.ReadTakesAMultibyteCharacterWhole = interp.No
	// typeset in a keyword function hides the caller's value, as bash's
	// local does.
	s.ValuelessDeclarationHidesTheOuterValue = interp.Yes
	s.TypesetLocalNeedsKeywordFunction = interp.Yes
	// And such a body is scoped *statically*: the name it declared is
	// visible in it and nowhere else, so a function it calls reads the
	// shell's own name and a write there changes the shell's own. ksh93's
	// alone in a panel of six. See
	// [interp.Semantics.CallerLocalsReachTheCallee] (#2865).
	s.CallerLocalsReachTheCallee = interp.No
	// And `unset PATH` on such a body's own `typeset PATH=…` stores the
	// global PATH's value in the local instead of unsetting it — PATH alone
	// of every name measured. See
	// [interp.Semantics.UnsetOfALocalPathTakesTheGlobalValue] (#7727).
	s.UnsetOfALocalPathTakesTheGlobalValue = interp.Yes
	// There is no `local` here, so this is reached only through `typeset` in
	// a keyword function — where a child is told nothing about the shadowed
	// name, as in zsh. This shell arrives at that from further away, and the
	// axis below is the rest of the road: its `typeset` takes the export
	// attribute off any name it assigns, at the top level as well as in a
	// function.
	s.LocalInheritsTheExportAttribute = interp.No
	// The unscoped half of the same behavior. `export FOO=bar; typeset
	// FOO=baz` leaves this shell holding `baz` and telling no child about
	// it, where the other two hand `baz` over; `export FOO` afterwards puts
	// the attribute back.
	s.DeclarationAssignmentResetsTheAttributes = interp.Yes
	s.FatalErrorStatusIsOne = interp.Yes
	// A loop variable that is not a name parses here and ends the script when
	// the loop is reached, at 1. The same for `select`: re-measured on 93u+
	// with stdin closed, `select $n in a b` stops the script exactly as
	// `for $n in a b` does, so the loop keyword is not an axis (#1110).
	s.ForNameWhenTheLoopRuns = interp.ForNameEndsTheScript
	// And a definition's name ends the script too, at 1 — without the
	// redirection exception the loop has, which is measured rather than
	// assumed: `function _p_${w} { :; } > mf; echo after` stops here where
	// the same shape on a `for` clause carries on.
	s.FunctionNameWhenTheDefinitionRuns = interp.FuncNameEndsTheScript
	// The one shell in the panel that reports *every* option word `set`
	// cannot use before it gives up, with a single usage block after them
	// all. The other four stop at the first, which three of them do because
	// the refusal is fatal there and the loop never reaches the second — so
	// this is a rule of its own here rather than a consequence of the
	// fatality, since this shell's refusal is fatal too and it still prints
	// both lines first (#1170).
	s.SetReportsEveryBadOption = interp.Yes
	// And not only `set`: every builtin here names each letter of a bundle
	// it does not have, with one usage block under the lot. `typeset -Uz f`
	// — which is what `autoload -Uz f` becomes through this shell's own
	// alias — says `-U` and then `-z` (#2345).
	s.BuiltinReportsEveryBadOption = interp.Yes
	// `alias` and `unalias` end the script over an option they do not have,
	// the way a special builtin does, though POSIX marks neither.
	s.AliasBadOptionFatal = interp.Yes
	// The same set bash refuses plus the pattern characters `* ? [ { }`,
	// swept over every printable ASCII character on 2026-09-12. `]` is in
	// neither set, which is what says the extra five are the pattern
	// characters rather than a bracket rule (#2413).
	s.AliasNameRefusedCharacters = "\t\n \"$&'()*/;<>?[\\`{|}"
	// And the check reaches a bare lookup too: `alias 'a$b'` is `invalid
	// alias name` here where bash answers `not found`.
	s.AliasNameCheckReachesALookup = interp.Yes
	// The script ends over it, as it does over an option this builtin does
	// not have — a separate axis, because that one is about a letter and
	// this is a different complaint with a wording of its own.
	s.AliasInvalidNameFatal = interp.Yes
	s.EarlierDeclarationLetterBlocksALaterPlus = interp.Yes
	// And the mirror, a minus word after a plus one: see
	// interp.Semantics.EarlierPlusMakesALaterLetterARemoval (#5667).
	s.EarlierPlusMakesALaterLetterARemoval = interp.Yes
	// A typed declaration whose own evaluation fails ends the script at the
	// fatal status: see interp.Semantics.DeclaredTypedValueFailureLeavesZero
	// (#5677).
	s.DeclaredTypedValueFailureLeavesZero = interp.No
	s.HeredocExpandsInTheCommandsProcess = interp.Yes
	// A `( … )`'s body is **not**, and this is the column that makes it a
	// second axis rather than a second reading of the line above. `n=0; (
	// cat ) <<END` with `$(( n+=5 ))` in it leaves `n` at 5 here and at 0 in
	// the other four — while `cat <<END` loses the write here and keeps it
	// in dash and BusyBox ash. Not "wherever the fork has happened by now"
	// either: this shell confines the same body on a pipeline element and on
	// a background command, and keeps only the one the parentheses carry
	// (#4700).
	s.HeredocBodyOnASubshellExpandsInTheSubshell = interp.No
	s.RedirectTargetExpandsInTheCommandsProcess = interp.Yes
	// A subshell's is not, and this is the column that makes that a second
	// axis: `( : ) > "${u:=made}"` leaves `u` **set** here where the same
	// target on `cat /dev/null` loses it, so the word a `( … )` is aimed at
	// is expanded out here. What contains the *failure* is this shell's own
	// rule about whose it is, which carries the row without the write going
	// with it. Measured 2026-09-26 with an external command, two commands
	// and an assignment inside the parentheses, all alike, and `( v=1 )`
	// still confining `v` (#4695).
	s.RedirectTargetOnASubshellExpandsInTheSubshell = interp.No
	// A body this shell expanded itself and could not is the *redirection's*
	// failure, so it draws the grid a file that will not open draws: `: <<END`
	// with `$(( 1/0 ))` in it ends the shell, and `read x <<END`, a function
	// and a group carry on at 1 and are caught by `||` — row for row with
	// `: < /nonexistent/f` and `read x < /nonexistent/f`. Measured 2026-09-26
	// on ksh93u+ 2012-08-01 (#4684).
	s.HeredocBodyFailureIsTheRedirections = interp.Yes
	// And so is a *target* this shell expanded itself and could not: `: <
	// $(( 1/0 ))` ends the shell, and `read x < …`, a function, a group and
	// `command : < …` all carry on at 1 and are caught by `||` — row for row
	// with `: < /nonexistent/f` and `read x < /nonexistent/f`. The only
	// column that splits this grid by the command, and the noun is a special
	// builtin rather than "a command the shell runs itself". Measured
	// 2026-09-26 on ksh93u+ 2012-08-01 (#4689).
	s.RedirectTargetFailureIsTheRedirections = interp.Yes
	s.ArithInvalidOctalDigitIsError = interp.No
	// The integer attribute has a reader of its own, and it is not the
	// arithmetic one: `$((010))` is 8 here and `typeset -i d=010` is 10.
	s.IntegerAssignmentReadsALeadingZeroAsDecimal = interp.Yes
	// And a value read *out of a name* inside an expression is the same
	// second reader: `k=010; $((k))` is 10 where `$((010))` is 8.
	s.ArithStoredValueReadsALeadingZeroAsDecimal = interp.Yes
	// A base is read in plain decimal here, padding and all — `08#7` is 7 —
	// but only two characters of it, which is as many as base 64 needs. That
	// cap is what refuses `010#5`, and it refuses `0002#11` where `02#11` is
	// 3, so it is a length rule and not one about the zero.
	s.ArithBaseMayHaveALeadingZero = interp.Yes
	s.ArithBaseIsAtMostTwoDigits = interp.Yes
	s.ArithBaseZeroReadsTheDigitsAsWritten = interp.No
	// And a radix prefix wants a digit after it: `$(( 0x ))` is refused.
	s.ArithEmptyRadixDigitsAreZero = interp.No
	s.ArithEmptyBaseDigits = interp.ArithEmptyBaseDigitsZeroAtTenOrAbove
	// And a third site with a third answer: `let` reads *every* numeral in
	// its word in decimal, so `let "x=1+010"` is 11 where the same text
	// stored in a name is 9 and written as a literal is 9.
	s.LetReadsALeadingZeroAsDecimal = interp.Yes
	s.ArithmeticAssignmentDeclaresANumber = interp.No
	s.IndirectionYieldsName = interp.Yes
	// And not the third answer: this shell yields the *name* and the one
	// that reads the `!` as a subscript flag is zsh under `emulate ksh`,
	// which is a different shell wearing this one's name. See
	// interp.Semantics.IndirectionIsTheSubscriptFlag.
	s.IndirectionIsTheSubscriptFlag = interp.No
	// And an operator after `${!name[@]}` is a bad substitution here rather
	// than either reading: measured 2026-09-14, `${!w[@]#H}`, `${!w[@]:1:2}`,
	// `${!w[@]/L/x}` and `${!w[@]+SET}` all end the script at 1 where the
	// bare `${!w[@]}` answers the key. The written subscript is what is
	// refused: `${!b#o}` on an array answers `b`, this shell's ordinary
	// reading of `${!x}` (#2821).
	s.OperatorAfterTheSubscriptListingIsBad = interp.Yes
	s.BraceExpansion = interp.Yes
	// Once for the word, however many names come out of it: `i=0; echo
	// {x,y,w}$((i++))` is `x0 y0 w0` with `i` left at 1 on ksh93u+ 2012, and
	// `echo {x,y}$(echo TICK >&2; echo z)` writes TICK once. This shell
	// reaches that from the other side from zsh — it brace-expands the text
	// the expansions produced — and the count it leaves is the same (#4694).
	s.BraceFanExpandsEachNameOnItsOwn = interp.No
	// It agrees with zsh and not with bash about what the braces produced:
	// it goes back into the word rather than being read again as text, so
	// `var=baz; varx=vx; echo $var{x,y}` is `bazx bazy`.
	s.BraceOutputRereadAsText = interp.No
	// A group that does not expand does not end the word — `@{x}{a,b}@` is
	// `@{x}a@ @{x}b@` here too — but the scan resumes past that group's
	// *close* brace rather than past its open, so a list nested inside a
	// failed group is never reached: `{a{b,c}}` and `{a}{b{c,d}}` are left
	// whole where bash and zsh expand them, while `{a{b,c}}{d,e}`, whose
	// list is outside the failed group, still gives `{a{b,c}}d {a{b,c}}e`.
	// An unclosed `{` has no close to step over and ends the scan.
	s.BraceRescanEntersFailedGroup = interp.No
	// The one shell that reads a group's *body* after the expansions in it,
	// so a produced comma is a list separator: `e=a,b; echo {$e}` is `a b`,
	// `echo {x,$e}` is `x a b` and `e=1..3; echo {$e}` is `1 2 3`, where
	// bash 5.3, bash 3.2 and zsh all leave the word as written. What a
	// produced alternative leaves is inert — `e="a*,z"` is `a* z` where the
	// written `{a*,z}` matches — and a produced `{` leaves the whole word
	// alone.
	s.BraceBodyReadAfterExpansion = interp.Yes
	// An alternative that came to nothing is still a field: `f {a,}` is
	// `[a] []` here and `[a]` in bash, and the produced half answers the
	// same way — `unset u; f {a,$u}` and `e=a,; f {$e}` are both `[a] []`.
	// zsh is the other column that keeps it (#4800).
	s.BraceEmptyAlternativeIsAField = interp.Yes
	// A written `{` ends field splitting for the rest of the word here:
	// `IFS=:; v=a:b; f x{p,q}$v` is `[xpa:b] [xqa:b]` where zsh under
	// shwordsplit answers `[xpa] [xqa] [b]`, and `f x{p}$v` is the single
	// field `x{p}a:b` although `{p}` is no list. What stands in front of
	// the brace still splits. It is the same rule that lets a group's body
	// through the splitter, so `e='a b,c'; echo {$e}` is `a b` and `c`.
	s.BraceStopsFieldSplitting = interp.Yes
	// And the same brace takes the match away from a `*` or a `[` an
	// expansion produced behind it: with `za`, `zb` and `zq` in the
	// directory, `g='*'; f {z,y}$g` is `[z*] [y*]` here and `[za] [zb] [zq]
	// [y*]` in bash 5.3.20, while `g='?'; f {z,y}$g` matches in both. The
	// controls are a produced `*` with no brace in the word and a written
	// one behind a brace, and both match here (#4843).
	s.BraceMakesAProducedStarOrBracketText = interp.Yes
	// And the group syntax a value holds behind that brace is live, where
	// the same three characters out of the same value are ordinary
	// everywhere else here — see ExpansionResultSuppliesGroupSyntax. With
	// `za`, `ya`, `{z}` and `{z}a` in the directory, `g='?(a)'; f {z,y}$g`
	// is `[za] [ya]` and `f z$g` is the one field `z?(a)`, which is what
	// says it is the brace (#4848).
	s.BraceFreesProducedGroupSyntax = interp.Yes
	// The one shell that reads brace syntax in the text an expansion
	// produced: `e='{a,b}'; echo $e` is `a b` and `echo x$e` is `xa xb`,
	// where the other three answer the word as written. A brace pairs only
	// with one of its own provenance, so `e='}'; echo {a,b$e` is `{a,b}`
	// and `e='{'; echo $e{a,b}` is `{{a,b}` — an unmatched produced brace
	// takes the word, which is this column's rescan answer (#4797).
	s.BraceScanReadsProducedText = interp.Yes
	// The one shell that strips a range endpoint's zeros — `{01..3}` is
	// `1 2 3` — and takes a written step's sign at its word, so `{10..1..3}`
	// is `10` alone and `{1..10..-3}` is `1`. A negative step that agrees
	// with the endpoints keeps their order: `{3..1..-1}` is `3 2 1`.
	s.BraceRangePadsToEndpointWidth = interp.No
	s.BraceRangeStepPadsTheRange = interp.No
	s.BraceBodyIsACharacterClass = interp.No
	s.ZeroSubscriptIsTheFirstElement = interp.No
	// What a backslash in a substring range leaves; see the axis.
	s.RangeOperandBackslash = interp.RangeBackslashAsInTheWord
	// ksh93u+ brings the name back plain after `unset`, the shell's own or not; see the axis.
	s.UnsetKeepsTheShellsOwnAttributes = interp.No
	// ksh93u+ keeps the edge an expansion leaves at the end of a substituted word; see the axis.
	s.SubstitutedWordKeepsAnExpansionsEdges = interp.Yes
	// ksh93u+ execs the last command of a `-c` string wherever it is, outside a loop; see interp.TailExec.
	s.TailExec = interp.TailExecWhereverLastOutsideALoop
	s.BraceRangeStepSignHonored = interp.Yes
	s.BraceRangeNegativeStepReverses = interp.No
	// It agrees with zsh on the one thing bash does not do at all: a
	// range's endpoints are read after the expansions written in them, so
	// `n=3; echo {1..$n}` is `1 2 3`.
	s.BraceRangeEndpointsExpanded = interp.Yes
	// A character range is letters only here as well, and takes a step. The
	// two readings past that are ksh93's alone: a *missing second endpoint*
	// counts from zero, so `{1..}` is `1 0` and `{5..}` is `5 4 3 2 1 0`,
	// while a missing first endpoint or a missing step is no range at all
	// and leaves the word as written. A step of zero is not read as one
	// either — `{1..2..0}` stays whole where bash counts `1 2`.
	s.BraceCharRangeSpansAnyCharacter = interp.No
	// A letter range keeps to one case: `{Z..a}` and `{A..z}` stay as
	// written. See Semantics.BraceLetterRangeMayCrossCase.
	s.BraceLetterRangeMayCrossCase = interp.No
	s.BraceRangeMissingEndCountsFromZero = interp.Yes
	s.BraceRangeZeroStepCountsAsOne = interp.No
	s.BraceRangeNumberMayCarryAPlus = interp.Yes
	s.BraceRangeThatCannotBeCounted = interp.BraceRangeFailureKeepsTheWord
	s.BracketCaretNegates = interp.Yes
	s.LastPipelineElementInCurrentShell = interp.Yes
	// Nor here. ksh93 refuses `[[ $v == <(cmd) ]]` earlier still — while
	// reading, as `` `<(' unexpected `` — so the answer is the same no and
	// only the moment differs. What this dialect does not yet reproduce is
	// that moment: it reads the word and refuses it at the run.
	s.ProcessSubstitutionInCondition = interp.No
	// With bash and not with zsh on where a substitution's body reads from:
	// `printf "PIPE\n" | cat <(cat)` prints the pipe's PIPE here, not the
	// OUTER the shell itself is reading.
	s.ProcessSubstitutionBodyReadsTheShellsInput = interp.No
	// A `<( )` body is read with its line here (see
	// syntax.Dialect.ProcessSubstitutionBodyReadWithItsLine), and the tree
	// that read made is the one that runs: measured 2026-12-26, `alias
	// t=echo; cat <(t S)` on one line is `t: not found`, and on two lines
	// prints `S`. A `$( )` body is never read with its line, so it never asks.
	s.SubstitutionRunsTheBodyReadWithItsLine = interp.Yes
	// As zsh: `more tokens expected` and the input is abandoned.
	s.ConditionArithmeticErrorIsFatal = interp.Yes
	// And the parenthesized spelling is fatal too, which is the half the
	// condition axis could not carry: zsh abandons the condition and stays
	// for `(( ))`, so the two constructs do not group.
	s.ArithCommandErrorIsFatal = interp.Yes
	// And a clean zero result is not a failure at all: `set -e; (( 0 ));
	// echo survived` carries on and fires no ERR, where a call whose body
	// ended in one is judged at the call (#3348).
	s.ArithCommandZeroIsAFailure = interp.No
	// And a C-style `for` header, which zsh gives up too where it stays for
	// `(( ))` — see [interp.Semantics.ForHeaderArithmeticErrorIsFatal].
	s.ForHeaderArithmeticErrorIsFatal = interp.Yes
	// `[ ( -n x ) ]` is 0 here (#3419).
	s.TestGroupedUnaryAloneLosesTheClosingParen = interp.No
	// Unreachable here, and answered rather than left open for that reason:
	// TestReadsOneExpressionOffTheOperands below is Yes, so this shell reads
	// one expression off the front and the argument counts are never
	// consulted. `[ ! ! -n x ]` is 0 in the reference all the same, measured
	// 2026-09-19 (#3700).
	s.TestFourWordsNegateANegationOnce = interp.No
	// Unreachable here for the same reason, and answered rather than left
	// open. The reference does read the negation first — `[ ! -a / ]` is 1
	// there where bash 5.3.20 and zsh 5.9.2 answer 0, which is the probe
	// that tells the two readings apart, an existing file making the unary
	// `-a` true so that negating it and taking the both-set guard differ.
	// It arrives through this shell's own reading rather than through this
	// axis: TestReadsOneExpressionOffTheOperands above is Yes, so one
	// expression is read off the front and the argument counts are never
	// consulted. Measured 2026-09-19 (#3717).
	s.TestThreeWordsNegateBeforeAConnective = interp.Yes
	s.TestFailureInsideAnUnclosedGroupIsTheParen = interp.No
	// And a group with nothing in it is `argument expected` at 2 here too
	// (#3687).
	s.TestEmptyGroupIsFalse = interp.No
	// unanswered LocalThroughCommandDeclaresNothing: this shell has no
	// `local` at all — `command local a=1` is `local: not found` at 127 —
	// so the axis cannot be put to it.
	s.UnterminatedBracket = interp.BracketLiteral
	// And the same question where a `[:name:]`, a `[.x.]` or a `[=x=]`
	// inside it is what left it open: the column that moves: a bare `[` is a literal `[` here and `[[:alpha:]` matches nothing at all.
	s.UnterminatedBracketAfterASubExpression = interp.BracketNoMatch
	// And no empty bracket: measured on 93u+ 2012-08-01, `echo []` and
	// `echo [!]` are the words themselves. See
	// interp.Semantics.EmptyBracketExpressionCompiles.
	s.EmptyBracketExpressionCompiles = interp.No
	// And inside a bracket expression the backslash protects the character
	// behind it and puts nothing of its own in the set: `[\)]` is the
	// one-character set `)`, and `[a\-z]` is the three members a, `-` and z,
	// the escape being what stops the dash reading as the range operator.
	// zsh adds the backslash to the set as well and BusyBox ash protects
	// nothing, so this value is what five of the seven columns share (#3271).
	s.BracketEscape = interp.BracketEscapeProtectsTheMember
	// But quoting does not protect the range operator: `[a"-"z]` is the range.
	// See Semantics.QuotedDashInABracketIsARange.
	s.QuotedDashInABracketIsARange = interp.Yes
	// A character outside ASCII is alpha and nothing else: `é` is not alnum,
	// lower, print or graph here. See Semantics.WideCharacterIsInAlphaAlone.
	s.WideCharacterIsInAlphaAlone = interp.Yes
	// A value's `\\` in a replacement is one backslash: `q='\\';
	// ${v/b/$q}` is `a\c`. See
	// Semantics.ExpandedReplacementBackslashQuotesABackslash.
	s.ExpandedReplacementBackslashQuotesABackslash = interp.Yes
	// The parameter whose patterns take names back out of a pathname
	// expansion, spelled `FIGNORE` here and `GLOBIGNORE` in bash. The
	// facility is the same and the model is not: measured on ksh93u+,
	// 2026-09-14, in a directory holding `a.txt`, `b.txt`, `c.log`, `.dot`,
	// `.hid.txt` and `sub`, it is **one pattern** rather than a
	// colon-separated list — `FIGNORE='*.txt:*.log'` takes nothing out —
	// matched against the *entry in the directory* rather than the word, so
	// `FIGNORE='*.txt'` reaches `sub/x.txt` through `sub/*`; and it is read
	// off the parameter where it stands, so a value inherited from the
	// environment works and a null value still shows the hidden names.
	//
	// The hidden names it shows include `.` and `..`, which is the row
	// #2748 was filed on — and that is GlobListsDotAndDotDot below rather
	// than a second rule about this parameter: this shell lists the two
	// names whether or not `FIGNORE` is set, and the leading-period rule is
	// what keeps them out of an ordinary `*`.
	s.IgnoredNamesVariable = "FIGNORE"
	s.IgnoredNamesRevealHiddenNames = true
	s.IgnoredNamesValueIsOnePattern = interp.Yes
	s.IgnoredNamesMatchTheLastComponent = interp.Yes
	s.IgnoredNamesFollowTheParameter = interp.Yes
	// `echo .*` is `. .. .dot` here, where bash 5.3 and zsh answer `.dot`.
	// bash 3.2 and dash agree with this shell, so it is three of the panel
	// against two.
	s.GlobListsDotAndDotDot = interp.Yes
	s.UnknownCharacterClass = interp.UnknownClassEmptiesTheBracket
	// `[[.a.]]` and `[[=a=]]` are the collating element and the equivalence
	// class, matching `a`. One character is the whole of an element here:
	// measured 2026-09-18 under `LC_ALL=C`, `[[.hyphen.]]` matches no `-`,
	// where bash reads that body as a name. A body this shell cannot read
	// empties the bracket the way an unknown class name does: measured
	// 2026-09-16, `[a[.nosuch.]b]` matches neither a nor b.
	s.CollatingElements = interp.OneCharacterIsACollatingElement
	// `[[:]` makes the whole bracket match nothing, wherever the `[:` stands — the same shape this shell gives a class name it has not got.
	// See interp.Semantics.UnterminatedCharacterClass (#1431).
	s.UnterminatedCharacterClass = interp.UnterminatedClassEmptiesTheBracket
	// A value's backslash is **data**, and the metacharacter behind it stays
	// live — this shell against the other five. Measured 2026-09-12 in a
	// directory holding `a\b` and `a*`, `v='a\*'; set -- $v` matches `a\b`
	// here and is left as the word `a\*` everywhere else. Both files are
	// present because a directory holding neither prints the same word under
	// either reading, which is what makes the arrangement discriminating
	// (#1367).
	s.ValueBackslashInAPattern = interp.ValueBackslashIsData
	// The piece question never arises with that answer — a backslash that is a
	// character is one wherever it stands — and it is answered rather than left
	// open, because a preset that left it open would refuse the word the day the
	// axis above moved. It comes to bash's words by this other route:
	// `./[x]${bs}/e` matches a directory named `x\` here too.
	s.ValueBackslashSurvivesAPatternPiece = interp.Yes
	// The reading zsh has, shown through this column's own way of deleting an
	// unmatched pattern: `~(N)[a/b]` expands to nothing on ksh93u+ 2012-08-01,
	// where a word that was never a pattern would have stayed. See
	// interp.Semantics.BracketHoldingASlashIsStillABracket (#4158).
	s.BracketHoldingASlashIsStillABracket = interp.Yes
	// The trim ignores the mask and reaches the last name's value however it
	// was arrived at. Measured 2026-09-12: `printf 'a b\\ \n' | read x y`
	// leaves `b` here and `b ` in dash and the three bashes — one field per
	// name, so bash has no remainder to trim and this shell trims anyway
	// (#1360).
	s.ReadTrailingEscapedSeparator = interp.ReadTrailingEscapedSeparatorTrimmed
	// The longest arm, as in the bash column: measured 2026-09-11 on
	// ksh93u+, `x=abc`, `${x##@(a|ab)}` and `${x##@(ab|a)}` are both `c`.
	s.LongestMatchTakesTheWrittenArm = interp.No
	// An empty pattern matches only where there is nothing to scan: measured
	// 2026-09-12 on ksh93u+, `v=abc` and `e=`, `${v///X}` is `abc` and
	// `${e///X}` is `X`, against a control `${e//x/X}` that stays empty. This
	// is the one column of the three that neither declines the pattern nor
	// treats it as an ordinary one.
	s.EmptyReplacementPattern = interp.EmptyReplacementPatternMatchesAnEmptyValue
	// The anchors are here — `v=abcabc` gives `Xbcabc` for `${v/#a/X}` and
	// `abcabX` for `${v/%c/X}` — and an **empty** pattern behind one is
	// declined, which is this shell alone: `${v/#/X}` and `${v/%/X}` are both
	// `abcabc` here where bash and zsh write the `X`. The axis above has
	// recorded that in prose since #1857 and nothing read it until #3272.
	s.ReplacementAnchors = interp.Yes
	// And only after a single `/`: `${v//#a/X}` on `abcabc` is `abcabc`
	// here, and `${w//#a/Q}` on `x#ay%bz` is `xQy%bz` — the `#a` found
	// inside the value, which is what says the character was the pattern's
	// and not an anchor. Measured 2026-09-16; bash and bash 3.2 agree and
	// zsh does not (#3307).
	s.GlobalReplacementAnchors = interp.No
	s.AnchoredEmptyReplacementPattern = interp.No
	// And the empty match it refuses is the one where the match before it
	// ended, which is the classic global-replace rule: `${v//@(b|)/<>}` is
	// `<>a<>c<>` here against `<>a<><>c` in the other two — no replacement
	// between `b` and `c`, and one after the last unit.
	s.ReplacementEmptyMatchDeclined = interp.EmptyMatchDeclinedAfterAMatch
	// Leading digits and no further: `return 3abc` is 3 and `return r` is 0
	// whatever `r` holds. Not arithmetic, which the leading zero settles —
	// `return 010` is 10 here while `$((010))` is 8, so the operand is plainly
	// not going through the arithmetic reader that zsh's does.
	s.StatusArgument = interp.StatusArgLeadingDigits
	s.UnsetPositionalIsAllowed = interp.Yes
	s.TraceShowsItsOwnDisabling = interp.No
	// A traced array literal shows what its elements came to: `x="p q";
	// a=("$x" r)` is `a=( 'p q' r )` here, and the unquoted `a=($x)` is
	// `a=( p q )` — this column's own field splitting, visible in its own
	// trace.
	s.TraceArrayLiteralShowsTheExpandedElements = interp.Yes
	// And a literal whose elements name where their values go is traced as
	// those writes, one line each — see the axis for the table.
	s.TraceSubscriptedArrayLiteralIsElementAssignments = interp.Yes
	// And the subscript is the one the assignment resolved: `i=2; a[$i]=v`
	// is `a[2]=v`, `a[i]=v` is too, and a table's `m[k$x]=v` is `m[k]=v`.
	// The only column that does.
	s.TraceElementSubscriptIsEvaluated = interp.Yes
	// And the subscript's words are expanded before the value — SUB, then
	// VAL — though its arithmetic is still evaluated after the value, as in
	// every column. The only column that does.
	s.ElementSubscriptIsExpandedBeforeTheValue = interp.Yes
	// And a frozen element is refused at its store, after both of them and
	// the subscript's arithmetic, as in bash. A frozen whole literal is
	// refused before any of its words.
	s.FrozenElementIsRefusedBeforeItsSubscript = interp.No
	s.FrozenLiteralIsExpandedBeforeItIsRefused = interp.No
	// A subscripted literal is built as a table, a pair at a time, so one
	// that fails partway through leaves the pairs before the failure: `a=(1
	// 2); a=([0]=x [1]=$((1/0)))` is `typeset -A a=([0]=x)`. The only column
	// that does.
	s.FailedSubscriptedLiteralKeepsWhatItStored = interp.Yes
	// See interp.Semantics.TableLiteralStoresEachElementAsItIsExpanded (#6770).
	s.TableLiteralStoresEachElementAsItIsExpanded = interp.Yes
	// And a declaration's operands are stored one at a time, each before the
	// next is expanded: `typeset x=1 y=$x` leaves `y` holding 1. The only
	// column. See interp.Semantics.DeclarationOperandsAreStoredInTurn (#6770).
	s.DeclarationOperandsAreStoredInTurn = interp.Yes
	// Which takes in a literal operand written behind another literal: `a=(0);
	// typeset -a a=(1) b=("${a[0]}")` leaves `b` holding 1 (#6798). See
	// interp.Semantics.DeclarationArrayOperandsAreStoredInTurn.
	s.DeclarationArrayOperandsAreStoredInTurn = interp.Yes
	// A plain table append that fails keeps nothing; but a declaration's
	// container letter re-creates the name before its literal fails, so
	// `typeset -a a=(5 $((1/0)))` leaves `typeset -a a`. The only column.
	s.FailedTableAppendKeepsThePairsItAdded = interp.No
	s.FailedOperandLeavesTheLettersKind = interp.Yes
	// A bare literal that fails leaves a name that was not an array as it
	// was: `b=s; b=(1 $((1/0)))` is still `b=s`, and an unset name unset
	// (#7078).
	s.FailedBareLiteralStillMakesTheNameAnArray = interp.No
	s.TraceAssignmentsSeparately = interp.Yes
	// An unparseable `eval` is reported and survived here, unlike dash, but a
	// file `.` cannot open still ends the script — so the two halves of the
	// POSIX "a special builtin's failure is fatal" rule are answered
	// differently, which is why they are two axes.
	s.BuiltinSyntaxErrorFatal = interp.No
	// The only column that reads both through before running either: neither
	// `eval` nor a sourced file leaves anything behind from the lines before
	// the one that will not parse.
	s.EvalRunsWhatItParsed = interp.No
	s.SourcedFileRunsWhatItParsed = interp.No
	// An error inside a file `.` read ends that file and nothing above it:
	// measured, `.` reports 1 and the sourcing file runs the command after
	// it — for an unset parameter under `set -u`, a readonly assignment, a
	// division by zero and a bad substitution alike.
	s.FatalErrorEndsBorrowedTextOnly = interp.Yes
	s.TraceFromBorrowedTextFollowsItsRedirection = interp.Yes
	// But not a builtin's complaint about how it was *called*, which is the
	// one kind that goes straight out: measured 2026-09-15, `eval 'alias -g
	// x=1'` inside a subshell prints nothing and leaves 2, exactly as the
	// bare call does, where `eval 'r=2'` against a readonly `r` reports and
	// lets the next command in the subshell run. The same split holds for a
	// dot script, and it is the same fourteen calls either way — see
	// [interp.Semantics.BuiltinUsageErrorEscapesBorrowedText] for the two
	// lists (#2950).
	s.BuiltinUsageErrorEscapesBorrowedText = interp.Yes
	// And `${x?word}` is one of those errors here rather than a request to
	// stop: `.` reports 1 for it too and the sourcing file carries on, which
	// is the half of this zsh answers the other way.
	s.ParamErrorIsAnExitRequest = interp.No
	s.DotPassesArguments = interp.Yes
	// And the restore is unconditional here as it is in zsh: measured
	// 2026-09-21 on ksh93u+ 2012-08-01, a sourced file's own `set -- m n o p`
	// is gone when the `.` returns and the caller's `a b c` is back (#4063).
	s.DotSetCancelsTheRestore = interp.No
	// Reads options and has none to read, which is a different answer from
	// reading the word as a filename: `unknown option` and a usage line.
	s.DotReadsOptions = interp.Yes
	// And `eval` reads one too — which #3216 expected it not to. Measured
	// on ksh93u+ 2012-08-01: `eval -q echo hi` is `eval: -q: unknown
	// option` with `Usage: eval [ options ] [arg...]` under it, at 2, and
	// the script ends there because a special builtin's usage error is
	// fatal here. `eval -- echo hi` prints `hi`.
	s.EvalOptions = interp.EvalReadsOptions
	s.DotTakesTheSearchPathOption = interp.No
	// A directory operand is an error, and a fatal one through
	// DotMissingFileFatal: measured, `. ./` is `.: ./: cannot open [Is a
	// directory]` and the script ends there. No wording of its own — that
	// is the one sentence ksh93 uses for every `.` failure, with the reason
	// filling the bracket, so DotCannotOpen already carries it.
	s.DotDirectoryOperandIsAnError = interp.Yes
	// And a missing operand ends it too, at 2 rather than at this shell's
	// usual fatal 1 — the usage line and nothing after it, measured
	// 2026-09-18 on ksh93u+ 2012-08-01 from a script file. The one column in
	// the panel that stops here. Only the `.` spelling reaches it: `source`
	// is an alias for `command .` in this shell, and the word takes the
	// failure, so `source` with no operand writes the same usage line and the
	// script runs on (#3473).
	s.DotWithNoOperandIsFatal = interp.Yes
	// And the mode moves nothing: this shell has no `set -o posix`, so the
	// only door is the name, and called `sh` it writes the same usage line
	// and ends the same script. Written rather than left to refuse, because
	// every dialect invoked as `sh` goes through the mode and an unanswered
	// companion would refuse a line this shell answers (#3818).
	s.DotWithNoOperandIsFatalInPosixMode = interp.Yes
	s.ExecFailureRunsExitTrap = interp.No
	// And the other half the same way: this shell drops the trap whatever
	// the exec could not do.
	s.ExecFailureOnAPathnameRunsExitTrap = interp.No
	s.ExecTakesOptions = interp.Yes
	// An `exec` of options alone runs nothing at 0 here, with its
	// redirection made: measured 2026-10-02 on ksh93u+, `exec -c`, `exec -a
	// x` and `exec --` are each `st=0`, and `exec -c >f` makes `f`. See
	// Semantics.ExecOptionsRequireACommand.
	s.ExecOptionsRequireACommand = interp.No
	// ksh93's `builtin` adds builtins rather than running one, so its words
	// are ordinary operands: measured 2026-10-02 on ksh93u+, `builtin nosuch
	// nomatch*` reports each word as not found. See
	// Semantics.BuiltinNameIsLookedUpBeforeGlobbing.
	s.BuiltinNameIsLookedUpBeforeGlobbing = interp.No
	// `-a` and `-c`, and no `-l`: this shell reports the letter as an
	// option it does not know and ends the script, `exec` being special.
	s.ExecTakesTheLoginLetter = interp.No
	s.ExecTakesTheEmptyEnvironmentLetter = interp.Yes
	s.ExecLoginPrefixesTheGivenName = interp.No
	// A file the kernel would not start is run as a script here as it is
	// everywhere, and `$0` inside it is the word that was typed rather than
	// the path the PATH search resolved. Measured 2026-09-13: with the file
	// on PATH, `ne.scr` reports `ne.scr` here and the resolved path in the
	// other six columns.
	s.ScriptImageSeesTheResolvedPath = interp.No
	s.TestAcceptsDoubleEqual = interp.Yes
	// The same three unary operators bash has past the three-word rules.
	// `set -p` is the short spelling of `set -o privileged`, which this
	// shell lists; `umask -p` it has not got.
	s.SetHasThePrivilegedLetter = interp.Yes
	// `set -s` sorts the operands, or the positional parameters when there
	// are none; see Semantics.SetSLetterSortsTheOperands.
	s.SetSLetterSortsTheOperands = interp.Yes
	s.TestHasTheFileExistsLetter = interp.Yes
	s.TestHasTheShellOptionOperator = interp.Yes
	s.TestHasTheModifiedSinceReadOperator = interp.Yes
	// The column with no operand count: `test x = x y` is 0 here and a
	// refusal in the other six. See
	// Semantics.TestReadsOneExpressionOffTheOperands for the seam that makes
	// it a rule rather than a leniency, and #2959.
	// unanswered TestNegationBeforeAnOperatorIsAnOperand: this shell reads
	// one expression off the front of the operands, so the grammar that
	// question sits in is never reached here. Measured all the same —
	// `test ! -a ! -a !` is 2 and `test x -a !` is 2 in 93u+ — and both are
	// the front reading refusing, not the parser placing the `!`.
	s.TestReadsOneExpressionOffTheOperands = interp.Yes
	// And `>` alone: `test b '<' a` here is `test: <: unknown operator` at 2
	// while `test b '>' a` is 0, which is the split the enum exists for.
	s.TestStringOrder = interp.TestStringOrderGreaterOnly
	s.SignalDeathStatusIsTwoFiftySix = interp.Yes
	s.PipefailOption = interp.Yes
	// And the one place ksh93's 256-plus-the-signal convention stops: an
	// element pipefail substitutes for the last one, and which a signal
	// killed, is reported as the signal's number alone — 13 and 15, not 269
	// and 271.
	s.PipefailSubstitutesTheBareSignal = interp.Yes
	s.ErrexitSeesPipefailFailure = interp.No
	// No implicit `return` for a failure. Measured 2026-09-25 on ksh93u+
	// 2012-08-01 (`${.sh.version}` is `Version AJM 93u+ 2012-08-01`): `f() {
	// false; echo x; }; f; echo "post=$?"; echo done` writes `x`, `post=0`
	// and `done` at 0, and `errexit` is the one name in `set -o` with `err`
	// in it — this shell has no `errreturn` under any spelling.
	s.FailureTakesAnImplicitReturn = interp.No
	// `time` times its command in a context where neither `set -e` nor the
	// ERR trap judges anything — not the timed command, not what it calls,
	// and not the clause. Measured 2026-09-18: `set -e; time { false; echo
	// in; }; echo survived` writes both lines here and stops at the `false`
	// in bash and zsh, and `trap 'printf E' ERR; time false` writes no E.
	// The status is untouched — `time false` leaves 1 in `$?` — so it is the
	// judging alone.
	s.TimedCommandIsJudged = interp.No
	// And a redirection this shell cannot open on a *compound* command is a
	// failure neither judge sees: the diagnostic is written, the body does
	// not run, 1 is left behind and the script carries on. Measured the same
	// day over a group, a `for`, a `while`, an `if`, a `case`, a subshell and
	// an input redirection; a *simple* command stops here as it does
	// everywhere, which is the control.
	s.CompoundRedirectionFailureIsJudged = interp.No
	// A subshell written as the last element of a pipeline is judged once
	// here — `trap 'printf E' ERR; true | ( false )` writes one E, where bash
	// writes two.
	s.ASubshellAsTheLastPipelineElementJudgesItself = interp.No
	// A pipeline ends when its last element does, with the monitor off and
	// pipefail unset: `{ sleep 0.3; echo first >&2; } | :; echo after` writes
	// `after` and then `first`, from -c and from a script alike, and a bare
	// `wait` waits for the element still running. Measured 2026-11-01 on
	// ksh93u+; see interp.Semantics.PipelineEndsWithItsLastElement (#7169).
	s.PipelineEndsWithItsLastElement = interp.Yes
	// Alone in the panel: `PATH=` finds nothing here, where dash, bash and
	// zsh still search the current directory.
	s.EmptyPathIsTheCurrentDirectory = interp.No
	s.ExitTrapRunsOnSignalDeath = interp.Yes
	// And the trap is the last word on how the shell leaves: an `exit 5` in it
	// exits 5 where a signal was killing the shell, and a fatal signal that
	// lands while it runs ends the trap and nothing else, so the shell leaves
	// at the status or by the signal it was already leaving with. Measured
	// 2026-10-30 on ksh93u+ 2012-08-01, alone in the panel on both (#7063,
	// #7064).
	s.ExitInTheExitTrapOverridesASignalDeath = interp.Yes
	s.FatalSignalInTheExitTrapEndsOnlyTheTrap = interp.Yes
	// Except for an untrapped SEGV, which reaches neither: it kills the shell
	// where it lands, with no EXIT trap run for it and none of a running one's
	// ending. Measured 2026-10-30 on ksh93u+ 2012-08-01, `kill -SEGV $$` and
	// `/bin/kill -SEGV` from another process, alone in the panel; every other
	// fatal signal runs the trap (#7069).
	s.UntrappedSegvEndsTheShellWhereItLands = interp.Yes
	// And a `kill` aimed at `$$` is taken as it returns, before its status is
	// recorded: `(exit 7); kill -TERM $$` and `! kill -TERM $$` are both `bye
	// 7`, a `( … )` or `$( … )` that sends it is the 271 the copy left, and
	// inside a function — on that route and from another process alike — the
	// trap reads 271 however the call was reached. Measured 2026-10-30 on
	// ksh93u+ 2012-08-01, alone in the panel on both (#7062).
	s.SelfAimedDeathIsTakenAtTheNextCommand = interp.No
	s.DeathInAFunctionEndsTheCallAsKilled = interp.Yes
	// But INT from another process counts a `function name { … }` call
	// alone: `trap 'echo "bye $?"' EXIT; f() { until false; do false; done;
	// }; f` with INT sent while the loop runs writes `bye 1`, and `bye 258`
	// with `function f`, where TERM writes `bye 271` for both and `kill -INT
	// $$` in the body `bye 258` for both. Measured 2026-12-25 on ksh93u+
	// 2012-08-01, alone in the panel (#7569).
	s.OutsideInterruptPassesAPosixCall = interp.Yes
	// And a fatal signal the shell has caught, once an EXIT trap has been set,
	// ends a `function name { … }` call rather than the shell: `trap 'echo
	// "bye $?"' EXIT; function f { /bin/sleep 3; }; f; echo "after $?"` with
	// TERM from another process writes `after 271` and `bye 0` and exits 0, and
	// `kill -TERM $$` in the body does the same. Measured 2026-10-31 on ksh93u+
	// 2012-08-01, alone in the panel (#7067, #7145).
	s.SignalDeathEndsAtAKeywordFunctionCall = interp.Yes
	// And it waits for a `( … )` or `$( … )` it runs in its own process before
	// dying of one: `trap 'echo "bye $?"' EXIT; (exit 7); ( /bin/sleep 2; echo
	// in ); echo after` with TERM from another process writes `in` and `bye 0`
	// and dies of TERM at 2 s. Measured 2026-10-31 on ksh93u+ 2012-08-01,
	// alone in the panel (#7068).
	s.SignalDeathWaitsForAnUnforkedSubshell = interp.Yes
	s.SubshellDeclarationLeavesAnEmptyLocal = interp.Yes
	// And a death that lands while the shell waits for a pipeline shows the
	// EXIT trap 0, which is what it holds while one runs: `trap 'echo "bye
	// $?"' EXIT; (exit 7); (exit 5); /bin/sleep 2 | /bin/cat` with TERM from
	// another process writes `bye 0`, as does `/bin/sleep 2 | read x`.
	// Measured 2026-11-01 on ksh93u+ 2012-08-01 (#7160).
	s.DeathDuringAPipelineShowsTheStatusBeforeIt = interp.No
	// And a builtin's write past `ulimit -f` with XFSZ untrapped, once an
	// EXIT trap has caught the signal, is a failed write it gives up over
	// rather than a death: `trap 'echo t $?' EXIT; ulimit -f 1; (exit 5);
	// printf '%4000s' x > f` says `ksh: printf: write to 1 failed [File too
	// large]`, writes `t 5` and exits 1, as over `echo $((1/0))`. Measured
	// 2026-11-01 on ksh93u+ 2012-08-01, alone in the panel (#7173).
	s.CaughtWritePastTheFileSizeLimitIsAFatalError = interp.Yes
	// And a `-c` string ending over an error the shell reported still runs
	// it: measured 2026-10-16 on ksh93, a division by zero, a readonly
	// reassignment and an unset name under `set -u` each print the handler
	// through `-c`, where zsh's does not (#6666).
	s.FatalErrorOnACommandStringSkipsTheExitTrap = interp.No
	s.ExitTrapRunsInsideTheExitingCall = interp.No
	// Nor for `set -e` or `${x?word}`: a `function` body's `typeset` local
	// is gone by the time the trap reads it (#7725).
	s.StopInsideACallRunsTheExitTrapInsideIt = interp.No
	// And neither stop has a view of its own: the calls come down first
	// (#7744).
	s.ErrexitMakesAnUnsetParameterAnExitAtTheWord = interp.No
	s.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals = interp.No
	// unanswered ExitTrapWaitsForBorrowedTextToBeLeft: never asked, since
	// ksh93's EXIT trap does not run where the `exit` was written at all —
	// `{ exit 0; } >o` writes it past the redirection (#7133).
	// unanswered ExitTrapRunsAsTheOutermostTextEnds: never asked, since
	// ksh93 runs the EXIT trap inside no text at all (#7134).
	// An EXIT trap running because the shell gave up over an error shows
	// the `$?` from before the failing command — `function f { trap 'echo
	// ft=$?' EXIT; (exit 5); echo $((1/0)); }; f` is `ft=5` and the caller
	// sees 1; the same for the shell's own trap. Measured 2026-10-27 (#6873).
	s.ExitTrapAfterAGiveUpSeesEarlierStatus = interp.Yes
	// A type letter other than the stated one ends a produced parameter:
	// `typeset +i RANDOM` leaves a number that never changes, and `typeset
	// -i16 SECONDS; typeset +i SECONDS` leaves `SECONDS=16#0`. Measured
	// 2026-10-27 (#6854).
	s.RetypingEndsAProducedParameter = interp.Yes
	// A subshell's own EXIT trap fires where the subshell stopped (#6720):
	// the last line it ran, which for a body that ran out is its last
	// command and never the `(` — `(trap … EXIT` on line 2 with the last
	// command on line 7 is counted from 7, measured 2026-10-27 on ksh93u+
	// 2012-08-01, where zsh counts from 2 (#6899).
	s.SubshellExitTrapFiresWhereItStopped = interp.Yes
	s.SubshellExitTrapFiresAtItsOpeningLine = interp.No
	// And an `eval` the subshell ran is the line it stopped on, not the
	// last line of the text: `eval "$x"` on line 9, with `$x` three lines
	// ending `exit 0`, is counted from 9 whether the text exits or runs
	// out. The same line stands for the ERR trap the `eval` fires and for a
	// `case $LINENO` after it. Measured 2026-10-30 on ksh93u+ 2012-08-01,
	// where the text's own numbering had leaked out as the subshell's line
	// (#6955).
	s.EvalPutsTheCallersLineBack = interp.Yes
	s.QuitIgnoredWhenNotInteractive = interp.No
	// unanswered BuiltinReadsOptions: ksh93's `builtin` is another command,
	// one that registers builtins from a library, and is not the one this
	// axis is asked in (#3217).
	//
	// And a reset keeps the ignore an *interactive* shell was born with,
	// which is where this shell has one to take away: measured 2026-10-16,
	// `-i -c 'trap - QUIT; kill -QUIT $$; echo alive'` and the same for
	// TERM write `alive` and end at 0 (#6718). Not interactive, an
	// untrapped QUIT kills it with or without the reset, so that route asks
	// nothing.
	s.QuitResetRestoresTheDefault = interp.No
	// Started with HUP or INT ignored, a handler set for it is listed as the
	// ignore and never runs: measured 2026-12-26 on ksh93u+ under `-c`
	// (#7721). See interp.Semantics.TrapOverAnIgnoreOnEntry.
	s.TrapOverAnIgnoreOnEntry = interp.TrapOverAnIgnoreOnEntryIsAnIgnore
	// Interactive, it ignores an untrapped XCPU and XFSZ as it does TERM —
	// the reset above keeps that ignore too, and `( … )` ends on one at 256
	// plus the number — and keeps a handler for ALRM that does nothing,
	// inside the parentheses as well. Measured 2026-10-30 under `-i -c` and
	// at a pseudo-terminal, from the script and from another process
	// (#7058). Not interactive it dies of all three. See
	// interp.Semantics.InteractiveAlarm.
	s.InteractiveIgnoresResourceLimitSignals = interp.Yes
	s.InteractiveAlarm = interp.InteractiveAlarmIsIgnored
	// But an untrapped PIPE kills an interactive shell as it kills one that
	// is not, at a terminal or without one: measured 2026-12-26 on ksh93u+
	// under `-i -c` (#7109). See interp.Semantics.InteractivePipe.
	s.InteractivePipe = interp.InteractivePipeKills
	s.HangupIsAnOrderlyExit = interp.No
	s.ExitInTrapReportsEarlierStatus = interp.Yes
	// A `return` in an EXIT trap's body names the status the shell leaves
	// with, which is the one place this column and zsh part from dash and
	// BusyBox ash: measured 2026-09-26 on ksh93 2012-08-01 over a script
	// file, `trap 'echo X; return 5' EXIT; false` writes X and exits 5,
	// where the two POSIX columns exit 1.
	s.ReturnInTheExitTrapNamesTheStatus = interp.Yes
	// A subshell that the shell reported an error and gave up on runs no
	// EXIT trap of its own, with or without `set -e` — a readonly
	// reassignment, an unset name under `set -u`, a division by zero,
	// `${x?word}` and a command substitution that would not parse all lose
	// the handler. A builtin's complaint about how it was *called* keeps it:
	// `( trap … EXIT; set -Z )` runs the handler here and does not in zsh,
	// which is the row that makes this three values rather than two. The top
	// level keeps the handler on every one of those rows, which is what makes
	// this a second axis rather than FatalErrorUnderErrexitSkipsTheExitTrap
	// reaching further. Measured 2026-09-18 on ksh93u+ 2012-08-01 (#3612).
	s.SubshellExitTrapAfterAGiveUp = interp.SubshellExitTrapSkippedByAReportedError
	// `kill -n signum` is an option here, and `-s` with nothing after it is
	// an option missing its argument rather than a signal named `s`.
	s.KillReadsTheNumberOption = interp.Yes
	s.KillOptionWithNoArgumentIsASignalName = interp.No
	s.KillListAcceptsName = interp.Yes
	// Subtracts while the number is still 128 or more, so `kill -l 257` is
	// HUP and `kill -l 300` is 44, and prints back what it cannot name.
	s.KillListReducesRepeatedly = interp.Yes
	s.KillListPrintsANumberItCannotName = interp.Yes
	s.KillListNamesZeroAsExit = interp.Yes
	// This shell's signal table is one name short of the machine's on macOS:
	// signal 29 is INFO to every other column and nothing at all here, so
	// `kill -l 29` is `29`, `kill -l INFO` is `INFO: unknown signal name`
	// and `trap 'x' INFO` is `bad trap` — while `trap 'x' 29` is 0 and
	// `kill -29` sends, because a number is the kernel's. Measured
	// 2026-09-17 on ksh93 93u+ 2012-08-01.
	s.SignalNamesTheShellLacks = "INFO"
	// And one name older than the table's own: `IOT` is signal 6 here, as it
	// is in zsh, where bash refuses it outright. Measured 2026-09-17 —
	// `kill -l IOT`, `kill -s IOT`, `kill -IOT` and `trap 'x' IOT` are all
	// the ABRT the table carries, while `kill -l 6` is `ABRT`, so the older
	// spelling is read and never written back. The bare listing is the one
	// place it *is* written, which Diagnostics.SignalListingWritesTheAlias
	// answers (#3536).
	s.SignalNamesTheShellAlsoReads = "IOT=ABRT"
	// And a signal written onto the option with no space: `kill -n9` and
	// `kill -sKILL` both send. Measured 2026-09-12. This shell is looser
	// still — it takes `kill -s9` as `kill -s 9` too, measured 2026-10-03,
	// which is the second axis (#2227).
	s.KillReadsASignalJoinedToItsOption = interp.Yes
	s.KillJoinsANumberToTheNameOption = interp.Yes
	// A numeric signal goes to `kill(2)` unchecked here, so `kill -99 $$` is
	// `kill: <pid>: no such process` at 1 — the sentence this shell gives
	// every failed send — rather than a word refused. Measured 2026-09-16;
	// `kill -s 99` is still `kill: 99: unknown signal name`, since `-s`
	// takes a name.
	s.KillSendsASignalNumberItCannotName = interp.Yes
	s.SIGPrefixAccepted = interp.Yes
	s.RedirectsUseEveryTarget = interp.No
	s.KillStatus = interp.KillStatusAnyFailure
	s.SubshellJobTable = interp.SubshellJobsKept
	s.PrintfOutputPrecedesComplaint = interp.Yes
	s.PrintfEmptyIsNotANumber = interp.No
	s.PrintfAbsentNumberIsAnEmptyOne = interp.No
	s.PrintfStarWithoutOperandIsRefused = interp.Yes
	// Never reached: the refusal above is asked first and answers.
	s.PrintfStarWithoutOperandIsAbsent = interp.No
	s.PrintfStarComplaintCostsTheStatus = interp.Yes
	// Unmeasurable rather than measured — ksh93 reads `inf` through its
	// arithmetic evaluator and never reaches the conversion — so it takes
	// C's reading, which is what its field and its flags already do.
	s.PrintfNonFiniteIsConverted = interp.Yes
	// The `'` flag, and this shell alone reads it wherever it is written in
	// the prefix: `%15'd` and `%.5'd` are accepted here and refused by the
	// other two that have the flag at all.
	s.PrintfGroupingFlag = interp.Yes
	// And the radix character, which this shell takes from the locale and reads
	// a number only at — bash's answer, measured separately rather than
	// inherited. On macOS 15 under the host's own `de_DE.UTF-8`, `printf
	// '%.4f' 1` is `1,0000`, `printf '%a' 1,5` is `0x1,8p+0`, and `printf
	// '%.2f' 1.5` is this shell's own `arithmetic syntax error` at 1 rather
	// than bash's sentence. Same value, different wording, which is exactly
	// the split between a semantics axis and a diagnostic. See
	// interp.Semantics.NumberRadix.
	s.NumberRadix = interp.RadixIsTheLocalesOwn
	s.PrintfGroupingFlagAfterTheWidth = interp.Yes
	// And a `*` may stand beside a width's own digits, where it wins:
	// `printf '[%5*d]' 4 42` is `[  42]` here (#2824).
	s.PrintfStarBesideTheFieldDigits = interp.Yes

	// Wraps into a C int exactly as zsh does, both spellings measured
	// 2026-09-15.
	s.PrintfFieldBeyondAnInt = interp.PrintfFieldWrapsToAnInt

	// Wraps on both routes, as zsh does. Measured 2026-09-15.
	s.PrintfStarBeyondAnInt = interp.PrintfStarWrapsToAnInt
	// A `case` does not advance the line until its subject is expanded, so
	// the subject reads the line of the command in front of it (#2818).
	s.CaseSubjectKeepsThePreviousLine = interp.Yes
	// A third segment in a substring range is a bad substitution here, named
	// after the whole word: `${x:1:5:t}` (#2818).
	s.SubstringRangeThirdColonIsABadSubstitution = interp.Yes
	s.SubstringCountsBytes = interp.No
	s.PrintfReportsBadNumber = interp.No
	s.PrintfNumberOperand = interp.PrintfNumberArithmetic
	s.PrintfIntegerCharConstantAfterBlanks = interp.Yes
	// C99's three, with a default precision of its own: `printf '%a' 1.5`
	// is `0x1.800000000000p+0` in ksh93u+ where bash and dash write
	// `0x1.8p+0`, and `printf '%a' 0.1` is `0x1.99999999999ap-4` — twelve
	// digits, the thirteenth rounded away rather than padded.
	s.PrintfC99FloatConversions = interp.Yes
	// `%n`, and the count is this pass's bytes: `printf '%.10e%n\n' 1
	// count` leaves 16 in ksh93u+, measured 2026-09-26.
	s.PrintfCountConversion = interp.Yes
	// And the name becomes an integer either way: `typeset -i n=4` for a
	// new one and `typeset -i q=3` for a parameter the script had already
	// made, which is the cell that parts this from the column that only
	// types a new name.
	s.PrintfCountAttribute = interp.PrintfCountIntegerAlways
	// The operand is a plain name and a subscripted one is a sentence of its
	// own: `arr=(x y z); printf 'abcd%n' 'arr[2]'` is `printf: arr[2]:
	// cannot be an array` at 1. See Diagnostics.PrintfCountNameIsAnArray.
	s.PrintfCountOperandTakesASubscript = interp.No
	// An operand that is present and empty is refused rather than ignored:
	// `printf 'ab%ncd' ''` writes `ab`, says `printf: : invalid variable
	// name` and reports 1.
	s.PrintfCountEmptyNameIsIgnored = interp.No
	// Both refusals give up the rest of the format at 1: `printf 'abc%nXYZ'
	// '1bad'` writes `abc`, and `typeset -r ro=1; printf 'ab%ncd' ro` writes
	// `ab` and says `printf: ro: is read only`.
	s.PrintfCountBadNameStopsThePass = interp.Yes
	s.PrintfCountFrozenNameStopsThePass = interp.Yes
	s.PrintfHexFloatDefaultIsTwelveDigits = interp.Yes
	// And a `%a`'s zero fill goes in front of the `0x` here, where the two
	// columns that share this shell's alternate-prefix arithmetic put it
	// between the prefix and the digits.
	s.PrintfHexFloatZeroFillPrecedesThePrefix = interp.Yes
	// An integer operand is carried in this shell's floating type, so one
	// past 2^53 comes back rounded: `printf '%d' 123456789012345678` is
	// `123456789012345680` (#2907).
	// A flag written past a field restarts the scan, the same grammar the
	// `'` already has here -- and a `-` past a *precision* clears the
	// precision instead of becoming a flag (#2910).
	// A division by zero leaves a value behind and the evaluation carries
	// on with it: 0 for `/`, the dividend for `%` (#2912).
	s.ArithDivisionByZeroYieldsAValue = interp.Yes
	s.PrintfFlagAfterTheField = interp.Yes
	s.PrintfIntegerOperandGoesThroughTheFloatingType = interp.Yes
	s.PrintfRefusedOperandKeepsItsLeadingNumber = interp.Yes
	// A floating conversion evaluates its operand twice and the complaint
	// escapes both times: `printf '%f' 42abc` writes the arithmetic line
	// twice where `printf '%d' 42abc` writes it once (#2823).
	s.PrintfFloatOperandIsEvaluatedTwice = interp.Yes
	s.PrintfBackslashC = interp.PrintfBackslashCControl
	// `printf 'a%5'` is `a%` here and reports success: the unfinished
	// conversion becomes one literal character and the prefix is dropped.
	s.PrintfUnfinishedConversionIsAPercent = interp.Yes
	// Every digit that follows, and more than two of them make the value a
	// code point rather than a byte: `\xff` is one byte and `\x0ff` is
	// U+00FF in UTF-8. An empty digit run is a zero.
	// unanswered PrintfReportsAMissingHexDigit: an empty digit run is a zero
	// here and the escape never stands, so there is nothing for the complaint
	// to be about. The two columns that do reach it split, and
	// TestPrintfMissingHexDigit pins the pair (#3239).
	s.PrintfHexEscape = interp.PrintfHexEscapeCodePoint
	// And no `\x` at all in a `%b` argument, which is this shell alone and
	// the reason the two sites are two axes: `printf '%b' 'a\x41Z'` is the
	// six characters as written where the same escape in a format is an `A`.
	s.PrintfBHexEscape = interp.PrintfHexEscapeAbsent
	// `\u` and `\U` in a format, and an empty digit run ends that pass over
	// it — this shell alone, and the reading no `\x` anywhere in the panel
	// has: `printf '[%s]\uZ' x y` is `[x][y]`, so the pass ends and the loop
	// over the operands does not.
	s.PrintfUnicodeEscape = interp.PrintfUnicodeEscapeCodePointOrTruncate
	// And no `\u` at all in a `%b`, the same split this shell's `\x` makes:
	// `printf '%b' 'a\u0041Z'` is the ten characters as written.
	s.PrintfBUnicodeEscape = interp.PrintfUnicodeEscapeAbsent
	// A code point the locale's encoding cannot hold is written all the
	// same: this shell never consults a locale for the escape, which is a
	// third answer beside writing the escape back and refusing it. Measured
	// 2026-09-11 under `LC_ALL=C`, bytes read with `od`: `printf 'a\u00e9Z'`
	// and `$'a\u00e9Z'` are `61 c3 a9 5a` there and in a UTF-8 locale alike,
	// where bash leaves `a\u00E9Z` standing and zsh refuses both. It is
	// reachable at those two sites only, since this shell reads no `\u` in
	// `echo`, in `print` or in a `%b` (#2021).
	s.UnicodeEscapeOutsideTheLocale = interp.OutsideLocaleEscapeEncoded
	// Writing the character regardless of the locale stops at the encoding's
	// own ceiling: a value above what six bytes hold writes nothing for the
	// escape and leaves the rest of the word alone. Measured 2026-09-22,
	// `printf '%s' $'a\UFFFFFFFFb'` is `a b` in 93u+ 2012-08-01 where
	// `$'a\U7FFFFFFFb'` writes the six bytes, which is bash's answer and not
	// zsh's.
	s.CodePointPastSixBytesIsEncoded = interp.No
	// In a *format* this shell takes both letters: `printf 'a\eZ'` and
	// `printf 'a\EZ'` are each `61 1b 5a` in 93u+ 2012-08-01 (#3225). Its
	// two sites disagree, which is what says the format's pair is not the
	// `%b` pair under another name — one field could not hold `\e` yes here
	// and no there.
	s.PrintfEscEscape = interp.Yes
	s.PrintfCapitalEscEscape = interp.Yes
	// An escape this shell's format does not define is written without its
	// backslash: `printf '[\q][\z][\8][\-]'` is `[q][z][8][-]`, where
	// the other five columns write the backslash too. The `%b` site is not
	// this one and keeps it — `printf '%b' '[\q]'` is `[\q]` here as it is
	// everywhere.
	s.PrintfUnknownEscapeDropsTheBackslash = interp.Yes
	// And a floating conversion's exact half goes away from zero rather
	// than to the even neighbor — `printf '%.0f %.0f %.0f' 2.5 4.5 -2.5`
	// is `3 5 -3` here against `2 4 -2` in the other five, and `%.2f` of
	// 0.125 is `0.13` against `0.12` — but only above a tenth: `%.3f` of
	// 0.0125 is `0.012` here and `0.013` there, and `%.4f` of 0.09375 is
	// `0.0937` against `0.0938`. Both arms are this one constant because
	// they are one shell's one rule. Measured 2026-09-18 under `LC_ALL=C`
	// from a script file.
	s.PrintfFloatHalf = interp.PrintfFloatHalfAwayFromZeroAboveATenth
	// `\E` is the escape character and `\e` is two characters — the opposite
	// of zsh, which is why one axis could not answer for both letters.
	s.PrintfBEscEscape = interp.No
	s.PrintfBCapitalEscEscape = interp.Yes
	// The octal wants its `\0`: `printf '%b' 'a\101Z'` is `a\101Z` and
	// `a\0101Z` is `aAZ`.
	s.PrintfBOctalWithoutZero = interp.No
	// This shell alone: what a `\c` left is written as it stands, so
	// `printf '[%5b]' 'a\cb'` is `[a` where the other five pad it. A
	// property of the stop — with nothing stopping it this shell pads and
	// truncates like the rest.
	s.PrintfBStopIsPadded = interp.No
	s.PrintfBTakesAField = interp.Yes
	// The same set bash takes, and ignored the same way. ksh93 will also
	// read a width *after* the modifier — `%l5d` is a padded 42 there — but
	// that is its free-order conversion prefix rather than this axis: `%5-d`
	// works there too, with no modifier in it at all.
	s.PrintfLengthModifiers = interp.PrintfLengthModifiersC99
	// Bytes, with or without an `l`: `printf '[%.2s|%.2ls]' αβγ αβγ` is
	// `[α|α]` under a UTF-8 locale, ksh93u+, 2026-09-16. Its `%c` taking a
	// character there is a different question and is not modeled.
	s.PrintfFieldCountsCharacters = interp.No
	s.PrintfLongModifierCountsCharacters = interp.No
	// ksh93's `%T` is a different conversion under the same letter: its
	// operand is a date *string* and a number earns a warning and the current
	// time. Not the one bash has, and not modeled — see
	// docs/spec/semantics.md.
	s.PidListingFinishesWithAJob = interp.Yes
	s.PrintfTimeConversion = interp.Yes
	s.PrintfTimeOperandIsADateString = interp.Yes
	s.PrintfQuote = interp.PrintfQuoteSingle
	// The one column that does not read C's `#` off the value: `printf
	// '%#x' 0` is `0x0` here and `0` in the other six, and `printf
	// '%#.0o' 0` is nothing here and `0` in the other six. The prefix
	// follows the digits instead — written wherever there are digits.
	s.PrintfAlternateFormAsksTheValue = interp.No
	// And the one column that does not count that prefix against the
	// width either: `printf '%#05x' 7` is `0x00007` here, seven
	// characters, where the other six write `0x007` (#3066). The width
	// is the digits' alone and the `0x` is written past it.
	s.PrintfZeroFillCountsTheAlternatePrefix = interp.No
	// And the `0` flag survives a precision here, where C ignores it: the
	// precision is applied and the field is then filled with `0` rather
	// than with blanks. See the axis for the table.
	s.PrintfZeroFlagSurvivesAPrecision = interp.Yes
	// The field after a second `.` is the base to write an integer in:
	// `printf '%..2d' 5` is `101` here and a refused `.` everywhere else.
	s.PrintfOutputBase = interp.Yes
	// A precision on a `%c` is how many times to write it: `printf
	// '[%.3c]' abc` is `[aaa]` here and `[a]` everywhere else.
	s.PrintfCharPrecisionRepeats = interp.Yes
	// The same `\c` as the printf format, and the arithmetic is bit 6
	// toggled rather than bash's five-bit mask: `$'\c1'` is `q`, not 0x11.
	s.DollarSingleBackslashC = interp.DollarSingleControlToggled
	// `\C` is the same arithmetic under a second spelling, and it takes **no
	// dash**: `$'\CA'` is 01, `$'\Ca'` is 01 too, and `$'\C-A'` is the
	// escape applied to `-` — `m` — followed by a literal `A`. zsh writes
	// those same five characters and means 01 by them, so a yes/no field
	// could not hold both and this shell sat unanswered instead. `\M` is not
	// an escape by itself and `\M-` is the escape byte, taking nothing after
	// it: `$'\M-x'` is 1b then `x`. Measured 2026-09-13 through `od -c`
	// (#2345).
	s.DollarSingleCaretMeta = interp.DollarSingleCaretMetaFoldedWithNoDash
	// The plain C escapes `\e`, `\E` and `\?` are all here — `1b`, `1b` and
	// `3f` — and so are both Unicode spellings: $'\u0041' and $'\U00000041'
	// are `41`. Measured 2026-09-16 by `od` (#3270). BusyBox ash is the one
	// column that has none of the five, which is what made them axes.
	s.DollarSingleEscEscape = interp.Yes
	s.DollarSingleQuestionEscape = interp.Yes
	s.DollarSingleUnicodeEscapes = interp.Yes
	s.DollarSingleUnknownEscape = interp.DollarSingleUnknownDropsBackslash
	s.DollarSingleNul = interp.DollarSingleNulEndsTheSpan
	// `\x` here takes every hexadecimal digit that follows and a run past
	// two is a code point, so `$'\x00b'` is the one byte 0x0b where the
	// other shells read `\x00` and truncate. A run with no digit at all is
	// a zero byte, which this shell's truncation then makes into nothing.
	s.DollarSingleHexReadsEveryDigit = interp.Yes
	s.DollarSingleDigitlessEscapeIsAZeroByte = interp.Yes
	// And the braced spelling is the same reading with the braces doing the
	// ending: `$'a\x{263a}'` is a then e2 98 ba and `$'a\x{FF}'` is a then
	// ff, so a run past two digits is a code point here where bash keeps the
	// low byte. Measured 2026-09-22 under `LC_ALL=C` on ksh93u+ 2012-08-01
	// (#4165).
	s.DollarSingleBracedHex = interp.DollarSingleBracedHexIsACodePoint
	// An octal escape past 255 keeps the low byte, as in bash: `$'\401'` is
	// 01. Measured 2026-09-18 by `od` (#3415).
	s.DollarSingleOctalPastAByteDropsTheLastDigit = interp.No
	s.GetoptsAssignmentRestartsWord = interp.Yes
	// A cursor past the word after the last stays where it was set:
	// measured 2026-10-15, `set -- -a -b -c; OPTIND=100; getopts abc o` is
	// the end of the options with OPTIND still 100 (#6575).
	s.GetoptsCursorPastTheEnd = interp.GetoptsCursorPastTheEndIsKept
	s.GetoptsNewParametersRestartTheScan = interp.No
	// The one column that judges the name *before* scanning: measured
	// 2026-09-21, `set -- -a; getopts a opt-var` leaves OPTIND at 1 at
	// status 1, where bash, dash and BusyBox ash all leave it at 2.
	s.GetoptsRefusedNameStillScans = interp.No
	// `kill %1` reaches the job's process. dash aims at the group.
	s.KillJobSpecAimsAtTheGroup = interp.No
	// A stopped job is left stopped: measured 2026-09-25 through a
	// pseudo-terminal, `kill -0 %1` and `kill -WINCH %1` on a `kill
	// -STOP`ped `sleep` both leave `ps -o stat=` reading `T`, where `kill
	// -CONT %1` moves it to `S`.
	s.KillJobSpecContinuesAStoppedJob = interp.No
	// ksh93u+ alone refuses it, and by name: `kill -0 -- -1` is
	// `kill: -1: permission denied` at 1, where `-$$` is 0 and an
	// absent group is `no such process`.
	s.KillRefusesTheAllProcessesTarget = interp.Yes
	// Unreachable rather than measured: a failed redirection on a
	// declaration utility ends ksh93, so nothing reads the name after.
	s.ArrayOperandIsStoredPastAFailedOpen = interp.No
	// ksh93u+ reaches the target behind either spelling.
	s.KillTakesEndOfOptionsAfterTheSignal = interp.Yes
	// Measured 2026-09-26 against ksh93u+ 2012-08-01: `kill a b c` writes
	// one line and stops, where `kill 999999 999998` writes both — so the
	// stop is the malformed *word* and not a failure of any kind.
	s.KillKeepsGoingPastAnOperandThatIsNotAPid = interp.No
	// unanswered KillKeepsGoingPastAJobSpecThatNamesNoJob: ksh93u+
	// 2012-08-01 segfaults on a `%` spec that names no job — `kill %99` on
	// /bin/ksh is status 139 with no output at all — so no run of it reaches
	// the question. Measured 2026-09-26 (#4666).
	// The operands are read in the order they were written, and the segfault
	// is what says so: `kill a %99` is the complaint about `a` at status 1,
	// where a shell that had read the spec first would have crashed before
	// writing it.
	s.KillReadsJobSpecsBeforeTheOtherOperands = interp.No
	// This shell has only the stopped sentence, and that is measured
	// rather than read off the absence of the other one: with a running
	// job in *front* of a stopped one it still says it has stopped jobs,
	// where a shell reading the table would have reached the running job
	// and had nothing to say. Measured 2026-09-26 on ksh93u+ (#4544).
	s.JobsAtExitSentenceFollowsTheTableOrder = interp.No
	// A trim on `$@` runs over each field, as it does in bash.
	s.OperatorDistributesOverTheFieldList = interp.Yes
	// bash's answer here: OPTIND names the word until its last letter.
	s.GetoptsCountsTheWordAtItsFirstLetter = interp.No
	// Counted at its last letter here too, and the name gets a `?` when the
	// scan runs out (#3275).
	s.GetoptsCountsTheWordOnTheNextCall = interp.No
	s.GetoptsEndOfOptionsNamesIt = interp.Yes
	// A `case` that runs no command ends on its header's last command
	// substitution: measured 2026-10-16 on ksh93u+, `case a in $(false)) echo
	// m ;; esac; echo $?` writes 1 (#6710).
	s.CaseWithoutACommandKeepsTheSubstitutionStatus = interp.Yes
	// A produced integer reads in decimal whatever base the script
	// declared, which only the listing writes: measured 2026-10-16,
	// `typeset -i2 LINENO; echo $LINENO` is `1` and `typeset -p LINENO` is
	// `typeset -i 2 LINENO=1` (#6758).
	s.ProducedIntegerReadsInItsBase = interp.No
	// A `+`-prefixed word is an operand and ends the scan: measured
	// 2026-09-17 on ksh93u+ 2012-08-01, `getopts a o +a` is 1 with the name
	// `?` — which is worth measuring rather than inheriting, this shell's own
	// `set` and `typeset` reading `+x` as the sense of `-x`.
	s.GetoptsTakesAPlusPrefixedOption = interp.No
	// The `letter#` numeric type, which is this shell's alone: `getopts 'n#' o`
	// reads `-n 5` and `-n5` as the number 5 where the other three read `#` as a
	// second option letter. Measured 2026-09-16 on ksh93u+ 2012-08-01 (#2947).
	s.GetoptsOptionStringHasANumericType = interp.Yes
	// OPTERR is an ordinary variable here: measured 2026-09-17 on ksh93u+
	// 2012-08-01, a bad option is one line on stderr with it set to 0 as with
	// it set to 1.
	s.GetoptsOptErrSilencesTheComplaint = interp.No
	s.GetoptsClearsOptarg = interp.No
	s.GetoptsEmptiesOptargForAnArgumentlessOption = interp.No
	// OPTARG and OPTIND are the builtin's own here: `readonly OPTARG;
	// getopts a: o` says nothing at all and leaves `val` in OPTARG.
	// Measured 2026-09-16 on ksh93u+ 2012-08-01.
	// The end of the options unsets OPTARG here too, and the freeze stays on:
	// `OPTARG=written` after the loop is still refused. It reaches that
	// through the answer below rather than through an unset of its own —
	// OPTARG is the builtin's, so the clearing is not refused, and the
	// attribute is nobody's to remove. Measured 2026-09-16 on ksh93u+
	// 2012-08-01.
	s.GetoptsUnsetsOptargAtEndOfOptions = interp.Yes
	s.GetoptsClearingOptargIsARealUnset = interp.No
	// OPTARG is written after the name operand on every path, so an operand
	// spelled OPTARG ends holding the builtin's own store: `getopts x:
	// OPTARG -x6` leaves `6`, and the end of the options leaves it unset.
	// Measured 2026-10-15 on ksh93u+ 2012-08-01; see the axis.
	s.GetoptsOptargOrder = interp.GetoptsOptargAfterTheName
	s.GetoptsOwnParametersIgnoreAFreeze = interp.Yes
	// Unreachable while the answer above is yes — answered so that nothing
	// reports an axis this shell cannot be asked.
	s.GetoptsRefusedWriteEndsTheBuiltin = interp.No
	// The **name** is not the builtin's, so a freeze does refuse it — and
	// this shell is the one column that answers the refusal by which path
	// reached it. `N=kept; readonly N; getopts a: N` reports and returns 2
	// where the scan found `-a`, and ends the script at 2 where it had run
	// out. Measured 2026-09-17 over a script file, through `-c` and through
	// standard input, and for all three ways of running out — a non-option
	// word, a `--` and no words at all — with the silent form answering the
	// same.
	s.GetoptsFrozenNameAtTheEndOfTheOptionsIsFatal = interp.Yes
	// And that refusal leaves the builtin's own 2: measured 2026-10-15,
	// `readonly o; getopts a o; echo after $?` from `-c` is the refusal and
	// status 2 (#6588).
	s.GetoptsStoreRefusalLeavesZero = interp.No
	// A value the typed name will not take is refused as a freeze is, by
	// `getopts`, and reported at 1 with the builtin given up, by `read`:
	// measured 2026-10-15 on ksh93u+, `typeset -i n=5; getopts x n -y` is
	// `?: arithmetic syntax error` and [2] [5], and `read n m <<< "1+ b"` is
	// `read: 1+: more tokens expected` and [1] [5] [], the script going on
	// after both (#6563).
	s.GetoptsTypedValueFailureIsAFreeze = interp.Yes
	s.ReadTypedValueFailureIsAnAssignmentFailure = interp.No
	// A value a typed name will not take ends the script from a file as from
	// `-c`: measured 2026-10-15, `typeset -i n=5`, then `n=1+; echo same`,
	// then `echo next` in a script file is `1+: more tokens expected` and
	// nothing after it (#6631).
	s.TypedValueFailureGivesUpTheLine = interp.No
	// And `read` does not stop either: every frozen name is reported and
	// every other name is filled — `readonly a; printf 'x y\n' | { read a b; }`
	// leaves b holding `y` here, where bash, dash and BusyBox ash leave it
	// alone. The builtin reports 1 for it, whatever the read itself did, and
	// reports it once however many names were frozen (#3208).
	s.ReadRefusedWriteEndsTheBuiltin = interp.No
	// Unreachable while the answer above is no: the builtin never stops, so
	// there is no early stop to part from a failed write. Answered so that
	// nothing reports an axis this shell cannot be asked.
	s.ReadRefusedWriteIsOneOnTheLastName = interp.No
	// A frozen *name* is refused, and the refusal is not fatal: `read`
	// writes `warning: x: is read only` and the script runs on.
	s.ReadonlyRefusalInABuiltinIsFatal = interp.No
	// The scan position is the call's own — OPTIND and the place inside a
	// word both, reset on the way in and the caller's put back at the
	// return — for a function written with the `function` word, and shared
	// with the caller for one written `name() { … }`, which is why a
	// POSIX-form option-parsing helper here has to reset OPTIND itself
	// (#3321).
	s.GetoptsFunctionPosition = interp.GetoptsFunctionPositionIsLocalToAKeywordFunction
	// A call that unsets OPTIND and assigns it again leaves the caller that
	// value: measured 2026-10-15, `function f { unset OPTIND; OPTIND=3+4; };
	// f; echo $OPTIND` is `3+4` (#6633).
	s.OptindUnsetInACallStaysUnbound = interp.Yes
	// Once unset, OPTIND is never written by `getopts` again, and the scan
	// goes on from its own place: measured 2026-10-16, `getopts ab o -a -b;
	// unset OPTIND; getopts ab o -a -b` reads `b` and leaves the name unset
	// (#6660).
	s.GetoptsLeavesAnUnsetOptindUnset = interp.Yes
	// Reached through `typeset` in a function defined with the `function`
	// word, this shell having no `local`: the caller's position inside a
	// clustered word comes back with the number.
	s.GetoptsLocalOptindRestoresTheCursor = interp.Yes
	// Measured 2026-09-12: `OLDPWD=/nonexistent ksh -c 'echo $OLDPWD'` answers
	// the path it was given, and `cd -` then names it — this shell judges the
	// value when something tries to use it and not before.
	s.InheritedOldpwd = interp.InheritedOldpwdTaken
	// The depth, counted and told to every child, with no ceiling —
	// ksh93u+ 2012-08-01 answers as zsh does. It additionally gives the
	// name the integer attribute, which is #3099's row and not this one.
	// See interp.ShellLevelPolicy.
	s.ShellLevel = interp.ShellLevelCounted
	// Read whole or not at all: `SHLVL=3x` is counted from nothing.
	// Measured 2026-10-02 on 93u+ 2012-08-01 (#5145).
	s.ShellLevelReading = interp.ShellLevelReadsTheWholeValue
	// And a shell that replaces this process counts one deeper, which is the
	// other side of that split: measured 2026-09-18, `exec /usr/bin/env`
	// hands over `SHLVL=1` untouched and the shell it starts reads 2.
	s.ShellLevelExec = interp.ShellLevelExecCounted
	// What an interrupt from outside does while a foreground program runs.
	// See interp.Semantics.InterruptWaitsForTheProgram (#5416).
	s.InterruptWaitsForTheProgram = interp.InterruptWaitsForALoneProgram
	// And the name this shell gives the directory it starts in: a `PWD` it
	// was handed is kept whatever it says, and with none handed over the
	// directory is named under `$HOME` where it sits there — where three of
	// the panel simply ask the kernel. Measured 2026-09-13 under the macOS
	// `TMPDIR`, which is reached through a symbolic link.
	s.StartupPwdName = interp.StartupPwdNameFromTheEnvironmentOrHome
	s.CdWithoutHomeIsAnError = interp.Yes
	// Nothing is seeded at startup, and a `HOME` that has been removed is an
	// absent one: measured 2026-09-26, `env -u HOME ksh -c 'HOME=/tmp; unset
	// HOME; cd'` is 1 here and 0 in zsh. See
	// Semantics.StartupFillsAnAbsentHome and CdRemembersAHomeThatWasUnset.
	s.StartupFillsAnAbsentHome = interp.No
	s.CdRemembersAHomeThatWasUnset = interp.No
	s.CdDashPrintsTheDirectory = interp.Yes
	// `cd -` reads the OLDPWD parameter: `cd /; OLDPWD=/usr; cd -` goes to
	// /usr. Measured 2026-10-03.
	s.CdDashFollowsTheShellsOwnRecord = interp.No
	// ksh93 moves and then keeps the name it had already built. Measured
	// 2026-09-26 on /bin/ksh (AT&T 93u+): with `d` renamed to `e`, `cd .` is
	// 0 and `$PWD` stays `…/d`, `cd s` is 0 and `$PWD` reads `…/d/s` — and
	// `ls` in there shows the real subdirectory's file, so the move is real
	// and only the name is stale. Its own `pwd -P` agrees with it and
	// disagrees with the other five, which is the same column never asking
	// the kernel where it is. See Semantics.CdDestinationIsNotThere.
	s.CdDestinationIsNotThere = interp.CdDestinationNotThereEntersAndKeepsTheBuiltName
	// `cd nosuch/..` is refused and `cd ..` out of a renamed directory walks
	// into whatever took the old name: this column looks at a component of
	// the *operand* and cancels one belonging to `$PWD` unseen, which is
	// neither of the answers the other four hold. Read on `/bin/ksh` (AT&T
	// 93u+ of 2012) and on ksh93u+m 1.0.10 in a container, which agree on
	// those rows; deeper operands in the renamed fixture part between the two
	// builds and are not modeled. See
	// Semantics.CdCancelsADotDot (#4627, #4668).
	s.CdCancelsADotDot = interp.CdDotDotLooksWithinTheOperand
	// `cd` pushes nothing. Measured 2026-09-26 on ksh93u+ 2012-08-01
	// (`${.sh.version}` is `Version AJM 93u+ 2012-08-01`): `dirs` is `dirs:
	// not found`, and `set -o` names no option with `pushd` in it — the same
	// grep finds `errexit` there.
	s.CdPushesTheDirectoryItLeaves = interp.No
	s.PrintfAssignsWithV = interp.No
	s.PrintfRejectsUnknownOption = interp.Yes
	s.TrapParsesOptions = interp.Yes
	s.TrapPrintsWithP = interp.Yes
	s.TrapPrintsBareWithConditions = interp.Yes
	// And that bare listing writes DEBUG's and ERR's action quoted, a
	// signal's as it was set: measured 2026-12-28, `trap "echo T" DEBUG;
	// trap -p DEBUG` is `'echo T'` and the same for USR1 is `echo T` (#8021).
	// See interp.Semantics.TrapBareListingQuotesAPseudoCondition.
	s.TrapBareListingQuotesAPseudoCondition = interp.Yes
	// `trap "" DEBUG` and `trap "" ERR` take the trap away, where EXIT and a
	// signal keep the empty action: measured 2026-12-28, `trap "" ERR;
	// trap` lists nothing (#8021). See
	// interp.Semantics.EmptyActionTakesAPseudoTrapAway.
	s.EmptyActionTakesAPseudoTrapAway = interp.Yes
	s.TrapPrintsBareWithP = interp.No
	s.TrapListsSignalsWithL = interp.No
	// The one dialect that refuses `trap EXIT`, and the refusal is fatal.
	s.TrapOneArgumentIsACondition = interp.No
	// A number this kernel delivers that no name in the table covers is a
	// condition here. Measured 2026-09-19 on linux/arm64, ksh93u+ in Debian
	// bookworm, the script file `trap 'echo CAUGHT' $1; kill -$1 $$; echo
	// SURVIVED`: 15, 40 and 64 all print CAUGHT then SURVIVED at 0.
	s.TrapTakesASignalNumberItCannotName = interp.Yes
	// ERR and DEBUG but not RETURN. Both follow the script into functions;
	// only DEBUG follows it into a subshell — measured, a command
	// substitution there captures the DEBUG handler's output and not the
	// ERR handler's.
	s.TrapHasErrCondition = interp.Yes
	s.TrapHasDebugCondition = interp.Yes
	s.TrapHasReturnCondition = interp.No
	s.ErrTrapRunsInsideFunctions = interp.Yes
	s.ErrTrapRunsInSubshells = interp.No
	// unanswered ErrtraceReachesSubshells: see the axis; never reached here.
	// And every call is a second place it fires, whatever the trap was
	// doing when the call began: with the trap carried into functions as
	// well, `f(){ g; }; g(){ h; }; h(){ false; }; f` writes four E lines —
	// the failure and each of the three calls — where bash writes one and
	// zsh writes one.
	s.ErrTrapRefiresForTheCommandItFiredInside = interp.ErrTrapAlwaysRefires
	// An error inside a handler ends the handler, for a signal's, ERR's and
	// DEBUG's alike, and the error itself raises no ERR. Measured 2026-10-02
	// on 93u+ 2012-08-01, see interp.HandlerErrorReach (#5360).
	// A name may hold the locale's letters and digits past ASCII:
	// `hähä=3; echo $hähä` writes 3 under `LC_ALL=en_US.UTF-8` on 93u+
	// 2012-08-01, measured 2026-10-02 (#5153).
	s.NamesTakeTheLocalesLetters = interp.Yes
	// An exported name past ASCII reaches a child here: measured 2026-10-02
	// on ksh93u+ 2012-08-01, `export ñ=1 a=2; /usr/bin/env` lists both. See
	// Semantics.NameBeyondASCIIStaysOutOfTheEnvironment.
	s.NameBeyondASCIIStaysOutOfTheEnvironment = interp.No
	// `${v/#%pat/rep}`: the two anchors together, or a start anchor over a
	// `%`. Measured 2026-10-02. See Semantics.ReplacementAnchorsCombine.
	s.ReplacementAnchorsCombine = interp.No
	// A bare `trap` inside the running EXIT trap lists it (nothing here,
	// measured 2026-10-02). See Semantics.ExitTrapListedWhileItRuns.
	s.ExitTrapListedWhileItRuns = interp.No
	// A trap's action is listed as it was written: measured 2026-10-02 on
	// ksh93u+, `trap 'echo E;   trap' USR1; trap` keeps the three blanks.
	// See Semantics.TrapActionListedFromItsParse.
	s.TrapActionListedFromItsParse = interp.No
	s.AHandlersErrorEnds = interp.HandlerErrorEndsTheHandler
	// Several handlers waiting together run highest signal number first,
	// whatever order they came in. Measured 2026-10-31 on ksh93u+; see
	// interp.WaitingHandlerOrder (#7039).
	s.WaitingHandlersRun = interp.WaitingHandlersRunDownTheSignalNumbers
	// And one of them that lost its trap to an earlier one before its turn
	// runs nothing: `trap - HUP` in USR2's handler, with both waiting, goes
	// on with no HUP. Measured 2026-11-01 on ksh93u+; see
	// interp/waitingtrapgone.go (#7170).
	s.WaitingSignalWithoutItsTrapIsResent = interp.No
	// And one that arrived again while it waited runs once: `kill -USR1 $$
	// $$` is `T after`, as are two `/bin/kill`s 0.2 s apart during one
	// `/bin/sleep`. Measured 2026-11-01 on ksh93u+; see
	// interp/waitingsignalagain.go (#7166).
	s.WaitingSignalArrivingAgainRunsOnce = interp.Yes
	// But `CHLD` runs once per child, however many ended while it waited:
	// two background children ending during one `/bin/sleep` are `C C`.
	// Measured 2026-12-25 on ksh93u+; see interp/waitingsignalagain.go
	// (#7242).
	s.WaitingChildConditionArrivingAgainRunsOnce = interp.No
	// And a `wait` waits every child out with CHLD trapped: `S1 & S6 &
	// wait` is `C C`, 0. Measured 2026-12-26 on ksh93u+ (#7714).
	s.ChildConditionEndsAWait = interp.ChildConditionNeverEndsAWait
	s.ErrTrapFiresForAnErrorTheShellGaveUpOver = interp.No
	// `printf '[%q]'` with no operand is `[]`, measured 2026-10-02 on 93u+
	// 2012-08-01 (#5153).
	s.PrintfQuoteOfNoArgumentIsEmpty = interp.Yes
	// An element store arithmetic refuses fails the expression, as `1/0`
	// does. Measured 2026-10-02 on 93u+ 2012-08-01 (#5145).
	s.ArithStoreRefusalIsAnError = interp.Yes
	// `inf` and `nan` are names like any other, unset ones reading as
	// nothing a script can use. Measured 2026-10-02 on 93u+ 2012-08-01
	// (#5145).
	s.ArithInfAndNaNAreConstants = interp.No
	// unanswered ReadDelimiterIsTheLocalesCharacter: 93u+ 2012-08-01 follows
	// neither reading of a delimiter of more than one byte — see the field —
	// so the shell refuses by name rather than choosing one (#5153).
	// A pipeline whose last element ran here is judged by that element's own
	// status, and a builtin or a function there is judged twice: `true |
	// false` writes EE and `true | /usr/bin/false` writes E, and `set -o
	// pipefail; false | true` writes nothing (#2921).
	s.FailingPipelineWhoseLastElementRanHere = interp.PipelineJudgedAsItsLastElement
	s.DebugTrapRunsInsideCalls = interp.Yes
	s.DebugActionArmingErrExitSkipsTheCommand = interp.No
	s.DebugTrapRefiresOnEnteringAFunction = interp.No
	// The same heads as the bash columns, and two measured departures: the
	// menu loop's head repeats with its replies the way the list loop's
	// repeats with its words, and an arithmetic `for`'s initializer or step
	// that the script did not write fires nothing.
	s.DebugTrapCompoundHeads = interp.DebugTrapHeadsEveryPassAndWrittenParts
	// A repeated `for` or `select` head names the line the body got to.
	s.DebugListLoopHeadKeepsTheLine = interp.Yes
	// And a pipeline has no rule of its own here: the trap is carried into
	// a subshell, so each element fires wherever it runs, with that
	// element's redirections already in place. Measured: `trap 'echo d'
	// DEBUG; echo a | tr a-z A-Z` writes `d D A`, and the upper-case `D`
	// is the first element's own action written down the pipe.
	s.DebugTrapPipelines = interp.DebugTrapPipelineInEachElement
	// Per operand, and the same file measured the same day writes the same
	// firings here as in the bash columns, `${.sh.command}` naming the
	// operand each one stands for. Measured on ksh93 AJM 93u+ 2012-08-01
	// (#4556).
	s.DebugTrapSublists = interp.DebugTrapSublistPerOperand
	s.DebugTrapRunsInSubshells = interp.Yes
	// Ahead of the command, and the same file measured the same day writes
	// the same five lines here as in the bash columns — `2`, `A`, `3`,
	// `4 st=1`, `B`. There is no option in this shell that moves it.
	s.DebugTrapRunsBeforeTheCommand = interp.Yes
	// But not ahead of the expansion: the words are expanded first, so
	// `i=0; trap 'echo "T i=$i"' DEBUG; echo $((i+=1))` is `T i=1`
	// (#8001). See interp.Semantics.DebugTrapFiresOnceTheWordsAreExpanded.
	s.DebugTrapFiresOnceTheWordsAreExpanded = interp.Yes
	// And again for each redirection: `echo b 2>/dev/null >&2` fires
	// `[echo b]`, `[2> /dev/null]` and `[1>& 2]` (#8019). See
	// interp.Semantics.DebugTrapFiresForEachRedirection.
	s.DebugTrapFiresForEachRedirection = interp.Yes
	// And for each stored assignment: `x=1 y=2 true` fires `[true]`, `[x=1]`
	// and `[y=2]`, and `x=1 :` fires `[x=1]` ahead of `[:]` (#8019). See
	// interp.Semantics.DebugTrapFiresForEachPrefixAssignment.
	s.DebugTrapFiresForEachPrefixAssignment = interp.Yes
	// And for each assignment a declaration is handed: `typeset y=1 z=2 w`
	// fires `[y=1]`, `[z=2]` and `[typeset y z w]` (#8019). See
	// interp.Semantics.DebugTrapFiresForEachDeclarationAssignment.
	s.DebugTrapFiresForEachDeclarationAssignment = interp.Yes
	// And a compound head fires once it is expanded, naming what it came to:
	// `for i in a b` fires `[for i in a]` with `$i` already `a` (#8020). See
	// interp.Semantics.DebugTrapHeadFiresOnItsExpansion.
	s.DebugTrapHeadFiresOnItsExpansion = interp.Yes
	// `(trap)` and `$(trap)` still list the parent's traps, EXIT included —
	// measured, and the working state is still reset: `trap 'echo x' USR1;
	// (trap)` prints the trap it will not fire. A pipeline element or a
	// background job lists nothing: `trap | cat` is empty where `(trap)` is
	// not, which is the split issue #339 measured.
	s.SubshellKeepsTrapListing = interp.Yes
	// And a pipeline element the shell forks dies of a handled signal it is
	// sent: the handler is not kept there. Measured 2026-11-02 on ksh93u+,
	// the element's pid read as a child's parent (#7327).
	s.PipelineElementKeepsTheTraps = interp.No
	s.ALoneTrapCommandKeepsTrapListing = interp.No
	s.KeptTrapListingIncludesExit = interp.Yes
	s.UmaskPrintsFourDigits = interp.Yes
	s.UmaskSetWithSPrints = interp.No
	s.UlimitBlockIsKilobyte = interp.No
	// An empty operand is a limit of nought, silently, and leaves the limit
	// at 0 afterwards (#3064). Measured 2026-09-18.
	s.UlimitEmptyOperandIsZero = interp.Yes
	// CDPATH is the **whole** of how a relative operand is resolved here: a
	// search that misses is `cd: target: [No such file or directory]` at 1
	// with the directory right there, and a `./` operand is searched too
	// rather than exempted (#2896). Measured 2026-09-18.
	s.CdpathReplacesTheRelativeLookup = interp.Yes
	s.UlimitSetsBothLimits = interp.Yes
	// No keyword either way here; the operand is an expression instead,
	// so `hard` is a parameter and the complaint is that it is not set.
	s.UlimitTakesHardKeyword = interp.No
	s.UlimitTakesSoftKeyword = interp.No
	s.UlimitOperandIsArithmetic = interp.Yes
	s.BadOptionToSpecialBuiltinFatal = interp.Yes
	// A redirection that cannot be made is a special builtin's failure too,
	// and this shell keeps the POSIX rule without needing a mode to be in:
	// `exec 3>/nope/x` stops the script at 1.
	// The number is read and the failure is the descriptor's, not the
	// word's — this shell has no width rule of its own here.
	s.MultiDigitDuplicationTargetIsAnError = interp.No
	s.RedirectErrorOnSpecialBuiltinFatal = interp.Yes
	// `>&` is a duplication and nothing else here: `echo hi >&qq` is
	// `qq: bad file unit number` and no file is made.
	s.GreatAmpTarget = interp.GreatAmpTargetIsADescriptor
	// ksh93 has the move operator too and reads it as one operation: the
	// descriptor changes number. So both halves are the command's redirection
	// and both are taken back — `exec 5<f; true 6<&5-` leaves 5 open, where
	// bash leaves it closed — and the number the source gives up is the one
	// `{v}<&$w-` receives, so the name answers with `$w`'s own number.
	s.FdMove = interp.FdMoveRelocates
	// Read off the expansion: `x=9-; exec 4<&$x` moves 9 (#6746). See
	// interp.Semantics.FdMoveSuffixMustBeWritten.
	s.FdMoveSuffixMustBeWritten = interp.No
	s.DuplicationTargetError = interp.DuplicationTargetErrorCarriesOn
	// A process substitution is a word of its own in ksh93u+, so a target
	// never has more after one; answered for the shape all the same, which
	// is what opening the path does (#6766). See
	// interp.Semantics.SubstitutionTargetWithMoreIsRefused.
	s.SubstitutionTargetWithMoreIsRefused = interp.No
	// A redirection target's substitution body: `set -x; cat < <(echo hi)` writes `+ echo hi`, measured
	// 2026-10-16 (#6799). See
	// interp.Semantics.RedirectTargetSubstitutionBodyIsTraced.
	s.RedirectTargetSubstitutionBodyIsTraced = interp.Yes
	// Fatal to `export` and `readonly` and not to `unset`, which prints the
	// same kind of complaint, returns 1 and carries on. Not `unset` being
	// less special: a bad *option* to it is fatal, just above.
	s.BadNameToDeclarationFatal = interp.Yes
	s.BadNameToUnsetFatal = interp.No
	// And not to `read`, which is not a special builtin in any shell.
	// And not to `printf`, which has no `-v` here — measured 2026-09-17,
	// `printf -v '1x' %s Q` is `printf: -v: unknown option` and a usage line
	// at 2 — but does have a `%n`, whose operand is judged the same way:
	// measured 2026-09-26, `printf 'abc%n' '1bad'; echo "after"` writes
	// `printf: 1bad: invalid variable name` at 1 and then `after`, so the
	// refusal costs the script nothing beyond its own status. This was
	// unanswered until `%n` landed and gave the question a route.
	s.BadNameToPrintfFatal = interp.No
	s.BadNameToReadFatal = interp.No
	// And `getopts`: measured 2026-09-18, `echo A; getopts x 1bad -x; echo
	// "B st=$?"` writes all three lines here, so the refusal costs the
	// script nothing beyond its own status (#3555).
	s.BadNameToGetoptsFatal = interp.No
	// Not fatal here either, and ksh93 goes further than any other member of
	// the panel in saying so: it calls the refusal a *warning*.
	s.UnsetReadonlyFatal = interp.No
	s.DeclarationNameOperands = interp.PlainNamesOnly
	s.UnsetNameOperands = interp.PlainNamesOnly
	s.ReadNameOperands = interp.PlainNamesOnly
	// The prompt operand is this shell's invention: `read "v?Name: "` reads
	// into v and writes the prompt at a terminal. A `?` with nothing in front
	// of it leaves an empty name, and ksh93 refuses that rather than reading
	// into REPLY — `read "?p"` is `read: : invalid variable name`, the
	// complaint naming the empty word it was left with. zsh took the form and
	// not that half of it.
	s.ReadPromptOperand = interp.ReadPromptNeedsANameBeforeIt
	// The first operand is judged before the stream is touched:
	// `printf 'AAA\nBBB\n' | { read 1bad; cat; }` prints both lines.
	s.ReadRefusesABadNameBeforeReading = interp.Yes
	s.ReadJudgesEveryNameBeforeReading = interp.No
	// A count stops it judging past the first operand, though:
	// `read -n 3 a 1bad` is quiet here and `read a 1bad` is not, measured
	// with both count letters. The first operand is still judged —
	// `read -N 3 1bad` is refused — so it is the names after it that a
	// count releases.
	s.ReadCountJudgesTheNamesAfterTheFirst = interp.No
	// See interp.Semantics.ReadCountFillsTheFirstNameWhole (#6776).
	s.ReadCountFillsTheFirstNameWhole = interp.Yes
	s.DeclarationTakesASubscript = interp.Yes
	// And the letter lands on the array: measured 2026-09-17,
	// `a=(1 2 3); export 'a[1]'=v` leaves `typeset -x -a a` and puts `a=1`
	// in a child's environment, and the valueless spelling agrees.
	s.ExportThroughASubscriptedOperandRecordsTheLetter = interp.Yes
	// The declaration builtins take one as well — `typeset a[1]=v` creates
	// the element — so this shell gives the two the same answer where bash
	// splits them.
	s.TypesetTakesASubscript = interp.Yes
	s.UnsetTakesASubscript = interp.Yes
	// And an element removed from an array a subshell has only inherited
	// takes the whole array with it, for the rest of that subshell:
	// measured 2026-09-17, `a=(1 2 3); ( unset "a[1]"; echo "[${a[*]}]" )`
	// prints `[]` here and `[1 3]` in the other two columns, with the
	// parent's array whole in all three. A write in front of it makes the
	// unset ordinary, and an array the subshell made itself is ordinary.
	s.UnsetElementEmptiesAnUnwrittenArrayInASubshell = interp.Yes
	// `read 'a[2]'` fills the element, measured 2026-09-10 on `a=(x y z)`.
	s.StoreOperandTakesASubscript = interp.Yes
	// And `getopts` takes one too, which bash does not: measured
	// 2026-09-18, `getopts x 'o[1]' -x` is 0 here with the letter in
	// `${o[1]}` (#3555).
	s.GetoptsOperandTakesASubscript = interp.Yes
	// This column really does evaluate the brackets, and `@` is not an
	// operand: measured 2026-09-17, `r=(1 2 3); read 'r[@]'` is
	// `read: @: arithmetic syntax error` at 1 with the array whole and the
	// rest of the line still running. `r[*]` answers the same way. That is
	// not what the same shell says to the *assignment* `r[@]=Z`, which is
	// `@: invalid subscript in assignment` and ends the input — the reason
	// this is a field of its own rather than the assignment's read twice.
	s.StoreOperandWholeArraySubscript = interp.StoreOperandWholeArraySubscriptIsAnExpression
	// And over a **table** the brackets are a key rather than an
	// expression, so the operand stores one: measured 2026-09-17,
	// `typeset -A m; m[k]=v; read 'm[@]'` on `Z` is status 0 with the keys
	// `@` and `k` standing. This column swaps sides between the operand and
	// the assignment — `m[@]=Z` is `@: invalid subscript in assignment` and
	// ends the input — which is why the operand has a field of its own.
	s.StoreOperandWholeArraySubscriptOverATable = interp.WholeArraySubscriptIsAnOrdinaryKey
	// And nothing a declaration carries makes it refuse the element:
	// measured 2026-09-07, `typeset -i a[1]=0x10` reads back 16,
	// `readonly a[1]=v` writes v and freezes `a` over it, and a declaration
	// inside a function writes the caller's array, which is this shell's
	// answer about scope rather than about subscripts.
	// The refusal is fatal and the rest of the operand list is declared
	// anyway: measured 2026-09-07, `export ok1=1 ":" ok2=2` read back from
	// an EXIT trap leaves both set, wherever the bad name stands.
	// `read -A` of a line that splits into nothing leaves one empty element
	// rather than none — measured 2026-09-07, and the same for a line of
	// nothing but IFS whitespace. bash leaves none. The closing whitespace
	// run itself opens no field here, which is where this shell parts from
	// zsh.
	s.ReadNoFieldsIsOneEmptyElement = interp.Yes
	s.ReadTrailingWhitespaceEndsAField = interp.No
	// bash's answer about the whitespace half of IFS, and the only other
	// column that gives it: with `IFS` the vertical tab alone, `a\v\vb` is
	// two fields here and three in dash, zsh and BusyBox ash.
	s.IFSWhitespaceIsEverySpaceCharacter = interp.Yes
	// A bare `read` trims the record the way a named operand's value is
	// trimmed, so a line with two spaces at each end reaches REPLY with
	// none of them. zsh's answer; bash and BusyBox ash keep them.
	s.BareReadTakesTheLineWhole = interp.No
	s.BadNameDeclaresTheOperandsAfterIt = interp.Yes
	// What carries past the refusal is the values and not the declaring:
	// `command readonly 1y z=2` leaves `z=2` writable, and `command readonly
	// x+=5` leaves `x=05` writable. Measured 2026-10-27 on ksh93u+ (#6510).
	s.BadNameEndsTheDeclaringNotTheAssigning = interp.Yes
	s.SubscriptedOperandTakesTheIntegerAttribute = interp.Yes
	// And the container letter, taken here too — what this shell then does
	// with the subscript is TableLetterReachesItsOwnOperandsSubscript and
	// not this question.
	s.SubscriptedOperandTakesTheContainerAttribute = interp.Yes
	s.SubscriptedOperandTakesALocalDeclaration = interp.Yes
	s.ReadonlyElement = interp.ReadonlyElementWritten
	// `@` is not a spelling for the whole array here. The brackets hold an
	// arithmetic expression as they do everywhere else, `@` is not one, and
	// the operand is reported as a bad subscript with the array left as it
	// was — the only shell in the panel that does not clear it.
	// A subscript naming no element of a name that is no array is quiet here:
	// `a=v; unset "a[1]"` says nothing and succeeds, where bash refuses it.
	// `a[0]` names the string — a scalar is the one element at the base — and
	// takes the whole name away, which both shells that read elements do.
	s.UnsetSubscriptOnAScalarIsAnError = interp.No
	s.UnsetArraySpan = interp.UnsetArraySpanIsAnExpression
	// Brackets with nothing between them hold an expression that is empty,
	// and an empty expression is zero — so the operand is element zero and
	// not the number zero. Measured 2026-09-10: `a=(5 6 7); $(( a[] ))` is 5,
	// `typeset -A m; m[""]=4; $(( m[] ))` is 4, and `(( a[]++ ))` steps the
	// first element. The stream stays clean and the status stays 0, which is
	// the only one of the three answers the panel gives that says nothing.
	s.EmptyArithSubscript = interp.EmptyArithSubscriptIsTheEmptyExpression
	// The one column that reads it at the parameter site too, and by the same
	// rule: the brackets hold an expression that happens to be empty, so
	// `a=(5 6 7); ${a[]}` is `5`, `s=hi; ${s[]}` is `hi` and `${m[]}` is the
	// value under the empty key (#1763).
	s.EmptyParamSubscriptIsAnError = interp.No
	// An empty key is a key: measured 2026-09-12, `typeset -A m; m[""]=4`
	// leaves one element under the empty key here and is refused in bash
	// (#1938).
	s.EmptyAssociativeKeyIsAnError = interp.No
	// The two directions part here, which is why they are two axes. Measured
	// 2026-09-12: `typeset -A h; h[k]=v; typeset -a h` is `typeset: cannot
	// change associative array h to index array` and the **script ends**,
	// where `typeset -a a=(x y); typeset -A a` converts and carries the
	// elements over as the keys `0` and `1` — `typeset -A a=([0]=x [1]=y)`,
	// with `${a[0]}` reading `x` afterwards (#1375).
	s.TableUnderAnArrayDeclaration = interp.CompoundKindChangeEndsTheScript
	s.ArrayUnderATableDeclaration = interp.CompoundKindChangeKeepsTheElements
	// And the literal form converts in both directions without a word, which
	// is what makes it a second pair of fields rather than a widening of the
	// first: this shell ends the script over the valueless array letter and
	// takes the identical letter carrying a literal. Measured 2026-09-12,
	// `typeset -A h; h[k]=v; typeset -a h=(x)` lists `typeset -a h=(x)` at 0
	// and `typeset -a a=(x y); typeset -A a=([k]=v)` lists `typeset -A
	// a=([k]=v)` at 0 -- the old elements gone in both, where the valueless
	// table letter carries them across (#2287).
	s.TableUnderAnArrayLiteralDeclaration = interp.CompoundKindChangeEmptiesTheName
	s.ArrayUnderATableLiteralDeclaration = interp.CompoundKindChangeEmptiesTheName
	// A literal of **bare words** on a table is a third question again, and
	// the one this shell answers alone: it reads the parentheses as an index
	// array's value and will not put one in a table. Measured 2026-09-13,
	// `typeset -A m=(alpha one)` is `cannot append index array to associative
	// array m` and **the input ends**, where bash and zsh both pair the words
	// off and list `[alpha]=one`. The same for `m=(alpha one)` on a name
	// already *declared and empty* and for the `+=` spelling; a literal with
	// no element written in it — `typeset -A m=()` — is taken, and a
	// replacing literal onto a table that **has** an element converts the
	// name instead of complaining. The axis carries those rows (#2611).
	// unanswered BareElementsInATableLiteralAreEachOneValue,
	// BareElementsInATableLiteralMustPairOff: the line below is the reason —
	// a bare element in a table literal is refused here before anything
	// expands it, so there is no field to count and no arity to be odd.
	// Measured 2026-09-26 on ksh93u+ 2012-08-01: `typeset -A h=(a 1 b)` and
	// the even `typeset -A h=(a 1 b 2)` earn the same `cannot append index
	// array to associative array h`, so the count does not reach a decision.
	s.BareElementsInATableLiteralEndTheScript = true
	// `a[@]=Z` is refused for either kind of name, in a sentence about the
	// *subscript* rather than about the name, and the input ends under both
	// separators. The only column that answers the two questions alike.
	// Measured 2026-09-12, `x=(p q); x[@]=Z` and `typeset -A m; m[k]=v;
	// m[@]=Z` are both `@: invalid subscript in assignment` (#2285).
	s.WholeArraySubscriptAssigningAnArray = interp.WholeArraySubscriptIsInvalidInAnAssignment
	s.WholeArraySubscriptAssigningATable = interp.WholeArraySubscriptIsInvalidInAnAssignment
	// And the same refusal for the spelling written as a table literal's
	// key, with the elements in front of it already stored: measured
	// 2026-10-15, `typeset -A a; set -x; a=([k]=1 [*]=s)` is `+ a[k]=1`, then
	// `*: invalid subscript in assignment`, status 1, and nothing after it
	// runs; `[@]=`, `typeset -A a=([*]=s)`, `a+=` and an undeclared
	// `a=([1]=1 [*]=2)` are refused alike (#6686).
	s.WholeArraySubscriptKeyInATableLiteral = interp.WholeArraySubscriptIsInvalidInAnAssignment
	// Through a reference the table takes the key, which is **not** this
	// column's answer to either field above and is the reason the route has
	// a field of its own. Measured 2026-09-20 on ksh93u+: `typeset -A
	// m=([k]=v); nameref n=m[@]` is taken at 0, `n=Z` leaves `[@]=Z` beside
	// `[k]=v`, and the rest of the line runs — where the bare `m[@]=Z` is
	// `@: invalid subscript in assignment` and ends the input.
	//
	// The *array* half of the same route is unreachable here and needs no
	// field: a subscript that is not a key is evaluated when the reference
	// is aimed, so `x=(p q); nameref b=x[@]` is `typeset: @: arithmetic
	// syntax error` and the input ends before any store. That asymmetry is
	// this column's alone — bash takes both declarations and refuses both
	// stores.
	s.WholeArraySubscriptThroughAReferenceToATable = interp.WholeArraySubscriptIsAnOrdinaryKey
	// And reading one says nothing either: measured 2026-09-12, `typeset -A
	// m; m[k]=v; w=; ${m[$w]}` is the empty string at status 0 with no
	// diagnostic, where bash names the table (#1972).
	s.EmptyAssociativeKeyIsReportedWhenRead = interp.No
	// And its *length* is the `0` an absent element gives, silently:
	// measured 2026-09-12, `typeset -A m; m[k]=v; w=; echo "[${#m[$w]}]";
	// echo after` is `[0]`, `after` and status 0, with zsh and against bash
	// (#2286).
	s.EmptyAssociativeKeyRefusesTheLength = interp.No
	// The bash column's answer for whether an empty positional list is a set
	// parameter: measured 2026-09-12, `set --; "${@-word}"` is `word` here
	// and `${@=abc}` is `${@=abc}: bad substitution` because the operator
	// fires at all (#1941).
	s.PositionalListWithNoneIsSet = interp.No
	// It agrees with bash about what an empty `$@` takes with it, which is the
	// one of the three brace-free readings that reaches both sides of the list:
	// `"$e$@"` and `"$@$e"` are each no argument at all.
	s.EmptyListTakesTheWord = interp.EmptyListReachTheWord
	// This shell's own order for a frozen name in a prefix, and it is
	// neither of the two this axis began with: the name is checked ahead of
	// everything the command does in front of a **function** and a **special
	// builtin**, and the redirections are opened first in front of a regular
	// builtin and an external (#1943, #3314).
	//
	// That is the same split Semantics.PrefixExpandedBeforeTheRedirections
	// draws below and the same set this shell keeps a prefix for, which is
	// what says it is one persistence rule read twice rather than two rules
	// that agree. Measured 2026-09-18, a script file under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C` with standard input on /dev/null, each
	// line its own `( … )` with `readonly V=0` in front and `> /nope/f`
	// behind: `:`, `typeset q=2`, `command eval :`, `command :` and a
	// function all write `V: is read only` and never the file's complaint,
	// where `print hi` and a name nothing answers for write the file's
	// alone at 1.
	//
	// The issue's case is the first of those through a redirection that
	// *succeeds*: `V=1 export > /dev/null 2>&1` writes the complaint here
	// because the check happens before the `2>&1` is in force.
	s.PrefixToAFrozenNameIsCheckedFirst = interp.FrozenPrefixCheckedFirstWhereItPersists
	// And whatever the order against the redirections, the frozen name's
	// own *value* is evaluated first and its failure is what is written —
	// `readonly r=1; r=$((1/0)) echo RAN` is the division here (#4685).
	s.FrozenPrefixIsCheckedBeforeItsValue = interp.No
	// The same as the bash column: measured 2026-09-11 on ksh93u+,
	// `typeset -A m; m[k]=9; $(( m[*] ))` is 0.
	s.ArithWholeArraySubscriptIsTheSlice = interp.No
	// And it is not reported either: the brackets hold a text that is no
	// expression and the arithmetic says so, abandoning it. Measured
	// 2026-09-12, `a=(3 4 5); $(( a[*] ))` is `*: arithmetic syntax error`
	// at status 1, where bash reports and answers zero (#1978).
	s.ArithWholeArraySubscriptIsReportedAsBad = interp.No
	// A subscript whose quotation never closes is read as the key it looks
	// like here: measured 2026-09-20 on ksh93u+, `typeset -A a; k="q'r";
	// a[$k]=4; let "++a[$k]"` leaves 5 under the three-character key,
	// where bash 5.3.20 calls the subscript bad and leaves 4 (#3796).
	s.ArithSubscriptQuotationMustClose = interp.No
	// A `let` operand's subscript is not a quoting context here, where the
	// same brackets inside `(( … ))` are one — so this is the axis above's
	// neighbor and not a second spelling of it. Measured 2026-09-20 on
	// ksh93u+ from a script file with `typeset -A a; a[k]=1; a['"k"']=2`:
	// `(( ++a["k"] ))` leaves the bare `k` at 2, with bash 5.3.20, and
	// `let '++a["k"]'` leaves `k` at 1 and the three-character key at 3.
	// `let '++a[\k]'` keeps the backslash the same way, so quote removal is
	// not run over the operand rather than a character being spared. The
	// shape a script meets is `k="q'r'z"; let "++a[$k]"`, where the
	// apostrophes a value carried are two characters of the key here and
	// bash's quotation to remove (#3871).
	s.ArrivedSubscriptIsAQuotingContext = interp.No
	// And an apostrophe a script writes inside a subscript does not stop
	// the expansion it holds: measured 2026-09-20 on ksh93u+ 2012-08-01
	// from a script file, `typeset -A m; kq=q; (( m['$kq'] = 42 ))` stores
	// under `q` here where bash 5.3.20 stores under the three characters
	// `$kq`. Reached through a subscript that arrived already expanded the
	// two agree on `$kq`, which is what makes the written spelling its own
	// question (#3942).
	s.WrittenSubscriptQuotationStopsItsExpansion = interp.No
	// And performing it ends the key there: measured in the same run,
	// `typeset -A m; kq=q; (( m[q'$kq'z] = 42 ))` stores under `q` here —
	// the `z` a script wrote after the run is gone — where bash 5.3.20
	// keeps `q$kqz` and zsh 5.9.2 `q'q'z`. `(( m['$kq'z] = 42 ))` beside it
	// leaves the key empty, and `(( m['q'z] = 42 ))` with no expansion in
	// the run is `qz` in every column, which is the control (#3968).
	s.SubscriptQuotationEndsTheKey = interp.Yes
	// And the same for a subscript that expanded to nothing, which this
	// shell reads as the empty expression exactly as it reads the written
	// `${a[]}`: measured 2026-09-11 on ksh93u+, both are element zero.
	s.EmptySubscriptTextIsAMathError = interp.No
	// A literal's own reading of the same empty subscript, measured 2026-10-16
	// (#6738): see interp.Semantics.EmptySubscriptInAnIndexedLiteralIsBad.
	s.EmptySubscriptInAnIndexedLiteralIsBad = interp.No
	// A literal whose element was refused where it would go keeps what it had
	// placed in front of it: measured 2026-10-30 on ksh93u+, `b=(7); typeset
	// -a b=([0]=z [-5]=x [2]=q)` is `subscript out of range` and leaves `(z)`
	// (#6852). See interp.Semantics.RefusedPlacementKeepsWhatTheLiteralPlaced.
	s.RefusedPlacementKeepsWhatTheLiteralPlaced = interp.Yes
	// unanswered AppendingSubscriptedLiteralStoresFromTheFirstPosition: no
	// literal reaches it here. A subscript is read only where the first
	// element carries one, and a bare element behind it is refused while the
	// program is read; a literal opening with a bare element keeps a later
	// `[k]=v` as text. Measured 2026-11-01 on ksh93u+, `b=(7 8 9); b+=(x
	// [4]=y)` is `typeset -a b=(7 8 9 x '[4]=y')` and `b+=([4]=z x)` is a
	// syntax error with `x' unexpected` (#7079).
	// unanswered EmptyBareElementOfASubscriptedLiteralTakesAPosition: no
	// literal reaches it here, for the same reason: a bare element never
	// stands beside a subscripted one. Measured 2026-11-02 on ksh93u+, with
	// `e=`, `b=(x $e z [4]=y)` is `typeset -a b=(x z '[4]=y')` (#7321).
	//
	// An append to an array that held an element and lost every one starts
	// at the second position: measured 2026-11-02 on ksh93u+, `e=(7 8);
	// unset 'e[0]' 'e[1]'; e+=(z)` is `typeset -a e=([1]=z)` (#7393). See
	// interp.Semantics.AppendToAnEmptiedArrayStartsPastTheFirstPosition.
	s.AppendToAnEmptiedArrayStartsPastTheFirstPosition = interp.Yes
	//
	// A negative subscript in a literal counts back from the end, where the
	// literal reads one at all: measured 2026-11-02, `typeset -a b=([0]=z
	// [1]=w [-1]=x)` is `typeset -a b=(z x)` (#7322). See
	// interp.Semantics.NegativeSubscriptInAnIndexedLiteralIsBad.
	s.NegativeSubscriptInAnIndexedLiteralIsBad = interp.No
	// The comma is the operator here too, and there are no ranges for the
	// question to be about (#2160).
	s.SubscriptExpressionStopsAtASeparator = interp.No
	// And at a byte the arithmetic cannot read (#5567).
	s.SubscriptExpressionStopsAtAnUnreadableByte = interp.No
	// And so is whitespace between them, which is the same reading one text
	// further along: measured 2026-09-10, `a=(1 2 3); echo $(( a[ ] ))` is
	// `1` and `(( a[ ] = 9 ))` writes element zero. The two texts coincide
	// here, and they do not in bash, which is why they are two axes (#1762).
	s.BlankArithSubscriptIsTheEmptyExpression = interp.Yes
	// And the complaint is the builtin's: `unset` reports 1 and the script
	// goes on, which is what makes `unset a[@]` survivable here.
	s.BadSubscriptToUnset = interp.BadSubscriptReported
	// And a `test -v` operand's: see interp.Semantics.BadSubscriptToTestIsSet
	// (#5590).
	s.BadSubscriptToTestIsSet = interp.BadSubscriptReported
	// The store behind `read 'r[…]'` answers the same way, and it is the one
	// column where the two questions have the same answer as bash's pair do:
	// measured 2026-09-17, `read 'r[1/0]' <<< Y; echo same-line` writes the
	// complaint, 1, and then `same-line`.
	s.BadSubscriptToAnOutputOperand = interp.BadSubscriptReported
	// A *declaration* is the one of the three that ksh93 does not survive,
	// and it is why the declaration is a field of its own: measured
	// 2026-09-17, `typeset "a[b c]"=v` in a script file writes `typeset: b c:
	// arithmetic syntax error` and the script ends at 1, where the identical
	// expression handed to `unset` or to `read` two lines earlier left a
	// failed builtin behind and ran the very next thing. `readonly` and
	// `export` take a subscript here as well and answer the same (#3495).
	// The construct catches it and this shell's `(( ))` failure ends the
	// input, which is what it does for any other expression it cannot
	// evaluate: measured 2026-09-17, `(( a[b c] ))` is `b c: arithmetic
	// syntax error` and exit 1 with nothing after it, by both routes.
	s.BadSubscriptEscapesAnArithmeticCommand = interp.No
	// An expansion that fails in the text is the expansion's failure, not
	// the construct's: measured 2026-10-31, `set -x; (( b = $((1/0)) + 1
	// ))` ends the shell at 1 with no trace of the construct, where `set -x;
	// (( b = 1/0 ))` traces it before ending. See
	// interp.Semantics.FailedExpansionEscapesAnArithmeticCommand (#7189).
	s.FailedExpansionEscapesAnArithmeticCommand = interp.Yes
	// But not `let`'s: measured 2026-12-25, `let 'x[$((1+))]'; echo "same
	// $?"` is `let: 1+: more tokens expected` and `same 1`. See
	// interp.Semantics.FailedExpansionEscapesLet (#7633).
	s.FailedExpansionEscapesLet = interp.No
	s.BadSubscriptToADeclaration = interp.BadSubscriptEndsTheScript
	// An out-of-range store through each builtin, measured 2026-10-16 (#6835):
	// see interp.Semantics.OutOfRangeElementToAnOutputOperand.
	s.OutOfRangeElementToAnOutputOperand = interp.BadSubscriptReported
	s.OutOfRangeElementToADeclaration = interp.BadSubscriptEndsTheScript
	// unanswered EmptySubscriptToAnAssignment: this shell refuses `a[]=6`
	// while the program is *read*, so no assignment with empty brackets ever
	// reaches the runtime. Measured 2026-09-20 on ksh93u+ 2012-08-01: `echo
	// before`, `if false; then a[]=6; fi`, `echo after` writes `before`, then
	// ``syntax error at line 2: `[]' empty subscript``, and exits 3 — the
	// branch is never taken and the refusal arrives all the same. See
	// syntax.Dialect.EmptyAssignSubscriptIsASyntaxError, which is where this
	// column's answer lives (#3949).
	// And this is the third answer to what a *valueless* subscripted operand
	// does: the brackets are read and no element is written. Measured
	// 2026-09-17, `a=(1 2 3); typeset 'a[1]'` leaves the array exactly as it
	// found it where `typeset 'a[1]='` replaces an element, and yet `typeset
	// 'a[b c]'` ends the script and `i=0; typeset 'a[i++]'` moves i. bash
	// reads nothing and zsh writes the element, so ksh93 is neither (#3501).
	s.ValuelessSubscriptedOperand = interp.ValuelessSubscriptedOperandReadsTheSubscript
	// And it reads the brackets whether or not it has the name: `unset a
	// "a[x+]"` complains and reports 1 where bash and zsh are silent at 0,
	// and `i=0; unset "nodecl[i++]"` leaves i at 1.
	s.UnsetSubscriptSkippedWhenNameUnset = interp.No
	// The failure is kept: `unset "a[x+]" "a[1]"` is 1 here and 0 in zsh.
	s.UnsetStatusIsTheLastSubscripts = interp.No
	// A negative subscript is read against the elements the name has, and a
	// name holding a string has none: `a=abc; a[-1]=x` is `subscript out of
	// range` where the write over a non-negative subscript promotes.
	s.NegativeSubscriptCountsOverAPromotedScalar = interp.No
	// A negative subscript past the first element is refused here too, and
	// the refusal ends the script.
	s.NegativeSubscriptPastTheStartInserts = interp.No
	s.SubscriptBeforeTheFirstElementRead = interp.SubscriptBeforeStartEndsTheScript
	s.SubscriptBeforeTheFirstElementNeedsAnElement = interp.Yes
	// And the length is answered exactly as the read is: `a=(x y z); echo
	// "[${#a[-4]}]"` is `a: subscript out of range` and the script ends,
	// which is the read's own sentence and the read's own give-up. Measured
	// 2026-09-18 (#3591).
	s.SubscriptBeforeTheFirstElementRefusesTheLength = interp.No
	s.OperandSubscriptQuoting = interp.OperandSubscriptBackslashQuotes
	s.ArithmeticOnlyBodyIsAnArithmeticExpansion = interp.Yes
	s.BareExitReportsTheUnitsOwnStatus = interp.Yes
	// `a[1]=(p q)` makes the element an array of its own — the array keeps
	// its length and the element stops being a string. The one dialect that
	// does; bash refuses the line and zsh splices the words in.
	s.SubscriptedArrayLiteral = interp.SubscriptedArrayLiteralNests
	// `typeset: a+: invalid variable name` — the append operator is not a
	// declaration operand here.
	s.DeclarationTakesAnAppendOperand = interp.No
	// On an **element** it is, which is this column's own split and the
	// reason the two are separate fields: `typeset -a a; a[1]=p; typeset
	// a[1]+=q` leaves `pq` at 0, and so do the same lines under `export`
	// and `readonly` and over a chain. Measured 2026-09-19 (#3789).
	s.DeclarationTakesASubscriptedAppendOperand = interp.Yes
	// And the same operator on an *array literal* operand, which this shell
	// does not take: `typeset u+=(3 4)` is `typeset: u+: invalid variable
	// name` and the script ends.
	s.DeclarationTakesAnAppendingArrayOperand = interp.No
	// A `jobs` listing: which end it starts from, and whether a job that
	// has already ended appears in it at all.
	s.JobsListNewestFirst = interp.Yes
	// `fg` and `bg` in a script are refused for want of job control before
	// the operand is read, exactly as in bash and zsh — this shell is only
	// the one that says nothing while doing it, and silence is what made it
	// look like the other half of the axis (#2657). The probe that tells
	// them apart: `sleep 0 & fg %2` names a job that does not exist and is
	// silent at 1, where `jobs %2` on the same line answers `jobs: no such
	// job`. A shell that read the operand first would have said so for both.
	// Measured 2026-09-13 from a script with no terminal.
	s.JobControlAbsenceIsReportedFirst = interp.Yes
	// But an option word is refused before that. Measured 2026-10-03; see
	// the axis.
	s.JobResumeRefusesAnOptionFirst = interp.Yes
	// `set -a` leaves alone a name an expansion or an arithmetic expression
	// assigns: `set -a; : ${w:=1}; : $((m=3))` exports neither, where `x=9`
	// is exported. Measured 2026-10-15 on ksh93u+; see the axis.
	s.AllexportMarksAnExpansionsAssignment = interp.No
	// Nor a name a construct fills — the `for` and `select` variable,
	// `getopts`'s name and OPTARG and OPTIND, a `{fd}` redirection's — where
	// `read`'s is marked. Measured 2026-10-15 on ksh93u+; see the axes.
	s.AllexportMarksALoopOrGetoptsName = interp.No
	s.AllexportMarksGetoptsOwnParameters = interp.No
	// Nor a name a `typeset` with no value brings into being, at the top
	// level or in a `function` body: `set -a; typeset g; set +a; g=5` hands a
	// child nothing. Measured 2026-11-01 on ksh93u+; see the axes (#7283).
	s.AllexportMarksAGlobalDeclaredWithoutAValue = interp.No
	s.AllexportMarksALocalDeclaredWithoutAValue = interp.No
	// A `( … )` or `$( … )` hashes into this shell's own table, and empties
	// it with `hash -r`. Measured 2026-10-03; see the axis.
	s.SubshellSharesTheCommandHash = interp.Yes
	// A `read` waiting when a trapped signal arrives is given up, every name
	// emptied, and answers 256 plus the signal: INT is 258. Measured
	// 2026-10-03; see the two axes.
	s.ReadIsAbandonedByATrappedSignal = interp.Yes
	s.ReadAbandonedReportsTheSignal = interp.Yes
	// Except a read of its standard input from a descriptor open for reading
	// alone, which reads on once a byte of its line is in: `cmd | read`, a
	// pipe, a fifo opened `<`, the standard input the shell was handed, and a
	// `-u` copy of any of them. Measured 2026-10-29 and 2026-10-31 on
	// ksh93u+; see interp.Semantics.ReadAbandonedWhen.
	s.ReadAbandonedWhen = interp.ReadAbandonedOnlyAtTheStartOfALine
	// And such a read stops to run the handler of a signal that arrives
	// during it, then goes on; one already waiting as it begins runs then.
	// Measured 2026-10-31 on ksh93u+; see interp.ReadHandlerMoment (#7031).
	s.ReadHandlersRun = interp.ReadHandlersRunAsSoonAsTheyArrive
	// A handler's `return` there ends the read with no name touched, and the
	// function returns the handler's status: `return 5` mid-read is `out st=5
	// l=[old]`. Measured 2026-10-31 on ksh93u+; see
	// interp.Semantics.ReadLeftByAHandlersReturnAssignsWhatArrived (#7176).
	s.ReadLeftByAHandlersReturnAssignsWhatArrived = interp.No
	// A signal another process sends while a command substitution runs has
	// its handler run as that substitution ends, before the rest of the
	// command's words: `echo Y "$(/bin/kill -INT $$)" "$(echo E >&3)"` writes
	// `T` before `E`, and the handler sees the substitution's status.
	// Measured 2026-10-31 on ksh93u+; see
	// interp.Semantics.HandlersRunAsASubstitutionEnds (#7175).
	s.HandlersRunAsASubstitutionEnds = interp.Yes
	// And this is the column where the monitor is *not* enough: `set -m` is
	// granted in a script with no terminal, and `fg` still answers 1 without
	// a word — on a pseudo-terminal too, which is what says the missing
	// thing is a person and not a terminal (#2720).
	// `${a[1][2]}` reads the nested compound `a[1][2]=v` builds, rather than
	// counting characters the way the other shell with the grammar does:
	// measured 2026-09-15, `a=(one two); ${a[0][1]}` is empty here and `n`
	// there. The write half landed in #2491 and the value it built was
	// reachable only through `typeset -p` until this (#2830).
	s.ChainedSubscriptReadsANestedValue = interp.Yes
	s.MonitorAloneResumesAJob = interp.No
	// And it does not announce one on the monitor alone either, which is the
	// same answer for a different reason: this column will not resume a job
	// without a person, and it will not report one starting without a person
	// either. Measured 2026-09-15 on a pseudo-terminal, a script file
	// (#2838).
	s.MonitorAloneAnnouncesAJob = interp.No
	// Measured 2026-09-25 on a pseudo-terminal, `ksh -m` over a script
	// holding `sleep 30 &`: nothing at all, with a running job and with a
	// stopped one. This shell is the one whose `-i script.sh` *does* say
	// `You have stopped jobs`, which is interactivity rather than the
	// monitor and is StoppedJobsHoldTheExit's route rather than this axis's
	// (#4542).
	s.MonitorAloneAccountsForJobsAtExit = interp.No
	// How a PATH hit is written back, before the command runs and after:
	// measured 2026-10-05 with `command -v`, `PATH=.` and an empty entry are `$PWD/zz`, `PATH=./` is `$PWD/./zz`, `PATH=/bin/` is `/bin/ls` (#6044). See
	// Semantics.PathHitSpelled.
	// And what the hit is started by: measured 2026-10-05, `PATH=.` and an empty entry start `z0`, though `command -v` writes `$PWD/z0`
	// (#6090). See Semantics.PathHitFromTheCurrentDirectoryRunsBare.
	// A remembered relative path written under `./` where the table answers,
	// and a table that holds only absolute entries: measured 2026-10-05
	// (#6069). See Semantics.HashedRelativePathReportedUnderDot and
	// Semantics.CommandTableHoldsOnlyAbsoluteEntries.
	// Whether `hash name` searches PATH again for a name already remembered
	// (#6110). See Semantics.HashNameSearchesAgain.
	// What waives a held exit for the exit after it (#6080). See
	// Semantics.HeldExitWaivedForTheNextCommandOnly.
	s.HeldExitWaivedForTheNextCommandOnly = interp.No
	s.HashNameSearchesAgain = interp.Yes
	s.HashedRelativePathReportedUnderDot = interp.No
	s.CommandTableHoldsOnlyAbsoluteEntries = interp.No
	s.PathHitFromTheCurrentDirectoryRunsBare = interp.Yes
	s.PathHitSpelled = interp.PathHitFromTheWorkingDirectory
	// A prompt holds whatever the monitor says: measured 2026-10-05 through
	// a pseudo-terminal, `set +m`, `sleep 5 & kill -STOP $!`, `exit` is `You
	// have stopped jobs` and the shell stays, as with the monitor on (#6028).
	s.MonitorOffSilencesJobsAtExit = interp.No
	// The panel's lone dissent on the current-job marker: it goes to the
	// newest job here rather than staying with one that stopped. Measured
	// 2026-09-12 through a pseudo-terminal, `sleep 40` stopped with ^Z and
	// then `sleep 41 &` lists `[2] +  Running` and `[1] - Stopped`, and
	// `jobs %+` names the background job where the other five name the
	// stopped one. A job that stops still *takes* the marker — with two
	// background jobs, `kill -TSTP %1` moves the `+` onto the older one
	// here too — so what differs is only whether a later `&` takes it back.
	s.StoppedJobTakesTheCurrentJobMarker = interp.No
	// A subshell's first job is `[1]` and takes the `+`, measured with
	// `sleep 3 & ( sleep 2 & jobs )` — the answer three of the four columns
	// give, zsh being the one that does not.
	s.SubshellIsAJobInItsOwnTable = interp.No
	s.JobsListFinishedJobs = interp.Yes
	// A `&` job is reaped under the monitor and nowhere else, so with no
	// monitor the listing goes on saying the job is running — after a
	// `wait` that reaped it, too.
	s.EndedJobIsListedAsRunningWithoutTheMonitor = interp.Yes
	// No pid in a notice, and no option for one: measured 2026-09-25 on a
	// pseudo-terminal under `ksh -i` with `set -m`, the row is
	// `[1] +  Done                    sleep 0.2 &`.
	s.JobNoticeNamesThePID = interp.No

	// `jobs`' letters, as its own usage line gives them: `-lnp`. The state
	// filters `-r` and `-s` are unknown options here.
	s.JobsOptions = "lnp"
	// And `-n` means the jobs whose state has moved since this shell last
	// said anything about them, which in a script is none — see the axis for
	// the measurement, and note bash's letter of the same name is a different
	// question and stays unimplemented there.
	s.JobsListsWhatChangedSinceTheLastReport = interp.Yes
	s.JobsPidsOnlyOption = interp.Yes
	s.JobsPidsLetterOutranksTheLongLetter = interp.No

	// unanswered HangupAtExitNeedsALoginShell, HangupAtExitSkipsStoppedJobs,
	// HangupAtExitPrecedesTheExitTrap, HangupAtExitSkipsJobsStartedWithoutTheMonitor: all three are about what happens once
	// a session has been asked to send SIGHUP to the jobs it is leaving, and
	// this shell has no way to ask. The switch is
	// interp.Runner.SendsHangupToJobsAtExit, which only bash's `shopt -s
	// huponexit` and zsh's `setopt hup` move; with it off the three are
	// never consulted. Measured 2026-09-25 through a pseudo-terminal: a
	// backgrounded `sleep 30` is still running after the interactive shell
	// that started it exits, and nothing is said about it.

	// Whether a `&` job's command appears in a `jobs` listing.
	s.JobsShowBackgroundCommand = interp.No

	// Whether a backgrounded job is announced to whoever is typing.
	// Whether `export -f` carries a function to a child.
	// Whether an unassigned subscript is an element.
	s.ArraysAreSparse = interp.Yes
	// An operator on `${a[*]}` trims each element before the join here.
	s.OperatorDistributesOverStarSubscript = interp.Yes
	// A replacement operand's quotes quote and are removed, as in bash 5.3:
	// measured 2026-09-07, `"${s/a/'$v'}"` on `s=xay` and `v=VAL` is `x$vy`
	// (#1209).
	s.ReplacementOperandTakesTheEnclosingQuoting = interp.No
	s.ExportCarriesFunctions = interp.No
	// No `-n` either: measured, `export: -n: unknown option` with the usage
	// line under it, and the script ends there.
	s.ExportTakesTheAttributeOff = interp.No
	s.AnnouncesBackgroundJob = interp.Yes
	// And with the monitor off as well, as bash does — measured 2026-09-10,
	// `[1]\t<pid>` with `set +m` in force (#1738).
	s.AnnouncesBackgroundJobWithoutTheMonitor = interp.Yes
	// The hole gets refilled, and here it is a real hole first: measured
	// 2026-09-12, `jobs %2` is no-such-job after the middle job is killed and
	// reaped, 0 once a fourth job is started, and there is no `%4`.
	s.NextJobNumberRefillsAHole = interp.Yes
	// The panel's dissenter, and the only cell of the interactive table that
	// was measured and not reproduced: `monitor on` and `imBE` under
	// `-i script.sh` with no terminal anywhere, announcing its background
	// jobs into a pipe.
	s.InteractiveMonitorNeedsATerminal = interp.No
	// A subshell here is not a process of its own, so a fatal signal aimed
	// at the shell from inside one lands on the thing that was about to run
	// the next command. Measured: `(kill -TERM $$; echo inner)` prints
	// nothing at all, where the five that fork print `inner` and then die.
	s.SubshellRunsOnAfterSignalingTheShell = interp.No
	// And what a `( … )` aims at the shell is answered inside even the
	// copy's own redirections: `( kill -USR1 $$ ) 2>f` writes the handler
	// into f. Measured 2026-12-26, ksh93u+ 2012-08-01 (#7358).
	s.CopysSignalIsAnswered = interp.CopysSignalInsideItsRedirections
	// And a trapped one ends it the same way, the handler running in the
	// shell once it is over: `trap 'echo T' USR1; (kill -USR1 $$; echo in);
	// echo "after $?"` writes `T` and `after 286`. Measured 2026-11-01 on
	// ksh93u+ 2012-08-01, alone in the panel (#7168).
	s.SubshellEndsWhenItSendsTheShellATrappedSignal = interp.Yes
	// Under the monitor, run by `-c`, a pipeline's elements stay in the
	// shell's group, even on a terminal, and so does a `<(…)`: measured
	// 2026-11-01 on ksh93u+, `set -m; trap 'echo T' USR1; : | (kill -USR1 0;
	// echo in)` writes T and out=286, and a `<(…)` aiming `kill -0` at its own
	// number, read back from a child, is `no such process` (#7318, #7306).
	// See interp.Semantics.MonitoredPipelineIsAGroupOfItsOwn and
	// interp.Semantics.MonitoredProcessSubstitutionIsAGroupOfItsOwn.
	s.MonitoredPipelineIsAGroupOfItsOwn = interp.No
	s.MonitoredProcessSubstitutionIsAGroupOfItsOwn = interp.No
	// And it announces both ends of a job on that route: measured on
	// `-i script.sh` through a pseudo-terminal, `[1]\t<pid>` as the job
	// starts and `[1] +  Done  sleep 0.3 &` as it ends.
	s.InteractiveScriptAnnouncesJobs = interp.Yes
	// And on the other route too: measured 2026-09-12 on `-i -c` through a
	// pseudo-terminal, `[1]\t<pid>` as the job starts and the `Done` row after
	// the `wait` that reaps it.
	s.InteractiveCommandStringAnnouncesJobs = interp.Yes
	// The row is written where the job ended and not where a prompt is drawn,
	// which the `-i -c` run above is the whole evidence for: there is no prompt
	// on that route and ksh93 writes it anyway.
	s.FinishedJobNoticeNeedsAPrompt = interp.No
	// And at the next command boundary rather than at the moment the job
	// ends. Measured 2026-09-25 on a pseudo-terminal against ksh93u+
	// 2012-08-01: `sleep 0.4 &` announces the start and says nothing more
	// until `echo AFTER` has run. `set -b` is accepted here and changes
	// nothing about that, which is why the letter is not read as this axis.
	s.FinishedJobNoticeArrivesAtOnce = interp.No
	// `$!` before any background command is *unset* here, and `set -u` still
	// has nothing to say about it — the combination no other column has.
	// Measured 2026-09-18 from a script file under `env -i`: `${!-unset}`
	// takes its default and `${!+set}` is empty, so every operator that can
	// see the difference reads the parameter as absent, while
	// `set -u; echo "[$!]"; echo "st=$?"` writes `[]` and then `st=0`.
	//
	// It read as set and empty here until #3011, because the question was two
	// Answer fields whose four combinations had no spelling for this one.
	//
	// Note this is *not* UnsetPositionalIsAllowed reached from another route.
	// ksh93 does let an unset `$1` be empty, and it is quiet about `$!` too,
	// but the two are separate answers: bash refuses both and dash refuses
	// both, while zsh refuses `$1` and not `$!`.
	s.LastBackgroundPid = interp.LastBackgroundPidUnsetButNotRefused
	// A job started with `&` reads an empty standard input, not the shell's:
	// measured 2026-09-07, `ksh -c '/bin/cat & wait; echo ---; /bin/cat' < f`
	// writes `---` and then the file's line on ksh93u+. POSIX XCU 2.9.3.
	//
	// `UnlessClosed` and not the plain answer, which is this column's alone
	// among the four that substitute: `exec 0<&-; /bin/cat & wait` is silent
	// at 0 in dash and bash and `cat: stdin: Bad file descriptor` here. What
	// it cannot dup it leaves alone, so a closed fd 0 reaches the job closed.
	s.BackgroundJobInput = interp.BackgroundJobInputEmptyUnlessClosed
	// And the substitution reaches the shell's own input alone, which is
	// bash's answer too: measured 2026-09-23 on ksh93u+ over the same five
	// shapes, a redirection on an enclosing `for` and a pipeline both reach
	// the job. See interp.Semantics.BackgroundJobInputIsOnlyTheShellsOwn
	// (#4153).
	s.BackgroundJobInputIsOnlyTheShellsOwn = interp.Yes
	s.ProcessSubstitutionIsTheLastBackgroundJob = interp.No
	s.ReportsACommandKilledBySignal = interp.Yes
	s.ReportsAnyKilledPipelineElement = interp.No
	s.ChildInterruptEndsTheScript = interp.Yes
	// One sentence for every empty destination: `cd ""`, `HOME=; cd` and a
	// HOME that is absent all say `cd: bad directory` at 1. The first two
	// are these axes and the third is CdWithoutHomeIsAnError.
	s.CdEmptyOperandIsAnError = interp.Yes
	s.CdEmptyHomeIsAnError = interp.Yes
	// `cd old new` rewrites the current directory's path here, and prints
	// where it went. Measured from `…/x/alpha`: `cd alpha beta` writes
	// `…/x/beta` on standard output and moves there.
	s.CdSubstitutesTheOperands = interp.Yes
	s.CdSubstitutionPrintsTheDirectory = interp.Yes
	// Never asked, the form above having answered for two operands and
	// refused three; recorded so that nothing is left unanswered.
	s.CdRefusesExtraOperands = interp.Yes
	s.CdRefusesUnknownOption = interp.Yes
	s.CdHasQuietOption = interp.No
	s.CdHasSymlinkFreeOption = interp.No
	s.CdLastPathOptionWins = interp.Yes
	s.BadSetOptionNameFatal = interp.Yes
	// And the letter too: `set -Z; echo one` prints nothing and exits 2.
	s.BadSetOptionLetterFatal = interp.Yes
	// No POSIX mode here either — `set -o posix` is `posix: bad option(s)` —
	// so the measurement is through the `sh` name, which is the door the
	// core's mode has: both spellings stop at 2 there as they do under
	// `ksh`. The mode moves neither (#2641).
	s.BadSetOptionNameFatalInPosixMode = interp.Yes
	s.BadSetOptionLetterFatalInPosixMode = interp.Yes
	// One of the two columns that weld: `set -oerrexit zzznosuch` turns
	// errexit on and leaves `zzznosuch` as $1, and `set -oe` refuses `e` as
	// an option *name* rather than reading it as a letter. Its own usage
	// line spells the form, `[-o[option]]`.
	s.SetOLetterAttachesItsName = interp.Yes
	// `ksh -e -q` is `-q: unknown option` and the usage line at 2, exactly
	// as `ksh -q` is. Measured 2026-10-03 on 93u+.
	s.InvocationLetterRefusedUnderErrexitFails = interp.No
	// unanswered InvocationBareOListsTheOptions: it lists — `ksh -o` with
	// standard input on /dev/null writes the table at 0 — but from a state
	// earlier than the one a script sees: braceexpand and trackall read off
	// there and on in `ksh -c 'set -o'`. Measured 2026-10-03 on 93u+. Until
	// that earlier state is modeled the front end goes on refusing it.
	s.LongOptionNamesASetOption = interp.Yes
	// The second column with a route split inside one shell: the three names
	// Apply declares immovable are refused to a script and taken on the
	// command line that started it. Measured 2026-09-16 on ksh93u+
	// 2012-08-01, the program on a pipe so that nothing but the invocation
	// could make the shell interactive — `ksh -o interactive` prompts, runs
	// the line and prompts again at status 0, and `ksh -o rc` and `ksh -o
	// login_shell` are 0 and silent, while `set -o interactive`, `set -o rc`
	// and `set -o login_shell` are all `bad option(s)` in both directions
	// from inside that same shell.
	//
	// The axis governs the refusal and not the applying, so this moves the
	// one of the three that has something to move: `interactive` writes the
	// field `$-`'s `i` and the prompt decision read, and `rc` and
	// `login_shell` are rows the table records without acting on and keep
	// the refusal they had. See the reading of ksh93's own `set -o` listing
	// under those two names in Apply (#3221).
	s.ImmovableOptionsSetAtInvocation = interp.Yes
	// The namespace's own way of saying `-i`, in both senses. Measured
	// 2026-09-16 with the program on a pipe: `ksh -o interactive` and `ksh
	// +o nointeractive` each draw a prompt around the line, and `ksh +o
	// interactive` and `ksh -o nointeractive` each draw none, all four at
	// status 0 — the same composition of sign and sense zsh has. The
	// negative spelling is not a row of the listing here: `set -o` names
	// only `interactive`, and the `no` half is the shell's own prefix over
	// it (#3221).
	s.InteractiveOptionName = "interactive"
	// And the name for whether the run-commands file is read, which this
	// column alone has and which its invocation moves in both directions.
	// See Semantics.RunCommandsOptionName for the six measured rows.
	s.RunCommandsOptionName = "rc"
	s.NonInteractiveOptionName = "nointeractive"
	// And the `set` builtin reads such a word the same way, which is this
	// column and not zsh's: `set --xtrace q` here traces and leaves `q` as
	// `$1`, where zsh swallows the word whole. Two axes since #3129, because
	// the two shells with the invocation spelling disagree about the builtin.
	s.SetLongOptionWord = interp.LongOptionWordIsAnOptionName
	// And two of those words are not option names at all: `--state` writes
	// what `set +o` writes and `--default` puts every option back to its
	// compiled-in default. This shell prints both in the usage line it shows
	// when it refuses something else — `Usage: set [--default] [--state]
	// [arg ...]` — so refusing them was declining what the diagnostic had
	// just offered, and it is the reason `eval "$(set +o)"` still did not
	// round-trip with every roster name moving: that line opens with
	// `--default` (#3153).
	s.SetHasTheStateAndDefaultWords = interp.Yes
	s.LongOptionValueIsANumber = interp.Yes
	// This shell folds hyphens **and** underscores, and does it on every
	// route to an option name rather than in the `--name` spelling alone —
	// `-o err-exit`, `set -o err_exit` and `--glob-star` all name the
	// option, measured 2026-09-16. So its fold is the *namespace's*, and
	// LongOptionNameIgnoresHyphens — which asks about the spelling, and is
	// zsh's because there the hyphen means two things in one shell — is not
	// the question to answer here. It stays unanswered and the two below
	// carry this column instead (#3155, #3254).
	//
	// The fold reaches every roster name and the refusals bound it in both
	// directions: case is not folded (`--ERREXIT`, `-o RC`), and a word the
	// fold leaves unrecognizable is still refused (`--no_profile`). Measured
	// 2026-09-18 on ksh93u+ 2012-08-01.
	s.OptionNamespaceIgnoresSeparators = interp.Yes
	// And `no` in front of any roster name is that name off, on every route:
	// `set -o noerrexit` is 0 with `errexit off` listed, `set +o noerrexit`
	// puts it back, and the listing never grows a `no` row. Measured
	// 2026-09-18. The five rows AddNegatedSetOptions declares below are a
	// separate, listing-shaped fact, and `set -o nonoclobber` is what parts
	// them: the `no` comes off once and `noclobber` is not a name this
	// shell's listing holds, so the word is refused even though `noclobber`
	// alone is taken (#3254).
	s.OptionNamespaceTakesANoPrefix = interp.Yes
	// Where the `-o` does stand alone, the word behind it is taken only if
	// it does not look like options: `set -o -e` lists and turns errexit
	// on, which is bash's reading and not zsh's. What this column still
	// does differently is *when* it lists — once, at the end of the option
	// parse, in a form the last `-o`/`+o` decides — and that is a listing
	// mechanism rather than another answer here, #2698. Measured on the
	// field.
	s.SetODeclinesADashWord = interp.Yes
	// And it lists **once**, at the end of the option parse, in the form the
	// last `-o`/`+o` decided — measured across ten shapes on ksh93u+ 2012-08-01
	// (#2698). The other five columns list where they stand.
	s.SetListsOptionsOnceAtTheEnd = interp.Yes
	// A bare `-` turns `-x` and `-v` off here and so does a bare `+`, which is this column alone (#2699).
	s.BareOptionWord = interp.BareEitherSignClearsTraceAndVerbose
	// unanswered SetValidatesOptionLettersFirst: this column does agree with
	// bash about what a refusal leaves behind — `command set -e -Z` is
	// errexit off, and `set -o -Z`, where a bare `-o` takes no next word,
	// lists nothing at all — but it gets there by a different reading. It
	// takes in every option word, reports every bad one in the order they
	// were written, names and letters alike, and applies none of them:
	// `set -o nosuch -z` draws both sentences and one usage line, and
	// `command set -u -o zzznosuch` is nounset off where bash's is on. That
	// is SetReportsEveryBadOption carried one step further, and folding it
	// into an axis about *letters* would either lose the name reports or put
	// bash's errexit off where the measurement says it is on. So it is the
	// second half of SetReportsEveryBadOption above, which this column is the
	// only one to answer yes (#2670), and the builtin reads it there rather
	// than putting the letters question to a dialect that reports every bad
	// option — the unanswered field is never reached rather than quietly
	// defaulting.
	s.BadSetOptionNameAtInvocationExitsZero = interp.No
	s.UnknownConditionOptionIsAStatus = interp.No
	s.ReturnOutsideAFunctionIsRefused = interp.No
	s.LaterPipelineElementsReadAZeroStatus = interp.Yes
	s.InterruptEndsAtAKeywordCallItsCallerHandles = interp.Yes
	s.TrapInASubshellCatchesForTheShell = interp.Yes
	s.StartAnchoredSearchingSuffixTrimIsLongest = interp.No
	s.SetMInAForkedBodyTurnsOnJobControl = interp.No
	s.BuiltinOutputGoesThroughAStdioBuffer = interp.No
	s.ForkedSimpleCommandSkipsItsExitTrap = interp.No
	s.BackgroundAndOrListSkipsItsExitTrap = interp.No
	s.AJobsTailCallFollowsIntoAParenFunction = interp.No
	s.ExitTrapInsideACallSeesTheScriptsParameters = interp.No
	s.SetTestReadsAScalarAsElementZero = interp.Yes
	s.ExpansionStoreToTheWholeArrayIsRefused = interp.No
	s.ExpansionStoreToTheWholeTable = interp.ExpansionStoreToTheWholeTableWritesTheFirstKey
	s.AFiredWholeArrayStoreYieldsTheList = interp.Yes
	s.BackgroundJobListsItsInterruptIgnores = interp.No
	s.ForkedTrapKeepsAnArrivedIgnore = interp.Yes              // #7564
	s.ForkedListingShowsIgnoresUpToItsHighestTrap = interp.Yes // #7564
	s.BackgroundBodyExecsPastAHandlerItSet = interp.Yes
	s.ReportsAKilledCommandSubstitution = interp.No
	s.APipelineElementExecsItsTail = interp.Yes
	s.AJobsForkRunsACompoundsTailAsAChild = interp.No
	s.StatusSkipsTheCommandsOwnSubstitutions = interp.No
	s.StatusSkipsASubstitutionItsSignalEnded = interp.Yes // #7608
	s.HandlersForASubstitutionsOwnSignalRunAsItEnds = interp.No
	s.HandlerForASubstitutionsOwnSignalInACompoundsWordWaitsForACommand = interp.Yes // #7631
	s.HandlerHeldPastASubstitutionIsLostToASubshell = interp.Yes                     // #7225
	s.SubshellThatStartedAChildKeepsOnlyItsLastArrival = interp.Yes                  // #7225
	s.SubshellEndsWhereAnArrivalInterruptsItsSleep = interp.Yes                      // #7770
	s.SubstitutionForksWhereItsBodyRedirectsItsOutput = interp.Yes                   // #7770
	s.HandlersRunWhileASubstitutionsBodyRuns = interp.No
	s.WaitIsQuietForADeathAForegroundReapSaw = interp.Yes
	s.WaitIsQuietForADeathASubshellsReapSaw = interp.No // #7503
	s.BackgroundBodyExecsPastAnIgnoreItSet = interp.BodyExecsPastAnIgnoreItSetAlways
	s.QuotedSubscriptKeepsTheField = interp.Yes
	s.SubshellPassesAnInheritedIgnoreOn = interp.Yes // #7088
	s.FailingReturnIsJudgedInItsFrame = interp.No    // #7083
	s.ProgramIsHandedItsPathAsUnderscore = interp.Yes
	s.ProgramUnderscoreCarriesTheShellsPID = interp.Yes
	s.ExecReplacementIsHandedItsPathAsUnderscore = interp.Yes
	s.ExecClearedReplacementIsHandedItsPathAsUnderscore = interp.Yes // #7537
	s.ExecNameReachesTheProgramsItsCommandStarts = interp.No         // #7121
	s.ExecClearedEnvironmentKeepsTheExecsPrefix = interp.Yes         // #7621
	// `b=x; (b+=Q exec /usr/bin/printenv b)` hands nothing, where `b=Q`
	// there hands `Q`. Measured 2026-12-25 on ksh93u+ 2012-08-01 (#7682).
	s.AppendPrefixReachesExecsReplacement = interp.No
	s.ExitPastTheByteDiesBySignal = interp.Yes
	s.SelfSentInterruptShowsItsDeath = interp.Yes
	s.SetTestReadsAnAbsentNamesSubscript = interp.Yes
	s.DeclarationTakesAnAppendOperandItReads = interp.Yes
	s.NamerefSubscriptedNameIsTheArrays = interp.Yes
	s.SubscriptedOperandLocalStartsFresh = interp.Yes
	s.ExpansionStoreAtTheBaseOfNoArrayIsAScalarStore = interp.Yes
	s.ReadExactCountShortAtTheEndKeepsWhatItTook = interp.Yes
	// And a `break` with no loop around it is ignored, silently: measured on
	// 93u+ 2012-08-01, `echo t; break; echo after` prints both and ends at
	// 0. No wording goes with it, which is dash's answer too.
	s.LoopControlOutsideALoopIsFatal = interp.No
	// The count is read first — `break abc` outside a loop is `break: abc:
	// label not implemented` — and the place draws no sentence here.
	s.LoopControlPlaceIsJudgedBeforeTheCount = interp.No
	// The same pairing as dash: a call stops a `break` and the parentheses
	// do not.
	s.FunctionCallIsALoopControlBoundary = interp.Yes
	s.SubshellIsALoopControlBoundary = interp.No
	// A startup file is a sourced script, so a `return` in one is accepted
	// everywhere — the split is only over what its argument does, and this
	// shell keeps it: measured through a pty, an rc of `return 3` and one
	// of `false; return 3` both leave `$?` as 3 at the first prompt, where
	// bash leaves 0 and 1. A `return` with no argument means the last
	// command's status here as everywhere.
	s.StartupFileReturnCarriesItsArgument = interp.Yes
	// A startup file that runs no command keeps the status before it: measured,
	// an empty `$ENV` after a `.profile` of `false` leaves 1 for `ksh -l -i -c`
	// (#5883).
	s.StartupFileThatRunsNothingLeavesZero = interp.No
	s.LoneDashIsAnOption = interp.No
	s.UnsetFunctionChecksTheName = interp.Yes
	s.UnsetFunctionReportsMissing = interp.No
	s.UnsetReachesTheFunctionTable = interp.No

	// Whether a redirection target is expanded as an ordinary word.
	s.RedirectTargetIsAnOrdinaryWord = interp.No
	// And no pathname expansion either, which is POSIX's own rule and the
	// one this column follows: `cat < only-*.txt` is `only-*.txt: cannot
	// open [No such file or directory]` with a file of that name sitting
	// there, and `printf X > only-*.txt` creates a file called `only-*.txt`
	// rather than truncating the match. Measured 2026-09-16 (#3207).
	s.RedirectTargetTakesPathnameExpansion = interp.No

	// Whether `type --` ends the options.
	// `whence -v .` and `type .` alike are `. is a special shell builtin` in
	// ksh93u+ 2012-08-01, where `echo` is a plain one.
	// The one column that contains it. `( v=$(echo hi; for) ); printf 'after
	// st=%s\n' "$?"` prints `after st=3` in ksh93u+ 2012-08-01 and the script
	// runs on, where the other five end it; and it contains it however deep,
	// so a pipeline element and an enclosing `$( … )` answer the same (#3274).
	s.SubstitutionParseErrorEscapesASubshell = interp.No
	// It carries on from a here-document body too, and it is one of the two
	// columns that does: measured 2026-09-17, `cat <<END` over a body holding
	// `$(echo hi; for)` prints `start`, never runs `cat`, and reaches the
	// next command with `after st=3` (#3318).
	s.SubstitutionParseFailureInAHeredocBodyEndsTheShell = interp.No
	// The 3 it leaves there is the refusal's own syntax status surviving and
	// not a fatal error's number, which is 1 here — a plain failed
	// redirection leaves 1 in this column, so the two are told apart by the
	// measurement rather than by their arithmetic (#3319).
	s.SubstitutionParseFailureCarriesTheFatalStatus = interp.No
	s.TypeDistinguishesSpecialBuiltins = interp.Yes
	// And this shell's special side is three names longer than POSIX's.
	// Measured 2026-09-16 on ksh93u+ 2012-08-01, each probe with its
	// control: `type alias` is `alias is a special shell builtin` where
	// `type echo` is plain; `V=1 alias` leaves V at 1 where `V2=1 cd .`
	// leaves V2 unset; `alias -Z` ends the script at 2 where `cd -Z` writes
	// its usage and carries on; and `set -x; V=1 alias` traces `+ V=1`
	// before `+ alias`, the order this shell keeps for `export` and not for
	// `cd`. `unalias` and `typeset` answer all four the same way — `typeset
	// -Q` is the usage error that reaches the fatality, since `typeset
	// -Z9Z` is accepted here.
	//
	// `newgrp` is ksh93's fourth, and it is here now that the builtin behind
	// it exists — it is `exec newgrp` under a name, which is what lets the
	// word be special at all. Two of the three consequences apply: the
	// sentence `type` writes and a prefixed assignment persisting. The third
	// is unreachable rather than absent, and that is a fact about `exec`:
	// measured 2026-09-18, `newgrp -Z` there writes `newgrp: illegal option
	// -- Z` and the program's own usage line, so no option ever reaches the
	// shell to be fatal about. See newgrp.go (#3316).
	s.SpecialBuiltinsBeyondPosix = "alias unalias typeset newgrp"
	s.TypePrintsFunctionBody = interp.No
	s.TypeEndsOptionsWithDashDash = interp.Yes
	s.TypeLeadingDashWordAsksForTheBareAnswer = interp.No
	// whence -v's letters, and no `-t` among them: that letter is refused
	// the way `whence` refuses any option it does not have, usage line and
	// all. -a lists every resolution, -p and -f are
	// the PATH search and the function skip — and -p searches past the
	// shell's own answer here, naming the bare path.
	s.TypeOptions = "afp"
	s.TypePSearchesPathPastTheShell = interp.Yes
	s.TypePathAnswerIsASentence = interp.No
	s.TypeFSaysTheFunctionBack = interp.No

	// The letters `typeset` reads here. `-g` it simply does not have, and
	// there is no `local` (see Register), so LocalOptions stays empty.
	//
	// unanswered LocalListingIsTheRunningCallsOwn: whose names `local -p`
	// writes is a question about a builtin this shell has not got, so there
	// is no spelling of it to put here either. Measured 2026-09-21: `local
	// -p x` inside a function is `local: not found`.
	//
	// unanswered LocalDashSavesTheShellOptions: `local -` is an operand of a
	// builtin this shell does not have, so there is no spelling of the
	// question to put to it. Measured 2026-09-15: `local -` here is
	// `local: not found` and the option the body set survives, which is what
	// a missing command does rather than an answer about the operand.
	//
	// `-f` is here now (#1494), and it says the function back *verbatim*:
	// the parser keeps the definition's own characters and the listing
	// writes them, terminator and all — see
	// syntax.Dialect.FunctionDefinitionIsSourceText and FunctionLayout for
	// what is left of the layout (#2610). What the listing must get right
	// beyond the spacing is the `function` keyword, because `typeset`
	// declares a local in a keyword body here and the global in the other,
	// so a listing that dropped the word would hand back a program whose
	// variables leak — and the source text keeps it because it was written.
	// `-E` is here since #2559: it is the float **format**, `%.*g` with n
	// significant digits, where zsh's same letter is `%.*e` with n−1 places.
	// See interp/floatformat.go.
	// `-t` is here since #2192: on a `-f` line it traces the function, and
	// on a variable line this shell has no meaning for it — which is why it
	// stays in Diagnostics.UnimplementedOptionLettersOnAFunctionLine's
	// opposite number rather than here alone. See fpath.go.
	//
	// `-F` joins it since #2419 and is the same *attribute* `-E` already
	// had under a different rendering — n decimal places rather than n
	// significant digits — so the two letters share every rule below. `-h`
	// joins it too, and it is not zsh's letter of the same spelling: here it
	// takes a string and records nothing, `[-h string]` in this shell's own
	// usage block.
	//
	// `L`, `R` and `Z` join it in #2859, which is the rest of what the
	// number rule made reachable: each names a **width** the name's value is
	// presented in, and the store here is the padded text rather than the
	// raw — the split CaseAttributeFoldsWhenRead already records for `-l`
	// and `-u`. They are not three more letters on `-E`'s rule, and
	// interp/fieldwidth.go holds the three places this column parts from the
	// other one that has them.
	s.DeclareOptions = "aACEFfHhiLlmMnpRrtTuxZ"
	// And the number the float letters take, under this shell's own rule for
	// a detached one: only where the letter ends its option word. `typeset
	// -Ex 3 a=3.14159` is `3: is not an identifier` here and the float in
	// zsh, and `typeset -Fx 3 a=1.5` is the same refusal. That rule is what
	// #1461 and #2559 both deferred; it is the axis below.
	s.DeclareOptionsTakingANumber = "EFLRZ"
	s.DeclareNumberDetachedOnlyAtTheWordEnd = interp.Yes
	// And an attached number ends where its digits do: see
	// interp.Semantics.AttachedNumberEndsAtTheFirstNonDigit (#5685).
	s.AttachedNumberEndsAtTheFirstNonDigit = interp.Yes
	s.FloatFormatLetterE = interp.FloatFormatSignificantDigits
	// And a bare float letter over a name that already has a precision
	// resets it to the letter's default here, where zsh keeps it: measured
	// 2026-09-15, `typeset -E 3 a=1.23456789; typeset -E a` reads `1.23` and
	// then `1.23456789`, and measured again 2026-09-14 at the other letter,
	// `typeset -F 3 e=1.5; typeset -F e` reads `1.500` and then
	// `1.5000000000`.
	s.BareFloatLetterResetsThePrecision = interp.Yes
	// And the integer letter cannot stand beside a float one: measured,
	// `typeset -iE 3 a=1.5` and `typeset -Ei 3 a=1.5` are both typeset's
	// usage block at 2, and the script ends there. zsh takes the pair and
	// lets the first letter written win.
	s.NumericTypeLettersAreExclusive = interp.Yes
	// And where a pair *is* taken, the letters have a fixed rank rather than
	// an order: `E` over `F` over `i`, whichever way round they stand and
	// whether they share a word or not. `typeset -iF 3 a=1.5` and
	// `typeset -Fi 3 a=1.5` both list `typeset -F 3 a=1.500` here, where zsh
	// answers them differently (#2419).
	s.NumericTypeLetterPrecedence = interp.NumericLetterFloatOutranksTheInteger
	// `Z` is a **fill riding on a justification** here — `R` where the
	// declaration names none — where zsh reads it as a third justification
	// of its own. Measured 2026-09-18: `typeset -Z 4 d=7` lists as `typeset
	// -Z 4 -R 4 d=0007`, naming both letters, and `typeset -ZL 5 q=7` as
	// `typeset -Z 5 -L 5 q='7    '`, where the fill has no left-hand pad to
	// lay down and the value's leading zeros come off instead. See
	// interp/fieldwidth.go for the value table (#2859).
	s.DeclareZeroFillLetter = interp.DeclareZeroFillLetterRidesOnTheJustification
	// And the leading blanks come off before the fill; see the axis.
	s.ZeroFillKeepsLeadingBlanks = interp.No
	s.ZeroFillGoesAfterAnIntegersSign = interp.No
	// And where a declaration writes both justifications the **last** wins,
	// across words as well as inside one — the opposite of the rank above
	// and of zsh's answer to the same question. Measured the same day:
	// `typeset -LR 5 t=7` lists as `typeset -R 5 t='    7'`, `-RL` as
	// `typeset -L 5`, and the two-word `typeset -R -L 5 b=7` as `typeset -L
	// 5 b='7    '`.
	s.WidthJustificationPrecedence = interp.WidthJustificationLastWrittenWins
	// And the **number** goes the other way: the first one written is the one
	// the name keeps, whichever letter carried it. Measured 2026-09-27 under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C` from a script file — `typeset -R3
	// -L5 v=7` is `typeset -L 3 v='7  '`, the letter from the second option
	// word and the number from the first, and `typeset -L5 -Z3 v=7` is
	// `typeset -Z 5 -L 5`. So the two precedence rules point in opposite
	// directions here and each needs its own axis (#4827).
	s.WidthNumberPrecedence = interp.WidthNumberFirstWrittenWins
	// And a width letter cannot stand beside the integer one: measured,
	// `typeset -iL 5 a=7`, `typeset -Li 5 a=7`, `typeset -iZ 5 a=7` and
	// `integer -L 5 a=ab` are all typeset's whole usage block at 2, and the
	// script ends there. The float letters are deliberately not in that
	// question — `typeset -ZF 5 g=1.5` crashes this shell — see the axis.
	s.WidthLettersExcludeTheIntegerLetter = interp.Yes
	// The letters a `-f` line marks a function with, both built since #2192:
	// `-u` says the body is read from `$FPATH` at the first call and `-t`
	// traces the function. See dialect/ksh/fpath.go, where the measurements
	// are, and note that `t` names a mark that is not "undefined" — which is
	// why interp.Runner.SetFunctionMarkedUndefined is handed the letters and
	// not a digested request.
	s.FunctionLettersThatMarkUndefined = "tu"
	// `x` is an attribute of a function here: `typeset -fx pa` marks it in
	// silence, and `typeset -fx` and `typeset +fx` then list the marked ones
	// alone, as bodies and as names. Measured 2026-10-03 on ksh93u+
	// 2012-08-01 over two functions with one marked (#5674). A child is told
	// nothing: `/bin/ksh -c 'typeset +f'` lists no function. See
	// interp.Semantics.FunctionAttributeLetters.
	s.FunctionAttributeLetters = "x"
	// And a body listing writes no line of them after the body. See
	// interp.Semantics.FunctionBodyListingWritesItsAttributes.
	s.FunctionBodyListingWritesItsAttributes = interp.No
	// `-m` is here now, and it is not the letter zsh spells the same way:
	// it *moves* a parameter — `typeset -m new=old` — where the other
	// shell selects several by pattern. Measured 2026-09-13 on ksh93u+;
	// interp/declaremove.go holds the whole measurement and
	// interp.DeclareMatchingLetterPolicy is the axis.
	s.DeclareMatchingLetter = interp.DeclareMatchingLetterMoves
	// A bare `typeset` is a listing here, and a third one: not every
	// parameter and not the running scope's, but every name that carries an
	// **attribute**, in this shell's own vocabulary and with no value on the
	// line — `export ex`, `integer n`, `toupper up`, and nothing at all for
	// a name that was only assigned. Measured 2026-09-13 on ksh93u+ with
	// `env -i`; interp.BareLocalListsAttributedNames holds the measurement
	// and Runner.attributePhraseHead the words (#2345).
	//
	// There is no `local` here to give the other half of the pair to, which
	// is why only this field moves: `local` is not a builtin in this shell
	// and the word is a command that was not found.
	s.BareTypesetListing = interp.BareLocalListsAttributedNames
	// `-M` is here too, and it is the same shape: the letter names a
	// *character mapping* — `typeset -M tolower v`, which lists back as
	// `typeset -l v` — where zsh's `functions -M` registers a math function.
	// Measured 2026-09-13; interp/declaremapping.go holds it.
	s.DeclareMappingLetter = interp.DeclareMappingLetterNamesACharacterMapping
	// `-T` is the third letter of that shape: it names a **type** here —
	// `typeset -T Pt=(…)` — where zsh's ties a scalar to an array, and the
	// two share no operand grammar. Measured 2026-09-13;
	// interp/declaretype.go holds the whole measurement and
	// interp.DeclareTypeLetterPolicy is the axis. A type is a compound value
	// and this engine has none, so every form but the definition is the
	// silence that shell answers with and the definition goes on saying the
	// letter is missing (#2620).
	s.DeclareTypeLetter = interp.DeclareTypeLetterNamesAType
	// `-H` is the fourth of that shape, and the cheapest: it is an inert
	// attribute here — recorded, and written back as `typeset -H h=hid` with
	// the value and all — where zsh's letter of the same spelling is what
	// *withholds* a value from a listing. On a UNIX ksh93 it maps nothing and
	// changes nothing a script can see but the listing. Measured 2026-09-13;
	// interp/declarehide.go holds the whole measurement and
	// interp.DeclareHideValueLetterPolicy is the axis.
	s.DeclareHideValueLetter = interp.DeclareHideValueLetterIsAnInertAttribute
	// And the lower-case letter is not the same question: here it takes a
	// *string* — `[-h string]` in this shell's own usage block — and records
	// nothing at all. `typeset -hx s q=1` leaves `q` unexported, the `x`
	// having been the argument (#2419).
	s.DeclareHideInScopeLetter = interp.DeclareHideInScopeLetterTakesAString
	// A lone `-` or `+` is an option word to *this* builtin: measured
	// 2026-09-10, `typeset +` names every parameter and `typeset -` writes
	// the same table with values, where bash calls the sign an identifier
	// and refuses it. It is not this shell's answer everywhere — `export +`
	// is `+: is not an identifier` here — but `export` does not read its
	// options through this parser, so the narrower reading is the one that
	// gets to be true (#1576).
	s.SignAloneIsAnOptionWord = interp.Yes
	// Not on `export` and `readonly`, which is the one place these two
	// questions come apart: measured 2026-09-12 on ksh93u+, `export +` is
	// `+: is not an identifier` and `readonly +` is `+: invalid variable
	// name`, both at 1, while `typeset +` on the same line lists.
	s.SignAloneIsAnOptionWordToExport = interp.No
	// typeset is one of this shell's own special builtins, so any of its
	// failures ends the script — a bad option included.
	s.TypesetBadOptionFatal = interp.Yes
	// An exported table reaches no child, where an exported array hands it
	// the first element: measured 2026-10-03. See
	// Semantics.ExportedTableReachesAChild.
	s.ExportedTableReachesAChild = interp.No
	// An FPATH body is read before the call's redirections open: measured
	// 2026-10-03, a file that defines nothing still writes its output and
	// the refusal through `bb >/dev/null 2>/dev/null`. See
	// Semantics.UndefinedFunctionLoadsBeforeTheRedirections.
	s.UndefinedFunctionLoadsBeforeTheRedirections = interp.Yes
	// A sign written alone lists no attribute words: `typeset -` is the
	// `set` listing and `typeset +` the bare names, measured 2026-10-03.
	// See Semantics.SignAloneListingCarriesAttributeWords.
	s.SignAloneListingCarriesAttributeWords = interp.No
	// A listing spells bytes above ASCII out where the locale has no
	// characters there: measured 2026-10-03, `v=é; set` under `LC_ALL=C`
	// writes the bytes escaped and under a UTF-8 locale the character. See
	// Semantics.ListedNonAsciiFollowsTheLocale.
	s.ListedNonAsciiFollowsTheLocale = interp.Yes
	// And an option word with more behind its `a` is not an option word:
	// measured 2026-10-03, `typeset -ai q=(1 2)` is `typeset: -ai: invalid
	// variable name` and ends the script, where `typeset -ia q=(1 2)` is
	// taken. See Semantics.ArrayLetterMakesItsWordAName.
	s.ArrayLetterMakesItsWordAName = interp.Yes
	// A declaration's value over a frozen name is refused before the
	// command and its redirections, and ends the script: measured
	// 2026-10-03, `readonly q=1; typeset q=4 2>/dev/null` writes `q: is
	// read only` on the shell's own stderr. See
	// Semantics.OperandValueOverAFrozenNameRefusedFirst.
	s.OperandValueOverAFrozenNameRefusedFirst = interp.Yes
	// `typeset +f` names the functions here as it does in zsh, and the
	// *spelling* is this shell's own — see Diagnostics.FunctionNameListing.
	// Measured 2026-09-12: `f() { :; }; function g { :; }; typeset +f`
	// writes `f()` and then `g`.
	s.FunctionNamesUnderPlus = interp.Yes
	// `functions` is a word here as well as in zsh, and it is `typeset -f`
	// under a second name — same listing, same status, same silence for a
	// name nobody defined. The letters are narrower than `typeset`'s: this
	// engine implements `-f` and `-p`, which reach the listing, and `-t`
	// and `-u`, which are the two marks a `-f` line puts on a function
	// (#2192). ksh93u+ answers the usage line for `-F`, `-m` and `-M`,
	// which is what an unimplemented letter gets here too.
	s.FunctionsOptions = "fMptu"

	// A call does not put the trace back here: measured 2026-09-28 from a
	// script file under `env -i PATH=/usr/bin:/bin`, `f() { set -x; }; f;
	// echo after` traces `echo after` in /bin/ksh, `Version AJM 93u+ 2012-08-01`. One column in the panel
	// restores it and this is not that column — see
	// Semantics.FunctionCallRestoresTheTrace.
	s.FunctionCallRestoresTheTrace = interp.No
	// `integer` is the same declaration under a second name, and this shell
	// hands it typeset's whole letter grammar — measured 2026-09-06, every
	// letter typeset takes is either accepted by `integer` or refused by it
	// for conflicting with the type, and none is refused as unknown. So the
	// set is typeset's and so is Diagnostics.UnimplementedOptionLetters for
	// it, which is why `integer -f` here says the letter is missing rather
	// than claiming this shell has never heard of it.
	//
	// `-f` is *not* here, and that is measured rather than an oversight:
	// `integer -f nm` answers with the usage line on ksh93u+ — and
	// fatally, since these are special builtins there — where `typeset -f
	// nm` on the same line lists. The word carries a type and a function
	// has none.
	s.IntegerOptions = "aACEFHhiLlmMnpRrtTuxZ"
	// `-i16` and `-i 16` are an output base here — `integer -i 16 b=255` is
	// `16#ff` — and this engine has no base to keep, so it refuses by name.
	s.IntegerAttributeTakesABase = interp.Yes
	// Lower case first and on into upper, then two more: measured, base 64
	// spells 61 `Z`, 62 `@` and 63 `_`, so the alphabet is sixty-four long
	// and `typeset -i64 a=100` is `64#1A`.
	s.IntegerBaseDigits = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ@_"
	s.IntegerBaseComesFromTheValueAssigned = interp.No
	s.IntegerBaseNegativeIsTwosComplement = interp.Yes
	// `base#` always, and no option here moves it: measured 2026-09-25 on
	// ksh93u+, `typeset -i16 a=108; print $a` is `16#6c` and this shell has
	// no `C_BASES` to ask for the other spelling.
	s.IntegerBaseMarkIsCSpelled = interp.No
	// The letter always names a base here and ten is what it names when
	// nothing is written: measured, `typeset -i10 d=255` lists back as
	// `typeset -i d=255` with no base word, and a later bare `typeset -i a`
	// — or `integer a`, the same declaration under another word — takes the
	// base off a name that had one and leaves `255` standing.
	s.IntegerBaseTenIsNoBase = interp.Yes
	// The name carries the type in this shell, so a plus word on `integer`
	// removes nothing: `integer n=5; integer +i n; n=3+4` is 7 here, and
	// `integer -x e=1; integer +x e` leaves e exported — where this shell's
	// own `typeset +x` does unexport. `typeset -p n` says the same from the
	// value side, `typeset -l -i n=5` against zsh's plain `typeset n=5`.
	s.IntegerPlusFormTakesAttributesOff = interp.No
	// `set -A name value …` assigns an array through a name a variable
	// holds, which is this shell's spelling and zsh's alike.
	s.SetArrayLetter = interp.Yes
	// And the refusal of a name that is not one leaves 1 by both routes
	// here, which is the answer that makes the other shell's 0 a quirk of
	// that shell rather than a rule about the letter.
	s.SetArrayBadNameLeavesZero = interp.No
	s.StoreRefusalOfADeclaredElementLeavesZero = interp.No
	// No `-v` here — `printf -v x %s Q` is `printf: -v: unknown option` at
	// 2 — so the store is never reached through that builtin.
	s.StoreRefusalThroughPrintfLeavesZero = interp.No
	// And a refused `set -A` store leaves 1 from `-c` here — `typeset -r
	// v=1; set -A v x` is `set: v: is read only` at 1, measured 2026-10-15 —
	// while a refused `read -A` is not fatal at all (#6486).
	s.ArrayStoreRefusalThroughSetOrReadLeavesZero = interp.No
	// And the option parse carries on past the name here: `set -A ff -x -y`
	// takes `-x` as xtrace and refuses `-y`, and `set -A dd -- 1 2` stores
	// two elements because the `--` still ends the options. So the values are
	// exactly the words that would have become the positional parameters.
	s.SetArrayOptionsContinuePastTheName = interp.Yes
	// `set -A a` with no values *unsets* the name here, where zsh leaves an
	// array with no elements — measured with `typeset -p a`, which writes
	// nothing at all in this shell.
	s.SetArrayWithNoValuesUnsetsTheName = interp.Yes
	// And the plus form over a name that is not an array, where this column
	// writes nothing at all. Measured 2026-09-27 on ksh93u+ 2012-08-01:
	// `s=v; set +A s` leaves `s=v`, `export e=1; set +A e` leaves `typeset
	// -x e=1`, and a name that does not exist is still absent afterwards
	// (#4810).
	s.SetArrayEmptyPrependMakesANonArrayAnEmptyArray = interp.No
	// A bare `set` lists the variables alone, values bare until one needs
	// quoting and `$'...'` from there.
	s.SetListing = interp.SetListingAssignments
	s.SetListingQuoting = interp.ListingQuoteWhenNeededDollar

	// The coprocess `|&` starts is half taken back when it ends: the end this
	// shell writes goes, so `print -p` is `no query process` at 1; the end it
	// reads stays, so whatever the coprocess left in the pipe is still there
	// for a `read -p` to answer with. What happens when that read finds
	// nothing left is not this axis — both shells with the letters forget the
	// whole coprocess there, reaped or not. Measured 2026-09-12 (#2411).
	s.ReapedCoprocessEnds = interp.CoprocWriteEndGoesWithTheCoprocess
	// And `p` is a duplication target that names the ends the letters reach,
	// so a script may park them on numbers of its own: `cat |&; exec 3>&p`
	// then writes to the coprocess through a 3. It **takes** the end rather
	// than lending it — `print -p` after that `exec` is the same `no query
	// process` it gives before any coprocess was started, while a `read -p`
	// still answers, so the two ends move one at a time. Measured
	// 2026-09-16; with no coprocess running the word is refused as the
	// duplication's own failure, `p: cannot open [Bad file descriptor]`, and
	// a *file* called `p` in the directory does not make it an open (#2345).
	s.CoprocessNamedByARedirection = interp.CoprocessRedirectionMovesTheEnd
	// The ends are numbered where any other allocation goes rather than at
	// the top of the table. Measured 2026-09-13 through the numbers left over
	// for the shell to hand out: `exec {a}>/dev/null; exec {b}>/dev/null;
	// exec {c}>/dev/null` answers `10 11 12` with no coprocess and `11 12 13`
	// with one, so the coprocess is in that region and bash's is not (#2596).
	s.CoprocessEndPlacement = interp.CoprocEndsWhereAnyDescriptorGoes
	// A process substitution's far end does not go where any descriptor
	// goes, and ksh93 is the only shell measured where the two differ.
	// Measured 2026-09-21: `echo <(true) <(true) <(true)` is `/dev/fd/3
	// /dev/fd/4 /dev/fd/5`, `4 5` with 3 parked and `6 7` with 3, 4 and 5
	// parked — below the 10 this shell's own `exec {a}<` allocates from.
	s.SubstitutionEndPlacement = interp.SubstitutionEndsAtTheLowestFreeNumber
	// Nothing the shell saves for a redirected group is in the way of a
	// number — `{ exec {v}</dev/null; echo $v; } </dev/null` is 10 in ksh93u+
	// (#6473) — but it holds one for a pipeline's last element: `echo x | {
	// exec {v}</dev/null; echo $v; }` is 11. Measured 2026-10-15 (#6503).
	s.OwnDescriptors = interp.LastPipelineElementsInputTakesANumber
	// And since nothing is put back for the last command of a `-c` string,
	// its EXIT trap runs under that command's redirections: `{ :; }
	// >/dev/null`, `( : ) >/dev/null` and `f >/dev/null` write T nowhere,
	// where `: >/dev/null` and `{ :; } >/dev/null; :` write it out (#7736).
	s.ExitTrapRunsUnderTheLastCommandsRedirections = interp.Yes

	// A `{name}>f` descriptor goes back with the command's other
	// redirections, and closing through a name that holds nothing is not
	// worth a word here.
	s.FdVariableOutlivesTheCommand = interp.No
	// And on a `( … )` the number is the shell's: `( : ) {v}</dev/null;
	// echo $v` is 10 in ksh93u+, measured 2026-10-15 (#6520). See
	// interp.Semantics.FdVariableOnASubshellIsTheSubshells.
	s.FdVariableOnASubshellIsTheSubshells = interp.No
	// And a `{name}` store starts the name over as a plain integer, export
	// and all: `export v=keep; true {v}</dev/null; typeset -p v` is
	// `typeset -i v=10` in ksh93u+, measured 2026-10-15 (#6550). See
	// interp.Semantics.FdVariableStoreTyping.
	s.FdVariableStoreTyping = interp.FdVariableStoreStartsTheNameOver
	// And a program is handed the environment from after its own `{name}`
	// store — which, the store having taken the name out of it, has no `v`:
	// `export v=keep; /usr/bin/env {v}</dev/null` shows nothing, measured
	// 2026-10-15 (#6521). See
	// interp.Semantics.FdVariableReachesTheProgramsEnvironment.
	s.FdVariableReachesTheProgramsEnvironment = interp.Yes
	// And a brace word that is not a name is refused before anything else
	// about the redirection: `echo {a-b}</nonexist` is `a-b: invalid
	// variable name` at 1, not the open's failure, measured 2026-10-15
	// (#6522). See interp.Semantics.FdVariableBadName.
	s.FdVariableBadName = interp.FdVariableBadNameFailsTheRedirection
	// `exec 3<<X` puts the body in a temporary file here, so `/dev/fd/3` is
	// a regular file and the descriptor is seekable: `head -1 <&3` reads a
	// block and seeks back, and the `cat <&3` after it still gets the rest of
	// the document. bash 5.3.15 and dash use a pipe and lose it. Measured
	// 2026-09-14 (#2759).
	s.HeredocBody = interp.HeredocBodyInATemporaryFile
	// And a descriptor `exec` opened is this shell's alone: measured, and its
	// manual says so — a file descriptor number greater than 2 opened by
	// `exec`'s redirection list is closed when it invokes another program.
	// One the caller opened still crosses, and so does one the command
	// redirects itself.
	s.ExecOpenedFdReachesACommand = interp.No
	s.FdVariableBadCloseIsAnError = interp.No
	// A frozen name refuses the close of the descriptor it holds, as in zsh
	// and unlike bash, which closes it and says nothing. Measured 2026-09-29,
	// a script file: `exec {m}>f; readonly m; exec {m}>&-` is `m: is read
	// only` and the script ends there. The words are this shell's ordinary
	// readonly refusal rather than a sentence about the descriptor — which
	// is the difference from zsh, and the reason the wording is a field
	// rather than something the refusal could derive: see
	// interp.Diagnostics.FdVariableReadonlyClose, set below, and
	// interp.Semantics.ReadonlyFdVariableRefusesAClose.
	s.ReadonlyFdVariableRefusesAClose = interp.Yes
	// And a frozen name is refused before the target is opened: `readonly
	// v=1; true {v}>/nodir/f` is `v: is read only` and not the open's
	// failure, measured 2026-10-15 on ksh93u+ (#6571). See
	// interp.Semantics.FdVariableReadonlyRefusedFirst.
	s.FdVariableReadonlyRefusedFirst = interp.Yes
	// And a `{name}` store is made after the command's own prefix of the
	// same name and into it: `f() { echo "in[$v]"; }; v=pre f {v}</dev/null;
	// echo "[$v]"` is `in[10] [10]`, measured 2026-10-15 on ksh93u+
	// (#6569). See interp.Semantics.FdVariableStoredAfterThePrefix.
	s.FdVariableStoredAfterThePrefix = interp.Yes
	// And a command with no command word makes a `{name}` redirection in the
	// shell like any other: `{v}>/dev/null; echo "[$v]"` is `[10]`, measured
	// 2026-10-15 on ksh93u+ (#6630). See
	// interp.Semantics.FdVariableMakesABareListASubshell.
	s.FdVariableMakesABareListASubshell = interp.No
	// And `set -C` does not protect the name: `exec {m}>f1; exec {m}>f2`
	// allocates a second descriptor and overwrites it in silence, measured
	// 2026-09-29. See interp.Semantics.NoclobberProtectsAnFdVariable.
	s.NoclobberProtectsAnFdVariable = interp.No
	// And a number the process cannot hold is refused, as it is in bash and
	// unlike dash and zsh — in this shell's own words and quoting a different
	// errno: with `ulimit -n 6`, `exec 8>f` is `bad file unit number [Invalid
	// argument]`.
	s.FdNumberBoundedByOpenFileLimit = interp.Yes
	// A duplication's descriptor number stops at 64 here, above which the
	// refusal is about the number and carries no errno: `echo x >&63` is
	// `cannot open [Bad file descriptor]` and `echo x >&64` is `bad file
	// unit number` (#3210). The `-v` echo writes a line as it was read, so
	// the last line of a `-c` string with no newline is echoed without one
	// (#3130). And `read -t` takes an expression, as `ulimit`'s operand
	// does here — `read -t abc` is a timeout of nought in silence (#3209).
	// All measured 2026-09-18.
	s.DescriptorNumberCeiling = interp.DescriptorNumbersStopAtSixtyFour
	s.VerboseEchoAddsAMissingNewline = interp.No
	s.ReadTimeoutOperandIsArithmetic = interp.Yes

	return s
}

// kshKillUsage is printed on its own for `kill` with no operands, and again
// after an unknown option — with no shell name or line in front of it either
// time, which is not how ksh93 prints anything else.
const kshKillUsage = "Usage: kill [-lL] [-n signum] [-s signame] job ...\n" +
	"   Or: kill [ options ] -l [arg ...]"

// Diagnostics is how ksh93 reports failure.
//
//nolint:funlen // data table: one entry per measured fact, so the length is the table's
func Diagnostics() interp.Diagnostics {
	d := interp.Diagnostics{
		// A substitution's body is numbered without its command's line
		// continuations, except one inside a prefix assignment's value. See
		// the two fields (#7105).
		SubstitutionBodySkipsTheCommandsContinuations:    true,
		SubstitutionBodyCountsAnAssignmentsContinuations: true,
		// `eval`'s text at a prompt is located by its own line, as under
		// `-c` (#6074).
		EvalTextAtAPromptKeepsItsLocation: true,
		// The refusal a frozen name draws when a `{name}>&-` would close the
		// descriptor it holds. This shell reaches for its ordinary readonly
		// sentence rather than one about the descriptor, which is what tells
		// it from zsh's `can't close file descriptor from readonly parameter`
		// at the same site. Measured 2026-09-29, a script file: `exec {m}>f;
		// readonly m; exec {m}>&-` is `m: is read only` and the script ends
		// there. There is no opening counterpart because the open reaches the
		// store, which already says this.
		FdVariableReadonlyClose: "%[1]s: is read only",
		// The sentence for a refused `typeset +A` or `+a` names the letter set
		// rather than the variable, which is why the verb is left unused:
		// measured 2026-09-23, `typeset -A a; a[x]=1; typeset +A a` is
		// `typeset: cannot unset attribute C or A or a` here where bash names
		// the name. See interp.Semantics.ArrayAttributeRemoval (#4241).
		ArrayAttributeNotRemovable: "%[2]s: cannot unset attribute C or A or a",
		// A bare array name refused by `set -u` is named as its first
		// *element* here: `a=(x y z); unset "a[0]"; set -u; echo "$a"` is
		// `a[0]: parameter not set` where bash says `a` (#2818).
		UnboundBareArrayNamesElementZero: true,
		// And a subscript that named no element is refused by the value the
		// brackets came to rather than by the text in them: `i=9; a=(x);
		// set -u; echo "${a[$i]}"` is `a[9]: parameter not set` here where
		// bash 5.3 and zsh 5.9.2 both write `a[$i]` back (#2911).
		UnboundElementNamesTheSubscriptsValue: true,
		// And the `?` operator's refusal names the array where `set -u`'s
		// names the element: `a=(x y z); echo "${a[9]:?m}"` is `a: m` here,
		// against `a[9]: m` in bash 5.3.20 and zsh 5.9.2 alike, while the
		// same shell's `set -u` on `${a[9]}` writes `a[9]`. The same holds
		// for a table's key and for a name that is not there at all, and
		// `${nope:?m}` — with nothing to leave out — is the control that
		// agrees with the other two columns. Measured 2026-09-18 (#3241).
		ParamErrorNamesTheArray: true,
		// A leading numeral that met a second point straight after its
		// first has a sentence of its own here, naming the character:
		// `$(( 1..2 ))` is `.: invalid character in expression -  1..2 `
		// (#2817).
		ArithDoubledPointInTheNumeral: ".: invalid character in expression - %[1]s",
		// Every backquote substitution this shell reads draws a remark, and
		// it draws it only when the shell is not going to run the program:
		// `ksh -n bq.sh` writes one line per backquote and `ksh bq.sh`
		// writes nothing, measured 2026-09-12 on 93u+ 2012-08-01 over the
		// same file. It accompanies a refusal too, warning first.
		BackquoteObsolete: "warning: line %[1]d: `...` obsolete, use $(...)",
		// `-n` is a **lint mode with rules** in this shell rather than a
		// parse check, and this is the second of them: two operators written
		// with no blank between them draw a line about the layout, on the
		// same route and under the same restriction. `(:);(:)` and
		// `echo a&;b` draw it and then run at status 0; `if |; then :; fi`
		// draws it and is then refused, warning first. Writing the operators
		// apart silences it and changes nothing else. Measured 2026-09-12 on
		// 93u+ 2012-08-01.
		OperatorsNotSeparated: "warning: line %[1]d: use space or tab to " +
			"separate operators %[2]s and %[3]s",
		// And the line is inside that sentence rather than in the location,
		// which is the same shape this shell's syntax errors take.
		RemarkNamesItsOwnLine: true,
		// A math complaint raised by a builtin names it, as bash's does:
		// `let '1+'` is `ksh: let: 1+: more tokens expected`.
		ArithErrorNamesTheBuiltin: true,
		TypeKeyword:               "%[1]s is a keyword",
		// ksh93's `type` is `whence -v`, and the message says so.
		TypeExternal: "%[1]s is a tracked alias for %[2]s",
		// And the plain sentence for an operand that was written with a
		// slash in it, which this shell never searched PATH for: `command -V
		// ./bb/tool` is `./bb/tool is <dir>/./bb/tool` where `command -V ls`
		// is the tracked alias. Measured 2026-09-14 and again 2026-09-18;
		// the discriminator is the slash and not the hash table (#2953).
		TypePathnameOperand: "%[1]s is %[2]s",
		TypeFunction:        "%[1]s is a function",
		// The body is quoted the way this shell's own listing quotes it, and
		// `command -v` writes that body with no `alias name=` in front of it.
		TypeAlias:            "%[1]s is an alias for %[2]s",
		TypeAliasQuotesValue: true,
		CommandVAlias:        "%[2]s",
		TypeNotFound:         "whence: %[1]s: not found",
		// And the name in it is written back shell-quoted where it is not a
		// word this shell could write bare — `whence: 'a b': not found`,
		// `whence: ']]': not found`, `whence: $'a\tb': not found`. The same
		// spelling as TraceQuoting below, measured character for character
		// including the leading-only `=` and the `$'…'` form (#3666).
		NameReportQuoting:       interp.QuoteAsListed,
		CommandVNotFound:        "command: %[1]s: not found",
		JobStarted:              "[%[1]d]\t%[2]d",
		JobNoticeShowsAmpersand: true,
		// `[1] + ` then a 25-wide state, and the leading space on the
		// running one is ksh's own: a stopped job's `Stopped` starts a
		// column earlier than a running job's `Running`, and the two lines
		// end in the same place.
		JobLine: "[%[1]d] %[2]s %-25[3]s%[4]s",
		// `jobs -l`: the process id after the marker with a tab behind it,
		// and the same 25-wide state column.
		JobLineLong: "[%[1]d] %[2]s %[3]d\t%-25[4]s%[5]s",
		// The process id and the words, with a colon between them and no
		// command after: this shell names the line and the process but does
		// not say back what was running.
		KilledCommandNotice: "%[1]d: %[2]s",
		ParamNull:           "parameter null",
		// The array alone is named, not the subscript that was written.
		BadArraySubscript:                  "%[1]s: subscript out of range",
		SubscriptBeforeTheFirstElementRead: "%[1]s: subscript out of range",
		CannotConvertTableToArray:          "%[2]s: cannot change associative array %[1]s to index array",
		// The subscript is the verb, not the name — see
		// Semantics.WholeArraySubscriptAssigningAnArray.
		InvalidSubscriptInAssignment: "%s: invalid subscript in assignment",
		// `append` even for a plain `=`: the sentence is about the two kinds
		// and not about the operator — see
		// Semantics.BareElementsInATableLiteralEndTheScript.
		IndexArrayIntoATable: "cannot append index array to associative array %[1]s",
		// And the fourth kind is not exportable at all — the letter is
		// refused rather than the value being flattened. The builtin names
		// itself here, which `export` and `typeset` both do.
		CompoundIsNotExportable: "%[2]s: %[1]s: only simple variables can be exported",
		// The same sentence from `unset`, with the builtin named in front of
		// it as this shell names it in front of the arithmetic one below.
		UnsetSubscriptBeforeTheFirstElement: "unset: %[1]s: subscript out of range",
		UnsetBadFunctionName:                "unset: %[1]s: invalid function name",
		// The builtin names itself in front of the arithmetic sentence, which
		// it does not do for the identical failure in an expansion.
		UnsetBadSubscript: "unset: %[1]s",
		// And `test -v` names whichever spelling ran (#5590).
		TestIsSetBadSubscript: "%[2]s: %[1]s",
		// And the store an operand's brackets walk into names the builtin
		// that was handed the operand: `read 'r[1/0]'` is `read: 1/0: divide
		// by zero` here, where bash and zsh write the sentence alone.
		StoreOperandBadSubscript: "%[1]s: %[2]s",
		// And a declaration's operand names the builtin it was handed to:
		// measured 2026-09-17, `a=(1 2 3); typeset 'a[b c]'=v` is
		// `typeset: b c: arithmetic syntax error`, with `readonly` and
		// `export` naming themselves and `integer` calling itself `typeset`.
		DeclarationBadSubscript: "%[1]s: %[2]s",
		// All three of those keep the *builtin's* location while the sentence
		// stays the language's, which the bare `$(( b c ))` is the control
		// for: it is `./k.sh: line 2:` where the three builtin routes are
		// `./k.sh[2]:`. See the field for the measurement.
		BadSubscriptKeepsTheBuiltinsLocation: true,
		SetInvalidOptionName:                 "set: %[1]s: bad option(s)",
		// The letter as the script spelled it: `set +q` is refused as `+q`
		// here, as it is in bash.
		SetInvalidOptionLetter: "set: %[1]s: unknown option",
		// Both 2, and both written down: see bash's pair for why a shell
		// that answers the two spellings alike still says so (#2629).
		SetInvalidOptionNameStatus:   2,
		SetInvalidOptionLetterStatus: 2,
		// The one shell in the panel that repeats `set`'s usage line under
		// a bad option *name* as well as under a bad letter.
		SetInvalidOptionNameUsage: true,
		// At an invocation ksh93 prints its own usage instead, and names
		// itself by the last element of the word it was invoked by — where
		// bash spells the whole path. Measured through a link named
		// `myksh`, which is what it called itself.
		InvocationUsage: "Usage: %[2]s [-cilrsDEabefhkmnprtuvxBCGH] [-R file] [-o[option]] [arg ...]",
		// The block a `--name` refusal gets instead, which names no
		// letters because the spelling that was refused has none.
		InvocationLongOptionUsage: "Usage: %[2]s [ options ] [arg ...]",
		// And `--posix`, which is not on the roster, is answered with the
		// option string itself — see the field.
		InvocationPosixWordWritesTheOptionString: "cilrsDER:abefhkmno:prtuvxBCGH",
		SetLongOptionUsage:                       "Usage: set [--default] [--state] [arg ...]",
		// And the sentence above it names the shell the same way, which
		// nothing but an option refusal does here.
		InvocationOptionRefusalNamesTheBase: true,
		SignalDescriptions:                  signalDescriptions(),
		JobRunning:                          " Running",
		// The spec is not named. Measured on `jobs %9`, which says exactly
		// `jobs: no such job` — the one wording in this area that uses
		// neither verb, and it is the shell rather than a truncation: `%nope`
		// produces the same line.
		NoSuchJob:  "%[1]s: no such job",
		JobStopped: "Stopped",
		// ^Z prints the listing's own row straight after the echoed `^Z`, as
		// dash does; `fg` names the command alone. `bg` writes the job
		// number, a tab, the command and an `&` with no space before it —
		// measured through a pseudo-terminal on 2026-09-05.
		JobResumedInBackground: "[%[1]d]\t%[3]s&",
		JobUnknownCommand:      "<command unknown>",
		// A job that has ended is `Done`, and `Done(N)` where it ended with
		// a status. The leading space is ksh's: see JobLine below.
		//
		// This used to be spelt ` Running`, on the measurement that ksh93
		// lists an ended job as running and says so even after a `wait`.
		// That measurement was made with the monitor off, where it holds —
		// and it is the shell not having reaped the job rather than the word
		// it writes, which `set -m` shows: the same listing is `Done(7)`
		// there. The blind spot is
		// Semantics.EndedJobIsListedAsRunningWithoutTheMonitor now, and
		// these are the words for a job this shell knows has ended (#3537).
		JobDone: " Done",
		// A job a signal ended is named by the signal, with no space in front
		// where the other states have one: measured 2026-10-03 on ksh93u+,
		// `[1] + Terminated               <command unknown>` and `[1] +
		// Killed …` beside `[1] +  Running …` (#5698).
		JobSignaled: "%[1]s",
		JobExited:   " Done(%[1]d)",
		// The name first, then the verb with the OS string bracketed after
		// it — the same shape ksh93 uses for `.`, which DotCannotOpen
		// already says.
		CannotOpen: "%[1]s: cannot open [%[2]s]",
		// This shell writes no sentence of its own for a picked descriptor
		// the process cannot hold — the refusal above is the whole of it —
		// and where the redirection has no target word it names one anyway.
		// Measured 2026-09-22 under `ulimit -n 8` on `cat {v}<<EOF`.
		RedirectWithoutATargetName: "(null)",
		// A duplication whose source is not open takes the same shape as an
		// open that failed here — `cat <&10` is `10: cannot open [Bad file
		// descriptor]`, measured 2026-09-12 — but it cannot share the field:
		// CannotOpen is worded reason-first in one of the other dialects
		// (#734).
		DuplicationSourceNotOpen: "%[1]s: cannot open [%[2]s]",
		// Named as written: `>&08` is `08: cannot open …`.
		NamesADuplicationNumberAsWritten: true,
		// And past this shell's own ceiling of 64 the sentence is about the
		// number and carries no errno at all: `echo x >&63` is `cannot open
		// [Bad file descriptor]` and `echo x >&64` is this (#3210).
		FdNumberOverCeiling:     "%[1]s: bad file unit number",
		SeekDescriptorNotOpen:   "%[1]s: bad file unit number [%[2]s]",
		SeekOffsetRefused:       "%[1]s: invalid seek offset",
		SeekStreamHasNoPosition: "%[1]s: not seekable",
		// And quotes the move's suffix with it: `exec 6<&5-` with nothing
		// open at 5 is `5-: cannot open [Bad file descriptor]`, where bash
		// names the number alone.
		NamesTheMoveSuffixInTheTarget: true,
		// A failed write is worded for every errno but EBADF: `echo hi >&-`
		// reports 1 here and says nothing, and a write past `ulimit -f` with
		// XFSZ ignored or handled, or onto a full disk, reports 1 and says
		// `ksh: printf: write to 1 failed [File too large]` (measured
		// 2026-11-01; see Diagnostics.BuiltinWriteErrorSilentForABadDescriptor).
		// A broken pipe is silent as well, but there the status is 0, so no
		// wording is reached -- see BrokenPipeWriteErrorFailsTheCommand, the
		// axis this shell and zsh answer the opposite way round (#7172).
		BuiltinWriteError:                        "%[1]s: write to 1 failed [%[2]s]",
		BuiltinWriteErrorSilentForABadDescriptor: true,
		// Measured: ksh93 reports a failed open at the line before the redirect.
		RedirectFailureLine: interp.LineBeforeRedirect,
		// A descriptor number the process cannot hold names the thing rather
		// than the number, and quotes the errno the other refusing shell does
		// not: `ulimit -n 6; exec 8>f` is `bad file unit number [Invalid
		// argument]` here and `8: Bad file descriptor` in bash.
		FdNumberOverLimit: "bad file unit number [Invalid argument]",
		// A target that expanded to nothing gets neither the reason nor the
		// "create" wording, whichever direction the redirection was.
		EmptyRedirectTarget: "%[1]s: cannot open",
		// A word after `>&` or `<&` that is not a descriptor is refused as a
		// bad unit number, and a word that came to nothing takes the same
		// "cannot open" the ordinary empty target does.
		DuplicationTargetIsNotADescriptor: "%[2]s: bad file unit number",
		EmptyDuplicationTarget:            "%[2]s: cannot open",
		CannotCreate:                      "%[1]s: cannot create [%[2]s]",
		NoclobberRefusal:                  "%[1]s: file already exists [%[2]s]",
		ArithFailureStatus:                1,
		ArithInfinity:                     "inf",
		ArithNotANumber:                   "nan",
		ArithFloatDigits:                  15,
		ArithFloatKeepsPoint:              false,
		SelectPrompt:                      "#? ",
		// A script operand that names nothing is a command that is not there,
		// worded and numbered as one — and one that is there and will not
		// open gets the bracketed reason ksh93 puts around every errno, at
		// the 126 an unrunnable command carries. It is the only shell in the
		// panel that words the two differently without also numbering them
		// differently from bash.
		ScriptNotFound: "%[1]s: not found",
		// `ksh -c` with nothing behind it, which is the panel's one
		// spelling without the article. Measured 2026-09-22 on ksh93u+.
		InvocationMissingOptionArgument: "%[1]s requires argument",
		// A `=~` pattern that will not compile is a match that did not
		// happen, at 1, and nothing is said: `[`, `(`, `a{1`, a trailing
		// backslash, `a{2,1}`, `[[:foo:]]`, `*a` and `+` all measured
		// 2026-10-03 on 93u+. See interp.Diagnostics.InvalidRegexSaysNothing.
		InvalidRegexStatus:      1,
		InvalidRegexSaysNothing: true,
		// `unset` with nothing to unset is its usage line, at 2, and ends the
		// script. Measured 2026-10-03 on 93u+. See
		// interp.Diagnostics.UnsetNoOperandsIsAUsageError.
		UnsetNoOperandsIsAUsageError: true,
		ScriptNotFoundStatus:         127,
		ScriptNotReadable:            "%[1]s: cannot open [%[2]s]",
		ScriptNotReadableStatus:      126,
		Location:                     interp.LocationLineWordAfterFirst,
		// A traced word is written exactly as `typeset -p` writes a value,
		// and so is `%q`'s and `whence`'s: one function in this shell, so
		// which characters need quoting is the listing's to say and there
		// are no TraceMetacharacters here. The set this column carried —
		// `*?[]{}~#` anywhere, `=` only at the front — was read off 36 words
		// none of which had a `name=` head, an `=` past the front, or a `#`
		// after a number (#6582).
		TraceQuoting: interp.QuoteAsListed,
		TraceEscape:  interp.TraceEscapeHex,
		// Both ends of a test are printed bare: `[ 1 -lt 2 ]`, where bash
		// quotes both and zsh quotes the closer. Only the final operand —
		// `[ -n "]" ]` is `[ -n ']' ]`.
		TraceBareBracket:  interp.TraceBracketPairBare,
		TraceArrayLiteral: interp.TraceArraySpaced,
		// A declaration utility's operand is taken off the command line and
		// written as an assignment in front of it: `typeset x=1` is `+ x=1`
		// and then `+ typeset x`, and `export e1=1 e2=2` is three lines.
		// Measured 2026-09-19 on 93u+ 2012-08-01. See
		// interp/xtracedeclaration.go.
		TraceDeclarationOperand: interp.TraceOperandSplitBefore,
		// And so is one whose value is a parenthesized list: `typeset b=(3 4)`
		// is `+ b=( 3 4 )` then `+ typeset b`, and `typeset -A m=([k]=v)` is
		// `+ m[k]=v` then `+ typeset -A m` — the element writes this column
		// already spells a subscripted literal as. Two fields rather than one
		// because bash answers them differently. Measured 2026-09-19 on 93u+
		// 2012-08-01. See interp/xtracearrayoperand.go.
		TraceDeclarationArrayOperand: interp.TraceOperandSplitBefore,
		// The assignment written in front of a command is traced *after* the
		// command's own line — `+ /bin/echo c` then `+ C=3` — except in front
		// of a special builtin or a function, where it comes first. See
		// interp/xtraceprefix.go for the nine rows that says.
		TracePrefixAssignment: interp.TracePrefixOwnLineAfter,
		// An assignment through a name reference is written under the
		// variable it lands in. See interp/xtracenameref.go (#6991).
		TraceAssignmentNamesTheReferencedVariable: true,
		// The same quoting inside a condition as outside it, which is where
		// this shell parts from bash: `[[ "a b" == "a b" ]]` traces
		// `[[ 'a b' == 'a b' ]]` here and `[[ a b == a b ]]` there.
		TraceConditionQuoting: interp.QuoteAsListed,
		// And a pattern operand is traced as the pattern this shell reads it
		// as, `=~` included. See the field.
		TraceConditionAsKsh93: true,
		// `((n))` and `(( n + 1 ))`: the text between the parentheses, with
		// nothing added. bash and zsh add a space on each side.
		TraceArithCommand: interp.TraceArithTight,
		TraceArithForPart: interp.TraceArithTight,
		// And the text those parentheses go round is the part *this* shell
		// kept, which is neither the part as written nor the part with its
		// leading blanks off: the first two give up their trailing blanks
		// and the third gives up its leading ones, so one header traces
		// `((  i=0))` and `((i++  ))`. The same string a complaint blames —
		// ` i=1/0: divide by zero` against the step's `i=1/0 : divide by
		// zero` — which is why it is one answer and not two. Measured
		// 2026-09-13; interp/arithforpart.go holds it (#2420).
		ArithForPartText: interp.ArithForPartTextLosesOneEnd,
		ScriptLocation:   interp.LocationLineWord,
		// And a program read from standard input names its line 1 the way a
		// file does, where `-c` leaves it out — `ksh: line 1: x: boom` for
		// `echo ${x?boom}` against `ksh: x: boom`. A builtin's own complaint
		// had the file's bracket here already (StdinBuiltinLocation), and
		// this route took the `-c` shape for everything else. Measured
		// 2026-10-30 on ksh93u+ 2012-08-01, the program on a pipe and as a
		// regular file alike, over a not-found command, a `?` expansion, an
		// arithmetic refusal, a `${ }` body refused as it is expanded, `eval`
		// and `.` on line 1 (#6871). A parse failure met while reading is
		// unmoved: its sentence names the line, so the location stays empty.
		StdinLocation: interp.LocationLineWord,
		// At a prompt a run-time failure is located the way `-c` locates
		// one — `line N:` past the first line and nothing on it — with N
		// counted from the first line of the input typed, since
		// Semantics.PromptNumbersEachInputFromOne restarts the count for
		// each. So a one-line command names no line, which is what every
		// earlier measurement here typed, and the third line of a typed `if`
		// or of a function's definition is `ksh: line 3: …` (#6581).
		// Measured 2026-10-15 on ksh93u+ 2012-08-01 under `-i`, and the
		// pair that fixes the noun is two top-level commands with no
		// function in sight:
		//
		//	nosuch_a; :                       ksh: nosuch_a: not found
		//	if true; then / : / nosuch / fi   ksh: line 3: nosuch: not found
		//	f(){ / : / : $((1/0)) / }; f      ksh: line 3: 1/0: divide by zero
		//	f(){ nosuch; }; f                 ksh: nosuch: not found
		//
		// A parse failure is the other answer and is not this field's: its
		// sentence carries the line, so at a prompt the sentence is replaced
		// and the location cleared — see withPromptWordings, and
		// Diagnostics.ParseFailureNamesItsOwnLine.
		PromptLocation: interp.LocationLineWordAfterFirst,
		// And `-i script.sh` is located as the prompt is, since the file is
		// read as a prompt reads: see
		// Diagnostics.InteractiveScriptIsLocatedAsAPrompt (#6597).
		InteractiveScriptIsLocatedAsAPrompt: true,
		// And the shell's own EXIT trap names its line 1 where nothing else
		// does. See Diagnostics.ShellsExitTrapNamesItsFirstLine (#6656).
		ShellsExitTrapNamesItsFirstLine: true,
		BuiltinLocation:                 interp.LocationBracketLineAfterFirst,
		ScriptBuiltinLocation:           interp.LocationBracketLine,
		// And a value in an assignment prefix that will not expand is the
		// builtin's where the prefix is that builtin's environment, and this
		// shell's where it is a store this shell keeps. The eighteen rows
		// are in interp/prefixfailurelocation.go; this is the only column
		// with two shapes to choose between (#4683).
		PrefixFailureIsTheBuiltins:  true,
		ParseFailureNamesItsOwnLine: true,
		// Except part-way through a program, where the line the program had
		// got to goes in front: `line 2: syntax error at line 4`.
		ParseFailureIsLocatedWhereTheProgramGotTo: true,
		// And `$ENV` is named by its path, located the same way and worded as
		// at a prompt — `env.sh: line 2: syntax error: `)' unexpected` — and
		// leaves 3 at a prompt and the status before it under `-E`. See the
		// two fields for the grid (#5869).
		StartupParseFailureWordedAsAtAPrompt: true,
		StartupParseFailureStatus:            interp.StartupParseStatusKeptUnlessInteractive,
		// And a run-time failure in it is named the same way, by the path
		// in the shell's place — `/…/env.sh: line 2: nosuchcmd_q: not
		// found` — at a prompt as much as under `-E` (#5884).
		StartupFileNamedInPlaceOfTheShell:  true,
		StartupFileLocatedAsAFileAtAPrompt: true,
		// And for a here-document body that line is the one the message is
		// located at rather than the body's own. See
		// interp/heredocbodyrefusalline.go (#4715).
		HeredocBodyRefusalNamesTheLineItIsLocatedAt: true,
		ReadonlyVariable: "%s: is read only",
		// A warning rather than an error, in so many words, and the only
		// member of the panel that says so.
		UnsetReadonly: "unset: warning: %s: is read only",
		// Restricted mode's refusals, and every one of them is the single word
		// where bash writes a sentence. Measured 2026-09-22 on ksh93u+ from a
		// script file, one spelling at a time (#4205):
		//
		//	cd /                  cd: restricted
		//	PATH=/bin             PATH: restricted, and the script ends
		//	unset PATH            unset: PATH: restricted
		//	/bin/echo hi          /bin/echo: restricted
		//	. /etc/profile        .: /etc/profile: restricted
		//	echo x > f            f: restricted
		//	exec echo hi          exec: echo: restricted
		//	command -p echo hi    -p: restricted
		//
		// Four of the eight are the substrate's own shapes with a shorter
		// sentence in them. The other four are why RestrictedExec and
		// RestrictedCommandOption exist as fields of their own: this shell
		// names the command after `exec` where bash names neither, and names
		// the letter alone after `command -p` where bash names both.
		Restricted:              "%[1]s: restricted",
		RestrictedOperand:       "%[1]s: %[2]s: restricted",
		RestrictedCommandName:   "%[1]s: restricted",
		RestrictedRedirect:      "%[1]s: restricted",
		RestrictedVariable:      "%[1]s: restricted",
		RestrictedUnset:         "unset: %[1]s: restricted",
		RestrictedExec:          "%[1]s: %[2]s: restricted",
		RestrictedCommandOption: "%[2]s: restricted",
		ShiftTooMany:            "shift: %[2]s: bad number",
		// The same sentence for a count below zero, which is only reachable
		// here after the end-of-options marker.
		ShiftNegativeCount: "shift: %[2]s: bad number",
		// A `break`'s count is a *label* here, because this shell's `break`
		// takes one — so a word it cannot read is not called a bad number at
		// all. Measured 2026-09-14: `break abc`, `break 0` and `break " 1 "`
		// are all `break: <word>: label not implemented` at status 1, with
		// the script ended. `break -1` is the option path instead (`unknown
		// option`, with the usage line under it), which this does not reach
		// and which is where a leading dash goes in every builtin here
		// (#2800).
		LoopControlCount:       "%[1]s: %[2]s: label not implemented",
		LoopControlCountStatus: 1,
		StdinBuiltinLocation:   interp.LocationBracketLine,
		ArithError:             "%[1]s: %[2]s",
		DivisionByZero:         "divide by zero",
		// ksh93 names the innermost keyword still awaiting a partner: `if`
		// on its own, and the `then` inside it once that has been consumed.
		EvalNaming:             interp.SourceBeforeLocation,
		SourceFileNaming:       interp.SourceBeforeLocation,
		SourceFileIsTheBuiltin: true,
		// And the whole chain of borrowed texts in front of it, each with
		// the line that entered the next: `./n.sh[2]: .[2]: .: line 3: …`.
		// Measured 2026-09-12 over six arrangements, which are one rule —
		// see the field. It is what the two naming fields above could not
		// say on their own: turning BorrowedTextIsNamedAtRunTime on here
		// without the brackets writes `./s.sh: .: line 3:`, which is closer
		// and still wrong (#2461).
		BorrowedTextRendersTheCallStack: true,
		// And a keyword function's call is a component of that chain, where
		// a POSIX-form one is not (#5508).
		KeywordCallIsACallStackComponent: true,
		// A failing offset is blamed together with what follows it in the
		// range: `${x:1+:2}` names `1+:2`. A failing length has nothing after
		// it and is named on its own.
		SubstringErrorNamesTheWholeRange: true,
		// An operand failure is two sentences here, and which one is said
		// turns on whether the expression ran out or found something it
		// could not use: `$((1+))` against `$((%))`.
		ArithOperandExpected: "arithmetic syntax error",
		// `++` on something that cannot be assigned to is about the
		// assignment rather than about the operator, and the operator is not
		// in the sentence. Measured 2026-09-14: `$(( 1++ ))`, `$(( 1-- ))`
		// and `$(( ++1 ))` all draw it, where bash and dash answer the last
		// of those with 1 (#2420).
		ArithIncrementNeedsAPlace: "assignment requires lvalue",
		ArithExpressionRanOut:     "more tokens expected",
		ArithOperatorExpected:     "arithmetic syntax error",
		ArithUnmatchedCloseParen:  "unbalanced parenthesis",
		ArithColonInAGroup:        "unbalanced parenthesis",
		// A stray `:` is the one construct this shell writes back to front:
		// the byte, the reason, and then the expression after a ` - `, where
		// every other math complaint it makes is `<expression>: <reason>`.
		// Measured 2026-09-12 over every printable byte — `:` is the only
		// one (#2224).
		ArithColonWithoutQuestionLine: ":: invalid character in expression - %[1]s",
		// A conditional with no `:` says so, and so does one with no value
		// after the `?` — this shell reports the colon it is still waiting
		// for rather than the value. A missing *else* is the ordinary end of
		// input, so ArithConditionalElse stays empty.
		ArithConditionalColon: "':' expected for '?' operator",
		ArithConditionalThen:  "':' expected for '?' operator",
		// A digit the base does not have is the same sentence.
		DigitTooGreatForBase: "arithmetic syntax error",
		// The same sentence for a base outside 2..64: `$(( 1#0 ))` is
		// ` 1#0 : arithmetic syntax error` here, as everything else is.
		ArithInvalidBase:    "arithmetic syntax error",
		ArithRecursionLimit: "recursion too deep",
		// The two math-function sentences, and they blame different extents
		// — which is the whole of why each takes the verb it does. Measured
		// 2026-09-13 on ksh93u+ 2012-08-01:
		//
		//	$(( nosuchmf(1) ))           nosuchmf(1) : unknown function
		//	$(( 1 + nosuchmf(1) + 2 ))   nosuchmf(1) + 2 : unknown function
		//	$((nosuchmf(1)))             nosuchmf(1): unknown function
		//	$(( 1 ? nosuchmf(1) : 2 ))   nosuchmf(1) : 2 : unknown function
		//	$(( atan(1,2) ))              atan(1,2) : function has wrong
		//	                             number of arguments
		//	$((atan(1,2)))               atan(1,2): function has wrong number
		//	                             of arguments
		//
		// A name it does not know is blamed from that name to the *end of
		// the expression*, so what stands in front of the call is cut off
		// and the blank before the `))` is kept. A count it will not take is
		// blamed on the expression entire, blanks at both ends included.
		// Both are complete sentences of their own: the `: ` here is this
		// shell's, not ArithError's, because neither reaches that wrapper.
		//
		// Every other math complaint this shell makes goes the ordinary way
		// — ` sqrt() : arithmetic syntax error`, ` sqrt(1/0) : divide by
		// zero` — so the pair above is the exception and not the rule.
		MathFunctionUnknown:                  "%[2]s: unknown function",
		MathFunctionArgumentCount:            "%[2]s: function has wrong number of arguments",
		MathFunctionNoArgumentIsASyntaxError: true,
		// Except for the `@` operator family, the one bad substitution ksh93
		// defers to run time — measured, `${x@Q}` in a branch never taken is
		// silent — and when reached it is reported as a bad substitution
		// after all, not with the parse wording above.
		// The whole word as it was written, quotes and all: `echo
		// "[${x@QQ}]"` is refused as `"[${x@QQ}]": bad substitution` and
		// `echo pre${x@QQ}post` as `pre${x@QQ}post: bad substitution`, so
		// what is named is the source of the word rather than the `${…}`.
		BadSubstitutionAtRun: "%[1]s: bad substitution",
		// This shell names neither the parameter nor the operator: the whole
		// word is blamed, `${@:=abc}: bad substitution`. Measured on the
		// shapes that separate a word from an expansion — `x${@:=abc}y`,
		// `"${@:=abc}"` and `a"${@}"b"${@:=abc}"c` are each named entire,
		// which is the same subject BadSubstitutionNames records for the
		// sentence beside it (#1541).
		AssignThroughExpansionBadName: "%[2]s: bad substitution",
		BadSubstitutionNames:          interp.NamesTheWholeWord,
		FunctionNameInvalid:           "%[1]s: invalid function name",
		FunctionNameDiscipline:        "%[1]s: invalid discipline function",
		NamespaceNameInvalid:          "%[1]s: is not an identifier",
		NamespaceNameNotAVariable:     "%[1]s: invalid variable name",
		NamespaceNameSubscripted:      "%[1]s: cannot be an array",
		// A parse failure by every other measure, and 1 rather than this
		// dialect's syntax-error status.
		ForNameStatus:     1,
		ForName:           "%[1]s: invalid variable name",
		SyntaxErrorStatus: 3,
		// The status is never reached — a file `.` cannot open ends the script
		// here — but the wording is, and it names the operand and the reason in
		// brackets rather than after a colon.
		DotCannotOpen:          ".: %[1]s: cannot open [%[2]s]",
		DotNoOperandUnprefixed: true,
		// The reason this shell gives for text that is not a number, and it
		// is the same one it gives for an expression it cannot parse:
		// measured 2026-09-11, `x=1abc; $((x+1))` and `x="1 2"; $((x+1))`
		// are both `arithmetic syntax error`.
		//
		// A reason and nothing else, which is the field's contract:
		// ArithError above supplies the text being blamed, and this sentence
		// carrying a `%[1]s` of its own named it a second time — `$((1e3abc))`
		// was `1e3abc: 1e3abc: arithmetic syntax error` against ksh93's one
		// naming (#2767). Only a numeral whose *leading* part reads and whose
		// tail does not reaches this field here, which is why the doubling
		// took a shape as particular as `1e3abc` to see: every other
		// unreadable literal is worded through DigitTooGreatForBase.
		//
		// It said `parameter not set` until #1629, which is the sentence a
		// *name-shaped* value earns — and it earns it by being looked up and
		// found unset, not by failing to be a number. Now that the lookup
		// really happens (Semantics.ArithRecursedNameMustBeSet) the stand-in
		// is not merely unnecessary: it was answering the wrong sentence for
		// every value that is no name at all.
		InvalidNumber: "arithmetic syntax error",
		// No name in front of it and no `.:` either: ksh93 prints a usage
		// line bare, the same way it prints `kill`'s.
		DotNoOperand:       "Usage: . [ options ] name [arg ...]",
		DotNoOperandStatus: 2,
		// The reason goes in brackets, as it does for `.`.
		// A command word names no builtin; `exec` names itself.
		CannotExecute:     "%[1]s: cannot execute [%[2]s]",
		ExecCannotExecute: "exec: %[1]s: cannot execute [%[2]s]",
		// Not "cannot execute": ksh93 distinguishes a missing command from one
		// that will not run, and only the second gets the brackets.
		ExecNotFound:           "exec: %[1]s: not found",
		GetoptsBadOption:       "-%[1]s: unknown option",
		GetoptsMissingArgument: "-%[1]s: argument expected",
		GetoptsNumericArgument: "-%[1]s: numeric argument expected",
		// `getopts` is the one builtin whose complaint here carries no line.
		// Every other diagnostic this shell writes names a location — either
		// `file: line N:` or `file[N]:` — and these three write the script's
		// path and then the message, on the script route and on `-c` and
		// standard input alike, where the name is the shell's own.
		GetoptsNamesNoLine: true,
		CdCannotChange:     "cd: %[1]s: [%[2]s]",
		// And a refused operand that starts by climbing is named as the
		// path it climbs to (#6091). See
		// interp.Diagnostics.CdNamesALeadingDotDotFromTheDirectory.
		CdNamesALeadingDotDotFromTheDirectory: true,
		// One message for both, where bash names which variable was missing.
		CdHomeNotSet: "cd: bad directory",
		// The same sentence for an empty operand and for a HOME set to
		// nothing, which is what makes this shell's answer one rule.
		CdEmptyOperand: "cd: bad directory",
		// A third operand to the substitution form writes the usage block
		// and no sentence of its own, at the usage status.
		CdTooManyOperandsShowsUsage: true,
		CdTooManyOperandsStatus:     2,
		// `cd old new` where old is not in the current directory's path.
		// The operand is not named.
		CdBadSubstitution: "cd: bad substitution",
		CdOldpwdNotSet:    "cd: bad directory",
		// A warning and not a refusal: `%T` still writes the current time
		// after it, and only the status says anything went wrong.
		PrintfBadDateOperand:      "printf: warning: invalid argument of type T",
		PrintfBadVerb:             "printf: %[1]s: unknown format specifier",
		PrintfCountNameIsAnArray:  "printf: %[1]s: cannot be an array",
		PrintfArithOperandFailure: "printf: %[1]s",
		// And a second line after it, naming the conversion character
		// rather than the operand — with the status split that comes with
		// it: a reading that failed reports 1 and an expression that
		// failed reports 0 (#2765). See Diagnostics.PrintfArithArgumentType
		// for the seventeen operands this was measured over and the two
		// that do not follow.
		PrintfArithArgumentType: "printf: warning: invalid argument of type %[1]s",
		// And a number the *conversion* cannot hold, which is a separate
		// complaint from a reading that overflowed: `printf '%f'` of the
		// same operand is silent here.
		PrintfIntegerOverflow:     "printf: warning: %[1]s: overflow exception",
		PrintfBadOption:           "printf: %[1]s: unknown option",
		TrapConditionRequired:     "trap: condition(s) required",
		PrintfBadOptionShowsUsage: true,
		UmaskBadMask:              "umask: %[1]s: bad number",
		// The name leads and the builtin follows it, which is the reverse of
		// everyone else — and unprefixed.
		AliasNotFound:              "%[2]s: %[1]s not found",
		AliasNotFoundUnprefixed:    true,
		AliasInvalidName:           "%[1]s: %[3]s: invalid alias name",
		AliasInvalidNameUnprefixed: true,
		UnaliasUsage:               "Usage: unalias [-a] name...",
		UnaliasUsageUnprefixed:     true,
		UmaskBadSymbolicMode:       "umask: %[1]s: bad format",
		UmaskBadOption:             "umask: %[1]s: unknown option",
		UmaskUsage:                 "Usage: umask [-S] [mask]",
		UmaskUsageUnprefixed:       true,
		LetNoExpression:            "Usage: let [ options ] [expr ...]",
		LetNoExpressionStatus:      2,
		LetNoExpressionUnprefixed:  true,
		// `ulimit -Z` is `ulimit: -Z: unknown option` here, with the usage
		// line under it and status 2 — the same shape every other bad
		// option in this dialect takes. It had been the string `not
		// supported`, which is the text this shell writes in the *-a
		// listing* for a resource the platform has no limit for; the two
		// are different sentences about different things and the listing's
		// had been pasted here. Nothing caught it because the field takes
		// the letter as its one verb and that copy had no verb in it at
		// all, so the letter the reader has to change was never printed.
		UlimitBadOption: "ulimit: -%[1]s: unknown option",
		UlimitBadNumber: "ulimit: %[1]s: parameter not set",
		// ksh93 names the operand as written and brackets the reason.
		UlimitCannotChange: "ulimit: %[2]s: limit exceeded [%[3]s]",
		BuiltinBadOption:   "%[1]s: %[2]s: unknown option",
		BadOptionNaming:    interp.BadOptionWholeWord,
		// `ls=/bin/ls`: ksh93's hash is `alias -t`, so its listing is the
		// alias shape — which is zsh's too, by a different road.
		HashListing: interp.HashListingNameEqualsPath,
		// `wait` names the builtin and the process id when the child it
		// reaped was ended by a signal — its own sentence, and not the
		// general one this shell writes for a foreground command a signal
		// killed. Measured 2026-09-17: `wait: <pid>: Terminated` then 271,
		// and `wait: <pid>: User signal 1` then 286 (#3392).
		WaitSignalNotice: "wait: %[1]d: %[2]s",
		WaitBadJob:       "wait: %[1]s: Arguments must be %%job, process ids, or job pool names",
		WaitBadJobStatus: 1,
		// ksh93 has `--version` here, which this shell does not.
		UnimplementedOptionLetters: map[string]string{
			// `set` letters ksh93 has and this shell does not: -b job
			// notices, -k assignment-anywhere, -r restricted, and -s
			// sorting the positional parameters. Measured 2026-09-05 by
			// asking ksh93 for every letter of the alphabet in both cases
			// and both signs.
			//
			// `-B` and `-p` have left this sentence without leaving the
			// string, the drift #3088 swept for: brace expansion is built
			// and `set -B` is silently 0, and `-p` is refused under its
			// *name* rather than through this table. A comment naming a
			// letter as missing is read the way the string is.
			// `-A` has left this list: it assigns an array and is
			// implemented, in Semantics.SetArrayLetter.
			// `-t` is not here: this shell really does stop after one
			// command, and the letter is the only spelling it has for the
			// option — see Semantics.SetHasTheTLetter.
			// `H` left this list in #3093, when the expander behind it was
			// built: ksh93's `-H` is `set -o histexpand`, measured — `set -o`
			// there lists `histexpand off` and the letter moves that row —
			// and a letter refused while the name is wired would refuse what
			// the name grants.
			// `G` left it in #3152 for the same reason and by the other
			// road: it is `set -o globstar`, and the name is now wired to the
			// walk, so the letter goes through the dialect's own letter table
			// above. A letter left here while its name moves is the paired
			// tables drifting apart, which is the drift #3088 swept for.
			// `s` left it when the sort was built: Semantics.
			// SetSLetterSortsTheOperands.
			// `r` left it in #4205, when this shell's restricted mode was
			// built: the letter enters the mode and `set +r` leaves it again,
			// so a letter refused here would refuse what
			// Semantics.SetHasTheRestrictedLetter grants — the pairing `-t`,
			// `-B`, `-H`, `-k` and `-G` have each broken once.
			"set": "b",
			// ksh93 answers --version on most builtins, and has its own
			// letters for these two.
			"wait": "-",
			// What is left of read's letters: compound -C, -S's csv
			// splitting and -v's default text. `-p` is implemented: it
			// reads the coprocess `cmd |&` started, and is
			// ReadNoCoprocess's wording when none is running.
			"read": "-CSv",
			"type": "-qv",
			// `jobs -n` has left this list: the record of what the shell
			// has already reported is on the job now, and the letter is in
			// Semantics.JobsOptions with
			// JobsListsWhatChangedSinceTheLastReport deciding what it means
			// (#3390).
			// typeset's letters this engine does not hold: the floats'
			// -F, padding and alignment, mappings and the rest of its usage
			// line.
			//
			// `-n` has left this list: the **name reference** is built
			// (#2553), under this word and under `nameref`, and
			// interp/nameref.go is the whole of it.
			//
			// `-f` has left this list — the function listing is built
			// (#1494). `-t` has not: on a `-f` line it *traces* a function,
			// which this shell does not do, and a letter taken and dropped
			// would read as one that worked — `typeset -ft f` writing the
			// body is the opposite of the silence ksh93 answers with.
			//
			// `-u` is not here and cannot be: it is the upper-case
			// attribute, which this shell has, and only its meaning *on a
			// `-f` line* is missing — there it marks a name to be read from
			// `$FPATH`. It is refused in that position alone, through
			// UnimplementedOptionLettersOnAFunctionLine below.
			//
			// `-T` has left this list too, and only half of it is built:
			// the letter names a type here, and every form of it but the
			// *definition* is the silence that shell answers with — see
			// Semantics.DeclareTypeLetter. The definition is a compound
			// value (#2620), and interp/declaretype.go goes on saying the
			// letter is missing for that one shape, in this table's own
			// sentence.
			//
			// `-H` has left it outright, and it is *not* the letter zsh
			// spells the same way: here it is an inert attribute that is
			// recorded and said back — `typeset -H h=hid` lists as `typeset
			// -H h=hid`, value and all — where zsh's withholds the value.
			// See Semantics.DeclareHideValueLetter and
			// interp/declarehide.go. The lower-case `-h` stays: it takes a
			// *string* argument here (`[-h string]` in the usage block) and
			// is neither zsh's hide-in-scope nor anything this shell does.
			//
			// `-C` has left it as well: the compound-variable letter is
			// built, and it is the declaration half of the kind `c=(a=1)`
			// makes — see interp/compoundvariable.go (#2620).
			// `-L`, `-R` and `-Z` have left this list in #2859: the three
			// width letters are built, and so is this column's own reading
			// of them — the fill riding on a justification, the last
			// justification written winning, and the padded text on the
			// store. See interp/fieldwidth.go.
			"typeset": "-bsSX",
			// **The three entries below are reached only through
			// interp.Runner.Register.** `functions`, `integer` and the
			// `nameref` wording further down name words this shell has as
			// *aliases* rather than builtins — see Register, where the five
			// of them are unregistered — so a script reaches `typeset`'s
			// entry above and never these (#3371). They are kept, and
			// checked against `typeset`'s by integer_test.go, because an
			// embedder may put the builtin back under the name and a table
			// that had rotted in the meantime would answer for a shell this
			// is not.
			//
			// `functions` is `typeset -f` under a second name, so the
			// letters it is missing are read off its own set: `-t` traces a
			// function and `-u` marks one to be read from `$FPATH`, both of
			// which ksh93 takes there and this shell does not do, and `-M`
			// is a character mapping rather than zsh's math facility.
			//
			// The alias is what a script meets, and since #3371 it is the
			// **only** thing it meets: `functions` after `unalias functions`
			// is `not found` at 127 here exactly as it is on ksh93u+, so
			// this entry is no longer reachable from a script at all. The
			// line a script writes is `typeset -f -u`, and that is refused
			// by the two tables under `typeset`. Kept all the same, for the
			// reason given at the head of this table. `-F`
			// and `-m` are deliberately absent: measured, `functions -F`
			// and `functions -m` are the usage line on ksh93u+, so that
			// shell has not got them either and "unknown" is the truth.
			// See #2192.
			// `-t` and `-u` have left this list: they are the two marks a
			// `-f` line puts on a function and are built since #2192 — see
			// fpath.go. `-M` is a character mapping rather than zsh's math
			// facility and is what is left, along with the letters below.
			"functions": "",
			// `integer` reads typeset's letters, so it is missing exactly
			// the ones typeset is missing — including the `--version` this
			// shell answers on both names.
			// `integer` is missing exactly what `typeset` is missing, with
			// one letter of its own: `-f` is not on this list because it is
			// not *unimplemented* — the function listing is built (#1494)
			// and `typeset -f` uses it. It is simply not a letter this word
			// takes. Measured 2026-09-12, `integer -f w=1` is the only
			// letter of typeset's grammar that ksh93u+ refuses under the
			// second name, and it refuses it with the usage line alone.
			//
			// `-T` is the second of those, found when the letter was
			// measured for `typeset`: `integer -T TS ts` is that same usage
			// block at 2 where `typeset -T TS ts` is a silent 0, because the
			// word already carries a type and the letter has nothing left to
			// name. So it is not *unimplemented* under this name and leaves
			// this list with the one above it.
			//
			// `-H` leaves it with the one above too, and by the same route:
			// the letter is built, and `integer -H n=5` is the usage block
			// at 2 because the word already carries the integer attribute
			// and the two are exclusive — measured, `typeset -iH n=5` is
			// that same block. Refused for the conflict rather than for the
			// letter, which is what interp/declarehide.go says.
			//
			// `-C` leaves this list with the one above it, for the reason
			// every letter here shares one: `integer` reads typeset's whole
			// grammar.
			// `-L`, `-R` and `-Z` leave this list with the one above it,
			// and under this word they are not even reachable: measured
			// 2026-09-18, `integer -L 5 a=ab` is typeset's usage block at 2,
			// because the word already carries the integer attribute and
			// the two are exclusive — see
			// Semantics.WidthLettersExcludeTheIntegerLetter. Refused for the
			// conflict rather than for the letter, exactly as `-H` is.
			"integer": "-bsSX",
		},
		// `-u` on a `-f` line, which is the one letter that cannot go in
		// the list above: it is also the upper-case attribute, and this
		// shell has that — `typeset -u v=abc` is `ABC`. Only its meaning
		// under `-f` is missing, where it marks a name whose body is read
		// from `$FPATH` the first time it is called.
		//
		// Refused rather than left to fall through, because falling through
		// is not silence: the line reached the *listing* instead, so
		// `typeset -fu nm` was a silent status 1 — a listing of a function
		// that is not there — where ksh93 marks the name and is 0. A wrong
		// status in silence is the worst of the three answers available,
		// and an honest refusal is the best one until the search exists.
		// `autoload` is the same line under an alias (`alias
		// autoload='typeset -fu'`), so it is refused too and by the same
		// sentence.
		//
		// `-t` is not here: it is in the list above, under `typeset`, and
		// belongs there because this shell has no tracing on a variable
		// line either.
		//
		// The remaining half of #2192 is the `$FPATH` search itself, plus
		// the ksh93 rendering of a marked name — `typeset -f nm` writes
		// `typeset -fu nm`, a declaration with no body, where the
		// Runner.SetUndefinedFunctions seam hands back a *block*.
		// Nothing is left here: `-u` reads a body from `$FPATH` and `-t`
		// traces, and both are built since #2192. The table stays because
		// the *position* is the distinction it exists for — a letter this
		// shell has on a variable line and not on a function one — and the
		// next such letter goes here rather than into a second table.
		UnimplementedOptionLettersOnAFunctionLine: map[string]string{},
		// ksh93's one sentence for a dead -u descriptor, the number not
		// named; the non-number wordings per letter are not modeled yet, so
		// those fall back to the substrate's.
		// `set -A` with no name says which operand is missing, and prints
		// set's usage under it — measured, `set: -A: name argument expected`.
		SetArrayNeedsAName: "set: %[1]s: name argument expected",
		// And `set -A ro q` over a frozen name names the builtin where a
		// plain assignment to the same name does not: `set: ro: is read
		// only` against `ro: is read only`.
		ReadonlyVariableInDeclaration: "%[2]s: %[1]s: is read only",
		// And `read`, which names itself in its builtin location as `set`
		// does — and then calls itself a warning, which nothing else in the
		// panel does. See ReadonlyVariableInRead.
		// And `getopts`, whose refusal of one of its names is located as a
		// builtin's and names `$0` where the builtin's name goes: `w1.sh[1]:
		// w1.sh: o: is read only`. See GetoptsRefusalNamesTheScript (#6563).
		GetoptsRefusalNamesTheScript: true,
		ReadonlyRefusalNamesBuiltin: map[string]bool{
			"set": true, "read": true, "getopts": true,
			// And `let`, measured 2026-09-18: `readonly x=1; let x=2` is
			// `<file>[2]: let: x: is read only` at 1, where the same refusal
			// raised by `(( x=3 ))` on the next line is
			// `<file>: line 4: x: is read only` — the language's own
			// location and no builtin in it. So it is this builtin's
			// sentence and not the arithmetic's (#3568).
			"let": true,
			// And the three declaration utilities, for an operand the
			// utility reads itself. Measured 2026-10-31 on ksh93u+, `-c`:
			// `readonly b=1; typeset 'b=2'` is `typeset: b: is read only`
			// where `typeset b=2` is `b: is read only`, and the same split
			// holds under `export` and `readonly`, for an element and a
			// table's key, and for an operand that came from an expansion
			// (`x=b=2; typeset $x`). The noun is the route and not the
			// name: an assignment word is stored by the shell ahead of the
			// utility (interp/declarationinturn.go), so its refusal is the
			// shell's and names nothing — including where this engine
			// leaves that store to the utility, which
			// Runner.operandWrittenAsAnAssignment is for (#7188).
			"typeset": true, "export": true, "readonly": true,
		},
		ReadonlyVariableInRead: "%[2]s: warning: %[1]s: is read only",
		// And the array `read -A` fills, which is not called a warning. See
		// ReadonlyVariableInReadArray (#6811).
		ReadonlyVariableInReadArray: "%[2]s: %[1]s: is read only",
		// And a store refused inside an operand's subscript is the
		// builtin's, whichever builtin: `read "x[r=5]"` is `read: r: is read
		// only`. See ReadonlyRefusalInAnOperandsSubscriptNamesTheBuiltin
		// (#7628).
		ReadonlyRefusalInAnOperandsSubscriptNamesTheBuiltin: true,
		// A frozen table's element named on three routes. See
		// FrozenElementRefusalNamesTheElement (#6734, #6774, #6775).
		FrozenElementRefusalNamesTheElement: true,
		// A store under a table's empty key, and only under `set -x`. See
		// interp.Diagnostics.EmptyTableKeyTraced (#6609).
		EmptyTableKeyTraced: "warning: adding empty subscript",
		// And unlocated when `getopts` makes the store. See
		// interp.Diagnostics.EmptyTableKeyTracedFromGetoptsIsUnlocated.
		EmptyTableKeyTracedFromGetoptsIsUnlocated: true,
		// And an arithmetic command is traced with its subscripts' quotes
		// taken off. See interp.Diagnostics.TraceArithSubscriptQuotesRemoved.
		TraceArithSubscriptQuotesRemoved: true,
		// A failed history substitution names what was *typed* here, where
		// bash names the modifier it rewrote the line into: measured
		// 2026-09-15 through a pseudo-terminal, `^hello^goodbye^` against a
		// line without `hello` is `ksh: ^hello^goodbye^: substitution
		// failed`. The event-not-found wording is bash's and stays at the
		// fallback.
		HistorySubstitutionFailed: "%[2]s: substitution failed",
		// And `typeset` names itself for a refused *removal*. Measured
		// 2026-09-07: `typeset +r x` is `<script>[2]: typeset: x: is read
		// only` where `typeset x=2` on the same name is `<script>: line 2:
		// x: is read only`. That second line is an assignment word's,
		// refused before the utility runs, which is why the first table
		// holds the same three words now — see its entry above (#7188).
		//
		// And `readonly` and `export` for the one attribute refusal they
		// make: an element declared past the first over a frozen name that
		// holds nothing, `readonly x[1]; readonly x[2]`, is `readonly: x: is
		// read only` and `readonly x; export x[2]` is `export: x: is read
		// only`, measured 2026-10-16 (#6536).
		ReadonlyAttributeRefusalNamesBuiltin: map[string]bool{"typeset": true, "readonly": true, "export": true},
		ReadBadFileDescriptor:                "read: bad file unit number [Bad file descriptor]",
		// And a number that is not one names the letter, not the word, with
		// the usage under it — see Diagnostics.ReadBadNumberUsageLetters.
		ReadBadDescriptorSpec:     "read: -%[2]s: numeric fd argument expected",
		ReadBadCount:              "read: -%[2]s: numeric count argument expected",
		ReadBadNumberUsageLetters: "unN",
		ReadFromAClosedDescriptor: "read: bad file unit number",
		// A quoted printf operand that is not one character is warned about.
		PrintfCharConstantWarning: "printf: warning: %[1]s: invalid character constant",
		// `--version` where a builtin's options stand writes the builtin's
		// own version line on standard error at 2. Measured 2026-10-04 on
		// ksh93u+ 2012-08-01, `NAME --version`, for the builtins that are
		// not special — those end the script over a usage error, which is a
		// question this table does not ask.
		// And `X` on a line of functions is a usage error. See the field.
		UsageOnlyLettersOnAFunctionLine: map[string]string{"typeset": "X"},
		BuiltinVersion: map[string]string{
			"builtin": "  version         builtin (AT&T Research) 2010-08-04",
			"cd":      "  version         cd (AT&T Research) 1999-06-05",
			"command": "  version         command (AT&T Research) 2003-08-01",
			"getopts": "  version         getopts (AT&T Research) 2005-01-01",
			"kill":    "  version         kill (AT&T Research) 2012-04-13",
			"print":   "  version         print (AT&T Research) 2008-11-26",
			"printf":  "  version         printf (AT&T Research) 2009-02-02",
			"pwd":     "  version         pwd (AT&T Research) 1999-06-07",
			"read":    "  version         read (AT&T Research) 2006-12-19",
			"sleep":   "  version         sleep (AT&T Research) 2009-03-12",
			"umask":   "  version         umask (AT&T Research) 1999-04-07",
			"wait":    "  version         wait (AT&T Research) 1999-06-17",
			"whence":  "  version         whence (AT&T Research) 2007-04-24",
		},
		// ksh93 calls the coprocess the query process, and `read -p` with
		// none running says so — the only reachable answer here, this
		// grammar having no `|&`.
		ReadNoCoprocess: "read: no query process",
		// And a second `cmd |&` while one is still running is sited at the
		// last statement the shell entered rather than at the operator.
		// Measured over thirteen shapes on 2026-09-18; the rows are in the
		// field's own doc comment, and the shortest of them is `cat |&`
		// twice and nothing else, which ksh93 blames on line 1.
		CoprocessAlreadyRunningNamesTheLastStatementEntered: true,
		// ksh93's `type` is `whence -v`, and a refused option says so —
		// measured with `type -t echo`, whose complaint and usage line both
		// name `whence`.
		// ksh93's `type` is `whence -v`, and its `integer` is `typeset` — the
		// second name is a spelling and the builtin says so, both in the
		// complaint and in the usage line under it. Measured with
		// `integer -Q w=1`, whose two lines name typeset throughout.
		// A function said back, in the two spellings this shell tells
		// apart. The body starts at its own `{`, laid out by FunctionLayout,
		// so the header is the name and the join: `f(){ :; }` and `function
		// g { typeset x=1; }`. Measured 2026-09-12 on ksh93u+ through
		// `od -c`.
		//
		// Keeping the keyword is not cosmetic here. `typeset` declares a
		// local in a keyword body and assigns the global in a parenthesised
		// one — Semantics.TypesetLocalNeedsKeywordFunction — so the two
		// spellings are two programs, and `eval "$(functions g)"` has to
		// give back the one it was handed (#1494, #1406).
		FunctionListingHeader:        "%[1]s()%[2]s",
		FunctionListingKeywordHeader: "function %[1]s %[2]s",
		// And `whence -v` says what a name still waiting for its body is,
		// which is neither a function nor nothing: measured, `typeset -fu
		// zz; whence -v zz` is `zz is an undefined function`.
		TypeUndefinedFunction: "%[1]s is an undefined function",
		// And a name still waiting for a body is a *declaration* and not a
		// listing at all: measured, `typeset -fu nm; typeset -f nm` is
		// `typeset -fu nm` with no header and no braces. See fpath.go.
		UndefinedFunctionListing: "typeset -fu %[1]s",
		// Both headers are the fallback rather than the ordinary path now:
		// what this shell really writes is the definition's own source text,
		// terminator and all, and the parser keeps it — see
		// syntax.Dialect.FunctionDefinitionIsSourceText. The headers still
		// answer for a function whose declaration carries no text: one built
		// by an embedder, and one this shell is still waiting to read a body
		// for (#2610).
		FunctionListingIsSourceText: true,
		// And the names-only listing keeps the same distinction with
		// punctuation instead of a word: measured, `f() { :; }; function g
		// { :; }; typeset +f` writes `f()` and then `g`.
		FunctionNameListing:        "%[1]s()",
		FunctionNameListingKeyword: "%[1]s",
		BuiltinComplaintName: map[string]string{
			"type": "whence", "integer": "typeset", "functions": "typeset",
			// `nameref` is `typeset -n` under a second word, and its
			// complaints say so: measured 2026-09-15, `nameref 1x=v` is
			// `typeset: 1x=v: is not an identifier` — the *other* word's
			// name, which is what says the spelling is a front rather than a
			// builtin of its own.
			"nameref": "typeset",
		},
		// Two wordings, split between `export` and the other two, and the
		// operand quoted back as given.
		// `typeset -h` with nothing behind it, which is the one refusal that
		// letter has here.
		DeclareHideStringMissing: "%[1]s: -h: string argument expected",
		// And the export *letter* brings export's sentence with it:
		// `typeset -x 3` is `is not an identifier` where `typeset -r 3` is
		// `invalid variable name`. See
		// Diagnostics.ExportLetterTakesExportsBadName.
		ExportLetterTakesExportsBadName: true,
		// And a dotted operand that carries a value is the one bad name this
		// shell does not put its builtin in front of: `export .foo=1` is
		// `.foo=1: is not an identifier` where `export .foo` and `export
		// 1x=v` both say `export:`. See
		// Diagnostics.BadNameOfADottedOperandWithAValue.
		BadNameOfADottedOperandWithAValue: "%[2]s: is not an identifier",
		BuiltinBadName: map[string]string{
			"export":   "%[1]s: %[2]s: is not an identifier",
			"readonly": "%[1]s: %[2]s: invalid variable name",
			// `set -A 1bad v` — the array letter's name operand, and it
			// takes readonly's wording rather than export's.
			"set":   "%[1]s: %[2]s: invalid variable name",
			"unset": "%[1]s: %[2]s: invalid variable name",
			// `getopts` is the one bad-name refusal here that leaves the
			// builtin out of its own sentence, and it carries no line
			// number either: measured 2026-09-18, `getopts x 1bad -x` is
			// `<file>: 1bad: invalid variable name` at 1 where `unset 1bad`
			// on the same line is `<file>[N]: unset: 1bad: invalid variable
			// name`. See BuiltinBadNameNamesTheShellAlone (#3555).
			"getopts": "%[2]s: invalid variable name",
			// `printf` reaches this only through `%n`, whose operand is
			// the one name this shell's `printf` takes: measured
			// 2026-09-26, `printf 'abc%n' '1bad'` is `printf: 1bad:
			// invalid variable name` at 1, and there is no `-v` here for
			// the entry to be about. A subscripted operand is a sentence
			// of its own — see PrintfCountNameIsAnArray.
			"printf": "%[1]s: %[2]s: invalid variable name",
			// `typeset ':'` and `typeset 1x`, both `invalid variable name`
			// and both fatal. `integer` reaches this entry rather than one of
			// its own, because this shell's `integer 1x` calls itself
			// `typeset` — see BuiltinComplaintName above.
			"typeset": "%[1]s: %[2]s: invalid variable name",
			// And the second spelling of that word takes the same wording,
			// keyed by what the script wrote rather than by what the
			// complaint calls it: the table is read before the rename above
			// is applied, so a missing entry here would fall back to the
			// substrate's sentence under ksh93's name.
			//
			// The real shell is one word apart on this line — `typeset -n
			// 1x=v` is `is not an identifier` there where the plain `typeset
			// 1x=v` is `invalid variable name`, a wording the `n` letter has
			// to itself. That is recorded rather than modeled: it would be a
			// per-letter bad-name wording, which is a table of its own for
			// one row.
			"nameref": "%[1]s: %[2]s: invalid variable name",
			// `read` takes readonly's wording too, and it names the part in
			// front of a prompt `?`: `read "1bad?p"` is `1bad`, and
			// `read "?p"` is the empty word the split left.
			"read": "%[1]s: %[2]s: invalid variable name",
		},
		// The `M` letter's two refusals — see
		// interp/declaremapping.go, where the letter names a character
		// mapping rather than zsh's math facility.
		DeclareUnknownMapping:    "%[1]s: %[2]s: unknown mapping name",
		DeclareMappingNeedsAName: "%[1]s: -M requires argument when operands are specified",
		// A name reference's two refusals. Measured 2026-09-15 on ksh93u+,
		// `env -i` with a scratch HOME:
		//
		//	typeset -n r=1bad    typeset: 1bad: invalid variable name
		//	typeset -n r=r       typeset: r: invalid self reference
		//
		// The first is this shell's ordinary bad-name sentence rather than
		// one of the letter's own, which is where it parts from bash — so it
		// is written out here rather than left to fall back, because the
		// substrate's fallback is bash's wording.
		NamerefBadTarget:     "%[1]s: invalid variable name",
		NamerefSelfReference: "%[1]s: invalid self reference",
		// And the third shape a target may take here, which the other
		// columns have no variables for: a **compound member path**. The
		// entry is the refusal of one whose base name is not there —
		// measured 2026-09-20, `typeset -n c=qq.b` is `typeset: qq.b: no
		// parent` at 1 with the script ending — and carrying it is what says
		// this dialect admits the shape at all. See
		// interp/namerefmember.go, where every row is.
		NamerefTargetHasNoParent: "%[1]s: no parent",
		// And a `{name}` redirection's: `echo {a.b}</dev/null` with `a`
		// unset, measured 2026-10-15 (#6591). See Runner.fdVarNameFailsFirst.
		NoParent: "%[1]s: no parent",
		// A `${!r}` over a reference with nothing to point at, which is the
		// one indirection refusal this shell makes: IndirectionYieldsName
		// sends the rest of that expansion somewhere else here, so the two
		// sentences beside this one in Diagnostics are bash's alone.
		// Measured 2026-09-17 on ksh93u+ 2012-08-01 from a script file under
		// `env -i`: `typeset -n u; echo "[${!u}]"` writes `u: no reference
		// name` and the script is over, at 1.
		IndirectionUnaimedReference: "%[1]s: no reference name",
		// The same words for every other way through an unaimed reference —
		// a read, a write to one of its members, a compound body, an
		// `unset` — which this shell refuses and bash answers with the
		// empty string. Measured 2026-09-20; the rows and the states that
		// stay silent are in Diagnostics.NamerefUnaimedUse.
		NamerefUnaimedUse: "%[1]s: no reference name",
		// A value that would aim a `function` body's own reference, named
		// like a global, at something of the call's own: measured 2026-12-27,
		// `x=5; function f { typeset -n x; x=x; }; f` (#7951). See
		// interp.Semantics.GlobalNamedReferenceAimsOnlyOutward.
		NamerefGlobalReachesALocal: "%[1]s: global reference cannot refer to local variable",
		// The one nameref sentence this shell and bash write identically,
		// measured on both: `r: reference variable cannot be an array`.
		NamerefCannotBeAnArray: "%[1]s: reference variable cannot be an array",
		// NamerefCircularWarning is deliberately empty and is not a gap: a
		// cycle is refused at the declaration here — see
		// Semantics.NamerefCycleIsRefused — and the one self reference this
		// shell takes, `typeset -n r=r` where the declaration makes a local,
		// is taken in silence: measured 2026-12-27 on ksh93u+ 2012-08-01,
		// `r=5; function f { typeset -n r=r; echo $r; }; f` writes `5` and
		// nothing on stderr (#7950).
		// `getopts` is the one bad-name refusal here that keeps neither the
		// builtin nor the line: `<file>: 1bad: invalid variable name`,
		// where `unset 1bad` is `<file>[N]: unset: 1bad: …`.
		BadNameRefusalHidesTheBuiltin: map[string]bool{"getopts": true},
		BadNameRefusalOmitsTheLine:    map[string]bool{"getopts": true},
		BuiltinBadNameKeepsValue:      true,
		BuiltinUsageUnprefixed:        true,
		// Three of this shell's builtins write their complaint bare, where
		// every other one of them carries the shell's name. Measured over
		// the whole set on ksh93u+ 2012-08-01; nothing the three have in
		// common explains it, so the list is the measurement (#2345).
		BuiltinComplaintUnprefixed: map[string]bool{
			"alias": true, "builtin": true, "pwd": true,
		},
		BuiltinUsage: map[string]string{ //nolint:gosec // G101: usage strings, not credentials
			"set": "Usage: set [-sabefhkmnprtuvxBCGH] [-A name] [-o[option]] [arg ...]",
			// The same usage block under the array letter, which is what
			// this shell prints for `set -A` with no name after it.
			"export":   "Usage: export [-p] [name[=value]...]",
			"readonly": "Usage: readonly [-p] [name[=value]...]",
			"read": "Usage: read [-ACprsSv] [-d delim] [-u fd] [-t timeout] [-n count] [-N count]\n" +
				"            [var?prompt] [var ...]",
			"trap": "Usage: trap [-p] [action condition ...]",
			// Two lines: the ordinary form and the substitution form, which
			// is this shell announcing that `cd old new` is a form rather
			// than a mistake.
			"cd": "Usage: cd [-LP] [directory]\n   Or: cd [ options ] old new",
			// Two spaces before the ellipsis, as written.
			"type": "Usage: whence [-afpqv] name  ...",
			// Three lines, exactly as the engine wraps them.
			"typeset": "Usage: typeset [-bflmnprstuxACHS] [-a[type]] [-i[base]] [-E[n]] [-F[n]] [-L[n]]\n" +
				"               [-M[mapping]] [-R[n]] [-X[n]] [-h string] [-T[tname]] [-Z[n]]\n" +
				"               [name[=value]...]\n" +
				"   Or: typeset [ options ] -f [name...]",
			// The same three lines under `integer`, which is what this shell
			// prints: the usage belongs to the builtin and not to the word
			// that reached it.
			"integer": "Usage: typeset [-bflmnprstuxACHS] [-a[type]] [-i[base]] [-E[n]] [-F[n]] [-L[n]]\n" +
				"               [-M[mapping]] [-R[n]] [-X[n]] [-h string] [-T[tname]] [-Z[n]]\n" +
				"               [name[=value]...]\n" +
				"   Or: typeset [ options ] -f [name...]",
			// And under `functions`, which is `typeset -f` again: measured,
			// `functions -Q` on ksh93u+ answers `typeset: -Q: unknown
			// option` with these same three lines under it, so both the
			// name in the complaint and the usage belong to the builtin
			// rather than to the word that reached it.
			"functions": "Usage: typeset [-bflmnprstuxACHS] [-a[type]] [-i[base]] [-E[n]] [-F[n]] [-L[n]]\n" +
				"               [-M[mapping]] [-R[n]] [-X[n]] [-h string] [-T[tname]] [-Z[n]]\n" +
				"               [name[=value]...]\n" +
				"   Or: typeset [ options ] -f [name...]",
			"wait": "Usage: wait [ options ] [job ...]",
			// The letters spelled out, unlike `wait`'s and `shift`'s, which
			// really do say "[ options ]". Measured with `jobs -Q`.
			"jobs":  "Usage: jobs [-lnp] [job ...]",
			"shift": "Usage: shift [ options ] [n]",
			"unset": "Usage: unset [-nfv] name...",
			// This engine spells the limits as one word rather than as a
			// letter each. Measured with `ulimit -Q`, which is the refusal
			// that had been printing its complaint with no usage under it.
			"ulimit": "Usage: ulimit [-HSalimits] [limit]",
			// The rest of the table, harvested a builtin at a time with a
			// letter none of them has. A builtin with no entry here printed
			// its complaint with nothing under it, which is the shape 51
			// corpus rows were failing on (#2345).
			"alias":    "Usage: alias [-ptx] [name[=value]...]",
			"unalias":  "Usage: unalias [-a] name...",
			"command":  "Usage: command [-pvxV] [command [arg ...]]",
			"builtin":  "Usage: builtin [-dls] [-f lib] [pathname ...]",
			"whence":   "Usage: whence [-afpqv] name  ...",
			"print":    "Usage: print [-enprsvC] [-f format] [-u fd] [string ...]",
			"umask":    "Usage: umask [-S] [mask]",
			"pwd":      "Usage: pwd [-LP]",
			"let":      "Usage: let [ options ] [expr ...]",
			"eval":     "Usage: eval [ options ] [arg...]",
			"exec":     "Usage: exec [-c] [-a name] [command [arg ...]]",
			"exit":     "Usage: exit [ options ] [n]",
			"return":   "Usage: return [ options ] [n]",
			"break":    "Usage: break [ options ] [n]",
			"continue": "Usage: continue [ options ] [n]",
			"getopts":  "Usage: getopts [-a name] opstring name [args...]",
			"hist":     "Usage: hist [-lnprs] [-e editor] [-N num] [first [last] ]",
			".":        "Usage: . [ options ] name [arg ...]",
			"bg":       "Usage: bg [ options ] [job ...]",
			"fg":       "Usage: fg [ options ] [job ...]",
			"disown":   "Usage: disown [ options ] [job ...]",
		},
		// `ulimit -a`, row for row as the engine writes it. Measured on
		// ksh93u+ 2012-08-01, the panel's build, on **both** kernels: macOS
		// arm64, and Debian bullseye's linux/arm64 package, which carries
		// that same version string where the ksh93u+m 1.0.4 of later Debians
		// is a different table. The layout is identical across the two — the
		// same twenty rows, the same order, the same labels, the same column
		// widths — so one table answers both and the rows below are where
		// the two kernels part.
		//
		// **`not supported` is this engine's sentence for a limit the kernel
		// lacks, not a row it does not have.** Five rows — locks, msgqueue,
		// nice, rtprio, sigpend — print the kernel's own number on Linux and
		// the sentence on macOS, which is what UlimitListingRow.Absent says
		// and what Fixed could not: the letter is read on both kernels,
		// where the other four columns drop the row and refuse the letter
		// outright (#2806, #3693). `swap` and `threads` are the two that
		// really are the engine's own answer — `not supported` on both
		// kernels — and stay Fixed.
		//
		// The pipe and socket buffers are the platform's pipe buffer rather
		// than a limit, and both print it: 512 on macOS and 4096 on Linux.
		// Neither can be written on either kernel, which is ReadOnly — the
		// number follows the platform and the refusal does not.
		//
		// A row that cannot be set is refused in this shell's own words with
		// the row's short name — `ulimit: msgqueue: is read only` at 1, for
		// a row labeled `message queue size (Kibytes)`, which is why the
		// name is written down beside the label. Where Linux has the limit,
		// the same letter sets it: `ulimit -x 100` is silent at 0 there, and
		// `ulimit -e 100` is the kernel's own refusal through
		// UlimitCannotChange rather than this one.
		UlimitListing: []interp.UlimitListingRow{
			{Prefix: "address space limit (Kibytes)  (-M)  ", Letter: 'M', Res: interp.ResourceAddressSpace, Scale: 1024},
			{Prefix: "core file size (blocks)        (-c)  ", Letter: 'c', Res: interp.ResourceCore},
			{Prefix: "cpu time (seconds)             (-t)  ", Letter: 't', Res: interp.ResourceCPUTime, Scale: 1},
			{Prefix: "data size (Kibytes)            (-d)  ", Letter: 'd', Res: interp.ResourceData, Scale: 1024},
			{Prefix: "file size (blocks)             (-f)  ", Letter: 'f', Res: interp.ResourceFileSize},
			{
				Prefix: "locks                          (-x)  ",
				Letter: 'x',
				Res:    interp.ResourceFileLocks,
				Scale:  1,
				Absent: "not supported",
				Name:   "locks",
			},
			{Prefix: "locked address space (Kibytes) (-l)  ", Letter: 'l', Res: interp.ResourceLockedMemory, Scale: 1024},
			{
				Prefix: "message queue size (Kibytes)   (-q)  ",
				Letter: 'q',
				Res:    interp.ResourceMessageQueues,
				Scale:  1024,
				Absent: "not supported",
				Name:   "msgqueue",
			},
			{
				Prefix: "nice                           (-e)  ",
				Letter: 'e',
				Res:    interp.ResourceSchedulingPriority,
				Scale:  1,
				Absent: "not supported",
				Name:   "nice",
			},
			{Prefix: "nofile                         (-n)  ", Letter: 'n', Res: interp.ResourceOpenFiles, Scale: 1},
			{Prefix: "nproc                          (-u)  ", Letter: 'u', Res: interp.ResourceProcesses, Scale: 1},
			{
				Prefix:   "pipe buffer size (bytes)       (-p)  ",
				Letter:   'p',
				Res:      interp.ResourcePipeBuffer,
				Scale:    1,
				ReadOnly: true,
				Name:     "pipe",
			},
			{Prefix: "max memory size (Kibytes)      (-m)  ", Letter: 'm', Res: interp.ResourceResidentSet, Scale: 1024},
			{
				Prefix: "rtprio                         (-r)  ",
				Letter: 'r',
				Res:    interp.ResourceRealtimePriority,
				Scale:  1,
				Absent: "not supported",
				Name:   "rtprio",
			},
			{
				Prefix:   "socket buffer size (bytes)     (-b)  ",
				Letter:   'b',
				Res:      interp.ResourcePipeBuffer,
				Scale:    1,
				ReadOnly: true,
				Name:     "sbsize",
			},
			{
				Prefix: "sigpend                        (-i)  ",
				Letter: 'i',
				Res:    interp.ResourcePendingSignals,
				Scale:  1,
				Absent: "undefined",
				Name:   "sigpend",
			},
			{Prefix: "stack size (Kibytes)           (-s)  ", Letter: 's', Res: interp.ResourceStack, Scale: 1024},
			{Prefix: "swap size (Kibytes)            (-w)  ", Letter: 'w', Fixed: "not supported", Name: "swap"},
			{Prefix: "threads                        (-T)  ", Letter: 'T', Fixed: "not supported", Name: "threads"},
			{Prefix: "process size (Kibytes)         (-v)  ", Letter: 'v', Res: interp.ResourceAddressSpace, Scale: 1024},
		},
		UlimitReadOnly:        "ulimit: %[1]s: is read only",
		PrintfUsage:           "Usage: printf [ options ] format [string ...]",
		PrintfUsageUnprefixed: true,
		TrapBadSignal:         "trap: %[1]s: bad trap",
		KillNoSuchProcess:     "kill: %[1]s: no such process",
		KillNotPermitted:      "kill: %[1]s: permission denied",
		KillInvalidSignal:     "kill: %[1]s: unknown signal name",
		KillNotAPid:           "kill: %[1]s: Arguments must be %%job, process ids, or job pool names",
		KillUsage:             kshKillUsage,
		// An unknown option is a usage error to ksh93 in both senses: it prints
		// the usage after the complaint, and it reports the usage status where
		// an unknown signal *name* reports 1.
		// One complaint per *character* of the word, then the usage block
		// once. That is this shell's option parser rather than anything
		// about `kill`: `kill -NOPE` is `-N`, `-O`, `-P`, `-E` and then the
		// block, at 2, and `kill -99x` repeats the `-9`. Measured
		// 2026-09-17 on ksh93u+ 2012-08-01 (#3167). The block left the
		// wording because it is written once however many lines came
		// before it.
		KillIllegalOption:          "kill: -%[1]s: unknown option",
		KillIllegalOptionPerLetter: true,
		KillIllegalOptionUsage:     kshKillUsage,
		KillMissingSignalArgument:  "kill: %[1]s: signame argument expected\n" + kshKillUsage,
		KillMissingNumberArgument:  "kill: %[1]s: numeric signum argument expected\n" + kshKillUsage,
		KillBadSignumIsAUsageError: true,
		// The listing spells both of this shell's differences from the
		// table it is reading: `IOT` for 6, where `kill -l 6` is `ABRT`,
		// and `SIG29` for the position it has no name for, where
		// `kill -l 29` is the bare number. Measured 2026-09-17 (#3536).
		KillListingUnnamedPosition:  "SIG%[1]d",
		SignalListingWritesTheAlias: true,
		KillUsageStatus:             2,
		KillBadOptionStatus:         2,
		KillUsageUnprefixed:         true,
		KillTargetUnprefixed:        true,
		// `[ -Q x -a -n x ]` is `[: x: unknown operator` here: the dash word
		// is an operand like any other, and the complaint names the second of
		// the two the primary is left with (#1290).
		TestUnknownLongOperator: interp.TestUnknownOperatorLeavesAnOperand,
		TestUnaryExpected:       "%[2]s: %[1]s: unknown operator",
		TestBinaryExpected:      "%[2]s: %[1]s: unknown operator",
		TestIntegerExpected:     "%[2]s: %[1]s: integer expected",
		// No TestTooManyArguments: this shell has no such sentence, and the
		// reading is why — it drops the words behind an expression instead
		// of counting them (Semantics.TestReadsOneExpressionOffTheOperands).
		// What it says about a list the grammar could not finish is below.
		TestIncorrectSyntax: "%[2]s: incorrect syntax",
		TestOperandExpected: "%[2]s: argument expected",
		TestMissingBracket:  "[: ']' missing",
		OptionListingHeader: "Current option settings",
		OptionListingWidth:  25,
		PlusOListsActive:    true,
		// Labeled lines, one figure each, and no children's times at all —
		// genuinely less information than the other three report.
		TimesLayout:   interp.TimesUserAndSystem,
		TimesDecimals: 2,
		// The `time` keyword's report is bash's shape with two decimals —
		// and a bare `time` reports the shell's own user and sys, no real,
		// where bash reports a run of nothing.
		TimeDecimals: 2,
		// The same variable and the same vocabulary as bash, byte for
		// byte; only the complaint about an unknown directive differs,
		// and it names the character alone.
		TimeFormatVariable:     "TIMEFORMAT",
		TimeFormatBadDirective: "%[2]s: bad format character in time format",
		TimeBare:               interp.TimeBareShellUserSys,
	}
	withPromptWordings(&d)
	return d
}

// withPromptWordings fills in what this shell writes about a parse failure at
// a **prompt**, which is each of the sentences above with the line taken out
// of it.
//
// Measured 2026-09-11 under `-i`, the shell's own path normalized:
//
//	if; then          ksh: syntax error: `;' unexpected
//	if true; then     ksh: syntax error: `then' unmatched
//	x='never closed   ksh: syntax error: `'' unmatched
//	v=$(echo hi       ksh: syntax error: `(' unmatched
//	echo one &&       ksh: syntax error: `end of file' unexpected
//	echo $((1+        ksh: syntax error: `(' unmatched
//	echo ${x@         ksh: syntax error: `newline' unexpected
//
// Every one of them names the line in a script and none of them do here, and
// this shell is the only one in the panel that carries the line *inside* the
// sentence — the other three put it in the location, where one field answers
// for all of their wordings at once. See interp.Diagnostics.PromptLocation.
//
// Each pair is built by one call so the two halves cannot drift: a prompt
// sentence written out beside its script sentence is a second copy to keep in
// step, and the rule relating them is exactly one clause.
func withPromptWordings(d *interp.Diagnostics) {
	d.SyntaxUnexpected, d.PromptSyntaxUnexpected = parseWording(3, "`%[1]s' unexpected")
	// An arithmetic command in a position the grammar has none for is named
	// by the `((` that opened it here, where bash and zsh name the expression
	// it held — see Diagnostics.SyntaxUnexpectedNamesTheOpener.
	d.SyntaxUnexpectedNamesTheOpener = true
	// A refused `<<<` or `<<-` is named `<<`, and a refused `{name}` in front
	// of a redirection is named by the byte 0x04. See the two fields
	// (#6528).
	d.SyntaxUnexpectedHereDocumentIsTwoAngles = true
	d.SyntaxUnexpectedFdVariable = "\x04"
	// And a refused IO number is named by the operator behind it, except a
	// `{name}` outside a `case` word, which is the byte above. See
	// SyntaxUnexpectedIONumberIsItsOperator (#6552).
	d.SyntaxUnexpectedIONumberIsItsOperator = true
	// A refused word comes back with its quoting off — `"zzz"` is `zzz` —
	// unless it holds an expansion, and then every quote in it stays:
	// `"$x"` is `"$x"` and `"a"~` is `a~`. See UnexpectedWordNaming.
	d.UnexpectedWordNaming = interp.UnexpectedWordIsSourceTextWhenItExpands
	// A refused newline is named on the line it ends rather than on the line
	// it was written at the end of, which is dash and zsh's answer too and
	// leaves bash the odd one out (#1364).
	d.UnexpectedNewlineIsOnTheNextLine = true
	// An assignment's empty brackets are named by the brackets and by what
	// is wrong with them, rather than by the `unexpected` every other
	// refused token ends in — see
	// [syntax.Dialect.EmptyAssignSubscriptIsASyntaxError].
	d.EmptyAssignSubscript, d.PromptEmptyAssignSubscript = parseWording(2, "`%[1]s' empty subscript")
	d.Unterminated, d.PromptUnterminated = parseWording(6, "`%[3]s' unmatched")
	// Nothing is unmatched when nothing was open, so the end of input is
	// named as the thing that was unexpected instead.
	d.UnterminatedNoConstruct, d.PromptUnterminatedNoConstruct = parseWording(6, "`end of file' unexpected")
	// Only the substitutions can go unmatched here — a quote the input runs
	// out inside is closed and run, which is the grammar flag. The `"` case
	// is a `${` that began inside a double quote, and it is worded as the
	// quote character standing where it should not.
	d.UnmatchedQuote, d.PromptUnmatchedQuote = parseWording(4, "`%[1]s' unmatched")
	d.UnmatchedCmdSubst, d.PromptUnmatchedCmdSubst = parseWording(4, "`(' unmatched")
	// A process substitution reaches a different *diagnosis* here, not only a
	// different sentence: `$(` is an unmatched parenthesis named at the
	// opener's line, and `<(` is the end of the file named at the line the
	// file ended on. Measured — `cat <(echo hi` in a script answers "syntax
	// error at line 2: `end of file' unexpected" where `v=$(echo hi` answers
	// "syntax error at line 1: `(' unmatched".
	d.UnmatchedProcSubst, d.PromptUnmatchedProcSubst = parseWording(5, "`end of file' unexpected")
	// Exactly what it says for `$(`: this shell blames the parenthesis and
	// the opener's line and does not distinguish the two constructs. Written
	// as its own call rather than shared with UnmatchedCmdSubst so that a
	// later change to one cannot silently move the other.
	d.UnmatchedArithSubst, d.PromptUnmatchedArithSubst = parseWording(4, "`(' unmatched")
	// And the arithmetic command is the same parenthesis rather than the
	// `((` it was written as (#6754).
	d.UnmatchedArithCommand, d.PromptUnmatchedArithCommand = parseWording(4, "`(' unmatched")
	// An expansion the input ran out inside is the brace unmatched, and it is
	// the brace for the command form `${ echo hi` as much as for a `${x` the
	// input simply stopped after. It said `${x{: bad substitution` until
	// #2232 — a runtime sentence borrowed for a parse failure, with the
	// opener's line missing and the next construct's brace stuck on the end
	// of the quoted text.
	d.UnmatchedBraceSubst, d.PromptUnmatchedBraceSubst = parseWording(4, "`{' unmatched")
	// A parameter form a character stopped is that character standing where
	// it should not, at the line the `${` is on: `echo ${x` and a newline is
	// ``syntax error at line 1: `newline' unexpected``, and `echo ${x ` names
	// the space. See Diagnostics.UnmatchedBraceSubstAtStop.
	d.UnmatchedBraceSubstAtStop, d.PromptUnmatchedBraceSubstAtStop = parseWording(4, "`%[6]s' unexpected")
	// ksh93 does not call this a bad substitution: it is a syntax error
	// naming the character it could not read.
	d.BadSubstitution, d.PromptBadSubstitution = parseWording(2, "`%[1]s' unexpected")
	// And a refused flag group is quoted back as the rest of the word rather
	// than as the `(` — see Diagnostics.FlagGroupNamesTheWordTail.
	d.FlagGroupNamesTheWordTail = true
	// And a `${` standing where the expansion's name belonged is blamed on a
	// `!` — a character nothing in the input holds. `echo ${${v}}` is
	// ``syntax error at line 1: `!' unexpected`` here where `echo ${x${v}}`
	// with the same characters in it names the `$`. See
	// Diagnostics.NestedNameIsBlamedOnTheBang, where the measurement is.
	d.NestedNameIsBlamedOnTheBang = true
	// A C-style `for` header with fewer than two separators is an unexpected
	// closer here, whatever the header held: measured 2026-09-12, `for (())`,
	// `for (( ))`, `for ((1;2))` and `for ((i=0))` are each `syntax error at
	// line 1: `))' unexpected`, so the sentence names neither the header nor
	// the part the way the other two columns do. More than two separators is
	// accepted — see syntax.Dialect.ForArithExtraSeparators (#2225).
	d.ForArithHeader, d.PromptForArithHeader = parseWording(3, "`))' unexpected")
	// A refusal with no wording of its own — the substrate's own sentence,
	// which this shell still puts its line in front of. Measured from a
	// script: `function a 1b { :; }` is `syntax error at line 1: invalid
	// reference list`, where the other three print the sentence alone.
	d.SyntaxError, d.PromptSyntaxError = parseWording(2, "%[1]s")
	// A here-document opened inside a `$( )` or `${ ; }` whose text ends
	// before the body could begin. Measured 2026-09-18 from a script file:
	// `echo $(cat <<EOF)` is `syntax error at line 1: `<<EOF' here-document
	// not contained within command substitution`, status 3, with the
	// commands in front of it already run. The quoted token is the operator
	// and the delimiter with its quoting off — `<<-EOF`, `<<"EOF"` and
	// `<<\EOF` are all `<<EOF`, and a descriptor in front of the operator is
	// not written. See syntax.Dialect.HeredocBodyMustBeInsideTheSubstitution.
	d.HeredocOutsideSubstitution, d.PromptHeredocOutsideSubstitution = parseWording(
		2,
		"`%[1]s' here-document not contained within command substitution",
	)
}

// parseWording is one sentence about a parse failure in both of its shapes:
// with the line for a script and without it at a prompt.
//
// lineArg is the numbered argument that carries the line, which differs per
// sentence because the arguments a wording is handed differ per failure.
func parseWording(lineArg int, rest string) (inAScript, atAPrompt string) {
	return fmt.Sprintf("syntax error at line %%[%d]d: %s", lineArg, rest),
		"syntax error: " + rest
}

// kshNamespaceMembers is what `${.sh}` reads. See Apply.
const kshNamespaceMembers = "command dollar edchar edcol edmode edtext file fun level lineno " +
	"match math name pool stats subscript subshell type value version"

// Apply adjusts the substrate to ksh93: one removal and one addition.
//
// Which builtins a shell provides is neither grammar nor a conflict of
// meaning, so it is not a Dialect flag or a Semantics axis. It is what the
// extension seam is for, and a dialect uses it exactly as anything else built
// on the substrate would — the difference being that this one also takes
// something away.
//
// `local` goes because ksh93 is the only shell in the panel without it: it
// spells the same idea `typeset` and reports `local` as a command that was not
// found, so a script finding it here would be relying on something the real
// shell does not have.
//
// `source` arrives because ksh93 has it as a synonym for `.` and dash does
// not, which makes the name a dialect's answer. It is the same function under
// a second name rather than a second implementation.
func Apply(r *interp.Runner) {
	// The prompt-escape table, so the escape language travels with the
	// dialect rather than only with the front end. ksh93's is a language of
	// one rule — the backslash goes and the letter stands — and a `!` that is
	// the history number, and a runner that was never told either of those
	// draws both as text. #1455.
	//
	// `driver.Shell.PromptStyle` hands the same value to the same runner on
	// the way to the prompt drawer; the two agree because they are the same
	// function's result. An embedder who applies this dialect to a Runner of
	// their own never builds a Shell, and is the caller this is for.
	r.SetPromptStyle(PromptStyle())
	// And what this shell will call a reserved word, which is its grammar
	// less `]]` — see kshReserves, where the measurement is. The report is a
	// question of its own here, as it is in zsh: the construct parses and
	// the closing word is not a name the shell owns up to (#2981).
	r.SetReservedWords(kshReserves(Dialect()))
	// What the last `=~` matched, under this shell's name for it. The
	// captures are the only way to read what an ERE matched here — there is
	// no second spelling — so without this the operator's whole point was
	// out of reach in this dialect (#2916). The name is a dotted one, which
	// reads and subscripts like any other since #2620 and #3347.
	//
	// The two questions the record raises beyond its name are axes on the
	// vector rather than anything set here: a failed match leaves it alone,
	// and a group that took no part is left out of it.
	r.SetRegexMatch(".sh.match")
	// The C math library under the names arithmetic calls it by, all
	// sixty-nine of them. This shell has no `zmodload` and nothing to load:
	// they are simply there, which is what `$(( sqrt(4) ))` needing no
	// preamble means. See mathfunc.go.
	registerMathFuncs(r)
	// The three other questions `set -o globstar` has to answer here, set
	// beside the walk for the same reason dialect/bash does it: the walk
	// asks them only where that option has already said `**` crosses levels
	// at all, and `globstar` is the only name this shell has for any of
	// them. Measured 2026-09-16 on ksh93u+ 2012-08-01, each rendered one
	// word per `[…]` because `echo` joins with spaces and hid exactly this
	// kind of difference all night:
	//
	//	set -o globstar; printf '[%s]' d/**     every level, not `d/e` alone
	//	                 printf '[%s]' '**/'    names a symlinked directory
	//	                 printf '[%s]' '**/**/' one component, not a cross
	//	                                        product — 6 words in a tree
	//	                                        where zsh answers 48
	//
	// So all three are bash's answers too, and `**/a*`, `**`, `**/` and
	// `**/x` agree byte for byte between the two shells (#3152).
	r.SetMatchOption(interp.StarStarAloneCrossesDirectories, true)
	r.SetMatchOption(interp.StarStarSeesLinkedDirectories, true)
	r.SetMatchOption(interp.RepeatedStarStarIsOneComponent, true)
	// And the two this shell answers **differently** from bash and zsh, both
	// of which are left off. A `**` that matched zero levels is not the
	// directory the walk stood in — `printf '[%s]' d/**` is `[d/e][d/e/f]`
	// here against bash's `[d/][d/e][d/e/f]` — and a walk will not begin
	// inside a directory reached through a symbolic link, so `s/**` with `s`
	// a link to `r` is no match at all where bash lists `[s/][s/x]`. See
	// interp.StarStarZeroLevelIsTheDirectoryItStartsFrom and
	// interp.StarStarDescendsFromALinkedStart for the tables (#3152).

	// `set -G` is this shell's letter for `globstar`, and the letter and the
	// name are one request with one answer: `set -G; set -o` reports
	// `globstar on` and `$-` gains a `G`, measured. Declared through the
	// dialect's letter table rather than the shared one because `G` is a
	// letter two shells spell different options with — zsh's `-G` is
	// `nullglob` — which is exactly what that table is for. See
	// interp.Runner.SetOptionLetterNames.
	// And `-E`, which is the `rc` name written as a letter — `ksh -E -c` and
	// `ksh -o rc -c` are the same invocation, measured. The letter is the
	// invocation's alone, exactly as the name is: `set -E` inside the shell
	// is `set: -E: unknown option`, which is what AddImmovableSetOptions
	// below already says about the name and what the route split serves.
	//
	// Written here rather than in InteractiveOptionLetters, which is where
	// the `E` used to come from: that string would have put the letter in
	// `$-` for every interactive shell, including `ksh -i +E`, where the
	// measured answer has no `E` and reads no file. A letter naming an
	// option is drawn from the option's own state, which is the rule that
	// keeps `m` out of the same string.
	r.SetOptionLetterNames(map[rune]string{'G': "globstar", 'E': "rc"})
	// And the one name this shell's restricted mode freezes beyond the three
	// POSIX ones and the non-interactive startup variable: `FPATH`, where an
	// autoloaded function comes from, which is a way to reach a command the
	// shell would otherwise not run in exactly the way `PATH` is. bash has no
	// such name and freezes `HISTFILE`, which this shell does not — measured
	// one assignment at a time, since `readonly -p` here lists nothing (#4205).
	r.FreezeInRestrictedMode("FPATH")
	// OPTIND carries the integer attribute from the start, as bash's does:
	// measured 2026-10-15 on ksh93u+ 2012-08-01, `typeset -p OPTIND` is
	// `typeset -i OPTIND=1`, `OPTIND=2+3` reads back 5, `read OPTIND` over
	// `x` and `getopts x OPTIND -x` both leave 0, and `getopts x OPTIND` at
	// the end of the options is `?: arithmetic syntax error`. `unset OPTIND`
	// takes the attribute with the name, so `OPTIND=x` after it is `x`
	// (#6498).
	r.MarkInteger("OPTIND")
	// And a declaration of it keeps that cell: `typeset OPTIND=y` reads
	// back 0 at the top and in a `function`-form body alike, where an
	// ordinary integer name loses the attribute to the same line. See
	// interp.Runner.KeepOptindThroughDeclarations (#6563).
	r.KeepOptindThroughDeclarations()
	// And the shell's other integer parameters, which start with the
	// attribute and keep it through a declaration at the top: see
	// integerparameters.go (#6633).
	registerTheIntegerParameters(r)
	// The `set -o` names beyond the ones every shell has. Measured 2026-09-15
	// against ksh93u+ 2012-08-01 by diffing the whole listing: 32 rows there
	// against 20 here, and five of the twenty spelled the other way round
	// (#2925). The listing is a capture surface — a script saves and
	// restores option state with `eval "$(set +o)"` — so a name missing from
	// it is a state that save cannot carry.
	r.AddSetOptions(
		"bgnice",
		"braceexpand",
		// `emacs` and `nolog` are declared here since #3366, when BusyBox ash
		// was asked for them and had neither and they left the substrate's
		// common table. This shell lists `emacs` as itself and `nolog` as the
		// positive `log`, which is the negated map below reading this name.
		"emacs",
		"nolog",
		"globstar",
		"gmacs",
		"histexpand",
		"interactive",
		"keyword",
		"letoctal",
		"login_shell",
		"markdirs",
		"multiline",
		"pipefail",
		"privileged",
		"rc",
		"restricted",
		"showme",
		"trackall",
		"viraw",
	)
	// And the five this shell spells as the positive. `set -o` here writes
	// `clobber on` where the other four columns write `noclobber off`; both
	// spellings are still taken, and only the roster changes. See
	// interp.Runner.AddNegatedSetOptions for the three measurements that
	// shape it.
	r.AddNegatedSetOptions(map[string]string{
		"clobber": "noclobber",
		"exec":    "noexec",
		"glob":    "noglob",
		"log":     "nolog",
		"unset":   "nounset",
	})
	// Three of the names above are listed and refused: `set -o interactive`,
	// `set -o login_shell` and `set -o rc` are `bad option(s)` in both
	// directions here, word for word with a name this shell has never heard
	// of, while all three rows move with how the shell was started. The
	// substrate has `interactive` as a movable name for the shell that does
	// let a script write it, so this says otherwise for this one.
	// Three names a *script* may not move, and the command line that started
	// the shell may — see Semantics.ImmovableOptionsSetAtInvocation.
	r.AddImmovableSetOptions("interactive", "login_shell", "rc")
	// And one that is listed, *taken* in both directions, and never moves.
	// Measured 2026-09-16 on ksh93u+: `set -o privileged` is 0 with nothing
	// on stderr and the listing still says `privileged off` afterwards, and
	// `ksh -p` reports it off too — so the request is granted and the state
	// is out of a script's reach, which is neither a refusal nor a move.
	// bash takes the same word and does move it, which is why this is the
	// dialect's to say. See Runner.AddInertSetOptions (#3128).
	r.AddInertSetOptions("privileged")
	// The six rows this shell's **compiled default** has on, which is what
	// `set --default` puts back and is not the state the shell starts in.
	// Measured 2026-09-16 on ksh93u+ 2012-08-01 by reading the whole listing
	// after `set -o errexit; set --default`: exactly these six are on, and
	// `braceexpand`, `multiline` and `trackall` — all three on in a stock
	// shell — are off. The reset reaches behavior and not only the listing:
	// `set --default; echo {a,b}` prints `{a,b}`, and `$-` goes from `chsB`
	// to `cs` as the brace and tracking letters leave with their options.
	//
	// Five of them are this shell's positive spelling of a state the
	// substrate stores negated, and the reset goes through the same seam
	// `set -o clobber` does, so the inversion is written once. See
	// Runner.AddDefaultOnSetOptions.
	r.AddDefaultOnSetOptions("clobber", "exec", "glob", "log", "unset", "viraw")
	// ksh93 has a `builtin` of its own and it is a different command: it
	// *registers* builtins rather than running one. With no operands it
	// lists the table; each operand is a name to add, and one that is not
	// already a builtin here is not found, at 1 — with the builtin's own
	// name as the whole prefix, measured.
	// `-t` is the *tracked* alias table, which is a command cache and not an
	// alias table at all: `hash` is spelled `alias -t --` here, and this
	// shell ships that spelling as one of its preset aliases. So the letter
	// is answered by the builtin that already models the cache rather than
	// by a second implementation of it — measured, `alias -t x` and
	// `alias -t -- -r` are silent successes for any operand, which is what
	// `hash` answers in this dialect.
	//
	// What is not modeled either way is the *population* of the table by
	// running a command: real ksh93 lists `ls=/bin/ls` after `ls` has run
	// and this shell lists nothing. That gap is the `hash` builtin's and
	// predates the letter reaching it.
	if alias, ok := r.Builtin("alias"); ok {
		r.Register("alias", func(rr *interp.Runner, ctx context.Context, args []string) int {
			return runTrackedAlias(ctx, args, alias, rr)
		})
	}
	r.Register("builtin", func(rr *interp.Runner, _ context.Context, args []string) int {
		// And it reads four letters and a `--`, which is what the usage line
		// this dialect already prints for it has said all along — `Usage:
		// builtin [-dls] [-f lib] [pathname ...]`. Measured 2026-09-18 on
		// ksh93u+ 2012-08-01, one probe at a time, under
		// `env -i PATH=/usr/bin:/bin LC_ALL=C`:
		//
		//	builtin -q            -q: unknown option, the usage line, 2
		//	builtin -lq           the same, naming only the bad letter
		//	builtin -f            -f: lib argument expected, the usage, 2
		//	builtin -- echo hi    builtin: hi: not found, 1
		//	builtin --            the whole listing, 0
		//	builtin +d            builtin: +d: not found, 1
		//
		// The plus sign is the row that says these are options and not a
		// general dash-word reading: `+d` is looked up as a *name* and is not
		// found, which is what this command already answered (#3473).
		args, opts, optArg, code := rr.BuiltinOptions("builtin", args, "dlsf:")
		if code != 0 {
			return code
		}
		switch {
		case strings.ContainsRune(opts, 's'):
			// The special builtins alone, and `-s` beats `-l` where both are
			// written: `builtin -ls` writes the same twenty-one rows `-s`
			// does there. What it lists is *this* shell's special roster
			// rather than that shell's, exactly as the bare listing lists
			// this shell's builtins — the two rosters differ because the
			// shells do, and a listing that named names we do not have would
			// be the worse answer.
			for _, name := range rr.BuiltinNames() {
				if rr.IsSpecialBuiltinHere(name) {
					_, _ = fmt.Fprintln(rr.Stdout, name)
				}
			}
			return 0
		case strings.ContainsRune(opts, 'd'):
			// `-d` removes a builtin that was *registered* by an earlier
			// `builtin -f`, and nothing in this shell can be. Measured
			// silent at 0 there for every shape probed — `builtin -d`,
			// `builtin -d echo` (with `echo` still working afterwards) and
			// `builtin -d nosuchzz` — so the operands are read and no name
			// is judged, which is what a delete of nothing does.
			return 0
		case strings.ContainsRune(opts, 'f'):
			// A shared library to load builtins out of, which this shell has
			// no loader for. ksh93 reports the dynamic loader's own sentence
			// at 1; the status is the shell's and the words are not, so this
			// says the library is not found in the voice this command
			// already uses for a name it cannot find.
			_, _ = fmt.Fprintf(rr.Stderr, "%sbuiltin: %s: not found\n", rr.LocationOutsideTheFunction(), optArg['f'])
			return 1
		}
		if len(args) == 0 {
			// `-l` and a bare call write the same listing, which is measured:
			// `builtin` and `builtin -l` are byte-for-byte one output there,
			// and so is `builtin --` with nothing behind it.
			for _, name := range rr.BuiltinNames() {
				_, _ = fmt.Fprintln(rr.Stdout, name)
			}
			return 0
		}
		status := 0
		for _, name := range args {
			if _, ok := rr.Builtin(name); !ok {
				_, _ = fmt.Fprintf(rr.Stderr, "%sbuiltin: %s: not found\n", rr.LocationOutsideTheFunction(), name)
				status = 1
				continue
			}
			if rr.IsSpecialBuiltinHere(name) {
				// A special builtin cannot be registered again, and the
				// refusal says so rather than passing it over. Measured
				// 2026-10-04 on ksh93u+ 2012-08-01: `builtin shift`,
				// `export`, `break`, `eval`, `exec`, `exit`, `readonly`,
				// `return`, `set`, `trap`, `typeset`, `unset` and `alias`
				// are each `builtin: NAME: restricted name` at 1, where
				// `cd`, `echo`, `wait` and `read` are silent at 0 (#5722).
				_, _ = fmt.Fprintf(rr.Stderr, "%sbuiltin: %s: restricted name\n", rr.LocationOutsideTheFunction(), name)
				status = 1
			}
		}
		return status
	})
	// No `compgen` here; it is bash's alone.
	r.Unregister("compgen")
	r.Unregister("compopt")
	r.Unregister("complete")
	// And neither `mapfile` nor its other name; both are bash's alone.
	r.Unregister("mapfile")
	r.Unregister("readarray")
	// This shell has no `enable`.
	r.Unregister("enable")
	// Arithmetic reads `.sh.version` as the date the version names, until
	// it is unset. See interp.Runner.SetArithmeticNumber (#8024).
	r.SetArithmeticNumber(".sh.version", kshVersionDate)
	// `${.sh.version}` is an ordinary variable the prelude stores, with
	// `KSH_VERSION` a reference to it — see identity in prelude.go. It used
	// to be produced so that `set` would not list it, and no listing shows a
	// name in the shell's own namespace now, stored or not.
	//
	// The rest of the `.sh` namespace is mostly absent still. Measured on
	// the same build with `-c`, `.sh.match`, `.sh.pid`, `.sh.file`,
	// `.sh.command`, `.sh.edchar` and `.sh.sig` expand to the empty string
	// at status 0 — which is what an unset dotted name already does here, so
	// naming them would add a claim without adding an answer. `.sh.file` is
	// only empty under `-c`, though, and `.sh.lineno`, `.sh.subshell` and it
	// are produced below.
	//
	// `.sh.name`, `.sh.subscript` and `.sh.value` are not absent either. They
	// are the parameters a *discipline* is entered with, they exist only
	// while one is running, and they are ordinary dotted variables the rest
	// of the time — which is exactly what the empty answer above measured,
	// because the probe asked outside a discipline. See
	// interp/discipline.go (#3033).
	//
	// `.sh.fun` and `.sh.level` were measured the same way and were the same
	// mistake: asked at the top level they really are empty and `0`, and the
	// probe could not tell "this shell has no such name" from "the answer
	// here is nothing". Inside a function they are the function's name and
	// its depth — `function outer { … }` reads `outer`/`1`, and an `inner`
	// it calls reads `inner`/`2`. Produced rather than stored, because no
	// stored value could follow a call stack.
	// And `${.sh}` itself is the namespace's member names, in that order and
	// on one line: measured 2026-10-16 on ksh93u+ 2012-08-01, `echo
	// "[${.sh}]"` is `[command dollar edchar edcol edmode edtext file fun level
	// lineno match math name pool stats subscript subshell type value
	// version]`, `${#.sh}` is 128 and `[[ -v .sh ]]` is 0. A reference aimed
	// at `.sh` reads the same list. Produced, for the reason the rest of the
	// namespace is, and a store to it is still refused (#6794).
	r.SetDynamic(".sh", func(*interp.Runner) string { return kshNamespaceMembers })
	// And `.sh.subshell`, the depth of the subshells this shell runs without
	// forking, which a fork starts again from none: `(echo ${.sh.subshell})`
	// is 1 and `{ echo ${.sh.subshell}; } | cat` is 0, measured 2026-12-28.
	// An assignment is read back until a subshell starts or ends. The rules
	// are interp.Runner.SubshellCount's.
	r.SetDynamic(".sh.subshell", func(rr *interp.Runner) string {
		return strconv.Itoa(rr.SubshellCount())
	})
	r.SetDynamicWriter(".sh.subshell", func(rr *interp.Runner, value string) {
		rr.WriteSubshellCount(value)
	})
	// And `.sh.file`, the absolute path of the file the running command is
	// in, a function's being the file it was defined in; unset where that is
	// no file. Measured 2026-12-28; the rules are
	// interp.Runner.CurrentFilePath's.
	r.SetDynamic(".sh.file", func(rr *interp.Runner) string {
		path, _ := rr.CurrentFilePath()
		return path
	})
	r.SetDynamicPresence(".sh.file", func(rr *interp.Runner) bool {
		_, ok := rr.CurrentFilePath()
		return ok
	})
	// And `.sh.lineno`, the line the last call or sourced file left behind,
	// which is `0` before anything has been called. Measured 2026-12-28; the
	// rules are in interp/callerline.go.
	r.SetDynamic(".sh.lineno", func(rr *interp.Runner) string {
		return strconv.Itoa(rr.CallerLine())
	})
	r.SetDynamicWriter(".sh.lineno", func(rr *interp.Runner, value string) {
		rr.WriteCallerLine(value)
	})
	//
	// And the pair is **writable**, which is the half #3090 measured: an
	// assignment to `.sh.level` selects a frame and `${.sh.fun}` then answers
	// for that one, which is how a debug trap looks at its caller. Produced
	// parameters with no writer hear an assignment and drop it in silence —
	// the exact failure SetDynamicWriter's own documentation warns about — so
	// before this, `.sh.level=1` inside a function two deep went nowhere and
	// `${.sh.fun}` went on naming the function that wrote it. What the
	// selection does, what an out-of-range level does, and how long it lasts
	// are all measured; see interp/callstack.go, which holds the rules.
	r.SetDynamic(".sh.fun", func(rr *interp.Runner) string {
		// Empty at the top level, and empty rather than absent: measured,
		// `${.sh.fun}` there writes nothing at status 0. A sourced file is
		// transparent — `function f { . ./inc; }` reads `f` from inside the
		// file — which is what counting only function frames gives.
		_, name := rr.SelectedCallFrame()
		return name
	})
	r.SetDynamicWriter(".sh.fun", func(rr *interp.Runner, value string) {
		// A plain string for as long as the frame lasts: measured,
		// `function f { .sh.fun=zzz; }` reads `zzz` inside `f` and the top
		// level is empty again afterwards.
		rr.NameSelectedCallFrame(value)
	})
	// And absent, not merely empty, where no function is running and none
	// has been named. Measured 2026-12-28 on ksh93u+ 2012-08-01, five runs:
	// `${.sh.fun-U}` is `U` at the top level before and after a call, under
	// `.sh.level=0` inside a function, after a `.`, and in `$( )` and `( )`;
	// `[[ -v .sh.fun ]]` is 1 there. `g() { …; }` reads `g` inside, and
	// `.sh.fun=` at the top level reads empty and set.
	r.SetDynamicPresence(".sh.fun", func(rr *interp.Runner) bool {
		return rr.SelectedCallFrameIsNamed()
	})
	r.SetDynamic(".sh.level", func(rr *interp.Runner) string {
		// `0` at the top level rather than nothing, which is the half that
		// makes the name distinguishable from a shell that does not have it
		// — both were empty here before (#3033). A `name()` function counts
		// the same as a `function` one, measured.
		level, _ := rr.SelectedCallFrame()
		return strconv.Itoa(level)
	})
	r.SetDynamicWriter(".sh.level", func(rr *interp.Runner, value string) {
		rr.SelectCallFrame(value)
	})
	// And it is not there at all until the first call has been made, which
	// the depth cannot say: the `0` above is what a read answers *after* one
	// has returned, and before one this shell has no such parameter.
	// Measured 2026-09-18, a script file under `env -i PATH=/usr/bin:/bin
	// LC_ALL=C` with standard input from /dev/null:
	//
	//	echo "[${.sh.level}] [${.sh.level-U}] [${.sh.level+S}]"
	//	    at the top of the script   []  [U]  []
	//	function g { :; }; g; the same line
	//	                           [0] [0]  [S]
	//
	// so the discriminating pair says unset and not empty, and the second
	// row says the `0` really is a *starting* value rather than an
	// off-by-one — after a call returns, both shells say 0. The parameter is
	// written on the way out of the first call and was never written before
	// it (#3310).
	//
	// A sourced file is the one shape this reading does not cover, and that
	// is deliberate: a dot script makes the parameter set there, at a number
	// that is a leftover rather than a depth. See #3117, where the
	// measurement is written down and the divergence is taken on purpose.
	r.SetDynamicPresence(".sh.level", func(rr *interp.Runner) bool {
		return rr.HasEnteredAFunction()
	})
	r.SetDynamic("RANDOM", func(rr *interp.Runner) string { return rr.Randoms() })
	// And an assignment seeds it, which is what makes a script that uses
	// `RANDOM` reproducible: measured 2026-09-14, `RANDOM=42` twice in one
	// shell gives the same pair of numbers both times here, in ksh93u+ and
	// in zsh 5.9.2. Without the writer the assignment was heard and stored
	// for the producer to find, and the producer had no state to find it
	// with (#2827).
	r.SetDynamicWriter("RANDOM", func(rr *interp.Runner, value string) { rr.SeedRandoms(value) })
	// And the sequence a seeded `RANDOM` answers, which is this shell's own in
	// both halves — the narrowest seed in the panel and a shifted state. See
	// random.go, and `docs/spec/random.md` (#4240).
	registerRandoms(r)
	// And `hist`, which the preset `fc` alias names. See registerHist.
	registerHist(r)
	// `typeset -i RANDOM=7000`, measured — where this shell answered
	// `RANDOM: not found` from a name it had just expanded a number for
	// (#2451). `LINENO` lists the same way here and does not in bash 5.3,
	// which is why the letters are per dialect rather than per parameter.
	//
	// And a `function` body's own `typeset RANDOM` is an ordinary local,
	// where SECONDS and LINENO go on producing (#7829).
	r.SetDynamicDeclaration("RANDOM", interp.ProducedDeclaration{Integer: true, LocalIsPlain: true})
	r.SetDynamicDeclaration("LINENO", interp.ProducedDeclaration{Integer: true})
	// Three decimal places, where the two other shells that have SECONDS
	// report whole seconds.
	r.SetDynamic("SECONDS", func(rr *interp.Runner) string {
		// Or in the places and format a script's own float letter asks
		// for: `typeset -F 5 SECONDS` reads `1.00159` and a bare `-F`
		// reads ten places, measured 2026-10-27 (#6854).
		if s, ok := rr.FloatRendered("SECONDS", rr.SecondsFrom()); ok {
			return s
		}
		return strconv.FormatFloat(rr.SecondsFrom(), 'f', 3, 64)
	})
	// And it lists with the places as a word of their own, read or not:
	// `typeset -F 3 SECONDS=0.001`, measured 2026-10-03 on ksh93u+ both by
	// name and in the operand-less listing, before and after a `$SECONDS`.
	// The listing could not write the places when this was first measured
	// (#1461, #2451); it can now.
	r.SetDynamicDeclaration("SECONDS", interp.ProducedDeclaration{Float: true, Places: 3})
	r.Unregister("local")
	// Five words this shell reaches only through its own preset aliases, and
	// none of them is a command. `integer` is `typeset -li`, `nameref` is
	// `typeset -n`, `functions` is `typeset -f`, `source` is `command .` and
	// `times` is `{ { time;} 2>&1;}` — the alias table above writes all five
	// and it matches ksh93u+ byte for byte, so the *literal* spelling has
	// always agreed. What did not agree is every spelling an alias cannot
	// reach, because a name that is also a builtin answers there and a name
	// that is only an alias does not.
	//
	// Measured 2026-09-18 on ksh93u+ 2012-08-01, a script file under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C` with standard input on /dev/null,
	// each `unalias` and the word after it on lines of their own so the
	// alias is gone before the next line is parsed:
	//
	//	'integer' a=1                  integer: not found, 127
	//	cmd=integer; $cmd b=2          integer: not found, 127
	//	x=1; \nameref r=x              nameref: not found, 127
	//	unalias integer; integer a=1   integer: not found, 127
	//	whence -v integer              whence: integer: not found, 1
	//	unalias functions; functions   functions: not found, 127
	//	unalias source; source         source: not found, 127
	//	unalias times; times           times: not found, 127
	//
	// against `st=0` and the declaration done in each of the first four here.
	// A quoted word, an expanded one and a word whose alias has been taken
	// away are the three routes past an alias, and this shell has no command
	// behind any of them.
	//
	// `times` is the one that costs something to say: it is a POSIX special
	// builtin in the substrate and in every other dialect, and this shell
	// does not have it at all — the alias runs the `time` keyword in a group
	// instead, which is why its output is the keyword's layout rather than
	// the builtin's. `float` and `compound` were already right, because this
	// shell never had a builtin for either, and that agreement is what said
	// the alias route needs no builtin behind it.
	//
	// Unregistered rather than never registered, because `.`'s synonym and
	// the substrate's `times` are already in the table by the time this runs.
	r.Unregister("source")
	r.Unregister("times")
	// The four preset aliases this shell will not report, which are exactly
	// its **declaration words** — the set syntax.Dialect.
	// CompoundVariableDeclarators holds beside `typeset`, `export` and
	// `readonly`. Measured 2026-09-18 on ksh93u+ 2012-08-01, a script file
	// under `env -i PATH=/usr/bin:/bin LC_ALL=C` with standard input on
	// /dev/null: `whence integer`, `whence -v integer`, `whence -a integer`,
	// `command -v integer`, `command -V integer`, `type integer` and
	// `whence -q integer` are all `not found` at 1, where the other fifteen
	// preset aliases answer in full. `alias integer` still writes the line
	// and `integer zz=3` still declares, so it is the report and nothing
	// else. See interp.Runner.SetAliasNotReported for why it is a mark and
	// not a rule about the four names (#3642).
	for _, name := range []string{"compound", "float", "integer", "nameref"} {
		r.SetAliasNotReported(name)
	}
	// ksh93's own spellings of "what would this run" and "write this out",
	// both pervasive in real ksh scripts. See whence.go and print.go.
	registerWhence(r)
	registerPrint(r)
	// `newgrp` is `exec newgrp` under a builtin's name, which is what lets it
	// be a *special* builtin here. See newgrp.go.
	registerNewgrp(r)
	registerSleep(r)
	// `${.sh.command}` in a DEBUG action. See debugcommand.go.
	registerDebugCommand(r)
	// The two marks a `-f` line puts on a function: `-u` reads the body from
	// `$FPATH` at the first call, and `-t` traces it. See fpath.go.
	registerFPath(r)
	// How this shell arranges a function it says back, stated rather than
	// left to the zero value — see FunctionLayout. The same layout for a
	// function written into the environment, because this shell does not
	// put functions there at all and a second arrangement would be a claim
	// about nothing.
	r.SetFunctionLayout(FunctionLayout(), FunctionLayout())
}

// runTrackedAlias is ksh93's `alias`, which reroutes `-t` to the command
// cache: see the comment above its registration in Apply.
func runTrackedAlias(ctx context.Context, args []string, alias interp.Builtin, rr *interp.Runner) int {
	call := readTrackedAliasCall(args)
	if !call.tracked {
		return alias(rr, ctx, args)
	}
	if foreignAliasLetters(call.letters) != "" {
		// A letter this builtin has not got, beside the one that
		// reroutes. The refusal is `alias`'s and it names the letter
		// `alias` lacks rather than the one it has: measured,
		// `alias -tq`, `alias -qt` and `alias -t -q` are all
		// `alias: -q: unknown option` with `alias`'s usage line. So
		// the call reaches the builtin with the tracked letter
		// already gone, and the builtin does the refusing (#3036).
		return alias(rr, ctx, call.untracked)
	}
	hash, ok := rr.Builtin("hash")
	if !ok {
		return alias(rr, ctx, args)
	}
	operands := call.operands
	for i, w := range operands {
		if w == "--" {
			operands = operands[i+1:]
			break
		}
		// `-r` is the one letter the cache has here — `hash -r` is
		// `alias -t -- -r` — and it is the only word starting with a
		// dash this reading accepts. Every other one is refused
		// whole, including `-` alone and a `--name`: measured
		// 2026-09-15 on ksh93u+ 2012-08-01 over
		// `-t -p -x -r -d -a -q -tp -z - +t --help --r -rz -R`, where
		// `-r` and `+t` pass and the rest are `bad option(s)`.
		if w == "-r" {
			continue
		}
		if !strings.HasPrefix(w, "-") {
			break
		}
		// `bad option(s)` rather than `unknown option`, no usage
		// line, and fatal at 1 — all three unlike the refusal two
		// lines up, and all three `alias`'s, because `alias` is what
		// the script wrote. `hash` is not a command in this dialect
		// and naming it sent the reader to options that do not
		// exist here (#3036).
		rr.RefuseBuiltinUsagef("alias", "alias: %s: bad option(s)\n", w)
		return 1
	}
	if len(operands) == 0 {
		// Two of `alias`'s own letters still mean something beside
		// the tracked one, and neither is a letter the cache builtin
		// has. Measured with `ls` hashed: `alias -xt` writes nothing
		// — a tracked alias is never an exported one — and
		// `alias -pt` writes `alias ls=/bin/ls`, the bare listing
		// with the word that would define it back in front. With an
		// operand both are the plain `alias -t name`.
		if strings.ContainsRune(call.letters, 'x') {
			return 0
		}
		if strings.ContainsRune(call.letters, 'p') {
			for _, name := range rr.HashedCommandNames() {
				path, ok := rr.HashedCommandPath(name)
				if !ok {
					continue
				}
				_, _ = fmt.Fprintf(rr.Stdout, "alias %s=%s\n", name, path)
			}
			return 0
		}
	}
	return hash(rr, ctx, operands)
}

// aliasCall is a call to `alias` read the way this dialect has to route it.
type aliasCall struct {
	// letters are every option letter of the leading option words, in the
	// order they were written.
	letters string
	// operands are the words past those, with the `--` that ended them gone.
	operands []string
	// untracked is the same call with every `t` taken out of those words,
	// which is what a refusal is raised from — see the use in Extend.
	untracked []string
	// tracked is whether `t` was among the letters at all. Only then is any
	// of this the cache's business.
	tracked bool
}

// readTrackedAliasCall splits a call to `alias` at the end of its options.
//
// `hash` is `alias -t --` in this dialect and `hash -r` is `alias -t -- -r`,
// so the operands reaching the cache are everything past the separator —
// including a word that looks like an option, which is why the separator goes
// rather than being handed on. The scan ends at the first word that is not an
// option, the way option parsing does everywhere: a `--` after an operand is
// an operand.
func readTrackedAliasCall(args []string) aliasCall {
	call := aliasCall{untracked: make([]string, 0, len(args))}
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			call.untracked = append(call.untracked, a)
			i++
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		call.letters += a[1:]
		if rest := strings.ReplaceAll(a, "t", ""); rest != "-" {
			call.untracked = append(call.untracked, rest)
		}
	}
	call.operands = args[i:]
	call.untracked = append(call.untracked, args[i:]...)
	call.tracked = strings.ContainsRune(call.letters, 't')
	return call
}

// foreignAliasLetters is the letters of a word that `alias` has not got here.
//
// The set it does have is `ptx`, which is what its own usage line says. `t`
// is in it even though the substrate's `alias` does not implement the letter:
// the reroute above is this dialect's implementation of it, so a call naming
// it is well formed and one naming anything else is not.
func foreignAliasLetters(letters string) string {
	foreign := ""
	for _, c := range letters {
		if !strings.ContainsRune("ptx", c) {
			foreign += string(c)
		}
	}
	return foreign
}
