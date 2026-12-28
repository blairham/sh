// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// BadSubstitutionSubject is the text a bad-substitution diagnostic puts where
// its verb is.
//
// Three answers because the panel gives three. One names the expansion and
// nothing around it; one names the whole word exactly as it was written; and
// one names the run of the word that shares the expansion's quoting, with the
// quotes taken off — so `echo "pre${x@QQ}post"` blames all of
// `pre${x@QQ}post` there while `echo 'lit'"${x@QQ}"` blames `${x@QQ}` alone.
// The remaining two dialects name nothing at all and never reach this.
type BadSubstitutionSubject uint8

const (
	// NamesTheExpansion is the `${…}` and nothing else, which is the
	// substrate's own answer and the one a dialect gets by saying nothing.
	NamesTheExpansion BadSubstitutionSubject = iota
	// NamesTheQuotingRun is the run of spans around the expansion that share
	// its quoting, written without the quote characters that surrounded it.
	NamesTheQuotingRun
	// NamesTheWholeWord is the word as written, quotes and all.
	NamesTheWholeWord
)

// UnexpectedWordNaming is which spelling of a refused word a dialect echoes
// back: the text the word comes to, or the characters it was written with.
//
// Measured 2026-09-12 on a script holding `if true; then echo t; fi W`, where
// the `fi` has already closed the `if` and W is a word the grammar cannot
// take:
//
//	W          bash 5.3 / bash32 / bash-as-sh / zsh   ksh93
//	"zzz"      `"zzz"`                                `zzz`
//	'a b'      `'a b'`                                `a b`
//	a""b       `a""b`                                 `ab`
//	\zzz       `\zzz`                                 `zzz`
//	$x         `$x`                                   `$x`
//	${x}       `${x}`                                 `${x}`
//	$(echo q)  `$(echo q)`                            `$(echo q)`
//	"$x"       `"$x"`                                 `"$x"`
//	"a"$x      `"a"$x`                                `"a"$x`
//	"a"~       `"a"~`                                 `a~`
//
// dash is absent because it names no word at all — `word unexpected`, which
// is [Diagnostics.SyntaxUnexpectedWord] — so the axis has three values rather
// than four.
type UnexpectedWordNaming uint8

const (
	// UnexpectedWordIsWhatItComesTo writes the word with its quoting off,
	// which is the substrate's own answer and what a dialect gets by saying
	// nothing.
	UnexpectedWordIsWhatItComesTo UnexpectedWordNaming = iota
	// UnexpectedWordIsSourceText writes the characters the word was written
	// with. bash in all three of its spellings, and zsh.
	UnexpectedWordIsSourceText
	// UnexpectedWordIsSourceTextWhenItExpands writes the source only where
	// the word holds an expansion and the quoting off otherwise. ksh93
	// alone, and the last two rows above are what part it from the value
	// before it: one expansion anywhere in the word keeps every quote in it.
	UnexpectedWordIsSourceTextWhenItExpands
)

// FunctionListingNameSpelling is how a dialect writes a function's **name** in
// the header of a body listing.
//
// A listing is meant to read back as the definition it describes, and the two
// columns that can hold a name needing care do it two different ways.
// Measured 2026-09-23, script files under `env -i PATH=/usr/bin:/bin
// LC_ALL=C`, each name defined with the keyword form and then listed:
//
//	name     bash 5.3.20            zsh 5.9.2
//	a=2      function a=2 ()        'a=2' ()
//	x=       function x= ()         'x=' ()
//	=x       =x ()                  refused by the parser there
//	a[b      a[b ()                 'a[b' ()
//	a^b      a^b ()                 'a^b' ()
//	~x       ~x ()                  '~x' ()
//	a#b      a#b ()                 'a#b' ()
//	11111    11111 ()               11111 ()
//	f-g      f-g ()                 f-g ()
//
// So one quotes whatever falls outside the set a command word may hold bare,
// and the other never quotes and reaches for the **keyword** in the one place
// the bare header would not read back: a name holding an assignment, where
// `a=2 ()` is an assignment followed by a group. `=x` is the control that says
// it is the assignment and not the character — nothing stands before the `=`
// there, so the word is not one and the header is bare.
type FunctionListingNameSpelling uint8

const (
	// FunctionListingNameIsQuotedOutsideTheBareSet quotes a name holding
	// anything a command word may not hold bare, which is the substrate's own
	// answer and what a dialect gets by saying nothing. See
	// listedFunctionName for the set and how it was measured.
	FunctionListingNameIsQuotedOutsideTheBareSet FunctionListingNameSpelling = iota
	// FunctionListingNameIsBareWithAKeywordForAnAssignment never quotes and
	// puts the keyword in front of the header where the name would otherwise
	// read as an assignment. bash in all its spellings.
	FunctionListingNameIsBareWithAKeywordForAnAssignment
)

// Diagnostics is how a dialect reports failure.
//
// It is a third vector beside [Dialect] and [Semantics], and it exists because
// the first two could not hold what goes in it. A dialect flag says whether a
// construct parses; a semantics axis says which of two behaviors a construct
// has. Neither can say what a shell *prints* when it refuses, or which number
// it exits with — those are not sides of a question, they are values.
//
// It lives here, next to [Semantics] and [PosixSemantics], rather than in the
// shells built on the substrate. The argument is the one the presets already
// make: a dialect is a set of measured answers, and where the answers live is
// already settled. A shell that wants its own wording overrides the vector,
// exactly as it would override a semantics axis.
//
// The zero value means "the substrate's own", not "unset". That is the
// difference between this and [Semantics], and it is deliberate: a semantics
// axis with no answer is refused, because answering it would claim some
// shell's behavior. A status has no such claim to make — the process must
// exit with *some* number, and refusing to choose is not available. `sh` is
// itself a shell, so where a dialect says nothing, `sh` answers for itself.
type Diagnostics struct {
	// NamedByAnEmptyWord says the shell was started with an empty argv[0],
	// which is a name and not the absence of one: where a diagnostic names
	// the shell it names nothing, so `nosuchcmd` is `: line 1: nosuchcmd:
	// command not found` in bash 5.3.20, `: nosuchcmd: not found` in ksh93u+
	// and `: 1: nosuchcmd: not found` in dash, measured 2026-10-02 under
	// `exec -a ''` (#5373). Off, an empty name is one nobody gave, and the
	// diagnostic says `sh`. Set by the front end, which is the one place
	// that saw the argument vector.
	NamedByAnEmptyWord bool
	// TiedNamesRequired, TieToItself, AlreadyTiedScalar and TieWithAValue are
	// what `typeset -T` says when it cannot make a tie — see tiedscalar.go.
	//
	// One shell in the panel has the letter with this meaning, so its words
	// are the defaults and no dialect overrides them: bash refuses `-T`
	// outright and ksh93's `-T` declares a *type*, which is a different
	// builtin's worth of thing and stays refused by name. The fields are
	// here rather than inline so that a dialect which grows the letter has
	// somewhere to say it, which is the rule every other refusal follows.
	TiedNamesRequired string
	TieToItself       string
	AlreadyTiedScalar string
	// AlreadyTiedNonScalar is the same refusal where the name offered as the
	// scalar is already the *array* half of a tie: `typeset -T t1 t2;
	// typeset -T t2 t3` is `already tied as non-scalar: t2` on zsh 5.9.2,
	// where `typeset -T t1 t3` is the scalar sentence (#5151).
	AlreadyTiedNonScalar string
	// TieSecondMustBeArray is a scalar value on the array half:
	// `typeset -T S s=plain`.
	TieSecondMustBeArray string
	// TieFirstMustBeScalar is an **array literal** on the scalar half:
	// `typeset -T A=(1 2) a`. TieOnlyOneOperandWithAValue is a value on both
	// halves at once, `typeset -T A=v a=(x y)`, and is the one refusal here
	// that is fatal. TieThirdMustBeJoinCharacter is a value on the separator,
	// `typeset -T A a c=v`. The three are what each position may **hold**,
	// beside TieTakesThreeOperands for how many there may be and
	// TieSecondMustBeArray for the half that is not a literal (#5103).
	TieFirstMustBeScalar        string
	TieOnlyOneOperandWithAValue string
	TieThirdMustBeJoinCharacter string
	// TieTakesThreeOperands is a **fourth** operand to `-T`, which takes a
	// scalar, an array and at most a separator: `typeset -T A a b c`.
	//
	// It is the first thing the letter asks and it wins over every other
	// refusal here, which is measured rather than assumed — see
	// Runner.declareTie (#5100).
	TieTakesThreeOperands string
	// TieSpecialToItsPartnerOnly is a half of one of the shell's own tied
	// pairs named beside a name that is not its partner, `typeset -T FOO
	// manpath`, and TieSpecialJoinCharacterFixed is the shell's own pair
	// named again with another separator, `typeset -T PATH path -`. See
	// Runner.refuseSpecialTie.
	TieSpecialToItsPartnerOnly   string
	TieSpecialJoinCharacterFixed string
	// UntieRefused is what the *plus* form of the letter says: `typeset +T
	// SCALAR` is not the tie's undoing but a refusal naming the builtin that
	// is. See Runner.refuseUntie.
	UntieRefused string

	// SyntaxErrorStatus is the exit status of a script that did not parse.
	//
	// Measured across eight distinct syntax errors — a stray `}`, `echo (`,
	// an unterminated `if`, `case`, `for`, and more — and stable within each
	// shell: dash 2, bash 2, ksh93 3, zsh 1. It was hardcoded to 2 under a
	// comment reading "a syntax error is 2 in every shell in the panel",
	// which is true of half of them.
	//
	// Zero means the substrate's own, which is 2.
	SyntaxErrorStatus int

	// ParseFailureKeepsAFailingStatus is which parse failures leave the
	// status the last command left, when that was a failure, rather than
	// SyntaxErrorStatus — on the routes that read a program a line at a
	// time. See FailingStatusKept for the two answers and their
	// measurements; the zero value keeps nothing (#5882, #5989).
	ParseFailureKeepsAFailingStatus FailingStatusKept

	// SourcedSyntaxErrorStatus is what a parse failure in a file read by `.`
	// reports, when that differs from SyntaxErrorStatus.
	//
	// It is a separate field because one shell answers the two differently:
	// zsh reports 1 for a syntax error it read from -c and 126 for the same
	// text read by `.`, where bash says 2 for both and ksh93 says 3 for both.
	// Folding them together would have given zsh one answer and lost the
	// other.
	//
	// Zero means "the same as SyntaxErrorStatus", which is the common case.
	SourcedSyntaxErrorStatus int

	// SourcedFatalStatus is what `.` reports when the file it read was given
	// up because of an error, in a dialect that catches one there at all —
	// see Semantics.FatalErrorEndsBorrowedTextOnly.
	//
	// `.` and not `eval`, which is the same split SourcedSyntaxErrorStatus
	// has and measured the same way: an error caught at an `eval` reports 1
	// in both catching shells, where the same failure caught at a `.` reports
	// 126 in zsh.
	//
	// Its own field because neither of the two shells that catch reports the
	// status the error itself carried, and they do not agree with each
	// other: measured over an unset parameter under `set -u`, a readonly
	// assignment, a division by zero and a bad substitution alike, `.`
	// reports 1 in ksh93 and 126 in zsh, where a fatal error that reaches
	// the top reports 1 in both. Nor is it the sourced *syntax* status,
	// which is 3 in ksh93 against this 1.
	//
	// Zero means the status the error already produced, which is what makes
	// ksh93 need no answer here.
	SourcedFatalStatus int

	// StartupParseFailureNamesTheShell names the shell, and not the file, in
	// front of a parse failure in a startup file — the front end's
	// SelfName-or-`$0` rule, as for a failure on the route itself.
	//
	// The two dialects that set it name the shell for everything said from
	// inside `$ENV`, which is the only startup file either reads, and a parse
	// failure is no exception. Measured 2026-10-04 over an `$ENV` holding
	// `echo before`, `false`, `echo )`, read by `-i -c`:
	//
	//	dash 0.5.12      /bin/dash: 3: Syntax error: ")" unexpected
	//	BusyBox 1.37.0   /bin/ash: syntax error: unexpected ")"
	//	ksh93u+          /…/env.sh: line 2: syntax error: `)' unexpected
	//	bash 5.3.20      /…/rc.sh: line 3: syntax error near unexpected token `)'
	//	zsh 5.9.2        /…/.zshenv:3: parse error near `)'
	//
	// — the last two for `$BASH_ENV` and `.zshenv`. The line, where there is
	// one, is the file's in all five (#5869).
	StartupParseFailureNamesTheShell bool

	// StartupParseFailureWordedAsAtAPrompt words a parse failure in a startup
	// file the way the dialect words one typed at a prompt, while keeping the
	// route's location — which is ksh93's, under `-E` as much as under `-i`,
	// so it is not about whether a person is there. In the grid above it is
	// `syntax error: `)' unexpected` with no `at line 3` in the sentence; a
	// script or a `.` would have had one. The location is the line of the
	// last command the file ran and is left out before the second line —
	// Diagnostics.ParseFailureIsLocatedWhereTheProgramGotTo, which this
	// shell already answers for a script.
	StartupParseFailureWordedAsAtAPrompt bool

	// InteractiveShellSpeaksAsAtAPrompt words every diagnostic of an
	// interactive shell the way it words a line typed at its prompt — named
	// by the last component of the name the shell was started as, with no
	// line — whatever text it comes from: a startup file, a file `.` read,
	// a function one of them defined, the `-c` string, a script.
	//
	// bash's. Measured 2026-10-05 on bash 5.3.20 through a pseudo-terminal
	// and on a pipe alike, `env -i HOME=<scratch>`, started as
	// `/opt/homebrew/bin/bash`:
	//
	//	nosuchRC on line 2 of .bashrc        bash: nosuchRC: command not found
	//	. ./g at the prompt, g's line 2      bash: nosuch: command not found
	//	g's line 3, ${unset?boom}            bash: unset: boom
	//	f defined at the prompt, called      bash: nosuch3: command not found
	//	-i -c 'nosuchC; . ./g'               bash: nosuchC …, bash: nosuch …
	//	-i s.sh, its line 1 and g's lines    bash: nosuchS …, bash: nosuch …
	//	-l -i, line 2 of .bash_profile       bash: nosuchP: command not found
	//	started as ./weird/mybash            mybash: nosuchA: command not found
	//
	// where the same files read without `-i` are named by their paths and
	// lines, and `bash -c` names itself by the whole of `$0`. This shell
	// named the files at a prompt too, with no line, and wrote the whole of
	// `$0` (#6008).
	InteractiveShellSpeaksAsAtAPrompt bool

	// StartupFileLocatedAsAFileAtAPrompt locates a run-time diagnostic from a
	// startup file read by an interactive shell the way the same file is
	// located under `-c` — by its path and line — instead of the way a line
	// typed at the prompt is.
	//
	// Measured 2026-10-05, a run-time failure on line 3 of the rc file read
	// by `-i` with the program on a pipe:
	//
	//	zsh 5.9.2    .zshrc   .../.zshrc:3: command not found: nosuch2,
	//	                      .../.zshrc:source:3: no such file or …
	//	bash 5.3.20  .bashrc  bash: nosuch2: command not found — the
	//	                      prompt's own shape
	//	dash 0.5.12  $ENV     dash: 3: nosuch2: not found — the shell and
	//	                      the line, as everywhere in dash
	//
	// zsh alone; this shell used to give zsh the prompt's shape, which lost
	// the line and, for a builtin, the whole location (#5870). ksh93 names
	// the file too, and is #5884's.
	StartupFileLocatedAsAFileAtAPrompt bool

	// StartupFileNamedInPlaceOfTheShell names a run-time diagnostic from a
	// startup file by the file's path where the shell's own name would go,
	// as a script is named by its path — while the file runs, and not for a
	// function it defined being called later.
	//
	// ksh93's, measured 2026-10-05 on ksh93u+ with `$ENV` read under `-E -c`
	// and under `-i` alike:
	//
	//	nosuchcmd_q on line 2         /…/env.sh: line 2: nosuchcmd_q: not found
	//	cd /nonexistent on line 3     /…/env.sh[3]: cd: /nonexistent: [No such …]
	//	a `.` inside it               /…/env.sh[2]: .: line N: …
	//	a function it defined,        /…/env.sh: line N: … while the file runs,
	//	  called                      ksh: line N: … from the program after it
	//
	// where a file read by `.` from `-c` is `ksh: .: line 2:` — so this is
	// about a startup file, not about files. bash and zsh name the file by a
	// rule of their own (Diagnostics.LocationNamesTheCurrentFile), and dash
	// and BusyBox ash name the shell (#5884).
	StartupFileNamedInPlaceOfTheShell bool

	// StartupParseFailureStatus is what a parse failure in a startup file
	// leaves in `$?` for whatever runs after it. See StartupParseStatus.
	StartupParseFailureStatus StartupParseStatus

	// DotSearchPathMiss is a `. -p list file` whose list did not hold the
	// file. One verb: the operand as written.
	//
	// Its own sentence because bash words it differently from every other
	// way `.` can fail to read something: `.: f.sh: file not found`, in
	// lower case and naming the builtin, where a bare operand nothing could
	// find is `f.sh: No such file or directory`. Only bash has `-p`, so only
	// bash reaches it (#3058).
	DotSearchPathMiss string

	// DotOptionNeedsAnArgument is `. -p` with nothing after it. One verb:
	// the option as written. Only bash has an option that takes an argument;
	// the other four never reach this.
	DotOptionNeedsAnArgument string

	// DotNoOperand is what `.` says when given no filename at all. One verb:
	// the word the builtin was invoked by, `.` or `source`.
	DotNoOperand string
	// DotNoOperandStatus is the status that carries. bash and ksh93 say 2,
	// zsh says 1; dash does not treat it as an error at all, which is a
	// semantics axis rather than a value here.
	//
	// Zero means the substrate's own, which is 2.
	DotNoOperandStatus int

	// DotNoOperandUnprefixed prints that usage with no location and no shell
	// name in front of it. ksh93 alone, and the same thing it does to `kill`'s
	// usage — a usage line is not a diagnostic there.
	DotNoOperandUnprefixed bool

	// DotNoOperandSilent writes nothing at all. BusyBox ash alone, and it is
	// the one place in this file where "there is an error here" and "there is
	// a sentence for it" come apart: measured 2026-09-18 in the
	// digest-pinned alpine image, BusyBox v1.37.0, `.` and `source` with no
	// operand each leave 2 behind with an empty standard error and the script
	// runs on. An empty DotNoOperand cannot say that — empty means the
	// substrate's own wording — so the silence is a field (#3277).
	DotNoOperandSilent bool

	// DotCannotOpen is what `.` says when it cannot read the file. Two verbs,
	// positional because the shells order them differently: %[1]s is the
	// operand as written and %[2]s the reason.
	DotCannotOpen string
	// CannotExecute is what `exec` says when the command is there and will not
	// run — a file without the execute bit, a directory. Two verbs,
	// positional because the shells order them differently: %[1]s is the
	// command as written and %[2]s the reason.
	CannotExecute string
	// ExecCannotExecute is the same failure reported by `exec` rather than by
	// a command word. Two dialects name the builtin there and do not name it
	// for an ordinary command — dash says `exec: x: Permission denied` for
	// one and `x: Permission denied` for the other. Empty means "the same as
	// CannotExecute", which is bash and zsh.
	ExecCannotExecute string
	// ExecNotFound is what `exec` says when there is no such command at all,
	// which every shell words as some form of "not found" rather than with
	// the strerror text CannotExecute carries. Same two verbs; the reason is the
	// literal "not found", so most dialects ignore it.
	//
	// Empty means "the same as CannotExecute".
	ExecNotFound string
	// PathNotFound is what `exec` says when the operand had a slash in it
	// and there is no such file — as opposed to a bare name that was not on
	// PATH. Same two verbs.
	//
	// The distinction is real in the bash columns and in zsh, and in no
	// other: bash says `exec: x: not found` for a bare name and
	// `/p/x: No such file or directory` for a path, and zsh says `command
	// not found: x` against `no such file or directory: /p/x`. dash, ksh93
	// and BusyBox ash write one sentence for both — `exec: /p/x: not found`
	// — so the slash buys them nothing. It is the same split `.` has between
	// DotNotFound and DotCannotOpen, arrived at from the other direction.
	//
	// Measured 2026-09-19 over a script file, all seven columns. bash 3.2 is
	// the one that does not fit the pair it is usually in: it writes the 5.3
	// sentence *and* a second line of its own, `exec: /p/x: cannot execute:
	// No such file or directory`, and leaves 126 where every other column
	// leaves 127.
	//
	// Empty means "the same as ExecNotFound".
	PathNotFound string

	// NamesResolvedPath makes a failed `exec` name the absolute path it
	// tried rather than the operand as written.
	//
	// bash alone, and only for `exec`: `exec ./ne.sh` in /tmp reports
	// "/tmp/ne.sh: Permission denied" there, where dash, ksh93 and zsh all
	// report "./ne.sh". The same bash reports `. ./nosuch.sh` as written, so
	// this is not a general habit of the shell and cannot be shared with the
	// `.` wording.
	NamesResolvedPath bool

	// DirectoryReason is the reason this dialect gives for `exec` on a
	// directory, when it is not the one the operating system reported.
	//
	// bash and ksh93 check for a directory themselves and say so — "Is a
	// directory" — where dash and zsh hand the path to execve and report the
	// EACCES it comes back with, as "Permission denied". Same failure, same
	// status of 126, two different explanations, and the difference is
	// whether the shell looked before it leapt.
	//
	// Empty means "whatever the operating system said", which is the first
	// pair.
	DirectoryReason string

	// BinaryFileReason is the reason this dialect gives for a file the
	// kernel would not start whose content is not shell text, when it is not
	// the one the operating system reported.
	//
	// bash has a phrase of its own — `cannot execute binary file: Exec format
	// error` — where zsh, ksh93 and dash print the strerror text and let
	// their own CannotExecute shape arrange it: `exec format error: ./x`,
	// `./x: cannot execute [Exec format error]`. Same failure, same status of
	// 126, one dialect with more to say about it.
	//
	// Empty means "whatever the operating system said", which is everyone
	// but bash. It is the same shape DirectoryReason has and for the same
	// reason: the difference is what the shell noticed, not what happened.
	BinaryFileReason string

	// TimeLayout is how the `time` keyword arranges its report. Zero is the
	// substrate's own: a blank line, then labeled `real`, `user` and `sys`
	// lines in the minutes-and-seconds form — the shape bash and ksh93
	// share, apart in only their decimals.
	TimeLayout TimeLayout
	// TimeDecimals is how many decimal places that report's seconds carry:
	// bash 3, ksh93 2. Zero means the substrate's own, which is 3. The
	// per-command layout does not read it — its line fixes its own widths.
	TimeDecimals int
	// TimeFormatVariable is the name of the variable whose value formats the
	// `time` keyword's report, and the empty string where the dialect has no
	// such variable.
	//
	// `TIMEFORMAT` in bash and ksh93 and `TIMEFMT` in zsh, read every time
	// the keyword runs. Empty in dash, which has no variable at all.
	//
	// **Which vocabulary it is written in is TimeFormatVerbs**, and that
	// field is not a refinement of this one: the two share `%%` and `%P` and
	// nothing else, `%U` means the same thing in both and renders
	// differently, and the digit that is a precision in one is literal text
	// in the other. This field stood empty for zsh until #4910 for exactly
	// that reason — pointing it at the name alone would have rendered that
	// shell's format with the other's reader.
	TimeFormatVariable string
	// TimeFormatVerbs is which vocabulary TimeFormatVariable's value is
	// written in. Zero is the one bash and ksh93 share.
	TimeFormatVerbs TimeFormatVerbs
	// TimeFormatBadDirective is what a `%` followed by a character no
	// directive uses says. Two verbs: %[1]s the variable's name and %[2]s
	// the offending character.
	//
	// bash names the variable — ``TIMEFORMAT: `Q': invalid format
	// character`` — and ksh93 names only the character: `Q: bad format
	// character in time format`. Both then print no report at all, which is
	// the part that is not a wording.
	TimeFormatBadDirective string

	// TimeBare is what a `time` with no pipeline reports. The three shells
	// that have the keyword give three answers: bash reports a run of
	// nothing, ksh93 the shell's own user and sys with no real, zsh a
	// `shell` and a `children` line. Zero is the first, which is also the
	// substrate's own.
	TimeBare TimeBareLayout

	// TimesLayout is how `times` arranges what it prints. Zero is the
	// substrate's own, which is the two-line self-then-children shape dash,
	// bash and zsh share.
	TimesLayout TimesLayout
	// TimesDecimals is how many decimal places `times` gives its seconds, and
	// the panel offers four different answers to a question nobody would think
	// to ask: dash 6, bash 3, ksh93 and zsh 2.
	//
	// Zero means the substrate's own, which is 3.
	TimesDecimals int
	// TimesArguments is what `times` says when given an argument it refuses.
	// No verbs. Only zsh says anything — dash and bash ignore the argument, and
	// ksh93 never reaches a builtin because `times` is a reserved word there.
	TimesArguments string

	// NamesBuiltinInLocation puts the reporting builtin's name between the
	// shell's name and the line number: `zsh:shift:1: …` rather than
	// `zsh:1: …`.
	//
	// zsh alone, and it is a rule rather than a handful of special cases —
	// measured across `.`, `times`, `shift`, `cd`, `unset`, `read`, `trap` and
	// `break`, every one of which names itself. What does *not* get a segment
	// is equally consistent: a command that could not be found, a parse error,
	// an unset parameter, a division by zero, a redirection that would not
	// open. Those are the shell's own failures rather than a builtin's.
	//
	// The distinction is "whose diagnostic is this", not "where did it happen".
	// A builtin that runs a script — `.`, `eval` — is not the author of what
	// that script reports, and zsh agrees: an unset parameter inside a sourced
	// file is `./f.sh:2: NOPE: parameter not set`, with no `.` anywhere in it.
	//
	// Read as a *gate* in one place as well as as a layout: `test`'s complaint
	// about a word standing where a binary operator belonged is the shell's
	// rather than the builtin's, and the only shape that measurement has is
	// the missing segment here. Clearing the speaker elsewhere would also
	// swap BuiltinLocation for Location, which is a second claim no column
	// asked for — see Runner.runTest and #3035.
	NamesBuiltinInLocation bool

	// BadSubscriptKeepsTheBuiltinsLocation leaves a builtin's *location* in
	// front of a complaint the **language** makes through it — a subscript
	// that will not evaluate in an `unset`, a `read` or a declaration
	// operand.
	//
	// The three sites put the speaker aside before they report, on a
	// measurement taken in the dialect that names a builtin in the location:
	// the sentence is the same one that shell writes about the same text
	// inside `$(( ))`, so naming the builtin there would report a speaker no
	// column names. Clearing the speaker does two things at once, though —
	// it also swaps BuiltinLocation for Location — and one column makes only
	// the first of those claims.
	//
	// Measured 2026-09-17, `env -i PATH=/usr/bin:/bin LC_ALL=C HOME=$d`,
	// stdin /dev/null, a script file, ksh93u+ (AT&T 2012), each line run on
	// its own with `a=(1 2 3)` in front:
	//
	//	echo "$(( b c ))"       ./k.sh: line 2:  b c : arithmetic syntax error
	//	unset 'a[b c]'          ./k.sh[2]: unset: b c: arithmetic syntax error
	//	read 'a[b c]'           ./k.sh[2]: read: b c: arithmetic syntax error
	//	typeset 'a[b c]'=v      ./k.sh[2]: typeset: b c: arithmetic syntax error
	//
	// The first line is the control and it is what makes this a field: the
	// shell is not using one style everywhere, it is using the *builtin's*
	// style for the three that came through a builtin and the shell's for the
	// bare expansion. Meanwhile the name is in the sentence rather than in
	// the location — UnsetBadSubscript, StoreOperandBadSubscript and
	// DeclarationBadSubscript hold it — so the two halves stay separable.
	//
	// False in bash, which has no builtin in any location, and false in zsh,
	// where keeping the speaker would write `./f.sh:unset:2:` and the shell
	// writes `./f.sh:2:`. True in ksh93 (#3496).
	BadSubscriptKeepsTheBuiltinsLocation bool

	// UnsetReadonlyIsTheShellsOwn takes `unset` out of the location for the
	// one refusal it makes about a name it may not remove, in a dialect that
	// names the builtin there for everything else.
	//
	// Two dialects name a builtin in the location and they answer this
	// differently, which is what makes it a value rather than the rule the
	// site used to hard-code. Measured on `readonly r=1; unset r` in a script
	// file — zsh 5.9.2 on 2026-09-12, BusyBox v1.37.0 on 2026-09-14:
	//
	//	zsh          ./z.sh:2: read-only variable: r
	//	BusyBox ash  ./z.sh: unset: line 2: r: is read only
	//
	// and the same shells' `unset 1x` is `zsh:unset:1: 1x: invalid parameter
	// name`, so zsh's silence here is about this refusal and not about the
	// builtin. False — the zero value and the substrate's own — names it,
	// which is what every dialect but zsh was measured to do.
	UnsetReadonlyIsTheShellsOwn bool

	// ExecNotFoundIsTheShellsOwn takes `exec` out of the location when the
	// command it was given does not exist, for the same reason and in the
	// same two dialects:
	//
	//	zsh          ./e.sh:1: command not found: nosuchcmd
	//	BusyBox ash  ./e.sh: exec: line 1: /nonexistent/x: not found
	//
	// zsh reports exactly what a bare command word reports, which is the
	// argument for calling it the shell's failure rather than the builtin's;
	// BusyBox keeps the builtin, and its wording keeps the distinction the
	// other way round — `exec:` in the location where a plain command word
	// has none. False names it.
	ExecNotFoundIsTheShellsOwn bool

	// PrefixFailureIsTheBuiltins locates a value in an **assignment prefix**
	// that will not expand as the builtin the prefix stands in front of,
	// where that prefix is the builtin's environment rather than a store this
	// shell keeps.
	//
	// ksh93 alone, because it is the only column with two location shapes to
	// choose between. Eighteen rows are measured in
	// interp/prefixfailurelocation.go and they come to one rule: the builtin
	// speaks for a regular builtin's prefix, and this shell speaks for a
	// prefix it keeps, for a function's, and for an external's. False — the
	// zero value — is every other column, and it has to be: one of them names
	// the builtin *in* the location, so a builtin speaking here would write
	// `S:echo:2:` where that shell writes `S:2:`.
	//
	// Not "an arithmetic failure past line 1", which is the shape this looks
	// like from one row and which would also have moved `echo $((1/0))` —
	// that does not move (#4683).
	PrefixFailureIsTheBuiltins bool

	// BuiltinLocationIsTheSpeakersOnly gives BuiltinLocation to a complaint
	// the builtin makes itself, and never to a redirection opened for one.
	//
	// The wider question is [Runner.builtinIsSpeaking], which is what every
	// other dialect's BuiltinLocation keys off: ksh93 counts a failed
	// redirection on a builtin as the builtin's. BusyBox ash does not, and
	// says so on the one route where its two locations differ. Measured
	// 2026-09-14, BusyBox v1.37.0 in the pinned image, `-c` in both rows:
	//
	//	ash -c 'shift -1'            /bin/ash: shift: line 0: Illegal number: -1
	//	ash -c 'read x < /nofile'    /bin/ash: can't open /nofile: no such file
	//
	// The second is the shell's own location — no line, which is what this
	// route writes for everything the shell speaks — so the redirection is
	// not the builtin's here in either respect: it is not named and it is
	// not located as one. In a script the two coincide and nothing shows.
	BuiltinLocationIsTheSpeakersOnly bool

	// TestNamesFirstOperand makes a malformed three-argument `test` blame the
	// first word rather than the middle one: `test a b c` is "a: unexpected
	// operator" in dash, and every other column names `b` — the word that
	// should have been an operator. Measured 2026-09-19, all seven: the three
	// bash columns say `b: binary operator expected`, ksh93 `b: unknown
	// operator`, zsh `condition expected: b`, and BusyBox ash `b: unknown
	// operand`. dash is alone, which is what the field's single true value
	// says.
	TestNamesFirstOperand bool

	// TestUnknownLongOperator is how `test` reads a word spelled like an
	// operator this shell does not have — a dash and at least one character
	// after it — when it stands at the head of a primary in an expression
	// too long for the argument-count rules to decide.
	//
	// The short forms already name it, because they never reach a grammar:
	// two words go straight to the unary evaluation and three to the binary
	// one. A longer expression is parsed, and a word the operator table does
	// not hold simply becomes an operand there — so the expression runs out
	// with words left over and the count is what gets reported, which sends
	// the reader to count words in an expression whose word count is fine.
	//
	// Measured 2026-09-12 with `[ -Q x -a -n x ]`, and the panel gives three
	// answers rather than two, which is why this is an enumeration and not a
	// bool. See the constants.
	TestUnknownLongOperator TestUnknownOperatorReport

	// TestNamesTheWordTheParseStoppedAt names, in every form, the first word
	// the expression did **not** consume — because one column parses the
	// operand list rather than dispatching on its length.
	//
	// Two words go straight to the unary evaluation in six of the seven
	// columns, so the word in front is the operator and is what gets named:
	// `[ -Q f ]` is `-Q: unary operator expected` in bash, `-Q: unexpected
	// operator` in dash, `unknown condition: -Q` in zsh. BusyBox ash parses
	// the two words instead, so an unknown operator is a *string* and the
	// word after it is one operand too many — measured 2026-09-17 in the
	// digest-pinned alpine image, `[ -Q g.f ]` and `[ -N n.f ]` are
	// `g.f: unknown operand` and `n.f: unknown operand` there, with
	// `[ n -eq 5 ]` beside them as the control that says a complaint really
	// about the operand names the operand in both (#3278).
	//
	// The same parse answers the longer forms, which is what widened this
	// from the two-word rule it started as. Measured 2026-09-18 in the same
	// image, one word further along each time:
	//
	//	[ a b c ]      b: unknown operand   `a` is the expression
	//	[ -z a b ]     b: unknown operand   `-z a` is
	//	[ ! a b ]      b: unknown operand   `! a` is
	//	[ -Q x y ]     x: unknown operand   `-Q` is, being no operator here
	//	[ -z a b c ]   b: unknown operand   the first leftover, not the last
	//
	// The fourth row is what says this is a parse and not a count, and the
	// last is what separates the first leftover word from the last word
	// taken — which is the other column's answer, see TestNamesFirstOperand.
	//
	// It also decides what a **connective** with nothing behind it is called
	// there. It is not a word the parse stopped at but an operator missing
	// its right operand, so the sentence is TestOperandExpected with nothing
	// named: `[ x -a ]`, `[ -z a -a ]` and `[ 1 -eq 1 -a ]` are all a bare
	// `argument expected` in that column, where a trailing *binary* operator
	// names itself — see TestTrailingBinaryOperandExpected (#3550).
	//
	// A field of its own rather than TestUnknownLongOperator reaching further
	// down: dash holds that value and names the *operator* in the two-word
	// form, so one field for both would move a column that was measured the
	// other way.
	TestNamesTheWordTheParseStoppedAt bool

	// TestUnaryExpected is what `test` says about a word where a unary
	// operator belonged. One verb: the word.
	TestUnaryExpected string
	// TestBinaryExpected is the same for a binary operator's place. One verb.
	//
	// Two fields because one dialect words them differently — "unary operator
	// expected" against "binary operator expected" — where every other column
	// uses one message for both and simply sets these to the same string.
	//
	// Measured 2026-09-19, `[ a -eq ]` against `[ a b ]` over a script file:
	// only the bash columns part the two places. ksh93 writes `argument
	// expected` for both, zsh `condition expected: a` for both, and dash and
	// BusyBox ash split on a different seam again — the operator's missing
	// operand against an unknown operand — which is TestOperandExpected's
	// question rather than this one's.
	TestBinaryExpected string
	// TestTwoWordOperatorExpected is the same complaint for a **two-word**
	// expression whose first word is not an operator, where that differs
	// from the sentence the longer forms take. One verb: that word.
	//
	// One column parts them, and the split is the *word count* rather than
	// the position: `[ a b ]` there is `parse error: condition expected: a`
	// and `[ a b c ]` is `condition expected: b`, the same sentence without
	// the prefix. It holds inside a connective-separated segment as well —
	// `[ a -o b c ]` takes the prefix and `[ a -o b c d ]` does not — which
	// is what says it belongs to the two-word *form* and not to the top
	// level. Measured 2026-09-27 on zsh 5.9.2 over forty-five operand
	// lists (#4513).
	//
	// Empty leaves the two-word form to TestUnaryExpected, which is what
	// every other column wants: they word the two places alike or split
	// them on a different seam again — see TestBinaryExpected.
	TestTwoWordOperatorExpected string
	// TestRefusalCountsTheWordsBetweenConnectives reads a refused `test`
	// from the word counts of the segments between `-a` and `-o`, rather
	// than from where a left-to-right parse stopped.
	//
	// A second reading of the same refusal and not a second evaluator: every
	// list it moves is status 2 either way, and only the sentence and the
	// word it names change. See interp/testcountedsegments.go, which carries
	// the rule and the measurement, and Runner.runTestForm, which asks it
	// only once the ordinary reading has refused.
	//
	// The pair that makes it a count is `[ a b c -a ]` naming `b` and
	// `[ a b c d -o ]` — one word longer — naming `a`: a reader that stopped
	// where the words stopped making sense would name the same word in both
	// (#4513).
	TestRefusalCountsTheWordsBetweenConnectives bool
	// TestIntegerExpected is a non-numeric operand to `-eq` and its siblings.
	// One verb: the operand.
	TestIntegerExpected string
	// TestIntegerTrailingJunk is the same refusal for an operand that *began*
	// as a number and then held something else, where a dialect words the
	// two apart. One verb: the operand. Empty means TestIntegerExpected
	// covers both.
	//
	// BusyBox ash alone. Measured 2026-10-04 in the pinned image over `[ "$v"
	// -eq 1 ]`: `abc`, `n`, `n=9`, `-`, `+`, ` x` and the empty word are
	// `out of range`, and so is `99999999999999999999` and even
	// `9999999999999999999x`, whose digits overflow before the junk is
	// reached; while `1+1`, `16#10`, `1x1`, `3/0`, `0x10`, `1.5`, `12a`,
	// `-5x` and ` 1/0 ` are `bad number`. `5 ` and ` 5` are taken. So the
	// line is drawn after the leading blanks, the sign and the digits: no
	// digits, or too many, is the first sentence; digits and then anything
	// but blanks is the second (#5723).
	TestIntegerTrailingJunk string
	// TestOperandExpected is an operator with nothing after it. No verbs.
	TestOperandExpected string
	// TestTrailingBinaryOperandExpected is the same complaint with the
	// **operator named**, for the two-word form whose second word is a
	// binary operator this shell has. One verb: the operator.
	//
	// Two columns parse the two words rather than reading the first as a
	// unary operator, so what is missing is the operator's right operand and
	// the operator is what gets named. Measured 2026-09-18, `[ a = ]`,
	// `[ a -eq ]`, `[ a -nt ]` and eight more: dash 0.5.12 writes `[: =:
	// argument expected` and BusyBox ash 1.37.0 writes `sh: =: argument
	// expected`, while bash 5.3.20 writes `x: unary operator expected` about
	// the word in *front* and ksh93u+ names nothing at all.
	//
	// The set is exactly the operators the shell has, which is what makes it
	// a reading of the form and not a list: dash names `<` and `>` and falls
	// back to its unary complaint for `==`, which it has not got, and
	// BusyBox names `==` and falls back for `=~`.
	//
	// Empty leaves the two words to the unary reading, which is what the
	// other four columns give (#2917, #3550).
	TestTrailingBinaryOperandExpected string

	// TestClosingParenExpected is a group the reading never closed. No
	// verbs: the sentence names nothing.
	//
	// Written for the shape Semantics.TestGroupedUnaryAloneLosesTheClosingParen
	// is about, which is where the two columns that have the sentence differ
	// from the rest of the panel. Measured 2026-09-18 on BusyBox v1.37.0:
	// `[ ( -n x ) ]` is a bare `closing paren expected` at 2, carrying the
	// shell and the line the way that column's other `test` refusals do and
	// naming neither the builtin nor a word.
	TestClosingParenExpected string
	// TestClosingParenExpectedFound is the same complaint where a word
	// **was** there and was not the parenthesis. One verb: that word.
	//
	// Two fields because two columns say it two ways and the split is
	// measured: bash writes `` `)' expected `` when the arguments ran out and
	// `` `)' expected, found junk `` when they did not, and its `[` always
	// reaches the second because the `]` is the word it found. BusyBox and
	// dash write one sentence for both. Measured 2026-09-22 on bash 5.3.20
	// and on 3.2.57 under the `sh` name, which answer alike:
	//
	//	test "(" 1 = 2               `)' expected
	//	test "(" 1 = 2 -a 3 = 3      `)' expected
	//	test "(" 1 = 2 junk          `)' expected, found junk
	//	[ "(" 1 = 2 ]                `)' expected, found ]
	//	[ "(" 1 = 2 junk ]           `)' expected, found junk
	//
	// Empty leaves every shape to TestClosingParenExpected, which is what a
	// dialect with one sentence wants.
	TestClosingParenExpectedFound string
	// TestLeftoverOperator is a well-formed expression with a word left over
	// that is **spelled like an operator** — anything beginning with `-`.
	// One verb: that word.
	//
	// The ordinary leftover is TestTooManyArguments and says no word at all;
	// this one is a second sentence the same column writes when the leftover
	// looks like an operator, and it is the only shape where a reader is
	// told which word ended the expression. Measured 2026-09-22 on bash
	// 5.3.20:
	//
	//	test 1 -ne 2 -ne 3     syntax error: `-ne' unexpected
	//	test 1 -ne 2 -t 3      syntax error: `-t' unexpected
	//	test 1 -ne 2 -Q 3      syntax error: `-Q' unexpected — unknown too
	//	test 1 -ne 2 -- 3      syntax error: `--' unexpected
	//	test a = b = c         too many arguments — `=` is not one
	//	test 1 -ne 2 ! 3       too many arguments
	//	test x y z w           too many arguments
	//
	// So the test is the spelling and not membership of an operator table:
	// `-Q` is no operator in any column and still takes the sentence. Every
	// other shell in the panel writes one sentence for both shapes — bash
	// 3.2 and zsh say `too many arguments`, dash names a word through
	// TestNamesTheWordTheParseStoppedAt, and ksh93 answers 0 — so empty
	// leaves the leftover to TestTooManyArguments, which is what they want.
	TestLeftoverOperator string
	// ProcessSubstitutionNotInCondition is a `<(cmd)` standing as a
	// condition's operand in a dialect that does not allow one there. One
	// verb: the substitution as it was written, `<(cmd)` and not its inside.
	ProcessSubstitutionNotInCondition string
	// TestConnectiveIsALeftoverWord reads `-a` and `-o` standing where a
	// unary operator belongs as a *string* with a word left over, rather
	// than as an operator the shell does not have.
	//
	// The distinction is only visible in a shell that has the connectives
	// and not the file test, which is zsh: `test -a f` there is `too many
	// arguments` where `test -Q f` is `unknown condition: -Q`, so the two
	// letters are words it knows and `-Q` is not. dash and ash have the same
	// connectives and make no such distinction — both are the ordinary
	// unknown-operator complaint there.
	//
	// A wording choice rather than an axis: what the words mean is settled
	// by Semantics.TestHasTheFileExistsLetter and its neighbor, and this is
	// which complaint the refusal they leave behind carries.
	TestConnectiveIsALeftoverWord bool

	// TestTooManyArguments is a well-formed expression with words left over.
	// No verbs.
	TestTooManyArguments string
	// TestIncorrectSyntax is a list the grammar could not finish. No verbs.
	//
	// Only the column that reads one expression off the front of the operand
	// list has this sentence, and it is the other half of that reading rather
	// than a second name for the count above: a reader that drops the words
	// behind an expression needs a way to say when it will not, and it is
	// reached only where Semantics.TestReadsOneExpressionOffTheOperands says
	// yes. Every other column refuses those same lists as a count.
	TestIncorrectSyntax string
	// TestMissingBracket is `[` without its closing `]`. One verb, the closing
	// word that was wanted — `]`, or `]]` for the `[[` that is a command (see
	// syntax.Dialect.DoubleBracketIsACommand) — and every shell in the panel
	// words it differently, which is the whole reason these four are fields
	// rather than strings in the builtin.
	TestMissingBracket string

	// PrintfBadDateOperand is what the date-string `%T` says about an operand
	// it cannot read. No verbs, and it is a *warning*: the conversion still
	// writes the current time after it, and the status is 1.
	//
	// Only the dialect with that form has one — see
	// Semantics.PrintfTimeOperandIsADateString.
	PrintfBadDateOperand string

	// GetoptsBadOption is an option `getopts` does not have in its string.
	// Two verbs: the letter, and the sign of the word it came out of.
	//
	// The sign is `-` in every dialect but the one that reads a `+`-prefixed
	// word as an option too — see Semantics.GetoptsTakesAPlusPrefixedOption —
	// so the four that cannot see a `+` spell the `-` into the wording and
	// never name the second verb. It is there for the one that can, which
	// writes `bad option: +z` where it writes `bad option: -z`.
	GetoptsBadOption string
	// GetoptsMissingArgument is an option whose argument is not there. Same.
	GetoptsMissingArgument string
	// GetoptsNumericArgument is the argument of a `letter#` option that is
	// not a numeral — or that is not there at all, which the one dialect
	// with the type words the same way rather than as a missing argument.
	// One verb: the letter. Only the dialect that answers
	// Semantics.GetoptsOptionStringHasANumericType yes ever reaches it.
	GetoptsNumericArgument string
	// GetoptsNamesNoLine prints those with the shell's name and no line,
	// where this dialect gives a line to everything else.
	//
	// bash and ksh93, which is the whole of the third shape a location takes
	// here — dash prints no prefix at all (GetoptsUnprefixed) and zsh gives
	// `getopts` the same `file:line:` it gives everything. Measured
	// 2026-09-17 over a script file, through `-c` and through standard input
	// under `env -i PATH=/usr/bin:/bin LC_ALL=C`, for all three wordings the
	// builtin has: `loc.sh: -a: argument expected`, `loc.sh: -x: unknown
	// option` and `loc.sh: -n: numeric argument expected` in ksh93u+, against
	// `loc.sh: line 2:` in front of each here (#3438).
	GetoptsNamesNoLine bool
	// GetoptsUsageStatus is what `getopts` reports when it was not given
	// both the optstring and the name to write into. Zero means 2, which is
	// what dash, both bashes, ksh93 and BusyBox ash report; zsh alone says 1,
	// and it is the one column that writes no usage line there but counts
	// the operands instead. Measured 2026-09-14 — the script carries on in
	// all seven, so only the number differs (#2801).
	//
	// The line itself is Diagnostics.BuiltinUsage's `getopts` entry, shared
	// with the one a bad option earns in the two dialects that refuse one.
	GetoptsUsageStatus int
	// GetoptsUnprefixed prints them with neither a name nor a line. dash
	// alone, and the only diagnostic in the panel with nothing in front of
	// it at all.
	GetoptsUnprefixed bool

	// CdCannotChange is a directory `cd` could not move to. Two verbs,
	// positional because the shells order them differently and one does not
	// use the second at all: %[1]s is the operand as written and %[2]s the
	// reason.
	//
	//	bash   cd: /nope: No such file or directory
	//	dash   cd: can't cd to /nope
	//	ksh93  cd: /nope: [No such file or directory]
	//	zsh    no such file or directory: /nope
	//	ash    cd: can't cd to /nope: No such file or directory
	//
	// dash gives no reason at all, so `cd` onto a file and `cd` onto nothing
	// read identically there — the one shell where the message cannot tell
	// you which it was. BusyBox ash writes dash's verb and keeps the reason,
	// which is why it is a row here rather than one of dash's: measured
	// 2026-09-19, and it is the row the four-shell table left out.
	CdCannotChange string
	// CdNamesALeadingDotDotFromTheDirectory names a refused operand that
	// starts by climbing — `..`, and any `.` among the leading run — as the
	// path it climbs to: those leading components taken off the directory
	// the shell is logically in, and the rest of the operand written after
	// it exactly as typed. ksh93 alone, measured 2026-10-05 on 93u+
	// 2012-08-01 from `<d>/sub` (#6091):
	//
	//	../nosuch            cd: <d>/nosuch: [No such file or directory]
	//	./../nosuch/..       cd: <d>/nosuch/..: […]
	//	..//nosuch/..        cd: <d>//nosuch/..: […]
	//	../nosuch/../x       cd: <d>/nosuch/../x: […]
	//	deep/../../nosuch/.. cd: deep/../../nosuch/..: […]
	//	-P ../nosuch/..      cd: <d>/nosuch/..: […]
	//
	// and from a directory reached through a link, the link's own parent —
	// the logical one. An operand that climbs later than its first
	// component is named as written; bash, zsh, dash and ash name every
	// operand as written.
	CdNamesALeadingDotDotFromTheDirectory bool
	// CdStatus is what that reports. dash and BusyBox ash say 2; the three
	// bash columns, ksh93 and zsh say 1. Zero means the substrate's own, 1.
	CdStatus int
	// GlobNoMatch is a pathname expansion that matched no file, on the two
	// routes that refuse one: Semantics.GlobNoMatchIsError and the
	// UnmatchedPatternIsError match option. One verb, the pattern as it was
	// written. Empty means the substrate's own wording.
	//
	// A field rather than a constant because the two shells that reach it
	// disagree about the sentence and not about the event — `no matches
	// found: nosuch*` against `no match: nosuch*`, measured 2026-09-13 on
	// zsh 5.9.2 and bash 5.3.15 — and the substrate must not carry one
	// shell's spelling as everybody's.
	GlobNoMatch string
	// NumberedTildeTruncated warns that a numbered tilde's digits overflow a
	// 64-bit count: the digits read, then the rest of the word from the first
	// digit. Empty is no warning. See Runner.warnTruncatedTildeNumber.
	NumberedTildeTruncated string
	// PositionTruncated warns that a store names a positional parameter by
	// an index too wide for a signed 64-bit integer: the digits read, then
	// the index as written. Empty is no warning. See
	// Runner.warnATruncatedPosition.
	PositionTruncated string
	// CshNullGlobNoMatch is the sentence a word list under one shell's
	// `cshnullglob` writes when none of its patterns matched: no verbs. See
	// interp/cshnullglob.go.
	CshNullGlobNoMatch string
	// HashEmptyTable is what a bare `hash` says about the table this shell
	// does not keep. bash announces it, on standard output; dash, ksh93, zsh
	// and BusyBox ash print nothing, which the empty value means.
	//
	// Measured 2026-09-19, all seven columns, and the bash columns do not
	// answer alike: `hash table empty` is what bash 5.3 and bash 3.2 write
	// and what the *same binary called sh* does not — the as-sh column is
	// silent at 0 with the rest. The field is bash's, so the dialect is
	// right; the sentence is a bash-as-bash one and not a bash one.
	HashEmptyTable string
	// HashNotFound is a hashed name that resolves to nothing. One verb: the
	// name. Empty means the substrate's own wording.
	HashNotFound string
	// HashPathIsADirectory is `hash -p` handed a path that is a directory,
	// which is the one thing the letter checks the path for. One verb: the
	// path as it was written. Empty means the substrate's own wording. Only
	// the dialect with Semantics.HashTakesAPathToRemember reaches it.
	HashPathIsADirectory string
	// HashListing is the shape a bare `hash` prints the table in. See
	// HashListingForm.
	HashListing HashListingForm
	// HashDisabled is what every spelling of `hash` says while command
	// tracking is off, in the one dialect that closes the builtin with the
	// option — see Semantics.HashRefusesWhileTrackingIsOff, which is what
	// decides whether this is reached at all. No verbs.
	HashDisabled string
	// HashNamedDirNotFound is `hash -d name` for a name the named-directory
	// table has not got. One verb: the name. Empty means the substrate's own
	// wording. See Semantics.HashDefinesANamedDirectory.
	HashNamedDirNotFound string
	// HashNamedDirBadName is `hash -d` given a name that could never be read
	// back — one holding a `/`, which is where a `~name` stops. One verb:
	// the name as it was written, assignment and all.
	HashNamedDirBadName string
	// RehashTooManyArguments is `rehash` given a word of its own. The
	// builtin takes none — its whole job is the table — so any operand is a
	// count error rather than a name it could not find. One verb: the
	// builtin's name. Empty means the dialect has no `rehash`.
	RehashTooManyArguments string
	// UnhashNoOperands is `unhash` with nothing to remove, which is a count
	// error and not a removal of everything: the builtin has no spelling for
	// that. One verb: the builtin's name.
	UnhashNoOperands string
	// UnhashElementNotFound is `unhash` naming something the chosen table
	// has not got. **One sentence for all five tables**, which is measured
	// rather than shared for convenience: the commands, the aliases, the
	// suffix aliases, the functions and the named directories all answer
	// with the identical words in the dialect that has the builtin. Two
	// verbs: the builtin's name and the operand.
	UnhashElementNotFound string

	// CompleteNoSpec is `complete -p` or `-r` on a name nothing was
	// registered for — and `compopt` on one, which is why the builtin's own
	// name is `%[2]s` rather than written into the sentence: the two say the
	// same thing about the same table and each blames itself.
	CompleteNoSpec string

	// CompoptNoCompletion is `compopt` with no name outside a completion
	// function. No verbs.
	CompoptNoCompletion string

	// FunctionNameInvalid refuses to define a function whose name carries
	// punctuation, in the dialect that refuses one. One verb: the name.
	FunctionNameInvalid string
	// FunctionNameDiscipline replaces it when the name carries a dot, which
	// is a discipline function to the shell that says this.
	FunctionNameDiscipline string

	// NamespaceNameInvalid refuses a `namespace NAME { … }` whose word is not
	// a name. One verb: the word, as it was written.
	//
	// A runtime refusal and not a parse one, in the one dialect with the
	// construct: measured 2026-09-19 on ksh93u+ 2012-08-01, `namespace .ns {
	// x=1; }; echo after` writes `.ns: is not an identifier`, exits 1 and
	// never reaches the `echo`, where `namespace ns; echo after` is a syntax
	// error at 3. See [syntax.Dialect.NamespaceBlock] for the stage split.
	NamespaceNameInvalid string

	// NamespaceNameNotAVariable is that refusal for a word with no dot in it,
	// which the same shell words differently and blames differently. One
	// verb: the **store name**, which is the word with a dot in front of it.
	//
	// Measured on the same run, one script file per row:
	//
	//	namespace .ns  .ns: is not an identifier      the word, no prefix
	//	namespace a.b  a.b: is not an identifier      the same
	//	namespace a-b  .a-b: invalid variable name    a dot in front
	//	namespace 1x   .1x: invalid variable name
	//	namespace @    .@: invalid variable name
	//	namespace ""   .: invalid variable name
	//	namespace a[1] .a[1]: cannot be an array
	//
	// So the dot in the word is what picks the sentence, and a word without
	// one is reported as the name the shell was about to make.
	NamespaceNameNotAVariable string

	// NamespaceNameSubscripted is the third of those, for a word carrying a
	// subscript. One verb: the store name, as above.
	NamespaceNameSubscripted string

	// DirectoryOnPathStatus is what a PATH search whose only match was a
	// directory reports, in a dialect that keeps the directory as its
	// answer. dash says 127 — the message names the candidate and the
	// status says not found — where ksh93 and zsh say 126. Zero means 126.
	DirectoryOnPathStatus int

	// NotADirectoryIsNotFound reads ENOTDIR — a path that goes on through
	// something that is not a directory, `f/` or `f/x` with `f` a file — as
	// the path not being there: a command named by it is not found, at 127,
	// and a redirection's reason is the dialect's own not-there text, read
	// and write alike. dash and BusyBox ash, measured 2026-10-05 (#6092):
	//
	//	                 dash                            ash
	//	./exe/           ./exe/: not found         127   ./exe/: not found   127
	//	: < f/           cannot open f/: No such file    can't open f/: no such file
	//	: > f/x          cannot create f/x: Directory nonexistent
	//	                                                 can't create f/x: nonexistent directory
	//
	// where bash and ksh93 print the kernel's `Not a directory` at 126, and
	// zsh prints it at 127 — see NotADirectoryExecStatus.
	NotADirectoryIsNotFound bool

	// NotADirectoryExecStatus is the status a command named by a path the
	// kernel refused with ENOTDIR reports, where the wording is the
	// kernel's. zsh says `not a directory: ./exe/` at 127, measured
	// 2026-10-05 on 5.9.2 (#6092), the status it gives a path that is not
	// there; bash and ksh93 say 126. Zero means 126.
	NotADirectoryExecStatus int
	// CdHomeNotSet is `cd` with no operand and no HOME. One verb: the name.
	// Only the two dialects that treat it as an error say anything.
	CdHomeNotSet string
	// CdOldpwdNotSet is `cd -` with no OLDPWD. Same.
	CdOldpwdNotSet string
	// CdEmptyOperand is `cd ""`, and `cd` with HOME set to the empty string
	// in the one dialect that refuses that too. No verbs.
	//
	// A fifth branch rather than a shade of CdCannotChange or of
	// CdHomeNotSet: bash calls it `cd: null directory` and ksh93 `cd: bad
	// directory`, and neither sentence names a path or mentions HOME. The
	// three dialects that take an empty operand as somewhere say nothing, so
	// the empty value is their whole answer.
	CdEmptyOperand string
	// CdTooManyOperands is `cd` given more operands than it takes: two in
	// the dialects without the substitution form, three in the two with it.
	// No verbs.
	//
	// bash and zsh both say `cd: too many arguments` and leave different
	// statuses behind; ksh93 says nothing here and writes its usage block
	// instead, which is the field below.
	CdTooManyOperands string
	// CdTooManyOperandsShowsUsage writes BuiltinUsage["cd"] under that
	// refusal. True in ksh93, which writes the block and no sentence.
	//
	// Independent of the sentence rather than an alternative to it: nothing
	// stops a dialect writing both, and the two shells that write one each
	// write a different one.
	CdTooManyOperandsShowsUsage bool
	// CdTooManyOperandsStatus is what that refusal reports. Zero means
	// CdStatus, which is what a `cd` that could not move reports. bash and
	// ksh93 answer 2 here where their CdStatus is 1, because it is a usage
	// error rather than a directory that would not open; zsh answers 1 and
	// so needs nothing.
	CdTooManyOperandsStatus int
	// CdBadSubstitution is `cd old new` where old is not in the current
	// directory's path. One verb: the string that was not found.
	//
	// Only the two dialects with the form reach it, and they word it
	// differently enough that one of them names the operand and the other
	// does not: ksh93 says `cd: bad substitution` and zsh `cd: string not in
	// pwd: old`.
	CdBadSubstitution string

	// PrintfBadNumber is a numeric conversion given something that is not a
	// number. One verb: the operand.
	PrintfBadNumber string
	// PrintfCharConstantWarning is written beside the value an integer
	// conversion takes from a quoted operand that is not exactly one
	// character after its quote — and the status is then 1, though the
	// value is still printed. %[1]s is the operand. ksh93 alone; every other
	// column takes the first character, or zero, in silence. Measured
	// 2026-10-04 on ksh93u+ 2012-08-01: `printf '%d' "'AB"` is `printf:
	// warning: 'AB: invalid character constant` and 65 at 1, `"'"` the same
	// sentence and 0, and `"'é"` is 233 at 0 under UTF-8. Empty says
	// nothing.
	PrintfCharConstantWarning string
	// PrintfBadNumberStatus is what that reports. Zero means 1.
	PrintfBadNumberStatus int
	// PrintfIncompleteNumber is a numeric conversion given an operand whose
	// *front* was a number and whose tail was not. One verb: the operand.
	//
	// Empty means the dialect says what it says about an operand that is no
	// number at all, which is what bash and BusyBox ash do — `printf '%d'
	// 1.5` and `printf '%d' abc` are both `invalid number` there. dash is
	// the one column with two sentences: `not completely converted` for the
	// first and `expected numeric value` for the second.
	PrintfIncompleteNumber string
	// PrintfBadNumberEchoesPastTheBlanks quotes the refused operand back
	// from its first non-blank byte rather than as it was written.
	//
	// One column does: `printf '%d' "  7  "` is `invalid number '7  '` in
	// BusyBox v1.37.0, against bash's `printf:   7  : invalid number` and
	// dash's `printf:   7  : not completely converted`, which both keep the
	// blanks they were handed. Only the *leading* ones go — `'7  '` still
	// has its tail — which is the same asymmetry afterLeadingBlanks reads
	// the number by, and is what says the echo is of the reader's cursor
	// rather than of a trimmed operand.
	//
	// Measured in the pinned image on 2026-09-15 with `  x`, ` 1.5 `, ` `
	// and `  `: the first is `'x'`, the second `'1.5 '`, and the last two
	// are both `''`.
	PrintfBadNumberEchoesPastTheBlanks bool
	// PrintfBadHexNumber is that complaint where the operand was written
	// with a `0x` in front of it. One verb: the operand.
	//
	// bash has three bad-number sentences where the rest of the panel has
	// one or two, and the third one *names the base the leading read was
	// taken in*: `printf '%d' 0x10zz` is `invalid hex number` there against
	// the `invalid number` it gives `1.5` and `abc` (#2764). The value and
	// the status are the general sentence's in every row — only the wording
	// moves — which is why this is a diagnostic and not an axis.
	//
	// Measured 2026-09-14 against bash 5.3.15, and the condition is the
	// operand's *spelling* rather than the conversion or the value it
	// produced: it is asked of the operand as written, so ` 0x1z` and
	// `+0x10zz` and `-0x10zz` all take the general sentence, and `0X1z` does
	// too — the capital is not recognized, though the value 1 says the
	// number itself was read as hexadecimal. It reaches the float
	// conversions on the same terms: `printf '%f' 0x1.8p3zz` is
	// `invalid hex number` and `printf '%f' 0.5zz` is `invalid number`.
	//
	// Empty is the general sentence, which is what every column but bash
	// says for these operands.
	PrintfBadHexNumber string
	// PrintfBadOctalNumber is the same complaint for an operand written with
	// a leading zero. One verb: the operand.
	//
	// See PrintfBadHexNumber, whose measurement this shares. The condition is
	// a `0` followed by a decimal digit and nothing narrower: `08`, `09`,
	// `018`, `0778` and `00z` are all `invalid octal number` in bash 5.3.15,
	// and `0z`, `0_8`, `0.5` and `0+` are `invalid number` — so it is not
	// "the octal reading failed" but "the operand is spelled like an octal
	// number". `08` at `%f` is a perfectly good 8 and earns no complaint at
	// all; `08zz` there earns this one.
	PrintfBadOctalNumber string
	// PrintfNumberOutOfRange is an operand that is a number C cannot hold —
	// `1e400` at `%f`, `99999999999999999999` at `%d`, and `1e-320`, which
	// underflows. One verb: the operand.
	//
	// Empty means the dialect's ordinary bad-number sentence, which is what
	// BusyBox ash writes. bash and dash write C's `strtod` errno back
	// instead, in both directions: `Result too large` is the sentence for
	// the underflow as well, which is what says it is reporting `ERANGE`
	// rather than a reading of the operand.
	PrintfNumberOutOfRange string
	// PrintfArithOperandFailure wraps the arithmetic complaint a refused
	// operand earns where PrintfNumberOperand is PrintfNumberArithmetic.
	// One verb: the sentence the same expression would earn in `$(( ))`.
	//
	// Empty means the sentence as it stands, which is zsh — `printf '%d'
	// 42abc` and `echo $((42abc))` are the same line there. ksh93 puts the
	// builtin's name in front of it.
	PrintfArithOperandFailure string
	// PrintfArithArgumentType is a **second** line one column writes after
	// that complaint, naming the conversion character rather than the
	// operand. One verb: the conversion character — `d`, `f`, `x` — or the
	// constant `.` where what was being read was a `*` operand.
	//
	//	printf '%d' 42abc   ksh93: printf: 42abc: arithmetic syntax error
	//	                           printf: warning: invalid argument of type d
	//	printf '%f' 42abc   ksh93: …type f
	//	printf '%*d' 42abc 7  ksh93: …type .
	//
	// Setting it turns on a **split in the status** as well, and the two are
	// one observation rather than two: every row that earns the second line
	// reports 1 and every row without it reports 0 (#2765). What parts them
	// is whether the failure was the *reading of the operand as a number* —
	// a numeral the reader refused, or a number with text left over after
	// it — or something about the expression around it.
	//
	//	printf '%d' 42abc   two lines, 1     the reading failed
	//	printf '%d' 0b11    two lines, 1
	//	printf '%d' '3 4'   two lines, 1     text left over
	//	printf '%d' 1/0     divide by zero, 0    the expression failed
	//	printf '%d' '1+'    more tokens expected, 0
	//	printf '%d' '&&'    arithmetic syntax error, 0
	//	printf '%d' '1++'   assignment requires lvalue, 0
	//
	// Measured 2026-09-14 against ksh93u+ over seventeen operands. Two of
	// them do not follow and are recorded rather than reproduced, because
	// both come from a *different* reading of the operand rather than from
	// this rule: `printf '%d' '9)'` is `unbalanced parenthesis` at 0 there
	// and a bad operator at 1 here, and `printf '%d' 'x['` is two lines at 1
	// there and a bad operator at 1 here — ksh93 reads a `)` as a
	// parenthesis and a `[` as a subscript where this shell's parser calls
	// both an operator it cannot use. A grammar that told those two apart
	// would answer both rows without touching this rule.
	//
	// Empty is the other six columns, four of which never reach an
	// arithmetic reading at all and one of which — zsh — says only the one
	// sentence and reports 1 for every row.
	PrintfArithArgumentType string
	// PrintfIntegerOverflow is a value an *integer* conversion cannot hold,
	// in the one column that says so. One verb: the operand.
	//
	//	printf '%d' 99999999999999999999
	//	  ksh93: 9223372036854775807, and
	//	         printf: warning: 99999999999999999999: overflow exception, 1
	//	printf '%f' 99999999999999999999
	//	  ksh93: 100000000000000000000.000000, in silence, at 0
	//
	// So the range is the *conversion's* and not the operand's, which is
	// what parts this from PrintfNumberOutOfRange above: that one is C's
	// `ERANGE` on the reading, reported by bash and dash at `%f` as well
	// (#2727), and this is a number the reading handled perfectly well and
	// the conversion cannot (#2765).
	//
	// Asked only of a finite value. An operand that overflows a *double*
	// answers `0` in that column rather than an infinity — `printf '%d'
	// 1e400` is `[0]` in silence at 0 there, because its evaluator reads the
	// literal as zero — and that is the evaluator's answer rather than
	// `printf`'s. #2766 is where it belongs.
	//
	// Empty is the other six columns, which say nothing about it.
	PrintfIntegerOverflow string
	// PrintfFieldBeyondAnInt is a width or a precision past the C `int` it
	// would be stored in, in the two columns that refuse one. No verbs: both
	// name the trouble rather than the number.
	//
	//	printf '[%21474836470s]' x
	//	  bash 5.3: printf: Value too large to be stored in data type, 1
	//	  dash:     printf: xvsnprintf failed, 2
	//
	// Empty in the four columns that do not refuse — see
	// Semantics.PrintfFieldBeyondAnInt, which is what decides whether this is
	// reached at all.
	PrintfFieldBeyondAnInt string
	// PrintfFieldBeyondAnIntStatus is what that reports. Zero means 1, which
	// is bash's; dash sets 2.
	PrintfFieldBeyondAnIntStatus int
	// PrintfBadVerb is a conversion this shell does not have. Two verbs, and
	// the panel splits evenly between them: %[1]s is the conversion
	// character alone and %[2]s is the whole directive as written, so `%lQ`
	// is `Q` for half of them and `%lQ` for the other half.
	PrintfBadVerb string
	// PrintfPositionOutOfRange is a conversion naming an argument past the
	// pass's — `%[1]d` the position. Empty is the core's wording. Reached
	// only where Semantics.PrintfArgumentPositions has positions.
	PrintfPositionOutOfRange string
	// PrintfBadVerbStatus is what that reports. Zero means 1.
	PrintfBadVerbStatus int

	// PrintfBadVerbNamesTheRestOfTheFormat names, in PrintfBadVerb's second
	// verb, the whole of the format from the conversion's `%` to its end, as
	// it was written, rather than the directive alone. BusyBox ash 1.37.0:
	// `printf 'a%kb\n'` is `%kb\n: invalid format`, measured 2026-10-03 in
	// the pinned image.
	PrintfBadVerbNamesTheRestOfTheFormat bool
	// PrintfMissingVerb is a format that ended before its conversion
	// character — `%`, `%5`, `%ll` with nothing after them. One verb: the
	// whole directive as written, since there is no conversion character in
	// it to name.
	//
	// It is a separate wording and not the bad-conversion one with an empty
	// name. bash has a second complaint for it, `missing format character`,
	// and names the directive in it where its ordinary one names the
	// character; zsh reuses `invalid directive`; dash names nothing at all,
	// so its wording takes no verb.
	PrintfMissingVerb string
	// PrintfMissingVerbStatus is what that reports. Zero means 1.
	PrintfMissingVerbStatus int
	// PrintfCountBadNameStatus is what a `%n` whose operand is not a name
	// reports, where that is not the number the builtin's other bad names
	// carry in BuiltinBadNameStatusFor.
	//
	// One column has one: bash answers 2 for `printf -v '1x' %s Q`, which is
	// `printf`'s usage number, and 1 for `printf 'abc%n' '1bad'`, which is
	// an ordinary runtime failure. Measured 2026-09-26 under `LC_ALL=C` from
	// a script file. zsh and ksh93 answer 1 to both and leave this zero,
	// which means the builtin's own.
	PrintfCountBadNameStatus int
	// PrintfCountNameIsAnArray is what a `%n` whose operand carries a
	// subscript is refused with, where the dialect words that differently
	// from a word that could never be a name at all. One verb: the operand
	// as written.
	//
	// One column: ksh93u+ says `printf: arr[2]: cannot be an array` where
	// its ordinary bad-name sentence is `printf: 1bad: invalid variable
	// name`. bash says `` printf: `arr[2]': not a valid identifier `` to
	// both and leaves this empty; zsh takes the element and never reaches a
	// refusal at all — see Semantics.PrintfCountOperandTakesASubscript.
	PrintfCountNameIsAnArray string
	// PrintfDirectiveDropsLengthModifiers writes the directive back without
	// the length modifiers it carried, in the two complaints above.
	//
	// One column: BusyBox ash names the `%` alone where every other shell
	// names what was written. Measured 2026-09-17 in the digest-pinned alpine
	// image, BusyBox v1.37.0 — `printf '%z' x` is `ash: %: invalid format`,
	// `%lz` and `%llz` and `%hhz` are the same sentence, `%5.2lz` is
	// `%5.2: invalid format` and `%+ #0z` is `%+ #0`, so it is the modifiers
	// and not the flags, the width or the precision that go. `%zq` is `%q`,
	// which is the control saying a conversion character survives the drop.
	//
	// A bool rather than a letter set, because the letters are exactly the
	// ones Semantics.PrintfLengthModifiers just read past: a dialect that
	// quoted a *different* set from the one it scans would be two facts, and
	// nothing measured is that.
	//
	// One row is measured and not modeled. That shell reads `q` as a
	// modifier it keeps and does not implement, so `%qd` is `%qd: invalid
	// format` there and `%q` here — `%jd` and `%td` are the same shape. It is
	// not this field, and it is not the scan either, since `%qd` fails where
	// `%zd` succeeds (#3141).
	PrintfDirectiveDropsLengthModifiers bool
	// PrintfMissingHexDigit is a `\x` in a format with no hexadecimal digit
	// after it. No verbs.
	//
	// Only the dialect that leaves the escape standing says anything, and it
	// is a warning rather than a failure: bash writes
	// `printf: missing hex digit for \x`, writes the two characters, and
	// still reports success. The dialects that read an empty digit run as a
	// zero write the NUL and say nothing.
	PrintfMissingHexDigit string
	// PrintfMissingUnicodeDigit is a `\u` or a `\U` with no hexadecimal digit
	// after it. One verb: the escape letter as written, so one wording covers
	// both spellings.
	//
	// Only the dialect that leaves the escape standing says anything, and it
	// is the same warning-without-failure PrintfMissingHexDigit is: bash
	// writes `printf: missing unicode digit for \u`, writes the two
	// characters, and still reports success. The dialect that reads an empty
	// run as a zero writes the NUL and the one that ends the pass ends it,
	// and neither says a word.
	PrintfMissingUnicodeDigit string
	// PrintfUsage is `printf` with no format at all. No verbs.
	// PrintfBadOption is a leading `-` word this dialect does not know. One
	// verb: the word as written.
	//
	// bash `printf: -q: invalid option`, dash `printf: Illegal option -q`,
	// ksh93 `printf: -q: unknown option`. zsh has none, because it takes an
	// unknown one as the format instead.
	PrintfBadOption string

	// PrintfBadOptionShowsUsage follows that complaint with the usage line.
	// bash and ksh93 do; dash prints the complaint alone.
	PrintfBadOptionShowsUsage bool

	// UmaskBadMask is a mask `umask` could not read. One verb: the operand
	// as written — except in zsh, which names nothing.
	//
	// bash `umask: 9999: octal number out of range`, dash
	// `umask: Illegal number: 9999`, ksh93 `umask: 9999: bad number`, zsh a
	// bare `bad umask`.
	UmaskBadMask string

	// UmaskBadMaskStatus is what that reports. Zero means the substrate's
	// own, which is 1 — dash alone says 2.
	UmaskBadMaskStatus int

	// UmaskBadSymbolicMode is a symbolic mode it could not read. Two verbs:
	// the whole argument and the character that stopped it.
	//
	// The panel splits on which to name. dash and ksh93 quote the argument
	// back — `umask: Illegal mode: u=q`, `umask: u=q: bad format` — while
	// bash and zsh name the character and say what kind it was.
	UmaskBadSymbolicMode string

	// AliasNotFound is `alias` naming one the table does not hold. Two verbs:
	// the builtin and the name.
	//
	//	bash   alias: nope: not found
	//	dash   alias: nope not found
	//	ksh93  nope: alias not found
	//
	// zsh prints nothing, which AliasReportsNotFound answers rather than an
	// empty string here — an empty wording means "the substrate's own".
	AliasNotFound string

	// AliasNotFoundUnprefixed writes it without the shell and line in front,
	// which dash and ksh93 do here and almost nowhere else.
	AliasNotFoundUnprefixed bool

	// AliasInvalidName is `alias` refusing a name that holds a character an
	// alias may not carry — see Semantics.AliasNameRefusedCharacters for
	// which characters those are and which shells check at all. Three verbs:
	// the builtin, the name, and the whole operand as it was written.
	//
	//	bash   alias: `a$b\': invalid alias name
	//	ksh93  alias: a$b=echo: invalid alias name
	//
	// The two that check word it differently in exactly one way that
	// matters: bash names the *name* and quotes it, ksh93 names the whole
	// operand and quotes nothing — so a definition shows its value there and
	// not here. A bare lookup gives ksh93 the same two verbs, since the
	// operand is then the name.
	AliasInvalidName string

	// AliasInvalidNameUnprefixed writes it without the shell and line in
	// front, which ksh93 does here as it does for AliasNotFound.
	AliasInvalidNameUnprefixed bool

	// UnaliasNotFound is the same for `unalias`, and is a separate field
	// because zsh words it differently from anything its `alias` says — "no
	// such hash table element: nope", where its `alias` says nothing at all.
	UnaliasNotFound string

	// UnaliasNotFoundUnprefixed is that question for the `unalias` wording.
	UnaliasNotFoundUnprefixed bool

	// UnaliasUsage is what `unalias` prints when given no name and no -a.
	// Empty means it prints nothing, which is dash.
	UnaliasUsage string

	// UnsetNoOperands is what `unset` prints when it has nothing to unset:
	// no operand at all, no name after `-v` or `-f`, and no pattern after
	// `-m`. One verb, the builtin's name — which is `unfunction` where the
	// dialect renames the `-f` half, since the complaint follows the invoked
	// word.
	//
	// One field rather than one per spelling because the panel answers it
	// once: measured 2026-09-08, zsh 5.9.2 writes the same `not enough
	// arguments` for every spelling it has, and bash 5.3, bash 3.2 and dash
	// are silent at 0 for every one they have. Empty is therefore a real
	// answer and not a gap — the dialect says nothing and the builtin
	// succeeds.
	//
	// Re-measured 2026-09-19 across all seven columns: bash-as-sh and
	// BusyBox ash are silent at 0 too, so the silent group is five of the
	// seven and zsh is alone in complaining. Neither was named before, and
	// the ash column is the one whose dialect value the sentence was also a
	// claim about.
	//
	// ksh93 is the one member this does not cover: it answers with its usage
	// line and ends the script, `unset` being one of its special builtins.
	// That is the usage-line shape and not this sentence, so it is recorded
	// in the corpus rather than approximated here.
	UnsetNoOperands string

	// UnsetNoOperandsIsAUsageError answers that same `unset` with the
	// builtin's usage line, at the status a bad option draws, and ends the
	// script where a special builtin's bad option does. The ksh93 shape the
	// paragraph above leaves out, measured 2026-10-03 on 93u+: `unset`,
	// `unset -v` and `unset -f` each write `Usage: unset [-nfv] name...` with
	// nothing in front of it and end a script at 2, a subshell around it
	// ends at 2 and `command unset` reports 2 and carries on.
	UnsetNoOperandsIsAUsageError bool

	// UnaliasUsageUnprefixed writes that without the shell and line in front.
	UnaliasUsageUnprefixed bool

	// UnaliasNoOperandStatus is what that reports. Zero means 2, except where
	// UnaliasUsage is empty and nothing was wrong, which is 0.
	UnaliasNoOperandStatus int

	// UnaliasNoPattern is `unalias -m` with no pattern after it. No verbs.
	// Only the dialect with the letter has anything to say — see
	// Semantics.AliasOperandsCanBePatterns — and it is a separate sentence
	// from the no-operand answer above because the plain form is a usage
	// line there and this one is not.
	UnaliasNoPattern string

	// UnaliasAllWithOperands is `unalias -a` given a name as well. No verbs.
	// Only zsh refuses it, which UnaliasAllRefusesOperands answers.
	UnaliasAllWithOperands string

	// TypeAlias is the sentence `type` and `command -V` write for a name the
	// alias tables hold. Two verbs: the name and the body.
	//
	// Every dialect in the panel has one and they are not the same sentence:
	// dash, ksh93 and zsh say `a is an alias for echo hi` and bash says
	// ``a is aliased to `echo hi'``.
	TypeAlias string
	// TypeGlobalAlias and TypeSuffixAlias are that sentence for the two
	// other kinds, in the one dialect that has them. Empty means the dialect
	// has no such kind and TypeAlias answers for whatever it finds.
	//
	// A suffix alias's verb is the *extension*, not the word that was asked
	// about: `whence -v p.txt` is `txt is a suffix alias for cat`.
	TypeGlobalAlias string
	TypeSuffixAlias string
	// TypeAliasQuotesValue writes the body the way the listing would quote
	// it. ksh93 alone: `a is an alias for 'echo hi'` beside its
	// `a='echo hi'`, where dash and zsh write the body raw and bash's own
	// wording carries the quotes.
	TypeAliasQuotesValue bool
	// CommandVAlias is what `command -v` writes for one. One or two verbs:
	// three dialects write the line their `alias` listing would print,
	// `alias %[1]s=%[2]s` with the body quoted, and ksh93 writes the quoted
	// body alone.
	CommandVAlias string

	// AliasListPrefix goes in front of every line of a listing. `alias ` in
	// bash, which is what makes its output text that can be read back, and
	// empty in dash, ksh93, zsh and BusyBox ash.
	//
	// Measured 2026-09-19, all seven columns, and as with HashEmptyTable the
	// bash columns split: bash 5.3 and bash 3.2 write `alias a='echo hi'` and
	// the same binary called sh writes `a='echo hi'` with no prefix. So the
	// prefix is what bash does as bash, and the column that answers a `sh`
	// question about it is answering about POSIX mode rather than about the
	// dialect this field belongs to.
	AliasListPrefix string

	// AliasListingInvalidName is the warning `alias -L` writes instead of a
	// line for an entry whose **name** cannot be spelled as an assignment,
	// which is a name holding an `=`: the first one would split the line in
	// the wrong place, so a listing that claims to write the entry back
	// cannot write that one back at all.
	//
	// Reachable in one dialect only, which is why this is a wording and not
	// an axis: the others refuse such a name at the door, and only zsh has
	// a route that plants one anyway — `aliases[x=y]=z`, storing through the
	// tied parameter rather than through the builtin. Empty means the entry
	// is listed like any other, which is what every dialect that cannot hold
	// one wants.
	//
	// `%[1]s` is the name, and this dialect writes it in single quotes.
	//
	// Measured 2026-09-30 against zsh 5.9.2, `zsh -f` on a script file under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C` with a scratch `HOME`:
	//
	//	aliases[x=y]=z; alias -L     the presets alone on stdout, and
	//	                             `invalid alias 'x=y' encountered while
	//	                             printing aliases` on stderr, at 0
	//	two invalid, one valid       the valid row, and two warnings in name
	//	                             order
	//	aliases[=ab]=z / [=]         the same, so it is the character and not
	//	                             the shape of the rest
	//	alias -sL, alias -gL         the same for the other two kinds
	//	alias -mL 'x*'               the same: the *defining* form decides,
	//	                             not the road that reached it
	//
	// The status stays 0: this is a warning and the listing goes on. And the
	// forms that are **not** defining print the entry without a word —
	// plain `alias`, `-r`, `-m` and `+` all write `'x=y'=z` or `x=y` in both
	// shells — which is what says the rule is about a line that would be run
	// back rather than about the entry being illegitimate.
	AliasListingInvalidName string
	// UmaskBadSymbolicOperator is that complaint where what was wanted was
	// one of `+-=` rather than one of `rwx`, for the two dialects that tell
	// them apart: bash says "invalid symbolic mode operator" against
	// "invalid symbolic mode character", and zsh "bad symbolic mode
	// operator" against "bad symbolic mode permission".
	//
	// Empty means the dialect says the same thing to both, which is dash and
	// ksh93 — they name the argument and never reach the question.
	UmaskBadSymbolicOperator string
	// UmaskWhoAloneIsANumericComplaint answers `umask g` with the wording a
	// number it could not read gets, rather than with a symbolic one. zsh
	// alone, which says `bad umask` there and `bad symbolic mode operator:
	// X` for `umask X` — so which complaint it reaches for is not the same
	// question as whether it refuses.
	UmaskWhoAloneIsANumericComplaint bool

	// HereDocumentAtEOF is what a shell says about a here-document whose
	// delimiter never arrived, taking the line it began on and the delimiter
	// that was wanted. Empty means nothing is said, which is three of the
	// four — silence is the answer here rather than a missing wording.
	//
	// The remark is located where the input ran out and names the other line
	// inside itself, which is why it takes a line as a verb at all.
	HereDocumentAtEOF string

	// HeredocCarriedOutOfSubstitution is what a shell says when a
	// here-document a substitution's text opened is fed from the lines after
	// the enclosing command. Empty means nothing is said, which is every
	// column but one — ksh93 does it for `<( )` in silence.
	//
	// It takes the count and the plural suffix, in that order, because the
	// one shell that says anything writes the number and makes its noun
	// agree with it. Measured 2026-09-20 from a script file: one document is
	// `warning: command substitution: 1 unterminated here-document` and two
	// are `... 2 unterminated here-documents`, both on the enclosing
	// command's line. The suffix is derived from the count rather than being
	// a second wording, which is the whole of the English in it.
	//
	// See syntax.RemarkHeredocCarriedOut and
	// syntax.Dialect.HeredocBodyFromAfterTheCommand.
	HeredocCarriedOutOfSubstitution string

	// SubstitutionDroppedANul is what a shell says when a command
	// substitution took in a NUL and dropped it — see
	// Semantics.NulInAValue, which decides the dropping. Empty means nothing
	// is said, which is every column but one.
	//
	// Measured 2026-10-01: bash 5.3.20 writes `warning: command substitution:
	// ignored null byte in input` once per substitution, however many NULs
	// it held, on the line of the command the substitution is in, and goes on
	// with the byte dropped — `$?` is still the body's status. `$(<file)`,
	// backquotes and `${ … ;}` say it too. bash 3.2.57, dash 0.5.12 and
	// BusyBox ash 1.37.0 drop the byte and say nothing; ksh93 and zsh do not
	// drop it, so the question does not arise there. `read` dropping a NUL is
	// silent in every column.
	SubstitutionDroppedANul string

	// BackquoteObsolete is what a shell says about the older command
	// substitution, `` `…` ``. Empty means nothing is said, which is five of
	// the six columns.
	//
	// Measured 2026-09-12 from a script file: ksh93u+ writes `warning: line
	// 1: ` + "`" + `...` + "`" + ` obsolete, use $(...)` for every backquote it reads, and
	// dash, bash 5.3, bash-as-sh, bash 3.2 and zsh 5.9.2 read one without a
	// word. It accompanies a refusal as well, warning first: a backquote
	// that never closes draws both.
	//
	// **Only where the shell is not going to run the program**, which is
	// measured rather than assumed and is the half the issue that asked for
	// this had wrong. `ksh -n bq.sh` writes it and `ksh bq.sh` writes
	// nothing at all, on the same file; a backquote typed at an interactive
	// prompt is silent too. See RemarkOnlyWhenNotRunning, which is how the
	// front end knows to hold it back.
	// It takes the line the backquote stands on, because this dialect
	// carries the line inside the sentence rather than in the location in
	// front of it — see RemarkNamesItsOwnLine.
	BackquoteObsolete string

	// OperatorsNotSeparated is what a shell says about two operators written
	// with no blank between them — `a&;b`, `(:);(:)`, `if |; then :; fi`. It
	// takes the line, the first operator and the second. Empty means nothing
	// is said, which is five of the six columns.
	//
	// Measured 2026-09-12 from a script file: ksh93u+ writes `warning: line
	// 1: use space or tab to separate operators & and ;` and dash, bash 5.3,
	// bash-as-sh, bash 3.2 and zsh 5.9.2 read the same text without a word.
	//
	// It is advice about *layout* and not about the construct: `a |; b`
	// draws nothing and is refused exactly as `a|;b` is, and half the shapes
	// that draw it — `(:);(:)`, `echo a&;b` — parse and run. So it
	// accompanies a refusal on some inputs and stands alone at status 0 on
	// others, which is what makes it a remark rather than a fact on the
	// error.
	//
	// **Only where the shell is not going to run the program**, the same as
	// BackquoteObsolete and measured the same way: `ksh -n s.sh` writes it
	// and `ksh s.sh`, `ksh -c` and `ksh < s.sh` write nothing at all on the
	// same text. See RemarkOnlyWhenNotRunning.
	//
	// The line rides inside the sentence rather than in the location in
	// front of it — see RemarkNamesItsOwnLine.
	OperatorsNotSeparated string

	// FunctionNameIsAnAlias is a function being defined under a name the
	// alias table holds, in the one column that refuses it. Two verbs, and
	// only the second is ordinarily used: %[1]d is the line and %[2]s is the
	// name.
	//
	//	zsh   defining function based on alias `zz'
	//
	// Empty everywhere else: the other four columns either expand the alias
	// or decline it in silence — see syntax.Dialect.AliasAtAFunctionName.
	// The remark is followed by the ordinary parse failure at the
	// parentheses, which is why it is a remark rather than the error itself.
	FunctionNameIsAnAlias string

	// RemarkNamesItsOwnLine has a remark's wording carry the line it is
	// about, so the location in front of it says only who is speaking.
	//
	// ksh93 writes `<script>: warning: line 1: ` + "`" + `...` + "`" + ` obsolete, use
	// $(...)` where bash writes `<script>: line 2: warning: here-document at
	// line 1 …` — the same split its syntax errors make, which
	// ParseFailureNamesItsOwnLine already records for those. Measured
	// 2026-09-12 from a script file.
	RemarkNamesItsOwnLine bool

	// WaitBadJob is an operand to `wait` that names neither a process nor a
	// job, taking the word. Four wordings across the panel and no two alike:
	// one quotes it and names both things it could have been, one calls it an
	// illegal number, one lists what it would have taken, and one calls it a
	// job that was not found.
	WaitBadJob string
	// WaitBadJobStatus is what that reports. Zero means the substrate's own,
	// which is 2. Three answers: 1, 2, and the 127 of a command that is not
	// there — which is what the dialect saying "job not found" takes the
	// operand to have been.
	WaitBadJobStatus int

	// WaitNoSuchJob is a job spec `wait` cannot resolve — asked past
	// Semantics.WaitReportsAMissingJob, whose No is the engine that says
	// nothing at all. One verb: the spec as written. The status rides
	// WaitNoSuchJobStatus; zero means 127, a missing command's number,
	// which two of the three that speak report.
	WaitNoSuchJob       string
	WaitNoSuchJobStatus int

	// AmbiguousJobSpec is `%name` matching more than one job, in the one
	// engine that refuses it — see Semantics.AmbiguousJobNameIsRefused.
	// Two verbs: the builtin, and the text with its `%` already stripped,
	// which is how the engine writes it.
	AmbiguousJobSpec string

	// WaitJobStopped is what a *bare* `wait` says about a job it has given
	// up on because the job stopped — Semantics.WaitGivesUpOnAStoppedJob.
	// Two verbs: the job's number and its process id. Empty means nothing is
	// said, which is every dialect that does not give up at all.
	WaitJobStopped string
	// WaitForJobStopped is the same thing said by a `wait` that *named* the
	// job, which bash words differently and from the other side of its own
	// machinery. One verb: the job's number. The status is not a wording —
	// it is 128 plus the stop signal, the number a command that signal
	// killed reports.
	WaitForJobStopped string

	// WaitingSignalLostItsTrap is what a shell says at the turn of a signal
	// that was waiting with a handler and lost it to an earlier handler of
	// the same batch — Semantics.WaitingSignalWithoutItsTrapIsResent. Two
	// verbs: the signal's number on this platform, and 0 where the trap went
	// back to the default or 1 where it now ignores the signal. Empty means
	// nothing is said.
	//
	// Measured 2026-11-01 on bash 5.3.20 under `-c`: `bash: line 2: warning:
	// run_pending_traps: bad value in trap_list[31]: 0x0` for USR2 on darwin
	// after `trap - USR2`, and `0x1` after `trap '' USR2`, on the line of the
	// command the two signals waited for. bash 3.2.57 says the same with no
	// line. No other column says anything.
	WaitingSignalLostItsTrap string
	// WaitingSignalResent is the second thing the same shell says, where the
	// trap went back to the default, as it sends the signal to itself again.
	// Two verbs: the signal's number on this platform, and its name without
	// the SIG. Measured with the first: `run_pending_traps: signal handler is
	// SIG_DFL, resending 31 (SIGUSR2) to myself`, with the same prefix.
	WaitingSignalResent string

	// DeclarePrintBadLayout is the declaration builtin refusing a `-p`
	// number it has no layout for — `%[1]s` the builtin, `%[2]s` the number.
	// Empty is the core's wording, which is zsh's: `bad argument to -p: 2`.
	DeclarePrintBadLayout string
	// DeclareAttachedNumberRefused is the declaration builtin refusing a
	// number attached to its letter with more of the word behind it —
	// `%[1]s` the builtin, `%[2]s` what the number is (`base`, `precision`,
	// `width`), `%[3]s` the rest of the word. Empty is the core's wording,
	// which is zsh's: `bad width value: 3x`. See
	// Runner.attachedNumberBeforeMoreLetters.
	DeclareAttachedNumberRefused string
	// WaitNotOurChild is a number that is a plausible process id and is not
	// one of this shell's children, taking the number. Empty means nothing
	// is said, which is two of the four — the status is 127 in all of them
	// either way, so silence here is a wording rather than a behavior.
	WaitNotOurChild string

	// AliasIllegalOptionCombination is `alias -g -s`, which asks for both
	// kinds at once. They are two namespaces, so no call can be about both:
	// measured `illegal combination of options` at status 1, whether the
	// call would have defined or listed. Only the dialect with both letters
	// reaches it.
	AliasIllegalOptionCombination string

	// DeclareHideStringMissing is what a declaration says when its `-h`
	// letter has no string behind it, in the dialect where that letter takes
	// one. One verb: %[1]s the builtin's own name. Measured 2026-09-14 on
	// ksh93u+ 2012-08-01, `typeset -h` is `typeset: -h: string argument
	// expected` followed by that shell's usage block, at 2 and fatally.
	//
	// Empty is every other dialect, where the letter takes no argument and
	// this cannot be reached — see Semantics.DeclareHideInScopeLetter.
	DeclareHideStringMissing string

	// UnimplementedOptionLetters are, per builtin, the option letters this
	// dialect has and this shell does not.
	//
	// They are said to be *missing* rather than refused as unknown, because
	// refusing an option the shell really has is a different and worse
	// answer than not having it yet — and a script that meets it gets told
	// which of the two happened.
	UnimplementedOptionLetters map[string]string

	// UnimplementedOptionLettersOnAFunctionLine are the same thing narrowed
	// to a declaration that also carried `-f`: letters this shell really has
	// on a *variable* line and does not have on a function one.
	//
	// Strictly narrower than [UnimplementedOptionLetters] and never derived
	// from it, for the reason [MarkingLettersUnderPlus] is written out too —
	// a letter belongs to one list or the other, per position, and never by
	// inference. The reason it needs a list of its own is that one letter can
	// name two facilities: ksh93's `-u` is the upper-case attribute, which
	// this shell has, and on a `-f` line it marks a name to be read from
	// `$FPATH`, which it does not. Putting `u` in the wider list would refuse
	// `typeset -u v=abc`, which works.
	//
	// The sentence is [UnimplementedOptionLetters]' own — a letter the
	// dialect really has and this shell has not got to yet — so the two lists
	// differ in *where* they apply and not in what they say.
	//
	// Only a letter's own last sign under a minus counts, which is the rule
	// [MarkingLettersUnderPlus] measures from the other side: `typeset +fu`
	// is a names-only listing in ksh93 and not a marking, so the plus form
	// has nothing missing to refuse.
	UnimplementedOptionLettersOnAFunctionLine map[string]string

	// TracedFunctionListingLine is the line a listing writes **inside** the
	// body of a function marked for tracing — see
	// Semantics.FunctionTraceLetters for the mark.
	//
	// Inside rather than after, which is what keeps it out of
	// [Runner.functionAttributeLine]: measured 2026-09-28 on zsh 5.9.2,
	// `f() { print A }; functions -t f; functions` writes
	//
	//	f () {
	//		# traced
	//		print A
	//	}
	//
	// where the one other shell with a trace mark writes a `declare -ft f`
	// row under the closing brace instead. The line takes the listing's own
	// indent, so `functions -x2` writes it with two spaces, and the same
	// text goes in for both letters — `-T` is not said differently.
	//
	// It is not in the `functions` **parameter**: `${functions[f]}` is the
	// body without it in the same run, which is why this is the listing's
	// wording and not something the printer puts in the tree.
	//
	// Empty — every column but one — writes no such line.
	TracedFunctionListingLine string

	// VariableOnlyLettersOnAFunctionLine are letters a declaration builtin
	// refuses when the same line also names **functions** — `-f`, or `-F`
	// where that is the function listing — with operands: `NAME: -X: invalid
	// option` at 1, the usage line not written and nothing on the line done.
	// Keyed by the builtin's name.
	//
	// Measured 2026-09-16 on bash 5.3.20: `declare -f -a f`, `declare -F -i
	// f`, `typeset -f -A f` and `declare -fn f` all refuse, where the same
	// letters under a plus, or with no operand, or beside `-p`, are a silent
	// 0 — and `-l`, `-u`, `-c` and `-t` are taken as attributes of the
	// function rather than refused. So these are the letters that make a
	// kind of variable a function cannot be, and not an arbitrary subset.
	//
	// **The order of the string is a rank.** Where a line writes more than
	// one, the letter named is the one earliest here, whatever order the
	// line wrote them in. Measured 2026-10-03 on bash 5.3.20: `typeset -fan
	// a` and `typeset -f -A -n a` name `-n`, `-fAi` and `-fai` name `-i`,
	// and `-faA` and `-fAa` both name `-A` — so `niAa`.
	VariableOnlyLettersOnAFunctionLine map[string]string

	// MarkingLettersUnderPlus and MarkingUnderPlusRefusal are a pair, and
	// both or neither: letters with no wording say nothing, and a wording
	// with no letters reaches nothing.
	//
	// MarkingLettersUnderPlus names the letters out of
	// [Semantics.FunctionLettersThatMarkUndefined] that a `-f` declaration
	// refuses outright when the letter's own last sign is a plus. It is
	// **strictly narrower** than that field rather than derived from it, and
	// that is the whole reason it exists — measured 2026-09-12 on zsh 5.9.2,
	// with `f1` waiting to be defined:
	//
	//	functions +u      invalid option(s), 1
	//	typeset +fu       invalid option(s), 1
	//	typeset -fu +u    invalid option(s), 1 — the letter's last sign
	//	typeset +fu -u    0, and the marking happens as usual
	//	functions +U      0, and it is a listing narrowed to the U-marked
	//
	// So `u` is refused under the sign and `U` is not, though both mark.
	// A letter belongs to the accepted set or to the refused one, per sign,
	// and never by inference from the other list.
	//
	// ksh93 answers neither — its `typeset +fu` is a listing at 0 — so this
	// is one shell's refusal rather than a rule about the notion, which is
	// why it is a diagnostic and not an axis five dialects would answer.
	MarkingLettersUnderPlus string
	// MarkingUnderPlusRefusal is the sentence, which is the *listing*
	// builtin's own wording rather than `autoload`'s `bad option: -Q`: the
	// line never reached a marking, so it is the declaration that complains.
	// The status is 1.
	MarkingUnderPlusRefusal string

	// ReadBadNumber is a count, timeout or descriptor argument to `read`
	// that is not a number, taking the word. The panel has a wording per
	// shell per letter; this is one for all of them, and a dialect that
	// wants the measured ones letter by letter is a refinement this field
	// does not block.
	ReadBadNumber string
	// ReadBadTimeout and ReadBadDescriptorSpec are the same refusal for `-t`
	// and `-u`, in a dialect that names what the number was for. Measured
	// 2026-09-16 on bash 5.3.20 and 3.2.57 alike: `read -t abc x` is `abc:
	// invalid timeout specification` and `read -u abc x` is `abc: invalid
	// file descriptor specification`, both at 1, where `read -n abc x` keeps
	// `invalid number`. Empty is ReadBadNumber (#3218).
	ReadBadTimeout        string
	ReadBadDescriptorSpec string
	// ReadBadCount is the third of them, for `-n` and `-N`. Measured
	// 2026-09-17 in the digest-pinned alpine image, BusyBox v1.37.0:
	// `read -n x v` is `invalid count`, `-t` is `invalid timeout` and `-u` is
	// `invalid file descriptor`, each of them the whole message with the
	// operand nowhere in it — so that column words all three by the letter
	// where bash words two and leaves `-n` on the shared sentence (#3367).
	ReadBadCount string
	// ReadBadNumberStatus is what any of those four reports. Zero means 1,
	// which is bash's; BusyBox ash answers 2.
	ReadBadNumberStatus int
	// ReadBadNumberUsageLetters are the letters whose non-number argument is
	// a usage error rather than a failed read: the sentence, `read`'s usage
	// line under it, and the bad-option status. ksh93 alone, for `-u`, `-n`
	// and `-N` and not for `-t`, whose argument is an expression there and is
	// refused as one at 1. Its wordings name the letter (%[2]s in the
	// wordings above) rather than the word. Measured 2026-10-04 on ksh93u+
	// 2012-08-01:
	//
	//	read -u line x   read: -u: numeric fd argument expected      + usage, 2
	//	read -u 9x x     the same
	//	read -n x v      read: -n: numeric count argument expected   + usage, 2
	//	read -N x v      read: -N: numeric count argument expected   + usage, 2
	//	read -t 3abc x   read: 3abc: arithmetic syntax error, 1
	ReadBadNumberUsageLetters string
	// ReadFromAClosedDescriptor is `read` from a descriptor that is not open
	// at all — standard input closed, or `-u` naming one closed under it —
	// where the reading itself is refused rather than finding the end. %[1]s
	// is the number. Empty means nothing is said, which is dash's and zsh's
	// answer; every column reports 1. Measured 2026-10-04 with `read a <&-`
	// and with standard input closed for the whole shell:
	//
	//	bash 5.3.20     read: 0: read error: Bad file descriptor
	//	ksh93u+         read: bad file unit number
	ReadFromAClosedDescriptor string
	// ReadBadFileDescriptor is `read -u` on a descriptor this shell holds
	// nothing open at, taking the number as given. Empty means nothing is
	// said — one shell in the panel reports 1 in silence — so this path has
	// no fallback wording.
	ReadBadFileDescriptor string
	// ReadTimeoutStatus is what an expired `read -t` reports. bash says 128
	// plus SIGALRM's number; ksh93 and zsh say 1. Zero means 1.
	ReadTimeoutStatus int
	// ReadNoCoprocess is `read -p` in a dialect whose -p takes no argument
	// and names the coprocess as the source — there being none to read
	// from. Both shells with that shape report 1 and leave the variables
	// untouched; the words differ: ksh93 says `no query process`, zsh says
	// `-p: no coprocess`.
	ReadNoCoprocess string
	// ReadNoTerminal is `read -k` in a shell that holds no terminal to read
	// characters from. One dialect has the letter and it is the only one, so
	// there is one wording; it carries neither a location nor the builtin's
	// name, which is measured — `printf abc | zsh -c 'read -k v'` writes the
	// bare sentence and nothing else. Empty means the default, which is that
	// sentence.
	ReadNoTerminal string
	// ReadBadOptionNumber is a `read` option whose argument had to be a
	// number and was not. One letter reaches it — zsh's `-k`, and only in the
	// attached spelling, since a separate word that is not a number was never
	// the argument but the name to read into. Two verbs: the letter, then the
	// word. Measured 2026-09-12: `read -k2v x` is `number expected after -k:
	// 2v`, which is a different sentence from the same dialect's answer for a
	// bad `-t`, so it is a wording of its own rather than ReadBadNumber.
	ReadBadOptionNumber string

	// FunctionsIndentNeedsANumber is `functions -x` whose argument was a word
	// and not a number. Two verbs: the builtin's own name, then the letter.
	//
	// It is not OptionNeedsArgument, which the same builtin reaches when
	// nothing followed the letter at all — measured 2026-09-26 on zsh 5.9.2,
	// `functions -x abc` is `number expected after -x` where `functions -x`
	// with nothing behind it is `argument expected: -x`, both at 1. One
	// dialect has the letter, so there is one wording; empty is the default
	// below, which no shell in the panel says.
	FunctionsIndentNeedsANumber string

	// MathFunctionStringArity is a `-M -s` registration whose arity is
	// anything but the one argument the letter names. One verb: the
	// builtin's own name. Measured 2026-09-26 on zsh 5.9.2 — `functions -Ms
	// n 0`, `-Ms n 2` and `-Ms n 1 -1` are each `-Ms: must take a single
	// string argument` at 1 with nothing registered, where `-Ms n 1` and
	// `-Ms n 1 1` are taken.
	//
	// One dialect has the letter, so there is one wording; empty is the
	// default below.
	MathFunctionStringArity string

	// ReadOnlyOneArray is `read -A` given a second operand, in the dialect
	// that refuses the line rather than reading into the first name — see
	// Semantics.ReadArrayTakesOneNameOnly. No verbs. Measured 2026-09-26 on
	// zsh 5.9.2: `only one array argument allowed`, status 1, with nothing
	// read and no operand touched.
	//
	// One dialect refuses, so there is one wording; empty is the default
	// below, which no shell in the panel says.
	ReadOnlyOneArray string

	// CoprocessAlreadyRunning is a second `cmd |&` started while the first
	// coprocess is still running, in the dialect that spells a coprocess as
	// an operator. ksh93 says `process already exists` and it is fatal —
	// measured, the script ends at status 1 with the next line unreached.
	//
	// Only that dialect reaches it: the `coproc` word replaces its
	// predecessor silently in both shells that have it, so there is nothing
	// for them to word. Zero is the same text, because the construct exists
	// in one shell and its wording is not a variable.
	CoprocessAlreadyRunning string

	// CoprocessAlreadyRunningNamesTheLastStatementEntered sites that refusal
	// at the last statement the shell *entered* rather than at the operator
	// that was refused.
	//
	// Measured on ksh93u+ 2012-08-01, 2026-09-18, thirteen shapes from a
	// script file under `env -i`, every one ending with a second `cat |&`:
	//
	//	cat |& / cat |&                             line 1
	//	echo a / echo b / the pair                  line 2
	//	echo a / if true; then / the pair / fi      line 2
	//	the same with while, until, for, case       line 2
	//	echo a / ( cat |& / cat |& )                line 1
	//	echo a / { cat |& / cat |& }                line 1
	//	echo a / f(){ … } / f                       the line `f` is on
	//	echo a / cat |& / { echo z; } / cat |&      line 3
	//	echo a / cat |& / ( echo z ) / cat |&       line 1
	//	echo a / { echo p / echo q; } / the pair    line 3
	//	echo a / ( echo p / echo q ) / the pair     line 1
	//
	// Which is one rule: a coprocess statement does not advance the count,
	// a grouping's head is not a statement, and a subshell's body advances a
	// copy that goes away with the subshell — while a compound's keyword head
	// and everything inside a brace group do advance it. See
	// Runner.enteredLine, which is where the count is kept.
	//
	// False everywhere else, which is every dialect: the other spelling of a
	// coprocess replaces its predecessor silently and has nothing to site.
	// The message is the operator's own in this shell when it is false, which
	// is the reading this tree had before the sweep above (#3391).
	CoprocessAlreadyRunningNamesTheLastStatementEntered bool

	// BuiltinComplaintName is the name a builtin's complaints call it, by
	// the name it was invoked as, for a dialect whose complaint names a
	// different one. ksh93's `type` is `whence -v` and its refusals say so:
	// `type -t echo` there answers `whence: -t: unknown option`, with
	// `whence`'s usage line under it. Lookups keyed by builtin —
	// UnimplementedOptionLetters, BuiltinUsage — still use the invoked
	// name; only the wording changes.
	BuiltinComplaintName map[string]string
	// ShiftBadNumber is an operand to `shift` that is not one, taking the
	// word. Only reached in a dialect that reads the operand as a count
	// rather than as an option: bash names it and asks for a number, dash
	// calls it an illegal one.
	ShiftBadNumber string

	// BuiltinBadSubscript is what a declaration says about a subscripted
	// operand it will not take, per builtin. Three verbs: %[1]s the builtin,
	// %[2]s the whole operand, %[3]s the name before the subscript.
	//
	// Empty means the dialect says what it says about any other bad name,
	// which is two of the three that refuse it. The third has two complaints
	// of its own — one about the subscript naming the base, one about array
	// elements naming the operand — and they are not its bad-name wording.
	BuiltinBadSubscript map[string]string
	// BuiltinNamesTheShellAlone is the set of builtins whose complaints carry
	// the shell's own name and nothing else — no script, no line, no builtin
	// name — where every other failure in the same shell names all three.
	//
	// One column and one builtin: BusyBox's `printf` is the applet's code
	// reached as a builtin, and it reports the way an applet does. Measured
	// in the pinned image, BusyBox v1.37.0, 2026-09-15:
	//
	//	/bin/ash p.sh, `printf '%d' 12x`   ash: invalid number '12x'
	//	the same under -c and on stdin      ash: invalid number '12x'
	//	/bin/sh p.sh, the same line         sh: invalid number '12x'
	//	p.sh doing `shift -1`               /tmp/p.sh: shift: line 1: Illegal number: -1
	//
	// So it is the *basename the shell was invoked by* rather than a fixed
	// word — which is why this is not SelfName — and the last row is the
	// control saying the shell's other builtins name the script and the
	// line as usual. The whole of that builtin's complaints move together:
	// `printf '%z' 1` is `ash: %: invalid format` and `printf` with no
	// format is `ash: usage: …`, both with the same bare prefix (#2913).
	//
	// A map rather than a flag for the reason SubscriptRefusalNamesBuiltin
	// is one: it is a fact about a builtin and not about the dialect.
	BuiltinNamesTheShellAlone map[string]bool
	// KillNoSuchJobIsLocated writes `kill`'s refusal of a job spec that
	// names no job with the ordinary builtin location, in the dialect that
	// lists `kill` in BuiltinNamesTheShellAlone for everything else it
	// says. Measured 2026-10-04 in the pinned image: `kill %9`, `kill -9 %9`,
	// `kill -s TERM %7` and `kill %x` are each `ash: kill: line 0: %9: no
	// such job` at 2 (#5723).
	KillNoSuchJobIsLocated bool

	// SubscriptRefusalNamesBuiltin is which of those name the builtin in the
	// *location*. One does and one does not, in the same shell, which is why
	// this is a set rather than following NamesBuiltinInLocation.
	SubscriptRefusalNamesBuiltin map[string]bool

	// StoreOperandBadSubscript wraps the sentence about a subscript that will
	// not evaluate in an operand a builtin *stores through* — `read 'r[…]'`,
	// `printf -v 'r[…]'`, a registered builtin reaching
	// [Runner.StoreThroughOperand]. Two verbs: the builtin that was handed
	// the operand, and that sentence, already worded by ArithError.
	//
	// The sibling of UnsetBadSubscript one builtin over, and the same column
	// splits it — except that here the name is the *caller's* rather than a
	// constant, since more than one builtin arrives. Empty leaves the
	// sentence to stand alone, which is what bash and zsh do: bash's `read
	// 'r[1/0]'` is the bare `1/0: division by 0` its `$(( ))` writes, and
	// zsh's is the `division by zero` the assignment `a[1/0]=x` writes.
	// Measured 2026-09-17, a script file, ksh93u+ on `r=(1 2 3)`:
	//
	//	read 'r[1/0]'                 read: 1/0: divide by zero
	//	read 'r[-9]'                  read: r: subscript out of range
	//	readonly ro=1; read 'ro'      read: warning: ro: is read only
	//
	// The last two are the same column naming the builtin at the region's
	// other complaints; only the first is worded here, because only the first
	// is written at this call.
	StoreOperandBadSubscript string

	// DeclarationBadSubscript is that same wrapper at the third site: a
	// *declaration* whose operand names an element and whose subscript will
	// not evaluate. Two verbs: the builtin that was handed the operand, and
	// the sentence ArithError has already worded.
	//
	// A third field rather than either neighbor read again, for the reason
	// Semantics.BadSubscriptToADeclaration is a third field: the sites are
	// reached by different builtins and the one column that names a speaker
	// names the one it was given. Measured 2026-09-17, ksh93u+, a script
	// file, `a=(1 2 3)`:
	//
	//	typeset 'a[b c]'=v      typeset: b c: arithmetic syntax error
	//	readonly 'a[b c]'=v     readonly: b c: arithmetic syntax error
	//	export 'a[b c]'=v       export: b c: arithmetic syntax error
	//	integer 'a[b c]'=1      typeset: b c: arithmetic syntax error
	//
	// So the verb is the caller's name and not a constant — `integer` calls
	// itself `typeset` there, which Runner.badNameWordedAs already arranges
	// one refusal over. Empty leaves the sentence to stand alone, which is
	// what bash and zsh do. `typeset` lost its name entirely here where
	// `unset` and `read` kept theirs (#3496).
	DeclarationBadSubscript string

	// CannotAssignFdToVariable is the **second** sentence a `{name}>f` writes
	// when the shell will not store the descriptor's number in that name. One
	// verb: the operand as written.
	//
	// It follows whatever the store itself said and does not replace it:
	// measured 2026-09-17 on bash 5.3.20, a script file, `declare -n s; exec
	// {s}>/dev/null` is ``exec: `10': not a valid identifier`` and then `s:
	// cannot assign fd to variable`, at 1; `readonly s=1; exec {s}>/dev/null`
	// is `s: readonly variable` and then the same second line, also at 1. So
	// it is written for any refused store rather than for one of them.
	//
	// Empty writes nothing, which is every dialect that has no such
	// diagnostic — and the redirection still fails, because that half is not
	// a wording: the command does not run in bash either way (#3491).
	CannotAssignFdToVariable string

	// FdVariableReadonlyOpen is one shell's refusal when the name a `{name}>f`
	// would put a descriptor in is frozen. One verb: the name.
	//
	// It **replaces** the store's own sentence rather than following it,
	// which is what makes it a field of its own rather than a second
	// CannotAssignFdToVariable. Measured 2026-09-29, script files, `readonly
	// m; echo x {m}>f`:
	//
	//	zsh 5.9.2     can't allocate file descriptor to readonly parameter m
	//	bash 5.3.20   m: readonly variable    and then    m: cannot assign fd
	//	              to variable
	//	ksh93u+       m: is read only
	//
	// So bash writes the generic refusal and adds a line, and zsh writes one
	// sentence that mentions neither "readonly variable" nor the assignment:
	// it names the *redirection* as what could not be done. ksh93 has the
	// generic one alone. All three leave 1 and none runs the command.
	//
	// Empty leaves the store to speak, which is what bash, ksh93 and the core
	// do — so this field being set is the only thing that suppresses the
	// generic line, and a dialect that wants both keeps this empty and sets
	// CannotAssignFdToVariable instead.
	FdVariableReadonlyOpen string

	// FdVariableReadonlyReadOpen is the line the same shell writes *after*
	// that refusal when the redirection opens a file for reading — `<` and
	// `<>` (#6523).
	//
	// Measured 2026-10-15 with `-fc` on zsh 5.9.2, `readonly v=1` first:
	//
	//	true {v}</dev/null      can't allocate …  then  undefined error: 0: /dev/null
	//	true {v}<>/dev/null     the same two
	//	true {v}</nonexist      the same two, the target named as written
	//	true {v}>/dev/null      the first alone; `>>`, `>|` likewise
	//	true {v}>&2, <&0        the first alone
	//	true {v}<<<x, <<EOF     the first alone
	//
	// It reads as the open's own failure reported with an errno nothing set,
	// and the sentence is the platform's text for zero: `undefined error: 0`
	// on darwin, `success` in the pinned Linux image (zsh 5.9.2, measured the
	// same day). So the field holds that sentence as the C library spells it,
	// taken from the dialect's own errno table, and the line is the sentence
	// — in the dialect's reason casing, LowercaseReason — then `: ` and the
	// target. Empty writes nothing, which is every other shell.
	FdVariableReadonlyReadOpen string

	// FdVariableBadName is the refusal of a `{word}` redirection whose word
	// is not a name. One verb: the word as it stands between the braces,
	// unexpanded (#6522).
	//
	//	ksh93u+     a-b: invalid variable name
	//	zsh 5.9.2   not an identifier: 1a
	//
	// What the refusal costs is Semantics.FdVariableBadName's. Empty is the
	// substrate's own wording, `%[1]s: invalid variable name`; bash and the
	// core never lex such a word, so they never write it.
	FdVariableBadName string

	// FdVariableReadonlyClose is the same refusal on the other side: `exec
	// {name}>&-` closing the descriptor a frozen name holds. One verb: the
	// name.
	//
	// Whether the close is refused at all is a different question and is
	// Semantics.ReadonlyFdVariableRefusesAClose — bash 5.3.20 closes it and
	// says nothing, where zsh and ksh93 refuse. This is only what the two
	// that refuse *say*. Measured the same day, `exec {m}>f; readonly m; exec
	// {m}>&-`:
	//
	//	zsh 5.9.2     can't close file descriptor from readonly parameter m
	//	ksh93u+       m: is read only
	//
	// Note the preposition, which is the whole reason this is not the field
	// above with a different subject: zsh says *to* a readonly parameter when
	// it cannot put a number in one and *from* a readonly parameter when it
	// cannot take one out. Empty leaves the refusal silent.
	FdVariableReadonlyClose string

	// NoParent is the refusal of a store into a dotted name whose parent is
	// missing, in the one grammar that has dotted names. %[1]s is what is
	// being refused: the `{name}` word of a redirection (`echo {a.b}</dev/null`
	// with `a` unset is `a.b: no parent` at 1 in ksh93u+, before the open —
	// #6591), or an assignment written out with its value expanded (`a.b=$(echo
	// v)` is `a.b=v: no parent`, and the script ends — #6628). Empty asks
	// nothing, which is every other dialect. See Runner.dottedNameHasNoParent.
	NoParent string

	// FdVariableDuplicationFailed is the line one shell writes *before* the
	// usual one when a `{name}` redirection duplicates a descriptor that is
	// not open (#6572). %[1]s is the reason, worded as the dialect words
	// reasons. Measured 2026-10-15 on bash 5.3.20, `-c`, 3 closed:
	//
	//	true {v}>&3     redirection error: cannot duplicate fd: Bad file descriptor
	//	                line 1: 3: Bad file descriptor
	//	true 4>&3       line 1: 3: Bad file descriptor       (one line)
	//
	// So the line belongs to the shell picking a descriptor for the name, not
	// to every duplication: it comes for `{v}<&3`, for a move `{v}<&3-`, on
	// `exec`, on a function and on a program, and for a number past every
	// limit. It carries the shell's name and no line number — `s.sh:
	// redirection error: …` from a script file — and goes where the shell's
	// standard error stands at that point, so `true 2>/dev/null {v}>&3` hides
	// it and `true {v}>&3 2>/dev/null` does not. A word that is not a number
	// is the ambiguous redirect and does not write it. zsh and ksh93 write
	// the one line. Empty writes nothing.
	FdVariableDuplicationFailed string

	// FdVariableWouldBeClobbered is the refusal `set -C` raises when a
	// `{name}` redirection would overwrite a name already holding a descriptor
	// this shell has open. Two verbs: %[1]s is the name and %[2]d the
	// descriptor it holds.
	//
	// The number is in the sentence and is worth having there: it is what
	// tells `m=2` — a named stream the script assigned by hand — from a
	// number this shell allocated, and the two are refused alike. Measured
	// 2026-09-29 on zsh 5.9.2. Empty everywhere else; see
	// Semantics.NoclobberProtectsAnFdVariable for the columns.
	FdVariableWouldBeClobbered string

	// ArithErrorNamesTheBuiltin puts the name of the builtin that raised an
	// arithmetic complaint in front of the sentence.
	//
	// Measured 2026-09-11, `let '1+'`:
	//
	//	bash 5.3	bash: line 1: let: 1+: arithmetic syntax error: …
	//	ksh93   	ksh: let: 1+: more tokens expected
	//	zsh     	zsh:1: bad math expression: operand expected …
	//
	// False is not "the shell has no name for it": zsh names a builtin in the
	// *location* as a rule — `zsh:cd:1:` — and does not here, nor for `let
	// '1/0'`. It is the same distinction NamesBuiltinInLocation's own comment
	// draws and this is what draws it for one more message: a math failure is
	// the shell's rather than the builtin's there, the way a division by zero
	// and an unset parameter already are. The same shell's `let` with no
	// operand *is* the builtin's and writes `zsh:let:1: not enough
	// arguments`, which is the control saying this is about the message and
	// not about `let`.
	//
	// Only the complaint is affected. What `let` reports is
	// Semantics.LetKeepsTheValueBeforeAnIllegalByte's, and the two were
	// measured apart.
	ArithErrorNamesTheBuiltin bool

	// ReadonlyElementRefusal, IntegerElementRefusal, LocalElementRefusal and
	// ContainerElementRefusal are what a declaration says about a
	// subscripted operand whose element cannot carry what the declaration is
	// asking the *variable* to be. Two verbs each: %[1]s the base name,
	// %[2]s the subscript as written.
	//
	// One dialect has all four and the others have none, because the others
	// take the operand — see Semantics.ReadonlyElement and its three
	// neighbors. Four strings rather than one because the shell that has
	// them words them differently, and it is the wording that tells a script
	// which of them it ran into: the container one is the sentence a
	// whole-name kind change gets, and the integer one is not.
	ReadonlyElementRefusal  string
	IntegerElementRefusal   string
	LocalElementRefusal     string
	ContainerElementRefusal string

	// UmaskBadOption is an option `umask` does not have. One verb.
	UmaskBadOption string

	// UmaskBadOptionStatus is what that reports. Zero means the substrate's
	// own, which is 2 — zsh alone says 1, where it says 2 for a bad *mask*.
	UmaskBadOptionStatus int

	// UmaskUsage follows a bad option, where the dialect prints one. bash and
	// ksh93 do; dash and zsh print the complaint alone. Empty means none.
	UmaskUsage string

	// UmaskUsageUnprefixed writes it with no location and no shell name in
	// front, which is what ksh93 does with a usage line.
	UmaskUsageUnprefixed bool

	// LetNoExpression is `let` with nothing to evaluate. No verbs.
	//
	// bash `let: expression expected`, ksh93 a bare usage line, zsh
	// `not enough arguments`.
	LetNoExpression string

	// LetNoExpressionStatus is what that reports. Zero means the substrate's
	// own, which is 1 — ksh93 alone says 2, treating it as a usage error
	// where bash and zsh treat it as an ordinary failure.
	LetNoExpressionStatus int

	// LetNoExpressionUnprefixed writes that complaint with no location and no
	// shell name in front. ksh93 alone, which is what it does with every
	// usage line.
	LetNoExpressionUnprefixed bool

	// LetFailureStatus is what `let` reports when an expression it was given
	// could not be evaluated — a division by zero, a name that will not take
	// the value. Zero means 1, which bash, ksh93 and zsh report; BusyBox ash
	// 1.37.0 reports 2, the same number its unreadable expressions get.
	LetFailureStatus int

	// UlimitBadOption is an option `ulimit` does not have — which includes a
	// resource letter this dialect lacks. One verb: the letter.
	UlimitBadOption string

	// UlimitBadOptionUnprefixed writes it without the shell, the builtin and
	// the line in front of it, which one column does here and almost nowhere
	// else. Measured 2026-09-17 in the digest-pinned alpine image, BusyBox
	// v1.37.0: `ulimit -Z` is a bare `ulimit: unrecognized option: Z` at 1,
	// while `unset -Z`, `read -Z` and `trap -Z` in the same shell all carry
	// the script, the builtin and the line and report 2. So it is this
	// builtin's exception rather than a house style, and the sibling of
	// AliasNotFoundUnprefixed one builtin over (#3141).
	UlimitBadOptionUnprefixed bool
	// UlimitBadOptionStatus is what that reports. Zero means the substrate's
	// own, which is 2.
	UlimitBadOptionStatus int

	// UlimitBadNumber is a limit it could not read. One verb.
	UlimitBadNumber string

	// UlimitBadNumberStatus is what that reports. Zero means 1.
	UlimitBadNumberStatus int

	// UlimitListing is `ulimit -a`, one row per line in the dialect's own
	// order and layout — see UlimitListingRow. Empty refuses the letter's
	// listing as the unanswered question it is.
	UlimitListing []UlimitListingRow
	// UlimitNumberedOption is the option whose *operand* names the resource
	// by the kernel's own number rather than by a letter of its own. The
	// zero value has no letter and the option does not exist.
	//
	// One column has one — see UlimitNumberedOption for the panel.
	UlimitNumberedOption UlimitNumberedOption

	// UlimitListingInKernelOrder lists the table in the order this kernel
	// numbers its limits rather than in a layout of the shell's own, one row
	// per number — see Runner.RlimitOrder.
	//
	// One column does this and it is visible from outside: measured
	// 2026-09-18, zsh prints nine rows on macOS arm64 and sixteen in the
	// panel's Alpine image, each sequence exactly its kernel's numbering,
	// where every other column keeps one order on both. It is also why that
	// shell has no resident-set row on a kernel that numbers the resident
	// set and the address space alike — the row it prints for that number is
	// the address space (#2806).
	UlimitListingInKernelOrder bool

	// UlimitReadOnly is a row that cannot be set being set — the rows a
	// shell lists as unsupported, which are a sentence rather than a limit.
	// One verb: the row's short name.
	//
	// Measured 2026-09-18 on ksh93u+, which is the only column with such
	// rows: `ulimit -x 1` is `ulimit: locks: is read only` at 1, and the
	// name is the row's own short one rather than the label its table prints
	// — `msgqueue` for `message queue size (Kibytes)`. See
	// UlimitListingRow.Name.
	UlimitReadOnly string

	// UlimitReadOnlyStatus is what that reports. Zero means 1.
	UlimitReadOnlyStatus int

	// UlimitCannotChange is the kernel refusing the change — raising a hard
	// limit, most often.
	//
	// Three verbs, because the three shells that quote one do not quote the
	// same thing: bash names the *resource* — `ulimit: open files: cannot
	// modify limit: Operation not permitted` — ksh93 names the operand as
	// written, and dash names neither. So %[1]s is the resource's label,
	// %[2]s the word the limit was asked for, and %[3]s the strerror text.
	//
	// The reason keeps its capital, which is the C string's and what every
	// shell here prints; it was lower-cased by Go's syscall.Errno until
	// #3060, and the resource was not named at all.
	UlimitCannotChange string

	// UlimitCannotChangeStatus is what that reports. Zero means 1.
	UlimitCannotChangeStatus int

	// BuiltinBadOption is an option a builtin does not have. Two verbs: the
	// builtin's name and the option as written.
	//
	// One wording rather than one per builtin, because the shape is the same
	// for every one of them within a dialect: bash `export: -Q: invalid
	// option`, dash `export: Illegal option -Q`, ksh93 `export: -Q: unknown
	// option`, zsh `export: bad option: -Q`.
	BuiltinBadOption string

	// BuiltinBadOptionStatus is what that reports where it is not fatal.
	// Zero means the substrate's own, which is 2 — zsh says 1.
	// BadOptionNaming is which part of a leading `-` word a complaint about
	// it names. Three answers, and `--version` tells them apart:
	//
	//	bash, dash   --            the first letter it cannot use
	//	ksh93        --version     the whole word as written
	//	zsh          -v            the first letter it does not know, with
	//	                           every leading dash skipped first
	//
	// zsh's is the one that needs saying twice: `unset --version` is `-e`
	// there, not `-v`, because `v` is one of unset's own options and is
	// consumed before an unknown letter is reached. That is the tell that it
	// walks the bundle rather than naming a piece of the word.
	//
	// A single-dash bundle sharpens the second answer: `read -rx` is `-x` in
	// ksh93 too — every shell walks the bundle and names the letter it
	// stopped on — so the whole word survives only for a word that begins
	// with `--`, which is where the three rules diverge at all.
	BadOptionNaming BadOptionName

	BuiltinBadOptionStatus int

	// OptionNeedsArgument is an argument-taking letter whose bundle ended
	// the argument list — `read -p` with nothing after it. Two verbs: the
	// builtin's name and the letter without its dash. The status is
	// BuiltinBadOptionStatus's, which is measured: every shell reports this
	// the way it reports an option it does not have, 2 everywhere but zsh's
	// 1, and bash and ksh93 print the same usage line after either.
	//
	// The fallback is bash's own wording — `read: -p: option requires an
	// argument` — which the substrate had said before any dialect was
	// measured saying it. ksh93 names the argument it wanted per letter
	// (`-d: delim argument expected`), which one string per dialect does
	// not carry; it keeps the fallback.
	OptionNeedsArgument string

	// BuiltinBadName is what a builtin says about an operand that is not a
	// name, by builtin name. Two verbs: the builtin and the operand.
	//
	// A map where BuiltinBadOption is one string, because two of the four
	// word this one per builtin where they word that one per dialect: ksh93
	// says `export: 1x: is not an identifier` and `readonly: 1x: invalid
	// variable name`, and zsh writes the reason before the operand for
	// `export` and `readonly` and after it for `unset`.
	BuiltinBadName map[string]string

	// ExportLetterTakesExportsBadName gives a declaration carrying `-x` or
	// `-n` the sentence [BuiltinBadName] holds for `export`, in place of the
	// one it holds for the word the line was written with.
	//
	// One dialect, and it is the letter and not the word: measured
	// 2026-09-14 on ksh93u+ 2012-08-01,
	//
	//	typeset -x 3   typeset: 3: is not an identifier
	//	typeset -r 3   typeset: 3: invalid variable name
	//	typeset -l 3   typeset: 3: invalid variable name
	//	typeset 3      typeset: 3: invalid variable name
	//	export 3       export: 3: is not an identifier
	//
	// The reference letter is the second one and took until 2026-09-20 to be
	// modeled, because for a while it had a single row and reading one row as
	// a rule is how a table of one gets built. It has three now, and the
	// sign does not matter:
	//
	//	typeset -n 1x     typeset: 1x: is not an identifier
	//	typeset -n 1x=v   typeset: 1x=v: is not an identifier
	//	typeset +n 1x     typeset: 1x: is not an identifier
	//
	// The builtin still names itself in all eight, so only the reason moves.
	// Reachable more often than it looks: `typeset -Fx 3 a=1.5` puts a `3`
	// where a name belongs in the dialect that will not read a detached
	// number behind a letter, which is how it was found (#2419).
	//
	// False everywhere else, which is every dialect with one sentence for a
	// bad name whatever letters the line carried.
	ExportLetterTakesExportsBadName bool

	// BadNameOfADottedOperandWithAValue replaces [BuiltinBadName]'s sentence
	// where the operand has a `.` in its name **and** carries a value, which
	// is the one shape the refusing dialect leaves its own builtin out of.
	// Two verbs, as BuiltinBadName has them, so a dialect that wanted the
	// builtin could still write it.
	//
	// Measured 2026-09-20 on ksh93u+ 2012-08-01, `-c` under `env -i`:
	//
	//	export .foo=1        .foo=1: is not an identifier
	//	export nosuch.x=1    nosuch.x=1: is not an identifier
	//	export a.b=1 c.d=2   a.b=1: is not an identifier — the first alone
	//	typeset -n zz.q=zz   zz.q=zz: is not an identifier
	//
	// and the controls that make it the pair of conditions rather than
	// either one: `export .foo` and `export nosuch.x` name `export:`, and so
	// does `export 1x=v`, which carries a value over a name with no dot in
	// it. Empty is every other dialect, where the builtin names itself
	// whatever the operand looks like.
	//
	// One row of the family is the store's refusal and not this one:
	// `typeset -x nosuch.x=1` is `nosuch.x=1: no parent` there — the
	// operand with a value reaches the store, and its missing parent is said
	// first, on a path the valueless `typeset -x nosuch.x` does not take. See
	// Diagnostics.NoParent and Runner.refuseAnOperandWithNoParent (#6628).
	BadNameOfADottedOperandWithAValue string

	// BuiltinBadNameNumeric is that wording where the operand begins with a
	// digit, for the one dialect that tells the two apart: zsh says `not an
	// identifier: 1x` for `1x` and `not valid in this context: a-b` for
	// `a-b`. An empty entry means the dialect says the same to both.
	BuiltinBadNameNumeric map[string]string
	// LocalBadNameAtReturn is the refusal of a bad `local` name, raised when
	// the function returns, in the dialect that waits for it — see
	// Semantics.LocalBadNameWithAValueFailsAtReturn. One verb: the name.
	// Empty falls back to `NAME: bad variable name`.
	LocalBadNameAtReturn string

	// BuiltinBadNameBracketed is that wording where the operand holds a `[`
	// but is not a subscripted name — `typeset 'm[a]b]'=v`, where the
	// bracket never closes at the end of the word.
	//
	// A third entry beside the numeric one, and the one dialect that has it
	// has it for a reason worth keeping: zsh answers `not an identifier:
	// m[a]b]` there where the same builtin answers `not valid in this
	// context: a]` for a word with no bracket at all — so a failed
	// *subscript* is judged by the identifier rule rather than by the
	// context one. bash and ksh93 say what they say about any bad name.
	//
	// The builtin is left out of the location wherever this fires, which is
	// measured and not a convenience: `typeset 'm[a]b]'=v` is
	// `<shell>:1: not an identifier: …` where `typeset 1x=v` from the same
	// shell is `<shell>:typeset:1: …`. It travels with the wording because
	// only the shell that has one has the other.
	BuiltinBadNameBracketed map[string]string

	// BuiltinBadNameStatus is what that reports where it is not fatal. Zero
	// means 1 — dash says 2.
	BuiltinBadNameStatus int

	// BuiltinBadNameStatusFor is that status where one builtin answers with
	// its own rather than with the dialect's, keyed by builtin.
	//
	// bash is the dialect with one: measured 2026-09-17, a script file,
	// `read '1x'` is `read: '1x': not a valid identifier` — bash's own
	// leading backquote in place of the first quote — at **1** where
	// `printf -v '1x'` is the same sentence under printf's name at **2**. The
	// wording table above says they word it alike and this says they do not
	// count it alike, which is what an entry is for; an absent entry is the
	// dialect's number.
	//
	// Reached through a builtin's *output operand* as well as through a name
	// the script wrote badly: an operand whose subscript is empty is refused
	// as a name in this column, sentence, status and all — see
	// storeOperandEmptySubscript (#3513).
	BuiltinBadNameStatusFor map[string]int

	// BuiltinBadNameNamesTheShellAlone writes that one complaint with the
	// shell's own name in front and nothing else — no script, no line — while
	// the builtin's name stays in the sentence, keyed by builtin.
	//
	// The narrow sibling of [BuiltinNamesTheShellAlone], which says the same
	// thing about *every* complaint a builtin makes. One column and one
	// builtin need the narrow one: BusyBox ash writes `ash: read: '1bad': bad
	// variable name` and `<file>: read: line N: no arg for -d option` in the
	// same run, so `read` reports as the applet here and as a located builtin
	// one letter over. Measured 2026-09-17 in the digest-pinned alpine image,
	// with `unset`, `export`, `readonly`, `local` and `getopts` beside it as
	// the controls — all five located, all five at that dialect's status
	// (#3367).
	BuiltinBadNameNamesTheShellAlone map[string]bool

	// BuiltinBadNameKeepsValue quotes the operand back as written, `1x=v` and
	// all, rather than the name in front of the `=`. True in bash and ksh93;
	// dash and zsh name `1x`.
	BuiltinBadNameKeepsValue bool

	// BuiltinUsage is the usage line that follows, by builtin name. bash and
	// ksh93 print one and word it per builtin, which is why this is a map
	// where the complaint above is a single string. dash and zsh print none.
	BuiltinUsage map[string]string

	// BuiltinHelp is what a builtin answers `--help` with, by builtin name.
	// An entry is the *whole* answer and goes to standard output, which is
	// what tells this apart from every neighbor here: a refusal is a
	// diagnostic and this is not one.
	//
	// A name with no entry has no such answer, and `--help` is then an
	// option the builtin does not have — which is the ordinary refusal
	// above, and is what one whole dialect does for every builtin it has.
	// So the map answers "does this builtin answer --help" as well as
	// "with what", and no separate axis says whether the shell has the
	// option at all.
	//
	// The word has to be exactly `--help` and has to stand where an option
	// stands. Measured: an abbreviation is refused, so is `--help=x`,
	// `builtin alias -- --help` is an operand, and `builtin read -d --help`
	// hands `--help` to `-d` as its argument — which is why the shared
	// option parser answers this rather than a pre-scan of the argument
	// list, since only the parser knows which letters take an argument.
	BuiltinHelp map[string]string
	// BuiltinVersion is the line a builtin writes for `--version` standing
	// where its options do, on standard error, at BuiltinHelpStatus — keyed
	// by the builtin's name. A name with no entry refuses the word as the
	// option it is not. ksh93 alone; see dialect/ksh for the measured lines.
	BuiltinVersion map[string]string
	// UsageOnlyLettersOnAFunctionLine are the letters of a declaration
	// builtin that are a usage error on a line naming functions — the bare
	// usage block and the bad-option status, wherever on the line the `f`
	// stands — keyed by the builtin. ksh93's `typeset` with `X`: measured
	// 2026-10-04 on ksh93u+ 2012-08-01, `typeset -fX`, `typeset -X -f`,
	// `typeset -f -X q`, `functions -X` and `autoload +X` each write the
	// four-line usage block alone at 2, which ends the script there.
	UsageOnlyLettersOnAFunctionLine map[string]string

	// BuiltinHelpStatus is what a builtin exits with after answering
	// `--help`. Zero means 2, the substrate's answer for the adjacent
	// question above — a builtin asked about its own usage — and the same
	// default BuiltinBadOptionStatus takes.
	//
	// It defaults to something rather than to nothing on purpose. The
	// option parser reports "the builtin is finished" to its thirteen
	// callers as a nonzero code and has no other way to say it, so a help
	// status of 0 would print the answer and then run the builtin anyway.
	// A default that cannot be zero keeps that unreachable.
	BuiltinHelpStatus int

	// The four lines `type` prints, one per kind of thing a name can be.
	// One verb each — the name — except TypeExternal, which takes the path
	// as a second.
	//
	//	bash   if is a shell keyword     ls is /bin/ls
	//	dash   if is a shell keyword     ls is /bin/ls
	//	ksh93  if is a keyword           ls is a tracked alias for /bin/ls
	//	zsh    if is a reserved word     ls is /bin/ls
	//
	// A function is the same story again: "a function" in two of them, "a
	// shell function" in a third, and a fourth that names itself in the line.
	TypeKeyword string
	TypeBuiltin string
	// TypeSpecialBuiltin is that line for a builtin POSIX marks special, in
	// the four columns that tell the two apart —
	// Semantics.TypeDistinguishesSpecialBuiltins is whether this dialect is
	// one of them, and this is what it says when it is. All four word it
	// identically, `. is a special shell builtin`, which is why the default
	// serves every dialect that draws the distinction; it is a field rather
	// than a constant so an embedder that rewords TypeBuiltin can reword its
	// pair, and so the two cannot be worded in two different voices.
	TypeSpecialBuiltin string
	TypeFunction       string
	// TypeFunctionFrom is that sentence for a dialect that names *where* the
	// function was defined. Two verbs: the name and the origin — the path of
	// the file it was read from, or the shell's own name where the shell
	// itself defined it.
	//
	// Empty means the dialect does not name an origin, which is three of the
	// four; TypeFunction answers for them. It is a separate field rather than
	// a second verb on that one because a one-verb format handed two verbs
	// would silently drop the second, and the point here is that the second
	// is the part that was missing.
	//
	// Measured 2026-09-12 on zsh 5.9.2 with `qf` on `$fpath` and `lib.zsh`
	// holding `sf() { :; }`:
	//
	//	autoload -Uz qf; qf; whence -v qf   qf is a shell function from /…/qf
	//	source lib.zsh; whence -v sf        sf is a shell function from /…/lib.zsh
	//	g(){ :; }; whence -v g              g is a shell function from zsh
	//
	// The third row is what the fixed string used to give all three, which is
	// why nothing noticed: every test that defines its function in the
	// snippet it runs is on that row. There is a fourth — a program on
	// standard input, where the clause is absent altogether — and
	// Runner.functionOrigin is where that is decided.
	TypeFunctionFrom string
	TypeExternal     string

	// TypePathnameOperand is that same line for an operand that was written
	// with a slash in it — a name the shell never searched PATH for, because
	// there was nothing to search.
	//
	// Empty is the usual answer and means TypeExternal serves both, which is
	// true of four of the five columns: their PATH wording and their plain
	// wording are the same string, so there is nothing for a second field to
	// say. ksh93 is the fifth, and it is the reason the field exists —
	// `tracked alias` is what it calls a name **PATH resolved**, and an
	// operand that was never searched for gets the plain sentence instead:
	//
	//	command -V ls           ls is a tracked alias for /bin/ls
	//	command -V ./bb/tool    ./bb/tool is <dir>/./bb/tool
	//
	// Measured 2026-09-14 and again 2026-09-18. The discriminator is the
	// slash and not the hash table: `command -V zzc` says `tracked alias` on
	// a name's *first* lookup, and clearing the table with `unalias -a` or
	// turning tracking off with `set +h` does not change it (#2953).
	//
	// Two verbs, the same two TypeExternal takes: the name and the path.
	TypePathnameOperand string

	// TypeHashedExternal is that same line once the name is in the command
	// hash — the third wording for an external, and two columns have it.
	//
	// Measured 2026-09-18, a script file under `env -i PATH=/usr/bin:/bin
	// LC_ALL=C` with stdin /dev/null, asking `type ls`, running `ls`, and
	// asking again:
	//
	//	              first lookup        after it has run
	//	bash 5.3.20   ls is /bin/ls       ls is hashed (/bin/ls)
	//	dash 0.5.12   ls is /bin/ls       ls is a tracked alias for /bin/ls
	//	zsh 5.9.2     ls is /bin/ls       the same
	//	ksh93u+       tracked alias       the same
	//	BusyBox ash   ls is /bin/ls       the same
	//
	// Empty means the same sentence either way, which is what zsh, ksh93 and
	// BusyBox ash answer. ksh93 writes `tracked alias` on a name's *first*
	// lookup and is therefore TypeExternal's row and not this one — the
	// discriminator there is the slash, measured in #2953, and the table is
	// this field's.
	//
	// `command -V` writes whichever sentence `type` writes, in every column,
	// so this is one wording and not two. Two verbs, the same two TypeExternal
	// takes: the name and the path (#3579).
	TypeHashedExternal string

	// TypeUndefinedFunction is that line again for a function whose body has
	// not been read yet, in the two shells that have such a thing. One verb,
	// the name, and empty in a shell where a function is a function:
	//
	//	zsh    myfn is an autoload shell function
	//	ksh93  myfn is an undefined function
	//
	// Which name is one is [Runner.SetUndefinedFunctions], asked in the same
	// place and by the same rule that decides how it lists.
	TypeUndefinedFunction string

	// TypeUndefinedFunctionFrom is the same line for one whose file is
	// already known — the dialect's [Runner.SetUndefinedFunctionFiles]
	// answers where. Two verbs: the name and the file. Measured 2026-10-05
	// on zsh 5.9.2 (#6155): `autoload -Uzr myf` and `autoload -Uz /dir/myf`
	// both answer `myf is an autoload shell function from /dir/myf`, and a
	// plain `autoload -Uz myf` answers without the clause. Empty is no such
	// line, and the plain one is written instead.
	TypeUndefinedFunctionFrom string

	// TypeNotFound is a name `type` could not account for. One verb: the
	// name. Two of the four write it with no shell name or location in
	// front, which TypeNotFoundUnprefixed says.
	//
	//	bash   bash: line 1: type: nope: not found
	//	dash   nope: not found
	//	ksh93  ksh: whence: nope: not found
	//	zsh    nope not found
	TypeNotFound           string
	TypeNotFoundUnprefixed bool

	// NameReportQuoting spells the name in that sentence — and in
	// CommandVNotFound beside it — where the word is not one a shell could
	// write back bare.
	//
	// Zero is QuoteNever: the operand is written exactly as it was given,
	// which is what bash 5.3.20, zsh 5.9.2, dash 0.5.12 and BusyBox ash
	// 1.37.0 all do — measured 2026-09-18 on `type "a b"` and `command -V
	// "a b"`, where the four write `a b: not found` bare at 1, 1, 127 and
	// 127. ksh93u+ writes it back
	// **shell-quoted**, and it is the same spelling that column's trace
	// uses, measured character for character rather than assumed — which is
	// why TraceMetacharacters is read beside this rather than a second
	// alphabet being written down:
	//
	//	written      whence, ksh93u+        set -x; echo <word>
	//	a b          whence: 'a b': …       'a b'
	//	]]           whence: ']]': …        ']]'
	//	=ab          whence: '=ab': …       '=ab'
	//	ab=          whence: ab=: …         ab=
	//	a<TAB>b      whence: $'a\tb': …     $'a\tb'
	//	a!b          whence: a!b: …         a!b
	//	nosuchcmd    whence: nosuchcmd: …   nosuchcmd
	//
	// The leading-`=` row and the tab row are the two that say it is that
	// function and not a looser one: the position rule and the `$'…'`
	// spelling both carry over.
	//
	// It is the **report** and not every refusal: the same shell writes a
	// command word it could not run as `x.sh: line 6: a b: not found`, bare,
	// at 127. See #3666.
	NameReportQuoting TraceQuoting

	// TypeSentencePathQuoting spells the **path** inside a `type`-family
	// sentence, where the bare-path forms write the same path as it is.
	//
	// The second field about quoting a path, and it exists because one
	// column needs the two routes to *disagree*. ksh93u+ writes the path the
	// same way whether or not a sentence is around it, which is why
	// NameReportQuoting is applied in Runner.reportedPath — the one place
	// every builtin asked where a command is passes through. zsh 5.9.2 does
	// not: it quotes in the sentence and writes the bare path plain, so the
	// question is asked a second time, where the sentence is built.
	//
	// Measured 2026-09-19 on zsh 5.9.2, each probe a script file under
	// `env -i PATH=<dir>:/usr/bin:/bin LC_ALL=C` with a directory on PATH
	// holding an executable called `a b`:
	//
	//	type 'a b'          a b is '/…/bb/a b'
	//	command -V 'a b'    a b is '/…/bb/a b'
	//	whence -v 'a b'     a b is '/…/bb/a b'
	//	type './bb/a b'     ./bb/a b is './bb/a b'
	//	command -v 'a b'    /…/bb/a b
	//	whence 'a b'        /…/bb/a b
	//	where 'a b'         /…/bb/a b
	//	which 'a b'         /…/bb/a b
	//	type ls             ls is /bin/ls
	//
	// The **name** is not quoted either way — `a b is …` and not
	// `'a b' is …` — which is what separates this from NameReportQuoting,
	// the field ksh93 answers, where the name is quoted too.
	//
	// Read against TraceMetacharacters beside it, for the reason
	// NameReportQuoting is: the alphabet is that shell's own word-writing
	// function rather than a set of its own. Measured character for
	// character 2026-09-19 over 32 names differing by one byte —
	// `a<X>b` for each of a space and 31 punctuation marks — where every
	// path this sentence writes is byte for byte what the same shell's
	// `set -x` writes for the same word, the `'…'''…'` spelling of an
	// embedded quote included.
	//
	// Zero is QuoteNever: the path is written exactly as it was resolved,
	// which is what bash 5.3.20, ksh93u+, dash 0.5.12 and BusyBox ash all
	// do — and ksh93's quoting is NameReportQuoting's, applied to both
	// routes rather than to this one (#3702).
	TypeSentencePathQuoting TraceQuoting

	// TypeNotFoundOnStdout writes that line to standard output rather than
	// to standard error, which is half the panel:
	//
	//	bash   standard error
	//	dash   standard output
	//	ksh93  standard error
	//	zsh    standard output
	//
	// It is a question of its own and not a consequence of the wording. Two
	// shells treat a name they could not account for as a *report* — part of
	// what the reader asked `type` for, and so an answer — and two treat it
	// as a complaint about the request. Nothing else about the builtin
	// follows from which: the status is settled separately by
	// TypeNotFoundStatus, and the prefix by TypeNotFoundUnprefixed.
	//
	// The stream is visible in ways the wording is not. On the two shells
	// that report it, `type nope 2>/dev/null` still prints the line and
	// `p=$(type -p nope)` captures it; on the two that complain, both are
	// silent. It is also why a multi-name invocation reads in order there —
	// `type -t f cd if ls` puts every line, found or not, in one stream.
	//
	// A dialect that both prefixes the line and reports it on standard
	// output is not in the panel, but the two fields do not constrain each
	// other: the prefix is chosen first and the stream carries whatever
	// results.
	TypeNotFoundOnStdout bool

	// TypeNotFoundStatus is what `type` reports when a name was not
	// accounted for. Zero means 1, which is what the three bash columns,
	// ksh93 and zsh answer; dash and BusyBox ash answer with a missing
	// command's 127.
	//
	// Measured 2026-09-19 over a script file, all seven columns. ash is with
	// dash here rather than with the group the sentence used to put it in,
	// and dialect/ash already holds 127 — the value was right and the
	// sentence was the claim that was not.
	TypeNotFoundStatus int

	// CommandVNotFound is what `command -V` says about a name that is
	// nothing, which is `type`'s complaint with a different name in front:
	// two shells blame `command`, and the two that keep the shell's name off
	// the line here keep it off there too — TypeNotFoundUnprefixed,
	// TypeNotFoundOnStdout and TypeNotFoundStatus speak for both builtins.
	// One verb, the name.
	CommandVNotFound string

	// FunctionListingHeader is how a function said back whole begins —
	// `declare -f`, and the `type` that follows its sentence with the body.
	// Two verbs: the name, and the laid-out body, which starts at its
	// opening brace. bash gives the brace a line of its own and zsh keeps it
	// on the header's, which is why the join is the dialect's to word; the
	// layout inside the braces is the dialect's function layout.
	FunctionListingHeader string

	// FunctionListingKeywordHeader is that header for a function declared
	// with the `function` word, where the dialect writes the word back.
	// Empty means the dialect writes one header for both spellings.
	//
	// Measured 2026-09-20 across all seven columns from `typeset -f f` over
	// `f() { echo x; }` and `function f { echo x; }` in turn, `env -i
	// PATH=/usr/bin:/bin LC_ALL=C` over a script file: bash 5.3,
	// bash-as-`sh` and bash 3.2 write `f () ` and zsh 5.9.2 writes `f () {`
	// whichever word declared it, and ksh93u+ writes the spelling back —
	// `f() { echo x; }` against `function f { echo x; }`. dash and BusyBox
	// ash never reach the field: neither has `typeset` at all, both answer
	// `typeset: not found` at 127, and dash has no `function` word to
	// declare with either.
	//
	// It exists because in one shell the two spellings are two *programs*.
	// ksh93's `typeset` declares a local in a `function f { … }` body and
	// assigns the global in an `f() { … }` one — see
	// Semantics.TypesetLocalNeedsKeywordFunction — so a listing that wrote
	// `f () ` back for a keyword function hands over a program whose
	// variables are global where the original's were local. That is #1406's
	// failure one layer up: the body goes through syntax.Print, which does
	// keep FuncDecl.Keyword, and the header does not go through it at all.
	//
	// Measured 2026-09-08 and again 2026-09-12 on ksh93u+ 2012-08-01:
	// `functions g` writes `function g { typeset x=1; }` for the keyword
	// form and `f(){ :; }` for the other. bash 5.3, bash 3.2 and zsh 5.9.2
	// write `f () ` back for either spelling, which they may because
	// `typeset` declares a local in both bodies there.
	FunctionListingKeywordHeader string

	// FunctionListingNameSpelling is how this dialect writes the name inside
	// that header — see [FunctionListingNameSpelling], which carries the
	// panel. Zero is the quoting answer, which is what the column that can
	// hold the widest names takes.
	FunctionListingNameSpelling FunctionListingNameSpelling
	// FunctionListingNameDollarQuotes writes a listed function's name in
	// `$'…'` when the locale cannot print a byte of it, where false writes
	// the bytes as they are. Measured 2026-10-01: with `ヌ` defined —
	// UTF-8 e3 83 8c, two of which are C1 controls to a single-byte locale
	// — `LC_ALL=C functions ヌ` writes `$'\343\M-\C-C\M-\C-L' () {` in zsh
	// 5.9.2, and `LC_ALL=C declare -f` in bash 5.3 and `typeset -f` in ksh93
	// write the three bytes. See Runner.dollarQuotedFunctionName.
	FunctionListingNameDollarQuotes bool

	// FunctionListingAssignmentNameHeader is that header for a name the
	// dialect above spells with the keyword — the one shape where a bare
	// `name ()` would not read back as a definition. Two verbs, the same pair
	// FunctionListingHeader takes: %[1]s the name and %[2]s the body.
	//
	// A wording of its own rather than a prefix pasted on, for the reason
	// FunctionListingKeywordHeader is one: where the keyword goes and what
	// stands around it is the dialect's sentence, not a string operation on
	// somebody else's.
	FunctionListingAssignmentNameHeader string

	// UndefinedFunctionListing is the **whole row** a `-f` listing writes for
	// a name the shell is still waiting to read a body for, in the dialect
	// whose rendering has no header and no braces to put a body in. One
	// verb: the name.
	//
	// Measured 2026-09-15 on ksh93u+ 2012-08-01: `typeset -fu nm; typeset -f
	// nm` writes `typeset -fu nm` — a declaration, and nothing else on the
	// line. zsh writes a body with `# undefined` in it instead, which is the
	// header-and-block shape [Runner.SetUndefinedFunctions] already answers,
	// so that dialect leaves this empty and the block form stands.
	//
	// Both halves are needed and neither subsumes the other: the hook says
	// *which* names are still waiting, and this says what a shell with no
	// block to write puts on the line for one.
	UndefinedFunctionListing string

	// FunctionNameListing is how a **names-only** function listing spells
	// one name — `typeset +f`, `declare -F` with an operand. One verb, the
	// name. Empty is the bare name, which is what two of the three shells
	// with the shape write.
	//
	// A wording rather than a plain print because ksh93 writes the spelling
	// the function was *declared* with: measured, `f()` for a parenthesised
	// declaration. The name is written **raw** in every dialect — a listing
	// of names is a list and not a program that reads back — so what this
	// carries is punctuation and never quoting.
	FunctionNameListing string

	// FunctionNameListingKeyword is that spelling for a function declared
	// with the `function` word. Empty falls back to FunctionNameListing,
	// which is every dialect that does not tell the two apart.
	//
	// Measured on ksh93u+: `f() { :; }; function g { :; }; typeset +f`
	// writes `f()` and then `g`. The pair in one listing is what makes it
	// visible — a row with one declaration form reads as a fixed suffix.
	FunctionNameListingKeyword string

	// FunctionListingIsSourceText writes a function back as it was
	// **written** — [syntax.FuncDecl.SourceText], terminator and all —
	// instead of laying the tree out under FunctionListingHeader.
	//
	// ksh93 alone, and it is not a spacing preference. That shell keeps the
	// definition's characters and reproduces them: comments inside the body
	// survive, `f(){    echo     a   ;   }` comes back with every one of
	// those blanks, and the listing ends with the `;` that ended the
	// statement rather than with a newline of its own — so a `-c` line's
	// listing has no trailing newline at all and a script's ends with the
	// one that terminated the definition. Measured 2026-09-13 on ksh93u+
	// 2012-08-01 through `cat -A`.
	//
	// Nothing is added around the text, which is what makes a bare listing
	// of two definitions read `f() { :; };g() { :; };` there: each one
	// carries its own terminator and the shell writes no separator between
	// them.
	//
	// It reads the text and never keeps it: [syntax.Dialect].
	// FunctionDefinitionIsSourceText is what puts it on the declaration, and
	// a tree that was parsed without it — or built by hand, or left by a
	// refused parse — has none, so this falls back to the layout rather than
	// writing nothing. The two flags are separate because a tree parsed by
	// one dialect may be run by another's vector (#2610).
	FunctionListingIsSourceText bool

	// BuiltinUsageUnprefixed writes it with no location and no shell name in
	// front, which is what ksh93 does with every usage line.
	BuiltinUsageUnprefixed bool

	// BuiltinComplaintUnprefixed names the builtins whose *complaint* is
	// written bare as well, where the dialect prefixes everyone else's.
	//
	// A set rather than a flag, because it is not the dialect's rule: ksh93
	// writes `/bin/ksh: command: -Q: unknown option` and, from the same
	// invocation a line later, `alias: -Q: unknown option` with nothing in
	// front. Measured over every builtin this shell has, exactly three are
	// bare — `alias`, `builtin` and `pwd` — and the rest carry the shell's
	// name. Nothing about those three explains it, which is why this is a
	// list of measurements and not a rule with a reason (#2345).
	//
	// It reaches the complaint only. BuiltinUsageUnprefixed already answers
	// for the usage block under it, and answers for the whole dialect.
	BuiltinComplaintUnprefixed map[string]bool

	// JobLine is one row of a `jobs` listing. Four verbs: the number, the
	// marker that says which job `%%` means, the state and the command.
	//
	// All four are filled in, and none of them agrees with another about any
	// of it — measured to the byte:
	//
	//	bash   [1]-  Running                    sleep 0.3 &
	//	dash   [2] + Running
	//	ksh93  [2] +  Running                 <command unknown>
	//	zsh    [1]  - running    sleep 0.3
	//
	// The marker spacing, the width of the state column and the case of the
	// word are all this string's business. Whether the command is there is
	// not: dash and ksh93 kept no text for a `&` job, which
	// JobsShowBackgroundCommand answers, and JobUnknownCommand is only what
	// to print in its place.
	//
	// ksh93's running state carries a leading space of its own, so that its
	// stopped and running lines end in the same column. Odd, and exactly
	// what it does.
	JobLine string

	// JobElementLine is the row a `jobs` listing writes for each element of a
	// backgrounded pipeline after the first, in the dialect that lists one an
	// element at a time. Two verbs: the element's state and its command. The
	// first element is written in JobLine with the job's number and marker,
	// and every element's command but the last's is followed by
	// JobElementJoin. Empty is a pipeline listed on one row, as typed.
	//
	// Measured 2026-10-02 on zsh 5.9.2, `/bin/sleep 0.3 | cat & jobs`:
	//
	//	[1]  + running    /bin/sleep 0.3 |·
	//	       running    cat
	//
	// with a blank after the bar, and each element in its own state — a
	// first element that has ended reads `done` or `exit 3` above a `running`
	// one. See Runner.printJobElements (#5322).
	JobElementLine string
	// JobElementLineLong is that row as `jobs -l` writes it, with the
	// element's own process id as a string: `jobs -p`, which names the group,
	// writes the same width of blanks there.
	JobElementLineLong string
	// JobElementJoin is what follows each element's command but the last's.
	JobElementJoin string

	// JobLineLong is the same row as `jobs -l` writes it, with the process
	// id in it. Five verbs: the number, the marker, the process id, the
	// state and the command.
	//
	// A separate format rather than a field spliced into JobLine, because
	// where the id goes is not one rule. Measured to the byte, with a
	// five-digit id:
	//
	//	bash   [1]+ 41293 Running                    sleep 0.4 &
	//	dash   [1] + 41293 Running
	//	ksh93  [1] + 41293\t Running                 <command unknown>
	//	zsh    [1]  + 41293 running    sleep 0.4
	//
	// bash spends one of the two spaces after its marker on the id; the
	// other three insert the id and keep the spacing they had. ksh93 puts a
	// tab after it. And dash narrows its state column by exactly what the id
	// took, so that the command column stays where it was — the only shell
	// in the panel that does, and invisible in practice, because dash keeps
	// no command text and what moves is trailing whitespace. The width here
	// is the measured one for a five-digit id rather than that arithmetic.
	//
	// Empty means JobLine with the id and a space in front of the state,
	// which no dialect in the panel relies on.
	JobLineLong string

	// JobDirectoryLine is the line `jobs -d` writes under a job's row, naming
	// the directory that job was started in. One verb: the directory, with
	// the home directory already written `~`.
	//
	// A line of its own rather than a column, because that is what was
	// measured. zsh 5.9.2, 2026-09-25, `cd /tmp/x; sleep 5 & jobs -d`:
	//
	//	[1]  + running    sleep 5
	//	(pwd : /tmp/x)
	//
	// The row above it is the ordinary state row, unchanged — `jobs -ld`
	// writes the long row and then this line, and the state filters keep or
	// drop the pair together.
	//
	// zsh is the only shell in the panel with the letter, so this is the only
	// dialect that fills it in and the fallback is that shell's spelling.
	// See Semantics.JobsOptions for why the letter set, not an axis, is what
	// decides who can reach it.
	JobDirectoryLine string

	// JobRunning, JobStopped and JobDone are the states a job is listed in.
	// No verbs.
	//
	// JobDone is the one a job is in exactly once: the listing that reports
	// it is the listing that forgets it.
	JobRunning string
	JobStopped string
	JobDone    string

	// JobStoppedBySignal replaces JobStopped for a job stopped by a
	// particular signal, keyed on that signal. One verb, as JobStopped has:
	// the signal's number. A signal with no entry, and a nil map, leave
	// JobStopped standing for every stop, which is what a dialect with one
	// word wants.
	//
	// **Keyed on the signal rather than worded with it**, because the word
	// is not the host's name for the signal and not derivable from it: a
	// shell that words this at all words `SIGSTOP` as *a signal* and
	// `SIGTTIN` as *tty input*, which is the job-control meaning rather than
	// the signal's own — so SignalDescriptions cannot supply it and a map is
	// what holds four answers to one question.
	//
	// Measured 2026-09-26 on a pseudo-terminal, `TERM=dumb`, one `sleep 30
	// &` and a `kill` per row, with a `jobs` after each to show the listing
	// and the notice agree. zsh 5.9.2 (aarch64-apple-darwin25.4.0):
	//
	//	kill -TSTP %1   [1]  + suspended  sleep 30
	//	kill -STOP %1   [1]  + suspended (signal)  sleep 30
	//	kill -TTIN %1   [1]  + suspended (tty input)  sleep 30
	//	kill -TTOU %1   [1]  + suspended (tty output)  sleep 30
	//
	// So SIGTSTP — which is what ^Z sends, and the one this shell had
	// already — is the plain word, and SIGSTOP, SIGTTIN and SIGTTOU each
	// have one of their own, which is why nothing common looked wrong
	// (#4527).
	//
	// The other two columns that word a state were measured the same day and
	// are left as they are. bash 5.3.20 writes `Stopped` for every one of
	// those signals, so it
	// has one word and no entries here. dash 0.5.12 has four wordings of its
	// own — `Suspended: 18`, `Suspended (signal): 17`, `Stopped (tty input):
	// 21`, `Stopped (tty output): 22`, each carrying the number JobStopped's
	// verb already supplies — and is left until that row is measured across
	// its own surfaces rather than changed from one probe.
	JobStoppedBySignal map[syscall.Signal]string

	// JobDoneNotice replaces JobDone when the shell is *reporting* that a job
	// ended, rather than listing one that has. Empty uses JobDone for both,
	// which is what the other four dialects want. No verbs.
	//
	// ksh93 needs the two: it announces `Done` and then lists the same job
	// as `Running`, because its listing has not noticed what its reaper
	// already said. Two statements about one job, and both are ksh's.
	//
	// Measured 2026-09-20 across all seven columns, `sleep 0.2 &` and then a
	// `jobs` after it has ended:
	//
	//	bash 5.3, bash-as-`sh`, bash 3.2   [1]+  Done       sleep 0.2
	//	dash, BusyBox ash                  [1] + Done
	//	ksh93u+                            [1] +  Running   <command unknown>
	//	zsh 5.9.2                          nothing
	//
	// So the four that word it at all word it once, and only ksh93 needs a
	// second word. zsh is not a fifth answer: it has forgotten the job by
	// the time the listing runs, so it has nothing to say rather than a
	// different thing to say — which is what JobDone's own comment means by
	// the listing that reports a job being the listing that forgets it.
	JobDoneNotice string

	// JobExited replaces JobDone where the job ended with a non-zero status.
	// One verb: the status. Empty leaves JobDone standing for both, which is
	// what a dialect that does not distinguish them wants.
	//
	//	bash   Exit 1
	//	dash   Done(1)
	JobExited string

	// JobSignaled replaces JobDone where a *signal* ended the job, rather
	// than the job exiting by itself. Two verbs: the shell's words for the
	// signal — see Diagnostics.SignalDescriptions — and its number. Empty
	// leaves JobDone standing, which is what a dialect that does not name
	// the signal wants.
	//
	// It takes precedence over JobExited, which a signal death would
	// otherwise reach: a killed job's status is not zero in any dialect
	// here, so a shell that names both would have to decide, and every
	// shell that names a signal at all names the signal.
	//
	// Measured 2026-09-25 on a pseudo-terminal, `sleep 30 &` and a `kill`
	// after it. zsh 5.9.2 is the only column this is set for so far:
	//
	//	[1]  + terminated  sleep 30
	//	[1]  + hangup     sleep 30
	//	[1]  + interrupt  sleep 30
	//	[1]  + killed     sleep 30
	//
	// bash 5.3.20 names it too and words it differently — `[1]+
	// Terminated: 15  sleep 30`, the host's words with the number after
	// them, which is what the two verbs are for — and is left unset here
	// until that row is measured across its own surfaces (#4508).
	JobSignaled string

	// WaitIsQuietForTerminate keeps a named `wait` silent over a job a TERM
	// ended, in the dialect that reports every other signal there. Measured
	// 2026-10-02 on bash 5.3.20, `sh -c 'kill -SIG $$' & wait $!`: ALRM,
	// USR2, SEGV, KILL and HUP each write the killed-command notice, TERM
	// writes nothing and leaves 143, and PIPE is quiet as it is everywhere
	// (#5389).
	WaitIsQuietForTerminate bool

	// WaitIsQuietForATrappedSignal keeps a `wait` silent over a job that died
	// of a signal the shell has a trap for — a handler or an ignore — when it
	// waits. Kept apart from KilledCommandNoticeForATrappedSignal because the
	// two routes part: the foreground one writes a bare notice and this one
	// writes nothing at all.
	//
	// bash 5.3. Measured 2026-11-01 on bash 5.3.20, each shell in a process
	// group of its own: `trap 'echo T' USR1; /bin/sleep 1 & /bin/sleep 0.3;
	// kill -USR1 $!; wait $!` is st=158 in silence, through `wait %1` and a
	// bare `wait` alike, where the same line with USR2 trapped instead writes
	// the located notice. It is the table at the wait that decides: a trap
	// set after the job died and before the `wait` silences it, and one
	// removed in between brings the notice back. bash 3.2 is silent too but
	// asks the table as it stood when the job died; dash and ksh93 write
	// what they always write, and zsh writes nothing either way (#7164).
	WaitIsQuietForATrappedSignal bool

	// JobUnknownCommand is printed in the command column of a job whose text
	// the shell did not keep. No verbs.
	//
	// ksh93 alone: `<command unknown>`, where dash leaves the column empty.
	// Whether the text was kept is the semantics question — this is only
	// what to print in its place.
	JobUnknownCommand string

	// JobStoppedNotice is what an interactive shell says when the job in
	// front of it stopped — what ^Z prints. Four verbs: the job number, the
	// marker, the shell's own name and the command.
	//
	// Empty prints the `jobs` listing's own row, which is what three of the
	// four do: `[1]+  Stopped   sleep 40` in bash, and the same shape in
	// dash and ksh93 with each one's own state word. zsh writes a sentence
	// instead and names itself in it, which no listing row does.
	JobStoppedNotice string

	// JobStoppedNoticeOnANewLine starts that notice on a line of its own.
	//
	// The terminal echoed `^Z` where the cursor was and left it there. bash
	// and zsh write a newline before the notice, so it lands under the echo;
	// dash and ksh93 write it straight after, on the same line. Measured
	// through a pseudo-terminal, which is the only place the difference
	// exists.
	JobStoppedNoticeOnANewLine bool

	// JobResumedInForeground is how `fg` names the job it put back in front.
	// Four verbs: the number, the marker, the command, and the state word —
	// see Runner.resumeState, which is what the fourth one is for.
	//
	// Empty prints the command alone, which is what the other four dialects
	// do — re-measured 2026-09-20 through a pseudo-terminal with `sleep 0.4
	// &` and then `fg`: `sleep 0.4` in bash 5.3, bash-as-`sh`, dash and
	// BusyBox ash, and `sleep 0.4 ` with a trailing space in ksh93u+. bash
	// 3.2 declines job control on that arrangement and answers `fg: no job
	// control`, so it is a column with no row rather than a column that
	// agrees.
	//
	// zsh prints a listing row, and the state in it is **not** always the
	// same word. Measured 2026-09-15 through a pseudo-terminal, zsh 5.9.2:
	//
	//	fg on a job stopped by a signal   [1]  + continued  sleep 5
	//	fg on a job that is running       [1]  + running    sleep 1
	//
	// The second is the job's ordinary listing row, `running` and all. So
	// this is JobLine's shape with the state supplied rather than a sentence
	// with `continued` in it, which is what it was until the running job was
	// measured: the comment here recorded one row and read it as a word that
	// "appears nowhere else" (#2838).
	JobResumedInForeground string

	// JobResumedInBackground is the same for `bg`, and here all four differ:
	// bash writes the row's head and the command with an `&` after it, dash
	// the number and the command, ksh93 a tab between them and no space
	// before the `&`, and zsh the same `continued` row it prints for `fg`.
	//
	// The state verb is offered here too, and zsh's wording does not take it:
	// the only job `bg` reaches is one that was stopped, because the shell
	// whose row carries a state is also the one that refuses `bg` for a job
	// that is already running — see JobAlreadyInBackground.
	//
	// Empty prints the command with ` &` after it.
	JobResumedInBackground string

	// JobContinued is the state word a resume notice carries for a job that
	// was actually continued, in the one dialect whose notice is a listing
	// row. `continued` in zsh, and it is the state column of that row rather
	// than a sentence — which is why it sits here beside JobRunning and
	// JobStopped now that the running case has been measured.
	//
	// Empty means `continued`, which is the only spelling in the panel.
	JobContinued string

	// JobAlreadyInBackground is `bg` given a job that is not stopped. Two
	// verbs: the builtin and the job's number.
	//
	// Empty is a dialect that does not check, and that is the ordinary case
	// rather than an omission — it resumes the job it was given and prints
	// the usual notice. Measured 2026-09-15, `env -i`, a script file with
	// `set -m` on a pseudo-terminal and again at an interactive prompt, both
	// giving the same answers:
	//
	//	bash 5.3.15   bg: job 1 already in background   status 0
	//	zsh 5.9.2     bg: job already in background     status 1
	//	ksh93u+       [1]	sleep 3 &                     status 0
	//	dash          [1] sleep 3                       status 0
	//	BusyBox ash   [1] sleep 1                       status 0
	//
	// Each complaint is written with the dialect's own location prefix, so
	// bash's names the builtin in the sentence and zsh's does not: zsh's
	// prefix already carries it.
	//
	// The two that complain print no resume notice and send no continue, and
	// they differ over the status — which is why the status is a field of its
	// own rather than the 1 a refusal usually is.
	JobAlreadyInBackground string

	// JobAlreadyInBackgroundStatus is what that reports, and zero means zero.
	//
	// Read only where JobAlreadyInBackground is set, so there is no default
	// to reserve: bash complains and still reports success, zsh complains and
	// reports 1, and a dialect that says nothing never reaches either.
	JobAlreadyInBackgroundStatus int

	// StoppedJobsAtExit is the warning an interactive shell gives when
	// leaving would abandon a stopped job — see
	// Semantics.StoppedJobsHoldTheExit, which is what decides whether it
	// stays at all. One verb: the shell's own name.
	//
	// It wins over RunningJobsAtExit where there is one of each: measured,
	// a session holding a suspended job and a `sleep 40 &` is told about the
	// suspended one in both shells that say anything.
	//
	// Written without the location prefix every other diagnostic carries:
	// one of the two shells that says this names itself in the sentence and
	// the other names nobody, and neither writes a line number.
	StoppedJobsAtExit string

	// RunningJobsAtExit is the same warning for a job that is still running,
	// which a shell gives only where the session has asked it to — see
	// Runner.ChecksRunningJobsAtExit. Measured through a pseudo-terminal:
	// bash 5.3.15 with `shopt -s checkjobs` says `There are running jobs.`
	// and zsh 5.9.2 says `zsh: you have running jobs.`, each the same shape
	// as its own stopped-job sentence with one word changed.
	//
	// A second wording rather than a parameter of the first, because the two
	// shells do not build it the same way: one says `stopped`/`running` where
	// the other says `suspended`/`running`, so there is no shared sentence
	// with a word in it.
	RunningJobsAtExit string

	// JobsHUPedAtExit is what a session says as it leaves, having sent
	// SIGHUP to the jobs it was abandoning — see
	// Runner.SendsHangupToJobsAtExit, which is what decides whether it sends
	// at all. Two verbs: the shell's own name and the number of jobs.
	//
	// Empty is silence, and silence is the answer everywhere but zsh — bash
	// has the capability under `shopt -s huponexit` and still says nothing
	// about it. Measured 2026-09-25 through a pseudo-terminal, `sleep 30 &`
	// then `exit`: zsh 5.9.2 writes `zsh: warning: 1 jobs SIGHUPed` and the
	// job is gone; bash 5.3.20 and bash 3.2.57 say nothing, with
	// `shopt -s huponexit` as without it; ksh93u+ and dash say nothing and
	// have no option to say it with.
	//
	// `jobs` however many, including one — the sentence does not agree in
	// number, which is why the wording carries the word rather than the
	// caller choosing between two of them. It goes to the error stream: an
	// `exec 2>file` in the session captures it and the terminal never sees
	// it.
	//
	// The count is the jobs that were **signaled**, which is not the same as
	// the jobs in the table: one running job beside one stopped one is
	// `1 jobs SIGHUPed` in the reference. See
	// Semantics.HangupAtExitSkipsStoppedJobs, which is what puts the stopped
	// one outside the count by putting it outside the send.
	JobsHUPedAtExit string

	// StoppedJobsAtExitStatus is what the `exit` that was held back reports.
	// Zero is what zsh answers, which is also the shape of a dialect that
	// never holds an exit at all; bash answers 1, a builtin that failed.
	//
	// One number for both kinds of job, which is measured and not assumed:
	// `exit` held back by a *running* job reports 1 in bash and 0 in zsh,
	// exactly as the stopped one does.
	StoppedJobsAtExitStatus int

	// EmptyRedirectTarget replaces CannotOpen and CannotCreate where the
	// target expanded to nothing. One verb: the name, which is empty — it is
	// there so the shape matches the other two rather than because it says
	// anything.
	//
	// ksh93 alone, and it is two departures at once: no bracketed reason,
	// and "open" even where the redirection was creating. Empty leaves the
	// ordinary wordings standing, which is what the other four want.
	//
	// Measured 2026-09-19 over all seven columns with `e=; echo x > $e`:
	// ksh93 `: cannot open`; bash 5.3, bash-as-`sh` and bash 3.2 all
	// `$e: ambiguous redirect`; dash `cannot create : Directory
	// nonexistent`; zsh `no such file or directory: `; BusyBox ash
	// `can't create : nonexistent directory`. Four wordings and no
	// abstention, so ksh93 is alone in needing a field and the column the
	// old sentence left out is one of the four that do not.
	EmptyRedirectTarget string

	// AmbiguousRedirect is a redirection whose target did not expand to
	// exactly one word. One verb: the target *as it was written*, which is
	// what bash names — `$e`, not what `$e` came to.
	//
	// Only the dialect that expands a target as an ordinary word has one,
	// because only there can the result be a number of words other than one.
	AmbiguousRedirect string

	// DuplicationTargetIsNotADescriptor is `>&word` or `<&word` where the
	// word expanded to exactly one thing and that thing is not a descriptor
	// number. Two verbs: the target *as it was written*, and what it
	// expanded to.
	//
	// The verbs are two because the shells name two different things. bash
	// calls it an ambiguous redirect and names the expansion; ksh93 says the
	// file unit number is bad and names the expansion too; zsh names nobody
	// at all and says only that a file number was expected, which is why a
	// wording here may use neither verb.
	DuplicationTargetIsNotADescriptor string

	// SubstitutionTargetWithMore is the refusal of a redirection target that
	// begins with a process substitution and has more after it — see
	// Semantics.SubstitutionTargetWithMoreIsRefused. No verbs: the one shell
	// that refuses it names nothing.
	SubstitutionTargetWithMore string

	// FdVariableDuplicationTargetIsNotADescriptor replaces it where a
	// `{name}` stands in front of the operator. A third verb, `%[3]s`, the
	// name — which is what bash 5.3.20 names: `true {v}<&foo` is `v:
	// ambiguous redirect` where `true 4<&foo` is `foo: ambiguous redirect`
	// (#6868). Empty leaves DuplicationTargetIsNotADescriptor standing, which
	// is ksh93's answer.
	FdVariableDuplicationTargetIsNotADescriptor string

	// FdVariableEmptyDuplicationTarget is the same for a word that came to
	// nothing, the same three verbs, and it follows
	// FdVariableDuplicationFailed's line where the dialect writes one: bash
	// 5.3.20 answers `true {v}<&""` with `redirection error: cannot
	// duplicate fd: Bad file descriptor` and then `: Bad file descriptor` —
	// the expansion, where `true 4<&""` names the word as written (#6868).
	// In about half of all runs bash writes a number in place of the empty
	// name — a different one each time, so a value it never set — and the
	// empty name is the run it gives otherwise.
	FdVariableEmptyDuplicationTarget string

	// EmptyDuplicationTargetOnAnotherDescriptor replaces
	// EmptyDuplicationTarget where a descriptor is written in front of the
	// operator and it is not the operator's own — 0 for `<&`, 1 for `>&`. A
	// fourth verb, `%[4]d`, that descriptor: bash 5.3.20 answers `true
	// 4<&""` with `4: Bad file descriptor` and `true 2>&""` with `2: …`,
	// where `true 0<&""` and `true 1>&""` name `""` as the bare operator does
	// (#6868). Empty leaves EmptyDuplicationTarget standing.
	EmptyDuplicationTargetOnAnotherDescriptor string

	// JoinedModeMismatch is the refusal of a redirection list that joins one
	// descriptor both for reading and for writing — see joinModes. One verb,
	// `%[1]d`, the descriptor. Empty is a sentence of the substrate's own.
	JoinedModeMismatch string

	// EmptyDuplicationTarget replaces it where the word expanded to nothing.
	// The same two verbs, and here the first earns its place: bash writes
	// `"": Bad file descriptor` for `<&""`, quotation marks and all, which is
	// the target as it was written and not the empty string it came to.
	//
	// Empty leaves DuplicationTargetIsNotADescriptor standing, which is what
	// zsh wants — it says the same thing either way — and what the core
	// wants, which has nothing else to say.
	EmptyDuplicationTarget string

	// CoprocessDuplicationTargetName is what a refused `>&p` calls the word
	// when no coprocess is running — see
	// Semantics.CoprocessNamedByARedirection, which is what makes `p` a
	// target at all. It stands where a number usually stands in
	// DuplicationSourceNotOpen, and the two shells with the facility fill it
	// differently: ksh93 quotes the word the script wrote and says `p:
	// cannot open [Bad file descriptor]`, where zsh names the *facility* and
	// says `coprocess: bad file descriptor`.
	//
	// Empty means the word as written, which is ksh93's answer and the one a
	// dialect that grows the facility gets for nothing.
	CoprocessDuplicationTargetName string

	// ExportNotAFunction is `export -f` given a name that is not one. One
	// verb: the name.
	ExportNotAFunction string
	// ExportCannotExportFunction is `export -f` given a function whose name
	// cannot be carried in the environment. One verb: the name.
	//
	// Asked after ExportNotAFunction, which is the measured order: a name that
	// holds an `=` and is *not* a function draws `not a function` and not this.
	// Empty falls back to the one shell in the panel that carries functions
	// this way and therefore the only one that can refuse to.
	ExportCannotExportFunction string

	// ReadonlyNotAFunction is `readonly -f` given a name that is not one —
	// the same refusal ExportNotAFunction is, under the other word, and a
	// field of its own because the sentence names the builtin. One verb: the
	// name. Measured 2026-09-16 on bash 5.3.20: `readonly: nosuchfn: not a
	// function`, at 1.
	ReadonlyNotAFunction string

	// ReadonlyFunctionRedefined is a definition refused because the name is a
	// frozen function. One verb: the name. Measured 2026-09-16 on bash 5.3.20
	// and bash 3.2.57 — `b: readonly function`, at 1, under the shell's
	// ordinary location prefix, and not fatal: the definition after it runs.
	//
	// Empty in a shell with no frozen functions, where nothing reaches this.
	ReadonlyFunctionRedefined string

	// UnsetReadonlyFunction is `unset -f` refusing to remove a frozen
	// function — UnsetReadonly's sentence for the other table, and a separate
	// field because the last word differs: bash 5.3.20 says `unset: b: cannot
	// unset: readonly function` where the variable is `readonly variable`.
	// One verb: the name.
	UnsetReadonlyFunction string

	// ExportFunctionOptionRefused is `export -f` in a dialect that knows the
	// letter and will not carry a function. No verbs.
	//
	// One shell needs it, and needing it is the measurement: it answers
	// `export -q` with `bad option: -q` and `export -f` with `invalid
	// option(s)`, naming the letter in one and not the other. `-f` is not
	// unknown to it — it means functions to that shell's `typeset` — so what
	// it refuses is the combination rather than the letter, and it says so
	// differently. Empty leaves `-f` to the ordinary unknown-option path,
	// which is what the other two want.
	ExportFunctionOptionRefused string

	// ReturnOutsideAFunction is a `return` with nothing to return from —
	// neither a function nor a sourced file. No verbs.
	//
	// Only bash says anything at all — all three of its columns — and it
	// is also the only one that keeps going. Measured 2026-09-19 over all
	// seven columns, `return 3` at the top of a script:
	//
	//	bash 5.3, bash 3.2   the complaint, then the next command, status 0
	//	bash-as-`sh`         the complaint, then the script ends, status 2
	//	dash, ksh93, zsh,    silence, and the script ends at 3
	//	  BusyBox ash
	//
	// So the wording is bash's in all three of its columns and nobody
	// else's, and the four that end the script have nothing to word.
	//
	// What stood here before credited three unnamed columns with obeying it,
	// which was two errors in one clause: the panel leaves four columns to
	// obey rather than three, and bash was in neither group — it neither
	// obeyed nor was counted among those that did.
	//
	// The correction is written with the names rather than with a number,
	// and deliberately: a sentence that quotes the miscount back is still a
	// miscount on the page, and a reader skimming for the answer finds the
	// quotation as readily as the correction under it.
	//
	// The middle row is the one worth keeping: the *same binary* called `sh`
	// draws the same sentence and then treats it as fatal, which is a third
	// behavior neither of the two groups holds. It is not a dialect value —
	// there is no bash-as-`sh` preset — and it is the column a four-shell
	// reading of this field would never have reached.
	ReturnOutsideAFunction string

	// LoopControlOutsideALoop is a `break` or a `continue` with no loop
	// around it. One verb: the builtin's own name.
	//
	// The panel divides three ways and the wording carries only the first
	// two. dash and bash called as `sh` say nothing at all, so their answer
	// is the empty string; bash names the three loops POSIX has, and zsh
	// names the four it has. Whether the misuse also stops the script is a
	// separate question — see Semantics.LoopControlOutsideALoopIsFatal —
	// because bash says this and carries on.
	//
	// Measured 2026-09-10 with `echo t; break; echo after`:
	//
	//	dash        nothing, `after` runs, status 0
	//	bash 5.3    break: only meaningful in a `for', `while', or `until' loop
	//	bash-as-sh  nothing, `after` runs, status 0
	//	bash 3.2    the same as bash 5.3, at its own line number
	//	zsh         break: not in while, until, select, or repeat loop
	//
	// The name is written into the message here and stripped again by the
	// dialect that puts a builtin's name in the location instead, which is
	// how `zsh:break:1: not in while, …` comes out without saying `break`
	// twice.
	LoopControlOutsideALoop string

	// LoopControlCount is a `break` or `continue` whose count the shell will
	// not read — `break abc`. Two verbs, the same pair and the same order
	// Diagnostics.NumericArgument takes: %[1]s the builtin's name and %[2]s
	// the operand. Empty falls back to NumericArgument, which is the right
	// answer for three of the panel, and then to the substrate's own.
	//
	// **Every column in the panel refuses it and ours refused none of them**
	// — the count reader took any word it could not read as 1 and said
	// nothing, so `break abc` left the loop at status 0 and the script
	// could not tell
	// that from a plain `break`. Measured 2026-09-14, `for i in 1 2; do
	// break abc; echo tail; done; echo after` in a script file under
	// `env -i`:
	//
	//	dash        break: Illegal number: abc             st 2
	//	bash 5.3    break: abc: numeric argument required   st 2
	//	bash 3.2    the same sentence                       st 128
	//	bash-as-sh  the same sentence                       st 2
	//	ksh93       break: abc: label not implemented       st 1
	//	zsh         break: argument is not positive: 0      st 1
	//	BusyBox ash break: Illegal number: abc              st 2
	//
	// Neither `tail` nor `after` is printed in any of them: **the script
	// ends**, in all seven, which is why there is no axis here for whether
	// it does. That is not BadOptionToSpecialBuiltinFatal reaching a second
	// builtin — plain bash answers No there and ends the script here anyway
	// (#2800).
	//
	// ksh93's sentence is about a *label* because its `break` takes one; it
	// is that shell's own concept and not a wording of "number".
	LoopControlCount string
	// LoopControlCountNamesTheNumber writes the number the count *read as*
	// into the sentence in place of the word the script wrote. zsh alone:
	// `break abc` there is `argument is not positive: 0`, and `break -1` is
	// `argument is not positive: -1`. Measured 2026-09-14.
	//
	// A flag rather than a third verb, because the two readings are never
	// both wanted: the six columns that quote the word never quote a number,
	// and the one that quotes a number never quotes the word.
	//
	// One measured row this does not reach, recorded rather than modeled:
	// zsh reads the operand as *arithmetic*, so `break 1abc` there is `bad
	// math expression: operator expected at `abc'` — the evaluator's own
	// complaint and not this sentence. Ours answers `argument is not
	// positive: 0` for that word.
	LoopControlCountNamesTheNumber bool
	// LoopControlCountOutOfRange is the separate sentence one column writes
	// for a count that *is* a number and is not positive — `break 0`, `break
	// -1`. bash alone: `break: 0: loop count out of range`.
	//
	// **Its presence also says the script carries on**, and that is measured
	// rather than a convenience. The column with the second sentence is the
	// column that does not end there, and it is the same column in both
	// halves. Measured 2026-09-14 with `for i in 1 2; do break 0; echo tail;
	// done; echo after`:
	//
	//	dash, ash   break: Illegal number: 0             st 2, script ends
	//	ksh93       break: 0: label not implemented       st 1, script ends
	//	zsh         break: argument is not positive: 0    st 1, script ends
	//	bash        break: 0: loop count out of range     st 0, `after` runs
	//
	// bash's loop still ends — neither `tail` nor a second pass is printed —
	// and not only that loop: every loop the word can reach ends, at status
	// 1, whether the builtin was `break` or `continue`. An empty field means
	// the dialect words the two the same way and ends the script for both,
	// which is what the other four do (#2800).
	LoopControlCountOutOfRange string
	// LoopControlCountStatus is what the script ends at when the count was
	// refused. Zero means 2, which is dash's, bash's and BusyBox ash's
	// answer; ksh93 and zsh say 1. bash 3.2 says 128 and has no dialect of
	// its own here, so the panel's seventh answer is recorded and not held.
	//
	// Its own number rather than Semantics.FatalErrorStatusIsOne's, which is
	// measured and not a duplicate: bash answers Yes to that axis and
	// reports 2 here, so the general fatal status and this one are different
	// facts in the one column that could have told them apart.
	LoopControlCountStatus int

	// NumericOperandTooMany is what a word behind the count of `break`,
	// `continue`, `return`, `exit` or `shift` is refused with. One verb: the
	// builtin's name.
	//
	// The name is in the format rather than supplied by the location,
	// because the two columns that refuse lay the sentence out differently:
	// bash writes `bash: line 3: break: too many arguments` and zsh writes
	// `./s.sh:break:1: too many arguments`, where the name is already in the
	// location its own diagnostics carry. An empty field is a dialect that
	// never arrives — see Semantics.ExtraNumericOperand, which is what
	// decides whether anything is said at all.
	NumericOperandTooMany string

	// UnsetBadFunctionName is what `unset -f` says about an operand that
	// could not be a function name. One verb: the operand.
	UnsetBadFunctionName string

	// UnsetFunctionNotFound is what `unset -f` says about a name no function
	// has. One verb: the name. zsh words it about its table rather than
	// about the function, and puts the builtin in the location as it does
	// with every message.
	UnsetFunctionNotFound string

	// BadArraySubscript is what an assignment says about a subscript that
	// lands before the array's first element. Two verbs: the name, and the
	// subscript *as written* — bash names `a[x-2]`, not the `-1` it evaluated
	// to, where ksh93 and zsh name the array alone.
	BadArraySubscript string

	// SubscriptBeforeTheFirstElementRead is what a *read* says about the same
	// reach — `${a[-4]}` on three elements — in the two columns that say
	// anything. Two verbs: the name, and the subscript as it evaluated.
	//
	// A field of its own rather than BadArraySubscript read a second time,
	// because one of the two columns words the read and the write
	// differently: bash's store is `a[-4]: bad array subscript` and its read
	// is `a: bad array subscript`, the brackets gone. ksh93 writes `a:
	// subscript out of range` at both.
	//
	// Only a dialect whose Semantics.SubscriptBeforeTheFirstElementRead says
	// something has anything to put here.
	SubscriptBeforeTheFirstElementRead string

	// SubscriptBeforeTheFirstElementLength is what the *length* of that same
	// element says, in the one column that answers the two differently.
	//
	// One verb, and it is not the name: the subject is the subscript **as the
	// script wrote it**, brackets included — `[-4]: bad array subscript`
	// where the read one line up is `a: bad array subscript`. The same two
	// subjects EmptyAssociativeKeyLength and SubscriptBeforeTheFirstElementRead
	// take, in the same shell, for the neighboring pair.
	//
	// Only a dialect answering
	// Semantics.SubscriptBeforeTheFirstElementRefusesTheLength Yes reaches
	// it (#3591).
	SubscriptBeforeTheFirstElementLength string

	// EmptyAssociativeKeyRead is what a *read* of a keyed table says when the
	// key came out empty. One verb: the name, without the subscript — bash
	// writes `m: bad array subscript` here, where the same column's *store*
	// names the subscript as written and this one does not.
	//
	// Only a dialect answering Semantics.EmptyAssociativeKeyIsReportedWhenRead
	// has anything to put here.
	EmptyAssociativeKeyRead string

	// EmptyAssociativeKeyLength is what the *length* of the same element says
	// where the dialect refuses it outright. One verb, and it is neither of
	// the subjects the two neighbors above use: the subscript **as written,
	// with its brackets and without the name** — bash writes `[$w]: bad array
	// subscript`, where its own read of the same element names `m` alone and
	// its store names `m[""]`. The brackets are in the wording rather than in
	// the verb, so a dialect that words the subject differently can say so.
	//
	// Only a dialect answering Semantics.EmptyAssociativeKeyRefusesTheLength
	// has anything to put here.
	EmptyAssociativeKeyLength string

	// BadArrayLiteralSubscript is the same refusal reached through an array
	// literal, `a=([0]=p)`, which two of the three word differently from the
	// plain form. Three verbs: the name, the subscript as written, and the
	// value — bash names the element as it stands in the parentheses,
	// `[-1]=p`, and zsh names the subscript alone. Empty falls back to
	// BadArraySubscript, which is the honest answer for a dialect that has
	// not been measured to word the two apart.
	BadArrayLiteralSubscript string

	// ArrayLiteralThroughASubscript is what the refusing shell says about
	// `a[i]=(p q)`. Two verbs: the name, and the subscript *as written* —
	// `a[$i]`, not the 1 it evaluated to, which is measured rather than
	// assumed: bash quotes the text back in both builds. One sentence covers
	// every target, an array, a scalar, a declared table and an unset name
	// alike, because what it objects to is the list and not the name.
	//
	// Only a dialect answering SubscriptedArrayLiteralRefused has anything to
	// put here.
	ArrayLiteralThroughASubscript string

	// CannotConvertTableToArray is what a declaration says when `-a` names a
	// name already declared a **table**. Two verbs: the name, and the
	// builtin as it was invoked — bash writes `declare:`, `typeset:` and
	// `local:` for the same refusal, so the builtin is a verb rather than a
	// prefix this package adds.
	//
	// Only a dialect answering Semantics.TableUnderAnArrayDeclaration with
	// one of the two refusals has anything to put here.
	CannotConvertTableToArray string

	// CannotConvertArrayToTable is the same sentence for the other
	// direction, `-A` over a name holding an indexed array. Two verbs, the
	// same two — a field of its own because the shells that word one word
	// the other differently, and because a shell may refuse one direction
	// and convert the other, which ksh93 does.
	CannotConvertArrayToTable string

	// CannotConvertTableToArrayAtTheAssignment is the same refusal for a
	// declaration carrying an **array literal** of its own, and it is a field
	// of its own for one measured reason: it names no builtin. `typeset -A h;
	// h[k]=v; typeset -a h` is `typeset: h: cannot convert associative to
	// indexed array` in bash 5.3.15 and `typeset -a h=(x)` over the same
	// table is `h: cannot convert associative to indexed array` — one verb
	// rather than two, because the complaint comes from the assignment rather
	// than from the builtin. A shared field would have had to print an empty
	// builtin name into the two-verb form.
	//
	// Only a dialect answering Semantics.TableUnderAnArrayLiteralDeclaration
	// with a refusal has anything to put here.
	CannotConvertTableToArrayAtTheAssignment string

	// CannotConvertArrayToTableAtTheAssignment is the other direction of the
	// same one-verb sentence, for Semantics.ArrayUnderATableLiteralDeclaration.
	CannotConvertArrayToTableAtTheAssignment string

	// InvalidSubscriptInAssignment is what one shell says about `a[@]=Z` and
	// `a[*]=Z`, for a name of either kind. One verb, and it is the
	// **subscript** rather than the name: `@: invalid subscript in
	// assignment`, where the other refusing column names the name and the
	// subscript together as `x[@]: bad array subscript`.
	//
	// Only a dialect answering a WholeArraySubscriptAssign axis with
	// WholeArraySubscriptIsInvalidInAnAssignment has anything to put here.
	InvalidSubscriptInAssignment string

	// ArrayValueToNonArray is what the splicing shell says when the name a
	// subscripted literal writes through holds a plain string. One verb: the
	// name, without the subscript. An *unset* name is not this — it becomes
	// an array — so what it reports is a name already holding something that
	// is not one.
	ArrayValueToNonArray string

	// SliceOfAnAssociativeArray is the same refusal for a declared table,
	// which the splicing shell words differently: a subscript over a table
	// names a key rather than a position, so there is no span for the words
	// to replace. One verb: the name.
	SliceOfAnAssociativeArray string

	// IndexArrayIntoATable is what the one refusing column says about a
	// compound literal of **bare words** landing on a table: `cannot append
	// index array to associative array m`. One verb, the name, and the verb
	// is `append` even where the assignment was a plain `=` — that shell
	// reads the parentheses as an index array's value and the sentence is
	// about the two kinds rather than about the operator.
	//
	// Only a dialect answering
	// Semantics.BareElementsInATableLiteralEndTheScript has anything to put
	// here; the other two pair the words off and say nothing (#2611).
	IndexArrayIntoATable string

	// CompoundIsNotExportable is what the one dialect with a fourth kind says
	// about an export letter written over a compound variable, which has no
	// environment representation at all. Two verbs: %[1]s the name and %[2]s
	// the builtin the line was written with, which is `export` or `typeset`.
	//
	// Empty means the dialect does not refuse it, which is every dialect
	// without compound variables — there is no such value for the letter to
	// meet. See Runner.exportRefusesACompound for the measurement.
	CompoundIsNotExportable string

	// AppendToANumericSlice is what the shell that splices characters says
	// when `+=` is written at a subscript of a name carrying an arithmetic
	// attribute. It takes the name, which that shell's own sentence does not
	// use — the location carries it — so this is a field of its own rather
	// than one of the two above worded again. A number has no characters for
	// a span to name and so nothing for the value to join: where a plain `=`
	// at the same subscript quietly lands whole, this one is refused and ends
	// the script. Only a dialect answering ScalarSubscriptIsACharacter Yes has
	// anything to put here.
	AppendToANumericSlice string

	// UnsetBadSubscript wraps the sentence about an `unset` operand whose
	// subscript would not evaluate. One verb: that sentence, already worded by
	// ArithError. Empty leaves it to stand alone, which is what bash and zsh
	// do; ksh93 alone names the builtin in front of it, having worded the
	// identical failure in an expansion without one.
	UnsetBadSubscript string

	// TestIsSetBadSubscript wraps the sentence about a `test -v` or `[ -v ]`
	// operand whose subscript would not evaluate. Two verbs: that sentence,
	// and the builtin's name as it was invoked. Empty leaves the sentence to
	// stand alone, with no builtin in its location, which is what bash and
	// zsh write; ksh93 names the builtin in front of it — `test: 1/0: divide
	// by zero`, `[: 1/0: divide by zero` (#5590).
	TestIsSetBadSubscript string

	// UnsetSubscriptBeforeTheFirstElement is what `unset a[i]` says about a
	// subscript that lands before the array's first element. Two verbs: the
	// name, and the subscript *as written*.
	//
	// A field of its own rather than BadArraySubscript used twice, because
	// two of the three shells that reach the boundary word the `unset` route
	// differently from the assignment: one drops the array's name and keeps
	// the bare subscript, and both put the builtin's name in front. The third
	// says the same sentence by both routes, which is what makes a shared
	// field look adequate until it is measured.
	UnsetSubscriptBeforeTheFirstElement string

	// UnsetNotAnArray is what `unset a[@]` says when the name holds a value
	// that is not an array. One verb: the name.
	//
	// Only the shell that answers UnsetArraySpanRemovesTheElements has
	// anything to say here, and it is the same in both builds measured: the
	// spelling means "take every element away" and a scalar has none to take,
	// so it is refused rather than emptied. The shell that leaves one empty
	// element instead treats a scalar as the single element it is and empties
	// it without a word, so it words nothing.
	UnsetNotAnArray string

	// ExpansionFailureStatusFromCommandString is what a shell exits with when
	// an expansion failed *and the program came from an argument* — `-c` —
	// rather than from a file or standard input.
	//
	// bash alone, and only there: 127 given with `-c`, 1 from a file or from
	// standard input, for `set -u`, `${x?}` and a `@` transformation whose
	// letter does not exist alike. Measured over eight other ways it stops,
	// none of which differs by invocation. Zero leaves the dialect's
	// ordinary fatal status standing either way.
	//
	// It covers every failure that is **fatal**, and the line the shell
	// draws is about fatality rather than about a second number. Measured
	// 2026-09-26, `x=a` in front and `echo after` behind, each line its own
	// `-c` on bash 5.3.20: `${x@QQ}` ends the shell at 127 in either mode,
	// where `${(q)x}` and `${#+}` write the same sentence, reach `after`
	// with `$?` at 1 and exit 0 — and under `set -o posix`, where an
	// unperformable expansion is fatal for everybody, those two end the
	// shell at 127 too. So the earlier reading of this field — that an
	// unreadable word keeps the ordinary number — was reading a **non-fatal**
	// line's `$?`, and there is no second number to keep.
	//
	// A **bracketed** expression is the one shape that does keep it: `bash -c
	// 'set -o posix; echo ${a[1+]}'` is 1 where `${#+}` on the same line is
	// 127. See Runner.failedExpansion, which is where that is read.
	//
	// And it is the status of the shell that was *handed* the string, not
	// of every runner under it: the same failure inside `( … )` or inside a
	// command substitution leaves the ordinary fatal status, where the same
	// failure inside a function — the same shell, a deeper frame — keeps
	// this one. See Runner.fatalExpansionQuiet for the rows.
	ExpansionFailureStatusFromCommandString int

	// ParamErrorInABareAssignmentStatusAtAPrompt is the status `${x?word}`
	// leaves when it fails in an assignment that is a command of its own, in
	// an interactive shell. Zero leaves the ordinary status. zsh's is 5; see
	// Runner.paramErrorInABareAssignment for the rows and the controls. A loop
	// the failure leaves sets the ordinary status over it (see
	// Runner.leavingALoopOnAnError).
	//
	// It is also the number an `always` half's construct ends on where the
	// same failure left `$?` at 0 in a declaration or a `case` at a prompt —
	// see Runner.tryClause, where the rows are.
	ParamErrorInABareAssignmentStatusAtAPrompt int

	// CasePatternRefusalLeavesNought says that a pattern the shell will not
	// compile, standing as a `case` arm, leaves **nought** behind it — where
	// every other give-up on the same line leaves the dialect's ordinary
	// fatal status, and a condition leaves its own 2.
	//
	// The nought is what the **refusal writes**, and it survives wherever
	// nothing overwrites it. Two things overwrite it, and they are the two
	// outermost routes: a script file and standard input both end the shell
	// at the ordinary fatal status. `-c` does not, and neither does any
	// boundary that *copies* the shell — a `( … )` or a command
	// substitution hands its caller the nought on every route. A boundary
	// that **reports** rather than copies keeps the ordinary number, which
	// is why borrowed text is excluded: an `eval` around the same arm is 1
	// on both routes and inside a subshell alike, and a `.` is 126.
	//
	// A bool and not a number, because the number this records *is* nought
	// and a zero-valued int field cannot say so — which is the whole
	// difference between this and
	// Diagnostics.ExpansionFailureStatusFromCommandString beside it, where a
	// zero means the dialect has nothing to add.
	//
	// zsh alone. Measured 2026-09-27 on zsh 5.9.2
	// (aarch64-apple-darwin25.4.0) run `-f`, both streams discarded and `$?`
	// taken immediately — see Runner.refusedPatternStatus for the rows. The
	// two controls that make this the `case` arm's answer and not the
	// refusal's are a condition, which is 2 everywhere, and every other
	// pattern surface, which is 1 everywhere; and the control that makes it
	// the arm and not the verdict is that two different refusals — a plain
	// unterminated bracket and one a `[:name:]` left open — move together.
	//
	// The shell leaves in every case and nothing after the complaint runs,
	// so what this costs a caller is the status alone (#4765, #4803).
	CasePatternRefusalLeavesNought bool

	// SubstitutionParseFailureStatusFromCommandString is that same kind of
	// answer for a `$( … )` **body that will not parse**: what the shell
	// exits with when the program came from an argument rather than from a
	// file or from standard input.
	//
	// bash alone, and 127 there. It is a third number for one failure —
	// bash reports 2 for it from a file and from standard input, and 2 for a
	// plain syntax error under `-c` — so neither the refusal's own number
	// nor the route's can stand for it. Zero leaves whatever
	// Runner.substParseFailureStatus already answered.
	//
	// Measured 2026-09-26 under `env -i PATH=/usr/bin:/bin LC_ALL=C`, stdout
	// and stderr discarded, `$?` taken immediately, against
	// /opt/homebrew/bin/bash 5.3.20 (`not a Go executable` by `go version
	// -m`):
	//
	//	-c  echo $(echo hi; for)            127
	//	-c  v=$(echo hi; for)               127
	//	-c  echo one; echo $(echo hi; for)  127
	//	-c  ( echo $(for) )                 127
	//	-c  echo $(for) | cat               127
	//	-c  f() { echo $(for); }; f         127
	//	-c  eval "echo \$(for)"             127
	//	-c  . ./inc.sh, the same body in it 127
	//	-c  if — a plain syntax error         2
	//	-c  echo $(cat 10 — input ran out     2
	//	file    the same three lines          2
	//	stdin   the same three lines          2
	//
	// Four controls, each ruling out a different explanation. `if` under
	// `-c` is 2, so the 127 is not what a `-c` string that will not parse
	// costs — it is what *this* refusal costs on that route. The file and
	// stdin rows are 2, so it is not the refusal's own number either. The
	// `( … )` row is 127 where a *failed expansion* in the same place is 1,
	// so this is not
	// Diagnostics.ExpansionFailureStatusFromCommandString's rule wearing
	// another hat — the boundary that field turns on does not exist here.
	// And a body in a **here-document** is 1 on the same route, which is the
	// row that says this is the number the failure ends the script with
	// rather than the number it leaves behind wherever it is written; that
	// one is settled by
	// Semantics.SubstitutionParseFailureInAHeredocBodyEndsTheShell and is
	// unmoved.
	SubstitutionParseFailureStatusFromCommandString int

	// SubstitutionParseFailureStatusFromAnInteractiveCommandString is the
	// status a refusal raised while reading a substitution's **body** leaves
	// when the shell is interactive and its program is a `-c` string — in
	// place of SubstitutionParseFailureStatusFromCommandString above, and in
	// place of the syntax status for a body the input ran out inside. Zero
	// leaves both alone.
	//
	// bash alone, and 1 there. Measured 2026-10-06 against
	// /opt/homebrew/bin/bash 5.3.20, `env -i PATH=/usr/bin:/bin`, `--norc`:
	//
	//	                         -c     -i -c   -i script
	//	echo $(                  2      1       2
	//	echo $(case              2      1       2
	//	echo ${x:-$(             2      1       2
	//	echo <(  and  >(         2      1       2
	//	echo ${  and  ${|        2      1       2
	//	echo $(fi), then $?      127    1       2
	//	eval "echo \$(fi)"       127    1       2
	//	echo ${ fi; }            127    1       2
	//
	// and the controls that say the 1 is the *body's*: `echo $((`, `echo
	// ${x`, `echo "a`, `echo \``, and `echo $(echo 'a` — a quote that ran
	// out inside the body — are 2 under `-i -c` as everywhere else (#6267).
	SubstitutionParseFailureStatusFromAnInteractiveCommandString int

	// ParamErrorMessage is what `${x?word}` says. Two verbs: the parameter
	// and the word. The shape is unanimous — `x: word` — and only the
	// default word below is not.
	ParamErrorMessage string

	// ParamNullOrNotSet is the word `${x:?}` uses when none was given. That
	// form covers two cases at once and each shell says so differently:
	//
	//	bash         parameter null or not set
	//	dash         parameter not set or null
	//	BusyBox ash  parameter not set or null — dash's wording
	//	ksh93        parameter null  (only when it is there and empty)
	//	zsh          parameter not set
	//
	// Empty falls back to `parameter not set`, which is what plain `${x?}`
	// says in most of the panel and what zsh says for both forms.
	//
	// **`most of` is measured, and it used to be a four.** Re-measured
	// 2026-09-19 across all seven columns with `unset x`, `${x?}` and
	// `${x:?}` each in a subshell of its own: bash 5.3, bash-as-`sh`, dash,
	// BusyBox ash, ksh93 and zsh all say `parameter not set` for the plain
	// form, and **bash 3.2.57 does not** — it writes `parameter null or not
	// set` for `${x?}` as well, so that column uses one sentence where 5.3
	// uses two. It is a column rather than a dialect, which is why the
	// fallback still reads the way it does; a reader taking the old sentence
	// at its word would have gone looking for the difference in the dialect
	// vector, where it is not.
	ParamNullOrNotSet string

	// ParamNull is the word for a parameter that is *there and empty*, where
	// a shell tells that from one that is absent. ksh93 alone.
	ParamNull string

	// SelfName is what the shell calls itself in a diagnostic, whatever it was
	// invoked as.
	//
	// Three of the four name themselves by argv[0], verbatim and however long
	// it is, which is what an empty value here means and what `$0` reports on
	// the two routes that have no other name for it. Measured by handing each
	// shell an argv[0] of its own:
	//
	//	exec -a weirdname bash <<< 'if'
	//	weirdname: line 2: syntax error: unexpected end of file
	//
	//	exec -a weirdname zsh <<< 'if'
	//	zsh: parse error near `\n'
	//
	// So it is not a shortening of argv[0] — a symlink named `myzsh`, and a
	// symlink named `sh`, both still say `zsh`, and `exec -a` says so most
	// plainly. The name is fixed, and `$0` is unaffected: it still reports the
	// path the shell was invoked by, which is why this is a separate answer
	// rather than a different value for Runner.Name.
	//
	// It applies only where the shell names *itself*, which is the two routes
	// that have no file: `-c` and standard input. A script is named by its
	// own path — re-measured 2026-09-19 across all seven columns, every one
	// of them prints the script and not the shell — so
	// the script route keeps Runner.Name, which is the path. That is the same
	// three-way split `$0` is decided by rather than a second rule.
	SelfName string

	// LocationNamesTheCurrentFile puts the file a failing line was read from
	// where the shell's name would go: a sourced file while it runs, and the
	// file a function was defined in when the function is called after the
	// sourcing has finished — `./inc.sh: line 1: nosuch: command not found`
	// rather than `outer.sh: line 1: …`. The name is the operand as the
	// shell constructed it — `./inc.sh` as written, the joined path for a
	// PATH hit — never the resolved absolute path.
	//
	// bash and zsh, and in zsh only where the failing line was not read from
	// a function body, which is where LocationNamesTheFunction replaces the
	// name instead. A file sourced *from* a function is named here: the
	// innermost frame is the file's. dash and
	// ksh93 keep the script's own name in both cases while still counting
	// the sourced file's lines; while the sourced file runs each also labels
	// it in its own place — dash writes the path after the location,
	// `outer.sh: 3: ./inc.sh: …`, and ksh93 writes `.: line 3:` after a
	// location pinned where the `.` was — which the corpus records rather
	// than this field claiming it.
	LocationNamesTheCurrentFile bool

	// LocationNamesTheFunction puts the function a message came from where
	// the file's name would go, and counts the line within the function
	// rather than within the file. zsh alone.
	//
	// The count is the offset from the line the function was written on, so
	// a body on the same line as its `f() {` is offset zero — and zsh leaves
	// the number out entirely there rather than writing a nought.
	//
	// It applies to a line the function body *holds*, which is not the same
	// as every line run while the function is on the stack. A file the
	// function sourced is named by LocationNamesTheCurrentFile as if it had
	// been sourced at the top level, because the innermost frame is the
	// file's — so the two fields are read off the call stack rather than one
	// overriding the other wherever a function is anywhere below (#2037).
	LocationNamesTheFunction bool

	// LocationNamesTheEvalText puts EvalSourceName where the file's or the
	// function's name would go, for a line `eval` is running.
	//
	// zsh alone, and it is a third kind of place a line can be read from
	// rather than a wording over the other two. `eval` pushes no frame — it
	// runs its text in the caller's context, and `$0`, the call stack and
	// `return` all see straight through it — but that shell still gives the
	// text a location of its own, and it wins over both the file and the
	// function. Measured 2026-09-12 on zsh 5.9.2, `-f`, over a script file:
	//
	//	eval 'zznotacommand'                     (eval):1: command not found: …
	//	q() { eval 'zznotacommand' }; q          (eval):1: …
	//	eval 'eval "zznotacommand"'              (eval):1: …
	//	eval 'cd /nope'                          (eval):cd:1: no such file …
	//	eval 'echo ${zzz?boom}'                  (eval):1: zzz: boom
	//
	// The innermost text is what answers, the same way the file and the
	// function are read off the stack rather than off a flag (#2037).
	// Measured in the same run, and each row is a different innermost:
	//
	//	q() { zznotacommand }; eval 'q'          q:1: …        the function
	//	eval 'source ./inc'                      ./inc:1: …    the file
	//	q() { source ./inc }; eval 'q'           ./inc:1: …    likewise
	//
	// Only the name moves. The line is already counted from the top of the
	// evaluated text — `eval` on line 4 of a file, failing on the third line
	// of its own text, is `(eval):3` — and the builtin, when one is
	// speaking, still stands between the name and the line.
	LocationNamesTheEvalText bool

	// EvalTextAtAPromptSpeaksAsTheLine words a diagnostic from `eval`'s
	// text at a prompt as one from the line that was typed — the shell's
	// name, no line — where the eval is not inside a function, and locates
	// it as a script's eval text is, name and line, where it is.
	//
	// zsh's. Measured 2026-10-05 on zsh 5.9.2 (`zsh -f -i`) through a
	// pseudo-terminal:
	//
	//	eval "echo \$((1/0))"                 zsh: division by zero
	//	eval "echo )"                         zsh: parse error near `)'
	//	two-line eval, failing on line 2      zsh: division by zero
	//	h(){ eval "true⏎echo \$((1/0))"; }; h  (eval):2: division by zero
	//	m(){ eval "cd /nonexist"; }; m        (eval):cd:1: no such file …
	//	n(){ eval "echo )"; }; n              (eval):1: parse error near `)'
	//	eval "g(){ echo \$((1/0)); }; g"       g: division by zero
	//
	// and under `-c`, or in a file `.` read at the prompt, `(eval):1:` as
	// ever. This named the text `(eval)` at the prompt with no line, in a
	// function or not (#6075).
	EvalTextAtAPromptSpeaksAsTheLine bool

	// EvalTextAtAPromptKeepsItsLocation locates a diagnostic from `eval`'s
	// text at a prompt as the same text is located anywhere else — by its
	// own line — inside a function or not.
	//
	// ksh93's. Measured 2026-10-05 on ksh93u+ (`ksh -i`) through a
	// pseudo-terminal, f holding `(exit 3)` and `echo ${unset?boom}`:
	//
	//	eval "$(cat f)"                          ksh: eval: line 2: unset: boom
	//	eval "echo \${unset?boom}"               ksh: eval: line 1: unset: boom
	//	function e2 { eval "…"; }; e2            ksh: e2[1]: eval: line 1: …
	//
	// which is what `ksh -c` writes for each. A file `.` reads is located
	// that way at a prompt already, for being a file. This wrote `ksh:
	// eval: unset: boom`, no line (#6074).
	EvalTextAtAPromptKeepsItsLocation bool

	// EvalTextNamesNoLineWhenInteractive locates a diagnostic from `eval`'s
	// text by name alone in an interactive shell — the `eval:` (or the
	// speaking builtin's name) is kept and the line is not — wherever the
	// eval is: typed at the prompt, in a function, in a file `.` read, in a
	// substitution or a trap. A file `.` reads keeps its line there.
	//
	// BusyBox ash's. Measured 2026-10-15 in the pinned alpine image
	// (BusyBox v1.37.0), the same text both ways:
	//
	//	                                  sh -c / a file      sh -i, -i -c, -i file
	//	eval "true⏎nosuch_b"              eval: line 2: …     eval: nosuch_b: not found
	//	eval "true⏎cd /nonexist"          cd: line 4: …       cd: can't cd to …
	//	eval 'echo )'                     eval: line 2: …     eval: syntax error: …
	//	. ./s3.inc (nosuch_s3, line 1)    ./s3.inc: line 1:   ./s3.inc: line 1:
	//	eval "$(cat s3.inc)"              eval: line 3: …     eval: nosuch_s3: …
	//
	// So the noun is the shell being interactive and the text being
	// eval's: the same bytes as a file keep the line, and the same eval
	// without `-i` keeps it too. This wrote the line counted over the whole
	// session at a prompt (#6611).
	EvalTextNamesNoLineWhenInteractive bool

	// InteractiveSubshellNamesNoLine locates a diagnostic written in a
	// subshell of an interactive shell — `( )`, `$( )`, a pipeline's
	// commands, a job started with `&` — by name alone, where the shell
	// itself names its line.
	//
	// BusyBox ash's, and it shows on `-i FILE`, the one interactive route
	// that names lines at all. Measured 2026-10-15 on v1.37.0 in the pinned
	// image, one file under `-i` and without it:
	//
	//	                            sh FILE                  sh -i FILE
	//	nosuch_top                  FILE: line 2: …          FILE: line 2: …
	//	{ nosuch_br; }              FILE: line 4: …          FILE: line 4: …
	//	f(){ nosuch_fn; }; f        FILE: line 7: …          FILE: line 7: …
	//	x=$(nosuch_cs)              FILE: line 3: …          FILE: nosuch_cs: …
	//	(nosuch_sub), y=$(cd /nx)   FILE: line 5:, cd: line 6:  no line
	//	nosuch_p1 | cat, nosuch &   FILE: line 2:, line 5:   no line
	//	x=$(f)                      FILE: line 6: …          no line
	//	( . ./s.inc )               ./s.inc: line 3: …       ./s.inc: line 3: …
	//
	// so the noun is the subshell: the same command keeps its line in a brace
	// group or a function and loses it in a `( )`, and a file `.` reads keeps
	// its own line inside one, as it does at the prompt (#6695).
	InteractiveSubshellNamesNoLine bool

	// SetInvalidOptionName is a long `set -o` name this shell does not have.
	// Two verbs: the name, and the sign it was asked with — `-` or `+`.
	//
	//	bash   set: bogusname: invalid option name
	//	dash   set: Illegal option -o bogusname
	//	ksh93  set: bogusname: bad option(s)
	//	zsh    set: no such option: bogusname
	//
	// dash writes `-o` whichever way it was asked, so the operator is part
	// of the wording rather than a verb; BusyBox ash echoes the sign back —
	// `illegal option +o zzz` — and takes the second verb for it (#5723). zsh puts the builtin's name in the
	// location instead of in the sentence, which the location already does.
	// ksh93 follows it with the usage line it keeps in BuiltinUsage.
	SetInvalidOptionName string

	// SetImmovableOptionName is a long `set -o` name this shell *has* and
	// will not move. One verb: the name, as the script spelled it.
	//
	//	default   set: chaselinks: not implemented
	//	zsh       set: can't change option: chaselinks
	//
	// Not the same answer as SetInvalidOptionName, and the difference is the
	// one a script can act on: the first is a shell that is missing
	// something and the second is a typo. The default is this
	// implementation's own words rather than a shell's, because the shells
	// that reach it are answering about a name they have and we do not do —
	// there is no borrowed sentence for that.
	//
	// Only a dialect with an option table of its own (SetOptionTable) can
	// reach the *spoken* form of this: without one, a name outside the
	// substrate's table is an invalid name instead. zsh says it about the
	// five options that are about being interactive — `interactive`,
	// `monitor`, `shinstdin`, `singlecommand` and `zle` — measured in a
	// non-interactive `-c` run, and about nothing else in the other 180.
	//
	// Its status and whether it ends the script are SetInvalidOptionNameStatus
	// and Semantics.BadSetOptionNameFatal, the same two the invalid name
	// uses: measured, zsh answers `set -o onecmd` and `set -o zzznosuch`
	// with the same 1 and stops the script at both. The *name* pair and not
	// the letter one, because this is a name — the letter half of the same
	// refusal is ImmovableOptionLetters, which reads the letter pair.
	SetImmovableOptionName string

	// HistoryEventNotFound is what this shell says about a `!` reference the
	// history list does not hold — the error a person meets when a `!string`
	// has a typo in it, and the one that stops the line running.
	//
	// Two spellings are supplied because the panel does not agree on the
	// shape, measured 2026-09-15 through a pseudo-terminal with a two-row
	// prompt: `%[1]s` is the reference as written (`!nosuch`) and `%[2]s` is
	// the same without the event character (`nosuch`). bash and ksh93 put the
	// first at the front — `!nosuch: event not found` — and zsh puts the
	// second at the *end* — `event not found: nosuch`. A single argument
	// would have made one of the two a different sentence rather than a
	// different format.
	HistoryEventNotFound string

	// HistorySubstitutionFailed is a `^old^new^` or `:s/old/new/` whose left
	// side is not in the event it was applied to. Measured the same day:
	// `bash: :s^hello^goodbye^: substitution failed`, `zsh: substitution
	// failed`, `ksh: ^hello^goodbye^: substitution failed` — so one column
	// names nothing at all and the wording has to be able to ignore what it
	// is given.
	HistorySubstitutionFailed string

	// HistoryModifierFailed is a counted `:t` asking for more components than
	// the text has. One verb: the modifier's letter.
	//
	// Measured 2026-09-30 on zsh 5.9.2, `!!:1:t9` over a relative path:
	// `zsh: modifier failed: t`. Only the dialect with counted modifiers can
	// reach it — see Semantics.HistoryHeadAndTailTakeACount.
	HistoryModifierFailed string

	// HistoryBadModifier is a `:` in a history reference followed by
	// something that is not a modifier — `bash: |: unrecognized history
	// modifier`.
	HistoryBadModifier string

	// HistoryBadWordSpecifier is a word designator naming a word the event
	// does not have — `!!:9` after a two-word command — and `%[1]s` is the
	// designator as written. Measured 2026-09-16: bash from a script and
	// ksh93 at a prompt both say `:9: bad word specifier`, and zsh at a
	// prompt says `no such word in event` and names nothing.
	HistoryBadWordSpecifier string

	// HistoryNoPreviousSubstitution is a `:&`, or a substitution with an
	// empty left side, before anything has been substituted, and `%[1]s` is
	// the modifier as written. Measured 2026-09-16: bash from a script and
	// ksh93 at a prompt say `:g&: no previous substitution`, and zsh at a
	// prompt says `no previous substitution`.
	HistoryNoPreviousSubstitution string

	// ImmovableOptionLetters are, per builtin, the option letters this shell
	// *has* and will not move — the letter half of SetImmovableOptionName,
	// and a third answer beside "does not have it" and "has not built it".
	//
	// One dialect fills it in, with the same letter its `set -o` table
	// refuses under a name: measured, `set -t` there is `can't change
	// option: -t` at 1 and fatally, which is the wording, status and
	// fatality `set -o singlecommand` gets — and the letter is echoed back
	// rather than the name it abbreviates, which is why this is a table of
	// letters rather than a lookup through the name.
	//
	// Read before UnimplementedOptionLetters, because the two say different
	// things and only one of them can be true of a letter: "we have not built
	// it" is this implementation's confession, and this field is the shell's
	// own refusal. A letter in both would be the paired-table failure #1709
	// was.
	ImmovableOptionLetters map[string]string

	// SetInvalidOptionLetter is an option letter this shell does not have.
	// Two verbs: the letter as the script spelled it, sign and all, and the
	// letter on its own.
	//
	//	bash   set: -q: invalid option
	//	dash   set: Illegal option -q
	//	ksh93  set: -q: unknown option
	//	zsh    set: bad option: -q
	//
	// Two verbs rather than one because the sign splits the panel: `set +q`
	// is echoed back as `+q` by bash and ksh93 and as `-q` by dash and zsh,
	// which those two say by writing the `-` into the wording and taking the
	// bare letter. Measured 2026-09-05 on `-q`, `-j`, `-z` and `-A`, the
	// letters all six of bash 5.3, bash 3.2, bash-as-`sh`, dash, ksh93 and
	// zsh refuse — and BusyBox ash, the seventh, refuses them too and echoes
	// the sign it was asked with. zsh's `set:` comes from the location, as
	// everywhere else.
	//
	// Four letters, which is worth naming because a measurement of letters
	// alone is what let the *status* stay one field for both spellings until
	// #2629: nothing in it put a letter beside a name in the same shell.
	//
	// A letter the dialect *has* and this shell has not implemented is a
	// different answer and belongs in UnimplementedOptionLetters under
	// "set", not here.
	SetInvalidOptionLetter string

	// SetInvalidOptionNameUsage repeats BuiltinUsage["set"] under a refused
	// `set -o` name, as well as under a refused letter.
	//
	// ksh93 alone. bash prints its `set` usage line after a bad *letter* —
	// which is what it does after any builtin's bad letter — and not after a
	// bad option name, whose complaint is a sentence of its own. dash and
	// zsh print no usage line for either. So the letter always gets one
	// where the dialect has one, and this says whether the name does too.
	SetInvalidOptionNameUsage bool

	// SetInvalidOptionNameStatus is what a refused `set -o` **name**
	// reports. Zero means 2, which is bash, dash and ksh93; zsh and
	// BusyBox ash answer 1.
	//
	// SetInvalidOptionLetterStatus is the same question about a refused
	// option **letter**, and the two are separate fields because two of the
	// seven columns answer them differently. Measured 2026-09-13 with
	// `set -o zzznosuch` against `set -Z`, a name and a letter no panel
	// member has:
	//
	//	bash 5.3      2   2
	//	bash-as-sh    2   2
	//	bash 3.2      1   2
	//	dash          2   2
	//	ksh93         2   2
	//	zsh           1   1
	//	BusyBox ash   1   2
	//
	// This was one field until #2629, on the reading recorded here that "the
	// panel answers them identically, measured 2026-09-05 on `-q`, `-j`,
	// `-z` and `-A`". That measurement was of **letters only** — all four of
	// those words are letters — so it never compared a letter against a
	// name in the same shell, and two columns had been disagreeing the whole
	// time. bash 3.2 is the one the ash work did not expect: it is not a
	// BusyBox quirk but a bash that predates the change, and it splits the
	// status without splitting the fatality, which is what makes the status
	// and Semantics.BadSetOptionLetterFatal two questions rather than one.
	//
	// Every preset answers both explicitly, including the five columns where
	// the two agree. A zero there would be the sameness assumed again; a
	// written 2 is the sameness measured.
	//
	// The invocation takes the same two answers, since `sh -o zzznosuch` and
	// `sh -Z` are the same two refusals arriving by the other route. Not
	// quite unanimously: BusyBox ash writes the complaint for a refused
	// *name* at an invocation and then exits **0** — see the corpus row
	// `invoke/a-long-option-name-that-is-not-one`, and #2639, which is where
	// that third answer will go if it earns a field.
	SetInvalidOptionNameStatus int

	// SetInvalidOptionLetterStatus is what a refused `set` option **letter**
	// reports. Zero means 2, which is every column but zsh; see
	// SetInvalidOptionNameStatus for the measurement and for why the letter
	// and the name are two fields.
	SetInvalidOptionLetterStatus int

	// MonitorDenied is `set -m` asked for by a shell the dialect says needs
	// a terminal for it (Semantics.MonitorNeedsATerminal), in the dialect's
	// words. One verb: the spelling the script used, `-m` or `monitor`,
	// which is the piece zsh echoes back.
	//
	//	dash   set: can't access tty; job control turned off
	//	zsh    set: can't change option: -m
	//
	// zsh's `set:` comes from the location, as everywhere else.
	MonitorDenied string

	// MonitorDeniedStatus is what that reports. Zero — dash's answer — means
	// the denial is a remark rather than a failure: the option is left off
	// and `set` still reports success. zsh answers 1, and fatally, the same
	// way it treats any other `set` refusal.
	MonitorDeniedStatus int

	// UnknownConditionOption is `[[ -o name ]]` given a name this shell does
	// not have, in the dialect's words, for the one dialect that says
	// anything (Semantics.UnknownConditionOptionIsAStatus). One verb: the
	// name exactly as the script wrote it, before any of the namespace's own
	// folding — measured, zsh echoes `Err_Exit` back with its capitals and
	// its underscore.
	//
	//	zsh    no such option: zzz
	//
	// zsh's location prefix comes from the location, as everywhere else.
	UnknownConditionOption string

	// UnknownConditionOptionStatus is what `[[ ]]` reports when that
	// happened and nothing later in the condition overrode it. zsh answers
	// 3, which is neither of the two a condition otherwise gives — that is
	// the whole of how the third value is visible from outside.
	UnknownConditionOptionStatus int

	// SecondReadingBadSubstitution is a word the parse accepted under one
	// reading of [syntax.Dialect.QuoteProtectsTheClosingBrace] and the run
	// divides under the other, where the `${` no longer closes. One verb: the
	// word as it was written, enclosing quotes and all.
	//
	// It is a **run-time** failure belonging to the word rather than a syntax
	// error belonging to the line — the words beside it on the same line
	// expand normally — and the one column that reaches it words it against
	// the **brace**, not against the quote the word opened with. Measured
	// 2026-09-18 on bash 5.3.20 invoked as `sh`:
	//
	//	v=V; f(){ printf '[%s]' "${v-'a}"; echo; }; set +o posix; f
	//	  bad substitution: no closing `}' in "${v-'a}"     status 1
	//
	// The same shell words the *parse-time* case against the quote, which is
	// what makes these two questions and not one: the same text read under
	// the protecting reading alone is `unexpected EOF while looking for
	// matching `"'` at 2, while it is reading the file. A re-read runs on a
	// word the parse already accepted, so there is no unmatched quote in it
	// — the quote that closed the word is part of the text
	// syntax.ParamExpr.RawTail holds.
	//
	// Empty leaves the lexer's own sentence, which is what every dialect
	// whose POSIX mode does not move the brace scan gets, and they are all
	// of them but one (#2969).
	SecondReadingBadSubstitution string

	// BraceOutputBadSubstitution is a word that brace expansion produced and
	// the rest of word expansion could not read — see
	// [Semantics.BraceOutputRereadAsText], the axis that makes a produced word
	// shell text in the first place. Two verbs: the character the unread tail
	// opened with, and the tail itself.
	//
	// The **tail** and not the whole word, which is what says this sentence is
	// about the text that would not read rather than about the word it was
	// found in. Measured 2026-09-22 on bash 5.3.20, script files under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C`:
	//
	//	printf '[%s]' x{Z..a}y      bad substitution: no closing "`" in `y
	//	printf '[%s]' ab{Z..a}cd    bad substitution: no closing "`" in `cd
	//
	// The backtick is one a character range counted, and the text behind it is
	// the word's own. It is a **run-time** failure belonging to the word: the
	// line is abandoned at status 1 and the next one runs, which is
	// [Semantics.FailedExpansionAbandonsTheLine] and not a syntax error.
	//
	// Empty leaves the lexer's own sentence, which is what every dialect that
	// does not re-read its brace output gets — and they cannot reach this at
	// all, since a word substituted back as spans carries no text to fail on.
	BraceOutputBadSubstitution string

	// FunctionNameIsASpecialBuiltin is a definition whose name is one of the
	// special builtins, in the state where the dialect refuses one — see
	// [Semantics.SpecialBuiltinNameIsNotAFunctionName]. One verb: the name.
	//
	// Measured 2026-09-18 on bash 5.3.20 under `set -o posix` and on the same
	// binary invoked as `sh`: ``export': is a special builtin``, quoted the
	// way that shell quotes a reserved word, at status 2 and with the rest of
	// the script unread.
	FunctionNameIsASpecialBuiltin string

	// UnknownCondition is `[[ … ]]` given a known conditional operator with
	// the wrong number of operands, in the dialect whose grammar accepts
	// that and refuses it when it runs — see
	// syntax.Dialect.ConditionIsResolvedWhenItRuns. One verb: the
	// operator, which is what the refusal names and is not the surplus word.
	//
	// zsh 5.9.2 alone, measured 2026-09-14: `unknown condition: -n` for
	// `[[ -n ]]`, for `[[ -n x y ]]` and for `[[ -n x -z "" ]]` alike. Empty
	// everywhere else, and empty in the base, because no other column
	// accepts the construct far enough to say anything about it (#965).
	UnknownCondition string
	// UnknownConditionStatus is what the shell ends at when that refusal
	// happens. Zero means 2, which is what the one dialect that reaches it
	// answers — and it is not that shell's generic fatal status, which is 1.
	UnknownConditionStatus int

	// EmptyRegexOperand is `[[ x =~ "" ]]` in a dialect that refuses one —
	// see [Semantics.EmptyRegexOperandIsAnError], which says whether. No
	// verbs: the operand is empty by definition, so there is nothing to
	// name, and the two columns that refuse it write the emptiness into the
	// sentence instead.
	//
	// Measured 2026-09-18, script files under `env -i PATH=/usr/bin:/bin
	// LC_ALL=C`: bash 5.3.20 writes ``[[: invalid regular expression `':
	// empty (sub)expression`` and zsh 5.9.2 writes `failed to compile regex:
	// empty (sub)expression`. The first names the construct and quotes the
	// operand back; the second names neither and says what its engine said.
	//
	// Empty leaves the substrate's own sentence, which is what the two
	// columns that accept the operand never reach.
	EmptyRegexOperand string
	// EmptyRegexOperandStatus is what the condition answers when that
	// refusal is written, and the panel splits on it: 2 in bash, where the
	// condition **failed**, and 1 in zsh, where it is a match that did not
	// happen. Zero means 2, which is the value the construct's ordinary
	// failure leaves (#3279).
	EmptyRegexOperandStatus int

	// InvalidRegex is the refusal of a `=~` pattern that will not compile,
	// in a dialect that words it its own way. Two verbs: the pattern as the
	// script wrote it, and the reason, which is POSIX regcomp's own
	// vocabulary — `brackets ([ ]) not balanced`, `parentheses not
	// balanced` — and so the same words in every column that writes one.
	//
	// Measured 2026-10-03 with `p='['; [[ 'a[' =~ $p ]]`:
	//
	//	bash 5.3.20  [[: invalid regular expression `[': brackets ([ ]) not balanced   2
	//	zsh 5.9.2    failed to compile regex: brackets ([ ]) not balanced              1
	//	ksh93u+      nothing at all                                                   1
	//
	// Empty leaves the substrate's own sentence and status, unless
	// InvalidRegexSaysNothing is set.
	InvalidRegex string
	// InvalidRegexStatus is what the condition answers under that refusal.
	// Zero means 2.
	InvalidRegexStatus int
	// InvalidRegexSaysNothing makes the refusal silent: the pattern is a
	// match that did not happen, at InvalidRegexStatus, with nothing written.
	// ksh93's answer for every malformed pattern measured — `[`, `(`,
	// `a{1`, a trailing backslash, `a{2,1}`, `[[:foo:]]`, `*a`, `+`.
	InvalidRegexSaysNothing bool

	// CompletionConditionOutsideCompletion is `[[ -prefix … ]]` or
	// `[[ -suffix … ]]` reached anywhere but a completion function, for the
	// one dialect whose grammar has them (syntax.Dialect.CompletionConditions).
	// No verbs: the sentence names neither the operator nor the operand.
	//
	//	zsh    condition can only be used in completion function
	//
	// zsh's location prefix comes from the location, as everywhere else, and
	// the refusal is **fatal** — measured 2026-09-12 over a script file, the
	// line after it does not run and the status is 1.
	CompletionConditionOutsideCompletion string

	// KilledCommandNotice is what a shell says when a signal ended a
	// command. Three verbs: the process id, the words for the signal, and
	// the command written back out.
	//
	// All three are used by one dialect and none by all of them, which is
	// the whole shape of this message:
	//
	//	bash   <shell>: line 2: 52505 Killed: 9                  /bin/sh -c 'kill -KILL $$'
	//	ksh93  <shell>: line 2: 52517: Killed
	//	dash   Killed: 9
	//
	// bash pads the words to a fixed twenty-seven columns and writes the
	// command straight after them — the padding is a constant and not the
	// width of the widest signal, which is why the same column appears on a
	// machine whose words are much shorter. dash prints the words alone,
	// which is what KilledCommandNoticeUnprefixed is for.
	KilledCommandNotice string

	// KilledCommandNoticeBareForTerminate replaces the notice when the
	// signal was SIGTERM, and is written with no location and no process id
	// — the words and the command alone. Two verbs: the words, the command.
	//
	// bash 5.3 alone, and for that one signal alone out of the nine this was
	// measured over. bash 3.2 writes the full prefix there, and no other
	// shell in the panel treats SIGTERM apart, so this looks like a
	// regression rather than a decision. Reproduced because the dialect is
	// bash 5.3; empty leaves the ordinary notice standing, which is what
	// every other dialect wants.
	KilledCommandNoticeBareForTerminate string

	// KilledCommandNoticeForATrappedSignal replaces the notice for a command
	// killed by a signal the shell itself has a trap for — a handler or an
	// ignore — and is written with no location and no process id. Two verbs:
	// the words, the command.
	//
	// bash 5.3 alone. Measured 2026-11-01, `trap 'echo T' USR1; /bin/sh -c
	// 'kill -USR1 $$'` writes `User defined signal 1: 30  /bin/sh -c …`, bare,
	// where the same line with USR2 trapped instead writes the located notice
	// with the process id; an ignored USR1, over a child that resets the
	// signal and dies of it, is bare too. bash 3.2 writes the words alone
	// there, and the other columns write what they always write. Empty leaves
	// the ordinary notice standing.
	KilledCommandNoticeForATrappedSignal string

	// KilledPipelineJobRow is a row under the first of the job listing one
	// dialect writes, in place of the notice, when the last element of a
	// pipeline of several is itself the program a signal ended and the shell
	// has no trap for it. Three verbs: the element's process id, its state —
	// `Done`, `Exit 1`, or the words for the signal that ended it — and the
	// element written back out. The first row is KilledCommandNotice, with
	// the first element's state in place of the signal's words.
	// KilledPipelineJobRowUnchanged is the row for an element whose state is
	// the first element's, which is left blank: two verbs, the process id
	// and the element.
	//
	// bash 5.3 alone. Measured 2026-12-25 under `-c` on GNU bash 5.3.20, the
	// shell leading its own process group, K being `/bin/sh -c 'kill -USR1
	// $$'`:
	//
	//	: | : | K   bash: line 1: 81 Done                       :
	//	                 82                          | :
	//	                 83 User defined signal 1: 30  | K
	//
	// The listing is written once every element has been reaped, so an
	// earlier element is never `Running` in it. bash 3.2 writes the same
	// rows with a 24-column state field; dash writes the words alone, ksh93
	// its own notice and zsh nothing, as they do for a lone program. Empty
	// leaves the notice for the program alone standing (#7575).
	KilledPipelineJobRow          string
	KilledPipelineJobRowUnchanged string

	// KilledNoticeUnderLastpipeWaitsForTheNextRead holds the notice for a
	// program a signal killed inside the last element of a pipeline the shell
	// runs itself under `shopt -s lastpipe`, until the shell next reads a
	// line of its program: written before that line runs, located at the
	// line after the pipeline's, and under `-c` not at all where nothing
	// follows. bash 5.3 alone; measured 2026-12-25 on GNU bash 5.3.20, K
	// being `/bin/sh -c 'kill -USR1 $$'`:
	//
	//	shopt -s lastpipe; : | K; echo out=$?    out=158, nothing else
	//	shopt -s lastpipe; : | K⏎echo next       bash: line 2: N User defined
	//	                                         signal 1: 30  K, then next
	//
	// where every other row of lastpipenotice.go is too. False writes the
	// notice as the program ends (#7617).
	KilledNoticeUnderLastpipeWaitsForTheNextRead bool

	// KilledJobNoticeWaitsForTheNextRead reports a background job a signal
	// ended, where no `wait` or `jobs` has reported it, when the shell next
	// reads a line of its program: written before that line runs, located at
	// the line after the last one the shell ran, and under `-c` not at all
	// where nothing follows. A backgrounded pipeline its last element's death
	// ended gets its listing there instead. No monitor, and no prompt. bash
	// 5.3 alone: bash 3.2 writes the notice as the shell learns of the death,
	// and dash, ksh93 and zsh write nothing. Measured 2026-12-25 on GNU bash
	// 5.3.20, K being `/bin/sh -c 'kill -USR1 $$'`:
	//
	//	K & /bin/sleep 0.3; echo a⏎echo b    a, bash: line 2: N User defined
	//	                                     signal 1: 30  K, then b
	//	K & /bin/sleep 0.3; echo a           a, and nothing else
	//
	// See jobreadnotice.go for the rest (#7645). False writes nothing unless
	// a `wait` or `jobs` reports the job.
	KilledJobNoticeWaitsForTheNextRead bool

	// KilledNoticeIsLocatedAtTheEnclosingMark locates a notice written once
	// a foreground program or pipeline has ended, the program's or the job
	// listing's, at a line that the construct around the command decides
	// rather than at the command's own line. A complete command read at the
	// top of a script, a sourced file or an `eval`'s text sets it to the line
	// that command ends on. A function call sets the line its body opens on,
	// a `for … in`, a `select` and a `case` set their own first line, and a
	// `( … )` sets the line of its `)` for what its copy reports — the
	// program it would have exec'd is its own death, at the parent's line.
	// Every other construct leaves it as it was, and
	// each one that sets it puts it back as it ends. bash alone; the others
	// write no line in the notice. Measured 2026-12-25 under `-c`, from a
	// script file and on standard input alike, on GNU bash 5.3.20, K being
	// `/bin/sh -c 'kill -USR1 $$'`, with the numbers being the line each row
	// writes:
	//
	//	f() {⏎:⏎K⏎}⏎echo⏎f                    1, the line `f() {` opens on
	//	h()⏎{⏎:; K⏎}⏎h                        2, the line of `{`
	//	f() {⏎:⏎if :; then⏎K⏎fi⏎}⏎f           1: an `if` sets nothing
	//	f() {⏎for i in 1; do⏎K⏎done⏎K⏎}⏎f    2, then 1 once the loop is over
	//	f() {⏎:⏎(⏎K⏎:⏎)⏎}⏎f                   6, the line of `)`
	//	:⏎if :; then⏎:⏎K⏎fi                  5, the line of `fi`
	//	K &&⏎:                               2
	//
	// See noticeline.go for the rest (#7619). False locates the notice at the
	// command's own line.
	KilledNoticeIsLocatedAtTheEnclosingMark bool

	// KilledCommandNoticeUnprefixed writes that notice with no location in
	// front of it. dash alone, and unlike every other message it prints:
	// this one carries neither the shell's name nor the line.
	KilledCommandNoticeUnprefixed bool

	// SignalDescriptions are this shell's own words for a signal, for the
	// ones it does not take from the machine.
	//
	// ksh93 alone. It says `Memory fault` where the host says `Segmentation
	// fault`, `Abort` where the host says `Abort trap`, and carries no
	// number after either — its table travels with the shell rather than
	// with the platform, so it is written here rather than read from the
	// host. A signal missing from it falls back to the host's words, which
	// is what the other two use for every signal.
	SignalDescriptions map[syscall.Signal]string

	// BackquotedSubstitutionRestartsLines counts a backquoted substitution's
	// body from line one rather than from where it was written.
	//
	// dash and BusyBox ash, and only for backticks — their `$( … )` is
	// numbered from the file like everyone else's, so this is not a shell
	// that fails to track the offset but one that keeps two different
	// answers for the two spellings of one construct:
	//
	//	                          bash  dash  ksh93  zsh  ash
	//	x=$(nosuchcmd) on line 4     4     4      4    4    4
	//	x=`nosuchcmd`  on line 4     4     1      4    4    1
	//
	// The ash column was measured 2026-09-18 on BusyBox 1.37.0 in the pinned
	// image and the field had been left false for it, which is the shape
	// docs/spec/semantics.md's own four-shell warning is about — the
	// measurement was written for the shells on one machine's PATH and the
	// sixth column inherited a default (#2471).
	//
	// **It governs the refusal as well as the run**, which it did not:
	// `` x=`if; then :; fi` `` on line 4 is placed at line 1 in both columns
	// that restart, and the shifted failure reached the *sentence* while the
	// prefix in front of it still came from the runner's location. So a
	// dialect whose wording writes the line inside the message — `syntax
	// error at line N:` — contradicted its own prefix. See
	// Runner.substFailureAtItsLine, which is the one place that decides it.
	//
	// Here rather than in Semantics because it is a question about where a
	// message says something happened, which is what Location and
	// RedirectFailureLine already are — and because a shell that refused to
	// answer it would have to refuse to report the line at all.
	BackquotedSubstitutionRestartsLines bool

	// SubstitutionBodySkipsTheCommandsContinuations numbers a substitution's
	// body without the line continuations its command was written with
	// before the opener, so the body's `$LINENO` and every location in it is
	// one line earlier for each. The count is back in step once the command
	// is over. Measured 2026-12-01 from script files, `echo L=$LINENO >&2` on
	// physical line 4 of each:
	//
	//	:⏎echo a \⏎$(⏎…⏎) >/dev/null          zsh 5.9.2 -f, ksh93u+: L=3
	//	                                       dash, BusyBox ash: L=4
	//	:⏎echo a \⏎b \⏎$(⏎…                   zsh, ksh93: L=3; dash, ash: L=5
	//	a backquoted body in place of $(       zsh, ksh93: L=3
	//	:⏎echo a\⏎$(⏎… (inside one word)       zsh, ksh93: L=3
	//
	// bash numbers the body from where its reader was and has an answer of
	// its own on every row — see SubstitutionBodyIsNumberedFromWhereTheShellWasReading
	// (#7105).
	SubstitutionBodySkipsTheCommandsContinuations bool

	// SubstitutionBodyCountsAnAssignmentsContinuations keeps, among those, a
	// continuation that stands inside the value of a prefix assignment:
	// `:⏎x=\⏎$(⏎…⏎) :` is `L=4` in ksh93u+ and `L=3` in zsh 5.9.2, where
	// `x=1 \⏎y=$(…` and `typeset x=\⏎$(…` are `L=3` in both (#7105).
	SubstitutionBodyCountsAnAssignmentsContinuations bool

	// BackquotedBodyIsNumberedFromTheLineAbove numbers a backquoted
	// substitution's body with its first line at the line *above* the one
	// it opens on — never below 0 — and its later lines counting up from
	// there. BusyBox ash, and only for backticks.
	//
	// Measured 2026-10-16 in the pinned
	// alpine@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b
	// (BusyBox v1.37.0), a failure inside the body (#6716):
	//
	//	script file                                       BusyBox
	//	x=`nosuch` on line 1                              line 0
	//	x=`nosuch` on line 4                              line 3
	//	x=`:⏎nosuch` opening on line 3                    line 3
	//	x=`:⏎:⏎nosuch` opening on line 5                  line 6
	//	echo `nosuch` on line 9                           line 8
	//	x=$(:⏎nosuch) opening on line 3 (control)         line 4
	//	x=`echo $LINENO` on line 3                        2
	//
	// and under `-c`, which counts its lines from 0, the same rule on that
	// count: `x=`cd /nx`` on the string's first line is `line 0`, on its
	// fourth `line 2`, and `x=`:⏎cd /nx`` on its first `line 1`.
	//
	// This used to be read as BackquotedSubstitutionRestartsLines, dash's
	// answer, from rows that all had the substitution on line 2 — where the
	// line above it and a restart at 1 are the same number.
	BackquotedBodyIsNumberedFromTheLineAbove bool

	// CommandIsLocatedWhereItsFirstWordEnds names a command at the line its
	// first word ends on rather than at the line it begins on, so a first word
	// that spans lines — a multi-line substitution, a multi-line quoted string,
	// a backslash-newline — moves everything the command reports down with it.
	//
	// bash and dash. zsh and ksh93 name the line the command began on.
	// Measured 2026-09-23 over five shapes; the table and the two controls are
	// on Runner.commandLine.
	//
	// What reads it is every located message a command produces — a failed
	// redirection, `command not found`, an ERR trap's `$LINENO` — and the
	// anchor a substitution body is numbered from, which is
	// SubstitutionBodyIsNumberedFromWhereTheShellWasReading.
	//
	// Here rather than in Semantics because it is a question about where a
	// message says something happened, like Location and RedirectFailureLine.
	CommandIsLocatedWhereItsFirstWordEnds bool

	// HiddenSubstitutionIsRefusedBelowItsLine places the refusal from a
	// substitution the line's own read never saw one line below the command
	// that held it, rather than on it.
	//
	// The body is reached only when the word expands, by which time the shell
	// has finished the line and moved on, so the number it writes is where it
	// then is. bash alone, and only reachable there — it is the one column
	// that both reads a body with its line and lets a `'` in a double-quoted
	// operand hide one from that read. See
	// syntax.Dialect.AQuotedOperandHidesASubstitutionFromItsLine.
	//
	// Measured 2026-09-23 against bash 5.3.15 in the pinned debian:sid-slim,
	// from script files under `env -i PATH=/usr/bin:/bin LC_ALL=C` with
	// `a=4` on line one and `echo "${a+'$('}"` somewhere below it. Nine
	// shapes: on its own line, with five lines after it, as the last line of
	// the file — where the answer is one *past* the end — twice on one line,
	// and inside an `if`, a `for`, a `case` and a function body, where the
	// answer is the line below the command and not below the construct that
	// encloses it.
	//
	// The ninth is the discriminating one and is why this is the command's
	// line rather than the span's: with the command written `echo \` on one
	// line and the operand on the next, the refusal is named at the operand's
	// own line — one below the `echo`, which is where
	// CommandIsLocatedWhereItsFirstWordEnds already puts the command.
	HiddenSubstitutionIsRefusedBelowItsLine bool

	// SubstitutionBodyIsNumberedFromWhereTheShellWasReading numbers a substitution body's
	// commands from the line the construct's closing delimiter is on rather
	// than from the lines its text is written on: the body's first command is
	// that line, and the body's later lines count up from there.
	//
	// bash alone, both spellings that have a closer of their own — `$( … )`
	// and `${ … ;}`. Measured 2026-09-23, nine shapes, against bash 5.3.15 in
	// the pinned debian:sid-slim and bash 5.3.20 on macOS, which agree. The
	// table and the two controls are on Runner.substRunBase.
	//
	// The number shows in `$LINENO` and in a runtime diagnostic alike,
	// because both are read off the offset the body's runner is given. It is
	// *not* where a body that will not parse is reported: that is the line
	// the text is on in every column, bash included, which is why
	// Runner.readSubstBody carries two offsets and not one.
	//
	// **This replaces a reading that was measured wrong**, recorded as "the
	// body starts at its opener's line" over five shapes that all had the
	// first command directly under the opener — where the opener's line and
	// the closer's coincide. Its own control row, meant to rule out a
	// constant offset, answers 6 in both binaries where it was written down
	// as 2 (#4155).
	//
	// Here rather than in Semantics because it is a question about where a
	// message says something happened, which is what Location and
	// RedirectFailureLine already are — and it sits beside
	// BackquotedSubstitutionRestartsLines because the two are one question
	// about where a body's lines are counted from, asked of the spellings
	// that answer it differently. The older spelling is a third answer again
	// in that shell, one line above the closer, and is #3553's.
	SubstitutionBodyIsNumberedFromWhereTheShellWasReading bool

	// BackquotedSubstitutionFailureAddsItsBodysNewlines adds the number of
	// newlines inside the backquotes to the line a refused backquoted body is
	// reported at, when the substitution is written in the command's **first
	// token**.
	//
	// bash alone, and it is a rule rather than an offset. Measured 2026-09-18
	// over forty-four shapes, `env -i PATH=/usr/bin:/bin LC_ALL=C
	// /opt/homebrew/bin/bash s.sh`, stdin from /dev/null. Take N as the file
	// line the failure is on and B as the newlines inside the backquotes:
	//
	//	written                                     N  B  bash
	//	`v=`⏎…`` opening line 2, failing line 3      3  1  4
	//	the same with two lines above it            4  1  5
	//	a three-line body, failing on its second    3  2  5
	//	a four-line body, failing on its third      4  3  7
	//	`cat `⏎…``, `: `, `echo `, `export v=`      3  1  3
	//	`v=1 w=`⏎…``                                3  1  3
	//	`>out `⏎…``                                 3  1  3
	//	`` `⏎…` `` as the whole command             3  1  4
	//	`if `⏎…`; then :; fi`                       4  1  5
	//	`case `⏎…` in`, `for z in `⏎…``             3  1  3
	//
	// So it is **N + B where the substitution is in the command's first
	// token, and N otherwise** — and the first token is the earliest of the
	// assignments, the words and the redirections as they were written, which
	// is what `>out `…`` and `v=1 w=`…`` are the controls for. The four-line
	// row is what says B is the body's *whole* newline count rather than the
	// newlines ahead of the failure: the failure is on the body's third of
	// four lines there and bash still adds three.
	//
	// #3553 read this as "+1 where the command is a bare assignment" and then
	// as "+1 per line of body", and the panel splits four ways rather than
	// three: zsh and ksh93 place the refusal at the failure's own file line,
	// dash numbers the body from its own first line
	// (BackquotedSubstitutionRestartsLines), BusyBox ash is a fourth answer
	// again, and this is bash's.
	//
	// Here rather than in Semantics for BackquotedSubstitutionRestartsLines'
	// reason: it is a question about where a message says something happened.
	BackquotedSubstitutionFailureAddsItsBodysNewlines bool

	// JobStarted announces a backgrounded job. Two verbs: the job number and
	// the process id.
	//
	//	bash   [1] 13292
	//	ksh93  [1]\t12886
	//
	// The separator is the whole difference, and it is a tab in one of them.
	JobStarted string

	// JobNoticeShowsAmpersand puts the `&` back on the command of a job the
	// shell is reporting as finished.
	//
	// ksh93 alone, and not the same question as JobRunningShowsAmpersand:
	// that one is bash, in a listing, while the job runs. Neither shell does
	// both.
	JobNoticeShowsAmpersand bool

	// JobRunningShowsAmpersand puts the `&` back on the command of a job
	// that is still running.
	//
	// bash alone, and only while it runs: the same job listed after it ends
	// has no `&`. So it is part of rendering the line rather than part of
	// the text that was kept.
	JobRunningShowsAmpersand bool

	// DisownNoCurrentJob is a bare `disown` with nothing to let go of, as
	// one line with no verbs — the two shells that speak here agree on
	// nothing about its shape. Empty means silence with the failing status,
	// which is the third shell's answer and the substrate's.
	DisownNoCurrentJob string

	// NoSuchJob is a job spec that names nothing. Two verbs: the builtin and
	// the spec as written.
	//
	// Measured 2026-09-05 on `jobs %9`, which is the one of the three
	// builtins that reaches this in a script — `fg` and `bg` refuse for want
	// of job control first in bash and zsh:
	//
	//	bash (all three)  jobs: %9: no such job
	//	dash              jobs: No such job: %9
	//	ksh93u+           jobs: no such job — no spec at all
	//	zsh 5.9.2         jobs: %9: no such job
	//
	// So the shared default is bash's and zsh's, and the two that differ say
	// so. ksh93's format uses neither verb, which Wording allows.
	NoSuchJob string

	// NoSuchJobStatus is what that reports. Zero means 1, which is bash's
	// and ksh93's.
	//
	// Measured on the same probe, and it is the field that makes a slot
	// answerable without reading a listing: `jobs %2 >/dev/null 2>&1; echo
	// $?` is a yes/no about one slot with no text to race, and it grades
	// nothing at all while the number is wrong. dash reports 2 and zsh
	// reports 127 — the status of a command that is not there, which is what
	// zsh takes a job that is not there to be, and the same number its `wait`
	// uses for the same question.
	NoSuchJobStatus int

	// JobSpecNoCurrent, JobSpecNoPrevious and JobSpecNotFound word a job spec
	// that names nothing *by the shape of the spec*, in the dialect whose
	// every job builtin does that. Empty — the other dialects — keeps the one
	// sentence the builtin already has for every shape.
	//
	// Measured 2026-10-01 on zsh 5.9.2 (`-f`, a script file, no jobs), with
	// `kill`, `disown`, `jobs` and `wait` alike:
	//
	//	%%  %+  %      <builtin>: no current job
	//	%-             <builtin>: no previous job
	//	%foo  %?bar    <builtin>: job not found: foo / ?bar
	//	%1             <builtin>: %1: no such job — the number keeps it
	//
	// and bash 5.3.20 writes `<builtin>: %%: no such job` for every one. Two
	// verbs each, the builtin and the spec without its `%`; the first two
	// use only the first. The statuses are the builtin's own and do not move.
	JobSpecNoCurrent  string
	JobSpecNoPrevious string
	JobSpecNotFound   string

	PrintfUsage string
	// PrintfUsageUnprefixed prints it bare, as ksh93 prints every usage.
	PrintfUsageUnprefixed bool
	// PrintfUsageStatus is what that reports. Zero means 2.
	PrintfUsageStatus int

	// TrapBadSignal is what `trap` says about a condition that names no
	// signal it knows. One verb: the condition as written.
	//
	// The status is not a field beside it: every column reports 1. Measured
	// 2026-09-19 with `trap : NOSUCHSIG` in a script, all seven —
	// dash, bash 5.3, bash-as-`sh`, bash 3.2, ksh93, zsh and BusyBox ash.
	//
	// The wording is not the free-for-all this comment used to claim it was.
	// It said 1 was "the only part of this any two of them agree on", and
	// the fifth dialect is what falsifies it: BusyBox ash writes bash's
	// `invalid signal specification` and ksh93 writes dash's `bad trap`, so
	// there are four wordings over seven columns rather than one each, and
	// two of the pairs cross the family lines. zsh is the one nobody joins,
	// with `undefined signal`.
	TrapBadSignal string
	// TrapBadSignalUnprefixed prints that complaint with no location and no
	// shell name in front of it. dash alone, and only for `trap`: its `kill`
	// diagnostics carry the prefix like anyone's. bash does the same thing to
	// `trap`'s *usage* line and not to this one, which is why the flag is on
	// the message rather than on the builtin.
	TrapBadSignalUnprefixed bool

	// TrapBarePrintNeedsCondition is `trap -P` with nothing to print, taking
	// nothing. bash only, since bash is the only dialect with `-P`.
	TrapBarePrintNeedsCondition string
	// TrapBothPrintLetters is `trap` given both `-p` and `-P`, which the one
	// dialect with both letters refuses at 2 ahead of any other reading of
	// the line. No verbs.
	TrapBothPrintLetters string
	// LocalOutsideAFunction is the refusal of `local` at the top level,
	// taking nothing: bash says it can only be used in a function and dash
	// says it is not in one.
	LocalOutsideAFunction string
	// TrapCouldNotParse follows the parse failure when a dialect reads a
	// trap's action as the trap is set, taking nothing. zsh only, since zsh
	// is the only dialect that reads it then.
	TrapCouldNotParse string
	// TrapPrintsSignalPrefix goes in front of a signal's name when printing
	// what is trapped: bash writes `trap -- : SIGINT` where the other four
	// write `INT`. Empty in four of the five, and never used for EXIT,
	// which is not a signal.
	//
	// Measured 2026-09-19 with `trap : INT; trap`: `SIGINT` in bash 5.3 and
	// bash 3.2, and a bare `INT` in **bash-as-`sh`**, dash, ksh93, zsh and
	// BusyBox ash. So this is the `bash` dialect's answer and not that
	// binary's — the same bash called `sh` writes what everyone else does,
	// which is a column no four-shell reading of this field could reach and
	// is why the prefix is keyed to the dialect rather than to the shell.
	//
	// The quoting of the command is a separate question and splits
	// differently again — dash, ash and both `sh`-mode-agnostic bash columns
	// write `':'` where ksh93 and zsh write a bare `:` — which is why it is
	// not this field.
	TrapPrintsSignalPrefix string
	// TrapConditionRequired is the refusal of `trap EXIT`, taking nothing.
	// ksh93 only, since ksh93 is the only dialect that refuses the form.
	TrapConditionRequired string

	// WaitSignalNotice is what a named `wait` says when the child it reaped
	// was ended by a signal. Two verbs: the process id, and this shell's
	// words for the signal.
	//
	// ksh93 alone, and it is `wait`'s own sentence rather than the general
	// one — it names the builtin and the process id, where the same shell's
	// report for a *foreground* command a signal killed names neither and
	// goes through Semantics.ReportsACommandKilledBySignal. Measured
	// 2026-09-17 from a script file under `env -i`, ksh93u+ 2012-08-01:
	//
	//	sh -c 'kill -TERM $$' &; wait $!
	//	    ./case.sh[2]: wait: <pid>: Terminated        then 271
	//	the same with `wait %1`                          the same, naming the pid
	//	the same with USR1                               wait: <pid>: User signal 1, 286
	//	`sh -c 'exit 3' &; wait $!`                      nothing, 3
	//	a bare `wait`                                    nothing, 0
	//
	// dash is the only other column that says anything, and it says the
	// general sentence rather than a `wait`-flavored one — so this is a
	// second site and not the same wording reached twice. bash and zsh write
	// nothing at all.
	//
	// Empty is silence, which is what four of the five columns want.
	WaitSignalNotice string

	// KillNoSuchProcess is a target that is not there. One verb: the pid.
	//
	// The four are worth reading together, because they are the same fact
	// four ways and only one of them names the process the way a script
	// could parse:
	//
	//	bash   kill: (999999) - No such process
	//	dash   kill: No such process
	//	ksh93  kill: 999999: no such process
	//	zsh    kill 999999 failed: no such process
	KillNoSuchProcess string
	// KillSendFailed is a send the kernel refused for any reason other than
	// a missing process or a permission, which is reachable only where the
	// shell hands over a signal number it has no name for — see
	// Semantics.KillSendsASignalNumberItCannotName. Four verbs: the pid, its
	// first character, its SIG-prefixed spelling, and the errno as the C
	// library spells it.
	//
	// zsh only, because zsh is the only dialect that prints the errno rather
	// than a sentence of its own. Measured 2026-09-16, `kill -99 $$` on
	// macOS arm64 where 99 is out of range: `zsh:kill:1: kill <pid> failed:
	// invalid argument` against ksh93's `kill: <pid>: no such process` for
	// the identical EINVAL. So the fallback is KillNoSuchProcess and it is a
	// measurement rather than a convenience — ksh93 really does give a
	// failed send one sentence whatever the kernel said.
	KillSendFailed string
	// KillNotPermitted is a target that exists and is not ours. One verb.
	KillNotPermitted string
	// KillInvalidSignal is a name or number naming no signal, as `-s Q` or
	// `-l Q` spells it. One verb: the specification.
	KillInvalidSignal string
	// KillIllegalOption is that same failure spelled as a flag: `kill -Q`.
	//
	// Two verbs, positional: %[1]s is the specification as written and %[2]s
	// its first character alone. dash names only the character — `kill -99`
	// is "Illegal option -9" and `kill -SIGCONT` is "Illegal option -S" —
	// because it stopped reading at the first thing that was not an option.
	//
	// Two fields because two dialects answer "what did you just give me" by
	// where it appeared rather than by what it was — dash calls `-Q` an
	// illegal *option* and `-s Q` an invalid *signal*, and ksh93 an unknown
	// option against an unknown signal name. bash and zsh set both to the
	// same string, which is the same shape as the two `test` operator
	// wordings and for the same reason.
	KillIllegalOption string
	// KillListBadNumber is a number `kill -l` could not turn into a name,
	// once the reduction by 128 has had its go. One verb: the operand.
	//
	// dash alone: it calls the operand an *exit status* here — `invalid
	// signal number or exit status: 32` — where the same shell's refusal of a
	// bad `-s` argument says `name`. That is the listing form's whole
	// subject, since the number it is handed is a `$?`. Empty means
	// KillInvalidSignal, which is what the other four say in both places
	// (#3053).
	KillListBadNumber string

	// KillInvalidSignalNumber is a word written where a signal *number* goes
	// and that is not one: `kill -n 9x`, and `kill -9x`, which is
	// number-shaped by starting with a digit where `-NOPE` is not.
	//
	// zsh alone has a wording of its own here, and it is a third route
	// rather than a spelling of either of its other two. Measured 2026-09-17
	// on zsh 5.9.2 under a matching `argv[0]`:
	//
	//	kill -9x <pid>    invalid signal number: -9x        1
	//	kill -n 9x <pid>  invalid signal number: 9x         1
	//	kill -s 9x <pid>  unknown signal: SIG9X             1
	//	                  type kill -L for a list of signals
	//	kill -x9 <pid>    unknown signal: SIGX9 + the hint  1
	//	kill -99 <pid>    kill <pid> failed: invalid argument  1
	//
	// Three things are measured into that and none is decoration. The
	// **dash** is printed for the flag form and not after `-n`, so it
	// belongs to the form — verb 5 is the operand as the script wrote it.
	// The listing **hint** does not follow this one, where it follows both
	// of the others. And a word starting with a *letter* is not this route,
	// which is what says the shape is the discriminator and not the failure.
	//
	// Empty means the wording the form already had: KillIllegalOption for
	// `-9x` and KillInvalidSignal for `-n 9x`, which is what the other four
	// columns say (#3167).
	KillInvalidSignalNumber string

	// KillNotAPid is an operand that is not a number. One verb: the operand.
	KillNotAPid string

	// KillNoSuchJob is a `%` spec that names no job — a different complaint
	// from a number that names no process, in every shell that speaks here.
	// One verb: the spec as written. (ksh93 dies on this one — a fault, not
	// a wording — which is deliberately not reproduced; it falls back to
	// the substrate's own line there.)
	KillNoSuchJob string
	// KillUsage is `kill` with nothing to signal. No verbs.
	KillUsage string
	// KillUsageUnprefixed prints that usage with no location and no shell
	// name in front of it. ksh93 alone.
	KillUsageUnprefixed bool
	// KillTargetUnprefixed does the same for a target that could not be
	// signaled. Also ksh93 alone, and the two are separate fields because
	// they are separate questions with the same answer only here: ksh93
	// prints `kill: 999999: no such process` bare and
	// `/bin/ksh: kill: abc: Arguments must be …` prefixed, so what decides
	// it is whether the complaint is about a target or about an argument.
	KillTargetUnprefixed bool
	// KillMissingSignalArgument is `-s` with nothing after it. One verb: the
	// option, since two dialects name it and two do not.
	KillMissingSignalArgument string
	// KillMissingNumberArgument is `-n` with nothing after it, where that
	// is a different sentence from the one `-s` draws.
	//
	// ksh93 alone, and it is the option's own noun rather than a rewording:
	// `kill -s` there is `-s: signame argument expected` and `kill -n` is
	// `-n: numeric signum argument expected`, both followed by the usage
	// block at 2. bash, zsh and dash word the two alike, and dash has no
	// `-n` to word. Empty means KillMissingSignalArgument, which is what
	// every other column says in both places (#3544).
	KillMissingNumberArgument string
	// KillBadSignumIsAUsageError answers `kill -n 9x` with the usage block
	// and no sentence at all.
	//
	// ksh93 alone. `-n` takes a *numeric* signum there, and a word that is
	// not one is a misuse of the option rather than a signal nobody has:
	// measured 2026-09-18, `kill -n 9x 999999` and `kill -n NOPE 999999`
	// each write the two-line usage block, unprefixed, at 2 and nothing
	// else. The other columns reach a sentence — bash's `invalid signal
	// specification`, zsh's `invalid signal number` — and dash has no `-n`.
	//
	// It is the block a bare `kill` writes, so it is KillUsage rather than a
	// wording of its own, and it carries KillUsageStatus for the same
	// reason: the refusal really is the usage error (#3544).
	KillBadSignumIsAUsageError bool
	// KillIllegalOptionPerLetter writes the unknown-option complaint once
	// per *character* of the word rather than once for the word.
	//
	// ksh93 alone, and it is that shell's option parser rather than
	// anything about `kill`. Measured 2026-09-17 on ksh93u+ 2012-08-01:
	// `kill -NOPE <pid>` is four lines — `-N`, `-O`, `-P`, `-E` — then the
	// usage block, at 2; `kill -9x` is `-9` then `-x`; `kill -99x` is `-9`,
	// `-9`, `-x`, so a repeat is repeated; `kill -SIGNOPE` is all seven
	// letters. Case is kept as written.
	//
	// KillIllegalOptionUsage is the block after them, printed once however
	// many complaints came first — which is why it is a field rather than
	// part of the wording, as it was.
	KillIllegalOptionPerLetter bool
	// KillIllegalOptionUsage follows the unknown-option complaints, once.
	// Empty means none. No verbs.
	KillIllegalOptionUsage string
	// KillUnknownSignalHint is a second line after an unrecognized signal,
	// pointing at `kill -l`. zsh alone; empty means no second line.
	KillUnknownSignalHint string
	// KillUsageStatus is the status for `kill` with no operands: 2 in bash,
	// dash and ksh93, and 1 in zsh. Zero means the substrate's own, 2.
	KillUsageStatus int
	// KillBadOptionStatus is the status for an unknown or incomplete option.
	// bash and zsh report 1 where dash and ksh93 report 2 — ksh93 treating
	// an unknown option as a usage error, which is also why it prints its
	// usage after one. Zero means the substrate's own, 1.
	KillBadOptionStatus int
	// KillArgumentStatus is the status for an operand that is not a target
	// and a signal name that is not a signal. dash alone reports 2, and it
	// is the one dialect for which this is not the same question as the
	// option status. Zero means the substrate's own, 1.
	KillArgumentStatus int
	// KillNoSuchJobStatus is the status for a `%` operand that names no job,
	// where that is not the same number as KillArgumentStatus. Zero falls
	// back to that field, which is what four of the five dialects want.
	//
	// BusyBox ash alone: measured 2026-09-26 in
	// alpine@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b,
	// BusyBox v1.37.0, `kill %99` is status **2** where `kill a` in the same
	// shell is 1 — and `kill a b` is 3, so the 2 is not a count of anything.
	// It is flat: `kill %99 %98` is 2 as well, with one line (#4666).
	KillNoSuchJobStatus int

	// JobsAtExitLocatedInAScript puts the script's name *and a line number*
	// in front of the two sentences a leaving shell writes about its jobs,
	// rather than the name alone. The wordings already take the name as
	// their first verb, so what this changes is the name they are handed.
	//
	// Only on the script route. At a prompt both lines are the shell's name
	// with no line, which is what this shell wrote on both routes until
	// #4545.
	//
	// Measured 2026-09-26 on a pseudo-terminal, `zsh -fm <script>` against
	// `/opt/homebrew/bin/zsh` — zsh 5.9.2 (aarch64-apple-darwin25.4.0),
	// `go version -m` on it says it is not a Go executable. Every row is a
	// separate two-to-five line script:
	//
	//	sleep 3 &                       (2 lines)  :3 and :3
	//	sleep 3 & / print x             (3 lines)  :4 and :4
	//	sleep 3 & / setopt no_check_jobs           :4 — the hangup alone
	//	sleep 3 & / exit 7 / print AFTER           :3 and :4
	//	sleep 3 & / setopt no_check_jobs / exit 7  :4 — the hangup alone
	//
	// So the number is where the shell is: one past the last line where it
	// runs off the end, and the `exit`'s own line where an `exit` wrote it.
	// The **hangup moves down one** behind a sentence an `exit` wrote and
	// not otherwise, which is the fifth row beside the fourth: the held exit
	// is what costs the line, and the rows that ran off the end write both
	// at the same number.
	JobsAtExitLocatedInAScript bool

	// JobsAtExitOnACommandString is the same two sentences on the `-c`
	// route, which is not the script route's rule: the end of the string
	// names no job at all, an `exit` names them located where a diagnostic
	// of that line would be, and the hangup warning is located at line 1
	// whatever line the shell stopped on.
	//
	// Measured 2026-10-05 through a pseudo-terminal, `zsh -c` against
	// zsh 5.9.2 (#6035):
	//
	//	set -m; sleep 1 & echo x          x / zsh:1: warning: 1 jobs SIGHUPed
	//	set -m⏎sleep 1 &⏎exit             zsh:3: you have running jobs. /
	//	                                  zsh:1: warning: 1 jobs SIGHUPed
	//	set -m⏎sleep 1 &⏎f() {⏎:⏎exit⏎}⏎f   f:2: you have running jobs. /
	//	                                  zsh:1: warning: 1 jobs SIGHUPed
	//	set -m; sleep 5 & kill -STOP $!; echo x    x, and nothing more
	//
	// where this shell wrote `zsh: you have running jobs.` at the end of the
	// string as well and located neither line. Two more rows, the same day:
	//
	//	set -m⏎sleep 1 &⏎setopt nocheckjobs⏎:⏎:⏎exit 3
	//	                                  zsh:6: warning: 1 jobs SIGHUPed, 3
	//	trap 'print END' EXIT⏎set -m⏎sleep 1 &⏎exit
	//	                                  zsh:4: you have running jobs. /
	//	                                  zsh:1: warning …, and no END
	//
	// so an `exit` that wrote no sentence puts the warning on its own line,
	// and one that did write it leaves with 0 and runs **no EXIT trap** —
	// which the script route does run, measured beside it. And where the
	// string runs off its end the warning comes **after** the EXIT trap's
	// line rather than before it: `trap 'print END' EXIT; set -m; sleep 1 &
	// print x` is `x`, `END`, then the warning, where an `exit` in place of
	// the `print` writes the warning first, as the script route does. The last row is the first one
	// with a stopped job: no sentence, and nothing hung up, since a stopped
	// job is not sent to.
	JobsAtExitOnACommandString bool

	// FinishedJobsReportedAtExit writes the notice a finished job is still
	// owed as the shell leaves, ahead of everything else it says about its
	// jobs then: with the monitor on and NOTIFY off, a job that ended and
	// that nothing has reported is reported by the way out.
	//
	// Measured 2026-10-05 through a pseudo-terminal against zsh 5.9.2
	// (#6148), with `set -m; setopt nonotify; sleep 0.1 & /bin/sleep 0.5`
	// in front of each:
	//
	//	-c '…; echo end; exit'      end, then [1]  + done       sleep 0.1
	//	-c '…; echo end'            end, then the hangup warning instead
	//	script file, exit or not    end, then the done line
	//	-i: … &, a pause, exit      exit, then the done line
	//	…; sleep 3 &; …; exit       the done line, `you have running jobs.`,
	//	                            then the warning
	//	trap 'echo T' EXIT; …       the done line, then T
	//
	// So it is written on standard output, before the EXIT trap and before
	// the running-jobs sentence, and an interactive `exit` held for a running
	// job writes it before its sentence as well. The command string that runs
	// off its end counts the job in its warning instead — see
	// JobsAtExitOnACommandString and Runner.finishedJobCountsAtExit. Nothing
	// is written with the monitor off, with NOTIFY on (the job's notice went
	// out, to nobody, when it was noticed), or in a subshell.
	//
	// bash 5.3 and ksh93 write nothing at the exit on the same lines.
	FinishedJobsReportedAtExit bool

	// HeldExitInAScriptStatus is what an `exit N` leaves with when it was
	// the thing that wrote the jobs-at-exit sentence and the shell has no
	// prompt to stay at. Zero leaves the operand alone, which is what a
	// dialect that does not move it wants.
	//
	// Measured the same day and the same way. `sleep 3 & / exit 7 / print
	// AFTER` leaves with **1**, not 7, and `AFTER` never runs; `exit 9` in
	// place of that third line does not run either, so the shell really
	// stops at the `exit` rather than going back for another line. With
	// `setopt no_check_jobs` in front of it — so that no sentence is written
	// — the same script leaves with 7, which is what says the status belongs
	// to the sentence and not to having jobs.
	//
	// Separate from StoppedJobsAtExitStatus, which is the *prompt* route's
	// and is 0 in this dialect: there the shell stays and the person may
	// type `exit` again, and here it is leaving.
	HeldExitInAScriptStatus int

	// FileNotFound is how this dialect spells the reason a file was not
	// there, when it does not quote the operating system's own text. No
	// verbs.
	//
	// dash alone: `cannot open b: No such file` where the C string is "No
	// such file or directory". It is a *reason* rather than a message for the
	// same purpose the arithmetic ones are — every message that quotes a
	// reason gets it, rather than each of them spelling it out.
	FileNotFound string

	// LowercaseReason lowercases the strerror text this dialect quotes.
	//
	// zsh alone: `permission denied` where the other four print the C
	// string's own `Permission denied`. It is a property of the shell rather
	// than of any one message, which is why it is a flag here instead of
	// being spelled out in every format that carries a reason.
	//
	// BusyBox ash is the column that had to be measured rather than
	// assumed, because its other reasons read lowercase and look like this
	// flag: `: < /zzz/nosuch` is `can't open /zzz/nosuch: no such file`
	// there. That is its own FileNotFound wording and not a lowercased
	// strerror, and the discriminating probe is a reason it does not
	// substitute — measured 2026-09-19 against an unreadable file as an
	// ordinary user, ash writes `Permission denied` exactly as dash, all
	// three bash columns and ksh93 do.
	LowercaseReason bool

	// DotNotFound is what `.` says when the operand had no slash in it and
	// PATH did not have it — as opposed to a path that would not open.
	//
	// Same two verbs. Only dash sets it: it says ".: name: not found" for a
	// bare name and ".: cannot open path: …" for a path, where bash, ksh93 and
	// zsh use one message for both. Empty means "the same as DotCannotOpen".
	DotNotFound string
	// DotFailureNamesTheFileItCouldNotOpen puts the operand `.` was given in
	// the location, where the script's own name would have gone.
	//
	// zsh alone, and only where a script name stands to be replaced.
	// Measured 2026-09-18, zsh 5.9.2 under `-f`, `env -i`, with
	// `./nosuchfile_zz` absent:
	//
	//	./s.sh does `. ./nosuchfile_zz`      ./nosuchfile_zz:.:1: no such file …
	//	the same through `source`            ./nosuchfile_zz:source:1: …
	//	`. nosuchfile_zz`, no slash          nosuchfile_zz:.:1: …
	//	inside `( … )`, `$( … )`, a pipeline,
	//	  a background job                   ./nosuchfile_zz:.:1: …
	//	inside a function `f`                f:.: …
	//	inside `eval`                        (eval):.:1: …
	//	inside a file the script sourced     ./nest.sh:.:1: …
	//	under `-c`                           zsh:.:1: …
	//	on standard input                    .: no such file or directory: …
	//
	// So it is the operand **as written** — the display name, not a resolved
	// path — and it replaces the *script's* name and nothing else: a
	// function's name, `eval`'s, a sourced file's and the shell's own all
	// stand. `$0` is untouched by it, measured on the line after.
	//
	// The half already modeled is the other one: `$0` inside a dot script
	// that *does* open is the sourced file there, which
	// Semantics.DollarZeroNames answers. This is the same rename on the
	// failure path, where there is no file to have become (#2958).
	DotFailureNamesTheFileItCouldNotOpen bool

	// DotIsADirectory is what `.` says when the operand names a **directory**,
	// for a dialect that answers DotDirectoryOperandIsAnError yes and does not
	// reuse DotCannotOpen for it.
	//
	// Three verbs rather than two, because bash names the builtin here and
	// names it nowhere else on this builtin: measured 2026-09-08, `. ./` is
	// `.: ./: is a directory` and `source ./` is `source: ./: is a directory`,
	// where the same bash reports a path that is not there as plain
	// `./nope.sh: No such file or directory` through DotCannotOpen for both
	// spellings. So %[1]s is the operand as written, %[2]s the reason, and
	// %[3]s the builtin as it was invoked.
	//
	// Empty means "the same as DotCannotOpen", which is what ksh93 wants: it
	// says `.: ./: cannot open [Is a directory]`, the one sentence it uses for
	// every failure, with the reason filling the bracket. The two shells that
	// call a directory no error at all never reach this.
	DotIsADirectory string
	// DotCannotOpenStatus is the status that carries when the failure is not
	// fatal: bash says 1 and zsh says 127. dash and ksh93 end the script
	// instead, so this never speaks for them.
	//
	// Zero means the substrate's own, which is 1.
	DotCannotOpenStatus int

	// ParseFailureNamesItsOwnLine says the parse-failure wording already
	// carries the line, so the location must not carry it as well. ksh93
	// writes `syntax error at line 3` and would otherwise be prefixed into
	// `line 3: syntax error at line 3`.
	//
	// It is only the parse failure. A runtime diagnostic in a script is
	// prefixed there as usual — `line 2: nosuchcmd: not found` — which is why
	// this is not simply the script location being absent.
	ParseFailureNamesItsOwnLine bool

	// ParseFailureIsLocatedWhereTheProgramGotTo puts the line of the last
	// command the program ran in front of a failure to read a later part of
	// it, where ParseFailureNamesItsOwnLine would otherwise leave the
	// location bare. The two lines are different numbers: one is where the
	// shell had got to, the other where the reading gave out.
	//
	// ksh93 alone. Measured 2026-10-04 on ksh93u+ 2012-08-01, a script file
	// whose last line is an unclosed `(`:
	//
	//	echo one / echo two / (               line 2: syntax error at line 4
	//	echo one / v=SET / echo "${v-'$('}"   line 2: syntax error at line 3
	//	f() { … } spanning 1-3 / f / (        line 4: syntax error at line 6
	//	if true; then / : / fi / (            line 2: syntax error at line 5
	//	echo one / (                          syntax error at line 3
	//	echo a / # c / (                      syntax error at line 4
	//	echo a; echo b / (blank) / (          syntax error at line 4
	//
	// So it is the last *command* run — a function definition counts, a
	// comment does not, and a call names the line it was called from — and
	// the first line is left out, which is the rule this dialect's location
	// already follows under `-c`. A failure before anything ran has no such
	// line and keeps the bare location.
	ParseFailureIsLocatedWhereTheProgramGotTo bool

	// HeredocBodyRefusalNamesTheLineItIsLocatedAt makes that sentence's line,
	// for a substitution refused in a **here-document body**, the line the
	// message is located at rather than the line the body holds the
	// substitution on.
	//
	// Only the dialect above has a line in its wording at all, and only for
	// a body do the two numbers part: in an ordinary word the body's line
	// and the command's are the same line. See
	// interp/heredocbodyrefusalline.go for the ten rows and the two rules
	// they carry, including the nought this writes where the location is a
	// speaking builtin's bracket (#4715).
	HeredocBodyRefusalNamesTheLineItIsLocatedAt bool

	// HeredocBodyRefusalIsLocatedAfterTheDelimiter places a substitution
	// refused in a here-document body at the line *after* the document
	// rather than at the line the body holds it on, for both of the messages
	// the dialect writes about it.
	//
	// zsh alone, and the line is the delimiter's plus one where a line
	// follows it in the program — the same "the reader took the newline"
	// rule its second message already follows everywhere else. See
	// interp/heredocbodyrefusallocation.go for the seven rows and for the
	// one with no final newline, which is what says the `+1` is that rule
	// and not a constant (#4714).
	HeredocBodyRefusalIsLocatedAfterTheDelimiter bool

	// HeredocBodyRefusalSentence is what that dialect writes under the
	// refusal, in place of the quote one dialect echoes and the
	// open-context lines another writes per level. No verbs.
	//
	// Empty for the four columns that write nothing there. Read only where
	// the field above applies, which is what keeps a here-**string** and the
	// older substitution spelling on the ordinary route.
	HeredocBodyRefusalSentence string

	// SubstitutionParseFailureNamesTheConstruct puts `command substitution:`
	// between the shell's name and the line when the refusal is a
	// substitution *body's* rather than the script's own.
	//
	// bash alone, both columns of it and bash 3.2 as well, and it is the
	// wording that goes with scoping the failure to the word rather than to
	// the script — see [Semantics.SubstitutionParseErrorIsFatal]. Measured
	// 2026-09-14 from a file, `echo one`, `echo ` + "`if; then :; fi`" + `,
	// `echo two`:
	//
	//	bash 5.3  <file>: command substitution: line 2: syntax error …
	//	ksh93     <file>: line 2: syntax error at line 2: `;' unexpected
	//	dash      <file>: 1: Syntax error: ";" unexpected
	//
	// Only for the parse failure, and only where the body was read at
	// expansion time: bash prints no such tag for `$( … )` refused with the
	// file, which it reads with the script and stops on.
	SubstitutionParseFailureNamesTheConstruct bool

	// QuotedArrayLiteralFailureNames is what a declaration's quoted `( … )`
	// value is called in the location when the text **will not parse** as an
	// array literal — and, by being written at all, that this dialect refuses
	// such a text rather than keeping its characters.
	//
	// The re-read itself is [Semantics.DeclarationRereadsAParenthesizedValue]
	// and only one column has it, so the wording is a value here rather than
	// an axis: ksh93u+ keeps the characters because it never re-reads, and
	// zsh refuses the assignment before anything asks what the text means.
	//
	// Measured 2026-09-21, bash 5.3.20 and 3.2.57, `env -i
	// PATH=/usr/bin:/bin LC_ALL=C`, each line its own `-c`:
	//
	//	declare -a x="(a))"    bash: array assign: line 1: syntax error near unexpected token `)'
	//	                       bash: array assign: line 1: `a)'
	//	declare -a x="(a;b)"   … unexpected token `;' … `a;b'
	//	declare -a x="(a 'b)"  … unexpected EOF while looking for matching `''
	//
	// Three things are in that and only the first is obvious. The name goes
	// where a script's path or the `-c` would have gone, exactly as
	// SubstitutionParseFailureNamesTheConstruct's does — it is the *re-read*
	// naming itself. The quoted text is the **inside** of the parentheses
	// with the outer pair taken off, which is the re-read's own input and not
	// the script's line, so it is passed to Diagnostics.offendingLine in
	// place of the program text. And the line is counted from where the
	// declaration was written, not from 1: measured on a script file with the
	// declaration on line 3, `array assign: line 3`, and a text carrying a
	// newline reports the line *inside* it added to that — `declare -a
	// x=$'(a\nb;c)'` on line 1 of a `-c` is `array assign: line 2`.
	//
	// What the failure costs is the rest of the input line and no more, which
	// is controlAbandon and is measured rather than assumed. The one-line
	// `-c` of the issue reads as "the script ends" only because everything
	// else on it shares that line:
	//
	//	-c 'declare -a x="(a;b)"; declare -p x; echo r'   nothing after, exit 1
	//	-c $'declare -a x="(a;b)"\necho three'            `three` runs, exit 0
	//	a script file, the declaration on its own line    the next line runs, $? is 1
	//	( declare -a x="(a;b)"; echo in ); echo after     `after` runs
	QuotedArrayLiteralFailureNames string

	// QuotedCompoundArrayAssignmentDeprecated is what a shell says when a
	// declaration utility is given a **subscripted** operand whose value has
	// the shape of a compound assignment. The characters are stored either
	// way; this is the sentence beside them. One verb: the operand written
	// out again as `name[sub]=value`.
	//
	// A subscript is the one condition
	// [Semantics.DeclarationRereadsAParenthesizedValue] excludes, so the
	// wording is a value here for the same reason
	// QuotedArrayLiteralFailureNames is: only the column that re-reads a
	// parenthesized value at all has anything to decline. Empty everywhere
	// else, and empty means nothing is said.
	//
	// Spoken as the *shell* rather than as the builtin, measured: bash writes
	// `bash: line 1: warning: a[1]=(var): quoted compound array assignment
	// deprecated` with no `declare:` in it. See
	// Runner.warnQuotedCompoundAtASubscript for the three conditions and the
	// rows that fix each.
	QuotedCompoundArrayAssignmentDeprecated string

	// MissingFuncBodyCountsFromItsParens locates a parse failure where a
	// function's body was expected and never began by counting lines from
	// the parentheses rather than from the top of the input. A distance of
	// nought is written as no line at all.
	//
	//	zsh -c 'f() ;'                zsh: parse error near `;'
	//	zsh -c 'f()'                  zsh: parse error near `()'
	//	`foo()` in a file             s.sh:1: parse error near `\n'
	//	`foo()` and two blank lines   s.sh:3: parse error near `\n'
	//	`: a` ⏎ `: b` ⏎ `foo()`       s.sh:1: parse error near `\n'
	//	zsh -c 'if true'              zsh:1: parse error near `true'
	//
	// zsh alone, and only for that one failure: the last row is an input
	// that ran out too and is numbered from the file, so this is not "an end
	// of input" and not the kind of failure either. What it is, is
	// `syntax.Error.FuncBody`, and the distance is `syntax.Error.FuncBodyLines`.
	//
	// **The fifth row is the discriminator**, and it is the one the earlier
	// reading of this could not hold: the parentheses are on line 3 and the
	// answer is still `1`. Dropping the line was that reading with the
	// distance nought, and it left `foo()` on line 1 of a file reported at
	// line 2 (#3961).
	MissingFuncBodyCountsFromItsParens bool
	// NotABuiltin is `builtin`'s refusal of a name that is not one. One verb:
	// %[1]s the name.
	NotABuiltin string
	// CommandStringParsedWhole reads all of a `-c` command before running any
	// of it. zsh alone does, so `sh -c 'echo one
	// { fi; }'` prints one everywhere else and nothing there. A *script* is
	// read a line at a time in every column — zsh included, which is the
	// point — and that is why this asks only about the command string.
	//
	// Re-measured 2026-09-19 across all seven. The `-c` half splits six to
	// one exactly as stated, with BusyBox ash in the six; the script half is
	// unanimous at seven, `one` printed before the refusal, zsh among them.
	// The old sentence counted four, which left the fifth dialect out of a
	// group it is in and left zsh looking like a column the script row had
	// never been measured on.
	//
	// The read is one read and it is after the startup files: an option a
	// startup file sets is the grammar the string is read in, and an option
	// the string sets reaches none of its own later lines — `setopt rcquotes`
	// on line 1 leaves `'a''b'` on line 2 reading `ab` (#5420).
	CommandStringParsedWhole bool

	// StdinProgramSurvivesAParseFailure reports a line that did not parse and
	// then reads the next one, rather than ending the shell, when the program
	// itself arrived on standard input.
	//
	//	printf 'echo one\n{ fi; }\necho three\n' | sh
	//
	// prints one, the complaint, and *three* in zsh, and exits 0. bash, dash
	// and ksh93 stop at the complaint and exit with their parse status. It is
	// the route rather than the text that decides: the same three lines in a
	// file stop zsh too, and exit 1.
	//
	// The status is not forced. What ran last reports as it always would —
	// `false` at the end is 1 and `exit 7` is 7 — and where nothing runs after
	// the failure the shell is left with StatusForParseError, which is why the
	// program above ending at the bad line exits 1 while the one with a good
	// line after it exits 0. Two failures in one program are two complaints
	// and two recoveries.
	//
	// Beside CommandStringParsedWhole because it is the same kind of question
	// — how the front end reads a program, per route, for one dialect — and
	// this is the route that one does not cover.
	StdinProgramSurvivesAParseFailure bool
	// NamesTheInputInLocation puts *where the script came from* between the
	// shell's name and the line, for a parse failure only: bash writes
	// `bash: -c: line 1:` when it read the script from -c and plain
	// `bash: line 1:` for a runtime diagnostic on the same input. What the
	// input is called is the front end's to say — nothing here knows that a
	// shell has a -c at all — so this is only whether it is said.
	NamesTheInputInLocation bool
	// EchoesTheOffendingLine repeats the source line after a parse failure,
	// as bash's second line: "bash: -c: line 1: `{ fi; }'". Only after a token
	// the grammar did not want; an input that simply ran out gets no echo,
	// which EchoesLine decides.
	EchoesTheOffendingLine bool
	// SubstitutionParseFailureQuotesTheWord follows a `$( … )` body refused
	// at expansion time with a second message quoting the script from the
	// start of the word that holds it, cut the way UnmatchedNearMaxBytes
	// cuts, and numbered one line past the failure where a newline ends that
	// line. Measured on zsh 5.9.2, 2026-09-16, `v=$(echo hi; for)` on line
	// 2 of a script file: `:2: parse error near `)'` and then `:3: parse
	// error near `v=$(echo hi; for)'`. The dialect that echoes the offending
	// line quotes the whole line instead, and three write nothing. See
	// Runner.substWordEcho.
	SubstitutionParseFailureQuotesTheWord bool

	// UnterminatedSubstitutionWritesItsBodysRefusal writes what the program
	// between the delimiters had to say for itself in front of the complaint
	// about the construct that never closed, and places both on that
	// refusal's own line.
	//
	// One dialect does. Measured 2026-09-21 on zsh 5.9.2 from a script file,
	// `timeout 3 env -i PATH=/usr/bin:/bin LC_ALL=C zsh -f s.sh` with
	// standard input on the null device, line 1 of which is
	// `v=$(echo hi; X` with no closing parenthesis anywhere:
	//
	//	X                bash 5.3.20              zsh 5.9.2
	//	`for`            unexpected EOF …         :2: near `\n' then the quote
	//	`{`              unexpected EOF …         :2: near `\n' then the quote
	//	`if true; then`  unexpected EOF …         :2: near `\n' then the quote
	//	`case x in y)`   unexpected EOF …         :2: near `\n' then the quote
	//	`()`             syntax error near `)'    :1: near `\n' then the quote
	//	(nothing)        unexpected EOF …         the quote alone, at :2:
	//
	// The last row is the discriminator: a body that *parses* leaves only
	// the substitution to complain about, and there the two already agreed.
	// So this is the body's refusal where the body has one rather than a
	// second line on every unterminated substitution.
	//
	// **And the first message is the body's own, verbatim.** Written as a
	// script of its own, `echo hi; for` is `s.sh:2: parse error near `\n'`
	// there and `echo hi; ()` is `s.sh:1:` — the same sentence at the same
	// line as the first of the two above, which is what says this is the
	// body speaking and not a second wording for the substitution. The `()`
	// rows carry their own line rule with them, since a function body that
	// never came is counted from its parentheses — see
	// MissingFuncBodyCountsFromItsParens.
	UnterminatedSubstitutionWritesItsBodysRefusal bool

	// SubstitutionParseFailureSentence is the second message where the
	// dialect writes a sentence about the *substitution* in place of the
	// quote SubstitutionParseFailureQuotesTheWord writes — zsh's
	// `parse error in command substitution`.
	//
	// It is written on two occasions, and the split is measured rather than
	// derived. Measured 2026-09-20 on zsh 5.9.2 from a script file, `env -i
	// PATH=/usr/bin:/bin LC_ALL=C zsh -f s.sh` with standard input on the
	// null device, each body on line 2 of a script:
	//
	//   - **The older spelling, always.** `` v=`echo hi; for` `` and
	//     `` v=`echo hi; if` `` both write `:2: parse error near `<token>'`
	//     and then this sentence, where the parenthesised spelling of the
	//     first writes the quote.
	//   - **The parenthesised spelling where the body ran out with an `if`
	//     or `elif` condition still open.** Nine bodies write it — `if`,
	//     `if true`, `if true;`, `if echo x`, `if if`, `! if`, `time if`,
	//     `[[ 1 ]] && if`, `if true; then :; fi; if` — and
	//     `if true; then :; elif` is the tenth. One token further on,
	//     `if true; then :; else` writes the quote, and so do `if true; then`,
	//     `if for` and `if { :`. That pair one token apart is what makes it a
	//     rule rather than a list of keywords.
	//
	// Both messages stand on the failure's own line where this is written,
	// and the quote stands on the line after it — see Runner.substWordEcho.
	//
	// The first message moves with it: a body that ran out inside a
	// condition names the last token it read, where every other body's
	// refusal is re-read with the parenthesis that closed it and names that.
	// See Runner.substParseErrorAtItsCloser.
	SubstitutionParseFailureSentence string

	// ScriptNotFound is what a shell says when the script operand names
	// nothing at all. Two verbs, positional because the shells order them
	// differently and two do not use the second: %[1]s is the path as the
	// operand wrote it and %[2]s the reason.
	//
	//	bash   <shell>: nosuch.sh: No such file or directory
	//	dash   <shell>: 0: cannot open nosuch.sh: No such file
	//	ksh93  <shell>: nosuch.sh: not found
	//	zsh    <shell>: can't open input file: nosuch.sh
	//	ash    <shell>: can't open 'nosuch.sh': No such file or directory
	//
	// Empty means the substrate's own, `%[1]s: %[2]s`.
	ScriptNotFound string

	// ScriptNotFoundStatus is what that reports. Zero means the substrate's
	// own, which is 127 — the number a command that is not there carries, and
	// what bash, ksh93 and zsh answer. dash alone says 2, treating an operand
	// it could not open as a usage error rather than as a program it could
	// not run.
	ScriptNotFoundStatus int

	// ScriptReasonIsTheSystems gives ScriptNotFound and ScriptNotReadable the
	// system's own text for the reason, where FileNotFound rewords it for a
	// redirection: BusyBox ash, whose redirection says `no such file` and
	// whose script operand says `No such file or directory`. Measured
	// 2026-10-03 in the pinned image, `ash nosuch.sh` is `can't open
	// 'nosuch.sh': No such file or directory` at 2, and a mode-000 file
	// read by an ordinary user is `can't open '/tmp/u': Permission denied`
	// at 2.
	ScriptReasonIsTheSystems bool

	// ScriptNotReadable is the same for a script that *is* there and would
	// not open: no read permission, or a path that is not a file at all.
	// Same two verbs.
	//
	//	bash   <shell>: unread.sh: Permission denied
	//	dash   <shell>: 0: cannot open unread.sh: Permission denied
	//	ksh93  <shell>: unread.sh: cannot open [Permission denied]
	//	zsh    <shell>: can't open input file: unread.sh
	//
	// Empty means "the same as ScriptNotFound", which is what dash and zsh
	// want — neither tells the two failures apart in words, and zsh does not
	// tell them apart in the status either.
	ScriptNotReadable string

	// ScriptNotReadableStatus is what that reports. Zero means the
	// substrate's own, which is 126 — the number a command that exists and
	// will not run carries, and what bash and ksh93 answer. zsh reports 127
	// for this as well as for a missing file, and dash 2 for both.
	//
	// Measured on a mode-000 file and on a directory, which are the two ways
	// a path that is there refuses to be read. A file whose *contents* are
	// not a script is a different question, and not this one.
	ScriptNotReadableStatus int

	// ScriptBinaryContent is what a shell says about a script *operand* whose
	// content is not shell text. One verb: the path, as the shell resolved
	// it.
	//
	// A wording of its own rather than a reason passed to ScriptNotFound,
	// because nothing failed to open: the file was read and then declined, so
	// there is no errno for the reason verb to carry.
	//
	// Measured 2026-09-22 with `/bin/ls` copied onto PATH as `lsbin`:
	//
	//	bash   <path>: <path>: cannot execute binary file        126
	//	ksh93  lsbin: lsbin: cannot execute [Exec format error]   126
	//
	// zsh and dash never reach it: neither searches PATH for a slash-less
	// operand, so both report a file that is not there. ksh93's row is
	// recorded and not answered — it names the operand as written where bash
	// names what the search resolved, which is a second answer this field
	// does not hold.
	//
	// Empty means the shell reads whatever it was handed, which is what it
	// did before there was a field.
	ScriptBinaryContent string

	// InvocationNamesTheUnreadLine writes a line number into a diagnostic
	// about the invocation itself — the script operand that would not open,
	// reported before any line has been read.
	//
	// dash alone: `<shell>: 0: cannot open …`, where bash, ksh93 and zsh
	// print their name and nothing else. The number is always nought, which
	// is what "no line yet" is in a shell that counts from one, so this is a
	// switch rather than a verb.
	InvocationNamesTheUnreadLine bool

	// ScriptOperandNamedByItselfOnceOpened reports the script operand under its
	// own name rather than the shell's, once the shell has the file *open* and
	// the failure is in what came out of it.
	//
	// bash alone, and the line it draws is where `$0` is settled rather than
	// where the wording changes. Measured 2026-09-22 against bash 5.3.20 with
	// the operand spelled `./x` each time:
	//
	//	an operand that is not there     <shell>: ./x: No such file or directory
	//	a file with no read permission   <shell>: ./x: Permission denied
	//	a directory                      ./x: ./x: Is a directory
	//
	// The first two fail at the open and the third does not — a directory
	// opens and refuses to be *read* — so the shell that has got the file
	// open has already taken the operand as `$0` and names it. zsh and ksh93
	// name themselves for all three, and dash runs a directory to a silent
	// exit 0, so nothing else in the panel has the distinction to make.
	//
	// The wording is unchanged by it: this says which name stands in front of
	// ScriptNotFound or ScriptNotReadable, not what either of them says.
	ScriptOperandNamedByItselfOnceOpened bool

	// BadInterpreter is what a shell says about a command whose `#!` line
	// names an interpreter that is not there — the kernel refuses the start
	// and the file itself is perfectly present, so a wording that reported
	// the errno alone would say "No such file or directory" about a file the
	// shell just found. Three verbs: %[1]s the command as the diagnostic
	// names it, %[2]s the interpreter the `#!` line named, and %[3]s the
	// reason.
	//
	// Measured 2026-09-22 on a file whose first line is `#!nosuchfile`, run
	// from a script:
	//
	//	bash   <$0>: ./x: nosuchfile: bad interpreter: No such file or directory
	//	zsh    <$0>:<line>: ./x: bad interpreter: nosuchfile: no such file or directory
	//	ksh93  <$0>: line <n>: ./x: not found
	//	dash   <$0>: <n>: ./x: not found
	//
	// So two of the four look inside the file and two report the start
	// failure as a name that was not found. Empty — which is what the second
	// pair want — is *not* silence: the failure is still a name that was not
	// found, reported at NotFound's wording and its 127, which is what those
	// two print. It was Go's `fork/exec …` at 126 in all four until the two
	// answers here were separated (#4454).
	//
	// The command is named by what was started rather than by the word that
	// was typed, which is the one place this message parts from the failures
	// beside it: both shells that read the line print the path a PATH search
	// resolved for a bare name, and the word as written for one that already
	// had a slash in it.
	BadInterpreter string

	// BadInterpreterStatus numbers that failure, for the two shells that word
	// it. bash is 126 — the file is there and would not start — and zsh is
	// 127, which is the answer a script testing `$? -eq 127` for "not found"
	// is looking for. Measured 2026-09-25 on `#!/nonexistent/interp`.
	//
	// Zero means 126, which is what every other unstartable file reports.
	BadInterpreterStatus int

	// BadInterpreterLocatedByNameAlone drops the line from that one message.
	//
	// bash alone, and it is the neighboring line that shows it is a rule
	// about this message rather than about the route: `./s.sh: line 2:
	// ./nosuch: No such file or directory` for a command that is not there,
	// and `./s.sh: ./x: nosuchfile: bad interpreter: …` for this one, from
	// the same script and the same line.
	BadInterpreterLocatedByNameAlone bool

	// InvocationMissingOptionArgument is what a shell says about an option
	// word at an invocation that takes an argument and was given none. One
	// verb: the option as it was spelled.
	//
	//	bash   <shell>: -c: option requires an argument
	//	zsh    <shell>: string expected after -c
	//	ksh93  <shell>: -c requires argument
	//	dash   <shell>: 0: -c requires an argument
	//
	// Measured 2026-09-22 on `-c` with nothing behind it. Empty means the
	// substrate's own, `%[1]s requires an argument`, which is dash's sentence
	// and a serviceable default for a shell that has named none.
	InvocationMissingOptionArgument string

	// InvocationMissingOptionArgumentStatus is the status that refusal exits
	// with. Zero means 2, the usage status the other columns share; zsh's is
	// 1, measured 2026-10-03 for both `zsh -c` and `zsh -o` with nothing
	// behind them, against 2 from bash 5.3.20, ksh93u+ and dash.
	InvocationMissingOptionArgumentStatus int

	// InvocationUsage is the shell's own usage block, written under a `set`
	// option the invocation was refused. Two verbs: the name the shell was
	// invoked by, and that name's last path element.
	//
	// Two verbs because the panel's two shells that print one disagree about
	// which they write. Measured 2026-09-05 through a symbolic link named
	// `myksh`: bash spells the whole word it was invoked by — a path, when
	// that is what was typed — and ksh93 spells only the last element of it.
	//
	// Distinct from BuiltinUsage["set"], which is what the *builtin* prints:
	// at an invocation these two shells print their own usage instead, and
	// the block is a fact about the shell rather than about `set`.
	InvocationUsage string

	// InvocationLongOptionUsage is the usage block written under a refusal of
	// an option spelled `--name` at an invocation, where that is a different
	// block from the one a letter or an `-o` name gets.
	//
	// ksh93 alone, because it is the only shell on the panel with the
	// spelling at all (Semantics.LongOptionNamesASetOption). Measured
	// 2026-09-16 on 93u+ 2012-08-01:
	//
	//	ksh -o badname -c :   badname: bad option(s)
	//	                      Usage: ksh [-cilrsDER:abefhkmno:prtuvxBCGH] …
	//	ksh --badname -c :    badname: bad option(s)
	//	                      Usage: ksh [ options ] [arg ...]
	//
	// The sentence is the same in both and only the block moves, which is
	// why this is a second string beside InvocationUsage rather than a
	// second refusal. Empty leaves InvocationUsage standing for both
	// spellings, which is right for every dialect that has no long one.
	//
	// One verb, read the same way InvocationUsage reads its two: the name
	// the shell was invoked by, then that name's last path element.
	InvocationLongOptionUsage string

	// InvocationPosixWordWritesTheOptionString is what a shell writes, alone
	// on a line and with nothing in front of it, for an invocation word
	// spelled `--` and then a beginning of `posix` — and that it then exits
	// at 2 having run nothing.
	//
	// ksh93u+ alone, whose roster has no such name and which answers the
	// word with its own option string rather than with the `bad option(s)`
	// every other unknown name gets. Measured 2026-10-04 on 93u+ 2012-08-01:
	//
	//	ksh --posix -c 'echo ran'    cilrsDER:abefhkmno:prtuvxBCGH, 2
	//	ksh --p, --po, --pos, --posi the same
	//	ksh --posix x.sh             the same, and the script never runs
	//	ksh --posixx, --posix=1      posixx: bad option(s) and the usage
	//
	// Empty for every dialect that has no such answer.
	InvocationPosixWordWritesTheOptionString string

	// InvocationBadLongOption is what a shell says about a `--word` its front
	// end could not place at all: not a startup file, not a version request,
	// not an option name its namespace carries.
	//
	// Three columns arrive here and each has its own sentence. Measured
	// 2026-09-16 with `SH --badopt` and standard input on /dev/null, every one
	// of them at status 2:
	//
	//	bash 5.3.20   <shell>: --badopt: invalid option   + the usage block
	//	bash 3.2.57   the same sentence                   + its own longer block
	//	dash 0.5.12   <shell>: 0: Illegal option --       and nothing else
	//	BusyBox ash   ash: bad option '--badopt'          and nothing else
	//
	// dash names no word at all — `--xyz`, `--a` and `--login=x` each draw the
	// same bare `Illegal option --`, so this is a sentence with no verb in it
	// and Wording passes it through untouched.
	//
	// Two verbs where a dialect wants them: the word as it was written, dashes
	// and all, then the same word with its two leading dashes taken off. bash
	// and BusyBox both echo the whole word, which is why the first is first.
	//
	// zsh 5.9.2 and ksh93u+ 2012-08-01 never reach this: their option
	// namespaces take a `--name` (Semantics.LongOptionNamesASetOption), so the
	// word travels to the runner and is refused there in the same words a
	// `set -o` name gets. Measured on the same run, and both were already
	// right — `zsh: no such option: badopt` at 1 and `ksh: badopt: bad
	// option(s)` at 2.
	//
	// Empty leaves the front end's own `unknown option "--badopt"`, which is
	// the core with no dialect chosen: the panel agrees on neither the
	// sentence, nor the block, nor the status, so there is nothing for a
	// dialect-free shell to copy (#2298).
	InvocationBadLongOption string

	// SetLongOptionUsage is the same block for the `set` *builtin*: the
	// usage written under a refused `set --name`, where the dialect answers
	// that spelling at all.
	//
	// ksh93 alone, and it names the two long options `set` has that are not
	// option names — measured 2026-09-16:
	//
	//	set -o zzznosuch   zzznosuch: bad option(s)
	//	                   Usage: set [-sabefhkmnprtuvxBCGH] [-A name] …
	//	set --zzznosuch    zzznosuch: bad option(s)
	//	                   Usage: set [--default] [--state] [arg ...]
	//
	// Empty leaves BuiltinUsage["set"] standing for both spellings.
	SetLongOptionUsage string

	// InvocationOptionRefusalNamesTheBase writes the last element of the
	// word the shell was invoked by, where every other diagnostic about the
	// invocation writes the whole word.
	//
	// ksh93 alone, and it is not a style: the option refusals come from the
	// AST option reader, which carries its own idea of the program's name,
	// while everything else is the shell speaking. Measured 2026-09-16
	// invoking it as `/bin/ksh`:
	//
	//	-o zzznosuch   ksh: zzznosuch: bad option(s)
	//	-Z             ksh: -Z: unknown option
	//	--zzznosuch    ksh: zzznosuch: bad option(s)
	//	/nosuch.sh     /bin/ksh: /nosuch.sh: not found
	//	a directory    /bin/ksh: …: cannot open [Is a directory]
	//	`;;`           /bin/ksh: syntax error at line 1: …
	//
	// So the split is the refusal and not the route: all three option
	// spellings take the base and every other invocation diagnostic takes
	// the path. bash, zsh and dash write the whole word for both.
	//
	// The usage block under the refusal already writes the base in this
	// dialect — InvocationUsage's second verb — so with this set the two
	// lines of one refusal finally name the shell the same way.
	InvocationOptionRefusalNamesTheBase bool

	// InvocationOptionRefusalNamesTheInvocation writes the **whole word the
	// shell was invoked by** in an option refusal at an invocation, where the
	// same shell writes a short name of its own everywhere else.
	//
	// zsh alone, and it is the mirror image of the field above rather than a
	// second spelling of it: one shell shortens the name for this one
	// diagnostic and the other lengthens it. Measured 2026-09-16 invoking
	// zsh 5.9.2 as `/opt/homebrew/bin/zsh`:
	//
	//	-o zzznosuch      /opt/homebrew/bin/zsh: no such option: zzznosuch
	//	--zzznosuch       /opt/homebrew/bin/zsh: no such option: zzznosuch
	//	/nosuch/zz.sh     /opt/homebrew/bin/zsh: can't open input file: …
	//	-u -c '$NOPE'     zsh:1: NOPE: parameter not set
	//
	// So the split is the *route* and not the refusal: everything the shell
	// says before a line is read names the word it was started by, and
	// everything it says about a line it is running names `zsh`. That second
	// name is Diagnostics.SelfName, which this is the exception to — without
	// it the shell answered `zsh: no such option` from a command line that
	// spelled its whole path, which is a shorter name than any route there
	// produces.
	//
	// bash and dash need no bit: neither has a SelfName, so both already
	// write the whole word here and everywhere else.
	InvocationOptionRefusalNamesTheInvocation bool

	// InvocationNameRefusalNamesTheShell reports a refused `set -o` name at
	// an invocation exactly as the builtin would, with the shell's own name
	// standing where the builtin's would:
	//
	//	<shell>: line 0: <shell>: zzznosuch: invalid option name
	//
	// bash alone, and only for the long spelling — its refused *letter* is
	// its command-line parser speaking, with no location and no second name.
	// dash, ksh93 and zsh word both spellings the same way at an invocation:
	// the sentence with nothing naming `set`, after the plain invocation
	// prefix. Measured 2026-09-05.
	InvocationNameRefusalNamesTheShell bool

	// ScriptLocation is Location for a script read from a file, when the two
	// differ. Zero means "the same as Location".
	//
	// **Two shells in the panel differ, not one.** ksh93 is the one this
	// used to name — `ksh -c` names no location at all and `ksh script` says
	// `[2]` — and BusyBox ash does the same thing: measured 2026-09-19,
	// `ash -c 'echo a<newline>cd /zz/nosuch'` writes `/bin/ash: cd: line 1:
	// can't cd to …` with the command string's own count, where the same two
	// lines in a file are `/w/case.sh: cd: line 2: …`. A parse failure splits
	// the same way and more sharply: `ash -c` writes `/bin/ash: syntax
	// error: unexpected "fi"` with **no line at all**, and the file route
	// writes `line 2`.
	//
	// dialect/ash has held LocationLineWord here since the column was
	// written, so the value was right and the sentence counted the panel one
	// short — which is the #3228 reading error rather than a defect.
	ScriptLocation LocationStyle

	// The wording of individual failures. Each is a format string, and empty
	// means the substrate's own — so a dialect states only where it differs,
	// the same way a semantics preset does.
	//
	// These are the failures the panel words differently *for the same
	// diagnosis*. Where a shell reaches a different diagnosis — dash calling
	// `[[ ( x ) ]]` "word unexpected (expecting \")\")" where we say the
	// paren is unexpected — no wording can close the gap, and none is
	// offered here.

	// UnmatchedQuote is a quote the input ran out inside — five verbs,
	// because each dialect names a different part of the same end of file:
	// %[1]s the opener as written, %[2]s the closer that never came,
	// %[3]s the text from the opener to the end of its line, %[4]d the
	// line the opener is on, and %[5]d the line the input ran out on.
	// Empty keeps the substrate's own sentence. The dialect that closes a
	// quote at end of input and runs never reaches this — that is a
	// grammar flag, not a wording.
	UnmatchedQuote string
	// UnmatchedBackquote is the same failure inside `` ` ``, for the one
	// dialect that words the old substitution differently from a quote.
	// Empty falls back to UnmatchedQuote.
	UnmatchedBackquote string
	// UnmatchedCmdSubst is `$(` the input ran out inside. Same verbs.
	UnmatchedCmdSubst string
	// UnmatchedProcSubst is `<(` or `>(` the input ran out inside. Same
	// verbs, and empty falls back to UnmatchedCmdSubst: the parentheses hold
	// a program either way, and three of the four shells that have the
	// construct say about it exactly what they say about `$(`. The fourth
	// reaches a different diagnosis rather than a different sentence — it
	// names the end of file where it names an unmatched parenthesis for
	// `$(` — which is why this is a wording of its own and not an argument
	// the other one takes.
	UnmatchedProcSubst string
	// UnmatchedBraceSubst is `${` the input ran out inside. Same verbs.
	UnmatchedBraceSubst string
	// UnmatchedBraceSubstAtStop is the same failure where the parameter form
	// stopped at a character rather than simply running out — a newline
	// after `${x`, a space after `${x ` — and it takes a sixth verb the
	// others do not: %[6]s is that token, `newline` or the character itself.
	// Empty falls back to UnmatchedBraceSubst.
	//
	// One dialect reaches a different *diagnosis* for the two, which is why
	// this is a wording of its own rather than an argument to the one above.
	// Measured 2026-09-12, `-n` over a two-line script, `env -i` with a
	// scratch HOME:
	//
	//	echo ${ echo hi   ksh93 ``syntax error at line 1: `{' unmatched``
	//	echo ${x          ksh93 ``syntax error at line 1: `newline' unexpected``
	//
	// so the command form and the input simply ending are the unmatched
	// brace, and a parameter form a character stopped is that character
	// standing where it should not. See syntax.Error.BraceNameStop.
	UnmatchedBraceSubstAtStop string
	// RawTextBraceRanOutInTheName is the sentence for a `${` that never
	// closed in text read at expansion time — a here-document's body, a
	// value the `(e)` flag reads again — where the text ran out before an
	// operator: `${`, `${x`, `${#x`, `${(e)x`. Empty keeps the ordinary
	// unterminated wording. Measured 2026-10-02 on zsh 5.9.2: `a='${';
	// : ${(e)a}` and a body holding `${x` are `bad substitution`, where
	// `${x:-` in either is `closing brace expected` and `eval ': ${x'` is
	// `closing brace expected` too — the command line's reader does not
	// part the two (#5138).
	RawTextBraceRanOutInTheName string
	// HeredocBraceRanOutInTheName and HeredocBraceUnclosed are the two
	// sentences for an unterminated `${…}` in a here-document body, which
	// is read at expansion time and refused at the command's line: the
	// first where the expansion stopped before an operator (see
	// syntax.Error.BraceRanOutInTheName), the second where it was reading
	// an operand. Each takes the body's whole text. Measured 2026-10-02 on
	// bash 5.3.20, `cat <<E` over `a ${x b` and `c` is `line 1: a ${x b`,
	// `c`, `: bad substitution`, and over `${x:-y` is `line 1: bad
	// substitution: no closing `}' in` and the body. Empty, the raw-text
	// sentences are used — zsh 5.9.2 writes `bad substitution` and `closing
	// brace expected` there, at the command's line too (#5379).
	HeredocBraceRanOutInTheName string
	HeredocBraceUnclosed        string
	// UnmatchedBraceSubstDropsTheNameNewline reports an unterminated `${x`
	// one line earlier than the input ran out: the newline the parameter
	// name stopped at is not counted.
	//
	// dash alone, and it is the parameter form alone — measured 2026-09-12
	// over a two-line script file whose second line is `echo after`:
	//
	//	echo ${ echo hi   `3: Syntax error: Missing '}'`  — the end of input
	//	echo ${x          `2: Syntax error: Missing '}'`  — a line earlier
	//	echo ${x:-a       `3: Syntax error: Missing '}'`
	//	echo ${#x         `3: Syntax error: Missing '}'`  — the prefix, not
	//	                  the name, so the newline counts
	//	echo ${#          `2: Syntax error: Missing '}'`  — `#` is the name
	//
	// Written without a trailing newline the whole file is a line shorter
	// and so is the answer, which is the same rule seen from the other side:
	// there is no newline after the name to leave out.
	//
	// **Two neighbors are measured and not modeled.** `echo ${x:` is a line
	// early there as well — the colon is an operator the shell has not
	// finished reading, and this counts an operator as read the moment it
	// begins. And the shortening compounds with nesting: `echo ${x` on one
	// line and `echo ${y` on the next is two lines early, so each such
	// newline goes uncounted rather than one of them, where the parser
	// records only the innermost construct's stop.
	UnmatchedBraceSubstDropsTheNameNewline bool
	// UnmatchedNearMaxBytes cuts the quoted text — %[3]s above, the word a
	// construct ran out inside — to at most this many bytes, appending
	// `...` where it is that long or longer. Zero prints the whole of it,
	// which is what the other four dialects want — and for three of those
	// four it is moot as well as right, because only zsh and ksh93 write
	// the quoted text into a wording at all. bash names the delimiter it
	// was looking for rather than the word, and dash and BusyBox ash name
	// neither, so there is nothing for a ceiling to cut.
	//
	// Measured on the one dialect that elides, 2026-09-07, bisected by
	// length: nineteen bytes come back whole, twenty come back with `...`
	// after them although nothing was cut, and everything longer is cut to
	// twenty and marked. So the ellipsis says "twenty or more" rather than
	// "something was removed", and a limit that appended it only when it
	// cut would be wrong on exactly the boundary case.
	//
	// **Bytes, and it cuts between them.** `v=$(echo héllo wörld aaaaaaa`
	// comes back as `v=$(echo hör…` — eighteen characters in twenty bytes
	// — and pushing a multibyte character across the boundary splits it:
	// measured, a word whose twentieth byte begins `é`, `€` or an emoji
	// answers with that character's lead byte alone — 0xC3, 0xE2 or 0xF0 — and the diagnostic is not
	// valid UTF-8. So this is a byte
	// slice and deliberately not a rune-aware one — rounding down to a
	// character boundary would be a nicer diagnostic than the shell's and
	// would not match it.
	UnmatchedNearMaxBytes int

	// NearTextEscapesControlCharacters writes a control character in that
	// quoted text as an escape rather than sending the byte to the terminal.
	//
	// The dialect that quotes text back is the dialect that has to, because a
	// tab in a diagnostic moves the caret and an escape character starts a
	// sequence: a shell that wrote the byte through would let a script's own
	// text repaint the screen it is being complained about on.
	//
	// Measured 2026-09-17 on zsh 5.9.2, `env -i PATH=/usr/bin:/bin LC_ALL=C
	// zsh s.sh` with stdin from /dev/null, one byte at a time inside
	// `v=$(echo<byte>a` and again inside `v=$(echo<byte>a; for)`:
	//
	//	0x09
	//	0x0a

	//	0x00-0x1f otherwise  ^@ … ^_   the byte with 0x40 added
	//	0x7f                 ^?
	//	0x80-0x9f            \M- and then that rule over the low seven bits,
	//	                     so 0x80 is \M-^@, 0x89 is \M-	 and 0x9f is \M-^_
	//	0xa0 and above       the byte, as written
	//
	// So two of the C0 characters have a letter and the rest are caret
	// notation, and the high half is the same rule behind a meta prefix until
	// 0xa0, where it stops — 0xff is written through, which is the row that
	// says the boundary is 0xa0 and not "anything with the top bit set".
	//
	// Both messages that quote text move together, which is measured rather
	// than assumed: a construct the input ran out inside and a substitution
	// body that would not parse each render a tab as `	`.
	//
	// The cut comes first and this comes after it, so the limit counts the
	// bytes of the script and not of the rendering — which is what
	// UnmatchedNearMaxBytes is measured in.
	NearTextEscapesControlCharacters bool
	// UnmatchedArithSubst is `$((` or `$[` the input ran out inside. Same
	// verbs, and both spellings take it: everything about them but the
	// delimiters is one construct, and %[2]s carries which closer never
	// came — `)` for the first and `]` for the second, which is what the
	// dialect that echoes the closer prints for each.
	//
	// Empty falls back to the substrate's own sentence, deliberately not to
	// UnmatchedQuote. An opener with no wording of its own gets the quote's
	// sentence today, and for this one that would be a shell being made to
	// say something about a quote where no quote was written. Every preset
	// in the panel states an answer here, so the fallback is what the core
	// and a new dialect get rather than what any measured shell relies on.
	UnmatchedArithSubst string
	// UnmatchedArithCommand is the `((` of an arithmetic command the input
	// ran out inside, in the dialect that names it apart from the token it
	// was written as. Same verbs. Empty is the quote's sentence with the
	// token, which is what every other dialect says.
	//
	// ksh93u+: measured 2026-10-15 over script files and standard input,
	// `(( 1 +`, `((`, `((1+`, `(( "`, `(( $(echo` and `for (( i=0` are each
	// ``syntax error at line 1: `(' unmatched`` — the one parenthesis, as
	// for `$((` — where `(( ${` names the `{` it ran out in (#6754).
	UnmatchedArithCommand string
	// UnmatchedReportedAtOpener puts an unmatched quote's diagnostic on
	// the line the opener is on rather than the line the input ran out on.
	UnmatchedReportedAtOpener bool
	// CmdSubstUnmatchedAtEnd reports an unmatched `$(` at the line after
	// the input's last, the way UnterminatedEndsOnNextLine does for an
	// open `if` — one dialect answers the two constructs differently,
	// which is why this is its own switch.
	CmdSubstUnmatchedAtEnd bool

	// NoclobberRefusal is the file `set -C` would not overwrite. Two
	// verbs: %[1]s the name as written, %[2]s the errno reason. Empty
	// where the dialect words it as any other failed create.
	NoclobberRefusal string
	// NoclobberRefusalCoversAFailedOpen words an open that failed for a
	// reason of its own as the option's refusal, where the name held
	// something that is not a regular file: a directory, a socket, a
	// dangling symlink, a `/dev/tty` in a session with no controlling
	// terminal. bash, ksh93 and dash report what the open said — `Is a
	// directory` — and zsh reports `file exists` for all of them.
	//
	// Reached only under `set -C`, and only after the exclusive create
	// came back EEXIST and the file turned out not to be regular: see
	// openThroughNoclobber, which is where the panel that settled this is
	// written down. A gate's refusal is never reworded here.
	NoclobberRefusalCoversAFailedOpen bool
	// NoclobberFallbackIsAnOpen words that same second open as an open
	// rather than as a create: dash says `cannot open d: Is a directory`
	// under `set -C` and `cannot create d: Is a directory` for the
	// identical redirection with the option off, where ksh93 says `cannot
	// create` both times. The two shells behave identically; only the verb
	// moves. Reached only on the fallback, so it says nothing about any
	// other failed open.
	NoclobberFallbackIsAnOpen bool

	// SyntaxError wraps a parse failure's own text — the sentence the
	// substrate wrote for a refusal that has no wording of its own. Two
	// verbs: %[1]s the text, %[2]d the line it was refused on.
	//
	// The line is here because one shell carries it *inside* the sentence
	// rather than in the location — `syntax error at line 1: invalid
	// reference list` — which is the same split
	// [Diagnostics.PromptSyntaxUnexpected] exists for, and the reason the
	// verbs are indexed: a dialect that wants only the text writes `%[1]s`
	// and the unused line is silently dropped.
	SyntaxError string

	// PromptSyntaxError is SyntaxError for a line typed at a prompt, where
	// the shell that names the line has none to name.
	PromptSyntaxError string

	// EvalNaming and SourceFileNaming are where the name of borrowed text
	// goes in a diagnostic about it. Two fields because they are two
	// questions, and one shell answers them differently: bash puts a sourced
	// file's path where its own name goes — `./f.sh: line 3: …` — and labels
	// `eval` after its name instead, `bash: eval: line 2: …`.
	EvalNaming       SourceNaming
	SourceFileNaming SourceNaming
	// EvalSourceName is what `eval`'s text is called when it is named. Empty
	// means "eval", which is four of the five; zsh calls it `(eval)`.
	//
	// Measured 2026-09-19 with `eval 'nosuchcmd_zz'` in a script: dash,
	// ksh93 and BusyBox ash all label the frame `eval`, and zsh writes
	// `(eval):1:`. bash names the script rather than the frame on this
	// route, which is EvalNaming above and not this field — the word it
	// uses where it does name one is `eval` too.
	EvalSourceName string
	// SourceFileIsTheBuiltin names the builtin that read a file rather than
	// the file: ksh93 reports `.` where every other column reports the path.
	//
	// Measured 2026-09-19, a sourced file holding a bad arithmetic
	// expression: ksh93 writes `.: line 1:` and the three bash columns, dash,
	// zsh and BusyBox ash all name the sourced file. ksh93 is alone, which is
	// what the field's single true value says.
	SourceFileIsTheBuiltin bool
	// BorrowedTextIsNamedAtRunTime extends the two fields above from a parse
	// failure to a failure while the text is *running*: `dash: 3: ./p.sh:
	// NOPE: parameter not set`, where a shell that leaves this off writes
	// `dash: 3: NOPE: parameter not set` and names nothing.
	//
	// A field of its own rather than the enums answering for themselves,
	// because the enums cannot: SourceAfterLocation is their zero value, so
	// a dialect that has never considered the question — the substrate's own
	// preset, and any dialect written next — would silently acquire dash's
	// answer. It is the same rule Answer follows for a semantics axis:
	// unanswered must not quietly mean one shell's answer.
	//
	// Off is also right rather than merely safe for two of the four. bash
	// and zsh name a sourced file *instead* of the shell, which
	// LocationNamesTheCurrentFile and LocationNamesTheEvalText already do
	// from the location itself — turning this on there would write the name
	// twice. ksh93 is the one that will want it and does not have it yet:
	// that shell renders the whole call stack into the prefix
	// (`./s.sh[2]: .: line 3:`), which is more than a name and is #2461.
	//
	// Where the name goes is still EvalNaming's and SourceFileNaming's to
	// say, and what it is still EvalSourceName's and SourceFileIsTheBuiltin's
	// — this says only that a run-time diagnostic asks them at all.
	BorrowedTextIsNamedAtRunTime bool
	// BorrowedLocation is Location for a diagnostic about borrowed text,
	// when the two differ. Zero means "the same as Location", which is true
	// of four of the five.
	//
	// BusyBox ash is the one that needs it, and the reason is that its two
	// answers are about different things. Its own text carries a line only
	// on the script route — Location and ScriptLocation above — while text
	// it *borrowed* carries one on every route. Measured 2026-09-12,
	// BusyBox v1.37.0, with `p.sh` holding `echo one` and `echo $NOPE`:
	//
	//	ash -c 'set -u; echo $NOPE'      ash: NOPE: parameter not set
	//	ash -c 'set -u; . ./p.sh'        ash: ./p.sh: line 2: NOPE: …
	//	the same two lines on stdin      ash: NOPE: parameter not set
	//	the dot on stdin                 ash: ./p.sh: line 2: NOPE: …
	//	ash -c '. ./bad.sh'              ash: ./bad.sh: line 3: syntax error: …
	//
	// So it is the *text* that is located and not the invocation, and the
	// parse failure in the last row says the same thing as the run-time ones
	// above it. A field of its own rather than reaching for ScriptLocation:
	// the two happen to hold the same style in this shell, and reading one
	// off the other would be an inference no measurement supports.
	BorrowedLocation LocationStyle
	// BorrowedTextRendersTheCallStack writes the whole chain of borrowed
	// texts into the prefix rather than only the innermost one's name:
	// ksh93's `./n.sh[2]: .[2]: .: line 3: NOPE: parameter not set`.
	//
	// Measured 2026-09-12, ksh93u+ 2012-08-01, `env -i PATH=/usr/bin:/bin`
	// with a scratch HOME, over a script file. Six arrangements, and they are
	// one rule rather than six shapes:
	//
	//	s.sh line 2 sources p.sh          ./s.sh[2]: .: line 3: …
	//	t.sh line 1 defines f, f sources  ./t.sh[1]: .: line 3: …
	//	n.sh sources s.sh sources p.sh    ./n.sh[2]: .[2]: .: line 3: …
	//	e.sh line 2 runs a 4-line eval    ./e.sh[2]: eval: line 3: …
	//	bs.sh line 2 sources a bad file   ./bs.sh[2]: .: syntax error at line 2: …
	//	be.sh line 2 evals bad text       ./be.sh[2]: eval: syntax error at line 2: …
	//
	// Read as one rule it is a chain of frames, each written
	// `<name>[<the line in it that entered the next>]: `, with the innermost
	// written differently: `<name>: <the location>: ` for a failure while the
	// text runs, and `<name>: ` for a parse failure, where the message
	// already carries `at line N` and this shell does not say it twice.
	//
	// **A POSIX-form function frame is not a component** — a keyword-defined
	// one is, which is KeywordCallIsACallStackComponent. The `t.sh` row is
	// what says so: a `f() { … }` that sources a file contributes no `f[…]`, and the
	// bracket is the line the `.` was written on — which inside a one-line
	// function is that function's own line. So the chain is over borrowed
	// texts and not over the call stack the name suggests.
	//
	// It needs [Runner.borrowed] and the caller's line beside each entry,
	// which is why it is a Runner rendering rather than something
	// [Diagnostics.prefix] could do: a prefix here is one name and one line,
	// and a chain has nowhere to go in it.
	//
	// Separate from BorrowedTextIsNamedAtRunTime above rather than implied by
	// it: that field turns the *name* on, and turning it on for this shell
	// without the brackets writes `./s.sh: .: line 3:` — closer and still
	// wrong, which a corpus row cannot tell from right (#2461).
	//
	// **The suppression that leaves line 1 unwritten belongs to the first
	// component alone**, which the six rows above cannot see: a script names
	// every line, so only the `-c` route asks. Four more, measured on the
	// same day and the same build (#2417):
	//
	//	-c, eval on line 1, fails on the text's line 1   /bin/ksh: eval: line 1: …
	//	-c, eval on line 2, fails on the text's line 1   /bin/ksh[2]: eval: line 1: …
	//	-c, an eval inside that eval                     /bin/ksh: eval[1]: eval: line 1: …
	//	-c, `cd` failing inside an eval on line 1        /bin/ksh: eval[1]: cd: …
	//
	// So the first component follows [LocationBracketLineAfterFirst] — a
	// bracket once there is a line worth naming — and every component after
	// it names its line however small, which is
	// [Diagnostics.prefixAfterTheFirstFrame]. A rule that suppressed
	// everywhere, or nowhere, gets exactly one of the first three rows right,
	// and no one of them can tell the readings apart alone.
	BorrowedTextRendersTheCallStack bool
	// KeywordCallIsACallStackComponent adds the call of a `function name {
	// … }` body to the chain BorrowedTextRendersTheCallStack writes, as a
	// component of its own: `<name>[<the line in it that entered the
	// next>]: `, and `<name>: line N: ` or `<name>[N]: <builtin>: ` where it
	// is the innermost. A POSIX-form function is still not one — that is the
	// `t.sh` row above. Measured 2026-10-02 on ksh93u+ 2012-08-01 over
	// script files (#5508):
	//
	//	error in keyword f called on line 1           k.sh[1]: f: line 1: …
	//	`cd` failing on line 5 of g → f               m.sh[22]: g[12]: f[5]: cd: …
	//	the same f called from a POSIX h on line 18   m.sh[18]: f[5]: cd: …
	//	keyword f on line 4 sources p.sh from line 2  t1.sh[4]: f[2]: .: line 2: …
	//	f called from an eval's line 1 on line 3      t3.sh[3]: eval[1]: f: line 1: …
	//	an eval on line 3 of f, called on line 7      t4.sh[7]: f[3]: eval: line 2: …
	//	-c, f called on line 1, then on line 2        /bin/ksh: f: line 1: …
	//	                                              /bin/ksh[2]: f[1]: cd: …
	KeywordCallIsACallStackComponent bool
	// UnterminatedEndsOnNextLine puts the end of input on the line after the
	// text rather than on its last: `eval "if"` is line 2 in bash and line 1
	// in the other four. Measured 2026-09-19 over all seven columns — line 2
	// in bash 5.3, bash-as-`sh` and bash 3.2, line 1 in dash, ksh93, zsh and
	// BusyBox ash.
	UnterminatedEndsOnNextLine bool

	// CondOperand is a token standing where a conditional operator wanted a
	// word — `[[ $k == (a|b) ]]` in a dialect with no bare pattern groups,
	// or `[[ -n ]]` with nothing after the operator at all. Four verbs:
	// %[1]s the offending token, %[2]s `unary` or `binary`, %[3]s the
	// operator that was waiting, and %[4]d the line.
	//
	// Empty means the dialect says what it says about any token the grammar
	// did not want — `\`(' unexpected`, with nothing about the condition.
	// bash is the exception and words it as a statement about the operator
	// rather than about the token.
	//
	// BusyBox ash is outside the question rather than inside it with the
	// group, which is what the count here used to hide: `[[` is a builtin
	// there rather than a keyword — see
	// Semantics.UnknownConditionOptionIsAStatus — so nothing is parsing a
	// condition to complain about. Measured 2026-09-21 in the pinned image,
	// `[[ p q ]]` is `q: unknown operand` raised at the run and `[[ -n ]]`
	// is taken in silence.
	CondOperand string

	// ConditionExpected is what one dialect says about a `[[ ]]` whose words
	// it could not read as a condition. One verb: the word it names.
	//
	// The sentence is about the **group** rather than about the token the
	// parser stopped on, and two things follow from that. Which word it
	// names moves with how many there are, and there are *two* sentences —
	// this one and ConditionExpectedPrefixed — with the second word choosing
	// between them.
	//
	// Measured 2026-09-15 on zsh 5.9.2 under `env -i PATH=/usr/bin:/bin`,
	// over `-c`, a script file and standard input alike:
	//
	//	[[ p q ]]              parse error: condition expected: p
	//	[[ p q r ]]            condition expected: q
	//	[[ p q r s ]]          condition expected: p
	//	[[ p q r s t ]]        condition expected: p
	//	[[ p -n q ]]           parse error: condition expected: p
	//	[[ p -n q r ]]         parse error: condition expected: p
	//	[[ p q -n r s ]]       condition expected: p
	//	[[ p "q" r ]]          condition expected: "q"
	//	[[ $u q ]]             parse error: condition expected: $u
	//
	// so: the first word, except for exactly three words where it is the
	// **middle** one; and the prefixed sentence for two words, or wherever
	// the second word is a `-` with at most one character after it. A longer
	// `-word` is a *named* condition and an unknown one is refused by name
	// instead — `[[ p -zz q ]]` is `unknown condition: -zz` — which is why
	// the length is what this turns on rather than a table of operators.
	// `[[ p -Q q ]]` is the row that says so: `-Q` is no condition at all
	// and still draws the prefixed sentence.
	//
	// The word is named as it was **written**, quotes and expansions and all,
	// which is what the last two rows are for: the refusal happens while
	// reading, so there is nothing expanded to name.
	//
	// A `!` in front is not part of the group and neither are the
	// connectives: `[[ ! p q r ]]` and `[[ p && q r s ]]` are the three-word
	// and three-word groups their words say they are. `[[ ( p q r ) ]]` is
	// the same again inside the parentheses.
	//
	// Empty is bash and ksh93, which name the token the parser stopped on and
	// say nothing about conditions — and BusyBox ash, which has no parser to
	// stop here at all, `[[` being a builtin there: `[[ p q ]]` is
	// `q: unknown operand` at the run, measured 2026-09-21 in the pinned
	// image (#2846).
	ConditionExpected string

	// ConditionExpectedPrefixed is the other of that pair — the same
	// sentence behind this dialect's ordinary parse-error lead-in. One verb,
	// the same word. Empty falls back to ConditionExpected, which is what a
	// dialect with one sentence for both would want.
	ConditionExpectedPrefixed string

	// CondSyntaxUnexpected is a token the grammar did not want *inside*
	// `[[ ]]`, where the dialect words it differently from the same token
	// anywhere else. Three verbs, the same as SyntaxUnexpected: %[1]s the
	// token, %[2]s what would have been valid, %[3]d the line.
	//
	// Empty is "whatever it says about any such token", which is three of
	// the four: ksh93's `` `-z' unexpected `` and zsh's ``parse error near
	// `-z'`` are the sentences those shells give a stray token wherever it
	// stands. bash is the exception and drops the words `unexpected token`
	// here — `` syntax error near `-z' `` — which is measurable only
	// because it keeps them everywhere else.
	CondSyntaxUnexpected string

	// CondSyntaxNamesTheTextRead quotes, in CondSyntaxUnexpected, the source
	// text the reader had taken in when it stopped rather than the token it
	// stopped on: `(a` for the `(` of `[[ a == (ab) ]]`, `;` for the `]]`
	// of `[[ -n ]]; echo`. See syntax.Error.CondReadText for the rule and
	// conditions.md for the measurements.
	//
	// bash only. ksh93 and zsh name the token here as they do everywhere.
	CondSyntaxNamesTheTextRead bool

	// SyntaxUnexpectedNamesTheOpener writes the *operator* an unexpected
	// token began with rather than the text it held, where the two differ.
	//
	// One construct differs at all: an arithmetic command standing where the
	// grammar has no command. Measured 2026-09-11 on a script holding `x=1`
	// and `(( 1 )) (( 2 ))`,
	//
	//	bash 5.3   syntax error near unexpected token ` 2 '
	//	zsh 5.9.2  parse error near ` 2 '
	//	ksh93u+    syntax error at line 2: `((' unexpected
	//
	// so two of the three quote the expression with its blanks and ksh93
	// names `((`. bash 3.2 names `(`, which is a third answer and has no
	// dialect here to hold it.
	//
	// A flag rather than a wording because the sentence around it is already
	// SyntaxUnexpected's and only the verb changes; and on the Diagnostics
	// rather than on the parser because both spellings are facts about the
	// token, which is why [syntax.Error] carries both (#2013).
	SyntaxUnexpectedNamesTheOpener bool

	// SyntaxUnexpectedNamesTheDisowningOperatorWithAPipe writes `&|` where a
	// refusal names the operator that backgrounds a command and lets go of
	// it. One dialect has that operator and takes it written two ways —
	// `&!` and `&|` — and names it by the second whichever was written.
	//
	// Measured 2026-09-19 on zsh 5.9.2 from a script file under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C` with standard input on the null device,
	// the operator put where no command can begin:
	//
	//	; &!            parse error near `&|'
	//	; &|            parse error near `&|'
	//	for &!          parse error near `&|'
	//	echo x | &!     parse error near `&|'
	//	( &! )          parse error near `&|'
	//
	// **Only this pair folds**, which is what makes it a flag rather than a
	// table of spellings. Every other operator this dialect has two ways of
	// writing names itself: `;|` is `;|` and not `;;&`, `|&` is `|&`, and
	// the clobbering redirections written with `!` are never named at all —
	// a refusal there falls on the newline after them.
	//
	// And it folds the **operator** and not the characters. A word that
	// happens to be spelled that way is echoed back as written, quotes and
	// all: `for '&!'` is ``parse error near `'&!''`` and `for \&\!` is
	// ``parse error near `\&\!'``. So the fold is gated on the token being
	// an operator, and that pair is the control that says this is a rule
	// about the token rather than about the two bytes.
	//
	// A flag rather than a wording because the sentence around it is
	// SyntaxUnexpected's and only the token changes — the same shape
	// SyntaxUnexpectedNamesTheOpener has (#3747).
	SyntaxUnexpectedNamesTheDisowningOperatorWithAPipe bool

	// SyntaxUnexpectedHereDocumentIsTwoAngles names every refused operator
	// of the here-document family by its first two characters: `<<<` and
	// `<<-` are both written `<<`.
	//
	// ksh93 alone. Measured 2026-10-15 on ksh93u+ 2012-08-01 `-c`:
	//
	//	(( 1 )) <<<x             syntax error at line 1: `<<' unexpected
	//	(( 1 )) <<-E             `<<' unexpected
	//	for <<<x                 `<<' unexpected
	//	case x in <<<x) esac     `<<' unexpected
	//	(( 1 )) >>/dev/null      `>>' unexpected — the other doubled
	//	                         operator names itself
	//
	// Gated on the token being a redirection, so a word spelled `<<<` is
	// still echoed as written.
	SyntaxUnexpectedHereDocumentIsTwoAngles bool

	// SyntaxUnexpectedFdVariable is what a refusal writes where the token it
	// refused is the `{name}` in front of a redirection operator, empty to
	// name the text. ksh93 writes the byte 0x04 between its quotes, whatever
	// the name and whichever operator follows. Measured 2026-10-15 on ksh93u+
	// 2012-08-01, with `od -c` because the byte does not show:
	//
	//	(( 1 )) {v}</dev/null    syntax error at line 1: `\004' unexpected
	//	(( 1 )) {abc}>&-         `\004' unexpected
	//	for {v}</dev/null        `\004' unexpected
	//
	// Where SyntaxUnexpectedIONumberIsItsOperator names the operator
	// instead, the operator wins.
	SyntaxUnexpectedFdVariable string

	// SyntaxUnexpectedIONumberIsItsOperator names a refused IO number by the
	// redirection operator behind it rather than by itself: always for
	// digits, and for a `{name}` only where it stood in a `case` subject or
	// pattern. Measured 2026-10-15, `-c '<program>'`, on zsh 5.9.2 (`-f`)
	// and ksh93u+ 2012-08-01 (#6552):
	//
	//	                          zsh 5.9.2     ksh93u+
	//	for 2>x / select 2<x      `>' / `<'     `>' / `<'
	//	case x in 2>x) esac       `>'           `>'
	//	case x in {v}<x) esac     `<'           `<'
	//	case x in {v}>>x) esac    `>>'          `>>'
	//	case x in {v}<<<x) esac   `<<<'         `<<' (see the field above)
	//	case {v}<x in x) esac     `<'           `<'
	//	for {v}</dev/null         `{v}'         `\004'
	//	f() {v}</dev/null         runs          `\004'
	//	f() 2>&1                  runs          `>&'
	//	for i in a {v}<x; do      `<'           `\004' (the field below)
	//
	// So the two agree on where, and part only on how a `{name}` that is not
	// passed over is written: zsh by its text, ksh93 by the byte in
	// SyntaxUnexpectedFdVariable. bash names the digits — `for 2>x` is
	// ``near unexpected token `2'`` — and a `{name}` by
	// SyntaxUnexpectedFdVariableReadText.
	SyntaxUnexpectedIONumberIsItsOperator bool

	// SyntaxUnexpectedFdVariableInAWordListIsItsOperator widens the rule
	// above, for a `{name}`, from a `case` word to the other lists of words:
	// the item list of a `for` or a `select`, and the elements of an array
	// literal. zsh 5.9.2 does that and ksh93u+ does not, measured 2026-10-15
	// and 2026-10-16 under `-c` and from a script file (#6552, #6790):
	//
	//	                                  zsh 5.9.2   ksh93u+
	//	for i in a {v}<x; do :; done      `<'         `\004'
	//	for i in {v}<x; do :; done        `<'         `\004'
	//	for i in a {v}>>x; do :; done     `>>'        `\004'
	//	select i in a {v}<x; do :; done   `<'         `\004'
	//	for i ({v}<x) :                   `<'         (no such form)
	//	a=({v}>/dev/null)                 `>'         `\004'
	//	a=(x {v}>/dev/null)               `>'         `\004'
	SyntaxUnexpectedFdVariableInAWordListIsItsOperator bool

	// SyntaxUnexpectedFdVariableReadText is the sentence a refused `{name}`
	// in front of a redirection operator is written in, quoting
	// syntax.Error.FdVariableReadText rather than the token, empty for the
	// ordinary sentence. bash writes it without the words "unexpected
	// token", as it does inside `[[ ]]`. Measured 2026-10-15 on bash 5.3.20,
	// `-c '<program>'` and a script file alike:
	//
	//	for {v}</dev/null             syntax error near `{v}<'
	//	for {v}>>x / for {v}<&0       near `{v}>' / near `{v}<'
	//	case x in ({v}>x) esac        near `({v}>'
	//	case x in a|{v}<x) esac       near `|{v}<'
	//	case x in a) ;;{v}<x) esac    near `;{v}<'
	//	case x in a| {v}<x) esac      near `{v}<'
	//	f() {v}</dev/null             near `{v}<'
	//
	// One byte past the name — the operator's first, whatever the operator —
	// and one byte in front of it unless that is a blank or a newline.
	SyntaxUnexpectedFdVariableReadText string

	// FlagGroupNamesTheWordTail writes the rest of the word a refused
	// expansion flag group stands in, rather than the `(` that opened it.
	//
	// One dialect does. It has no flag groups, so `${(U)x}` is a parse-time
	// refusal there, and what it quotes back is everything from the `)` to
	// the end of the *word* — see [syntax.Error.FlagGroupWordTail], where
	// the measurement is. Measured 2026-09-12 on ksh93u+:
	//
	//	ksh   -c 'echo ${(U)x} after'   syntax error at line 1: `x}' unexpected
	//	ksh   -c 'echo ${~x} after'     syntax error at line 1: `~' unexpected
	//
	// The second row is why this is a flag of its own rather than a rule
	// over every `${…}` that shell refuses: `~`, `=`, `^` and `+` each get
	// the one character, and only the group gets the tail.
	//
	// A flag rather than a wording because BadSubstitution's sentence does
	// not change, only which text fills it — the same shape
	// SyntaxUnexpectedNamesTheOpener has. Falls back to the `(` where the
	// word could not be recovered, which is what it said before.
	FlagGroupNamesTheWordTail bool

	// NestedNameIsBlamedOnTheBang writes `!` as the refused token where a
	// `${…}` opened with a second `${` in its name position, in place of the
	// character that really stood there.
	//
	// One dialect does, and the `!` is in no part of the input — which is
	// why this is a flag on the rendering rather than anything the parser
	// could have read off the text. Measured 2026-09-14 on ksh93u+
	// 2012-08-01, which has no nested expansions and refuses every one of
	// them while reading:
	//
	//	echo ${${v}}     syntax error at line 1: `!' unexpected
	//	echo ${#${v}}    the same
	//	echo ${${v}[2]}  the same
	//	echo ${$$}       `$' unexpected — a `$` that is not a `${`
	//	echo ${x${v}}    `$' unexpected — the `${` not in the name position
	//
	// The last two rows are why [syntax.Error.NestedInTheNamePosition] is a
	// fact about *where* the pair stood and not about the characters being
	// present. Every other dialect either has the construct or names the
	// character it read, so the zero value is the rest of the panel.
	//
	// A flag rather than a wording for the reason FlagGroupNamesTheWordTail
	// is one: the sentence around it is SyntaxUnexpected's already and only
	// the text filling it changes.
	NestedNameIsBlamedOnTheBang bool

	// UnexpectedWordNaming is which spelling of a refused *word* this
	// dialect echoes back — see [UnexpectedWordNaming], where the panel is.
	// Zero is the word with its quoting off, which is what the core says and
	// what the one dialect that never names a word here leaves it at.
	UnexpectedWordNaming UnexpectedWordNaming

	// CondSyntaxPreamble is a line one dialect writes *before* that one,
	// naming the construct rather than the token: bash's `syntax error in
	// conditional expression: unexpected token `-z'`. Two verbs: %[1]s the
	// token and %[2]d the line — and the line is the `[[`'s, not the
	// token's, which is why it is a second verb rather than the location
	// the report already carries.
	//
	// Empty means no such line, which is every dialect but one.
	CondSyntaxPreamble string

	// CondTermUndecidedPreamble is that line again for the newline behind a
	// condition term whose first word has been read and whose shape is not
	// yet settled. The same dialect, and a sentence about the operator it
	// was still waiting for rather than about the token it met: measured
	// 2026-09-18 on bash 5.3.20 and 3.2, `[[ y` with the `]]` on the next
	// line is
	//
	//	unexpected token `newline', conditional binary operator expected
	//
	// where `[[ -n x` over the same two lines runs. One verb: %[1]s the
	// token, and %[2]d the line, as above. Empty means the dialect words the
	// position the way it words any other refused token, which is what the
	// column that quotes `` `newline' unexpected `` does (#3627).
	CondTermUndecidedPreamble string

	// CondCommandPreamble is that line again for a token refused where a
	// condition was to **begin** — after the `[[`, after a `!`, after a
	// connective, or just inside a group. One verb: the token, and %[2]d the
	// line, as above.
	//
	// The same dialect, a different sentence, and for the closer itself *no
	// sentence at all*. Measured 2026-09-15 on bash 5.3.15 over `-c`:
	//
	//	[[ ]]      syntax error near `]]' and the echoed line, and nothing else
	//	[[ ! ]]    the same two lines
	//	[[ a && ]] the same two lines
	//	[[ ; ]]    unexpected token `;' in conditional command, then those two
	//	[[ ) ]]    unexpected token `)' in conditional command, then those two
	//	[[ | ]]    unexpected token `|' in conditional command, then those two
	//
	// So the closer standing where a condition should have begun is not an
	// unexpected *token* to this shell — its condition parser reads it as the
	// end and the ordinary grammar refuses it one level out — where any other
	// token is refused inside the condition and named there. Empty means no
	// such line, which is every dialect but one (#2909).
	CondCommandPreamble string

	// CondGroupUnclosed is a line the same dialect writes **once per open
	// `(`** of the condition, between the preamble above and the ordinary
	// sentence. One verb: the closer it was waiting for.
	//
	//	[[ ( ]]        expected `)' / syntax error near `]]'
	//	[[ ( ) ]]      unexpected token `)' … / expected `)' / syntax error near `)'
	//	[[ ( ( ) ) ]]  … / expected `)' / expected `)' / syntax error near `)'
	//
	// Measured with the same run. Empty means no such line.
	CondGroupUnclosed string

	// CondGroupCloserExpected is that group's closer named in the same
	// sentence as the token, for a refusal that happened where the closer
	// was wanted rather than inside one of the group's terms. Two verbs:
	// %[1]s the token the dialect names there and %[2]s the closer.
	//
	//	[[ ((1 -eq 1) ]]   unexpected token `]]', expected `)'
	//	[[ ( -t X          unexpected token `EOF', expected `)'
	//	[[ ( ( -t X        the same, then `expected `)'` for the outer group
	//	[[ -t X            unexpected EOF while looking for `]]'
	//
	// Measured on bash 5.3.20, 2026-09-22. The last row is the control: the
	// same run-out with no group around it takes CondUnterminatedPreamble,
	// which is why this is a field of its own rather than that one reworded.
	// The group named here is **not** also counted among the open ones — see
	// syntax.Error.CondGroupCloserWanted. Empty means no such line, which is
	// every dialect but one.
	CondGroupCloserExpected string

	// CondUnterminatedPreamble is the same idea for a `[[` the input ran
	// out inside of, and the same dialect writes it: `unexpected EOF while
	// looking for `]]'`, again at the `[[`'s line and again in front of the
	// ordinary sentence. Two verbs: %[1]s the closer it was waiting for and
	// %[2]d the line.
	//
	// It is a *second* field rather than the one above because bash writes
	// this line for `[[` and for nothing else: `if`, `for`, `case`, `{` and
	// `(` left open all get one line and it is the ordinary one. Measured.
	CondUnterminatedPreamble string

	// AnonymousFunctionName is what a function with no name is called where
	// one is wanted — a frame, `$0`, a diagnostic. Empty means `(anon)`,
	// which is what the one dialect with the construct says.
	AnonymousFunctionName string

	// SyntaxUnexpected is a token the grammar did not want. Three verbs:
	// %[1]s the token, %[2]s what would have been valid where the parser
	// knows, and %[3]d the line, for the dialect that has no location of its
	// own to put it in.
	SyntaxUnexpected string
	// SyntaxUnexpectedWord is the same for an *ordinary* word, which two
	// dialects refuse to quote: `word unexpected` where a reserved word or an
	// operator is `"fi" unexpected`. Empty means "the same as
	// SyntaxUnexpected", which is bash, ksh93 and zsh.
	//
	// Measured 2026-09-20 across all seven columns over `for do` on one line
	// and `echo tail` on the next: dash writes `Syntax error: word
	// unexpected (expecting "do")` and BusyBox ash writes `syntax error:
	// unexpected word (expecting "do")` — one refusal with the noun on each
	// side of the verb — where bash 5.3, bash-as-`sh` and bash 3.2 name the
	// token `` `echo' ``, ksh93u+ writes `` `echo' unexpected ``, and zsh
	// 5.9.2 takes the header without complaint. dialect/ash has held the
	// wording since the column was written, so the value was right and it
	// was the count that was one short.
	SyntaxUnexpectedWord string
	// SyntaxUnexpectedNewline is the same for the *newline*, which two
	// dialects write differently again and for two different reasons. Same
	// three verbs, and empty means "the same as SyntaxUnexpected", which is
	// bash and ksh93.
	//
	// dash leaves it unquoted, the way it leaves an ordinary word unquoted —
	// `newline unexpected` where an operator or a reserved word is `";;"
	// unexpected` — and zsh spells the token `\n` rather than by name, so
	// what it needs is the same sentence with a different word in it.
	// Measured 2026-09-12 over a script holding `echo a`, `for` and `done`:
	//
	//	dash     <script>: 3: Syntax error: newline unexpected
	//	bash 5.3 <script>: line 2: syntax error near unexpected token `newline'
	//	ksh93    <script>: syntax error at line 3: `newline' unexpected
	//	zsh      <script>:3: parse error near `\n'
	//
	// One field for both, because a sentence naming the token covers a
	// dialect that only wanted to spell it differently (#1364).
	SyntaxUnexpectedNewline string
	// AssignEmptySubscript is what a shell writes about `a[]=v` where the
	// assignment is refused as it runs. One verb: %[1]s the name.
	//
	// Two wordings among the columns that reach it, and neither is the
	// sentence either neighbor writes for the same brackets: bash 5.3.20
	// says `a[]: bad array subscript` here where its *declaration* operand
	// says ``\`a[]': not a valid identifier``, and zsh 5.9.2 says `not an
	// identifier: a[]`, which is the sentence its arithmetic write already
	// uses. Empty is bash's, which is also the substrate's reading of a
	// subscript it could not use.
	//
	// See Semantics.EmptySubscriptToAnAssignment for how much of the program
	// each column gives up behind it (#3949).
	AssignEmptySubscript string
	// EmptyAssignSubscript is what the one grammar that refuses `a[]=v`
	// while reading writes about it. Two verbs: %[1]s the brackets, %[2]d
	// the line.
	//
	// Its own field because the sentence is not the unexpected-token one:
	// ksh93u+ 2012-08-01 writes ``<file>: syntax error at line 2: `[]' empty
	// subscript``, naming the brackets and the *trouble with them* where
	// every other token it did not want ends in `unexpected`. Empty means
	// the substrate's own sentence, which is what the dialects that answer
	// this where the assignment runs leave it as — see
	// [syntax.Dialect.EmptyAssignSubscriptIsASyntaxError] and
	// Semantics.EmptySubscriptToAnAssignment.
	EmptyAssignSubscript string
	// PromptEmptyAssignSubscript is EmptyAssignSubscript for a line typed at
	// a prompt, where that shell drops the line number from the sentence.
	PromptEmptyAssignSubscript string
	// UnexpectedNewlineIsOnTheNextLine puts a refused newline on the line it
	// *ends* rather than on the line it was written at the end of.
	//
	// Three of the four, in the same measurement: dash, ksh93 and zsh answer
	// the script above with 3 and bash with 2, and the split is the same on
	// the `-c` route and wherever in a longer script the newline stands. It
	// is a fact about the token rather than about the failure, so it holds
	// for a `for` whose name is a newline as much as for a token the grammar
	// simply did not want — dash reports `Bad for loop variable` at 3 there
	// too.
	UnexpectedNewlineIsOnTheNextLine bool
	// SyntaxRedirectUnexpected replaces the message where the unexpected
	// token is itself a redirection operator. No verbs.
	//
	// Two dialects, not one. Measured 2026-09-20 across all seven columns
	// over `cat < < x`: dash writes `Syntax error: redirection unexpected`
	// and BusyBox ash writes `syntax error: unexpected redirection` — the
	// same distinction with the words the other way round — where bash 5.3,
	// bash-as-`sh` and bash 3.2 name the token `` `<' `` in their ordinary
	// sentence and so do ksh93u+ and zsh 5.9.2. Empty means the dialect
	// makes no distinction.
	SyntaxRedirectUnexpected string

	// SyntaxExpecting is appended when the parser knows what would have been
	// valid. One verb: that word. Empty means the dialect never says.
	SyntaxExpecting string

	// SyntaxExpectingClass is SyntaxExpecting where the expectation is a
	// *class* of token rather than one spelling — a word of any spelling,
	// where `do` is one word and no other. One verb: the class name. Empty
	// means the dialect words the two alike.
	//
	// The same parting these dialects make on the refused token, made a
	// second time on the expected one: a spelling is quoted and a class is
	// bare. Measured 2026-09-19, script file under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C` with standard input on the null device:
	//
	//	dash 0.5.12   `for in x; do :; done`      word unexpected (expecting "do")
	//	dash 0.5.12   `case ; in x) ;; esac`      ";" unexpected (expecting word)
	//	BusyBox ash   `for in x; do :; done`      unexpected word (expecting "do")
	//	BusyBox ash   `case ; in x) ;; esac`      unexpected ";" (expecting word)
	//
	// See syntax.Error.ExpectedIsAClass, which is what says which of the two
	// the parser recorded.
	SyntaxExpectingClass string

	// SubstitutionBodyExpecting is appended to a token the grammar did not
	// want inside a `$( … )` body, naming the parenthesis that would have
	// closed it. One verb: %[1]s that closer. Empty means the dialect says
	// nothing extra there.
	//
	// bash alone. Measured 2026-09-17, `env -i PATH=/usr/bin:/bin LC_ALL=C`
	// over a script file on bash 5.3.20, each row a body of its own:
	//
	//	v=$(echo hi; ;)            `;' while looking for matching `)'
	//	v=$(for z in 1 2 3; done)  `done' while looking for matching `)'
	//	v=$(} )                    `}' while looking for matching `)'
	//	v=$(esac)                  `esac' while looking for matching `)'
	//	v=$(echo hi; for)          `)' and nothing after it
	//	v=`echo hi; ;`             `;' and nothing after it
	//
	// Two things it is not. It is **not every refusal**: the row where the
	// unexpected token is the closing parenthesis itself writes nothing,
	// because that is the very thing the shell was looking for and it found
	// it. And it is **not both spellings**: the older one is refused with no
	// such clause, which is the same split
	// SubstitutionParseFailureNamesTheConstruct turns on one message over —
	// that spelling's body is read as text and this one's is read while the
	// closer is still being looked for.
	//
	// Its own field rather than SyntaxExpecting, which would have reached
	// every unexpected token the parser knows a follower for and is empty in
	// this dialect for that reason.
	SubstitutionBodyExpecting string

	// UnterminatedSubstitutionIsItsBodysRefusal answers an unclosed `$( … )`
	// whose body holds a token the grammar refused with **that refusal
	// instead of** the unmatched-parenthesis sentence — one message, at the
	// token's own line, with SubstitutionBodyExpecting appended to it.
	//
	// bash alone, and it is the same dialect and the same clause as the
	// closed case: what differs is only whether the closer ever arrived.
	// Measured 2026-09-21 on bash 5.3.20 through `-c`, each body written
	// twice, once closed and once not:
	//
	//	v=$(esac)          line 1: … near `esac' while looking for matching `)'
	//	v=$(esac           line 1: … near `esac' while looking for matching `)'
	//	v=$(echo hi; ;)    line 1: … near `;' while looking for matching `)'
	//	v=$(echo hi; ;     line 1: … near `;' while looking for matching `)'
	//	v=$(done)          line 1: … near `done' while looking for matching `)'
	//	v=$(done           line 1: … near `done' while looking for matching `)'
	//
	// The two columns are identical, which is the finding: this shell
	// answered the left column correctly and the right one with `line 2:
	// unexpected EOF while looking for matching `)'`, because an unclosed
	// span never reaches the expansion route where the closed one is refused.
	//
	// **The discriminator is a body that parses.** `v=$(echo hi` with no
	// closer is the EOF sentence in bash too, so this is the body's refusal
	// where the body has one rather than a new sentence on every unclosed
	// substitution.
	//
	// Distinct from UnterminatedSubstitutionWritesItsBodysRefusal, which is
	// zsh's and writes the body's refusal as a *first* message with the
	// quote's own still behind it. Here there is no second message at all.
	UnterminatedSubstitutionIsItsBodysRefusal bool

	// ForName is a `for` whose variable is not one. Two verbs: %[1]s the word
	// as written and %[2]d the line, for the dialect that carries its own.
	ForName string
	// ForNameStatus is what that reports, where it is not this dialect's
	// ordinary syntax-error status. Two of the four report 1 for it and
	// their syntax errors are 2 and 3 — so a refusal that is a parse failure
	// by every other measure carries a different number. Zero means the
	// syntax-error status.
	ForNameStatus int

	// HeredocOutsideSubstitution is what a here-document opened inside a
	// `$( )` or `${ ; }` whose body is not inside it says. Two verbs: %[1]s
	// the operator with its delimiter, quoting off, and %[2]d the line the
	// operator is on.
	//
	// Empty leaves the substrate's own sentence, which is what the four
	// columns that accept the shape would say if they ever raised it — and
	// they never do, the refusal being one dialect's. See
	// syntax.Dialect.HeredocBodyMustBeInsideTheSubstitution.
	HeredocOutsideSubstitution string
	// HeredocCountExceeded is more here-documents on one command than this
	// dialect carries. No verbs: the one shell with a bound names no token.
	//
	// Empty leaves the substrate's own sentence, which is what a dialect with no
	// bound would say if it ever raised this — and none of them does, the bound
	// being one shell's. See syntax.Dialect.HeredocMax.
	HeredocCountExceeded string
	// PromptHeredocOutsideSubstitution is the same sentence for a person at a
	// prompt, where a line number is not a thing to name.
	PromptHeredocOutsideSubstitution string

	// ForArithHeader is a C-style `for` header that does not hold the two
	// separators its three expressions are parted by — `for (())`,
	// `for ((;))`, `for ((i=0))`, `for ((1;2))`. Three verbs: %[1]s the last
	// part of the header trimmed, %[2]s the header as written with its
	// parentheses, %[3]d the line the header opens on.
	//
	// Every shell in the panel refuses it and each says something different:
	// a sentence about the expression that was not there, a complaint about
	// the closer, or the text of the last part. Empty falls back to the
	// substrate's own sentence (#2225).
	ForArithHeader string
	// ForArithHeaderNoPart is the same refusal where the last part is empty,
	// for the dialect that names that part and so has nothing to name:
	// `for ((;))` is a bare `parse error` in zsh where `for ((;2))` is
	// `parse error near `2'`. Empty means the dialect says the same either
	// way.
	//
	// Measured 2026-09-19, both headers through `-c`, all seven columns, and
	// the panel does not divide into four of anything:
	//
	//	bash 5.3, as `sh`, 3.2   `arithmetic expression required` either way
	//	zsh 5.9.2                the two sentences above — the one that parts
	//	dash, BusyBox ash        no C-style `for` at all: `Bad for loop
	//	                         variable`, so neither header is reached
	//	ksh93u+ 2012-08-01       `for ((;2))` is a syntax error and
	//	                         `for ((;))` **faults** — `Memory fault`,
	//	                         status 267 through the harness
	//
	// So two columns never arrive and one has no answer to give, which is
	// three columns that are not "says the same either way" and are not the
	// dissenter either. The old count folded all of that into one number.
	ForArithHeaderNoPart string
	// ForArithSeparator is a C-style `for` header with *more* than two
	// separators, in a dialect that refuses one — see
	// syntax.Dialect.ForArithExtraSeparators for the two that do not. The
	// same three verbs.
	//
	// A field of its own rather than a shape of ForArithHeader because the
	// one dialect that refuses both words them apart: `` `;' unexpected ``
	// here against `arithmetic expression required` there.
	ForArithSeparator string
	// ForArithHeaderEcho is the second line written under either of those
	// two, for the dialect that echoes something after a parse failure.
	// One verb: %[1]s the header as written.
	//
	// Not the offending *line*, which is what EchoesTheOffendingLine writes
	// everywhere else: bash answers `for ((;;;)); do :; done` with
	// ``syntax error: `((;;;))'`` on its second line — the header alone,
	// under a repeat of the sentence's opening words — and answers a header
	// written over four lines with all four of them. Empty means no second
	// line, which is every other column.
	//
	// Measured 2026-09-20 across all seven columns over `for ((;;;)); do :;
	// done`: bash 5.3, bash-as-`sh` and bash 3.2 write the second line;
	// ksh93u+ answers `;: arithmetic syntax error` and zsh 5.9.2 `bad math
	// expression: illegal character: ;`, each on one line; and dash and
	// BusyBox ash have no C-style `for` at all, refusing the header as a bad
	// loop variable, so neither reaches the field.
	ForArithHeaderEcho string

	// Unterminated is input that ran out with a construct still open, and it
	// is four verbs because the panel names four different parts of that one
	// state rather than wording a shared diagnosis four ways:
	//
	//	%[1]s  the construct — `if`, `for`, `case`, `{`
	//	%[2]d  the line the construct began on
	//	%[3]s  the innermost unclosed keyword, `then` inside an `if`
	//	%[4]s  the word that would have closed it, `fi`
	//	%[5]s  the last token before the input ran out
	//	%[6]d  the line the failure is on, for a dialect that has no location
	//	       of its own to put it in
	//
	// bash names the first two, ksh93 the third, dash the fourth and zsh the
	// fifth. Empty means the substrate's own, which names the construct.
	Unterminated string
	// UnterminatedNoConstruct is the same state with *nothing* open to name:
	// `f()` given no body at all, where the parens have already closed.
	//
	// Its own wording because the dialect that names the construct has to say
	// something when there is no construct, and what it says is a shorter
	// sentence rather than the same one with a hole in it. The dialects whose
	// wording never mentioned a construct leave this empty and keep the
	// sentence they already have.
	UnterminatedNoConstruct string
	// UnterminatedExpectingAClass is the same state where what would have
	// stood there is a *class* of token rather than one spelling — the
	// quoting the dialect puts around `%[4]s` in Unterminated is what parts
	// them, so it is a whole second wording rather than a suffix. Same
	// verbs. Empty means the dialect words the two alike, which is every
	// column that does not print an expectation at all.
	//
	// Measured 2026-09-19, script files under `env -i PATH=/usr/bin:/bin
	// LC_ALL=C` with standard input on the null device. dash 0.5.12 answers
	// a file holding `case` and no final newline with `end of file
	// unexpected (expecting word)`, where an unclosed `case x in` is `end of
	// file unexpected (expecting ")")`; BusyBox ash 1.37.0 says the same two
	// in its own word order. See syntax.Error.ExpectedIsAClass.
	UnterminatedExpectingAClass string
	// BadSubstitution replaces a parse failure inside `${ }` entirely. No
	// verbs: no shell in the panel says which operator was wrong.
	BadSubstitution string
	// BadSubstitutionAtRun words the *deferred* report — an expansion the
	// grammar marked bad and the run then reached. One verb: the inside of
	// the braces as written. Only a dialect whose parse-time wording is not
	// a runtime one needs it: ksh93 refuses `${x ~}` while reading with a
	// syntax error and reports the `@` family it defers as
	// `${x@j}: bad substitution` when reached. Empty falls back to
	// BadSubstitution, which is a runtime wording everywhere else.
	BadSubstitutionAtRun string
	// BadSubstitutionIsLocatedAtTheReader places the run-time report at the
	// line the reader had reached when it handed over the command being run
	// at the top of the script, rather than at the line the command began
	// on: the line after it when a newline ended what was read, and the last
	// line where the input ran out. A function body's report is placed at
	// the line its *call* was read to, and so is a substitution's.
	//
	// BusyBox ash alone. Measured 2026-10-04 in the pinned image over script
	// files, each failing on `${a[1]}`: `echo one⏎echo ${a[1]}⏎echo two`
	// prints `one` and is `line 3`; the same with no newline after the last
	// line is the last line; `if true; then⏎ echo ${a[1]}⏎fi⏎` is `line 4`;
	// a body `f() { echo ${a[1]}; }` on line 1 called from line 3 is `line
	// 4`; `x=$(echo ${a[1]})⏎:` is `line 2`; and `nosuch; echo ${a[1]}` on
	// line 2 writes `line 2: nosuch: not found` and then `line 3` for this
	// one, which is the control that says it is this report's own place and
	// not the command's (#5723).
	BadSubstitutionIsLocatedAtTheReader bool
	// BadSubstitutionNames is what the verb above is filled with. The
	// default names the expansion; two dialects name the *word* it sits in
	// and do not agree on how much of a word counts, which is why this is
	// three answers and not a flag.
	BadSubstitutionNames BadSubstitutionSubject
	// BadSubstitutionRunIsListed prints the run NamesTheQuotingRun names
	// the way the shell lists a function — `${v}` keeps its braces, a
	// `$'\e'` is written as its value in single quotes, and a `$( … )` is
	// laid out again — rather than as the substrate prints a word. Measured
	// 2026-10-04 on bash 5.3.20: `"${v}${x@Z}"` names `${v}${x@Z}`, and
	// `"$(a >/dev/null;b)${x@Z}"` names `$(a > /dev/null; b)${x@Z}`, the
	// same text `declare -f` lists for that word. See docs/spec/grammar/
	// parameter-expansion.md.
	BadSubstitutionRunIsListed bool
	// BadSubstitutionInArithmeticNamesTheExpression names an expansion
	// refused while an arithmetic expansion's text is being substituted by
	// that expression's text, blanks and all, rather than by the word around
	// it: `"[$(( ${x@Z} + 1 ))]"` is ` ${x@Z} + 1 : bad substitution` on bash
	// 5.3.20, measured 2026-10-04.
	BadSubstitutionInArithmeticNamesTheExpression bool
	// ExpansionFlagsError is a character a parenthesized expansion-flag
	// group could not carry, reported when the expansion is reached. Two
	// verbs: the 1-based position counted from the `$`, and the whole
	// `${…}` text. Only the dialect whose grammar has the group can reach
	// it, and that dialect's own wording is the fallback.
	ExpansionFlagsError string
	// NotFound is a command name that resolved to nothing. One verb: the
	// name.
	NotFound string

	// The four sentences a restricted shell refuses with. Only a dialect
	// whose Semantics.SetHasTheRestrictedLetter is Yes can reach any of
	// them, so the fallbacks are the one measured shell's; see
	// interp/restricted.go for the nine sites and for what each was
	// measured doing.
	//
	// Four and not one, because the four name different things and a script
	// reads which: the builtin alone, the builtin and the operand it
	// objected to, the command word, and the redirection's target.

	// Restricted refuses a whole builtin — `cd`, `exec`, `enable`. One verb:
	// the builtin's name.
	Restricted string
	// RestrictedOperand refuses one word of an otherwise ordinary command —
	// `command -p`, `. /etc/profile`, `hash -p /bin/ls`. Two verbs: the
	// builtin's name and the word it refused.
	RestrictedOperand string
	// RestrictedCommandName refuses a command word with a path separator in
	// it, before any search for it happens. One verb: the word as written.
	RestrictedCommandName string
	// RestrictedRedirect refuses a redirection that would open a file to
	// write. One verb: the target word as written, not the path it resolves
	// to.
	RestrictedRedirect string
	// RestrictedHashNotFound is a command-hash entry whose path is a bare
	// name that nothing on PATH answers to, written by the *parameter*
	// spelling of the hash and therefore naming no builtin. One verb: the
	// path as written.
	//
	// The builtin spelling of the same refusal is [HashNotFound], which is
	// the same sentence with `hash` in front of it. Two fields because the
	// two routes really differ — see Runner.restrictedHashEntry, where the
	// statuses differ too.
	RestrictedHashNotFound string
	// RestrictedHashPath is the dialect whose restricted mode refuses every
	// command-hash or named-directory entry written by hand, with no slash
	// test and no search behind it. One verb: the path. Measured 2026-10-02
	// on zsh 5.9.2: `hash ls=zz`, `hash ls=/bin/ls` and `hash -d foo=/tmp`
	// are each `restricted: <path>` at 1, and `commands[ls]=zz` the same
	// sentence at an assignment's 0. Empty is the other two shells' reading,
	// where the slash and the search decide — see Runner.restrictedHashEntry.
	RestrictedHashPath string
	// OptionLetterEchoedWithAMinus spells a refused `set` letter with a `-`
	// whichever way the script asked for it. Measured 2026-10-02 on zsh
	// 5.9.2: `set +r` in a restricted shell and `set +i` in an interactive
	// one are `can't change option: -r` and `-i` (#5155).
	OptionLetterEchoedWithAMinus bool
	// RestrictedVariableNamesTheBuiltin keeps a declaration builtin in the
	// location of RestrictedVariable's refusal. Measured 2026-10-02: zsh
	// 5.9.2 writes `zsh:typeset:1: PATH: restricted` and `zsh:export:1:
	// UID: restricted`, where ksh93u+ writes `<script>: line 2: PATH:
	// restricted` for the same `typeset PATH=/x` (#5155).
	RestrictedVariableNamesTheBuiltin bool
	// RestrictedVariable refuses an assignment to a name the mode froze, in a
	// dialect that words it apart from an ordinary readonly's refusal. One
	// verb: the name.
	//
	// Empty is the reading of the shell whose mode makes the names genuinely
	// readonly, where the readonly sentence *is* the answer — see
	// Semantics.RestrictedFreezeIsAReadonly, which is asked first and decides
	// whether this field is read at all.
	RestrictedVariable string
	// RestrictedUnset refuses `unset` of a name the mode froze, in the same
	// dialect and for the same reason. One verb: the name.
	//
	// A field of its own rather than RestrictedVariable reused, for the reason
	// [UnsetReadonly] is one beside [ReadonlyVariable]: the shell that words
	// these apart names the builtin in one sentence and not in the other —
	// `PATH: restricted` from an assignment and `unset: PATH: restricted` from
	// `unset`, measured on ksh93u+.
	RestrictedUnset string
	// RestrictedExec refuses `exec cmd`. Two verbs: the builtin's name and the
	// command word, and a dialect may use either or both — one of the two
	// shells with the mode names the command and one does not. Measured:
	// `exec echo hi` is `exec: restricted` in bash and `exec: echo:
	// restricted` in ksh93.
	//
	// Empty is bash's, which names the builtin alone.
	RestrictedExec string
	// ExecRequiresACommand, ExecFlagRequiresAParameter and ExecUnknownFlag
	// are the sentences Semantics.ExecOptionsRequireACommand writes: an
	// `exec` of options alone, one whose `-a` took the last word as its
	// name, and a letter `exec` has not got. The letter is the argument of
	// the last two. See interp/execwithoutacommand.go.
	ExecRequiresACommand       string
	ExecFlagRequiresAParameter string
	ExecUnknownFlag            string
	// RestrictedCommandOption refuses `command -p`. Three verbs: the builtin's
	// name, the letter and the command word, in that order, and again a
	// dialect may use any — bash writes `command: -p: restricted`, ksh93
	// writes `-p: restricted` and zsh `echo: restricted`.
	//
	// Empty is bash's.
	RestrictedCommandOption string
	// SetArrayNeedsAName is what `set -A` with nothing after it says, where
	// the dialect refuses it. One verb: the letter as written, `-A` or `+A`.
	//
	// Empty means the dialect answers a missing name with a *listing* of the
	// arrays it has — zsh, measured — which this engine does not build, so
	// the listing is named as missing instead. The two are not one refusal
	// with two wordings: one shell is telling the script it left an operand
	// out and the other is being asked a question it would have answered.
	SetArrayNeedsAName string

	// BadNameRefusalHidesTheBuiltin names the builtins whose bad-name
	// refusal does *not* carry the builtin in its location, in a dialect
	// that otherwise puts it there.
	//
	// zsh is the dialect and `set` is the builtin: `set -A 1v q` is
	// `<script>:1: not an identifier: 1v` where `unset 1x` and `typeset 1w`
	// from the same shell are `<script>:unset:1:` and `<script>:typeset:1:`.
	// The same shape SubscriptRefusalNamesBuiltin has, and a set for the
	// same reason — the sentence and the location are decided separately and
	// this builtin is where they part.
	BadNameRefusalHidesTheBuiltin map[string]bool

	// BadNameRefusalOmitsTheLine names the builtins whose bad-name refusal
	// drops the *line number* from its location, in a dialect that writes
	// one everywhere else.
	//
	// ksh93 and `getopts`: measured 2026-09-18, `getopts x 1bad -x` is
	// `<file>: 1bad: invalid variable name` where `unset 1bad` two lines
	// away is `<file>[N]: unset: 1bad: invalid variable name`, and the same
	// pair under `-c` is `/bin/ksh: 1bad: …` against `/bin/ksh: unset: …`.
	// So the file half is the ordinary one and the count is what goes,
	// which is why this is not BuiltinBadNameNamesTheShellAlone — that
	// writes the name the shell was invoked by, and this shell writes the
	// script's (#3555).
	//
	// A set, like the two beside it, because the sentence, the builtin in
	// the location and the line are three separate decisions and this
	// builtin is where the third one parts.
	BadNameRefusalOmitsTheLine map[string]bool

	// FunctionDefinitionRefusalIsLocatedWhereTheShellWasReading puts a
	// function definition's own runtime complaints at the line the shell's own
	// counter stands on rather than at the line the name was written on.
	//
	// bash, and it is the three refusals a definition raises — a special
	// builtin's name in POSIX mode, a redefinition of a frozen name, and a
	// name the shell will not bind. All three answer identically, so it is the
	// definition command and not one message.
	//
	// **It is not simply the definition's end**, which is what this field said
	// while it was called FunctionDefinitionIsLocatedAtItsEnd: that reading was
	// measured over five shapes that are all one definition alone as a
	// top-level statement, where the definition's end and the statement's end
	// are the same line. They come apart, and so do two other terms — see
	// [Runner.functionDefinitionRefusalLine], which carries the 49 shapes and
	// the controls (#4174).
	//
	// **Only bash reaches the question**, which is why this is a Diagnostics
	// field rather than an axis with four answers: dash and ksh93 refuse a
	// definition whose name is not a name while *reading* the file, so their
	// complaint is a syntax error located where the read stopped, and zsh binds
	// the name without complaint. A dialect that leaves this false keeps the
	// definition's own start, which is where every other command's diagnostic
	// is located.
	FunctionDefinitionRefusalIsLocatedWhereTheShellWasReading bool

	// SelectNameIsLocatedAtTheReader puts a `select` clause's refused-name
	// complaint where the shell's *reader* stands rather than at the clause
	// that raised it.
	//
	// bash, and the `select` spelling alone: the `for` spelling is located
	// at its own clause in the same shell, which is what makes this a fact
	// about one construct rather than about the diagnostic. Measured
	// 2026-09-22 on bash 5.3.20 from script files, `select $1 in a b c ; do
	// echo $REPLY ; done` with `$1` unset and stdin closed:
	//
	//	where it stands                             reported at
	//	alone on one top-level line                 that line
	//	spread over two top-level lines             the second — the clause's last
	//	inside a top-level `{ }`, `if` or `while`   that statement's last line
	//	inside a function, anywhere in the body     the body's first line
	//	inside a `for`, at any depth                the `for` clause's first line
	//
	// Two `{ }` nested inside a function body still report the body's first
	// line, and a `for` inside a function reports the `for` — so the last
	// two rows are a stack and not a pair of special cases.
	//
	// **Every row is the same rule**: bash reads a whole top-level command
	// before running any of it, so its line counter sits at the end of what
	// it read; entering a function moves the counter to the body's first
	// line, and running a `for` moves it to that clause's; and `select`,
	// unlike `for`, does not move it at all, so its refusal quotes whatever
	// the last of those left. See [Runner.readersLine] for the three places
	// this tree keeps the same number.
	//
	// Only bash reaches the question: the shells that check a loop
	// variable's name while *parsing* never build a clause to run, and the
	// one that binds the word without complaint says nothing (#4166).
	SelectNameIsLocatedAtTheReader bool

	// InconsistentType is what a declaration says when the plain word it was
	// given is assigned over a name whose cell is really holding an array or
	// a keyed table. One verb: the name.
	//
	// The builtin is named in the *location* rather than in the sentence,
	// which is where the one dialect with the refusal puts it:
	// `zsh:typeset:1: b: inconsistent type for assignment`, and
	// `f:readonly: b: …` from inside a function.
	//
	// Empty means the dialect does not refuse the line at all, which is what
	// ScalarOverACompoundIsAnInconsistentType answers — the wording exists
	// only for the dialect that says yes.
	InconsistentType string
	// TypeLetterOverAHeldName is what a declaration says when a numeric type
	// letter is written beside an array literal over a name that **already
	// holds** a value that is not an array, in the cell the declaration
	// lands on. One verb: the name.
	//
	// The same refusal as the unset name's InconsistentType, and the shell
	// with both picks the sentence by whether the name is set before the line
	// runs — not by whether it is readonly. Measured 2026-10-15 on zsh 5.9.2,
	// `-f`, `env -i PATH=/usr/bin:/bin`:
	//
	//	typeset -i v=(x)                      v: inconsistent type for assignment
	//	v=1; typeset -i v=(x)                 v: can't assign array value to non-array
	//	typeset -r v=1; typeset -i v=(x)      the same
	//	v=; typeset -i v=(x)                  the same — set, however empty
	//	v=1; unset v; typeset -i v=(x)        inconsistent type for assignment
	//	v=(a); typeset -i v=(x)               the same — an array is held
	//	v=1; f(){ typeset -i v=(x); }; f      the same — a fresh local holds nothing
	//	v=1; f(){ typeset -gi v=(x); }; f     can't assign array value to non-array
	//
	// The builtin is named in the location, as InconsistentType's is. Empty
	// falls back to InconsistentType, so a dialect that has measured one
	// sentence keeps it (#6566).
	TypeLetterOverAHeldName string

	// ReadonlyVariableInDeclaration replaces it when the assignment was made
	// through a declaration utility. Two verbs: the name and the builtin.
	//
	// dash alone puts the builtin in front of the sentence —
	// `export: x: is read only` — where its plain form says only the name.
	//
	// Measured 2026-09-20 across all seven columns, `readonly q=1` and then
	// each spelling of a second assignment:
	//
	//	                   readonly q=2         export q=3           q=4
	//	bash 5.3, bash-    q: readonly variable q: readonly variable same
	//	  as-`sh`, 3.2       (and `typeset q=2` is `typeset: q: readonly
	//	                     variable` — the declaration utility proper is
	//	                     the one spelling bash names)
	//	dash               readonly: q: is …    export: q: is …      q: is …
	//	BusyBox ash        readonly: line 2:    export: line 2:      line 2:
	//	ksh93u+            q: is read only      q: is read only      same
	//	zsh 5.9.2          read-only variable: q, for every spelling
	//
	// So two columns name the builtin and they name it in different places:
	// dash in the sentence, which is this field, and BusyBox ash in its
	// *location*, which is BuiltinLocation and leaves its wording here the
	// plain one. zsh is the single column with nothing to replace, and it
	// is the only dialect that leaves this empty.
	//
	// Empty leaves the wording below standing for both, which is what a
	// dialect that words the two alike wants.
	ReadonlyVariableInDeclaration string
	// ReadonlyVariableInRead replaces that again for `read`, in the one
	// dialect that words its own refusal differently from every other
	// builtin's: ksh93 writes `read: warning: q: is read only`, and the word
	// `warning` is the tell that this is not the fatal refusal an assignment
	// to a readonly name is in the same shell. It is the only builtin
	// diagnostic in the panel that calls itself one.
	//
	// Two verbs, the same pair ReadonlyVariableInDeclaration takes: the name,
	// then the builtin. Empty falls back to that field, which is what the
	// other three columns want — dash and BusyBox ash word `read` exactly as
	// they word `export`, and bash names no builtin here at all (#3208).
	ReadonlyVariableInRead string
	// ReadonlyVariableInReadArray replaces ReadonlyVariableInRead where the
	// refused name is the one `read -A` fills. ksh93 calls the scalar refusal
	// a warning and drops the word for the array: measured 2026-10-16 on
	// ksh93u+, `typeset -r v; read -A v <<< x` is `read: v: is read only` at
	// 1, where `read v <<< x` is `read: warning: v: is read only` at 1. The
	// status and the carrying-on are the same, so only the sentence moves.
	// The same two verbs; empty falls back to ReadonlyVariableInRead (#6811).
	ReadonlyVariableInReadArray string
	// ReadonlyRefusalInAnOperandsSubscriptNamesTheBuiltin names the builtin,
	// in the sentence and in its location, when the store refused is one
	// made inside the subscript of that builtin's operand: `r=5` in `read
	// "x[r=5]"` over a frozen `r`. The wording is ReadonlyVariableInDeclaration
	// with the builtin as its second verb, never ReadonlyVariableInRead.
	//
	// Measured 2026-12-25, `readonly r=1` first, `-c` and a script file:
	//
	//	                        ksh93u+                      bash 5.3.20, zsh 5.9.3
	//	read "x[r=5]" <<< v     [2]: read: r: is read only   the bare refusal
	//	read -A "x[r=5]" <<< v  [2]: read: r: is read only   -
	//	typeset "x[r=5]=v"      [2]: typeset: r: is read only the bare refusal
	//	export, readonly        the same, each naming itself -
	//	x[r=5]=v                line 2: r: is read only       the bare refusal
	//
	// So the operand decides, holding the store fixed: the same `r=5` in
	// an assignment's subscript names nothing, and in ksh93u+ the builtin is
	// named even where its own refusal of a frozen operand is worded apart
	// — `read r` is `read: warning: r: is read only` — or not named at all
	// — `typeset r=2` is `r: is read only`. bash names `declare` for a
	// frozen operand and still writes the bare refusal here. dash and
	// BusyBox ash have no such subscript (#7628).
	ReadonlyRefusalInAnOperandsSubscriptNamesTheBuiltin bool
	// FrozenElementRefusalNamesTheElement names the element, rather than the
	// array, in the refusal of three writes to a frozen name, and only those
	// three. Measured 2026-10-16 on ksh93u+ 2012-08-01, `-c`:
	//
	//	typeset -A a; readonly a; read 'a["p q"]'   read: warning: a["p q"]: is read only
	//	  ... read -A 'a[k]'                        read: a[k]: is read only
	//	  ... read x 'a[k]'                         read: warning: a: is read only
	//	k='p q'; ... a[$k]=(p)                      a[p q]: is read only
	//	readonly r; r[1+1][2]=z                     r[2]: is read only
	//	typeset -A r; readonly r; r[$k][2]=z        r[p q]: is read only
	//	  ... a[k]=p, a[k]+=p, typeset a[k]=p        a: is read only
	//	b=(1 2); readonly b; read 'b[1]'            read: warning: b: is read only
	//
	// So `read`'s *first* name, when it is a table's element, is named as the
	// operand was written; an element literal under a table's key is named
	// with the key it came to; and a chained write is named by its first
	// subscript as it resolved, whatever the root. A scalar element write,
	// a later `read` name and an indexed `read` operand keep the array's name
	// (#6734, #6774, #6775).
	FrozenElementRefusalNamesTheElement bool
	// ReadonlyRefusalNamesBuiltin is which declaration builtins use that
	// wording. Empty means none, and the wording is then never reached.
	//
	// A set rather than a flag because one dialect answers it per builtin:
	// bash writes `declare: r: readonly variable` and `typeset: …` and
	// leaves the name out of `export: …` and `readonly: …`, which are the
	// two spellings POSIX has. dash names both of the two it has. zsh names
	// none.
	//
	// ksh93 names all three of its declaration words, and it looked for a
	// long time as though it named none, because the refusal it was measured
	// with is not the utility's: `readonly b=1; typeset b=2` is `b: is read
	// only`, and that operand is an assignment word the shell stores before
	// the utility runs — see Semantics.DeclarationOperandsAreStoredInTurn —
	// so its refusal is raised with no builtin running at all. An operand the
	// utility reads itself is refused by the utility and named: measured
	// 2026-10-31 on ksh93u+, `typeset -A a; readonly a; typeset 'a[k]=1'` is
	// `typeset: a: is read only`, and `export` and `readonly` the same. The
	// empty-key warning a store makes is spoken by the same set — see
	// EmptyTableKeyTraced (#7188).
	ReadonlyRefusalNamesBuiltin map[string]bool
	// GetoptsRefusalNamesTheScript writes `$0` where the builtin's name goes
	// when `getopts` refuses one of its names — a freeze, or a value a typed
	// name will not take — keeping the builtin's location. Measured
	// 2026-10-15 on ksh93u+, `readonly o; getopts x o -x` in a script `w1.sh`
	// is `w1.sh[1]: w1.sh: o: is read only`, `-c` writes `ksh: ksh: o: …`,
	// and inside `function f` it is `f[1]: f: o: …`, `$0` being the
	// function's name there. Needs "getopts" in ReadonlyRefusalNamesBuiltin,
	// which puts the builtin's name in front for this to replace.
	//
	// Where BorrowedTextRendersTheCallStack writes a chain, it is the chain's
	// innermost frame rather than `$0`: `eval[1]: eval: o: …` inside an
	// `eval` and `.[1]: .: o: …` inside a `.` (#6632).
	GetoptsRefusalNamesTheScript bool
	// LiteralOperandAfterADeclarationIsLocatedUnderTheCall puts the
	// *enclosing function's* name where a builtin's would go, for the one
	// operand assignment that runs after its builtin has already returned.
	//
	// A container letter over an array literal is the shape: `readonly -a
	// a=(1)` has to record the letter before the literal is stored, or the
	// value lands as whatever kind it looks like and the letter then meets a
	// name of the other kind — see Runner.containerLetterOverALiteral, which
	// is the same predicate that orders the two halves. So the store happens
	// *after* the builtin, with nothing left speaking, and a refusal it
	// raises is located under whatever call the shell is inside.
	//
	// Measured 2026-09-23 on bash 5.3.20, each with `declare -air a=(1)`
	// already standing and the refusal reported at status 0:
	//
	//	                            top level         inside `g() { … }`
	//	readonly a=(1)              a: readonly …     a: readonly …
	//	readonly -- a=(1)           a: readonly …     a: readonly …
	//	readonly -p a=(1)           a: readonly …     a: readonly …
	//	readonly -a a=(1)           a: readonly …     g: a: readonly …
	//	readonly -A a=(1)           a: readonly …     g: a: readonly …
	//	export   -a a=(1)           a: readonly …     g: a: readonly …
	//	readonly -a a=1             readonly: a: …    readonly: a: …
	//	readonly -a a="1"           readonly: a: …    readonly: a: …
	//
	// Three things are pinned by that table and each of them matters. The
	// letter is what moves it, which is why this is not simply "a refusal
	// inside a function names the function". A *scalar* operand under the
	// same letter names the builtin instead, because that store is the
	// builtin's own. And the top level answers with no name at all rather
	// than the script's, which is what makes this the enclosing **call**
	// rather than a location.
	//
	// It is the innermost call: `h() { readonly -a a=(1); }; g() { h; }; g`
	// answers `h`, not `g`.
	//
	// Two rows in that table are measured and **not** answered. A *scalar*
	// operand under the letter — `readonly -a a=1` and `readonly -a a="1"` —
	// names the builtin in the dialect measured and names nothing here; that
	// store is the builtin's own and is a divergence of its own rather than
	// this one. And `export -a a=(1)` is the row measured here and **not** answered: its
	// operand never reaches the store this field is read at, so the letter's
	// ordering is somewhere else for that spelling. Recorded rather than
	// guessed at — the answer is known and the route is not.
	//
	// Measured and not taken, because it is a line rather than a name: the
	// declaration utilities that name themselves — `declare`, `typeset`,
	// `local` — write the call's line *and then their own*, so `g() {
	// declare -a a=(1); }` is two refusals there against one here. And a
	// file sourced rather than called answers `.`, the word the sourcing was
	// written with, which this shell's frames do not keep.
	LiteralOperandAfterADeclarationIsLocatedUnderTheCall bool
	// LiteralOperandRefusedAlsoSpeaksForTheStore makes a declaration builtin
	// that names itself write the refusal **twice** when the operand it
	// refused was an array literal: once for the store, which names no
	// builtin, and once for the builtin.
	//
	// Two writers, not one sentence twice. The declaration refuses the
	// shadow it was asked to make, and the literal's store refuses the write
	// it was going to make into it, and the dialect measured lets both
	// speak. A *scalar* operand under the same builtin is one refusal,
	// because there is no separate array store to raise a second.
	//
	// Measured 2026-09-23 on bash 5.3.20, each inside a function with the
	// name already frozen by an enclosing `readonly`:
	//
	//	local qux=7              local: qux: readonly variable
	//	local qux=(one two)      qux: readonly variable
	//	                         local: qux: readonly variable
	//	local -a qux=(one two)   both, the letter changing nothing
	//	declare qux=(one two)    both, under `declare`
	//	typeset qux=(one two)    both, under `typeset`
	//	local qux=()             both — an empty literal is still a literal
	//	local qux=7 quux=(a b)   one, for the scalar that was reached first
	//
	// The store's line comes **first**, and it carries the enclosing call's
	// name under exactly the rule
	// LiteralOperandAfterADeclarationIsLocatedUnderTheCall carries: the call
	// speaks for the first command it runs and for nothing after it. So the
	// two-line answer reads `g: qux: …` then `local: qux: …` when the
	// declaration opens the function, and `qux: …` then `local: qux: …`
	// anywhere later in it.
	//
	// Empty leaves one refusal, which is what a dialect with a single writer
	// on this path wants.
	LiteralOperandRefusedAlsoSpeaksForTheStore bool
	// ReadonlyAttributeRefusalNamesBuiltin is the same set for a declaration
	// refused over a frozen name's **attribute**, with no value in the line
	// — see the assignForm attributeRatherThanAValue for the two shapes that
	// reach it. Nil falls back to ReadonlyRefusalNamesBuiltin, which is what
	// every dialect but one wants.
	//
	// A set of its own because one shell answers the two shapes differently
	// through the identical word. Measured 2026-09-07 and 2026-09-20:
	//
	//	ksh93  typeset x=2                → <script>: line 2: x: is read only
	//	       typeset +r x               → <script>[2]: typeset: x: is read only
	//	       readonly c; typeset -i c   → <script>[2]: typeset: c: is read only
	//
	// One word, two sentences and two locations, so the builtin's name
	// cannot decide it alone. bash names the builtin for all of them and
	// needs no second answer.
	//
	// **The split in that table is the route and not the value**, which was
	// found later: `typeset x=2` is an assignment word the shell stores
	// before the utility runs, and the same value written as an operand the
	// utility reads, `typeset 'x=2'`, is `typeset: x: is read only` there
	// too (measured 2026-10-31, #7188). So in that shell every refusal the
	// utility makes itself names it, and ReadonlyRefusalNamesBuiltin now
	// says so for the three declaration words; this set agrees with it on
	// them and is kept for the value-free shapes it was measured on.
	ReadonlyAttributeRefusalNamesBuiltin map[string]bool

	// DeclareNoSuchVariable is what `declare -p` and `typeset -p` say about
	// a name that is not there. One verb: the name. The message follows the
	// builtin's name, so the prefix rules place it — `declare: nosuch: not
	// found` against `no such variable: nosuch` behind a location that
	// already names the builtin. Reached only where
	// DeclarePrintReportsAMissingName said yes.
	DeclareNoSuchVariable string

	// NamerefBadTarget is a declaration aiming a name reference at a word
	// that is not a name. One verb: the word as the script wrote it.
	//
	// Measured 2026-09-15: bash 5.3.15 says ``typeset: `1bad': invalid
	// variable name for name reference`` and ksh93u+ says `typeset: 1bad:
	// invalid variable name` — the same refusal it gives any bad name,
	// where bash has a sentence of its own for this letter.
	NamerefBadTarget string

	// NamerefEmptyTargetIsAnOrdinaryBadName is the same refusal for the one
	// target that is not a word at all: the empty string. No verb, or one
	// that renders as nothing — the word being quoted back is empty.
	//
	// **Empty means "the sentence above covers it too"**, which is ksh93's
	// answer: measured 2026-09-22 on ksh93u+ 2012-08-01, `typeset -n r=1x`
	// and `typeset -n r=` are `typeset: 1x: invalid variable name` and
	// `typeset: : invalid variable name`, one sentence with the word
	// dropped in. bash has two — `` declare: `1x': invalid variable name
	// for name reference `` against `` declare: `': not a valid identifier
	// `` — because an empty operand never reaches the sentence the letter
	// owns and falls out through the ordinary bad-name door instead.
	//
	// A field rather than a rule, because "an empty word is an ordinary bad
	// name" is a statement about where one shell's check sits and not
	// something the other shell can be read as agreeing with quietly.
	NamerefEmptyTargetIsAnOrdinaryBadName string

	// NamerefTargetHasNoParent is a declaration aiming a name reference at a
	// **compound member path** whose base name is not there. One verb: the
	// path as the script wrote it.
	//
	// Measured 2026-09-20 on ksh93u+ 2012-08-01: `typeset -n c=qq.b` is
	// `typeset: qq.b: no parent` at 1 and the script ends, where the same
	// line over an existing `qq` of any kind is taken in silence.
	//
	// **Empty in every dialect that has no compound variables**, and that
	// emptiness is the gate rather than only the absence of a sentence: a
	// member path can denote nothing in a shell with no members, so the
	// dialect that says this is the dialect where a reference may be aimed at
	// one at all. bash refuses the shape outright — ``declare: `zz.b':
	// invalid variable name for name reference`` — which is NamerefBadTarget
	// above. See interp/namerefmember.go.
	NamerefTargetHasNoParent string

	// NamerefSelfReference is a declaration refusing a reference that would
	// reach itself, in the dialect that refuses one — see
	// Semantics.NamerefCycleIsRefused. One verb: the name being declared.
	NamerefSelfReference string

	// NamerefCannotBeAnArray is a declaration refusing a reference over a
	// name that carries an array. One verb: the name being declared.
	//
	// The same sentence in both shells, measured 2026-09-16 — bash 5.3.20
	// and ksh93u+ 2012 alike write `r: reference variable cannot be an
	// array` — so the fallback below is the wording and a dialect carries
	// it only to say the letter is one it has. What the two disagree about
	// is when the check runs and what counts as an array, which is
	// Semantics.NamerefArrayRefusal.
	NamerefCannotBeAnArray string

	// NamerefCircularWarning is the other answer to the same question: the
	// reference is made and this is said. One verb, the name.
	//
	// Spoken as the *shell* rather than as the builtin, measured: bash
	// writes `bash: line 1: warning: a: circular name reference` with no
	// `typeset:` in it, where its refusals on the same line carry the
	// builtin's name.
	NamerefCircularWarning string
	// NamerefArrayLiteralDropsTheAttribute is what a shell says when an
	// array literal is assigned through a reference that has nothing to
	// point at: the reference stops being one and the name takes the array.
	// Measured 2026-09-17 on bash 5.3.20 — `declare -n u; u=(a b)` writes
	// `warning: u: removing nameref attribute` and leaves `declare -a
	// u=([0]="a" [1]="b")`. Empty where the dialect says nothing.
	NamerefArrayLiteralDropsTheAttribute string
	// NamerefUnaimedUse is what a shell says when something **reads through
	// or writes through** a reference with nothing to point at, which one
	// column refuses everywhere the other two that spell a reference answer
	// with the empty string. One verb: the reference's own name.
	//
	// Measured 2026-09-20 on AT&T ksh93u+ 2012-08-01 (`/bin/ksh`), `-c` and
	// script files alike under `env -i PATH=/usr/bin:/bin LC_ALL=C` with
	// standard input on the null device, every row over `typeset -n u`:
	//
	//	${u}  ${u:-D}  ${#u}   u: no reference name, 1, and the script ends
	//	${u.a}                 the same — ahead of the operators, as the
	//	                       indirection's refusal is
	//	u.a=5                  the same
	//	typeset u=(a=1)        the same, and so does the bare `u=(a=1)`
	//	unset u  unset u.a     unset: u: no reference name, 1, and the
	//	                       script **carries on**
	//
	// and the states that are *not* this, each of which must stay silent:
	// `typeset -p u` lists `typeset -n u`, `[[ -v u ]]` is 1 with nothing
	// said, `${!u@}` is empty, `for u in a b` re-aims the reference, and
	// `typeset u=plain`, `typeset u=(1 2)` and `u=5` all aim it or store
	// under its own name. So the rule is a read or a write *through* one,
	// and not every mention of it.
	//
	// The builtin's name comes from the location rather than from the
	// wording, which is why `unset`'s row carries one and the others do not:
	// the compound body is stored after the declaration builtin has
	// returned, and an expansion is in no builtin at all.
	//
	// Its own field rather than IndirectionUnaimedReference's, though ksh93
	// writes the same words for both: that one is `${!r}`'s and bash answers
	// it with a sentence of its own, so folding them would make one dialect's
	// two unrelated refusals move together. Empty is the reading with no
	// refusal. See Runner.unaimedReferenceBase.
	NamerefUnaimedUse string

	// NamerefGlobalReachesALocal is the refusal of a value that would aim a
	// call's own reference, named like a global, at something of the call's
	// own. One verb: the reference's own name. Empty in a dialect that never
	// refuses it. See Semantics.GlobalNamedReferenceAimsOnlyOutward.
	NamerefGlobalReachesALocal string

	// NamerefDepthWarning is what a *write* through a self reference says in
	// the same dialect, which is a different sentence from the read's: bash
	// writes `warning: r: maximum nameref depth (8) exceeded` where the read
	// writes `circular name reference`. One verb, the name, and the bound is
	// part of the wording because it is bash's own number rather than this
	// shell's. Spoken as the shell, like the warning above it.
	NamerefDepthWarning string

	// DeclareUnknownMapping is what `typeset -M nosuch` says in the dialect
	// whose `M` letter names a character mapping. Two verbs: the builtin's
	// complaint name and the mapping asked for. See
	// interp/declaremapping.go, and Semantics.DeclareMappingLetter for the
	// other reading of the same letter.
	DeclareUnknownMapping string

	// DeclareMappingNeedsAName is what the same letter says when a `--` has
	// put the operands out of its reach — `typeset -M -- mf 1 1 g`, which
	// has operands and no mapping to apply to them. One verb: the builtin's
	// complaint name.
	DeclareMappingNeedsAName string

	// DeclareTypeNeedsACompoundAssignment is what `typeset -T TS=1` says in
	// the dialect whose `T` letter names a type: a type is defined by a
	// compound assignment and by nothing else. One verb: the operand's name.
	//
	// The builtin is *not* in the location for this one where it is for the
	// bad-name refusal beside it, which is measured — see
	// Runner.refuseTypeNeedsACompound. See interp/declaretype.go, and
	// Semantics.DeclareTypeLetter for the other reading of the same letter.
	DeclareTypeNeedsACompoundAssignment string

	// DeclareTypeNameHasNoParent is what the same letter says about a first
	// operand that is not an identifier — `typeset -T ':' ts` — which that
	// shell reports through the compound namespace it keeps its types in
	// rather than as a bad variable name. Two verbs: the builtin's complaint
	// name and the operand.
	DeclareTypeNameHasNoParent string
	// IntegerBadBase is an output base the dialect will not spell — `typeset
	// -i64 a=100` and `typeset -i1 f=5`.
	//
	// One shell complains and leaves the name with nothing: `zsh:typeset:1:
	// invalid base (must be 2 to 36 inclusive): 64`, status 1, and the
	// script carries on. The other takes any base in silence and renders
	// plain what it cannot spell, which is what an empty entry means — see
	// Semantics.IntegerBaseDigits for what a dialect can spell.
	//
	// Two arguments: the builtin and the base as written.
	IntegerBadBase string

	// ReadonlyVariable is an assignment to a readonly name. One verb: the
	// name.
	ReadonlyVariable string
	// PrivateParameterWrite is a frame writing a name one of its callers
	// declared private over nothing — see interp/privatescope.go. One verb:
	// the name.
	//
	// A field of its own rather than ReadonlyVariable's, because the two are
	// different complaints in the one shell that can make this one:
	// measured 2026-09-27 on zsh 5.9.2, a callee assigning such a name is
	// `g: v: can't change parameter attribute` where the same callee
	// assigning a frozen name is `g: read-only variable: rr`. Both end the
	// script at 1, so the status is not what tells them apart — the sentence
	// is, and the sentence says which of the two rules refused.
	//
	// Empty falls back to the substrate's wording, which is the measured one.
	PrivateParameterWrite string
	// PrivateRedeclaresName is `private` over a name the running call has
	// already declared. Two verbs: the word as written, and the name.
	//
	// Reported and survivable, where PrivateParameterWrite above is fatal,
	// which is why they are two fields and not one with a flag. Empty falls
	// back to the substrate's wording.
	PrivateRedeclaresName string
	// SpecialParameterKind is a kind letter aimed at a name the shell holds
	// in a slot of its own. One verb: the name.
	//
	// The builtin is named in the *location* rather than in the sentence,
	// which is where the one dialect with the refusal puts it:
	// `zsh:typeset:1: path: can't change type of a special parameter`, and
	// `f:local: path: …` from inside a function. The same shape
	// InconsistentType above has, and for the same reason.
	//
	// Fatal: the shell ends at 1 and the rest of the script never runs.
	// Empty falls back to the substrate's wording, which is the measured
	// one — and a dialect that marks no name reaches this field at all, so
	// the wording is not what turns the refusal on. See
	// Runner.MarkParameterKindFixed.
	SpecialParameterKind string
	// ArrayValueToANonArraySpecial is an array literal written on a
	// **declaration word** over a name whose slot is not a container. One
	// verb: the name.
	//
	// The neighbor of ArrayValueToNonArray and not a spelling of it: that
	// one is what a *bare* assignment says, and the shell with both writes
	// them differently for the same name on the same line. Measured
	// 2026-09-27 on zsh 5.9.2 from a script file, with a `private v`
	// standing:
	//
	//	v=(p q)           v: attempt to assign array value to non-array
	//	local v=(p q)     local: v: can't assign array value to non-array special
	//	typeset v=(p q)   typeset: v: …
	//	declare v=(p q)   declare: v: …
	//	readonly v=(p q)  readonly: v: …
	//	export v=(p q)    export: v: …
	//
	// so the word decides the sentence, and the builtin is named in the
	// *location* the way SpecialParameterKind's is rather than in the text.
	//
	// Fatal: the shell ends at 1 and the rest of the script never runs.
	// Empty falls back to ArrayValueToNonArray, so a dialect that has not
	// measured a second sentence keeps the one it had.
	ArrayValueToANonArraySpecial string
	// UnsetReadonly is `unset` refusing to remove a readonly name. One verb:
	// the name — the *base* name, since a subscripted operand is refused by
	// the variable it indexes rather than by the element.
	//
	// A field of its own rather than ReadonlyVariable's wording reused,
	// because only one dialect in the panel words the two the same way.
	// Three of the four name `unset` in the sentence, and one of those three
	// calls it a warning rather than an error; the fourth writes exactly what
	// it writes for an assignment. Empty falls back to the default below,
	// which is what the dialect the default was measured from wants.
	UnsetReadonly string
	// UnsetRefused is `unset` refusing a name that is not readonly and may
	// not be removed all the same — see Runner.RefuseUnset. One verb: the
	// name. Empty falls back to the sentence the one dialect with such names
	// writes.
	UnsetRefused string
	// UnsetFunctionAndVariable is `unset -f -v`, refused. No verbs. Measured
	// 2026-09-16 on bash 5.3.20 and 3.2.57: `unset -f -v f`, `unset -fv v`
	// and `unset -vf` with no operand are each `unset: cannot simultaneously
	// unset a function and a variable` at 1, removing nothing. zsh takes the
	// function table and ksh93 takes both, so empty is the reading with no
	// refusal.
	UnsetFunctionAndVariable string
	// DeclareMakesNoFunction is a function line — `-f`, or `-F` where that
	// names functions — given an operand with an `=` in it. One verb: the
	// builtin's name. bash 5.3.20 answers `declare -f g="echo hi"`,
	// `declare -F g=1` and `declare -f x=1 f` alike with `declare: cannot
	// use `-f' to make functions` at 1, doing nothing on the line. Empty is
	// the reading with no refusal.
	DeclareMakesNoFunction string
	// IndirectionUndeclared is `${!v}` refusing a `v` nothing ever declared,
	// and IndirectionNotAName is the same expansion refusing what `v` holds
	// because it names no parameter. One verb each: the name as written, with
	// its subscript, and the text it held. Empty is the reading with no
	// refusal. See Runner.refuseIndirection.
	IndirectionUndeclared string
	IndirectionNotAName   string
	// IndirectionUnaimedReference is the third refusal the same expansion
	// makes, and the one state the two above cannot reach: `${!r}` where `r`
	// is a name **reference with nothing to point at**. One verb: the name as
	// written. Empty is the reading with no refusal.
	//
	// Its own field because the two shells that spell a reference word it
	// differently and one of them words it differently from its own
	// IndirectionUndeclared — measured 2026-09-17 from script files under
	// `env -i`, with `typeset -n u` and then `echo "[${!u}]"`:
	//
	//	bash 5.3.20    u: invalid indirect expansion
	//	ksh93u+ 2012   u: no reference name
	//
	// and ksh93 reaches neither of the other two at all, since
	// Semantics.IndirectionYieldsName sends `${!v}` somewhere else there.
	//
	// What the refusal costs is FailedExpansionAbandonsTheLine's question and
	// is not asked twice: bash gives up the rest of the line and runs the
	// next one, ksh93 ends the script at 1, which is what that axis already
	// says of the two.
	IndirectionUnaimedReference string
	// InvalidNumber is the reason given when arithmetic text is not a
	// number. No verbs: it is a reason, not a message — ArithError wraps it
	// with the expression and the offending token.
	InvalidNumber string
	// ArithNumberTruncated is what a shell says when it read only part of an
	// integer numeral too large for the machine word and went on with what it
	// had — `number truncated after 19 digits: 10000000000000000000`. Two
	// verbs: the count of digits it got through, then the digit run.
	//
	// Empty in every column but zsh, and empty means silence rather than a
	// fallback: three of the other columns answer such a numeral without a
	// word about it and the fourth has no word to overflow. The reading is
	// Semantics.ArithNumeralPastTheWord; this is only what it says.
	ArithNumberTruncated string
	// ArithErrorNamesThePrefix puts what the evaluator had consumed when
	// the token failed in the report's leading position — `08+1` is blamed
	// as `08`, `1+08` as `1+08` — rather than the whole expression.
	ArithErrorNamesThePrefix bool
	// ArithRecursionLimit is the reason a name resolved through its own value
	// too many times — `x=x; $(( x ))`, and `a=b; b=a` through two. One verb:
	// the name blamed, which ArithRecursionBlamesTheWrittenName chooses.
	//
	// Measured 2026-09-12. Every shell that re-reads a value at all has a
	// sentence for it and no two agree, in wording or in shape:
	//
	//	bash 5.3.15  x: expression recursion level exceeded (error token is "x")
	//	ksh93u+      x: recursion too deep
	//	zsh 5.9.2    math recursion limit exceeded: x
	//
	// bash and ksh93 put the name in front through ArithError and say the
	// reason after, so their wording takes no verb; zsh writes the name
	// after its own reason and takes one. dash never recurses — its
	// ArithNameValueRecurses is No — so it has no row.
	ArithRecursionLimit string
	// FunctionNestingLimit is a **call** the shell will not enter because too
	// many are already active. Two verbs: %[1]s the function that could not be
	// entered and %[2]d the bound.
	//
	// Measured 2026-09-23 with a function that calls itself and `FUNCNEST=5`
	// where the shell reads one, script files under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C`:
	//
	//	bash 5.3.20   f: maximum function nesting level exceeded (5)
	//	zsh 5.9.2     f: maximum nested function level reached; increase FUNCNEST?
	//	ksh93u+       f: recursion too deep
	//	dash 0.5.12   nothing — it segfaults instead
	//
	// The bound itself is separate and is in two parts: whether a script can
	// move it at all is Runner.SetFunctionNestingParameter, which two of those
	// shells answer and ksh93 does not, and what happens to the line is the
	// core's — see Runner.refuseFunctionNesting. A shell may have the sentence
	// without the parameter, which is why these are not one field.
	//
	// Empty is the substrate's own wording, which is the right answer for a
	// dialect nobody has measured rather than a silence: an unbounded shell is
	// a stack overflow away and the bound is enforced whatever the dialect
	// says about it.
	FunctionNestingLimit string
	// ArithRecursionBlamesTheWrittenName reports the bound against the name
	// the *expression* held rather than the one it stopped on. zsh alone.
	//
	// Unreachable with a name that points at itself, which is why `x=x` is
	// not the probe: measured on `a=b; b=a; $(( a ))`, bash 5.3.15 and
	// ksh93u+ both name `b` and zsh names `a`. A fix tested only against
	// `x=x` cannot tell the two apart, both being `x`.
	ArithRecursionBlamesTheWrittenName bool
	// ArithErrorSkipsLeadingSpace quotes the expression back from its first
	// non-blank character, where the rest quote back exactly the text the
	// construct held. Measured 2026-09-11 on `x=$(( 1+ ))`, whose expression
	// is ` 1+ `: bash 5.3 writes `1+ : arithmetic syntax error…` and ksh93
	// ` 1+ : more tokens expected`, with the same asymmetry on a runtime
	// failure — `1/0 : division by 0` against ` 1/0 : divide by zero`.
	//
	// Only the *leading* blanks. What follows the failing token is the other
	// end of the same question and belongs to ArithErrorNamesThePrefix,
	// which decides how much of the tail is named at all.
	ArithErrorSkipsLeadingSpace bool
	// ArithErrorNamesTheConstruct puts the construct that raised a math
	// complaint in front of it — `((: ` or `[[: ` — the way a builtin's name
	// goes in front of one it raised. bash alone: measured 2026-09-11,
	//
	//	(( 1+ ))            ((: 1+ : arithmetic syntax error: operand expected
	//	for (( i=1+; ; ))   ((: i=1+: arithmetic syntax error: operand expected
	//	[[ 1+ -eq 1 ]]      [[: 1+: arithmetic syntax error: operand expected
	//	x=$(( 1+ ))         1+ : arithmetic syntax error: operand expected
	//
	// so it is the *command* routes that name themselves and the expansion
	// that does not — which is the same line `let` is already on, naming
	// itself through ArithErrorNamesTheBuiltin. ksh93 and zsh name no
	// construct on any route.
	ArithErrorNamesTheConstruct bool
	// ArithValueShownEscaped writes the bytes an expansion put inside
	// brackets the script wrote with a backslash in front of them, where the
	// rest quote the expression back as the expansion left it.
	//
	// The escaping is not decoration: it is how the shell that does it tells
	// its own reader that a `]` a value carried closes no subscript, and a
	// refusal naming the unescaped text says the subscript ended where it did
	// not. Measured 2026-09-22 from a script file under `LC_ALL=C`, with
	// `declare -A assoc; key='x],b[$(echo 9)'; assoc[$key]=1`:
	//
	//	(( 'assoc[$key]++' ))   bash 5.3.20  'assoc[x\],b\[\$(echo 9)]++'
	//	                        here         'assoc[x],b[$(echo 9)]++'
	//
	// zsh has no row: it stops at the apostrophe — `bad math expression:
	// illegal character: '` — and names no text at all, and ksh93 and the two
	// POSIX shells never quote a value's bytes back either. So it is bash's
	// alone, and a dialect that says nothing keeps printing what it was
	// handed — which matters, since a shell with no subscripts marks nothing
	// and a backslash it never wrote would be this implementation's
	// bookkeeping showing through (#4255).
	//
	// [syntax.ArithValueMark] is what the marks are; the escaped set is
	// exactly the marked one.
	ArithValueShownEscaped bool

	// ArrayAttributeNotRemovable is what a declaration says when it will not
	// take the array attribute off a name — see
	// Semantics.ArrayAttributeRemoval for which shells refuse and when.
	//
	// One verb, the name, and one column declines to use it: bash writes
	// `m: cannot destroy array variables in this way` and ksh93 writes
	// `cannot unset attribute C or A or a`, naming the letter set rather than
	// the variable. The builtin's own name goes in front of both through the
	// machinery every declaration refusal already uses.
	ArrayAttributeNotRemovable string

	// ProducedLocalRefused is what a function's own declaration of a
	// produced parameter says when the parameter refuses one — see
	// ProducedDeclaration.LocalIsRefused. `%[1]s` is the name and `%[2]s`
	// the builtin, which goes in front: bash writes `local: FUNCNAME:
	// variable may not be assigned value`, and `declare:` or `typeset:` for
	// those spellings.
	ProducedLocalRefused string

	// ProducedLocalRefusedLiteral, where it is not empty, is a second line
	// written ahead of ProducedLocalRefused when the refused operand carries
	// a written array literal. `%[1]s` is the name and `%[2]s` the function
	// the declaration runs in. Measured 2026-12-27 on bash 5.3.20 (#7881):
	//
	//	g(){ local GROUPS=(1); }; g
	//	bash: line 1: g: GROUPS: variable may not be assigned value
	//	bash: line 1: local: GROUPS: variable may not be assigned value
	//
	// The same for `+=(…)`, `-a` and `declare`; a quoted `"(1)"` writes only
	// the second line. bash 3.2.57 cannot be asked: it crashes on the line.
	ProducedLocalRefusedLiteral string

	// BareElementInASubscriptedTableLiteral is a table literal whose first
	// element carried a `[key]=` head meeting one that does not, in the dialect
	// whose first element chooses the reading.
	//
	// Two verbs: %[1]s the name, %[2]s the element as the **source** wrote it.
	// See Semantics.MixedTableLiteral for the rows.
	BareElementInASubscriptedTableLiteral string
	// BareElementInASubscriptedTableLiteralOperand is the same refusal where the
	// literal was a **declaration's operand** rather than an assignment of its
	// own, and it takes a different verb: %[1]s the name and %[2]s the value the
	// element came to, not the text it was written as.
	//
	// The two are separate wordings because the column that refuses names two
	// different things. Measured 2026-09-23 with `k=zz` and a table declared in
	// front of each:
	//
	//	h=([p]=1 $k)           `h: $k: must use subscript …`
	//	declare h=([p]=1 $k)   `h: 'zz': must use subscript …`
	//	declare h=([p]=1 "x y")  `h: 'x y': must use subscript …`
	//
	// So an assignment names the source and a declaration names the value, in
	// single quotes — which is the shape of an operand the shell expanded before
	// the builtin saw it. Empty falls back to the wording above.
	BareElementInASubscriptedTableLiteralOperand string
	// MixedTableLiteralRefusal is the same mixture in the dialect that refuses
	// it whichever way round it was written. No verbs: the sentence names
	// neither the name nor the element there.
	MixedTableLiteralRefusal string
	// UnpairedTableLiteralElements is a keyed literal whose bare elements came
	// to an odd number of fields, in the dialect that will not take the last
	// one as a key with nothing under it. No verbs: the sentence names neither
	// the name nor the word that was left over.
	//
	// See Semantics.BareElementsInATableLiteralMustPairOff for the rows and
	// for what the refusal costs.
	UnpairedTableLiteralElements string

	// EmptyTableKeyTraced is the warning written when a value is stored in a
	// table under the empty key while the shell is **tracing**, and empty
	// where nothing is written. No verbs.
	//
	// One column says anything. Measured 2026-10-15 on ksh93u+ 2012-08-01
	// from a script file, `typeset -A m` first: under `set -x`, `m[""]=e`,
	// `e=; m[$e]=f`, `m=([""]=1 [b]=2)`, `m+=([""]=1)`, `typeset m[""]=1`,
	// `m[""]+=1`, `: ${m[""]:=z}` and `(( m[""]=3 ))` each write `<script>:
	// line N: warning: adding empty subscript`, once per store — a second
	// `m[""]=2` warns again, so it is not about the key being new — and
	// ahead of the assignment's own trace line. `read 'm[]'` writes it as the
	// builtin, `<script>[N]: read: warning: …`. Without `set -x` none of
	// them writes anything, and neither does an indexed array's `x[""]=1`,
	// which is element 0 there (#6609).
	//
	// Which builtins speak it is ReadonlyRefusalNamesBuiltin: a builtin that
	// names itself when the freeze refuses its store names itself when the
	// store warns. Measured 2026-10-31 on ksh93u+, `-c`: `let 'm[]=5'` is
	// `let: warning: …`, and `typeset 'm[]=1'` — an operand the utility reads
	// itself, unlike the assignment word `typeset m[""]=1` above — is
	// `typeset: warning: …`, `export` and `readonly` the same (#7188).
	EmptyTableKeyTraced string
	// EmptyTableKeyTracedFromGetoptsIsUnlocated writes that warning, when
	// `getopts` makes the store, behind the shell's name alone: measured
	// 2026-10-16 on ksh93u+ 2012-08-01 under `set -x`, `getopts a 'a[]' -a`
	// in a script file `t.sh` is `t.sh: warning: adding empty subscript`, with
	// no line number and no builtin, where `read 'a[]'` on the next line is
	// `t.sh[3]: read: warning: …` (#6683).
	EmptyTableKeyTracedFromGetoptsIsUnlocated bool

	// TraceArithSubscriptQuotesRemoved writes an arithmetic command's trace
	// with the quotes taken off its subscripts, and a bracket the removal
	// leaves in a key escaped with a backslash. Measured 2026-10-16 on ksh93u+
	// 2012-08-01 under `set -x`, a table `a` declared first:
	//
	//	(( a["p q"]=1 + b["x"] ))   + (( a[p q]=1 + b[x] ))
	//	(( a[""]=3 ))               + (( a[]=3 ))
	//	(( a[$'x']=1 ))             + (( a[x]=1 ))
	//	(( a["a\"b"]=4 ))           + (( a[a"b]=4 ))
	//	(( a["["]=1 )), a["]"]      + (( a[\[]=1 )), a[\]]
	//
	// bash and zsh write the expression as the script wrote it (#6683, #6772,
	// #6773).
	TraceArithSubscriptQuotesRemoved bool

	// ScalarStoredOverATable is a scalar store — either spelling — over a
	// name that is holding a table, in the dialect that refuses one instead
	// of writing the key `0` or replacing the name. One verb, the **name**:
	// the sentence says which variable and not what was being stored into it.
	//
	// See Semantics.ScalarStoredOverATableIsRefused for the rows and for what
	// the refusal reaches.
	ScalarStoredOverATable string
	// ScalarStoredOverAProducedTable is the same store over a name the shell
	// itself answers for — `aliases`, `functions`, `commands` — rather than
	// one a script stored, in the dialect that refuses it **whatever the
	// option state**. One verb, the name, exactly as above.
	//
	// It is a wording of its own because the refusing column uses a sentence
	// here that no other row of it uses, and only with the option off: the
	// produced table is refused where a stored one is taken silently. See
	// Runner.producedTableRefusesAScalarStore for the grid and the reach.
	ScalarStoredOverAProducedTable string

	// EmptyKeyInATableLiteralPair is an empty key among a table literal's bare
	// words — `m=(p 1 "" x)`. One verb, the word as **written**, quotes and all.
	// See Semantics.EmptyKeyInATableLiteral.
	EmptyKeyInATableLiteralPair string
	// EmptyKeyInATableLiteralElement is the same key written with a head —
	// `m=([""]=x)`. One verb, and it is the whole **element** as written rather
	// than the key alone, which is what the refusing column quotes back.
	EmptyKeyInATableLiteralElement string

	// ArithUnclosedSubscript is the reason a name whose subscript never closes
	// earns inside an arithmetic expression, in the dialect that reads it as a
	// **bad subscript** rather than as text the expression could not use.
	//
	// One verb, the leftover from the name — which is a wider extent than the
	// reader stopped at, and the second half of what this field decides.
	// Measured 2026-09-23 from a script file under `env -i PATH=/usr/bin:/bin
	// LC_ALL=C <shell> f.sh`, standard input on the null device:
	//
	//	expression      bash 5.3.20                      ksh93u+        zsh 5.9.2
	//	let 'b[c'       `b[c: bad array subscript         `b[c:          accepted,
	//	                (error token is "b[c")`           arithmetic     status 1
	//	let 'a[1]+b[c'  the same, token `b[c`             syntax error`  the same
	//	let 'b[c&'      the same, token `b[c&`            the same       the same
	//	$(( b[c ))      the same, token `b[c ` — to the   refused at     `bad
	//	                end, blank included               the read       pattern`
	//
	// and the two controls that keep the extent honest, both of which stay on
	// the ordinary leftover sentences in that column:
	//
	//	let 'b[c]['     `invalid arithmetic operator`, token `[` — the bracket
	//	                closed, and the stray one has no name in front of it
	//	let '[c'        `operand expected`, token `[c` — no name at all
	//
	// Empty keeps whatever the dialect already said about leftover text, which
	// is what the two other columns want: ksh93's sentence names no token at
	// all and zsh does not refuse the shape. So a dialect that says nothing
	// here is byte-identical to what it printed before the field existed.
	ArithUnclosedSubscript string

	// FdVariableWithoutADescriptor is `exec {name}>&-` when the name holds
	// no descriptor number. One verb: the variable's name as written,
	// braces stripped.
	FdVariableWithoutADescriptor string
	// FdVariableFailedClose is `{name}>&-` where the number the variable holds
	// is not a descriptor this shell has open. Two verbs: the number, and why
	// the close failed.
	//
	// Written only where Semantics.FdVariableFailedCloseIsReported says the
	// shell speaks at all, which is one column of the panel.
	FdVariableFailedClose string

	// MultiDigitDuplicationTarget is `>&10` in the dialect that will not
	// take a duplication target wider than one digit — see
	// Semantics.MultiDigitDuplicationTargetIsAnError. One verb: the target as
	// it was written.
	//
	// The one shell that refuses names nothing at all and words it as a
	// syntax error, which is why the field exists rather than a shared
	// sentence with a hole in it: `Syntax error: Bad fd number`, said at the
	// line the redirection is on, with no number and no file in it.
	MultiDigitDuplicationTarget string

	// DuplicationSourceNotOpen is `>&N` and `<&N` where nothing is open at N
	// — the failure the *duplication* reports, which is not an open and does
	// not go through CannotOpen. Three verbs: %[1]s is the source, %[2]s the
	// reason, and %[3]s the descriptor the redirection was aiming at.
	//
	// Re-measured 2026-09-20 across all seven columns, `cat <&19`:
	//
	//	bash 5.3, bash-as-`sh`, bash 3.2   19: Bad file descriptor
	//	ksh93u+                            19: cannot open [Bad file …]
	//	zsh 5.9.2                          19: bad file descriptor
	//	BusyBox ash 1.37.0                 dup2(19,0): Bad file descriptor
	//	dash 0.5.12                        refused at parse — see
	//	                                   Semantics.MultiDigit…IsAnError
	//
	// Empty is the shape bash's three columns and zsh take, `%[1]s: %[2]s`,
	// with the reason cased by the dialect. ksh93 puts the errno in a
	// bracket after a verb, which is the same sentence it uses for `.` and
	// for an open — and CannotOpen cannot be reused for it, because zsh's
	// names the reason *first* and would answer `bad file descriptor: 19`
	// here (#734).
	//
	// **BusyBox ash takes neither shape**, which is why there is a third
	// verb at all: `dup2(source,target)` carries the descriptor the
	// redirection was aiming at as well as the one it came from, and the
	// target is not derivable from the source — 0 for `<&`, 1 for a bare
	// `>&`, and the number in front of the operator otherwise. Measured
	// 2026-09-20 in the pinned image over a script file:
	//
	//	cat <&19        dup2(19,0): Bad file descriptor
	//	echo hi >&19    dup2(19,1): Bad file descriptor
	//	echo hi 2>&19   dup2(19,2): Bad file descriptor
	//	echo hi 3>&19   dup2(19,3): Bad file descriptor
	//	exec 5>&19      dup2(19,5): Bad file descriptor
	//
	// %[3]s is always a number: every route to this sentence knows the
	// descriptor it was aiming at, including the coprocess one, where it is
	// the *source* that has a word — `p` — instead of a number (#3909).
	//
	// **Descriptor 10 is not the probe to use.** In a script file BusyBox
	// answers `10: Bad file descriptor` for `<&10` — bash's shape exactly —
	// and `dup2(N,0): …` for 4, 9, 11 and 19, because 10 is where it keeps
	// the script itself; under `-c` even 10 answers `dup2(10,0)`. The
	// earlier measurement here was taken at 10, which is why this column
	// read as agreeing with bash.
	DuplicationSourceNotOpen string

	// FdNumberOverCeiling is a duplication naming a descriptor number at or
	// above the shell's own ceiling — see
	// Semantics.DescriptorNumberCeiling, which is what decides that there is
	// one. Two verbs: the number as written, and the errno.
	//
	// Empty leaves DuplicationSourceNotOpen standing, which is what every
	// column without a ceiling wants and what the core wants, since a shell
	// with no ceiling never reaches this.
	//
	// The one column that has it writes `64: bad file unit number` and uses
	// **neither** the errno nor the brackets its other descriptor refusals
	// carry, which Wording allows. Measured 2026-09-18 against ksh93u+
	// 2012-08-01 from a script file under `env -i`.
	FdNumberOverCeiling string

	// SeekDescriptorNotOpen is `<#((expr))` and `>#((expr))` over a number
	// nothing is open at. Two verbs, the same pair
	// DuplicationSourceNotOpen takes: %[1]s is the number and %[2]s the
	// reason.
	//
	// A sentence of its own rather than the duplication's, because the one
	// dialect with the operators does not reuse it. Measured 2026-09-16 on
	// ksh93u+ 2012-08-01 over a script file:
	//
	//	exec 6>&7       7: cannot open [Bad file descriptor]
	//	exec 6<#((0))   6: bad file unit number [Bad file descriptor]
	//
	// See Semantics — there is none: the operators exist in one grammar, so
	// only that dialect ever reaches this. Empty is the substrate's own
	// `%[1]s: %[2]s`.
	SeekDescriptorNotOpen string
	// SeekOffsetRefused is an offset a file-position redirection will not
	// take: a negative one, and a stream that has no position at all. One
	// verb, the offset as it came out of the expression — or the descriptor
	// number, where the refusal is about the stream rather than the number
	// written.
	//
	// Measured 2026-09-16 on ksh93u+ 2012-08-01: `exec 3<#((-1))` is
	// `-1: invalid seek offset`, and `exec 0<#((0))` with standard input on
	// /dev/null is `0: invalid seek offset`.
	SeekOffsetRefused string
	// SeekStreamHasNoPosition is a file-position redirection over a stream
	// that has none — a pipe, and a character device the kernel will not
	// seek. One verb: the descriptor number.
	//
	// Measured 2026-09-16 on ksh93u+ 2012-08-01, `exec 0<#((0))` over a
	// script file: a pipe and /dev/zero are `0: not seekable`, a regular
	// file succeeds, and /dev/null is `0: invalid seek offset` — the one row
	// this shell does not reproduce, because the seek there succeeds and
	// nothing measured says what ksh93 rejected it for.
	SeekStreamHasNoPosition string

	// NamesTheDuplicationTargetAsWritten makes that message quote the word
	// the script wrote rather than what it expanded to.
	//
	// bash alone, and it is the word verbatim: `n=10; echo x >&$n` is
	// `$n: Bad file descriptor` there, `${n}` and `"$n"` and `$((5+5))` each
	// come back as themselves, and ksh93 and zsh both say `10`. Measured
	// 2026-09-12.
	//
	// It is the naming and nothing else — #692 established that the refusal
	// acts on the expanded word, since `n=10` is refused where `n=9` is not.
	// The same shell names an *open* by what it expanded to, so this cannot
	// be a rule about redirection targets in general: `n=nosuch; cat <$n` is
	// `nosuch: No such file or directory` in bash (#734).
	NamesTheDuplicationTargetAsWritten bool
	// NamesADuplicationNumberAsWritten names a target written as digits
	// the way it was written, leading zeros and all, where the field above
	// names it as the number it comes to. ksh93: measured 2026-10-04 on
	// ksh93u+ 2012-08-01, `>&08`, `>&012`, `1>&009`, `<&07` and `exec 5>&08`
	// are each `08: cannot open [Bad file descriptor]` and the like.
	NamesADuplicationNumberAsWritten bool

	// NamesTheMoveSuffixInTheTarget keeps the `-` of `6<&5-` in that same
	// message. The two shells with the move operator disagree: bash reads the
	// suffix as the operator's and reports `5: Bad file descriptor`, where
	// ksh93 quotes the word it was handed and reports `5-: cannot open [Bad
	// file descriptor]`.
	//
	// A wording rather than a semantics axis, because the two shells parse the
	// text identically — see Semantics.FdMove for the parts of the move they
	// really do disagree about — and differ only in how much of it they quote
	// back. Read only where a move was written.
	NamesTheMoveSuffixInTheTarget bool

	// FdNumberOverLimit is a redirection whose descriptor number is at or
	// above the process's limit on open files, where the dialect refuses one
	// — see Semantics.FdNumberBoundedByOpenFileLimit. One verb: the number.
	//
	// Empty leaves the shape every other bad descriptor takes, `N: Bad file
	// descriptor`, which is what bash says here and is the shared wording
	// rather than a special case. ksh93 names the thing instead of the number
	// and quotes a different errno, so it says so.
	//
	// A third verb, %[3]d, is the number the open produced, which BusyBox ash
	// names: `ulimit -n 64; exec 70>fresh` is `dup2(3,70): Bad file
	// descriptor` there, and `dup2(4,70)` with 3 already open. Measured
	// 2026-10-03 in the pinned image; the file is created either way.
	FdNumberOverLimit string

	// FdPickedNumberUnusable is the sentence one shell writes **before** the
	// refusal when the number the *shell* picked for a `{name}` redirection
	// is one this process cannot hold. One verb: the reason. It is located
	// by name alone, with no line — which is how the shell that has it
	// writes this one sentence and no other.
	//
	// Measured 2026-09-22 under `ulimit -n 8`, from a script file, over
	// `exec {v}</dev/null`, `{v}>f`, `{v}>&1` and `cat {v}<<EOF`:
	//
	//	bash 5.3.20   `redirection error: cannot duplicate fd: Invalid
	//	              argument`, then `<target>: Invalid argument`, at 1
	//	ksh93         `<target>: cannot open [Invalid argument]`, alone, at 1
	//	zsh 5.9.2     `cannot move fd 3: invalid argument`, alone, at 1
	//
	// The refusal beside it is CannotOpen with the target and EINVAL, which
	// is what the first two write down to the byte — and `cannot open` for a
	// `{v}>` create as well as for a `{v}<`, so the event is worded as a
	// failed open in both and never as a failed create.
	//
	// zsh is the one column this does not reach: it names the descriptor the
	// *open* produced rather than the target, and that number is the
	// measuring process's — a shell in this runtime holds different ones, so
	// writing it down would be recording a number rather than a rule. Its
	// refusal and its status are what this gives it.
	FdPickedNumberUnusable string

	// RedirectWithoutATargetName is what that refusal names when the
	// redirection has no target word at all — a here-document, whose word is
	// a body rather than a filename. Measured in the same run: bash 5.3.20
	// writes `file descriptor out of range` where a filename would go and
	// ksh93 writes `(null)`.
	RedirectWithoutATargetName string

	// NoJobControl is `bg` or `fg` in a shell with none, for the dialects
	// that say so before anything else — see
	// Semantics.JobControlAbsenceIsReportedFirst, which is what decides
	// whether the refusal comes before the operand is read. One verb: the
	// builtin's name. The status is 1 in every member that speaks here.
	//
	// Empty says nothing, which is a real answer and not a gap: measured
	// 2026-09-13 from a script with no terminal, `sleep 0 & fg`,
	//
	//	bash 5.3.15   fg: no job control
	//	bash 3.2.57   fg: no job control
	//	ksh93u+       nothing at all, at status 1
	//	zsh 5.9.2     fg: no job control in this shell.
	//
	// ksh93 refuses here rather than after the operand, silence and all:
	// `fg %2` naming no job is silent too, where its own `jobs %2` on the
	// same line says `jobs: no such job`. That probe is what tells the two
	// halves of the axis apart for a shell that prints nothing.
	//
	// dash is the fourth and is not here: it reads the operand first and
	// says JobNotUnderJobControl afterwards.
	NoJobControl string

	// JobsNotManipulableInASubshell is `wait %1` or `disown %1` in a
	// subshell whose whole job table is the parent's, in the one dialect
	// that gives a subshell one. One verb: the builtin's name.
	//
	// Measured 2026-09-25 in a subshell of a zsh 5.9.2 started `-fm` on a
	// pseudo-terminal, with two running jobs in the parent:
	//
	//	( jobs %2 )     [2]  - running    /bin/sleep 6
	//	( kill -0 %1 )  0
	//	( wait %2 )     wait: can't manipulate jobs in subshell, 1
	//	( disown %1 )   disown: can't manipulate jobs in subshell, 1
	//
	// So it is the *acting* verbs and not the lookup: the same spec that
	// resolves for a listing and for a signal is refused for a wait. `fg`
	// and `bg` refuse too and say something else — `no job control in this
	// shell.`, which is NoJobControl above, because a zsh subshell has the
	// monitor off. That is a wider fact than this field and it is reached
	// through Runner.canResume rather than here.
	//
	// Empty is the answer for every other column, and it is not a gap: no
	// other dialect hands a subshell the parent's table, so none of them can
	// be in this state. See Semantics.SubshellJobTable.
	JobsNotManipulableInASubshell string
	// JobsNotManipulableInASubshellStatus is what that reports. Zero means
	// 1, which is the one measured answer.
	JobsNotManipulableInASubshellStatus int

	// JobStartedWithoutJobControl is `fg` or `bg` on a job that was started
	// while the monitor was off, in a shell that has since turned it on.
	//
	// Such a job runs in the shell's own process group rather than one of its
	// own — see Job.ownGroup — so there is no group to put in front of the
	// terminal, and every column that can reach the question refuses rather
	// than resuming it. Two verbs: the builtin's name and the job's number.
	//
	//	sleep 4 & set -m; fg
	//	  bash 5.3   fg: job 1 started without job control, 1
	//	  bash 3.2   fg: job 1 started without job control, 1
	//	  ksh93      nothing at all, 1
	//
	// Three columns are recorded rather than modeled, and for one reason:
	// none of them reaches this state. zsh and dash refuse `set -m` outright
	// without a terminal, and BusyBox ash turns the monitor off and says so
	// — so in all three the monitor is still off when the resume is asked
	// for, and the refusal they give is the no-job-control one above rather
	// than this. ash words that refusal `job (null) not created under job
	// control` at 2, which reads like this question and is an answer to the
	// other. Filling this in for them from those lines would be inventing a
	// wording for a state the shell cannot be in.
	//
	// This is the refusal #3020 was filed for. Without it this shell resumed
	// the job and waited it out, so a file of bash's own suite that bash
	// finishes in 11 ms took us 30 seconds — the length of the `sleep` no
	// reference ever waited for.
	JobStartedWithoutJobControl string
	// JobStartedWithoutJobControlStatus is what that reports. Zero means 1,
	// which is bash's and ksh93's; ash sets 2.
	JobStartedWithoutJobControlStatus int

	// JobHasTerminated is `fg` or `bg` on a job that has already ended but
	// is still in the table, because nothing has listed it yet. One verb:
	// the builtin's name.
	//
	//	set -m; sleep 0 & sleep 0.5; fg      (from a file, no terminal)
	//	  bash 5.3   fg: job has terminated, 1
	//	  bash 3.2   fg: job has terminated, 1
	//	  bash -o posix, and `bg` in place of `fg`: the same
	//	  ksh93      nothing at all, 1
	//
	// Refused before anything is said on stdout and before any signal is
	// sent: the job's command line is the notice of a job being resumed,
	// and this one is not. This shell used to print it and then fail on the
	// continue with `no such process` — or `operation not permitted` where
	// the child was still a zombie — and `bg` called the ended job `already
	// in background` and reported 0 (#5791).
	//
	// After the started-without-job-control refusal and not before it:
	// measured, `true & set -m; sleep 0.3; fg` gets that one in bash. And
	// the job stays in the table: a second `fg` is refused the same way,
	// and only once `jobs` has reported it `Done` does the spec stop naming
	// a job at all.
	//
	// Recorded rather than modeled per column, for the reason the field
	// above gives: ksh93 refuses `fg` without a person before it reaches a
	// job, zsh and dash refuse `set -m` without a terminal, and ash turns
	// the monitor off — so none of them reaches this state from a script,
	// and the fallback is bash's wording.
	JobHasTerminated string
	// JobHasTerminatedStatus is what that reports. Zero means 1, which is
	// the one measured answer.
	JobHasTerminatedStatus int

	// JobNotUnderJobControl is the other half of the same refusal: `fg` or
	// `bg` in a shell with no job control, for the dialect that reads its
	// operand *first* and reaches this only once the spec has resolved to a
	// job it holds. Two verbs: the builtin's name and the spec as written.
	//
	// No shell in the panel resumes a job without job control, so this is a
	// difference of wording and timing rather than of whether the job runs.
	// Measured 2026-09-13 from a script with no terminal:
	//
	//	dash          fg: job %1 not created under job control    status 2
	//	dash, no spec fg: job (null) not created under job control  status 2
	//
	// The empty fallback is the same sentence NoJobControl's speakers use,
	// which is what the bare shell says: refusing without saying why is the
	// one answer no member gives on this route.
	JobNotUnderJobControl string

	// JobNotUnderJobControlStatus is what that reports. Zero means 1, which
	// is what every other refusal on this route costs; dash reports 2.
	JobNotUnderJobControlStatus int

	// AbsentJobSpec is what goes in that message's spec verb when `fg` or
	// `bg` was given no operand at all.
	//
	// dash writes `(null)`: the message runs the operand through its own
	// formatter and there is no operand, so its C library prints the null
	// pointer that way. It is not a job spec any script could write, and
	// reproducing it is the difference between matching dash's line and
	// printing one with a hole in it.
	//
	// Empty leaves the verb empty, which is every other member — none of
	// them has a message that shows the spec of a builtin given none.
	AbsentJobSpec string

	// NoCurrentJob is a bare `fg` or `bg` with no current job — an empty
	// table, or one whose only job has been reported done. One verb: the
	// builtin's name.
	//
	// Without job control every member but dash refuses before it looks
	// (JobControlAbsenceIsReportedFirst), so dash's `fg: No current job`, at
	// status 2, was the first column measured. With the monitor on the others
	// reach it too, and measured 2026-10-04 (`set -m; fg` and `set -m; sleep
	// 0 & sleep 0.3; jobs; fg`, under a terminal where the shell needs one):
	//
	//	bash 5.3, 3.2, --posix   fg: current: no such job, 1   (#5860)
	//	zsh 5.9.2                fg: no current job, 1
	//	ksh93                    nothing at all, 1
	//
	// bash names the spec it defaulted to, as its bare `disown` does — see
	// DisownNoCurrentJob. A separate sentence from NoSuchJob, and it has to
	// be: dash's NoSuchJob names the spec, and a builtin with no operand has
	// none to name.
	NoCurrentJob string

	// NoCurrentJobStatus is what that reports. Zero means 1; dash reports 2.
	NoCurrentJobStatus int

	// NoJobControlAtStartup is what an *interactive* shell says because it
	// wanted the monitor and had no terminal to run one on. No verbs.
	//
	// A different sentence from NoJobControl, which is a builtin refusing an
	// operand. This one is nobody asking: the shell decided for itself at
	// startup and is reporting what it could not have.
	//
	// Measured 2026-09-05 with no terminal on any of the three standard
	// streams, scratch HOME and scratch HISTFILE, on `-i script.sh`, `-i -c`
	// and `-i -s` alike — the same line on all three, and on none of the
	// non-interactive routes:
	//
	//	bash 5.3.15   bash: no job control in this shell
	//	bash 3.2.57   bash: no job control in this shell
	//	bash as `sh`  sh: no job control in this shell
	//	dash          <name>: 0: can't access tty; job control turned off
	//	ksh93u+       nothing — it runs the monitor without a terminal
	//	zsh 5.9.2     nothing
	//
	// Empty says nothing, which is two of the four and is the base's answer:
	// the standard does not have the shell remark on it.
	//
	// One shell writes a second line *above* this one; see
	// CannotSetTerminalProcessGroup, which is that line.
	NoJobControlAtStartup string

	// CannotSetTerminalProcessGroup is the line bash 5.3 writes above
	// NoJobControlAtStartup, naming the process group it could not hand the
	// terminal to. One verb: `%[1]d` is the process group.
	//
	// Measured 2026-09-12 with no terminal on any of the three standard
	// streams, on `-ic` and `-lic` alike:
	//
	//	bash 5.3.15   bash: cannot set terminal process group (91050): Inappropriate ioctl for device
	//	bash as `sh`  the same, under its own name
	//	bash 3.2.57   nothing — only the line below it
	//	dash          nothing
	//	ksh93u+       nothing
	//	zsh 5.9.2     nothing
	//
	// So bash 5.3 is the single column out of six this shell did not match
	// on the `-ic` route, which is the shape a caller writes when it wants a
	// person's aliases in scope and has no terminal to offer (#1036).
	//
	// It was left out on purpose once, for three reasons, and each has since
	// stopped holding. That bash 3.2.57 does not write it made it "one
	// version's extra line" — but this dialect models 5.3 everywhere else,
	// and the older build's silence is recorded in its own column rather
	// than being this dialect's answer. That it reports an ioctl this shell
	// does not make is still true, and is the reason the errno half is fixed
	// text rather than a rendered error: the *fact* being reported — an
	// interactive shell that could not have the terminal — is one this shell
	// establishes for itself, and how it is worded is what Diagnostics is
	// for. And that the number is different every run stopped mattering when
	// the harness began masking it: `process group (N)`, masked rather than
	// dropped, because *that it named one* is part of the complaint.
	//
	// Which number goes in it is the caller's — see terminalProcessGroup,
	// which measures the two answers bash gives: the group it is in, and -1
	// where it already leads that group.
	//
	// Empty says nothing, which is five of the six columns and the base's
	// answer.
	CannotSetTerminalProcessGroup string

	// NoJobControlAtStartupNamesTheScript puts `$0` in front of that remark
	// rather than the shell's own name. dash and only dash, of the two that
	// say anything: it writes `<script>: 0: can't access tty; job control
	// turned off` on `-i script.sh` and `/bin/dash: 0: …` on `-i -c` and
	// `-i -s`, which is `$0` on all three. bash writes its own name on all
	// three, `-i script.sh` included, and never the script's.
	//
	// A field rather than a reading of InvocationNamesTheUnreadLine, which
	// dash is also the only one to set. One shell answering two questions the
	// same way is not evidence that they are one question.
	NoJobControlAtStartupNamesTheScript bool

	// NoJobControlAtStartupNamesTheBaseName writes the last element of the
	// path the shell was invoked by rather than the path itself, for those
	// two remarks and for nothing else.
	//
	// bash and only bash, and it is the one place bash does it: measured
	// 2026-09-21, `/opt/homebrew/bin/bash -i -c true` with no terminal
	// writes `bash: cannot set terminal process group …` and `bash: no job
	// control in this shell`, while `/opt/homebrew/bin/bash -c nosuchcmd`
	// from the same directory writes `/opt/homebrew/bin/bash: line 1:
	// nosuchcmd: command not found`. So it is not a general reading of how
	// this shell names itself and cannot be one — the same binary writes
	// both spellings within one run.
	//
	// The base name and nothing more: invoked through a link named
	// `mybash` it writes `mybash`, and as a login shell with an argv[0] of
	// `-bash` it writes `-bash`, leading dash and all.
	//
	// dash, the only other column that speaks here, writes the path as it
	// was given — `/bin/dash: 0: can't access tty; job control turned off`
	// — so this is a field rather than a rule, and it is a different field
	// from the one above it: which *name* is written and which name is
	// *shortened* are two questions, and dash answers the first one way and
	// the second the other.
	//
	// It shows wherever a shell is started by an absolute path with no
	// terminal, which is every suite file that drives `$THIS_SH -i` from a
	// here-document — two lines per inner shell, and fourteen of them in
	// one file of bash's own suite (#2298).
	NoJobControlAtStartupNamesTheBaseName bool

	// NoJobControlAtStartupIsLocated writes that remark with the route's own
	// location at line 0 in front of it, rather than with the name alone.
	//
	// BusyBox ash's. Measured 2026-10-15 on v1.37.0 in the pinned image,
	// with no terminal:
	//
	//	ash -i FILE     FILE: line 0: can't access tty; job control turned off
	//	ash -i -c …     ash: can't access tty; …
	//	ash -i, -i -s   ash: can't access tty; …
	//
	// which is the remark located as any diagnostic on the route is — a line
	// on the script route and none on the other two — at a line the program
	// has not reached. dash writes `0:` on all three, which is
	// InvocationNamesTheUnreadLine and not this (#6695).
	NoJobControlAtStartupIsLocated bool

	// LeavingAPromptSession is what an interactive shell writes as its
	// prompt session ends, on the error stream, after the last prompt it
	// drew. No verbs.
	//
	// Measured 2026-09-21 two ways per column — a `^D` at a pseudo-terminal,
	// and `-i` on a pipe both with a trailing `exit 3` and without one, each
	// under `env -i` with a scratch HOME and no startup files:
	//
	//	bash 5.3.20   exit
	//	bash 3.2.57   exit
	//	zsh 5.9.2     nothing
	//	ksh93u+       nothing
	//	dash          nothing
	//
	// The two routes are one answer and not two: the line appears once
	// whether the session ended because the input ran out or because `exit`
	// ran, so it is the session ending that is reported rather than either
	// way of ending it.
	//
	// Empty says nothing, which is four of the five and is the base's answer.
	// dash, ksh93 and BusyBox ash do end the prompt's line when the *input*
	// runs out, with a bare newline and no word, and not when `exit` runs;
	// that is Semantics.PromptEndOfInputEndsTheLine (#6330).
	//
	// It is the *prompt session* and not every exit of an interactive shell:
	// measured the same day, `bash -i script.sh` whose script runs `exit 3`
	// writes nothing, where `bash -i -c 'exit 3'` writes the line. The
	// second of those is the front end's own route rather than the prompt's,
	// and LeavingIsAlsoSaidOnTheseRoutes is what carries it.
	LeavingAPromptSession string

	// LeavingALoginSession is LeavingAPromptSession's word for a login shell,
	// on every route that says that word. Empty is the same word either way.
	//
	// Measured 2026-10-04 against bash 5.3.20, no startup files: through a
	// pseudo-terminal, `exit`, `exit 3`, `exit` with a job running and `^D`
	// all write `logout` under `-l` and under an argv[0] of `-bash`, and
	// `exit` without either; `-l -i -c exit` writes `logout` where `-i -c
	// exit` writes `exit`. The `logout` builtin itself writes nothing on any
	// of them — see Runner.WithholdLeavingWord.
	LeavingALoginSession string

	// EndOfInputRefused is what an interactive shell says when it refuses
	// the end-of-input key at an empty prompt, which it does under the
	// dialect's ignore-EOF setting (see repl.EditorStyle.IgnoreEndOfInput*).
	// No verbs. Empty says the dialect never refuses, whatever its options
	// say, which is three of the five and the base's answer.
	//
	// Measured 2026-10-06 through a pseudo-terminal with a two-row prompt:
	//
	//	bash 5.3.20  `set -o ignoreeof`  Use "exit" to leave the shell.
	//	zsh 5.9.2    `setopt ignoreeof`  zsh: use 'exit' to exit.
	//
	// The `zsh` in the second is the shell's own and not argv[0]: a symlink
	// named `myzsh` writes the same line.
	EndOfInputRefused string

	// EndOfInputRefusedInALoginSession is EndOfInputRefused's line for a
	// login shell. Empty is the same line either way. Measured the same day:
	//
	//	bash -l      Use "logout" to leave the shell.
	//	zsh -l       zsh: use 'logout' to logout.
	EndOfInputRefusedInALoginSession string

	// LeavingIsAlsoSaidOnTheseRoutes names the invocation routes that write
	// LeavingAPromptSession's word without ever drawing a prompt: an
	// interactive shell reached by one of them says it as `exit` runs.
	//
	// The same word and a second question, because the panel splits the two
	// apart. Measured 2026-09-21, `env -i` with a scratch HOME and no
	// terminal on any of the three standard streams:
	//
	//	route                                 bash 5.3.20 and 3.2.57
	//	-i -c 'exit 3'                        exit
	//	-i on a pipe, `exit 3` typed          exit
	//	-i on a pipe, the input runs out      exit
	//	-i script.sh whose script exits       nothing
	//	no -i at all, any route               nothing
	//
	// zsh 5.9.2, ksh93u+ and dash write nothing on any of the five, which is
	// the empty set and the base's answer.
	//
	// The fourth row is why this is a set of routes rather than "an
	// interactive shell says so on the way out": the same binary is
	// interactive there — `$-` has `i` — and runs the same `exit`, and says
	// nothing. bash's answer is the command string alone: the prompt's two
	// rows are the session's own word and belong to LeavingAPromptSession,
	// and a named script is silent.
	//
	// **Which routes**, and not how the shell ended. `-i -c true` says
	// nothing, so the route is a gate on the word and not the whole of it:
	// what the shell has to have done is run `exit`, outside any file it was
	// reading. See Runner.ExitRanOutsideAFile, which is the other half and
	// carries what was measured for it.
	LeavingIsAlsoSaidOnTheseRoutes syntax.ProgramRoutes

	// FcNoSuchEvent is the `fc` event this shell cannot reach: an empty list
	// in the dialect that reports one at all, and — where
	// Semantics.FcEventOutOfRangeIsAnError says so — a range whose two ends
	// resolved to one number the list does not hold. One verb, the event
	// number, which a wording that names no event may ignore.
	FcNoSuchEvent string

	// FcNoEventsInRange is the other half of that refusal: a range that
	// misses the list and whose two ends are *different* numbers, so there
	// is no one event to name. No verbs.
	//
	// Two wordings rather than one because the shell that refuses has two:
	// `fc -l 6 6` on a five-entry list says `no such event: 6` and
	// `fc -l 6 7` says `no events in that range`, measured together.
	FcNoEventsInRange string

	// FcNoCommandFound is `fc` given an operand that names nothing: a word
	// no entry begins with, or — under `-s` — an event that would be the
	// `fc` call itself. One verb, the operand as it was written, which
	// bash's wording names no operand and ignores.
	FcNoCommandFound string

	// FcOutOfRange is `fc` on its way to an editor, given an event past the
	// end of the list. The wording is not FcNoCommandFound's and the pair
	// was measured together: `fc -0` says this and `fc -s -0` says that, on
	// the same list and the same operand. No verbs.
	FcOutOfRange string

	// FcCurrentLineRecurses is `fc -s` or the editor road given the entry
	// this shell reads as the line it is running now. A sentence about what
	// running it would do rather than about an operand, and it names no
	// operand at all — the same words answer the event written down, the
	// event past the end of the list and the default on a list too short to
	// have anything below the threshold. Reached only where
	// Semantics.FcNewestEntryIsTheCurrentLine is yes.
	FcCurrentLineRecurses string

	// FcBackwardsRange is `fc`'s editor road given a range whose entries
	// would run newest first. It names no operand, and it is reached only
	// where Semantics.FcBackwardsRangeIsAnError is yes.
	FcBackwardsRange string

	// FcEmptyEdit is what the dialect that complains about an emptied
	// editor file says. `%[1]s` is the file's name, which is the only thing
	// in the sentence: zsh writes `read error on /tmp/zsh…`, naming a path
	// it chose and the person never saw. Reached only where
	// Semantics.FcEmptyEditIsAnError is yes.
	FcEmptyEdit string

	// OptionListingHeader opens `set -o`'s table where the dialect has one:
	// dash and ksh93 write "Current option settings" first.
	OptionListingHeader string
	// OptionListingOrder is the order `set -o` and `set +o` write their rows
	// in, where the dialect publishes one that is not a sort. Empty means
	// sorted, which is what bash and ksh93 do.
	//
	// dash is the one that needs it: its listing is its own option table's
	// order — `errexit`, `noglob`, `ignoreeof`, `interactive` — and nothing
	// derives that from the names. A name this does not mention keeps its
	// sorted place after the ones it does, so the field is a measurement of
	// what was seen rather than a claim to be exhaustive.
	OptionListingOrder []string
	// OptionListingWidth pads the name column: bash 15, dash 16, ksh93 25,
	// zsh 22. Zero means bash's.
	OptionListingWidth int
	// OptionListingTabbed puts a tab between the name and the state, which
	// bash alone does.
	OptionListingTabbed bool
	// PlusOListsActive makes `set +o` one line naming only what is on, the
	// --default form ksh93 writes, instead of re-inputtable per-option
	// lines.
	PlusOListsActive bool
	// KillListing is the shape of `kill -l` with no operands.
	KillListing KillListingForm
	// KillListingUnnamedPosition is how the bare listing writes a position
	// this platform has and this shell's own table cannot name.
	//
	// One verb: the number. `SIG%[1]d` in ksh93, whose listing writes
	// `SIG29` for the signal every other column on macOS calls INFO, and
	// `%[1]d` in dash, whose listing on Linux writes a bare `16` for the
	// STKFLT it has no name for. The two shells with this gap render it
	// differently, which is what makes it a field rather than a rule.
	//
	// Empty leaves the position out of the listing altogether — which is
	// what bash and BusyBox ash do with Linux's first three real-time
	// numbers, and what every column does on a machine whose whole range it
	// names.
	//
	// The *translating* form is not this: `kill -l 29` is the bare `29` in
	// ksh93, which is KillListLeavesAnUnnamedSignalBlank's row. The same gap
	// is spelled two ways by one shell, which is why it takes two fields
	// (#3536).
	KillListingUnnamedPosition string
	// SignalListingWritesTheAlias writes an older name wherever this shell
	// lists a signal, in place of the name its own table carries.
	//
	// ksh93 alone, and it reaches both listings rather than `kill -l`'s.
	// Measured 2026-09-17: the sixth entry of its `kill -l` is `IOT` where
	// every other column writes `ABRT`, and `trap 'x' ABRT; trap` writes
	// `IOT` there too — the same word whichever spelling set the trap, so
	// it is what this shell calls signal 6 when it is the one talking.
	//
	// Its own `kill -l 6` is still `ABRT`, which is what makes this a
	// listing preference and not a second name for the number: which names
	// the shell answers to is Semantics.SignalNamesTheShellAlsoReads, and
	// zsh reads IOT without ever writing it of its own accord (#3536).
	SignalListingWritesTheAlias bool

	// ReadArgCount is a bare `read` in the dialect that wants a name. No
	// verbs.
	ReadArgCount string

	// ArithInvalidBase refuses a base a `base#digits` literal may not name —
	// one below two, or one above what the dialect goes up to. One verb: the
	// base, as a decimal number rather than as written, which is what the
	// shell that prints it prints: `$(( 064#10 ))` is `invalid base (must be
	// 2 to 36 inclusive): 64` in zsh 5.9.2.
	ArithInvalidBase string
	// ArithEmptyExpression is `$(( ))` in the dialect that wants a primary
	// there. One verb: the expression as written, blanks and all.
	ArithEmptyExpression string

	// DigitTooGreatForBase is the reason when a literal carries a digit its
	// base does not allow, such as `08` read as octal. No verbs. It is not
	// InvalidNumber because it is a different diagnosis, and bash words the
	// two differently: `08` is "value too great for base" where a name-shaped
	// operand is an arithmetic syntax error.
	DigitTooGreatForBase string
	// ArithEmptyBaseDigits is the reason when a **named base** carries no
	// digits after its `#` — `$(( 8# ))` — in a dialect that refuses it.
	//
	// A wording of its own because bash gives it one: `invalid integer
	// constant` there, where a digit the base cannot use is `value too great
	// for base` and a base outside the range is `invalid arithmetic base`.
	// Measured 2026-09-28 on `/opt/homebrew/bin/bash` 5.3.20 and in the
	// pinned `bash:5.3.15` image, from a script file — three spellings, three
	// sentences, all three wrapped in bash's `(error token is "…")`.
	//
	// Empty falls back to InvalidNumber, which is what the columns that have
	// no special sentence for it use. See Semantics.ArithEmptyBaseDigits for
	// which columns refuse at all.
	ArithEmptyBaseDigits string
	// ArithByteIsNoDigit is the reason a literal holds a byte that is not a
	// digit in *any* base — the `#` in `010#5`, which is no base marker in a
	// dialect whose leading zero has already made the text an octal
	// constant. No verbs.
	//
	// bash alone parts it from DigitTooGreatForBase, and the line between
	// them is the base-64 alphabet rather than the base in hand. Measured
	// 2026-09-12 on bash 5.3.15:
	//
	//	08#5    value too great for base    `8` is a digit, base eight has none
	//	1@2     value too great for base    `@` is digit 62
	//	1_      value too great for base    `_` is digit 63
	//	010#5   invalid number              `#` is no digit at all
	//	0#5     invalid number              the same
	//
	// Empty means the dialect words both the same way, which ksh93 and dash
	// do — and where it is empty DigitTooGreatForBase answers both.
	ArithByteIsNoDigit string
	// NumericArgument is a builtin given an argument that is not a number,
	// such as `exit abc`. Two verbs, positional because the shells order them
	// differently: %[1]s is the builtin's name and %[2]s the argument.
	//
	// Separate from InvalidNumber, which this was folded into and should not
	// have been. They are two questions: dash answers this one "Illegal
	// number: abc" and words the arithmetic failure by an entirely different
	// route. One field cannot hold both without one dialect's answer to one
	// question being read as its answer to the other.
	NumericArgument string
	// ShiftTooMany is `shift` past the end. Two verbs, the pair
	// ShiftNegativeCount is handed — %[1]d the count as a number and %[2]s
	// the operand as written — and a format is free to ignore both, as
	// dash's does.
	//
	// Empty means the dialect says nothing about this end of the range.
	// Whether a dialect that *has* the sentence writes it is a further
	// question in exactly one shell, and Runner.ReportsShiftPastTheEnd is it:
	// bash holds the wording and withholds it until `shopt -s shift_verbose`.
	ShiftTooMany string
	// ShiftTooManyWithNoCount is the same complaint where **no count word was
	// written**, so there is no operand for the format above to name.
	//
	// Empty means the dialect words the two alike and fills the placeholder,
	// which is ksh93's answer — `shift` with nothing after it and no
	// parameters left is `shift: (null): bad number` there. bash drops the
	// slot instead: `shift: 3: shift count out of range` against a bare
	// `shift: shift count out of range`, measured 2026-09-17 on 5.3.20 and
	// 3.2.57 alike with `shift_verbose` on. One format cannot say both,
	// because what changes is whether the verb is there at all.
	ShiftTooManyWithNoCount string
	// ShiftNegativeCount is the other end of the same range: a count below
	// zero, where ShiftTooMany is one above `$#`. Two verbs, the same pair
	// ShiftTooMany's format is handed — %[1]d the count as a number, %[2]s
	// the operand as written — because the panel picks different ones:
	// bash names the word, zsh names neither, and ksh93 reuses the wording
	// it gives a count that is too large.
	//
	// Empty means the dialect does not have this complaint, which is dash's
	// answer: a negative count is a word that is not a number there, and
	// ShiftBadNumber says so. ShiftNegativeIsOutOfRange is what decides
	// which of the two is reached.
	ShiftNegativeCount string
	// GlobalCreatedInAFunction is the sentence an opt-in lint writes when an
	// assignment inside a function creates a parameter nothing else had —
	// see Runner.WarnsAboutAGlobalCreatedInAFunction, which is what decides
	// whether a dialect holding the wording writes it.
	//
	// Three verbs, in this order: %[1]s the word for what the name holds,
	// `scalar` or `array`; %[2]s the parameter's name; %[3]s the name of the
	// function the assignment was written in. The function's name twice over
	// is what the reference writes — the location in front of the sentence
	// is the function too — and a format is free to ignore any of the three.
	//
	// Empty means the dialect has no such sentence, which is four of the
	// five: zsh alone has the lint, as `setopt warncreateglobal`.
	GlobalCreatedInAFunction string
	// EnclosingScopeSetInAFunction is the sibling sentence, for an
	// assignment that reaches a parameter belonging to a scope *outside* the
	// function it was written in — a calling function's `local`, or the
	// global scope. See Runner.WarnsAboutAnEnclosingScopeSet.
	//
	// The same three verbs in the same order, because the two lints are one
	// question asked of two states of the same name and a reader comparing
	// the sentences should not have to compare their formats as well.
	//
	// Empty means the dialect has no such sentence. zsh alone has it, as
	// `setopt warnnestedvar`.
	EnclosingScopeSetInAFunction string
	// ArithFloatDigits is how many significant digits a float is written to.
	// ksh93 shows 15 and zsh 17, which is why `0.1+0.2` is 0.3 in one and
	// 0.30000000000000004 in the other from the same arithmetic. Zero means
	// 17, so a dialect that has floats and has not said is not silently
	// rounded.
	ArithFloatDigits int
	// ArithFloatKeepsPoint writes a whole float with a trailing point, so
	// `1.5+2.5` is `4.` rather than `4`. zsh alone does it, and it is what
	// keeps a float visible as one.
	ArithFloatKeepsPoint bool
	// ArithInfinity is how an infinity is written — `inf` in ksh93 and `Inf`
	// in zsh, with the sign in front of either. Empty leaves Go's own
	// spelling, which is neither.
	ArithInfinity string
	// ArithNotANumber is how a NaN is written: `nan` and `NaN` respectively.
	ArithNotANumber string
	// ArithInvalidFloatOperation is the refusal when a float reaches an
	// operator defined only on integers. One verb: %[1]s the operator.
	ArithInvalidFloatOperation string
	// ArithNegativeExponent is the refusal when `**` meets an exponent
	// below zero in a dialect whose answer is an error rather than a float.
	ArithNegativeExponent string

	// SelectPrompt is what `select` asks with when PS3 is unset. No verbs.
	// bash and ksh93 write `#? ` and zsh writes the same two characters the
	// other way round, which makes it a value rather than an axis.
	SelectPrompt string
	// ArithError wraps a failed arithmetic expansion. Three verbs, all
	// positional because the shells order them differently and not every
	// shell uses all three: %[1]s is the expression as written, %[2]s the
	// reason, and %[3]s the token the failure is attributed to.
	//
	// Only bash names a token. The other three formats simply do not mention
	// %[3]s, which costs nothing — an indexed format ignores arguments past
	// the highest index it uses.
	ArithError string
	// ArithOperandExpected is the reason when an expression wanted a value
	// and found something that could not be one: `$((%))`, `$((1+&2))`. One
	// verb, the text from the refused byte to the end of the expression,
	// which only the shells that name anything here use.
	//
	// It is a reason rather than a message for the same purpose the others
	// here are: ArithError wraps it, so a dialect states the reason once and
	// the shape once instead of repeating the shape in every reason.
	//
	// Empty falls back to ArithExpressionRanOut, which is what the two
	// dialects that word the two failures identically want.
	ArithOperandExpected string
	// ArithIncrementNeedsAPlace is `++` or `--` on something that cannot be
	// assigned to — `$(( 1++ ))`. One verb: the operator, which two of the
	// four shells that reach the failure leave out of the sentence and which
	// a format is free to ignore.
	//
	// Measured 2026-09-14, `-c` under `env -i PATH=/usr/bin:/bin`:
	//
	//	ksh93   1++ : assignment requires lvalue
	//	zsh     bad math expression: lvalue required
	//	bash    1++ : arithmetic syntax error: operand expected
	//	                                 (error token is "+ ")
	//	dash    arithmetic expression: expecting primary: " 1++ "
	//
	// Only the first two reach this. bash and dash refuse the text while
	// *reading* it — neither has a postfix operator to apply to a literal,
	// so there is no lvalue question for them to answer — and their rows are
	// recorded rather than held here, because a wording written for them
	// would put this sentence where the panel writes a reading failure.
	//
	// `$(( ++1 ))` parts the same two pairs the other way round: bash and
	// dash answer **1**, reading the two signs rather than an operator, and
	// ksh93 and zsh write the sentence above (#2420).
	ArithIncrementNeedsAPlace string
	// ArithAssignToNonPlace is the reason when an arithmetic *assignment*
	// stands against something that is not a place: `$(( 7=4 ))`,
	// `$(( 1+2=3 ))`, `$(( (1)=2 ))`. No verb — the panel names the text in
	// the shape ArithError already gives it, and none of the three sentences
	// quotes the operator.
	//
	// Measured 2026-09-22, `-c` under `env -i PATH=/usr/bin:/bin`:
	//
	//	bash    7=4 : attempted assignment to non-variable
	//	                                 (error token is "=4 ")
	//	ksh93    7=4 : assignment requires lvalue
	//	zsh     bad math expression: lvalue required
	//
	// Empty falls back to ArithIncrementNeedsAPlace, which is what the two
	// shells that reach the same complaint through `++` already hold, and
	// then to ArithOperatorExpected for a dialect with neither.
	ArithAssignToNonPlace string
	// ArithIllegalByte is the reason when the arithmetic reader met a byte
	// that is part of no token at all, at a position where the expression
	// could legally have stopped: `$((@))` and `$((1 @))` are
	// `illegal character: @` in the one shell that has this sentence.
	//
	// One verb, the refused byte — not the text from it to the end of the
	// expression, which is what ArithOperandExpected takes. The two sentences
	// name different things about the same failure, which is why this cannot
	// be a second wording of that field.
	//
	// Empty falls back to ArithOperandExpected, which is right for the three
	// dialects that have no such sentence — and they never reach it anyway,
	// because the kind is only produced where Dialect.ArithBytesRefusedOutright
	// names the byte.
	ArithIllegalByte string
	// ArithBadFloatConstant is what a dialect with floating point says about
	// a refused token that *begins with a point*, where it says something
	// other than either operand complaint.
	//
	// A whole sentence rather than a reason: the one shell that has it writes
	// it instead of the wrapper its other math refusals get. Measured
	// 2026-09-11 and 2026-09-12 on zsh 5.9.2, where `$(( .foo ))` is
	//
	//	bad floating point constant
	//
	// against `bad math expression: operand expected at `%'` for a refusal in
	// the same position on a token that does not begin with a point. No
	// verbs: the text is not named at all.
	//
	// The point is the whole of the rule, and it is measured rather than
	// assumed — `$(( .foo ))`, `$(( 1 + .foo ))`, `$(( 1..2 ))`, `$(( . ))`,
	// `$(( 1 . 2 ))`, `$(( a.b ))`, `$(( .5.5 ))`, `$(( 0x.f ))` and
	// `$(( a[.k] ))` all answer this way, while `$(( 1.e ))`, whose refused
	// token is `e `, gets the ordinary operator complaint. So a point that
	// begins a token commits that shell to reading a floating literal, and
	// failing to is a *third* refusal rather than a wording of either
	// (#1889).
	//
	// Empty is every other dialect, including the other one in the panel
	// with floats: ksh93 answers the same expressions with its operand
	// complaints, so this is a value one dialect holds and not an axis.
	ArithBadFloatConstant string

	// ArithDoubledPointInTheNumeral is the sentence one dialect gives an
	// expression whose leading numeral met a second point directly after its
	// first — `1..2`, `..1`, `0x1..2`. One verb: the expression's text, with
	// whatever blanks it was written with.
	//
	// The character named is always the point, because the point is what the
	// shape is: there is no row in the panel where this sentence names
	// anything else, so it is written into the wording rather than passed.
	//
	// Measured 2026-09-15 on ksh93u+ 2012-08-01. It is the *front* of the
	// expression and nowhere else — `$(( 1 + 3..4 ))` is the ordinary
	// `arithmetic syntax error`, with the same literal in the same spelling —
	// and a subscript is its own expression, so `$(( a[1..2] ))` reaches it
	// with the subscript's text. See doubledPointInTheLeadingNumeral for the
	// probe table that fixes the boundary.
	//
	// Empty is every other column: bash, zsh and dash have no such sentence
	// and refuse `1..2` the way they refuse any bad operand (#2817).
	ArithDoubledPointInTheNumeral string
	// ArithExpressionRanOut is the reason when an expression wanted a value
	// and reached the end of the text instead: `$((1+))`, `$((~))`. One verb,
	// the operator that was left wanting, which only the shell that names one
	// uses.
	//
	// A separate field from ArithOperandExpected because two of the panel
	// word the two apart — ksh93 has "more tokens expected" against
	// "arithmetic syntax error", and zsh "operand expected at end of string"
	// against "operand expected at `%'". One field had to pick one of them,
	// and picking the end-of-input wording made every found-a-token failure
	// claim the expression had run out. bash words both the same way, which
	// is why it went unnoticed: it is the column a conformance number is
	// usually read against.
	ArithExpressionRanOut string
	// ArithFailureStatus is the status a failed arithmetic expression carries.
	// bash and ksh93 report 1, the status of a command that failed, because
	// they find the failure while *expanding* rather than while parsing — we
	// find it earlier, so the difference has to be stated. Zero means the
	// dialect's general syntax-error status, which is what dash, zsh and
	// BusyBox ash leave it at.
	//
	// Measured 2026-09-20 across all seven columns over `echo $((1 @))`: 1 in
	// bash 5.3, bash-as-`sh`, bash 3.2, ksh93u+ and zsh 5.9.2, and 2 in dash
	// and BusyBox ash. So zero is already the right answer for zsh, whose
	// general syntax-error status is 1, and for the two whose is 2. ksh93 is
	// the column the count left out and the one that most needs the field:
	// its own general syntax-error status is 3, which is what it answers for
	// `` `fi' unexpected `` in the same run.
	ArithFailureStatus int
	// ArithBadOperator is the reason when text where an operator belonged
	// could not have been one — `1 @`. bash alone words it separately from an
	// operand standing in an operator's place; empty falls back to
	// ArithOperatorExpected, which is what the other four dialects want.
	//
	// Measured 2026-09-20 across all seven columns, `$((1 @))` against
	// `$((1 2))`: bash 5.3 and bash-as-`sh` say `invalid arithmetic
	// operator` against `arithmetic syntax error in expression`, bash 3.2
	// the same pair without the word `arithmetic` in front, and dash, ksh93
	// and BusyBox ash answer both with one sentence. zsh answers both with
	// `operator expected at …` — its `@` is the *illegal character*
	// sentence, which is ArithIllegalByte and a third thing, so `1 #` and
	// `1 $` are what tell that column apart.
	ArithBadOperator string
	// ArithUnmatchedCloseParen is the reason when a `)` closing nothing is
	// left over after a complete expression — `x="3)"; $(( x ))`. Measured
	// 2026-10-02: zsh 5.9.2 `bad math expression: unexpected ')'`, ksh93u+
	// `unbalanced parenthesis`. Empty falls back to ArithOperatorExpected,
	// which is bash 5.3.20's `arithmetic syntax error in expression` for it.
	ArithUnmatchedCloseParen string
	// ArithColonInAGroup is the reason when a group meets a `:` where its
	// `)` belongs — a colon no `?` asked for. ksh93: measured 2026-10-04 on
	// ksh93u+ 2012-08-01, `$(( (1:2) ))`, `$(( (1 :2) ))`, `$(( (x:) ))`
	// and the subscript `${a[(rn:2:)*a]}` are each `unbalanced parenthesis`,
	// where `$(( (1 2) ))` keeps `arithmetic syntax error` and `$(( 1:2 ))`
	// outside a group is the invalid-character sentence. Empty falls back to
	// what any other text in that place draws.
	ArithColonInAGroup string
	// ArithGroupWordsTheLeftover words a group that met, where its `)`
	// belongs, text that could begin no operand as that text would be
	// worded after a complete expression — keeping ArithMissingCloseParen
	// for an operand standing there. See syntax.Error.GroupLeftover.
	//
	// bash: measured 2026-10-16 on 5.3.20 (3.2.57 agrees, with its older
	// `syntax error:` prefix), from a file. `$(( (1;2) ))`, `(1 @)`, `(1 })`
	// and `(1 a;)` are `invalid arithmetic operator` and `((1) ;)` is
	// `operand expected`, each exactly what the same leftover draws outside
	// a group; `(1 2)`, `(1 a)`, `(1 ~)`, `(1 !)` and `(1:2)` keep ``missing
	// `)'`` (#6803).
	ArithGroupWordsTheLeftover bool
	// ArithRefusedByteInAGroup is the reason when a group meets, where its
	// `)` belongs, a byte the dialect's reader refuses outright — what
	// ArithIllegalByte words outside a group. No verbs: it quotes nothing.
	//
	// zsh: measured 2026-10-16 on 5.9.2, `$(( (1;2) ))`, `(1 @)`, `(1 })`,
	// `(1 \")` and `((1) ;)` are `bad math expression: ')' expected`, where
	// `1;2` outside a group is `illegal character: ;` and an operand in the
	// group — `(1 a)`, `(1 ~)`, `(1 (2))` — keeps `operator expected at`
	// (#6803). Empty words it as any other leftover in the group.
	ArithRefusedByteInAGroup string
	// ArithConditionalThen and ArithConditionalElse are a conditional missing
	// one of the two values it chooses between: `$(( 1 ? ))` and
	// `$(( 1 ? 2 : ))`. No verbs. Empty falls through to the ordinary
	// end-of-input sentence, which is what two of the four answer with.
	//
	// Two fields because the panel cuts them two ways at once. Measured
	// 2026-09-12:
	//
	//	              1 ?                                1 ? 2 :
	//	bash 5.3.15   expression expected                expression expected
	//	ksh93u+       ':' expected for '?' operator      more tokens expected
	//	zsh 5.9.2     operand expected at end of string  the same
	//	dash          expecting primary                  expecting primary
	//
	// bash parts a conditional's missing value from an ordinary one and
	// writes the same sentence in both positions; ksh93 does the opposite,
	// reporting the colon it is still waiting for in the first and its
	// ordinary end of input in the second. One field cannot hold both cuts.
	ArithConditionalThen string
	ArithConditionalElse string
	// ArithConditionalColon is a conditional whose two values are not parted
	// by a `:`: `$(( 1 ? 2 ))`. No verbs. All four word it and no two agree
	// — bash `` `:' expected for conditional expression ``, ksh93 `':'
	// expected for '?' operator`, zsh `':' expected`, dash `expecting ':'`.
	ArithConditionalColon string
	// ArithColonWithoutQuestion is a `:` standing where no `?` opened a
	// conditional, in the dialect that reads the byte as a math token
	// wherever it is written: `$(( 1 : 2 ))` is `':' without '?'` in zsh.
	// No verbs.
	//
	// Reachable only under syntax.Dialect.ArithColonIsAToken, which is what
	// gets a reader far enough to know a second value was there. Everywhere
	// else the colon is leftover text and earns ErrArithOperator's sentence.
	ArithColonWithoutQuestion string
	// ArithColonWithoutQuestionLine is the *whole* line one dialect writes
	// for a stray `:`, in place of the `<expression>: <reason>` shape
	// ArithError holds. It takes the expression as `%[1]s`.
	//
	// ksh93 alone, and it is one construct reversing that shell's own order:
	// `$(( 1 : ))` there is `:: invalid character in expression -  1 : ` —
	// the offending byte first, then the reason, then the expression after a
	// ` - `. Every other math complaint it makes is `<expression>:
	// <reason>`, which is what ArithError holds, so this is a shape and not
	// a wording.
	//
	// Measured 2026-09-12 over every printable byte in `$(( 1 <byte> ))`:
	// `:` is the only one that takes this order. `@`, `$`, `;`, `\`, `'`,
	// `{`, `]`, `.`, `_` and `~` are all the ordinary `<expression>:
	// arithmetic syntax error`, `?` has a sentence of its own in the
	// ordinary order, and `,`, `"`, `#` and `||` are not failures there at
	// all. A leading colon is ordinary too — `$(( : 1 ))` is ` : 1 :
	// arithmetic syntax error` — because that one wants a *value* and never
	// reaches the leftover reading.
	//
	// Empty means the dialect writes the ordinary shape, which is five of
	// the six columns.
	ArithColonWithoutQuestionLine string
	// ArithCharacterMissing is the reason when the character-code operator
	// has nothing after it to take the code of: `$((##))`.
	//
	// Only the dialect with the operator can reach it, and it words the
	// failure as neither an operand nor an operator one — `character missing
	// after ##`, naming the two-character spelling whichever was written.
	ArithCharacterMissing string
	// ArithBadOutputFormat is the reason when a bracketed output-format
	// specifier could not be read: `$(( [#] 1 ))`, `$(( [foo] 1 ))`,
	// `$(( [# 16] 1 ))`. One verb: the specifier as written.
	//
	// Only the dialect with the construct can reach it, and it words the
	// failure as being about the specifier rather than about an operand —
	// `bad output format specification`, which names nothing at all.
	ArithBadOutputFormat string
	// ArithBadBaseSyntax is the reason when the brackets held nothing but
	// digits — `$(( [16] 255 ))` — which the same dialect words apart from
	// the specifier it could not read: `bad base syntax`.
	//
	// Empty falls back to ArithBadOutputFormat, so a dialect that reached the
	// construct without making the distinction would say one thing for both.
	ArithBadBaseSyntax string
	// ArithMissingCloseParen is the reason when a parenthesised group read a
	// complete value and then met text that could neither continue it nor
	// close it: `$(( (echo a) ))`. One verb: the text from the leftover to
	// the end of the expression, the same span the leftover reasons name.
	//
	// Two of the panel have a sentence for it that they give no other
	// leftover — measured 2026-09-17, bash 5.3.20 writes ``missing `)'`` and
	// dash 0.5.12 `expecting ')'`, where each words plain leftover text
	// `arithmetic syntax error in expression` and `expecting EOF`. zsh 5.9.2,
	// ksh93u+ and BusyBox ash say for the unclosed group exactly what they
	// say for any leftover, so empty falls back to ArithOperatorExpected and
	// those three need no answer here.
	ArithMissingCloseParen string
	// ArithOperatorExpected is the reason when an expression has something
	// left over: `$((1 2))`. Same verb, and one shell puts it inside the
	// reason — "operator expected at `2'".
	ArithOperatorExpected string
	// ArithBlamedTextShownTo is how many bytes of the text an arithmetic
	// parse failure blames are shown before the rest is cut and `...`
	// written in its place; zero shows it all. Measured 2026-10-02 on zsh
	// 5.9.2: `(( 1 abcdefghijk ))` is ``operator expected at
	// `abcdefghij...'``, `(( 1 abcdefghi ))` names `abcdefghi ` whole — ten
	// bytes with the space — and `é€abcdef` is cut after `é€abcde`, which is
	// bytes rather than characters. bash 5.3.20 names `abcdefghijk ` whole
	// (#5138).
	ArithBlamedTextShownTo int
	// DivisionByZero is the reason itself, which dash and ksh93 spell
	// differently. No verbs.
	DivisionByZero string
	// BareSubscriptUnclosed is what an unbraced `$name` says when the `[`
	// behind it is never closed inside the word — `$a[1 2]`, where the blank
	// ends the word and the subscript with it. No verbs: the one shell that
	// refuses it names neither the parameter nor the brackets.
	//
	// Only a dialect whose grammar has the unbraced subscript can reach it,
	// and only where the run reads those brackets as a subscript at all —
	// see interp.Semantics.BareSubscriptIsASubscript, which is what the same
	// line answers differently under `setopt ksharrays`.
	//
	// Its own field rather than a reuse of EmptyParamSubscript, whose
	// wording coincides in that shell for the reason the two constructs
	// share a complaint there and not because they are one question: that
	// one is a subscript that was *written* and came out empty, this one is
	// a subscript that was never finished. A dialect that told them apart
	// would need them apart, and tying them together is how a change to one
	// site silently moves the other.
	BareSubscriptUnclosed string
	// EmptyParamSubscript is what `${a[]}` says where the dialect refuses it
	// with a sentence of its own rather than with its bad-substitution one.
	// No verbs.
	//
	// Empty for four of the five refusing columns: bash 5.3, that binary as
	// `sh`, bash 3.2 and dash all give the ordinary bad-substitution
	// sentence, subject and all — `[${a[]}]: bad substitution` in bash,
	// naming the quoting run, and a bare `Bad substitution` in dash. zsh
	// alone has its own, `invalid subscript`, which is the subscript
	// machinery's complaint and carries no name.
	//
	// Its own field rather than a reuse of ArithEmptySubscript, whose
	// wording coincides in that shell and does not in bash: there the
	// arithmetic site says `a[]: bad array subscript` and carries on, where
	// this site refuses the expansion outright. Whether the sites agree is a
	// fact about each dialect, and one field for both would tie a change on
	// either to the other. See Semantics.EmptyParamSubscriptIsAnError.
	EmptyParamSubscript string
	// UnboundBareArrayNamesElementZero names the *element* a bare array name
	// stands for when `set -u` refuses it, rather than the array.
	//
	// Measured 2026-09-15 under `env -i PATH=/usr/bin:/bin`, with
	// `a=(x y z); unset "a[0]"; set -u; echo "[$a]"`:
	//
	//	ksh93u+     a[0]: parameter not set
	//	bash 5.3    a: unbound variable
	//
	// Both refuse; they part over what the sentence names. zsh is not a
	// third answer to this question — there `unset "a[0]"` is itself refused
	// and `$a` is still the whole array — and dash has no arrays.
	//
	// Only where the array is still there and the bare read found nothing at
	// its first element: `unset a` then `$a` names `a` in that column too.
	// See Runner.unboundSubject (#2818).
	UnboundBareArrayNamesElementZero bool
	// UnboundElementNamesTheSubscriptsValue says the `set -u` refusal for a
	// subscript that named no element writes back what the subscript *came
	// to* rather than the text that was typed.
	//
	// Measured 2026-09-15 under `env -i PATH=/usr/bin:/bin`, with
	// `i=9; a=(x); set -u; echo "${a[$i]}"`:
	//
	//	bash 5.3    a[$i]: unbound variable
	//	zsh 5.9.2   a[$i]: parameter not set
	//	ksh93u+     a[9]: parameter not set
	//
	// All three write `a[9]` for a subscript typed as `9`, so only one that
	// had to be expanded tells them apart — which is why this is a field
	// rather than something the subject could be read off the source for.
	//
	// ksh93 goes one step further than this reaches and names the
	// *evaluated* index: `${a[1+8]}` is `a[9]` there, where this writes the
	// expanded text back and says `a[1+8]`. Recorded rather than reproduced.
	// The index is evaluated deep inside the subscript read and the refusal
	// is made at the expansion, so carrying the number out to it would mean
	// either threading it through every reading of a subscript or evaluating
	// the brackets a second time — and a second evaluation runs a command
	// substitution written in them twice.
	UnboundElementNamesTheSubscriptsValue bool
	// ParamErrorNamesTheArray writes the bare name back when `${a[9]:?word}`
	// refuses, where the rest of the panel writes the subscript with it.
	//
	// Measured 2026-09-18, `env -i HOME=… PATH=/usr/bin:/bin LC_ALL=C`, from
	// a script file with each row in a subshell, `a=(x y z)` and
	// `typeset -A m; m[k]=v`:
	//
	//	                bash 5.3.20   zsh 5.9.2    ksh93u+ 2012-08-01
	//	${a[9]:?m}      a[9]: m       a[9]: m      a: m
	//	${nope[1]:?m}   nope[1]: m    nope[1]: m   nope: m
	//	${m[q]:?m}      m[q]: m       m[q]: m      m: m
	//	${nope:?m}      nope: m       nope: m      nope: m
	//
	// Row four is the control: with no subscript written there is nothing to
	// leave out, and all three name the same thing.
	//
	// Its own field and not a reuse of UnboundBareArrayNamesElementZero or of
	// Diagnostics' other subject rules, because the one column that answers
	// this way answers the **other** subject the opposite way: the same
	// ksh93u+ writes `a[9]: parameter not set` for `set -u` on `${a[9]}`. A
	// shared subject would have to be wrong at one of the two sites, which is
	// why Runner.paramErrorSubject is a function of its own rather than a
	// call to Runner.unboundSubject (#3241).
	ParamErrorNamesTheArray bool
	// WholeArrayCountNamesTheBareName writes `a` rather than `a[@]` when
	// `set -u` refuses to count what the name holds.
	//
	// Measured 2026-09-18, `env -i HOME=… PATH=/usr/bin:/bin LC_ALL=C`, from
	// a script file under `set -u` with `a` never set:
	//
	//	              bash 5.3.20              bash 3.2.57              zsh 5.9.2
	//	${#a[@]}      a: unbound variable      a: unbound variable      a[@]: parameter not set
	//	${#a[*]}      a: unbound variable      a: unbound variable      a[*]: parameter not set
	//	${a[@]}       counted, no refusal      a[@]: unbound variable   a[@]: parameter not set
	//
	// Row three is the control and it is why this is a field of its own
	// rather than a reading Runner.unboundSubject could take from the
	// expansion: the column that drops the brackets under a **count** writes
	// them back for the whole-array *value* one row down, so the subject
	// follows the construct rather than the subscript. See
	// Runner.wholeArrayCountSubject, and Semantics.WholeArrayCount for what
	// decides whether there is a sentence to name anything in.
	WholeArrayCountNamesTheBareName bool

	// SubscriptIsAnIndexAndARange is what a subscript says when one reading
	// of it needs the single index it named and another makes it a span. No
	// verbs: the one shell that has both constructs names neither the array
	// nor the subscript.
	//
	// Two shapes reach it, and both are that collision. `${(k)x[1,2]}` asks
	// for the index a subscript named and is handed a pair; `${a[(i)q,2]}`
	// opens a pair with a group whose letter answers an index. Measured on
	// zsh 5.9.2, both are `invalid subscript` at status 1 — the same
	// sentence `${a[]}` gives there and a different construct, which is why
	// this is its own field rather than a second use of EmptyParamSubscript.
	// A dialect that had one of the two constructs and worded it otherwise
	// would need them apart.
	SubscriptIsAnIndexAndARange string
	// ArithEmptySubscript is the complaint about a subscript written with
	// nothing between the brackets where an expression reads it: `$(( a[] ))`,
	// which is what `$(( a[$w] ))` is once an empty `$w` has gone in. One
	// verb, the name — used by the dialect that names it and ignored by the
	// one whose sentence is about the subscript rather than about the name.
	//
	// Two of the three shells that reach it write something, and they write
	// different shapes: `m[]: bad array subscript` names the subscript back
	// and `invalid subscript` names nothing at all. Which of them a dialect
	// writes, and whether the expression survives it, is
	// Semantics.EmptyArithSubscript; this is only the wording.
	ArithEmptySubscript string
	// ArithEmptySubscriptWrittenTwice writes ArithEmptySubscript twice for
	// each read of the empty subscript, which is what bash does: measured
	// 2026-10-04 on 5.3.20, `$(( a[] ))` is two identical lines and
	// `$(( a[] * a[] ))` is four, with the expression carrying on at zero.
	ArithEmptySubscriptWrittenTwice bool
	// ArithEmptySubscriptTarget is the same emptiness where the brackets name
	// a place to *write*: `(( m[] = 4 ))` and `(( m[]++ ))`. One verb, the
	// name, and the sentences carry their own brackets because the two shells
	// that write one put them in different places.
	//
	// A field of its own rather than a second use of ArithEmptySubscript,
	// because the same shell words the two apart. Measured 2026-09-12:
	//
	//	                 read `$(( m[] ))`         write `(( m[] = 4 ))`
	//	bash 5.3.15      m[]: bad array subscript  `m[]': not a valid identifier
	//	zsh 5.9.2        invalid subscript         not an identifier: m[]
	//	ksh93u+          nothing                   nothing
	//
	// Which of them a dialect writes, and whether the expression survives it,
	// is Semantics.EmptyArithSubscript — one axis for both sides, because
	// every shell that has the construct gives the write the disposition it
	// gives the read. This is only the wording (#1764).
	ArithEmptySubscriptTarget string

	// DeclarationEmptySubscript is the same emptiness in a **declaration's**
	// operand — `typeset 'a[]'=v`, which is what `typeset "a[$i]"=v` is once
	// a blank `$i` has gone in. One verb, the base name.
	//
	// A third field rather than either of the two above, because the two
	// columns that complain reach across them: bash writes the sentence it
	// writes for the *read*, and zsh writes the one it writes for the
	// *write*. Measured 2026-09-17, a script file, `a=(1 2 3)`:
	//
	//	                 $(( a[] ))                (( a[] = 4 ))
	//	bash 5.3.20      a[]: bad array subscript  `a[]': not a valid identifier
	//	zsh 5.9.2        invalid subscript         not an identifier: a[]
	//
	//	                 typeset 'a[]'=v           typeset 'a[]'
	//	bash 5.3.20      a[]: bad array subscript  `a[]': not a valid identifier
	//	                                           with the builtin in front
	//	zsh 5.9.2        not an identifier: a[]    not an identifier: a[]
	//
	// ksh93 writes nothing at any of the four and takes the brackets as the
	// empty expression, which is element zero. Which of them a dialect
	// writes, and whether the declaration survives it, is
	// Semantics.EmptyArithSubscript — one axis for all of these, because
	// every shell that reaches them gives the declaration the disposition it
	// gives the expression. This is only the wording.
	DeclarationEmptySubscript string
	// ValuelessDeclarationEmptySubscript is the same emptiness in an operand
	// carrying **no value** — `typeset 'a[]'`. Two verbs: the base name and
	// the builtin.
	//
	// A field of its own because one column words the two apart: bash refuses
	// the whole operand as a *name* here, builtin and all, where with a value
	// it complains about the subscript alone. zsh writes the one sentence
	// either way, so its two fields hold the same text and that is the
	// measurement rather than a copy.
	ValuelessDeclarationEmptySubscript string

	// SubscriptedPrefixIsNotAName is the complaint about a subscripted
	// assignment written as a command *prefix* — `a[1]=v cmd` — in the
	// dialect that refuses one. Two verbs: the name, and the subscript as
	// the source spelled it.
	//
	// The subscript is quoted back **unexpanded**, which is the whole reason
	// the sentence takes it separately rather than being handed a finished
	// word: `i=1; a[$i]=v cmd` is `` `a[$i]' `` and never `` `a[1]' ``, and
	// `a[$((1/0))]=v cmd` complains in these words rather than about the
	// division. Measured 2026-09-16 on bash 5.3.20.
	//
	// Only bash writes it. Which dialect does, and that the command runs
	// anyway, is Semantics.SubscriptedAssignmentPrefix; this is the wording
	// (#3433).
	SubscriptedPrefixIsNotAName string

	// ArithWholeArraySubscript is the complaint about a `*` or `@` subscript
	// on an indexed name where an expression reads it — `$(( a[*] ))`. Two
	// verbs: the name and the subscript.
	//
	// Its own field rather than ArithEmptySubscript's, which is the empty
	// brackets one construct over: the sentences coincide in the column that
	// writes both and the shapes do not, and a dialect that worded one
	// differently would need them apart. Only a dialect answering
	// Semantics.ArithWholeArraySubscriptIsReportedAsBad has anything to put
	// here.
	ArithWholeArraySubscript string
	// ArithSubscriptUnclosedQuote is the complaint about a subscript whose
	// brackets were found only once the scan gave up on a quotation that
	// never closed — `let "++a[$k]"` with a `$k` holding an apostrophe. Two
	// verbs: the name and the subscript.
	//
	// Its own field rather than ArithWholeArraySubscript's, for that field's
	// own reason one construct over: the sentences coincide in the column
	// that writes both and the shapes do not. Only a dialect answering
	// Semantics.ArithSubscriptQuotationMustClose has anything to put here.
	ArithSubscriptUnclosedQuote string
	// ArithSubscriptUnclosedQuoteTarget is the same bad subscript where the
	// brackets name a place to **write** — `let "a[$k] = 9"` — which is a
	// second sentence in the one column that writes either. Two verbs: the
	// name and the subscript.
	//
	// The wording is the half that does not carry over, which is why there
	// is a second field and no second axis, exactly as
	// ArithEmptySubscript and ArithEmptySubscriptTarget stand beside each
	// other one construct along: the same shell says `a[q'r]: bad array
	// subscript` of a read and `` let: `a[q'r]': not a valid identifier ``
	// of a store. The second is the builtin's complaint about its whole
	// operand rather than the subscript's, so it is written through the
	// naming rule Diagnostics.ArithErrorNamesTheBuiltin already holds and
	// carries no builtin name of its own.
	//
	// Only a dialect answering Semantics.ArithSubscriptQuotationMustClose
	// has anything to put here (#3870).
	ArithSubscriptUnclosedQuoteTarget string
	// EmptySubscriptTextExpanded is the complaint about a subscript whose
	// *text* came out empty — `${a[$w]}` with an empty `$w` — where a
	// parameter expansion or an assignment reads it. No verbs: the one shell
	// that refuses it names neither the array nor the subscript, because
	// there is no subscript text left to name.
	//
	// Its own field rather than ArithEmptySubscript's, which is the written
	// `a[]` one construct over and a different sentence in the same shell:
	// `invalid subscript` there against `bad math expression: empty string`
	// here. A subscript holding *blanks* is a third sentence again and needs
	// no field, because it is the expression running out — see
	// ArithExpressionRanOut, which words it already.
	//
	// Whether a dialect refuses at all is
	// Semantics.EmptySubscriptTextIsAMathError; this is only the wording.
	EmptySubscriptTextExpanded string

	// The math-function sentences: a name arithmetic can call, which
	// `functions -M` registers in one shell and a built-in table supplies in
	// another, so the other four leave all seven of these empty. See
	// interp/mathfunc.go, where each was measured.
	//
	// The three at the call are *complete* sentences and are not wrapped by
	// ArithError — measured, `zsh:1: unknown function: nosuchmf` where an
	// ordinary failure in the same place is `zsh:1: bad math expression:
	// operand expected at end of string`, and `ksh: nosuchmf(1) : unknown
	// function` where an ordinary one is `ksh:  nosuchmf(1) : arithmetic
	// syntax error`. Complete in both, which is why each dialect's format
	// carries whatever separator its own shell writes. The four at the
	// registration are a builtin's and carry its name in the location the way
	// every other builtin complaint here does.
	//
	// The first two take a second verb because the two shells blame
	// **different extents** and neither sentence can be written from the
	// other's. Measured 2026-09-13 on zsh 5.9.2 and ksh93u+ 2012-08-01:
	//
	//	$(( 1 + nosuchmf(1) + 2 ))
	//	  zsh    unknown function: nosuchmf
	//	  ksh93  nosuchmf(1) + 2 : unknown function
	//	$(( atan(1,2) ))
	//	  zsh    wrong number of arguments: atan(1,2)
	//	  ksh93   atan(1,2) : function has wrong number of arguments

	// MathFunctionUnknown is a name arithmetic called that no registration
	// answers for. Two verbs: %[1]s the name, and %[2]s the text from the
	// first byte of the call to the *end of the expression* it stands in —
	// trailing blanks and all, and a subscript being an expression of its
	// own. See [syntax.ArithCall].Within.
	MathFunctionUnknown string
	// MathFunctionArgumentCount is a call with too few or too many
	// arguments. Two verbs: %[1]s the call *as written*, source text and all
	// — so `mf( 5 , 6 )` keeps its spaces — and %[2]s the whole expression
	// as written, which is the wider of the two and keeps the blanks at both
	// ends that `$(( ))` put there.
	MathFunctionArgumentCount string
	// MathFunctionNoArgumentIsASyntaxError says a call to a name the shell
	// *knows*, written with an empty argument list where it wants at least
	// one, is the expression's ordinary operand complaint rather than the
	// count sentence above.
	//
	// Measured 2026-09-13 on ksh93u+ 2012-08-01, where the two are a byte
	// apart and word differently:
	//
	//	$(( sqrt() ))       sqrt() : arithmetic syntax error
	//	$(( sqrt(1,2) ))    sqrt(1,2) : function has wrong number of arguments
	//	$(( nosuchmf() ))   nosuchmf(): unknown function
	//
	// So it is the *known* name with nothing between the parentheses, and the
	// unknown one is still unknown — the name is looked up before the
	// argument list is weighed at all, which the third line is what pins.
	// zsh takes `mf()` as a call of no arguments and answers the count
	// sentence when its registration wants one, so this is off there.
	MathFunctionNoArgumentIsASyntaxError bool
	// MathFunctionMissingImpl is a registration whose implementation is not
	// a function when the call arrives. One verb: the implementation's name,
	// not the registered one. Registration itself never checks, so this is
	// the only place a name nobody defined is reported.
	MathFunctionMissingImpl string
	// MathFunctionTooManyOperands is a registration with a fifth operand.
	// One verb: the builtin's name.
	MathFunctionTooManyOperands string
	// MathFunctionBadName is a registration whose first operand is not an
	// identifier. Two verbs: the builtin's name and the operand.
	MathFunctionBadName string
	// MathFunctionBadMinimum is a minimum that is not a count. Two verbs:
	// the builtin's name and the operand as written.
	MathFunctionBadMinimum string
	// MathFunctionBadMaximum is a maximum that is not a count, or one below
	// the minimum without being the -1 that means no bound. Two verbs, as
	// above.
	MathFunctionBadMaximum string

	// SubstringRangeError wraps a substring offset or length that would not
	// evaluate. Two verbs: the parameter as written — `x`, or `a[@]` when a
	// subscript was given — and the arithmetic sentence, already worded by
	// ArithError. Empty leaves the sentence to stand alone, which is what two
	// of the three shells with substrings do; bash alone puts the parameter in
	// front of it.
	//
	// A separate field from ArithError rather than a flag on it, because the
	// same shell wraps a subscript's failure without any such prefix: `${a[b
	// c]}` is blamed on `b c` and `${x:b c}` on `x: b c`. One field could not
	// say both.
	SubstringRangeError string

	// ListSliceNegativeLength is the refusal a negative length draws on a
	// *list* slice in the one dialect that refuses it — the string spelling
	// of the same length is accepted there and counts from the end. One
	// verb: the length as it was written, which is what is blamed rather
	// than the number it came to, so `${a[@]:1:1-$n}` names `1-$n`.
	ListSliceNegativeLength string

	// SubstringEndBehindTheStart is the refusal a negative length draws when
	// the end it computes falls behind the offset — see
	// Semantics.SubstringEndBehindTheStart, which is where the rows are.
	//
	// Three verbs, indexed, because the two columns that refuse blame
	// different numbers: the length **as written**, the computed **end**,
	// and the **start**. bash writes `%[1]s: substring expression < 0` and
	// zsh `substring expression: %[2]s < %[3]s`, so neither field could be
	// dropped and neither sentence could be derived from the other.
	SubstringEndBehindTheStart string

	// UnrecognizedModifier is the reason when a substring range read as a
	// modifier list names one the dialect does not have. One verb: the
	// segment as written.
	//
	// Only reachable where SubstringRangeReadsModifiers is yes, so only one
	// dialect fills it in.
	UnrecognizedModifier string
	// UnrecognizedModifierAlone is the same complaint with nothing named,
	// which is what the shell says when the segment *began* with a modifier
	// and has text left over — `${x:ha}`, where `h` is one and `a` following
	// it in the same segment is not. No verbs.
	//
	// A second field rather than an empty verb, because the two sentences do
	// not differ by a substitution: one ends in a quoted name and the other
	// ends.
	UnrecognizedModifierAlone string

	// SubstringErrorNamesTheWholeRange blames a failing offset together with
	// everything written after it: `${x:1+:2}` is `1+:2` rather than `1+`.
	// ksh93 alone, which reads `offset:length` as one string and reports from
	// the failing point to its end — so a failing *length* is named on its own
	// there, having nothing after it.
	SubstringErrorNamesTheWholeRange bool
	// EqualsNotFound is `=cmd` naming nothing. One verb: the name. zsh omits
	// the colon it uses everywhere else, which is why this is not NotFound.
	EqualsNotFound string
	// UnboundVariable is an unset parameter under `set -u`. One verb: the
	// name. bash calls it unbound where the other four call it not set —
	// measured 2026-09-19, `unbound variable` in bash 5.3, bash-as-`sh` and
	// bash 3.2, and `parameter not set` in dash, ksh93, zsh and BusyBox
	// ash.
	UnboundVariable string
	// UnboundPositional is the same failure for a parameter whose name is not
	// a variable name — `$1`, and `$!` before any background command. One
	// verb: the name, without its `$`. Empty means "the same as
	// UnboundVariable" — bash alone writes the `$` back, saying
	// `$1: unbound variable` and `$!: unbound variable` where it says
	// `NOPE: unbound variable` for a name.
	//
	// What stood here before counted three columns out of four, and the
	// count was right by accident: measured 2026-09-19 with
	// `set -u; echo "$1"`, the
	// three that word it the same way as an unset name are dash, zsh and
	// BusyBox ash, and **ksh93 does not refuse an unset positional under
	// `set -u` at all** — empty output at status 0, where the same shell
	// refuses an unset *name*. So there is no fourth column wording this
	// the same way; there is a column with nothing to word. dialect/ksh
	// already holds that answer and was not changed.
	//
	// Named for the positional because that is where it was found, and it
	// holds for `$!` too because bash's rule is about the *sigil* rather than
	// about the parameter: measured, `set -u; echo "[$!]"` says
	// `$!: unbound variable` in all three bash columns and dash says
	// `!: parameter not set`, which is exactly the pair this field and
	// UnboundVariable already carry.
	UnboundPositional string
	// AssignThroughExpansionBadName is an assignment written inside an
	// expansion whose parameter cannot be assigned to at all — `${#::=w}`,
	// where `#` is not a name, and `${@:=w}`, which every shell in the panel
	// refuses. Two verbs: the name without its `$`, and the expansion as it
	// was written, quoting run and all.
	//
	// Four wordings, measured 2026-09-11 with `set --` and the ash column
	// re-measured 2026-09-20:
	//
	//	bash 5.3 / as-sh / 3.2   $@: cannot assign in this way
	//	dash                     @: bad variable name
	//	BusyBox ash 1.37.0       @: bad variable name
	//	ksh93                    ${@:=abc}: bad substitution
	//	zsh 5.9.2                not an identifier: @
	//
	// bash writes the sigil back and dash does not; ksh93 names neither and
	// blames the whole expansion, which is the second verb's only reader —
	// and it names the *quoting run* rather than the braces alone, so
	// `x${@:=abc}y` and `"${@:=abc}"` are blamed whole.
	//
	// The status is not here. dash and BusyBox ash exit 2 where the other
	// five columns exit 1 — re-measured 2026-09-19, and ash writes dash's
	// sentence too, `@: bad variable name` — and that is
	// Semantics.FatalErrorStatusIsOne, which this failure already
	// goes through — a second number would be the same axis written twice.
	//
	// Its own field rather than a reuse of a builtin's bad-name wording
	// because the two are worded differently by the shell that has the
	// construct: `set -A 1v q` there is `not an identifier: 1v` with the
	// builtin hidden, and this is `not an identifier: #` from an expansion
	// that names no builtin to hide. The sentences coincide today and the
	// routes do not, and one field for both would tie a future change on
	// either route to the other.
	//
	// zsh's is the fallback because it is the one shell whose grammar has
	// `${name::=word}`, the operator that reaches this question on every
	// name. The conditional `${name:=word}` beside it is in every dialect,
	// which is why the other four are filled in (#1541).
	//
	// A fallback nobody sets is a sentence nobody measured, and `dialect/ash`
	// went its whole life holding zsh's — the column furthest from BusyBox,
	// since ash has no `${name::=word}` at all. Filling it in is #3910.
	AssignThroughExpansionBadName string
	// BadPattern is a pattern the dialect rejects. One verb: the pattern.
	BadPattern string
	// BadSelectionPattern is a `-m` operand the dialect will not compile as
	// a pattern. One verb: the pattern.
	//
	// Its own field rather than a reuse of BadPattern because the shell with
	// both writes them one byte apart, and the byte is not decoration: `bad
	// pattern : [` here against `bad pattern: a(b` there, measured on zsh
	// 5.9.2 (2026-09-26, `-f`) at `typeset -m`, `functions -m`, `hash -m`,
	// `hash -dm`, `unhash -m`, `alias -m`, `unalias -m`, `unfunction -m`,
	// `declare -m` and `autoload -m` for the first and at `${v:#a(b}` for
	// the second. Sharing the string would tie a change to either wording to
	// the other, and the two are not reached by one route.
	//
	// Read only where Semantics.UnterminatedBracket is BracketBadPattern, so
	// a dialect that calls such a pattern a literal needs no wording.
	BadSelectionPattern string
	// CodePointOutsideTheLocale is a `\u` escape naming a code point the
	// locale's encoding cannot hold, in the dialect that refuses one. No
	// verbs: the shell that says this names neither the escape nor the
	// value, measured — `zsh:1: character not in range` and nothing else,
	// once per command however many such escapes the word holds.
	//
	// Read only where Semantics.UnicodeEscapeOutsideTheLocale is
	// OutsideLocaleEscapeRefused, so a dialect that writes the escape back
	// needs no wording.
	CodePointOutsideTheLocale string
	// CannotOpen is a redirection that could not be opened for reading. Two
	// verbs, positional because the shells order them differently: %[1]s is
	// the name as written and %[2]s the reason.
	//
	// All four word it differently, and only one of them puts a verb in it:
	// bash says `f: No such file or directory`, dash `cannot open f: No such
	// file`, ksh93 `f: cannot open [No such file or directory]` and zsh `no
	// such file or directory: f` — the reason first.
	CannotOpen string

	// CannotCreate is the same failure for a redirection that was making the
	// file rather than reading it. Same two verbs.
	//
	// A separate field because two of the four make the distinction: dash and
	// ksh93 say "create" where they said "open", and bash and zsh say the
	// same thing either way.
	CannotCreate string

	// RedirectionWithNoCommand is a command that is only redirections, in a
	// dialect that has the null-command hook and whose null-command
	// parameter is empty. No verbs.
	//
	// Reached only through Semantics.NullCommandVariable, so a dialect
	// without the hook never needs a wording: there a command that is only
	// redirections opens its files, runs nothing and succeeds. The one shell
	// that has it says `redirection with no command` and reports 1, and says
	// it for an unset parameter and an emptied one alike.
	RedirectionWithNoCommand string

	// RedirectFailureLine is which line a redirect that could not be opened
	// is reported at, when the redirect and the command it belongs to are on
	// different lines.
	//
	// Measured on `while read x` … `done < missing`, and again on a brace
	// group, and again on a command split by a backslash: three answers.
	// bash names the redirect's own line. dash and zsh name the line the
	// command began on. ksh93 names the line *before* the redirect's, in all
	// three shapes, which reads as an off-by-one of its own and is recorded
	// as what it does rather than as what it might mean.
	//
	// Zero is the substrate's own answer, which is the line the command
	// began on: that is where a statement is already reported, and a shell
	// told nothing does not go looking for a second position.
	RedirectFailureLine RedirectLine

	// HeredocBodyOnAReservedWordCompoundIsLocatedWhereTheCommandEnds puts a
	// here-document **body**'s failure at the line the whole command ended
	// on, for a compound command spelled with a reserved word — `{ … }`,
	// `while`, `until`, `if`, `for`, `case`, `select`.
	//
	// bash alone. Its counter is where the input has got to, and one of
	// those constructs does not set it back, so a body that failed is
	// reported past the command rather than at it. zsh writes the command's
	// line either way, ksh93 writes no line at all on that route and dash
	// writes the command's, each matching what this shell already did.
	//
	// Only the body: a redirection that could not be *opened* is
	// RedirectFailureLine's question in that column too, and is unmoved. See
	// interp/heredoccommandend.go for the thirteen shapes, the six controls
	// that say this is keyed on the **spelling** rather than on "a compound
	// command", and the five that say the number is the end of the whole
	// command rather than the delimiter's line (#4690, #4712).
	HeredocBodyOnAReservedWordCompoundIsLocatedWhereTheCommandEnds bool

	// RedirectFailureStatus is what a command whose redirect could not be
	// opened reports. Zero means the substrate's own, which is 1.
	//
	// dash alone says 2, for a read and a write alike and in a brace group
	// and a subshell alike. Not fatal there — the script carries on — which
	// is what makes this a different question from FatalErrorStatusIsOne.
	RedirectFailureStatus int

	// SubshellRedirectFailureStatus is that same number for a redirection
	// written on a `( … )` of its own, where one column answers differently.
	// Zero means RedirectFailureStatus's answer, which is four of the five.
	//
	// BusyBox ash is the column, and it is the column worth measuring this
	// on for the reason it was worth measuring #4684 on: it numbers a fatal
	// error and a failed redirection apart — 2 and 1 — where bash, zsh and
	// ksh93 report 1 for both and dash reports 2 for both. On a subshell's
	// own redirection it leaves **2**, the fatal number, and it does so for
	// a failed open and a failed expansion alike. Measured 2026-09-26,
	// BusyBox v1.37.0 in
	// alpine@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b,
	// `env -i PATH=/usr/bin:/bin HOME=<scratch> LC_ALL=C` over a script file
	// with stdin from /dev/null, the status taken on the same line:
	//
	//	cat < nosuch                1   a command of its own
	//	{ cat; } < nosuch           1   a group
	//	while … done < nosuch       1   a loop
	//	( cat < nosuch )            1   the redirection is the inner command's
	//	( cat ) < nosuch            2   the subshell's own
	//	( : ) < nosuch              2   and not about what is inside it
	//	( cat ) > /nosuch/dir/f     2   a failed create, the same
	//	( cat ) <<END $(( 1/0 ))    2   a body that will not expand
	//	( cat ) <<END ${x?bad}      2   whatever the expansion failed on
	//
	// The four rows above the split are the controls that say the noun is
	// the **subshell's own** redirection: a redirection inside the
	// parentheses is the inner command's and reports 1, and a group with
	// the identical redirection reports 1 too. The script carries on in
	// every row, and `( cat ) < nosuch | cat` leaves the pipeline's 0, so
	// this is the number left behind and not a reach.
	SubshellRedirectFailureStatus int

	// BuiltinWriteError is a builtin whose output write failed — into a
	// descriptor closed with `>&-`, most plainly. Two verbs, positional:
	// %[1]s is the builtin's name and %[2]s the reason.
	//
	//	bash   echo: write error: Bad file descriptor
	//	dash   echo: echo: I/O error
	//
	// dash opens with the name twice and fixes the reason as "I/O error"
	// whatever the errno was, so its format uses %[1]s in both places and
	// never mentions %[2]s. Empty means nothing is said, which is the
	// substrate's own answer. zsh fails nothing on a closed descriptor and
	// so never reaches this there; it does reach it for a broken pipe and
	// for every other errno, which is where its `write error: …` is said.
	//
	// ksh93's is `write to 1 failed [File too large]` behind the builtin's
	// name, and it is said for every errno it fails on but EBADF — see
	// BuiltinWriteErrorSilentForABadDescriptor. The number is 1 in every row
	// measured, because `echo`, `print` and `printf` write to their standard
	// output however it was aimed: `printf … >&4` is `write to 1 failed`
	// too. The same sentence with no builtin in front of it — `ksh: write to
	// 1 failed [File too large]` — is what ksh93 says for `set > f` and for
	// a subshell's write with an EXIT trap set (#7173); it is this format
	// with the leading `%[1]s: ` cut, as diagLineNamed already cuts a
	// builtin's name for other reasons. Measured 2026-11-01, ksh93u+ (#7172).
	BuiltinWriteError string

	// BuiltinWriteErrorSilentForABadDescriptor keeps BuiltinWriteError unsaid
	// for a write that failed with EBADF — a descriptor closed with `>&-`,
	// or one open only for reading — while the command still fails as the
	// semantics axis says.
	//
	// ksh93 alone, and the errno is the key. Measured 2026-11-01, ksh93u+,
	// `trap '' XFSZ` where a signal could arrive:
	//
	//	echo hi >&-                        silent, 1
	//	exec 3</etc/hosts; echo hi >&3     silent, 1
	//	printf '%4000s' x > f past -f 1    ksh: printf: write to 1 failed [File too large], 1
	//	the same printf onto a full disk   ksh: printf: write to 1 failed [No space left on device], 1
	//
	// The second row is the one that says EBADF rather than "closed": the
	// descriptor is open, and the write is refused all the same, in silence.
	// A broken pipe is silent in ksh93 too, but there the command does not
	// fail, so no wording is reached (BrokenPipeWriteErrorFailsTheCommand).
	BuiltinWriteErrorSilentForABadDescriptor bool

	// BuiltinWriteErrorFrom narrows BuiltinWriteError to the builtins named,
	// space-separated; the others fail in silence. Empty means every builtin.
	//
	// BusyBox ash names `echo` alone. Measured 2026-10-03 in the pinned
	// image over a script file, each `( … )` on its own line: `echo hi >&-`,
	// `exec 1>&-; echo hi` and a function running `echo` under `>&-` each
	// write `ash: write error: Bad file descriptor` and leave 1, where
	// `printf`, `pwd`, `type` and `set` leave 1 and write nothing. A broken
	// pipe is the same: `ash: write error: Broken pipe`.
	BuiltinWriteErrorFrom string

	// BuiltinWriteErrorNamesTheShellAlone writes BuiltinWriteError behind
	// the name the shell was invoked by and nothing else — no script name and
	// no line — wherever the write failed: BusyBox ash, whose complaint is
	// the multi-call binary's own and reads `ash: write error: …` from a
	// script file as from `-c`.
	BuiltinWriteErrorNamesTheShellAlone bool

	// InheritedClosedStreamWriteError is a builtin's failed write to a stream
	// that *this command's own redirection list* did not close — the sentence
	// one shell has on a route where it says nothing about the other.
	//
	// Two verbs, positional and the same pair BuiltinWriteError takes: %[1]s
	// is the builtin's name and %[2]s the reason. zsh names neither the
	// builtin nor the number, so its format uses only the reason.
	//
	// Measured 2026-09-12 through `-c`, zsh 5.9.2:
	//
	//	echo hi >&-                 silent
	//	exec 1>&-; echo hi          zsh:1: write error: bad file descriptor
	//	exec 1>&-; echo hi >&-      silent
	//	{ echo a; echo b; } >&-     the sentence, twice
	//	f(){ echo hi; }; f >&-      f: write error: bad file descriptor
	//
	// So the line is not `exec` against a per-command redirection, which is
	// how #1363 read it from two probes: it is whether the *writing command*
	// closed the stream itself. A close it restated silences the sentence
	// even after `exec` parked one, and a close on a group or a function call
	// does not silence the commands inside.
	//
	// **And it is the ownership, not the errno.** Every row above is a closed
	// descriptor, so they cannot tell "my own redirection" from "EBADF", and
	// this was keyed on the errno for a while on the strength of them. The
	// two part on a stream that is open and refuses the write anyway, which
	// needs `/dev/full` and an unread fifo and so was measured 2026-09-29 on
	// zsh 5.9 under Linux (`alpine:3.20`, `apk add zsh`, script files with
	// standard error kept apart):
	//
	//	print foo > /dev/full        zsh:print:1: write error: no space left…
	//	exec 1>/dev/full; print foo  that, and then zsh:2: write error: …
	//	print foo >&9, fifo unread   zsh:print:1: write error: broken pipe
	//	exec 1>&9; print foo, ditto  that, and then zsh:1: write error: …
	//
	// Three errnos now, and this sentence is absent on every row the command
	// redirected for itself and present on every row it inherited. What the
	// errno moves is the *first* sentence and the status — zsh names the
	// builtin and leaves 1 for ENOSPC and EPIPE and neither for EBADF, which
	// is BuiltinWriteErrorFailsTheCommand's business: that axis is keyed on
	// EBADF and answered No here, and ENOSPC fails the command without
	// asking it (#7172).
	//
	// Emitted before BuiltinWriteErrorFailsTheCommand is asked, which is the
	// whole reason it is a second field. zsh answers that axis No and returns
	// before BuiltinWriteError is reached; moving the emission in front of
	// the axis instead would make zsh speak on `echo hi >&-` as well, which
	// is the row #770 recorded and which is right today.
	//
	// Empty everywhere else, and it has to be: the three shells that word a
	// failed write word both routes the same way through BuiltinWriteError,
	// so a second sentence here would be a second copy of it.
	InheritedClosedStreamWriteError string

	// FileSubstitutionReadError is `$(<file)` whose read failed after the
	// open worked, which a directory is the reachable shape of. Two verbs:
	// %[1]s is the name as the script named it and %[2]s the reason.
	//
	//	zsh    error when reading dir: is a directory
	//
	// Empty in every other column that has the form — bash 5.3,
	// bash-as-`sh`, bash 3.2 and ksh93 all read a directory in silence.
	// Re-measured 2026-09-20: dash and BusyBox ash have no `$(<file)` at
	// all, and say so quietly rather than by refusing — `v=$(<f)` there is
	// a command substitution holding nothing but a redirection, so it runs,
	// succeeds and produces the empty string whatever the file holds. A
	// probe that only looks at the status cannot tell that from reading the
	// file, which is why the row is `file=[hello]` against `file=[]`.
	//
	// The status is the separate question; see
	// Semantics.ReadFailureInAFileSubstitutionFailsIt (#1778).
	FileSubstitutionReadError string

	// DirectoryNotFound is FileNotFound for a write rather than a read.
	//
	// dash alone again, and a different string from its own FileNotFound:
	// `cannot create a/b: Directory nonexistent` where a failed read of the
	// same path is `cannot open a/b: No such file`. The OS says "No such file
	// or directory" for both.
	DirectoryNotFound string

	// TraceStyle and TraceQuoting are how `set -x` prints. They are here
	// rather than in Semantics because they decide what is *written*, not
	// what happens — the same argument the wording formats make.
	TraceStyle   TraceStyle
	TraceQuoting TraceQuoting
	// TraceMetacharacters is *which* words TraceQuoting is applied to,
	// beyond the whitespace and operators every quoting shell agrees on. A
	// separate field because the panel does not split the same way on the
	// two questions: bash and zsh share a TraceQuoting value and disagree
	// about `!`, about `=` and about whether a `~` counts anywhere or only
	// at the front (#2141).
	TraceMetacharacters TraceMetacharacters
	// TraceQuotesReservedWords is the words a trace quotes for *being*
	// reserved words, standing as a command's name or argument, whatever
	// TraceMetacharacters says of their characters. Empty in every dialect
	// but one.
	//
	// BusyBox ash. Measured 2026-10-04 in the pinned image, `set -x; echo
	// in do done if fi for x case esac then else elif while until function
	// select time ! { } [[ ]]` traces `'in' 'do' 'done' 'if' 'fi' 'for' x
	// 'case' 'esac' 'then' 'else' 'elif' 'while' 'until' 'function' select
	// time '!' '{' '}' '[[' ]]` — the last five through the alphabet already
	// — and `f in` traces `f 'in'`. An assignment's value is not one: `a=in`
	// traces bare (#5723).
	TraceQuotesReservedWords []string
	// TraceEscape is how the bytes *inside* that `$'…'` are spelled, and
	// which words reach it at all. A third field because the panel splits
	// three ways on the spelling where TraceQuoting splits it two — see the
	// type, and TraceEscape.consultsTheLocale for the half about which words.
	//
	// Zero is TraceEscapeOctal, which is bash's answer and the substrate's own.
	TraceEscape TraceEscape
	// DiagnosticNamesAWordEscaped writes a word a *runtime diagnostic* names
	// — a command that was not found, a directory `cd` could not reach — in
	// the `$'…'` form when it holds a byte the locale cannot write, rather
	// than putting the bytes on the stream as they are.
	//
	// The same device the trace reaches for and the same TraceEscape spelling,
	// but a **narrower trigger**: a word that merely needs quoting is named
	// bare. Measured 2026-09-22 on bash 5.3.20 under `LC_ALL=en_US.UTF-8`,
	// each word run as a command:
	//
	//	`a b`            `a b: command not found`
	//	`a'b`            `a'b: command not found`
	//	`a<0x01>b`       `$'a\001b': command not found`
	//	`a<0xff>b`       `$'a\377b': command not found`
	//	`café` in UTF-8  `café: command not found`
	//	`café` under C   `$'caf\303\251': command not found`
	//
	// so the space and the quote rows are what separate this from
	// TraceQuoting, and the last two are the locale reading TraceEscape
	// already carries. `cd` names its operand the same way, and the *word* of
	// a `${x:?word}` does not — that is message text rather than a name.
	//
	// False — the zero value and the substrate's own — writes the bytes as
	// they are, which is ksh93u+, dash and BusyBox ash. zsh is a third answer,
	// DiagnosticNamesAWordVisibly below.
	DiagnosticNamesAWordEscaped bool
	// DiagnosticNamesAWordVisibly writes the word such a diagnostic names with
	// each character it cannot print in a caret notation of its own and no
	// quotes around it: zsh. Measured 2026-10-02 on 5.9.2, each word run as a
	// command under `LC_ALL=en_US.UTF-8`:
	//
	//	a<0x01>x    ^Ax          a<0x09>b    a\tb       a<0x0a>b    a\nb
	//	a<0x1b>     a^[          a<0x7f>     a^?
	//	<0x80>      \M-^@        a<0x9b>     a\M-^[     — the C1 bytes
	//	<0xe9>x     \M-ix        a<0xff>     a\M-^?     <0xa0>  \M-  (a space)
	//	            — a byte that begins no character: `\M-` and the low half
	//	é           é            — a character, written as itself
	//
	// and under `LC_ALL=C` the bytes from 0xa0 up are written as they are
	// while 0x80 to 0x9f still take `\M-`. `cd` names its operand the same
	// way, and so do a path that is not there and a file that will not run.
	DiagnosticNamesAWordVisibly bool
	// TraceBareBracket is the one exemption from all of that: how much of a
	// `[ … ]` test is printed without quotes even though the same character
	// is quoted everywhere else.
	TraceBareBracket TraceBareBracket
	// TraceAssignmentOperand is how a declaration utility's `name=value`
	// operand is written, which is a question about the *command* rather
	// than about the word: the same bytes are one quoted word after `echo`
	// and a target and a value after `typeset`.
	//
	// Zero is TraceAssignmentOperandWhole, which is bash's answer and the
	// substrate's own. See the type for the panel.
	TraceAssignmentOperand TraceAssignmentOperand
	// TraceDeclarationOperand is *where* that operand is written, which is
	// the question before the one above: one column takes it off the command
	// line altogether and writes it as an assignment in front. Zero is
	// TraceOperandOnTheCommandLine, which is every other column's answer and
	// the substrate's own. See interp/xtracedeclaration.go.
	TraceDeclarationOperand TraceDeclarationOperand
	// TraceDeclarationArrayOperand is the same question asked of an operand
	// whose value is a **parenthesized list** — `typeset a=(1 2)` — and it is
	// a separate field because one column answers the two differently. Zero
	// is TraceOperandOnTheCommandLine. See interp/xtracearrayoperand.go for
	// the panel and for why the two do not collapse.
	TraceDeclarationArrayOperand TraceDeclarationOperand
	// TraceArrayOperandQuotesEveryElement single-quotes each element of such
	// a literal whether or not the ordinary rule would — `typeset b=(3 4)`
	// written as `+ b=('3' '4')`. One column; see the same file.
	TraceArrayOperandQuotesEveryElement bool
	// TraceArrayLiteralDecodesAnsiCQuoting writes a `$'…'` element of a
	// **bare** array literal as the characters it stands for, inside ordinary
	// single quotes, instead of as the `$'…'` the script wrote.
	//
	// The bare literal alone, because that is the one place the trace is the
	// words as written rather than the values — see
	// Semantics.TraceArrayLiteralShowsTheExpandedElements. An operand's
	// literal is already quoted from its value and reads the same either way.
	//
	// Measured 2026-09-22 on bash 5.3.20 from a script file, `set -x` on line
	// 1, with the trace shown byte for byte: `a=( $'\t' )` traces a literal
	// tab inside single quotes, `a=( x$'\t'y )` traces `x'<tab>'y` — so it is
	// the span and not the word — and `a=( $'a\'b' )` traces `'a'\''b'`,
	// which is the ordinary single-quoted spelling of a value holding a
	// quote. Every other element keeps the spelling the script gave it:
	// `"d\$q"`, `''`, `"*"` and `'a'b` all come back as written.
	//
	// The decoder is this dialect's, which is why the field is a bool here
	// and a function in syntax.Layout.AnsiCQuotedWordIsItsValue: what `\e`
	// or `\cX` comes to is a semantics answer and nothing under syntax may
	// hold one.
	TraceArrayLiteralDecodesAnsiCQuoting bool
	// TraceRepeatsAScalarOperandAfter names the utilities that write a
	// `name=value` operand **again** on a line of its own behind the command
	// line: `export ev=1` traces `+ export ev=1` and then `+ ev=1`.
	//
	// bash alone, and the list is literal rather than derived, because the
	// two derivations anybody would reach for are both measured wrong.
	// "The utilities that export" fails on the same binary in the same run —
	// `export ev=1` repeats and `typeset -x tx=1` does not, and neither does
	// `declare -x dx=1`. "The special builtins" fails because `local` is not
	// one and does not repeat either, while `.` is one and has no operand.
	// What is left is the command word: `export` and `readonly`.
	//
	// Nil everywhere else, which is dash, BusyBox ash, ksh93 and zsh.
	TraceRepeatsAScalarOperandAfter []string
	// TraceEmptyAssignmentValueIsBare writes an assignment whose value is
	// empty as the name, the operator and nothing — `A=` rather than `A=''`.
	//
	// One column, and it is the *position* that decides it rather than the
	// quoting: measured 2026-09-17 over a script file with LC_ALL=C, bash
	// 5.3.20 writes `+ : ''` for an empty **argument** and `+ A=` for an
	// empty **value**, in every shape the value can take — a bare
	// assignment, an append, an element write, and a prefix. ksh93u+ and zsh
	// 5.9.2 write the two quotes in both positions, and dash and BusyBox ash
	// quote neither.
	//
	// So it cannot be read off TraceQuoting, which is one value for the whole
	// command: bash shares QuoteShell with the column that writes `''` here,
	// and the same bash still writes `+ B='a b'` for a value with a space in
	// it, which is that quoting doing exactly the right thing (#3158).
	TraceEmptyAssignmentValueIsBare bool
	// TraceForHeader is what a `for` loop prints at each iteration. Zero is
	// TraceForNone, which is dash's and ksh93's answer and the substrate's
	// own.
	TraceForHeader TraceForHeader
	// TraceCaseHeader is what `case` prints. Zero is TraceCaseNone, which is
	// dash's and ksh93's answer and the substrate's own; bash prints the
	// header as written once and zsh prints the subject and one arm's
	// patterns each time it tries an arm.
	TraceCaseHeader TraceCaseHeader
	// TraceCondition is how many lines one `[[ … ]]` is worth. Zero is
	// TraceCondPrimary — a line per primary — which is bash's and ksh93's
	// answer and the substrate's own; zsh writes one line for the condition.
	TraceCondition TraceCondition
	// TraceConditionQuoting is how a condition operand that needs quoting is
	// rendered, which is not the same question as TraceQuoting: bash quotes a
	// command's word and leaves a condition's operand bare, where ksh93 and
	// zsh quote in both places. Zero is QuoteNever, bash's answer and the
	// substrate's own.
	TraceConditionQuoting TraceQuoting
	// TraceRegexMatch is how a traced `[[ x =~ y ]]` spells the operator,
	// where a dialect spells it otherwise; and where it does, both operands
	// are written as the script wrote them rather than as they expanded.
	// Measured 2026-10-01 and 2026-10-02 on zsh 5.9.2 from a script file
	// under `set -x`: `[[ a =~ "f o" ]]` traces `[[ a -regex-match "f o" ]]`,
	// `[[ a =~ x\ y ]]` keeps its backslash, and `v="p q"; [[ $v =~ $v ]]`
	// traces `[[ $v -regex-match $v ]]`, where `==` beside it traces the
	// values. Empty, the operator is `=~` and the operands are values, which
	// is bash 5.3's reading (#5347).
	TraceRegexMatch string
	// TraceConditionAsKsh93 traces a `[[ … ]]` pattern the way ksh93 does,
	// as the pattern that shell reads it as: `=` is written `==`, a `==` or
	// `!=` operand that is all text is written as its quoted value and any
	// other one as a pattern with the characters the script quoted marked by
	// a backslash, and `=~` is written `==` against an extended-regex group,
	// `~(E)…`. Measured 2026-10-04 on ksh93u+ 2012-08-01 under `set -x`:
	//
	//	x="a b"; [[ $x == "a b" ]]   [[ 'a b' == 'a b' ]]
	//	[[ abc = "a*" ]]             [[ abc == 'a*' ]]
	//	[[ abc == a"*"b* ]]          [[ abc == a\*b* ]]
	//	[[ abc =~ ^a.c$ ]]           [[ abc == ~(E)^a.c\$ ]]
	//	[[ abc =~ "a b" ]]           [[ abc == ~(E)a\ b ]]
	//
	// See interp/cond.go's ksh93TraceEscape for the per-character table.
	TraceConditionAsKsh93 bool
	// TracePatternEscapesLiterals writes a traced pattern — a `[[ … ]]`
	// pattern operand and a `case` arm alike — with the characters that are
	// text rather than pattern marked by a backslash, where false writes the
	// string the matcher was handed as it stands. Measured 2026-10-01 over a
	// script file: `[[ 'f o' == 'f x'* ]]` traces `f\ x*` in zsh 5.9.2 and
	// `f x*` in bash 5.3; `case $s in 'x y'*)` traces `(x\ y*)` in zsh. See
	// tracePatternLiteralsEscaped for which characters. ksh93 writes a third
	// answer, quoting the unexpanded text, which is recorded and not modeled.
	TracePatternEscapesLiterals bool
	// TraceArithCommand is how `(( … ))` is wrapped when it is traced. Zero
	// is TraceArithSpaced, which is bash's and zsh's answer and the
	// substrate's own; ksh93 adds nothing to the text.
	TraceArithCommand TraceArithSpelling
	// TraceArithForPart is the same question for the three parts of
	// `for ((init; cond; post))`, which is a separate field because zsh
	// answers the two differently: it wraps a `(( ))` command in spaced
	// parentheses and writes a loop header's parts with none at all.
	TraceArithForPart TraceArithSpelling
	// TraceArithForEmptyInitializerAndStep traces the initializer and the
	// step of `for ((init; cond; post))` when nothing is in them, as a line
	// holding the prefix alone, where false traces an empty part not at all.
	// The condition is not traced when it is empty either way. Measured
	// 2026-11-02 on zsh 5.9.2 under `-f -c`, `set -x` in front (#7117):
	//
	//	for ((;0;)) do :; done                 `+zsh:1> `, then `+zsh:1> 0`
	//	for ((;;)) do break; done              `+zsh:1> `, then `+zsh:1> break`
	//	for ((i=0;;)) do break; done           `+zsh:1> i=0`, `+zsh:1> break`
	//	for ((i=0;i<2;)) do (( i++ )); done    `+zsh:1> ` after each body
	//	for ((  ;0;  )) do :; done             `+zsh:1> `, then `+zsh:1> 0`
	//
	// GNU bash 5.3.20 is a third answer and is not this field: it writes an
	// empty part, the condition included, as `(( 1 ))`.
	TraceArithForEmptyInitializerAndStep bool
	// ArithForPartText is how much of a `for (( ))` header part this dialect
	// keeps once it has read it, which is not a trace question even though a
	// trace is one of the two things that quote it back — a complaint blames
	// the same string. Zero is ArithForPartTextAsWritten, which is bash's and
	// zsh's answer and the substrate's own; ksh93 gives up the blanks at one
	// end of each part. See interp/arithforpart.go.
	ArithForPartText ArithForPartTextPolicy
	// TraceArrayLiteral is how the parenthesized list of `a=(1 2)` is
	// rendered. Zero is TraceArrayTight, which is bash's answer and the
	// substrate's own; ksh93 and zsh write a space inside each parenthesis.
	TraceArrayLiteral TraceArrayLiteral
	// TracePrefixAssignment is where an assignment written in front of a
	// command is traced. Zero is TracePrefixOwnLineBefore — a line of its
	// own, ahead of the command's — which is all three bash columns' answer
	// and the substrate's own; ksh93 writes it after the command, and dash,
	// BusyBox ash and zsh write it on the command's own line. See
	// interp/xtraceprefix.go, and #3133 for the position that was written
	// nowhere at all.
	TracePrefixAssignment TracePrefixAssignment
	// TracePrefixAppendIsTheJoinedValue writes `v+=5 cmd` as `v=145` rather
	// than as `v+=5`. bash alone, and only in the prefix position — the same
	// shell keeps the operator for a bare `w+=2`. See interp/xtraceprefix.go.
	TracePrefixAppendIsTheJoinedValue bool
	// TraceLeavesOutPrecommandModifiers writes a command behind a precommand
	// modifier as the command the scan left: `builtin true` traces `true`,
	// `command -p true` traces `true`, and a program is written under the
	// name it is started with. Where the scan leaves nothing to run there is
	// no line: `exec 3>/dev/null` and a refused `builtin nosuch` write none,
	// and a prefix in front is left open for the next line to finish. zsh
	// alone, the one dialect with the modifier class; bash and ksh93 write
	// both as any other command. See interp/xtraceprecommand.go.
	TraceLeavesOutPrecommandModifiers bool
	// TraceAssignmentNamesTheReferencedVariable writes an assignment through
	// a name reference under the variable the store lands in: `typeset -n
	// m=x; m=1` traces `+ x=1`, and `n[k]=1` through `n` aimed at a table
	// `a` traces `+ a[k]=1`, and so is a declaration's operand the utility
	// stores through the reference: `typeset m=3` traces `+ x=3`. ksh93
	// alone; bash writes the word as the script spelled it, and zsh 5.9.2 has
	// no references. See interp/xtracenameref.go.
	TraceAssignmentNamesTheReferencedVariable bool
	// TracePrefixRepeatsAtIndirection repeats the trace prefix's first
	// character once per level of indirection — an `eval`, a sourced file, a
	// command substitution or a trap body the traced command is inside.
	//
	// bash alone, measured 2026-09-11: `set -x; eval :` traces `+ eval :`
	// then `++ :`, and `eval "eval :"` reaches `+++ :`. A function call and a
	// subshell add nothing, so the count is of text being read again rather
	// than of the stack. dash, ksh93 and zsh leave the prefix alone at every
	// depth.
	//
	// A **trap body is a level** and EXIT's alone is not, measured 2026-09-14
	// on bash 5.3.15: a DEBUG, ERR, RETURN or signal action traces at `++ `
	// where the script's own commands in the same run trace at `+ `, and an
	// `eval` inside such a body reaches `+++ `. That is the case the marker
	// earns its keep on — a DEBUG action runs before every command, so its
	// trace lines outnumber the script's and the depth is the only thing
	// separating them (#2781). See Runner.enterTrapBody for the table.
	//
	// The *first character* rather than the whole prefix, which is what makes
	// it a rule about the prefix rather than about the plus sign:
	// `PS4='XY '` traces `XY eval :` and then `XXY :`.
	TracePrefixRepeatsAtIndirection bool

	// Location is how the shell prefixes a diagnostic with where it
	// happened. Measured, and all four differ:
	//
	//	dash    dash: 1: [[: not found
	//	bash    bash: line 1: [[: not found
	//	ksh93   ksh: [[: not found
	//	zsh     zsh:1: [[: not found
	//
	// Zero is LocationNone, the substrate's own — the shell's name and
	// nothing else, which is what this printed before any of it was a
	// dialect's answer.
	Location LocationStyle
	// BuiltinLocation is Location for a message a *builtin* is speaking,
	// in a dialect that names the place two ways in the one script.
	//
	// ksh93 is the dialect: `script[1]: cd: ...` from a builtin against
	// `script: line 1: nosuchcmd: not found` from everything else. The two
	// are the same question asked about different speakers rather than one
	// answer, which is why it is a second field and not a fifth style.
	//
	// LocationNone means the dialect names the place one way, which is every
	// other dialect. A dialect wanting a builtin to name no place at all has
	// never been measured and would need more than this field.
	BuiltinLocation LocationStyle
	// StdinLocation is Location for a script arriving on standard input,
	// where there is no $0 to name — zsh drops the line and keeps only its
	// name there, and ksh93 names line 1 as a file does where `-c` leaves it
	// out (#6871). Zero means "the same as Location".
	StdinLocation LocationStyle
	// CommandStringLinesFromZero numbers the `-c` route's lines from 0
	// rather than from 1, so the program's first line is line 0.
	//
	// The *counter* and not the rendering, which is what the panel says:
	// `$LINENO` moves with it. Measured 2026-09-14 under `env -i`, and the
	// two columns that answer yes are BusyBox ash and bash 3.2:
	//
	//	                                     ash 1.37  bash 3.2  the rest
	//	-c 'echo $LINENO'                    0         0         1
	//	a script file's first line           1         1         1
	//	-c 'shift -1'                        line 0    —         line 1
	//	-c '<nl>shift -1'                    line 1    —         line 2
	//	-c 'echo a<nl>echo b<nl>shift -1'    line 2    —         line 3
	//	-c 'eval "nosuchcmd"'                eval:     —         eval:
	//	                                     line 0              line 1
	//	the same three lines on stdin        line 3    line 3    line 3
	//	the same three lines in a file       line 3    line 3    line 3
	//
	// So it is the `-c` route alone and it is the whole of that route: a
	// script file and standard input are 1-based in every column. The dash
	// in bash 3.2's rows is not a disagreement — that shell writes no line
	// for those complaints at all, so `$LINENO` is the only place its answer
	// shows, and it is the reason this is a counter rather than a location
	// style.
	//
	// It is invisible for the shell's *own* diagnostics in the dialect that
	// has it, which carry no line on that route — `ash -c 'nosuchcmd'` is
	// `ash: nosuchcmd: not found` — so a builtin's location and a borrowed
	// text's are the only two places it can be read (#2799).
	//
	// Applied through Runner.lineOrigin, on top of the offset borrowed text
	// carries, because an `eval`'s first line is 0 here too.
	//
	// It reaches a borrowed text's *parse* failure as well as its run-time
	// diagnostics, and did not until #3141: `ash -c 'eval "echo )"'` is
	// `eval: line 0` there and was `line 1` here, which was the one line that
	// route wrote without counting from zero. The offset an `eval` carries is
	// held in the route's own numbering for the same reason — see
	// Semantics.EvalTextContinuesTheCallersLines, whose asking point is the
	// route's first line and not line 1.
	CommandStringLinesFromZero bool

	// StdinBuiltinLocation is BuiltinLocation for the same route: zsh
	// drops the prefix down to the builtin's own name, and ksh93 moves to
	// `name[line]:` — a shape it uses nowhere else on this route.
	StdinBuiltinLocation LocationStyle

	// StdinIsLocatedAsAPrompt applies StdinLocation and StdinBuiltinLocation
	// only where a prompt would apply its own: to the text the shell read
	// from standard input and to `eval`'s text outside a function. A file
	// that text sources, a function defined in such a file, and `eval`'s text
	// inside a function keep the script's location, as they do at a prompt.
	//
	// zsh's. Measured 2026-10-15 on zsh 5.9.2 under `-f`, each line piped to
	// the shell, with `-f -i` giving the same answer for every row:
	//
	//	eval 'echo ${q?b}'                        zsh: q: b
	//	eval 'echo )'                             zsh: parse error near `)'
	//	( eval 'echo $((1/0))' )                  zsh: division by zero
	//	f(){ eval 'echo $((1/0))'; }; f           (eval):1: division by zero
	//	f(){ eval 'cd /nonexistent'; }; f         (eval):cd:1: no such file …
	//	. ./src.zsh, which holds `echo ${q?b}`    ./src.zsh:1: q: b
	//
	// Ours named the first three `(eval):` and wrote no line in the other
	// three, because the route's shape was applied to everything the shell
	// ran (#6622).
	StdinIsLocatedAsAPrompt bool

	// ScriptBuiltinLocation is BuiltinLocation for a script read from a
	// file, the way ScriptLocation is Location for one. ksh93 names line 1
	// in a file and not under `-c`, in both of its styles.
	ScriptBuiltinLocation LocationStyle

	// PromptLocation is Location for a line typed at a prompt, where three
	// of the four panel shells name **no line at all**.
	//
	// Measured 2026-09-11, `printf 'echo one\nif; then\n'` into each shell
	// under `-i`, the shell's own path normalized:
	//
	//	bash 5.3.15  bash: syntax error near unexpected token `;'
	//	ksh93u+      ksh: syntax error: `;' unexpected
	//	zsh 5.9.2    zsh: parse error near `\n'
	//	dash         dash: 2: Syntax error: ";" unexpected
	//
	// Each of the first three writes a line for the same failure in a script
	// and in `-c`, so this is the route's answer and not the dialect's whole
	// answer. dash keeps its line, and what it counts is
	// PromptCountsTheSessionsLines below.
	//
	// Zero means "the same as Location". The prompt borrowed the general
	// answer before this existed, so every dialect wrote a line no shell
	// writes there (#1892).
	//
	// **"No line at all" was read off one-line inputs**, and for one of the
	// three it is true only of line 1. ksh93 locates a *run-time* failure at
	// a prompt as its `-c` does — nothing on the first line of the input,
	// `line N:` past it, N counted from that input's own first line — so a
	// typed `if` failing on its third line is `ksh: line 3: …` (#6581). Its
	// parse failures still name none: their sentence carried the line, and
	// it is the sentence that is replaced there.
	PromptLocation LocationStyle
	// InteractiveCommandStringIsLocatedAsAPrompt locates a command string
	// run by an interactive shell — `-i -c` — the way PromptLocation and
	// PromptBuiltinLocation locate a line typed at a prompt, for the run-time
	// messages. Measured 2026-10-04 on bash 5.3.20 with `bash -f -i -c`:
	// `nosuch` is `bash: nosuch: command not found` and `cd /nonexist` is
	// `bash: cd: /nonexist: …`, with no line, where `bash -c` names `line 1`.
	// zsh 5.9.2 keeps `zsh:1:` there, so it is one dialect's.
	InteractiveCommandStringIsLocatedAsAPrompt bool
	// InteractiveScriptIsLocatedAsAPrompt locates a script file run by an
	// interactive shell — `-i script.sh` — the way a line typed at a prompt
	// is located, for the run-time messages, rather than the way the same
	// file is located without `-i`.
	//
	// ksh93's, and it goes with Semantics.PromptNumbersEachInputFromOne:
	// an interactive ksh93 numbers each input of the file from 1 as it does
	// at a prompt, so the file's own `line N:` and `t.sh[N]:` give way to the
	// prompt's, which name nothing on an input's first line. Measured
	// 2026-10-15 on ksh93u+ 2012-08-01, a file whose line 14 is `cd
	// /nonexist` and line 15 `nosuch_z`:
	//
	//	ksh t.sh       t.sh[14]: cd: …     t.sh: line 15: nosuch_z: not found
	//	ksh -i t.sh    t.sh: cd: …         t.sh: nosuch_z: not found
	//
	// and a failure on the third line of a typed `if` is `t.sh: line 3:`
	// under `-i`, where the file has it on line 5 (#6597). `-c` needs no such
	// field in that dialect: its location already is the prompt's.
	InteractiveScriptIsLocatedAsAPrompt bool
	// ShellsExitTrapNamesItsFirstLine names line 1 of the shell's own EXIT
	// trap body in a location, on the routes whose style otherwise leaves an
	// input's first line unnamed (LocationLineWordAfterFirst,
	// LocationBracketLineAfterFirst).
	//
	// ksh93's. Measured 2026-10-15 on ksh93u+ 2012-08-01, `ksh -c`:
	//
	//	nosuch_t                                 ksh: nosuch_t: not found
	//	trap nosuch_t EXIT                       ksh: line 1: nosuch_t: not found
	//	(trap nosuch_t EXIT; :)                  ksh: nosuch_t: not found
	//	trap nosuch_u USR1; kill -USR1 $$        ksh: nosuch_u: not found
	//	trap "cd /nonexist" EXIT                 ksh[1]: cd: /nonexist: …
	//	trap "eval nosuch_t" EXIT                ksh[1]: eval: line 1: …
	//
	// and the same at a prompt (`-i` on a pipe) and under `-i script`. So the
	// body the shell runs as it ends is located as a text entered after the
	// one the shell was given, the way an `eval` frame is
	// (Diagnostics.prefixAfterTheFirstFrame), while a subshell's EXIT trap
	// and a signal's trap keep the ordinary rule (#6656). The body's lines
	// count from 1 in both dialect families already; only whether line 1 is
	// written moves.
	ShellsExitTrapNamesItsFirstLine bool
	// PromptCountsTheSessionsLines numbers a line typed at a prompt by how
	// many the **session** has read, rather than restarting at 1 for every
	// construct.
	//
	// dash alone, and only because it is the only column in the panel that
	// names a line at a prompt at all — the other six name none, for a parse
	// failure and for a command that was not found alike, so nothing they
	// write could show a number either way. Re-measured 2026-09-20 over all
	// seven, `if; then` and `nosuchcmd_zz` twice: `dash: 2: Syntax error` and
	// `dash: 1:`/`dash: 2: … not found` against a bare `bash:`, `sh:`,
	// `ksh:`, `zsh:` and BusyBox's `/bin/sh:` with no number anywhere.
	// Measured 2026-09-12, three lines
	// piped into each shell under `-i` with a scratch HOME:
	//
	//	echo one / if; then / echo three
	//	  dash  dash: 2: Syntax error: ";" unexpected
	//	  ours  dash: 1: Syntax error: ";" unexpected
	//
	//	nosuchcmd_zz / nosuchcmd_zz
	//	  dash  dash: 1: … not found   then   dash: 2: … not found
	//	  ours  dash: 1: … not found   twice
	//
	// The run-time route is the second half and is what says this cannot be
	// a wording: the two must agree with each other on one screen, so what
	// carries the number is the position the *parser* was given for the line
	// — see repl.Shell.CountSessionLines, which is where the front end keeps
	// the count (#2022).
	PromptCountsTheSessionsLines bool
	// PromptBuiltinLocation is BuiltinLocation for the same route, for the
	// dialect that names the place two ways in one session. Zero means "the
	// same as BuiltinLocation".
	PromptBuiltinLocation LocationStyle
	// PromptLocatesAFunctionReadFromAFile locates a function a file defined,
	// called at the prompt once the file is done, the way the prompt locates
	// its own lines — where the default keeps the file's location for it,
	// which is zsh's (#2052, and Runner.diag). It is the input being read
	// when the failure happens that decides, not where the body came from.
	//
	// BusyBox ash's. Measured 2026-10-15 on v1.37.0 in the pinned image,
	// with `g` defined in `g.inc` and running `cd /nx` on that file's line 3:
	//
	//	at the prompt, `. ./g.inc` then `g`        ash: cd: can't cd …
	//	`g` called from inside another `.` file     ash: cd: line 3: can't cd …
	//	`h` typed at the prompt, called from a file ash: cd: line 2: can't cd …
	//	`ash -c '. ./g.inc; g'` (control)           ash: cd: line 3: can't cd …
	//
	// so the same body names its line while a file is being read and not at
	// the prompt, wherever it was defined.
	PromptLocatesAFunctionReadFromAFile bool

	// bodyLocation and bodyBuiltinLocation are Location and BuiltinLocation
	// as they stood before a route replaced them, for a diagnostic the
	// function rule locates. See keepBodyLocation.
	bodyLocation, bodyBuiltinLocation LocationStyle
	bodyLocationKept                  bool
	// locatedForStdin says ForStdin made this vector, so the route's shape
	// is the one StdinIsLocatedAsAPrompt narrows. See Runner.locatesAsAPrompt.
	locatedForStdin bool
	// writtenLocation and writtenBuiltinLocation are what Location and
	// BuiltinLocation were before LocateCommandStringAsAPrompt moved them,
	// kept for the refusal that is worded as written. See
	// Runner.interactiveSubstRefusal.
	writtenLocation, writtenBuiltinLocation LocationStyle
	writtenLocationKept                     bool

	// The wordings below replace their unprefixed namesakes for a line typed
	// at a prompt. Empty — the common answer, and every field for the other
	// four dialects — leaves the wording alone.
	//
	// They exist for one shell and one rule: ksh93 writes the line **inside**
	// its sentence rather than in the location, so a route that names no line
	// cannot be expressed by the location alone. Measured 2026-09-11 at its
	// prompt, every sentence it writes about a parse failure is its script
	// sentence with ` at line N` taken out:
	//
	//	if; then          syntax error: `;' unexpected
	//	if true; then     syntax error: `then' unmatched
	//	x='never closed   syntax error: `'' unmatched
	//	v=$(echo hi       syntax error: `(' unmatched
	//	echo one &&       syntax error: `end of file' unexpected
	//	echo ${x@         syntax error: `newline' unexpected
	//
	// A pair per sentence rather than a rule that edits one: a format string
	// this package rewrote would be a wording no dialect wrote, and the
	// dialect that needs these builds both halves of each pair from one call
	// so the two cannot drift.
	PromptSyntaxUnexpected          string
	PromptUnterminated              string
	PromptUnterminatedNoConstruct   string
	PromptUnmatchedQuote            string
	PromptUnmatchedCmdSubst         string
	PromptUnmatchedArithSubst       string
	PromptUnmatchedArithCommand     string
	PromptUnmatchedBraceSubst       string
	PromptUnmatchedBraceSubstAtStop string
	PromptUnmatchedProcSubst        string
	PromptBadSubstitution           string
	PromptForArithHeader            string
}

// LocationStyle is one shell's way of saying where a diagnostic happened.
//
// It is an enumeration rather than a format string because the shapes are a
// closed set that was measured, and a format string invites a fifth spelling
// that no shell actually uses.
type LocationStyle int

const (
	// LocationNone names the shell and stops: `ksh: msg`. Also the
	// substrate's own.
	LocationNone LocationStyle = iota
	// LocationColonLine is `dash: 1: msg`.
	LocationColonLine
	// LocationLineWord is `bash: line 1: msg`.
	LocationLineWord
	// LocationTightLine is `zsh:1: msg`.
	LocationTightLine
	// LocationLineWordAfterFirst is `ksh: line 2: msg`, and `ksh: msg` on
	// line 1 — the line is named only once there is a line worth naming.
	//
	// ksh93's answer for `-c`, and only for `-c`: a script file and a
	// program on standard input name line 1 like any other, which
	// ScriptLocation and StdinLocation carry. Measuring only
	// `sh -c 'one-liner'` cannot tell this from LocationNone, and that is how
	// LocationNone got here.
	LocationLineWordAfterFirst
	// LocationBracketLine is `ksh: script[1]: msg` — the line in brackets,
	// against the shell's name rather than after it.
	//
	// ksh93 uses it for the messages a *builtin* speaks, and the word form
	// for everything else, which is what BuiltinLocation selects between.
	LocationBracketLine
	// LocationBracketLineAfterFirst is LocationBracketLine with the line
	// left out on line 1, the same way LocationLineWordAfterFirst leaves it
	// out — ksh93's answer for `-c`, where line 1 names no line at all.
	LocationBracketLineAfterFirst
	// LocationNameOnly is the shell's name and nothing more: `zsh: msg`,
	// with no line however deep in the input the failure was. Distinct from
	// LocationNone so the Stdin fields can choose it — their zero already
	// means "the same as Location".
	LocationNameOnly
	// LocationBuiltinNameOnly is the *builtin's* name alone: `shift: msg`,
	// no shell and no line — zsh's answer for a builtin's complaint when
	// the script arrived on standard input. A message the shell itself
	// speaks falls back to the shell's name.
	LocationBuiltinNameOnly
)

// BadOptionName is which part of a leading `-` word a bad-option complaint
// names. See Diagnostics.BadOptionNaming.
type BadOptionName int

const (
	// BadOptionFirstCharacter names the first letter the builtin cannot use,
	// dashes not skipped — so `--version` is `--`, and `read -rx` is `-x`
	// because `r` is an option it has. bash and dash, and the substrate's
	// own.
	BadOptionFirstCharacter BadOptionName = iota
	// BadOptionWholeWord names a `--` word as written: `--version`. A
	// single-dash bundle still names the letter — `read -rx` is `-x` here
	// too. ksh93.
	BadOptionWholeWord
	// BadOptionFirstUnknownLetter skips every leading dash and names the
	// first letter the builtin does not know: `--version` is `-v`, and `-e`
	// where `v` is an option it has. zsh.
	BadOptionFirstUnknownLetter
)

func (b BadOptionName) String() string {
	switch b {
	case BadOptionWholeWord:
		return "BadOptionWholeWord"
	case BadOptionFirstUnknownLetter:
		return "BadOptionFirstUnknownLetter"
	}
	return "BadOptionFirstCharacter"
}

// HashListingForm is the shape a bare `hash` writes the command hash in. See
// Diagnostics.HashListing.
//
// Three shapes over four shells, measured 2026-09-13 after running `ls` and
// `cat`. The table is the same table in all of them; what differs is how much
// of it the listing admits to.
type HashListingForm int

const (
	// HashListingPathOnly prints the resolved path and nothing else, one per
	// line: `/bin/ls`. dash, and the substrate's own — it is the least the
	// listing can say and still be a listing, and POSIX describes no more.
	HashListingPathOnly HashListingForm = iota
	// HashListingNameEqualsPath prints `ls=/bin/ls`, which is the shape an
	// assignment would have. zsh and ksh93, the two whose hash is a view of
	// a wider naming table.
	HashListingNameEqualsPath
	// HashListingHitsAndPath prints a `hits<TAB>command` header and then a
	// right-aligned count beside each path. bash alone, and the only column
	// that keeps a count to print.
	HashListingHitsAndPath
)

func (h HashListingForm) String() string {
	switch h {
	case HashListingNameEqualsPath:
		return "HashListingNameEqualsPath"
	case HashListingHitsAndPath:
		return "HashListingHitsAndPath"
	}
	return "HashListingPathOnly"
}

// TestUnknownOperatorReport is what a long `test` expression says about a
// word spelled like an operator the shell does not have.
//
// Measured 2026-09-12 against `[ -Q x -a -n x ]`, with `-Q` chosen because no
// dialect has it, so the answer is about the *spelling* rather than about one
// missing operator:
//
//	dash    [: -Q: unexpected operator
//	bash    [: too many arguments
//	bash32  [: -Q: unary operator expected
//	ksh93   [: x: unknown operator
//	zsh     zsh:[:1: unknown condition: -Q
//
// A bare `-` is not such a word in any of them — `[ - x -a -n x ]` falls back
// to each shell's plain-word complaint — and the spelling rule is nothing
// narrower than "a dash with something after it": `-QQ`, `-1`, `--f`, `-+`
// and `-Q=` are all named the same way.
type TestUnknownOperatorReport int

const (
	// TestUnknownOperatorCounted reads the word as an ordinary operand and
	// reports the argument count when the expression runs out with words
	// left over: bash 5.3, and the substrate's own. It is the answer that
	// hides which word was the problem, and it is bash's, so it must not be
	// swept up by a fix aimed at the other three answers.
	TestUnknownOperatorCounted TestUnknownOperatorReport = iota
	// TestUnknownOperatorLeavesAnOperand also declines to read the word as
	// an operator, but complains about the *primary* rather than the count:
	// the word and the one after it are two operands with no operator
	// between them, which is the three-word complaint's shape and takes the
	// three-word complaint's wording and blame. dash names the first of the
	// two and ksh93 the second, which is exactly what TestNamesFirstOperand
	// already decides, so nothing further is needed here.
	TestUnknownOperatorLeavesAnOperand
	// TestUnknownOperatorNamed reads it as an operator and says it has never
	// heard of it, which is the only answer that names the word the reader
	// has to change: zsh.
	TestUnknownOperatorNamed
)

func (t TestUnknownOperatorReport) String() string {
	switch t {
	case TestUnknownOperatorLeavesAnOperand:
		return "TestUnknownOperatorLeavesAnOperand"
	case TestUnknownOperatorNamed:
		return "TestUnknownOperatorNamed"
	}
	return "TestUnknownOperatorCounted"
}

// Wording renders one failure, using the dialect's format when it has one.
//
// The fallback is the substrate's own wording, so a dialect that says nothing
// about a failure still produces a sensible message rather than an empty one.
// Both formats must take the same verbs, which is what the field comments
// document.
func Wording(custom, fallback string, args ...any) string {
	if custom == "" {
		custom = fallback
	}
	if !strings.Contains(custom, "%") {
		// A format is allowed to ignore what it is given. dash's `shift`
		// message names no count where ksh93's does, and passing the count
		// to both is simpler than deciding per dialect which to pass —
		// provided the unused one does not become "%!(EXTRA int=5)", which
		// is exactly what it did.
		return custom
	}
	return fmt.Sprintf(custom, args...)
}

// escapeToken spells a token the way a diagnostic can print it: a newline is
// the one that arrives as itself and has to be written rather than obeyed.
func escapeToken(s string) string {
	switch s {
	case "\n":
		return `\n`
	case "":
		return s
	}
	return s
}

// SourceReport is a diagnostic about borrowed text — the text `eval` was
// given, or a file `.` read — with the source named the way this dialect
// names it.
//
// Three shapes, and the shells split three ways over one question: dash names
// the source after the location, bash and ksh93 before it, and zsh puts it
// where the shell's own name goes and prints no label.
func (d *Diagnostics) SourceReport(naming SourceNaming, shell, source string, line int, msg string) string {
	d = d.forBorrowed()
	switch naming {
	case SourceReplacesShell:
		return d.prefix(source, "", false, line) + msg
	case SourceBeforeLocation:
		return d.borrowedPrefix(shell, source, line) + msg
	}
	return d.prefix(shell, "", false, line) + source + ": " + msg
}

// forBorrowed returns the diagnostics a message about borrowed text should
// use: the location style is the borrowed one where the dialect has a second
// answer for it, and everything else is unchanged.
//
// The same shape as ForScript and ForStdin, and for the same reason — see
// BorrowedLocation for the shell that splits the two and the rows it is read
// off. It is applied wherever borrowed text is located, so a parse failure
// inside a sourced file and a run-time failure inside the same file cannot
// disagree about whether the line is written.
func (d *Diagnostics) forBorrowed() *Diagnostics {
	if d.BorrowedLocation == LocationNone {
		return d
	}
	n := d.Clone()
	n.Location = n.BorrowedLocation
	return n
}

// Clone is a copy of the table on the heap, for a route that adjusts one
// without writing through the one it was handed.
//
// The table is about 10 KB, and every method takes it by pointer so that a
// function calling one on an error path does not reserve room for a copy on
// its frame whether or not that branch runs: 124 functions in this package
// held frames of 20 KB or more that way, which is what kept a start's stack
// one doubling deeper than its depth needed (#6610). A copy, where a route
// needs one, is made here and nowhere on a frame.
//
// Not inlined: inlined into a caller, the copy below goes through a temporary
// on the caller's frame, which is the 10 KB this exists to keep off it.
// Measured on darwin/arm64 from the prologues: locationPrefixNamed's frame was
// 22 KB with this inlined and under 2 KB with it not.
//
//go:noinline
func (d *Diagnostics) Clone() *Diagnostics {
	n := new(Diagnostics)
	*n = *d
	return n
}

// borrowedPrefix renders the start of a diagnostic for the dialects that name
// borrowed text between their own name and the location: `ash: ./p.sh: line
// 2: `, and bash's `bash: eval: line 2: `.
//
// It takes no builtin because the two names are *alternatives* rather than a
// pair: the one dialect that both names borrowed text here and names the
// builtin that is speaking writes the builtin in this very slot, so the
// caller hands it over in place of the source. See Runner.locationPrefixNamed,
// and Runner.borrowedName for the same rule in the dialect that writes the
// name after the location instead (#2532).
//
// The caller is expected to have applied [Diagnostics.forBorrowed] already —
// SourceReport does it for the parse path, and Runner.locationPrefixNamed for the
// run-time one.
func (d *Diagnostics) borrowedPrefix(shell, source string, line int) string {
	if shell == "" && !d.NamedByAnEmptyWord {
		shell = "sh"
	}
	return shell + ": " + source + ": " + d.locationOnly(line)
}

// SourceNaming is where the name of borrowed text goes.
type SourceNaming int

const (
	// SourceAfterLocation names it last: dash's `dash: 3: ./f.sh: …`. The
	// zero value, and the substrate's own.
	SourceAfterLocation SourceNaming = iota
	// SourceBeforeLocation names it between the shell and the line: bash's
	// `bash: eval: line 2: …`, and ksh93 for both kinds.
	SourceBeforeLocation
	// SourceReplacesShell names it *instead* of the shell: zsh's
	// `(eval):1: …`, and bash for a sourced file.
	SourceReplacesShell
)

// locationOnly is the location without a name in front of it, for the one
// shape that has already printed one.
func (d *Diagnostics) locationOnly(line int) string {
	switch d.Location {
	case LocationColonLine:
		return fmt.Sprintf("%d: ", line)
	case LocationLineWord:
		return fmt.Sprintf("line %d: ", line)
	case LocationTightLine:
		return fmt.Sprintf("%d: ", line)
	}
	return ""
}

// ParseFailureLine is where a parse failure happened, or 0 if the error does
// not say.
//
// It sits beside ParseFailure and is exported for the same reason: the front
// end and the builtins that parse borrowed text must agree, and the line is as
// much a part of the dialect's answer as the wording. One shell puts an
// unterminated construct on the line *after* the input's last, so reading
// `Pos.Line` directly gets it wrong — which is what the front end did while
// `eval` and `.` got it right, the two paths disagreeing exactly as one shared
// front end exists to prevent.
func (d *Diagnostics) ParseFailureLine(err error) int {
	if n, counted := d.missingFuncBodyLine(err); counted {
		// A body that never came is numbered from its parentheses in one
		// dialect rather than from the top of the input, and nought there
		// means no line at all. See MissingFuncBodyCountsFromItsParens.
		return n
	}
	return d.parseFailureLineInTheInput(err)
}

// parseFailureLineInTheInput is ParseFailureLine with the one dialect rule
// that answers a *distance* left out, so the number is always a line of the
// input the failure was found in.
//
// Two questions rather than one, because a caller that indexes the text needs
// the position and a caller that writes the location needs what the dialect
// writes, and for a function body that never came those are different numbers
// — the second is counted from the parentheses. Reading the written one as a
// position quoted the wrong line, and reading it as "no line" dropped the
// quote altogether (#3961).
func (d *Diagnostics) parseFailureLineInTheInput(err error) int {
	var se *syntax.Error
	if !errors.As(err, &se) {
		return 0
	}
	if se.Kind == syntax.ErrUnmatched {
		if body, _, ok := d.substitutionBodyReplacesTheQuote(se); ok {
			// The line moves with the message: the token's own, not the end
			// of the input.
			return d.parseFailureLineInTheInput(body)
		}
		// The openers that hold a program, together: the dialect that puts
		// an unmatched `$(` at the line after the input's last puts `<(`,
		// `>(` and `=(` there too, which is measured rather than assumed.
		//
		// And `${ cmd;}` with them, which is the one whose opener does not
		// say so: `${x}` is the same two characters and is blamed at the
		// brace in that dialect, so the form travels on the error instead.
		// See Error.HoldsProgram.
		if se.HoldsProgram || se.Token == "$(" || se.Token == "<(" || se.Token == ">(" || se.Token == "=(" {
			if d.CmdSubstUnmatchedAtEnd && se.EndLine > 0 {
				return se.EndLine
			}
		} else if d.UnmatchedReportedAtOpener {
			return int(se.Pos.Line)
		}
		if se.EofLine > 0 {
			if d.UnmatchedBraceSubstDropsTheNameNewline && se.Token == "${" &&
				se.BraceNameStop == "newline" && !se.BraceNameStopFollowsAPrefix {
				return max(se.EofLine-1, 1)
			}
			return se.EofLine
		}
		return int(se.Pos.Line)
	}
	if line, moved := d.newlineLine(se); moved {
		return line
	}
	if d.UnterminatedEndsOnNextLine && se.EndLine > 0 {
		return se.EndLine
	}
	return int(se.Pos.Line)
}

// pointOpensAFloatAfterAnOperand reports whether a refused token that begins
// with a point is a whole floating literal standing where an operator
// belonged — `.5` behind `0x10`, `a`, `(1)` or a blank — rather than a point
// the reader could not make a literal of.
//
// Measured 2026-10-04 on zsh 5.9.2: `$(( 0x10.5 ))`, `$(( 2#1.1 ))`,
// `$(( a.5 ))`, `$(( 1 .5 ))` and `$(( (1).5 ))` are all `operator expected
// at `.5'`, where a point with no digit behind it — `0x1.`, `0xf.f`,
// `0x1 .x` — is the floating-constant refusal. So is a point straight after a
// decimal numeral, `1.5.5`, `.5.5` and `1e3.5`, which that numeral's own reader took
// as part of itself.
func pointOpensAFloatAfterAnOperand(token, expr string) bool {
	if len(token) < 2 || token[1] < '0' || token[1] > '9' || !strings.HasSuffix(expr, token) {
		return false
	}
	before := expr[:len(expr)-len(token)]
	// Back over the operand the point stands against, if it touches one.
	i := len(before)
	for i > 0 && (isNameByte(before[i-1]) || before[i-1] == '.' || before[i-1] == '#') {
		i--
	}
	operand := before[i:]
	// A numeral may begin with its own point, `.5`, and then it is a decimal
	// one: `$(( .5.5 ))` is the floating-constant refusal too.
	numeral := strings.TrimPrefix(operand, ".")
	if numeral == "" || numeral[0] < '0' || numeral[0] > '9' {
		// A blank, a group or a name: nothing read the point as its own.
		return true
	}
	// A numeral. Only a decimal one reads a point as part of itself.
	if strings.ContainsAny(operand, "#xX") {
		return true
	}
	return false
}

// arithParseFailure words an expression the parser refused, blaming expr.
//
// The text blamed is a parameter rather than the error's own, because it is
// not always the text that failed: one dialect names a substring's offset
// together with everything after it in the range, so `${x:1+:2}` is reported
// as `1+:2` where the parser was handed `1+`. Every other caller passes what
// the parser saw.
func (d *Diagnostics) arithParseFailure(se *syntax.Error, expr string) string {
	if w := d.ArithDoubledPointInTheNumeral; w != "" && doubledPointInTheLeadingNumeral(expr) {
		// A numeral at the very front of the expression that met a second
		// point straight after its first. One dialect has a sentence of its
		// own for it and names the *character* rather than the expression's
		// failure. See ArithDoubledPointInTheNumeral.
		return Wording(w, ".: invalid character in expression - %[1]s", expr)
	}
	if d.ArithBadFloatConstant != "" && strings.HasPrefix(se.Token, ".") &&
		!pointOpensAFloatAfterAnOperand(se.Token, expr) {
		// A point that begins a refused token is a floating literal this
		// dialect committed to reading and could not, which it words as
		// neither operand complaint and quotes nothing in. See
		// ArithBadFloatConstant.
		return d.ArithBadFloatConstant
	}
	if se.Kind == syntax.ErrArithMissingCloseParen && d.ArithGroupWordsTheLeftover {
		switch se.GroupLeftover {
		case syntax.ErrArithBadOperator, syntax.ErrArithOperand, syntax.ErrArithIllegalByte:
			// A group whose leftover could be no operand, in the dialect
			// that words that leftover as itself. See the field.
			left := *se
			left.Kind, left.Token = se.GroupLeftover, se.GroupLeftoverToken
			left.GroupLeftover, left.GroupLeftoverToken = syntax.ErrSyntax, ""
			return d.arithParseFailure(&left, expr)
		}
	}
	reason, fallback := d.ArithOperandExpected, "operand expected"
	switch se.Kind {
	case syntax.ErrArithOperandEnd:
		// Empty is "the same wording as the other operand failure" rather
		// than "no wording", which is what keeps the two dialects that do not
		// distinguish the cases from having to write one sentence twice.
		reason, fallback = d.ArithExpressionRanOut, "operand expected"
		if reason == "" {
			reason = d.ArithOperandExpected
		}
		if readOn(se, expr) {
			// The dialect blames more text than the parser was handed, which
			// means it read more than the parser did — so what ran out for us
			// did not run out for it, and the wording is the other one.
			//
			// It is the substring range: one dialect reports `${x:1+:2}` as
			// `1+:2` where the parser saw `1+`, because it reads the offset
			// and the length as one string. Naming the whole range and
			// reading the whole range are the same fact about that shell, so
			// the blamed text is enough to know it and no second flag has to
			// be kept in step with the first.
			reason, fallback = d.ArithOperandExpected, "operand expected"
		}
	case syntax.ErrArithIllegalByte:
		reason, fallback = d.ArithIllegalByte, "illegal character"
		if reason == "" {
			reason = d.ArithOperandExpected
		}
	case syntax.ErrArithCharacterMissing:
		reason, fallback = d.ArithCharacterMissing, "character missing after ##"
	case syntax.ErrArithBadOutputFormat:
		reason, fallback = d.ArithBadOutputFormat, "bad output format specification"
	case syntax.ErrArithBadBaseSyntax:
		reason, fallback = d.ArithBadBaseSyntax, "bad base syntax"
		if reason == "" {
			reason = d.ArithBadOutputFormat
		}
	case syntax.ErrArithMissingCloseParen:
		reason, fallback = d.ArithMissingCloseParen, "operator expected"
		if d.ArithColonInAGroup != "" && strings.HasPrefix(strings.TrimLeft(se.Token, " \t"), ":") {
			// A colon where the `)` belongs, in the dialect with a sentence
			// for it. See the field.
			reason = d.ArithColonInAGroup
		}
		if d.ArithRefusedByteInAGroup != "" && se.GroupLeftover == syntax.ErrArithIllegalByte {
			// A byte the reader refuses outright, where the `)` belongs, in
			// the dialect with a sentence for it. See the field.
			reason = d.ArithRefusedByteInAGroup
		}
		if reason == "" {
			// A dialect with no sentence of its own for the unclosed group
			// says what it says about any text an expression could not use,
			// which is what it would have said had the group closed.
			reason = d.ArithOperatorExpected
		}
	case syntax.ErrArithAssignToNonPlace:
		reason, fallback = d.ArithAssignToNonPlace, "attempted assignment to non-variable"
		if reason == "" {
			// The two dialects that reach an lvalue complaint through the
			// *operator* say the same sentence here, so they write it once.
			reason = d.ArithIncrementNeedsAPlace
		}
		if reason == "" {
			// And a dialect with no lvalue sentence at all says what it said
			// before this kind existed, which is what it says about any text
			// an expression could use for nothing.
			reason, fallback = d.ArithOperatorExpected, "operator expected"
		}
	case syntax.ErrArithOperator:
		reason, fallback = d.ArithOperatorExpected, "operator expected"
	case syntax.ErrArithUnmatchedCloseParen:
		reason, fallback = d.ArithUnmatchedCloseParen, "operator expected"
		if reason == "" {
			reason = d.ArithOperatorExpected
		}
	case syntax.ErrArithBadOperator:
		reason, fallback = d.ArithBadOperator, "operator expected"
		if reason == "" {
			// Only one dialect separates the two; for the rest the operator
			// wording covers both.
			reason = d.ArithOperatorExpected
		}
	case syntax.ErrArithConditionalThen:
		reason, fallback = d.ArithConditionalThen, "operand expected"
		if reason == "" {
			reason = d.ranOutOfOperand()
		}
	case syntax.ErrArithConditionalElse:
		reason, fallback = d.ArithConditionalElse, "operand expected"
		if reason == "" {
			reason = d.ranOutOfOperand()
		}
	case syntax.ErrArithConditionalColon:
		reason, fallback = d.ArithConditionalColon, "expected : in an arithmetic conditional"
	case syntax.ErrArithColonWithoutQuestion:
		reason, fallback = d.ArithColonWithoutQuestion, "expected : in an arithmetic conditional"
		if reason == "" {
			// A dialect with no sentence for a stray colon reads the byte as
			// text left over and says what it says about any of it, which is
			// what it said before this kind reached it.
			reason, fallback = d.ArithOperatorExpected, "operator expected"
		}
		if d.ArithColonWithoutQuestionLine != "" {
			// And one dialect reverses the whole line for it — see the
			// field.
			return Wording(d.ArithColonWithoutQuestionLine, "", d.arithBlamedText(expr))
		}
	}
	if sub, ok := d.arithUnclosedSubscript(expr, se); ok {
		// One dialect reads a name whose subscript never closes as a **bad
		// subscript** rather than as text an expression could not use, and
		// names it from the name rather than from the bracket. See
		// ArithUnclosedSubscript.
		return Wording(d.ArithError, "%[1]s: %[2]s",
			d.arithBlamedText(expr), Wording(d.ArithUnclosedSubscript, "", sub), sub)
	}
	token := d.arithShownToken(se.Token)
	return Wording(d.ArithError, "%[1]s: %[2]s",
		d.arithBlamedText(expr), Wording(reason, fallback, token), token)
}

// arithShownToken is the blamed text as far as the dialect shows it. See
// ArithBlamedTextShownTo.
func (d *Diagnostics) arithShownToken(token string) string {
	if n := d.ArithBlamedTextShownTo; n > 0 && len(token) > n {
		return token[:n] + "..."
	}
	return token
}

// arithUnclosedSubscript reports the text a **bad subscript** refusal names,
// where the leftover this failure is about is a name whose bracket never closed.
//
// Only where the dialect has the sentence, so nothing changes for a dialect
// without it — neither the reason nor, which matters more, the extent the
// refusal names. See ArithUnclosedSubscript for the rows and the controls.
//
// Read off the text rather than from the parser, because what parts the two
// readings is lexical and the reader has already done its job: the leftover is
// a name followed by a `[` that nothing closes. Backing over the name is the
// whole of the extent change — the reader stops at the bracket, and the column
// that words this blames from the name.
func (d *Diagnostics) arithUnclosedSubscript(expr string, se *syntax.Error) (string, bool) {
	if d.ArithUnclosedSubscript == "" {
		return "", false
	}
	switch se.Kind {
	case syntax.ErrArithOperator, syntax.ErrArithBadOperator:
	default:
		// The two leftover-text kinds and nothing else: a refusal about an
		// operand, a byte or a conditional is not about a subscript however
		// the text around it reads.
		return "", false
	}
	at := strings.LastIndex(expr, se.Token)
	if se.Token == "" || at < 0 {
		return "", false
	}
	// Back over the name the bracket belongs to. Where the leftover already
	// opens with one — `b[c` — the bracket is inside the token instead.
	for at > 0 && isNameByte(expr[at-1]) {
		at--
	}
	if !isNameStartByte(expr[at]) {
		// No name at all: `[c` is an operand nobody wrote, and `b[c][` is a
		// stray bracket whose own `]` stands in front of it.
		return "", false
	}
	// The bracket has to follow the name **immediately**, which is the whole of
	// what makes this a subscript rather than a name with an accident behind it:
	// the subscript reader meets `name[` and looks for the closer, and text it
	// gave up on earlier never reaches that point. `x],b[$(cmd)` is the shape
	// that parts them — the leftover opens at the `]` after `x`, so the reader
	// stopped there and the `b[` further along is not what it was refusing.
	open := at
	for open < len(expr) && isNameByte(expr[open]) {
		open++
	}
	if open >= len(expr) || expr[open] != '[' {
		return "", false
	}
	if strings.IndexByte(expr[open:], ']') >= 0 {
		// The bracket closes after all, so whatever is wrong here is not that.
		return "", false
	}
	return expr[at:], true
}

// isNameByte and isNameStartByte are the name alphabet, for the scan above.
func isNameByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isNameStartByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// doubledPointInTheLeadingNumeral reports whether the expression opens with a
// numeral that met `..` — a second point directly after the one that would
// have made it a float.
//
// It is the *front* of the expression and nowhere else, which is the whole of
// the rule and is measured rather than reasoned out. Thirty-odd probes on
// ksh93u+ 2012-08-01, 2026-09-15, under `env -i PATH=/usr/bin:/bin` and read
// from a file so that the blanks are the expression's own:
//
//	fires                             does not
//	 1..2   ..1   1..   ...   1...2    1 + 3..4   1 * 3..4   1+2..3
//	 007..1  0..1  00..1  9..0  08..1  (3..4)     (1..2      - 1..2
//	 -1..2   +1..2   1..2 )            + 1..2     ++1..2     +-1..2
//	 0x1..2  0X1..2  0x1e..2           0x..1      0b1..2     1_..2
//	 blanks then 1..2, and 1..2 then   1 ..2      1 .. 2     1.2..3
//	 1..2*3  1..2,3  1..2?1:2  1..e    1e1..2     1.2e.3     1.1.
//
// so: past any blanks, at most one sign written *against* the numeral, a run
// of digits — hex digits where the run opened `0x`, and that run may not be
// empty there — and then two points together. `1.2..3` is the row that says
// the two points have to follow the digit run rather than appear anywhere in
// the numeral, and `1e1..2` the row that says the run ends at the exponent.
//
// A subscript is its own expression and reaches this with its own text:
// `$(( a[1..2] ))` is `.: invalid character in expression - 1..2` there, with
// no blanks around it.
func doubledPointInTheLeadingNumeral(expr string) bool {
	i := 0
	for i < len(expr) && (expr[i] == ' ' || expr[i] == '\t') {
		i++
	}
	if i < len(expr) && (expr[i] == '+' || expr[i] == '-') {
		i++
	}
	if len(expr) > i+1 && expr[i] == '0' && (expr[i+1] == 'x' || expr[i+1] == 'X') {
		start := i + 2
		i = start
		for i < len(expr) && isHexDigit(expr[i]) {
			i++
		}
		if i == start {
			// `0x` with no digit after it is not a numeral this reader
			// finished, and the sentence is the ordinary one: `$(( 0x..1 ))`
			// is `0x..1 : arithmetic syntax error` there.
			return false
		}
	} else {
		for i < len(expr) && expr[i] >= '0' && expr[i] <= '9' {
			i++
		}
	}
	return strings.HasPrefix(expr[i:], "..")
}

// ranOutOfOperand is the sentence for a value that was wanted and never came,
// which is one field for most dialects and two for the one that parts an
// expression that ran out from an operand it found.
func (d *Diagnostics) ranOutOfOperand() string {
	if d.ArithExpressionRanOut != "" {
		return d.ArithExpressionRanOut
	}
	return d.ArithOperandExpected
}

// arithBlamedText is the expression as this dialect quotes it back.
//
// The text the construct held, less the leading blanks in the one dialect
// that starts reading at the first character of the expression proper. Not
// trimmed at both ends for everyone, which is what this was: it made
// `$(( 1/0 ))` read `1/0: divide by zero` in a shell that writes
// ` 1/0 : divide by zero`, and there is no shell in the panel the trimmed
// form is right for.
func (d *Diagnostics) arithBlamedText(expr string) string {
	if d.ArithErrorSkipsLeadingSpace {
		return strings.TrimLeft(expr, " \t")
	}
	return expr
}

// arithConstructFailure is a math complaint raised by a construct rather than
// by an expansion, named the way this dialect names one.
//
// The construct's spelling comes from the caller because it is the caller that
// knows it, and a dialect either names all of them or none: one field and one
// door, rather than a field per construct that could disagree.
func (d *Diagnostics) arithConstructFailure(construct, msg string) string {
	if !d.ArithErrorNamesTheConstruct {
		return msg
	}
	return construct + ": " + msg
}

// readOn reports whether the dialect blaming expr read past what the parser
// was handed — the blamed text starts with the expression and continues.
func readOn(se *syntax.Error, expr string) bool {
	return len(expr) > len(se.Expr) && strings.HasPrefix(expr, se.Expr)
}

// newlineLine is the line a refused newline is blamed on in this dialect, and
// whether that is anywhere other than where the token stands.
//
// The line the newline *ends* is the one after the line it was written at the
// end of, which is a fact about the character and not about the text. See
// UnexpectedNewlineIsOnTheNextLine.
//
// Two callers, and both are needed: the location a report is written at, and
// the line verb of the one dialect that carries the number inside its
// sentence. Those are the same number and disagreed while only the first
// asked.
func (d *Diagnostics) newlineLine(se *syntax.Error) (int, bool) {
	if se.Class != syntax.ClassNewline || !d.UnexpectedNewlineIsOnTheNextLine {
		return 0, false
	}
	return int(se.Pos.Line) + 1, true
}

// namesTheSourceText reports whether this dialect echoes a refused word back
// as it was written. See [UnexpectedWordNaming].
func (d *Diagnostics) namesTheSourceText(se *syntax.Error) bool {
	switch d.UnexpectedWordNaming {
	case UnexpectedWordIsSourceText:
		return true
	case UnexpectedWordIsSourceTextWhenItExpands:
		return se.TokenHoldsExpansion
	}
	return false
}

// unexpectedToken words a token the grammar did not want, which is one
// sentence shared by two failures: a token in the wrong place anywhere, and
// an operand a conditional operator could not take in a dialect with no
// sentence of its own for that.
func (d *Diagnostics) unexpectedToken(se *syntax.Error) string {
	token := se.Token
	if se.TokenSource != "" && d.namesTheSourceText(se) {
		// A refused word echoed back as it was written rather than as what
		// it comes to. Only a word has a second spelling, which is why
		// TokenSource is empty for everything else.
		token = se.TokenSource
	}
	if d.SyntaxUnexpectedNamesTheOpener && se.TokenOpener != "" {
		token = se.TokenOpener
	}
	if d.SyntaxUnexpectedNamesTheDisowningOperatorWithAPipe &&
		se.Class == syntax.ClassOperator && se.Token == "&!" {
		// The operator's other spelling, which is the one this dialect
		// names it by.
		//
		// Gated on the class, because a refused *word* reaches this
		// sentence carrying the same literal: `{ :; } '&!'` is a word whose
		// se.Token is the bare `&!`, its quoting held elsewhere, and it
		// must come back `'&!'`. The class is where the parser recorded
		// which of the two it read, so it is the only thing parting them —
		// dropping it folds the word too. See the field.
		token = "&|"
	}
	// A refused IO number, named by the operator behind it where this
	// dialect passes over it, and by a byte of its own where it does not.
	// Ahead of the here-document rule, which then applies to the operator.
	// See SyntaxUnexpectedIONumberIsItsOperator.
	switch {
	case d.SyntaxUnexpectedIONumberIsItsOperator && se.IONumberOperator != "" &&
		(!se.FdVariable || se.InCaseWord ||
			(se.InWordList && d.SyntaxUnexpectedFdVariableInAWordListIsItsOperator)):
		token = se.IONumberOperator
	case se.FdVariable && d.SyntaxUnexpectedFdVariable != "":
		token = d.SyntaxUnexpectedFdVariable
	}
	if d.SyntaxUnexpectedHereDocumentIsTwoAngles && se.Redirect &&
		strings.HasPrefix(token, "<<") {
		token = "<<"
	}
	form := d.SyntaxUnexpected
	if se.Class == syntax.ClassWord && d.SyntaxUnexpectedWord != "" {
		form = d.SyntaxUnexpectedWord
	}
	if se.Class == syntax.ClassNewline && d.SyntaxUnexpectedNewline != "" {
		form = d.SyntaxUnexpectedNewline
	}
	if se.FdVariable && se.FdVariableReadText != "" && d.SyntaxUnexpectedFdVariableReadText != "" {
		form, token = d.SyntaxUnexpectedFdVariableReadText, se.FdVariableReadText
	}
	if se.Redirect && d.SyntaxRedirectUnexpected != "" {
		// One dialect does not name the token here at all. What it expected
		// is still appended, because the two halves are independent:
		// measured 2026-09-19, dash 0.5.12 answers `case > in x) ;; esac`
		// with `redirection unexpected (expecting word)`.
		return d.SyntaxRedirectUnexpected + d.expectingClause(se)
	}
	if se.Construct == "[[" && d.CondSyntaxUnexpected != "" {
		// A token refused inside a condition, where this dialect says
		// something shorter than it says anywhere else.
		form = d.CondSyntaxUnexpected
		if d.CondSyntaxNamesTheTextRead && se.CondReadText != "" {
			token = se.CondReadText
		}
	}
	line := int(se.Pos.Line)
	if moved, ok := d.newlineLine(se); ok {
		line = moved
	}
	if d.DiagnosticNamesAWordVisibly && se.Class != syntax.ClassNewline {
		// The token as the near text of an unmatched construct is written:
		// measured 2026-10-16 on zsh 5.9.2, `{ echo; } <0x01>a` is near
		// `^Aa`, and under a UTF-8 locale `{ echo; } <0xe1>a` is near
		// `\M-aa` on every route — a file, standard input, `-c`, `eval`,
		// `.`, a trap's text, `-n` and a startup file (#6786). The bytes
		// past ASCII are the writer's; see nearText.
		token = escapeASCIIControls(token)
	}
	return Wording(form, `"%[1]s" unexpected`, token, se.Expected, line) +
		d.expectingClause(se)
}

// expectingClause is what this dialect appends to say what would have been
// valid, empty where it never says.
//
// Two forms rather than one, because a dialect that says it parts a spelling
// from a class the same way it parts a refused token from a refused class:
// `(expecting "do")` names one word and `(expecting word)` names any. See
// SyntaxExpectingClass.
func (d *Diagnostics) expectingClause(se *syntax.Error) string {
	if se.Expected == "" {
		return ""
	}
	form := d.SyntaxExpecting
	if se.ExpectedIsAClass && d.SyntaxExpectingClass != "" {
		form = d.SyntaxExpectingClass
	}
	if form == "" {
		return ""
	}
	return Wording(form, "", se.Expected)
}

// nearText is the quoted word an unmatched construct ran out inside, cut to
// the length this dialect prints.
//
// See UnmatchedNearMaxBytes for the measurement. The comparison is `>=` and
// not `>` because the shell appends its ellipsis at exactly the limit, with
// nothing removed, and the slice is by byte because the shell's is.
func (d *Diagnostics) nearText(text string) string {
	if d.UnmatchedNearMaxBytes > 0 && len(text) >= d.UnmatchedNearMaxBytes {
		text = text[:d.UnmatchedNearMaxBytes] + "..."
	}
	if !d.NearTextEscapesControlCharacters {
		return text
	}
	if d.DiagnosticNamesAWordVisibly {
		// The bytes past ASCII are the writer's to render, because what
		// they are depends on the locale and this table has none: under a
		// UTF-8 locale `€` is a character and is written as itself, where
		// the rendering below cuts it into a lead byte, `\M-^B` and a
		// trail byte. See Runner.visibleDiagnosticLines (#6786).
		return escapeASCIIControls(text)
	}
	return escapeControlBytes(text)
}

// escapeASCIIControls is escapeControlBytes for the control characters below
// 0x80 alone, which are the same characters in every locale. A newline among
// them is written `\n` here rather than left to the writer, because the
// writer renders a message a line at a time.
func escapeASCIIControls(text string) string {
	if isPrintableASCII(text) || !strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if c := text[i]; c >= 0x80 {
			b.WriteByte(c)
			continue
		}
		b.WriteString(escapeControlByte(text[i]))
	}
	return b.String()
}

// escapeControlBytes renders a control character the way the dialect that
// quotes a script's own text back at it does. See
// [Diagnostics.NearTextEscapesControlCharacters] for the seven measured rows.
//
// A byte loop and not a rune one: the bytes it changes are the ones a UTF-8
// decoder would refuse or pass through unchanged, and the bytes it leaves
// alone — 0xa0 and above — are exactly the ones a multibyte character is made
// of. So text that holds no control character comes back as itself.
func escapeControlBytes(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= 0x80 && c < 0xa0 {
			b.WriteString(`\M-`)
			b.WriteString(escapeControlByte(c - 0x80))
			continue
		}
		b.WriteString(escapeControlByte(c))
	}
	return b.String()
}

// escapeControlByte is that rendering for one byte of the low half, and the
// byte itself for everything the dialect writes through.
func escapeControlByte(c byte) string {
	switch c {
	case '\t':
		return `\t`
	case '\n':
		return `\n`
	case 0x7f:
		return "^?"
	}
	if c < 0x20 {
		return "^" + string([]byte{c + 0x40})
	}
	// The byte as it stands, and as a *byte*: `string(c)` on a byte over
	// 0x7f encodes it as UTF-8, so a quoted `\377` came back as two bytes
	// and the diagnostic no longer held the script's own text.
	return string([]byte{c})
}

// ParseFailure words a parse error the way this dialect words it.
//
// It lives here rather than in the front end because the front end is not the
// only one reporting parse failures: `eval` and `.` parse borrowed text and
// have to say the same thing about the same failure. The kind is what
// decides, never the message text — dash says "Bad substitution" for anything
// wrong inside `${ }` and "Syntax error: …" for everything else, and matching
// on our own phrasing to tell those apart would break the first time the
// phrasing changed.
func (d *Diagnostics) ParseFailure(err error) string {
	var se *syntax.Error
	if !errors.As(err, &se) {
		return Wording(d.SyntaxError, "%[1]s", parseMessage(err), 0)
	}
	if out, ok := d.conditionExpected(se); ok {
		// Ahead of the kinds, because this dialect's sentence is the same
		// one wherever inside the condition the reading stopped: a word
		// where the `]]` belonged, a binary operator with nothing after it,
		// and a group that never closed all reach it. See ConditionExpected.
		return out
	}
	switch se.Kind {
	case syntax.ErrBadSubstitution:
		// Two verbs for the dialect that words this as a syntax error rather
		// than as a substitution that was bad: %[1]s the operator it could
		// not read, %[2]d the line.
		token := se.Token
		if d.FlagGroupNamesTheWordTail && se.FlagGroupWordTail != "" {
			// And in that dialect a refused flag group names the rest of
			// the word instead of the `(` — see FlagGroupNamesTheWordTail.
			token = se.FlagGroupWordTail
		}
		if d.NestedNameIsBlamedOnTheBang && se.NestedInTheNamePosition {
			// And an expansion standing where the name belonged is blamed
			// on a character the input never held — see
			// NestedNameIsBlamedOnTheBang.
			token = "!"
		}
		return Wording(d.BadSubstitution, se.Msg, token, se.Pos.Line)
	case syntax.ErrArithOperand, syntax.ErrArithOperandEnd, syntax.ErrArithOperator,
		syntax.ErrArithBadOperator, syntax.ErrArithCharacterMissing,
		syntax.ErrArithIllegalByte, syntax.ErrArithBadOutputFormat,
		syntax.ErrArithBadBaseSyntax, syntax.ErrArithMissingCloseParen,
		syntax.ErrArithConditionalThen,
		syntax.ErrArithConditionalColon, syntax.ErrArithConditionalElse,
		syntax.ErrArithColonWithoutQuestion, syntax.ErrArithAssignToNonPlace,
		syntax.ErrArithUnmatchedCloseParen:
		return d.arithParseFailure(se, se.Expr)
	case syntax.ErrForName:
		return Wording(d.ForName, "expected a name after `for`", se.Token, se.Pos.Line)
	case syntax.ErrEmptyAssignSubscript:
		return Wording(d.EmptyAssignSubscript, se.Msg, se.Token, se.Pos.Line)
	case syntax.ErrHeredocOutsideSubstitution:
		return Wording(d.HeredocOutsideSubstitution, se.Msg, se.Token, se.Pos.Line)
	case syntax.ErrHeredocCount:
		return Wording(d.HeredocCountExceeded, se.Msg)
	case syntax.ErrForArithHeader:
		form := d.ForArithHeader
		if se.LastToken == "" && d.ForArithHeaderNoPart != "" {
			form = d.ForArithHeaderNoPart
		}
		return Wording(form, se.Msg, se.LastToken, se.Token, se.Pos.Line)
	case syntax.ErrForArithSeparator:
		return Wording(d.ForArithSeparator, se.Msg, se.LastToken, se.Token, se.Pos.Line)
	case syntax.ErrCondOperand:
		// The token, the way this dialect names any token the grammar did not
		// want. A dialect with a sentence about the *operator* writes it as a
		// preamble in front of this one rather than in place of it — see
		// condPreamble, which is where Diagnostics.CondOperand is rendered.
		return d.unexpectedToken(se)
	case syntax.ErrUnexpected:
		return d.unexpectedToken(se)
	case syntax.ErrUnmatched:
		if body, closer, ok := d.substitutionBodyReplacesTheQuote(se); ok {
			// One message and it is the body's — see
			// UnterminatedSubstitutionIsItsBodysRefusal.
			return d.ParseFailure(body) + Wording(d.SubstitutionBodyExpecting, "", closer)
		}
		form := d.UnmatchedQuote
		switch se.Token {
		case "`":
			if d.UnmatchedBackquote != "" {
				form = d.UnmatchedBackquote
			}
		case "$(":
			form = d.UnmatchedCmdSubst
		case "<(", ">(", "=(":
			// All three spellings of the construct, and the third is here
			// because leaving it out is silent: an opener with no case of
			// its own falls through to UnmatchedQuote, so `cat =(echo hi`
			// reported `unmatched =(` — a sentence about a quote, for a
			// script with no quote in it — where the other two spellings
			// give the dialect's own `parse error near \`=(echo hi'`. Found
			// by comparing the three against zsh 5.9.2 rather than by a
			// test, which is why there is now a test.
			form = d.UnmatchedProcSubst
			if form == "" {
				form = d.UnmatchedCmdSubst
			}
		case "{":
			// A `{ … }` run written immediately after `$$` that never
			// closed — see [syntax.Dialect.PidBraceGroupIsText]. One dialect
			// has the construct and no other can reach this, and that one
			// answers it with the sentence it answers an unclosed `${` with:
			// measured 2026-09-15, `echo ${a` and `echo $${a` over the same
			// two-line script both give `closing brace expected` at line 3,
			// the end of the input. So the fallback is that wording rather
			// than a field of its own with one shell's value in it.
			form = d.UnmatchedBraceSubst
		case "${":
			form = d.UnmatchedBraceSubst
			if se.BraceNameStop != "" && d.UnmatchedBraceSubstAtStop != "" {
				form = d.UnmatchedBraceSubstAtStop
			}
		case "((":
			if d.UnmatchedArithCommand != "" {
				form = d.UnmatchedArithCommand
			}
		case "$((", "$[":
			// Assigned whatever the dialect says, empty included, because
			// empty here must *not* leave form as UnmatchedQuote — a shell
			// would then say something about a quote where the script wrote
			// none. What an empty format falls back to is Wording's job and
			// it is se.Msg, the substrate's own sentence, which is what this
			// opener wants. Restating that fallback here was dead code:
			// removing it was behaviorally identical under mutation, which
			// is how it was found.
			form = d.UnmatchedArithSubst
		}
		return Wording(form, se.Msg,
			se.Token, se.Expected, d.nearText(se.LastToken), se.Pos.Line, se.EofLine,
			se.BraceNameStop)
	case syntax.ErrUnterminated:
		form := d.Unterminated
		if se.Construct == "" && d.UnterminatedNoConstruct != "" {
			form = d.UnterminatedNoConstruct
		}
		if se.ExpectedIsAClass && d.UnterminatedExpectingAClass != "" {
			form = d.UnterminatedExpectingAClass
		}
		line := se.Pos.Line
		if se.Construct == "" && se.CommentRanOut {
			// The comment took the newline the input never had, for the
			// refusal worded as the end of the input; a construct left
			// open is still named at the line the input ran out on. See
			// syntax.Dialect.CommentRunningOutCountsANewline.
			line++
		}
		return Wording(form, "syntax error: unterminated %[1]s",
			se.Construct, se.ConstructLine, se.Innermost, se.Expected,
			escapeToken(se.LastToken), line)
	}
	return Wording(d.SyntaxError, "%[1]s", se.Msg, se.Pos.Line)
}

// conditionExpected is the sentence one dialect gives a `[[ ]]` it could not
// read, and whether this is one.
//
// The rule is measured and lives here rather than in the parser, because both
// halves of it are that shell's: every other column names the token it
// stopped on, and the parser records only what the group held. See
// Diagnostics.ConditionExpected for the table.
func (d *Diagnostics) conditionExpected(se *syntax.Error) (string, bool) {
	if d.ConditionExpected == "" || len(se.CondWords) < 2 {
		return "", false
	}
	words := se.CondWords
	form, subject := d.ConditionExpected, words[0]
	switch {
	case len(words) == 2, isOneLetterConditionWord(words[1]):
		if form = d.ConditionExpectedPrefixed; form == "" {
			form = d.ConditionExpected
		}
	case len(words) == 3:
		subject = words[1]
	}
	return Wording(form, "condition expected: %[1]s", subject), true
}

// isOneLetterConditionWord reports whether a word is the shape of a
// single-letter conditional test — a `-` with at most one character after it.
//
// The *shape* and not a table of operators, which is what the measurement
// says: `[[ p -Q q ]]` draws the same sentence as `[[ p -n q ]]` although
// `-Q` is no condition that shell has, and `[[ p -- q ]]` and `[[ p - q ]]`
// do too. A longer `-word` is looked up by name instead, and an unknown one
// is `unknown condition: -zz` rather than anything this function is about.
func isOneLetterConditionWord(s string) bool {
	return strings.HasPrefix(s, "-") && len(s) <= 2
}

// Remark renders something the parser had to say about input it accepted
// anyway, or empty for a dialect that says nothing about it.
//
// Empty is the common answer: of the four, only one remarks on anything at
// parse time and only about one thing. Silence is expressed by having no
// wording rather than by the front end knowing which shells are quiet.
func (d *Diagnostics) Remark(r syntax.Remark) string {
	switch r.Kind {
	case syntax.RemarkHeredocAtEOF:
		if d.HereDocumentAtEOF == "" {
			return ""
		}
		return Wording(d.HereDocumentAtEOF, "", r.At.Line, r.Token)
	case syntax.RemarkHeredocCarriedOut:
		if d.HeredocCarriedOutOfSubstitution == "" {
			return ""
		}
		// The noun agrees with the number, and the number is the only thing
		// that decides it — so the suffix is computed here rather than
		// carried as a second wording nobody could keep in step with the
		// first.
		suffix := "s"
		if r.Count == 1 {
			suffix = ""
		}
		return Wording(d.HeredocCarriedOutOfSubstitution, "", r.Count, suffix)
	case syntax.RemarkBackquoteSubstitution:
		return Wording(d.BackquoteObsolete, "", r.Pos.Line)
	case syntax.RemarkOperatorsNotSeparated:
		return Wording(d.OperatorsNotSeparated, "", r.Pos.Line, r.Token, r.Next)
	case syntax.RemarkFunctionNameIsAnAlias:
		return Wording(d.FunctionNameIsAnAlias, "", r.Pos.Line, r.Token)
	}
	return ""
}

// RemarkOnlyWhenNotRunning reports whether this remark is one the shell keeps
// to itself once it is going to execute the program.
//
// A property of the *remark* rather than of a dialect, which is what the
// measurement says: the one shell that remarks on a backquote writes it under
// `-n` and never otherwise, on the same file, and no shell in the panel has a
// second answer to compare. The same shell answers the same way about two
// operators run together, which is what makes `-n` a **lint mode with rules**
// there rather than a parse check that happens to warn — so this is a set and
// not a special case. A here-document that ran to the end of the input is the
// other way and is said either way, which is why this is a question at all
// and not a rule about remarks.
func RemarkOnlyWhenNotRunning(k syntax.RemarkKind) bool {
	return k == syntax.RemarkBackquoteSubstitution ||
		k == syntax.RemarkOperatorsNotSeparated
}

// ForScript returns the diagnostics a script read from a file should use.
//
// A shell reports the *script's* name rather than its own once it is running
// one, and ksh93 also changes how it names the line. Both are properties of
// the invocation rather than of the dialect, which is why this returns a
// new table instead of being another field somebody has to remember to set.
// The table handed in is not written; see Clone.
func (d *Diagnostics) ForScript() *Diagnostics {
	n := d.Clone()
	if n.ScriptLocation != LocationNone {
		n.Location = n.ScriptLocation
	}
	if n.ScriptBuiltinLocation != LocationNone {
		n.BuiltinLocation = n.ScriptBuiltinLocation
	}
	return n
}

// ForStdin returns the diagnostics a script arriving on standard input
// should use.
//
// There is no $0 to name on that route, and two of the four change shape
// rather than substituting a name: zsh trims its prefixes and ksh93 brackets
// the line. A property of the invocation, like ForScript.
func (d *Diagnostics) ForStdin() *Diagnostics {
	n := d.Clone()
	n.keepBodyLocation()
	n.locatedForStdin = true
	if n.StdinLocation != LocationNone {
		n.Location = n.StdinLocation
	}
	if n.StdinBuiltinLocation != LocationNone {
		n.BuiltinLocation = n.StdinBuiltinLocation
	}
	return n
}

// LocateCommandStringAsAPrompt moves Location and BuiltinLocation to the
// prompt's, for an interactive shell's `-c` string — see
// InteractiveCommandStringIsLocatedAsAPrompt — and keeps what they were, which
// one refusal still writes (#6279).
func (d *Diagnostics) LocateCommandStringAsAPrompt() {
	d.writtenLocation, d.writtenBuiltinLocation, d.writtenLocationKept = d.Location, d.BuiltinLocation, true
	if d.PromptLocation != LocationNone {
		d.Location = d.PromptLocation
	}
	if d.PromptBuiltinLocation != LocationNone {
		d.BuiltinLocation = d.PromptBuiltinLocation
	}
}

// LocateScriptAsAPrompt moves Location and BuiltinLocation from a script
// file's to the prompt's, for an interactive shell's script — see
// InteractiveScriptIsLocatedAsAPrompt. general is the vector before
// ForScript, whose answers the prompt's fall back to where it names none.
func (d *Diagnostics) LocateScriptAsAPrompt(general *Diagnostics) {
	d.writtenLocation, d.writtenBuiltinLocation, d.writtenLocationKept = d.Location, d.BuiltinLocation, true
	d.Location, d.BuiltinLocation = general.Location, general.BuiltinLocation
	if d.PromptLocation != LocationNone {
		d.Location = d.PromptLocation
	}
	if d.PromptBuiltinLocation != LocationNone {
		d.BuiltinLocation = d.PromptBuiltinLocation
	}
}

// keepBodyLocation remembers the two styles a route is about to replace, for
// the one place the route does not reach: a diagnostic located by the function
// rule. Measured 2026-10-02 on zsh 5.9.2, the dialect that has the rule, with
// `g() {` ⏎ `cd /nonexistent` ⏎ `: ${zz:?unset1}` ⏎ `}` then `g` and a
// `cd /nonexistent2` at the top, on standard input and at a prompt alike:
//
//	g:cd:1: no such file or directory: /nonexistent   inside the body, the
//	g:2: zz: unset1                                   function and its line
//	cd: no such file or directory: /nonexistent2      and at the top, the
//	                                                  route's shape
//
// where both lines inside the body came out in the route's shape too —
// `cd: …` and `g: zz: unset1` — which is the front of D04parameter.ztst
// (#5151). A body written on one line still names no line, as in a script:
// `h() { cd /x; }; h` is `h:cd: …`.
//
// Held rather than re-derived, because the route's own field is already
// written over by the time a diagnostic is located. Nothing stacks two
// routes: with a guard that kept the first call's answer taken out, `-fis`
// over the same body still wrote `g:cd:1:`, so the guard was removed rather
// than left untested.
func (d *Diagnostics) keepBodyLocation() {
	d.bodyLocation, d.bodyBuiltinLocation, d.bodyLocationKept = d.Location, d.BuiltinLocation, true
}

// ForPrompt returns the diagnostics a line typed at a prompt should use.
//
// The third route, beside ForScript and ForStdin, and it is a route in exactly
// the same sense: what changes is where the input came from and not which
// shell is reading it. The prompt had no answer of its own, so it borrowed the
// general one and wrote a line number no shell in the panel writes there
// (#1892).
//
// Two things change, and the second is why this is not only a location. Every
// dialect but dash writes no line for a one-line input at a prompt, which
// PromptLocation says — six of the seven columns, re-measured 2026-09-20, and
// ksh93 names one past an input's first line (#6581) — and the one that
// writes the line inside its own sentence needs the sentence replaced, which
// the Prompt wordings say.
func (d *Diagnostics) ForPrompt() *Diagnostics {
	n := d.Clone()
	n.keepBodyLocation()
	if n.PromptLocation != LocationNone {
		n.Location = n.PromptLocation
	}
	if n.PromptBuiltinLocation != LocationNone {
		n.BuiltinLocation = n.PromptBuiltinLocation
	}
	for _, w := range []struct {
		at     *string
		prompt string
	}{
		{&n.SyntaxUnexpected, n.PromptSyntaxUnexpected},
		{&n.Unterminated, n.PromptUnterminated},
		{&n.UnterminatedNoConstruct, n.PromptUnterminatedNoConstruct},
		{&n.UnmatchedQuote, n.PromptUnmatchedQuote},
		{&n.UnmatchedCmdSubst, n.PromptUnmatchedCmdSubst},
		{&n.UnmatchedArithSubst, n.PromptUnmatchedArithSubst},
		{&n.UnmatchedArithCommand, n.PromptUnmatchedArithCommand},
		{&n.UnmatchedBraceSubst, n.PromptUnmatchedBraceSubst},
		{&n.UnmatchedBraceSubstAtStop, n.PromptUnmatchedBraceSubstAtStop},
		{&n.UnmatchedProcSubst, n.PromptUnmatchedProcSubst},
		{&n.BadSubstitution, n.PromptBadSubstitution},
		{&n.SyntaxError, n.PromptSyntaxError},
		{&n.ForArithHeader, n.PromptForArithHeader},
		{&n.HeredocOutsideSubstitution, n.PromptHeredocOutsideSubstitution},
		{&n.EmptyAssignSubscript, n.PromptEmptyAssignSubscript},
	} {
		if w.prompt != "" {
			*w.at = w.prompt
		}
	}
	return n
}

// ScriptDiagnostic is what a shell prints when the script it was asked to run
// could not be read at all — the whole line, with the trailing newline on it.
//
// It is rendered here rather than in the front end for the reason every other
// wording is: which words a shell uses, and whether it writes a line it has
// not reached, are the dialect's answers. The front end owns only the fact
// that there was a script operand and that opening it failed.
//
// shell is what the shell calls itself — its own name, never the script's,
// which is measured: nothing has been read, so there is no `$0` yet.
func (d *Diagnostics) ScriptDiagnostic(shell, path string, err error) string {
	if errors.Is(err, ErrBinaryScript) && d.ScriptBinaryContent != "" {
		// Nothing failed to open here, so there is no reason verb to fill:
		// the file was read and declined. See Diagnostics.ScriptBinaryContent.
		return d.invocationPrefix(shell) +
			Wording(d.ScriptBinaryContent, "%[1]s: %[2]s", path, ErrBinaryScript.Error()) + "\n"
	}
	format := d.ScriptNotFound
	if !errors.Is(err, fs.ErrNotExist) && d.ScriptNotReadable != "" {
		format = d.ScriptNotReadable
	}
	why := d.openReason(err, false)
	if d.ScriptReasonIsTheSystems {
		why = reason(err)
	}
	msg := Wording(format, "%[1]s: %[2]s", path, why)
	return d.invocationPrefix(shell) + msg + "\n"
}

// MissingOptionArgument is the sentence a shell writes about an option word
// at an invocation that takes an argument and was given none — the sentence
// alone, with no name in front of it and no newline on it, because the caller
// puts the shell's name there the way it does for every other usage refusal.
//
// Rendered here for the reason ScriptDiagnostic is: the words are the
// dialect's and the front end owns only the fact that the word ran out of
// vector. See Diagnostics.InvocationMissingOptionArgument.
func (d *Diagnostics) MissingOptionArgument(spelling string) string {
	return Wording(d.InvocationMissingOptionArgument, "%[1]s requires an argument", spelling)
}

// MissingOptionArgumentStatus is the status MissingOptionArgument's refusal
// exits with. See Diagnostics.InvocationMissingOptionArgumentStatus.
func (d *Diagnostics) MissingOptionArgumentStatus() int {
	return orDefault(d.InvocationMissingOptionArgumentStatus, 2)
}

// ScriptOperandNamesItself answers whether a script operand that would not run
// is reported under its own name rather than the shell's — see
// Diagnostics.ScriptOperandNamedByItselfOnceOpened, which is the whole of the
// measurement.
//
// err is why the operand failed, and the question it is asked is whether the
// shell ever got the file open: a path that is not there and one it may not
// read both fail at the open, and everything else — a directory, most
// sharply — fails at what came out of one.
func (d *Diagnostics) ScriptOperandNamesItself(err error) bool {
	if !d.ScriptOperandNamedByItselfOnceOpened {
		return false
	}
	return !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission)
}

// InvocationOptionDiagnostic is the whole of what a shell writes about an
// option word its front end could not place — the sentence and, where the
// dialect writes one, its usage block under it — with the trailing newline
// on it, and empty where the dialect names no wording.
//
// Rendered here for the reason ScriptDiagnostic is: which words a shell uses,
// whether it writes a line it has not reached, and whether a usage block
// follows are all the dialect's answers. The front end owns only the fact
// that it met a word it could not place — and it meets it before a Runner
// exists, which is why this is a method on the vector rather than on the
// runner that speaks for every other refused option.
//
// The block is the same one a refused option letter gets, drawn through the
// same helper, because it is the same block: measured, `bash -q` and `bash
// --badopt` print sentences of their own and the identical twenty-two lines
// under both.
//
// shell is what the shell calls itself, never the word it was invoked by:
// nothing has been read, so there is no `$0` yet. See ScriptDiagnostic.
func (d *Diagnostics) InvocationOptionDiagnostic(shell, word string) string {
	if d.InvocationBadLongOption == "" {
		return ""
	}
	msg := Wording(d.InvocationBadLongOption, "%[1]s: invalid option",
		word, strings.TrimPrefix(word, "--"))
	line := d.invocationPrefix(shell) + msg + "\n"
	if u := d.invocationUsageBlock(shell, true); u != "" {
		line += u + "\n"
	}
	return line
}

// InvocationHelpBlock is the usage block a shell writes when its invocation
// asks it to describe itself, which is the *same* block a refused option gets
// — measured, and the reason this hands the caller the block rather than
// letting Semantics.HelpOption carry a second copy of it.
//
// The version line above it and the trailer under it are the dialect's, on
// that value; this is the middle. Empty where the dialect writes no block.
func (d *Diagnostics) InvocationHelpBlock(shell string) string {
	return d.invocationUsageBlock(shell, true)
}

// invocationUsageBlock is the shell's own usage block under a refused option
// at an invocation, rendered with the two verbs it reads: the name the shell
// was invoked by, then that name's last path element.
//
// long picks the second block where a dialect writes one for the `--name`
// spelling — see InvocationLongOptionUsage. One helper rather than two
// renderings, because the two callers are the same refusal reached by two
// routes: the runner's, for a word that got as far as the option table, and
// InvocationOptionDiagnostic's, for one the front end stopped.
func (d *Diagnostics) invocationUsageBlock(shell string, long bool) string {
	u := d.InvocationUsage
	if long && d.InvocationLongOptionUsage != "" {
		u = d.InvocationLongOptionUsage
	}
	if u == "" {
		return ""
	}
	return Wording(u, u, shell, filepath.Base(shell))
}

// JobControlDiagnostic is the whole line an interactive shell writes because
// it wanted the monitor and had no terminal — with the trailing newline on it,
// and empty for the dialects that say nothing.
//
// Rendered here for the reason ScriptDiagnostic is: which words a shell uses,
// and whether it writes a line it has not reached, are the dialect's answers.
// The caller owns only the fact that there was no terminal.
//
// shell is what the shell calls itself, which on the script route is the
// script — measured, dash names the script here and names itself everywhere
// else, which is the same rule its other invocation diagnostics follow.
func (d *Diagnostics) JobControlDiagnostic(shell string) string {
	if d.NoJobControlAtStartup == "" {
		return ""
	}
	if d.NoJobControlAtStartupIsLocated {
		// The route's own location, at the line nothing has reached yet. See
		// the field.
		return d.prefix(shell, "", false, 0) + d.NoJobControlAtStartup + "\n"
	}
	return d.invocationPrefix(shell) + d.NoJobControlAtStartup + "\n"
}

// TerminalProcessGroupDiagnostic is the line above that one, in the single
// dialect that writes it, and empty in the rest — see
// CannotSetTerminalProcessGroup.
//
// Separate from JobControlDiagnostic rather than folded into it because the
// two are not one sentence: one column writes both, one writes the second
// alone, and two write neither, so a dialect has to be able to answer them
// apart.
func (d *Diagnostics) TerminalProcessGroupDiagnostic(shell string, pgid int) string {
	if d.CannotSetTerminalProcessGroup == "" {
		return ""
	}
	msg := Wording(d.CannotSetTerminalProcessGroup,
		"cannot set terminal process group (%[1]d)", pgid)
	return d.invocationPrefix(shell) + msg + "\n"
}

// ScriptStatus is what a shell exits with when the script operand would not
// open.
//
// Two numbers rather than one, and the pair is the point: bash and ksh93
// answer 127 for a path that is not there and 126 for one that is there and
// will not open — a missing command's number against an unrunnable one's.
// zsh gives 127 to both and dash 2 to both, which they say by setting the two
// fields to one value rather than by this asking a different question of them.
func (d *Diagnostics) ScriptStatus(err error) int {
	if errors.Is(err, fs.ErrNotExist) {
		if d.ScriptNotFoundStatus != 0 {
			return d.ScriptNotFoundStatus
		}
		return 127
	}
	if d.ScriptNotReadableStatus != 0 {
		return d.ScriptNotReadableStatus
	}
	return 126
}

// invocationPrefix is the start of a diagnostic about the invocation, where
// there is no line to name because nothing has been read.
//
// Three of the four print their name alone; the one that counts lines with a
// bare number writes the nought it has not left yet, which is what its own
// location style already spells.
func (d *Diagnostics) invocationPrefix(shell string) string {
	if shell == "" && !d.NamedByAnEmptyWord {
		shell = "sh"
	}
	if d.InvocationNamesTheUnreadLine {
		return d.prefix(shell, "", false, 0)
	}
	return shell + ": "
}

// Report renders a complete diagnostic for a shell called name at line.
//
// Exported because the first thing a shell reports is usually a syntax error,
// and that happens before a Runner exists — whoever parsed the script has to
// render it with the same answers the Runner would have used.
func (d *Diagnostics) Report(name string, line int, msg string) string {
	return d.prefix(name, "", false, line) + msg
}

// ReportFrom is Report for a parse failure, which one dialect prefixes with
// where the script came from as well as with the shell's name.
//
// input is the front end's label for it — "-c", and empty for a script file or
// for standard input, both of which that dialect leaves unnamed.
func (d *Diagnostics) ReportFrom(name, input string, line int, msg string) string {
	if input != "" && d.NamesTheInputInLocation {
		name += ": " + input
	}
	return d.prefix(name, "", false, line) + msg
}

// ParseDiagnostic is everything a shell prints for a failed parse: the located
// message, and after it the echoed source line for the dialect that adds one.
//
// It is one call rather than a location and a message the caller joins,
// because the three decisions are not independent — the wording, whether the
// origin is named, and whether the line is echoed all turn on the same error —
// and they belong together here for the same reason the wording does: `eval`
// and `.` report the same failures and must say the same thing.
//
// name is the shell or the script; input is what the front end calls the
// origin, "-c" or empty; src is the whole script, for the echo.
func (d *Diagnostics) ParseDiagnostic(name, input string, err error, src string) string {
	return d.ParseDiagnosticAfter(name, input, err, src, 0)
}

// ParseDiagnosticAfter is ParseDiagnostic for a failure met part-way through
// a program, where reached is the line of the last command that program ran
// — nought where nothing has. Only the dialect that locates the failure there
// reads it; see Diagnostics.ParseFailureIsLocatedWhereTheProgramGotTo.
func (d *Diagnostics) ParseDiagnosticAfter(name, input string, err error, src string, reached int) string {
	// The table is moved below and is the caller's, so the first move takes
	// a copy; none of the three is on a path that runs often.
	own := false
	locate := func(style LocationStyle) {
		if !own {
			d, own = d.Clone(), true
		}
		d.Location = style
	}
	_, runtime := d.runtimeRefusal(err)
	at := 0
	if d.ParseFailureNamesItsOwnLine && !runtime && d.ParseFailureIsLocatedWhereTheProgramGotTo && reached > 1 {
		// The wording says where the reading gave out, and the location
		// says where the program had got to. Kept on whichever style the
		// dialect locates with; both of its spellings agree past line 1.
		at = reached
	} else if d.ParseFailureNamesItsOwnLine && !runtime {
		// The wording says where it was, so the location says only who.
		//
		// Only for a failure this dialect words as a parse failure. A
		// refusal it words as a *command's* — `for` with a bad name — has no
		// line in its sentence, so clearing the location left it with no
		// line at all: `<script>: 1x: invalid variable name` where the real
		// shell says `<script>: line 1: 1x: invalid variable name`. The flag
		// was read before anything asked which kind this was (#1076).
		locate(LocationNone)
	}
	if d.locatesByNameAlone(err) {
		// One failure this dialect locates by name alone. Not LocationNone,
		// which is a different answer with the same rendering here and would
		// take the shell's name away from a dialect that prints one.
		locate(LocationNameOnly)
	}
	line := d.ParseFailureLine(err)
	if line == 0 {
		// A failure that does not say where it was. Only the first line can
		// be pointed at honestly, and saying "line 0" would be worse.
		line = 1
	}
	if runtime {
		// Not a parse failure as far as this dialect is concerned, so it gets
		// the plain location and no echo.
		return d.Report(name, line, d.ParseFailure(err)+"\n")
	}
	out := d.condPreamble(name, input, err)
	if first, quoteAt, ok := d.bodyRefusalWrittenFirst(name, input, err); ok {
		// The program between the delimiters never got to say what was wrong
		// with it, and one dialect says it first. See
		// UnterminatedSubstitutionWritesItsBodysRefusal.
		out += first
		switch {
		case quoteAt > 0:
			// The quote follows it, for the one refusal that carries a
			// numbering of its own. Everything else leaves the quote where
			// the construct put it.
			line = quoteAt
		case quoteAt < 0:
			// And where that numbering came to nought the refusal has no
			// line, so neither has the quote: `v=$(echo hi; ()` with no
			// newline after it is `s.sh: parse error near `()'` and then
			// `s.sh: parse error near `v=$(echo hi; ()'` on zsh 5.9.2,
			// measured 2026-09-21.
			locate(LocationNameOnly)
		}
	}
	located := line
	if at > 0 {
		located = at
	}
	out += d.ReportFrom(name, input, located, d.ParseFailure(err)+"\n")
	return out + d.echoLine(name, input, line, err, src)
}

// bodyRefusalWrittenFirst is the message a construct's own contents raised,
// rendered and located, for the dialect that writes it in front of the
// complaint that the construct never closed — and the line the complaint
// under it then stands on: nought to leave that where it was, and -1 to
// write it with no line at all.
//
// ok is false where the dialect writes no such message, where the construct
// holds no program, or where the contents read to the end of the input
// without complaining.
//
// **The second message moves only for a refusal that carries a numbering of
// its own**, which is measured rather than tidy. The construct's own line —
// the one after the input's last — is already what that dialect writes for
// the quote, over a one-line file and over a body whose refusal is a token
// on the second line alike. Measured 2026-09-21 on zsh 5.9.2:
// `v=$(x; if t; then)` ⏎ `q` is `s.sh:2: parse error near `q'` and then the
// quote at `s.sh:3:`, so the two are *not* one line. A function body that
// never came is the exception, and it is the exception because it is counted
// from its parentheses rather than placed in the file: `v=$(echo hi; ()` is
// `s.sh:1:` twice over. See MissingFuncBodyCountsFromItsParens.
func (d *Diagnostics) bodyRefusalWrittenFirst(name, input string, err error) (string, int, bool) {
	body, at, quoteAt, ok := d.bodyRefusalToWriteFirst(err)
	if !ok {
		return "", 0, false
	}
	if at < 0 {
		named := d
		named.Location = LocationNameOnly
		return named.ReportFrom(name, input, 1, named.ParseFailure(body)+"\n"), -1, true
	}
	return d.ReportFrom(name, input, at, d.ParseFailure(body)+"\n"), quoteAt, true
}

// bodyRefusalToWriteFirst is the decision bodyRefusalWrittenFirst renders:
// which refusal goes in front, the line to write it at — -1 for the one that
// is written with no line — and where the complaint under it then stands.
//
// Split out because a parse failure is located in two places and borrowed
// text goes to the other one: `eval` and `.` render through
// [Diagnostics.SourceReport], which names the text as well as the shell, so
// they cannot share the rendering here and must share the decision. They did
// not, and the first message was simply missing from both of them — measured
// 2026-09-27, `eval 'echo b; v=$(for); echo a'` on zsh 5.9.2 writes
// “(eval):1: parse error near `)' “ and then the substitution, where this
// wrote the substitution alone.
func (d *Diagnostics) bodyRefusalToWriteFirst(err error) (body *syntax.Error, at, quoteAt int, ok bool) {
	var se *syntax.Error
	if !d.UnterminatedSubstitutionWritesItsBodysRefusal || !errors.As(err, &se) {
		return nil, 0, 0, false
	}
	body = se.BodyRefusal
	if body == nil {
		return nil, 0, 0, false
	}
	counted, isFuncBody := d.missingFuncBodyLine(body)
	at = d.ParseFailureLine(body)
	if isFuncBody && counted == 0 {
		// The refusal says where it was by not saying, and so does the quote
		// under it: -1 is how that is told apart from "leave the quote where
		// it was". The closed-substitution route answers the second message
		// differently and keeps a line there — see
		// Runner.substFailureLocatedByNameAlone — which is measured rather
		// than an inconsistency: `v=$(echo hi; foo())` is `s.sh:1:` for the
		// quote and `v=$(echo hi; foo()` is bare.
		return body, -1, -1, true
	}
	if at == 0 {
		at = 1
	}
	if isFuncBody {
		quoteAt = at
	}
	return body, at, quoteAt, true
}

// substitutionBodyReplacesTheQuote is the body refusal that stands in for an
// unmatched-substitution sentence, and the closer to name after it.
//
// See UnterminatedSubstitutionIsItsBodysRefusal, which holds the measurement.
// Two readers — the message and the line — because the dialect moves both.
func (d *Diagnostics) substitutionBodyReplacesTheQuote(err error) (*syntax.Error, string, bool) {
	var se *syntax.Error
	if !d.UnterminatedSubstitutionIsItsBodysRefusal || !errors.As(err, &se) {
		return nil, "", false
	}
	if se.Kind != syntax.ErrUnmatched || se.BodyRefusal == nil {
		return nil, "", false
	}
	var closer string
	switch {
	case se.Token == "${" || se.HoldsProgram && se.Token == "{":
		closer = "}"
	case se.Token == "$(" || se.Token == "<(" || se.Token == ">(" || se.Token == "=(":
		closer = ")"
	default:
		return nil, "", false
	}
	body := se.BodyRefusal
	if body.Kind != syntax.ErrUnexpected || body.Token == closer {
		// The two shapes the clause is never written for, and they are the
		// closed case's own: the closer itself is what the shell was looking
		// for, and anything that is not a refused token is not this sentence.
		return nil, "", false
	}
	return body, closer, true
}

// locatesByNameAlone reports whether this dialect writes err with the shell's
// name and no line at all.
//
// One reader for the two routes a parse failure reaches a user by, because a
// substitution's body is refused when the word is *expanded* and so never
// passes through [Diagnostics.ParseDiagnostic]. Measured 2026-09-21 on zsh
// 5.9.2 from a script file, `env -i PATH=/usr/bin:/bin LC_ALL=C zsh -f s.sh`
// with standard input on the null device, line 1 of which is
// `v=$(echo hi; foo())`:
//
//	s.sh: parse error near `)'
//	s.sh:1: parse error near `v=$(echo hi; foo())'
//
// The same two lines wherever in the file the substitution stands — measured
// with one and with two lines above it — which is what says the second
// message is not counting from the failure either. See
// Runner.substFailureLocatedByNameAlone.
func (d *Diagnostics) locatesByNameAlone(err error) bool {
	n, counted := d.missingFuncBodyLine(err)
	return counted && n == 0
}

// missingFuncBodyLine is the line this dialect writes for a function body
// that never came, and whether it numbers one that way at all.
//
// Nought with counted true is the failure it locates by the shell's name
// alone — the parentheses and the refusal on one line — which is what
// locatesByNameAlone reads. See MissingFuncBodyCountsFromItsParens.
func (d *Diagnostics) missingFuncBodyLine(err error) (int, bool) {
	var se *syntax.Error
	if !d.MissingFuncBodyCountsFromItsParens || !errors.As(err, &se) || !se.FuncBody {
		return 0, false
	}
	return se.FuncBodyLines, true
}

// condPreamble is the line one dialect writes in front of a token refused
// inside `[[ ]]`, or empty for the three that write none.
//
// It carries its own location, and that is the whole reason it is a line of
// its own rather than a longer wording: bash points it at the `[[` and points
// the line after it at the token, so a condition opened on line 1 and refused
// on line 2 names both.
func (d *Diagnostics) condPreamble(name, input string, err error) string {
	var se *syntax.Error
	if !errors.As(err, &se) || se.Construct != "[[" {
		return ""
	}
	form, verb := d.CondSyntaxPreamble, se.Token
	line := se.ConstructLine
	closerWanted := false
	switch {
	case se.Kind == syntax.ErrUnterminated:
		form, verb = d.CondUnterminatedPreamble, se.Expected
		if se.CondGroupCloserWanted && d.CondGroupCloserExpected != "" {
			// The input ran out where a group's closer was wanted, so it is
			// that closer this dialect names and not the `[[`'s. See
			// CondGroupCloserExpected.
			form, verb, closerWanted = d.CondGroupCloserExpected, "EOF", true
		} else if se.CondTermMissing && d.CondCommandPreamble != "" {
			// The input ran out where the condition was to *begin*, which
			// this dialect words as the token-in-a-conditional-command line
			// with `EOF` for a token — and at the line the input ran out on
			// rather than the `[[`'s. Measured 2026-09-15: `[[` alone under
			// `-c` is `line 2: unexpected token `EOF' in conditional
			// command`, where `[[ -n x` — a condition that *was* read — is
			// `line 1: unexpected EOF while looking for `]]' `.
			form, verb = d.CondCommandPreamble, "EOF"
			line = se.EndLine
		}
	case se.Kind == syntax.ErrCondOperand:
		// An operand a conditional operator cannot take is the same shape as
		// a token it did not want: the dialect that words it as a statement
		// about the *operator* writes that sentence **in front of** the
		// ordinary two rather than instead of them. Measured 2026-09-22 on
		// bash 5.3.20 under `-c`, three lines each:
		//
		//	[[ -n & ]]           unexpected argument `&' to conditional
		//	                     unary operator, then near `&', then the line
		//	[[ 4 > & ]]          the binary spelling of the same three
		//	[[ -n ]]             the `]]` named as the surplus argument
		//
		// Empty for the three columns that name the token once and stop,
		// which is what leaves them with the one line they have. See
		// Diagnostics.CondOperand.
		form = d.CondOperand
	case se.Kind != syntax.ErrUnexpected:
		return ""
	case se.CondTermUndecided && d.CondTermUndecidedPreamble != "":
		// A newline behind a term whose shape is not yet settled, which this
		// dialect words as a statement about the operator it was waiting for.
		// See CondTermUndecidedPreamble.
		form = d.CondTermUndecidedPreamble
	case se.CondGroupCloserWanted && d.CondGroupCloserExpected != "":
		// A token where a group's closer was wanted, which the same dialect
		// words as a statement about that closer. See
		// CondGroupCloserExpected.
		form, closerWanted = d.CondGroupCloserExpected, true
	case se.CondTermMissing:
		// A token where the condition was to begin, which this dialect words
		// differently — and for the closer itself does not word at all. See
		// CondCommandPreamble.
		form = d.CondCommandPreamble
		if se.Token == se.Expected {
			form = ""
		}
	}
	if line < 1 {
		line = 1
	}
	out := ""
	if form != "" {
		text := Wording(form, "", verb, line)
		switch {
		case se.Kind == syntax.ErrCondOperand:
			// Two verbs more than the other preambles take: the arity of the
			// operator that was waiting, and the operator itself.
			text = Wording(form, "", se.Token, se.Expected, se.LastToken, line)
		case closerWanted:
			// The closer stands in the sentence as well as the token.
			text = Wording(form, "", verb, ")", line)
		}
		out = d.ReportFrom(name, input, line, text+"\n")
	}
	if w := d.CondGroupUnclosed; w != "" {
		// One line per group still open, after the sentence about the token
		// and before the ordinary one. Measured; see CondGroupUnclosed.
		group := se.ConstructLine
		if group < 1 {
			group = 1
		}
		for range se.CondGroupsOpen {
			out += d.ReportFrom(name, input, group, Wording(w, "expected `%[1]s'", ")")+"\n")
		}
	}
	return out
}

// echoLine is the second line, or empty for none.
func (d *Diagnostics) echoLine(name, input string, line int, err error, src string) string {
	text := d.offendingLine(line, err, src)
	if text == "" {
		return ""
	}
	return d.ReportFrom(name, input, line, text)
}

// SourceEcho is the echoed second line for text a builtin borrowed — `eval`'s
// string, or a sourced file — located the way that text names itself.
//
// It sits beside SourceReport for the reason ParseFailure and ParseDiagnostic
// do: the front end and the builtins that parse borrowed text have to say the
// same thing, and the echo is as much a part of the dialect's answer as the
// wording. Without it, `eval "case abc in @(abc|xyz)) echo m;; esac"` wrote
// the complaint about the token and not the line it came from — which is the
// only context a caller gets when the text was generated somewhere it cannot
// see (#1728).
//
// at is the failure's line *within src*, so a caller that could not work that
// out must not call this: indexing the borrowed text by the caller's own line
// would quote a line from somewhere else. line is the number written in front
// of the quote, and the two are the same only where the text numbers itself
// from one.
//
// They part company in the dialects where `eval`'s text continues the caller's
// lines: the sentence above the quote names the caller's line and the quote
// has to name the same one, where passing a single number made the second
// message contradict the first. bash 5.3 writes `eval: line 6:` twice for a
// two-line `eval` on line 5 whose second line will not parse; this said `line
// 6` and then `line 2`.
func (d *Diagnostics) SourceEcho(
	naming SourceNaming,
	shell, source string,
	line, at int,
	err error,
	src string,
) string {
	text := d.offendingLine(at, err, src)
	if text == "" {
		return ""
	}
	return d.SourceReport(naming, shell, source, line, text)
}

// offendingLine is the quoted text of the echoed second line, without a
// location in front of it, or empty where there is none to write.
//
// Only a token the grammar did not want gets one: an input that simply ran out
// has no offending line to point at, and the shell that does this prints none
// for it. Nor does text nobody handed over — a prompt passes no source,
// because the line it would quote is still on the screen above the complaint,
// and splitting the empty string yields one empty line that came out as a
// bare "`'".
//
// A refused C-style `for` header is the exception on both counts, and it is an
// exception because the shell that writes it measurably treats it as one: the
// text it echoes is the *header* rather than the line, so a header written
// over four lines comes back over four lines and the sentence carries its own
// opening words. That text came from the parser rather than from the source,
// so it survives where there is no source to index — measured 2026-09-12 on a
// pseudo-terminal, where bash writes both lines for `for ((i=0))` with no line
// number in front of either (#2225).
func (d *Diagnostics) offendingLine(line int, err error, src string) string {
	var se *syntax.Error
	if !errors.As(err, &se) {
		return ""
	}
	switch se.Kind {
	case syntax.ErrForArithHeader, syntax.ErrForArithSeparator:
		// A refused `for` header is echoed as the header rather than as the
		// line it sits on, and it needs no source: the parser carried the
		// text, so `eval` and a prompt get the second line as readily as a
		// script does.
		if d.ForArithHeaderEcho == "" {
			return ""
		}
		return Wording(d.ForArithHeaderEcho, "", se.Token) + "\n"
	}
	if !d.EchoesTheOffendingLine {
		return ""
	}
	if body, _, ok := d.substitutionBodyReplacesTheQuote(se); ok {
		// The sentence above is the body's, so the line quoted under it is
		// the body's too — a construct that never closed has no offending
		// line of its own and the refused token does. Measured 2026-09-22,
		// bash 5.3.20: `$(a=( ;` and `$(esac` each write the complaint and
		// then the whole line back, where this wrote the complaint alone.
		se = body
	}
	if se.Kind != syntax.ErrUnexpected && se.Kind != syntax.ErrCondOperand {
		return ""
	}
	if se.AliasSource != "" {
		// The text an alias put there, and not the line the script wrote.
		// Measured: with `alias f='a= (x y)'`, the line `echo hi; f; echo
		// bye` is echoed back as `a= (x y)` — the borrowed text alone, with
		// nothing the script wrote around the alias word. A spliced token
		// carries the position of the word it replaced, so indexing the
		// source below would give the alias word's line instead (#2413).
		return "`" + se.AliasSource + "'\n"
	}
	if src == "" {
		return ""
	}
	lines := strings.Split(src, "\n")
	if line < 1 || line > len(lines) {
		return ""
	}
	return "`" + lines[line-1] + "'\n"
}

// prefix renders the start of a diagnostic for a shell called name at line.
// prefixWithoutLine is the location with no line in it, which one dialect
// writes when a message comes from the first line of a function.
func (d *Diagnostics) prefixWithoutLine(name, builtin string) string {
	if name == "" && !d.NamedByAnEmptyWord {
		name = "sh"
	}
	name = d.withBuiltinInLocation(name, builtin, d.Location)
	if d.Location == LocationNone {
		return ""
	}
	return name + ": "
}

// withBuiltinInLocation puts the speaking builtin's name between the shell's
// name and the line, punctuated the way this location style already
// punctuates the name it writes.
//
// Two dialects name the builtin here and neither needs an axis to say how,
// because each writes the separator its own style writes everywhere else.
// Measured on `shift -1` in a script file — zsh 5.9.2 on 2026-09-12, BusyBox
// v1.37.0 in the pinned image on 2026-09-14:
//
//	zsh          zsh:shift:1: …      LocationTightLine, a bare colon
//	BusyBox ash  /s.sh: shift: line 1: …   LocationLineWord, a colon and a space
//
// So the tight style joins every segment with a bare colon and the rest put
// a space after theirs, and `name + ":" + builtin` — which was the whole of
// this rule while zsh was the only dialect asking — wrote `/s.sh:shift: line
// 1: ` for the second (#2761).
func (d *Diagnostics) withBuiltinInLocation(name, builtin string, style LocationStyle) string {
	if builtin == "" || !d.NamesBuiltinInLocation {
		return name
	}
	if style == LocationTightLine {
		return name + ":" + builtin
	}
	return name + ": " + builtin
}

// locationNamesALineAt reports whether the ordinary location this dialect
// writes carries a line number at line.
//
// It differs from asking the style directly in one place and that place is
// the whole reason it exists: [LocationLineWordAfterFirst] and
// [LocationBracketLineAfterFirst] leave the line out on **line 1 only**, so
// the answer depends on the line as well as on the dialect. Read by the chain
// of borrowed texts, where the outermost component follows the shell's own
// name — see [Diagnostics.BorrowedTextRendersTheCallStack].
func (d *Diagnostics) locationNamesALineAt(line int) bool {
	switch d.Location {
	case LocationLineWordAfterFirst, LocationBracketLineAfterFirst:
		return line > 1
	case LocationNone, LocationNameOnly, LocationBuiltinNameOnly:
		return false
	}
	return true
}

// prefixAfterTheFirstFrame is prefix for a location that is not the first
// thing the shell wrote: a frame the dialect that renders a chain entered
// after the one carrying its own name, and the innermost text at the end of
// such a chain.
//
// The only difference is the suppression that leaves line 1 unwritten.
// [LocationLineWordAfterFirst] and [LocationBracketLineAfterFirst] are about
// the first line of what the shell was *given* — `ksh -c 'nosuchcmd'` names no
// line — and a frame entered after that names its line however small it is.
// Measured 2026-09-12, ksh93u+ 2012-08-01, and only the `-c` route can see it
// because a script names every line already:
//
//	ksh -c 'eval "nosuchcmd"'          /bin/ksh: eval: line 1: …
//	ksh -c 'eval "eval \"nosuchcmd\""'  /bin/ksh: eval[1]: eval: line 1: …
//
// Both rows name line 1 from a shell whose own name carried none, and a rule
// applying the suppression to every component writes `/bin/ksh: eval: ` for
// the first and `/bin/ksh: eval: eval: ` for the second. The outer components
// ask [Diagnostics.locationNamesALineAt] for the same fact; this is the one
// the innermost asks, because it is located rather than bracketed. See
// [Diagnostics.BorrowedTextRendersTheCallStack] (#2417).
func (d *Diagnostics) prefixAfterTheFirstFrame(name, builtin string, byBuiltin bool, line int) string {
	n := d.Clone()
	n.Location = namesEveryLine(n.Location)
	n.BuiltinLocation = namesEveryLine(n.BuiltinLocation)
	return n.prefix(name, builtin, byBuiltin, line)
}

// namesEveryLine is style with its "leave line 1 unwritten" answer taken out,
// and every other style unchanged.
func namesEveryLine(style LocationStyle) LocationStyle {
	switch style {
	case LocationLineWordAfterFirst:
		return LocationLineWord
	case LocationBracketLineAfterFirst:
		return LocationBracketLine
	}
	return style
}

func (d *Diagnostics) prefix(name, builtin string, byBuiltin bool, line int) string {
	if name == "" && !d.NamedByAnEmptyWord {
		name = "sh"
	}
	if d.BuiltinLocationIsTheSpeakersOnly {
		// One dialect gives the builtin's own location to the builtin's own
		// complaint and to nothing else — see the field.
		byBuiltin = builtin != ""
	}
	if byBuiltin && builtin != "" && d.BuiltinLocation == LocationBuiltinNameOnly {
		// The builtin speaks for itself: no shell, no line.
		return builtin + ": "
	}
	style := d.Location
	if byBuiltin && d.BuiltinLocation != LocationNone {
		style = d.BuiltinLocation
	}
	// Two dialects name the builtin that is speaking, between the shell and
	// the line. It rides on the shell's name rather than being a fifth
	// LocationStyle, because it composes with whichever style the dialect
	// already uses instead of replacing it — and the *effective* style is
	// what punctuates it, which is why this comes after the choice above.
	name = d.withBuiltinInLocation(name, builtin, style)
	switch style {
	case LocationLineWordAfterFirst:
		if line <= 1 {
			return name + ": "
		}
		return fmt.Sprintf("%s: line %d: ", name, line)
	case LocationBracketLine:
		return fmt.Sprintf("%s[%d]: ", name, line)
	case LocationBracketLineAfterFirst:
		if line <= 1 {
			return name + ": "
		}
		return fmt.Sprintf("%s[%d]: ", name, line)
	case LocationColonLine:
		return fmt.Sprintf("%s: %d: ", name, line)
	case LocationLineWord:
		return fmt.Sprintf("%s: line %d: ", name, line)
	case LocationTightLine:
		return fmt.Sprintf("%s:%d: ", name, line)
	case LocationNameOnly, LocationBuiltinNameOnly:
		// The second reaches here for a message the shell itself speaks,
		// which keeps the shell's name the way the first always does.
		return name + ": "
	}
	return name + ": "
}

// StatusForParseError is the status a particular parse failure reports, which
// is not always the dialect's general one.
func (d *Diagnostics) StatusForParseError(err error) int {
	if st, ok := d.runtimeRefusal(err); ok {
		return st
	}
	return d.SyntaxStatus()
}

// StatusForParseErrorAfter is StatusForParseError for a program read a line
// at a time, given the status the last command that ran left — which one
// dialect keeps over some failures. See
// Diagnostics.ParseFailureKeepsAFailingStatus.
func (d *Diagnostics) StatusForParseErrorAfter(err error, before int) int {
	if before == 0 {
		return d.StatusForParseError(err)
	}
	switch d.ParseFailureKeepsAFailingStatus {
	case FailingStatusKeptOverAnUnmatchedOpener:
		if unmatchedInTheReader(err) {
			return before
		}
	case FailingStatusKeptOverAnyFailure:
		return before
	}
	return d.StatusForParseError(err)
}

// FailingStatusKept is which parse failures leave a failing status in place.
// See Diagnostics.ParseFailureKeepsAFailingStatus.
type FailingStatusKept uint8

const (
	// FailingStatusKeptNever reports SyntaxErrorStatus over anything: dash
	// (2), ksh93 (3), BusyBox ash, and bash 3.2.
	FailingStatusKeptNever FailingStatusKept = iota

	// FailingStatusKeptOverAnUnmatchedOpener keeps it where the input ran
	// out inside a quote, a backquote, a `${`, a `$((` or a `$[`: bash 5.3.
	//
	// Measured 2026-10-05 on bash 5.3.20 with standard input on the null
	// device, a first line of `false` (or `sh -c "exit 7"`) and a second
	// that will not parse, the status the shell exits with:
	//
	//	second line          script  -c  stdin  `.` and eval
	//	echo "abc            1 (7)   1   1      2
	//	echo 'abc, echo $'a  1       1   1      2
	//	echo ${x, echo `x    1 (7)   1   1      2
	//	echo $((1+, $[1+     1       1   1      2
	//	a=(1 2               1       1   1      1
	//	echo $(echo "x       1       1   1      2
	//	echo $(, <(x, >(x    2       2   2      2
	//	echo "$(echo         2       2   2      2
	//	echo ), if; then     2       2   2      2
	//
	// So it is the end of the input inside one of the constructs the reader
	// matches on its own, with a substitution's or process substitution's
	// `(` the exception — syntax.Error's ErrUnmatched with any Token but
	// those three. An array literal is 1 over anything, which is its own
	// rule and not this one, so its `(` is left out too. A command on the
	// failing line itself never ran and does not count: `false; echo "abc`
	// alone is 2, and `false` and then `true; echo "abc` is 1. `.` and
	// `eval` say 2 whatever came before, and so does bash 3.2 on every
	// route, which is what makes this the 5.3 preset's answer rather than
	// the dialect's (#5882).
	FailingStatusKeptOverAnUnmatchedOpener

	// FailingStatusKeptOverAnyFailure keeps it over every parse failure: zsh.
	//
	// Measured 2026-10-05 on zsh 5.9.2 (`-f`), a first line of `sh -c "exit
	// 7"` — not `false`, whose 1 is zsh's syntax status too and so cannot
	// show the rule — and a second that will not parse:
	//
	//	second line                       script  stdin  a prompt  -c
	//	echo "abc, echo ${x, echo `x,     7       7      —         1
	//	  echo $((1+, echo $(
	//	echo ), if true; then, a=(1 2     7       7      7         1
	//	true in front instead             1       1      1         1
	//	f() { return 5 }; f in front      5
	//
	// `-c` reads its whole string before running any of it, so nothing has
	// run and nothing is kept; `.` is 126 and `eval` 1 whatever came before.
	// A prompt is the one route the opener cases cannot reach, since it asks
	// for more instead (#5989).
	FailingStatusKeptOverAnyFailure
)

// unmatchedInTheReader reports input that ran out inside a construct other
// than a command or process substitution.
func unmatchedInTheReader(err error) bool {
	var se *syntax.Error
	if !errors.As(err, &se) || se.Kind != syntax.ErrUnmatched {
		return false
	}
	switch se.Token {
	case "$(", "<(", ">(", "(":
		return false
	}
	return true
}

// runtimeRefusal reports whether the dialect refuses this at *run* time rather
// than while parsing, and with what status.
//
// `for 1x in a; do :; done` is the case: bash parses it and complains when it
// reaches it, so the complaint carries the status of a failed command and none
// of the decoration a parse failure gets — no naming of where the script came
// from, and no echoed source line. We find it while parsing, which is why the
// difference has to be said here rather than emerging from when it is noticed.
//
// The dialect having given the failure a status of its own is the signal, so
// there is one list and not two that could drift.
func (d *Diagnostics) runtimeRefusal(err error) (int, bool) {
	var se *syntax.Error
	if !errors.As(err, &se) {
		return 0, false
	}
	switch se.Kind {
	case syntax.ErrForName:
		if d.ForNameStatus != 0 {
			return d.ForNameStatus, true
		}
	case syntax.ErrArithOperand, syntax.ErrArithOperandEnd, syntax.ErrArithOperator,
		syntax.ErrArithBadOperator, syntax.ErrArithCharacterMissing,
		syntax.ErrArithIllegalByte, syntax.ErrArithBadOutputFormat,
		syntax.ErrArithBadBaseSyntax, syntax.ErrArithMissingCloseParen:
		// A malformed expression is found while expanding in bash, so the
		// command fails rather than the script failing to parse. The same
		// three consequences follow as for `for` with a bad name, which is
		// what makes this one predicate rather than three special cases.
		if d.ArithFailureStatus != 0 {
			return d.ArithFailureStatus, true
		}
	}
	return 0, false
}

// SyntaxStatus reports the status a failed parse should carry: the dialect's
// SyntaxErrorStatus, or 2 where it sets none.
func (d *Diagnostics) SyntaxStatus() int {
	if d.SyntaxErrorStatus == 0 {
		return 2
	}
	return d.SyntaxErrorStatus
}

// StartupParseStatus is what a parse failure in a startup file leaves in `$?`,
// which is not what `.` returns for the same failure and not one answer across
// the panel. Measured 2026-10-04 by the status the `-c` command sees, with the
// command before the failure leaving 0, 1 and 7 in turn:
//
//	zsh 5.9.2      0  1  7    under -c, -i and -l alike, and 0 under -c and
//	                          1 under -i where nothing in the file ran
//	ksh93u+        0  1  7    under -E
//	ksh93u+        3  3  3    under -i
//	bash 5.3.20    2  2  2    under -c, -i and -l alike
//	dash, ash      2  2  2    under -i, the only route that reads `$ENV`
//
// bash has a further split, shared with its script route: an unclosed quote
// or `${` leaves a failing status where it found one and 2 only over a
// success. That is Diagnostics.ParseFailureKeepsAFailingStatus, which
// the syntax-status answer here goes through (#5882).
type StartupParseStatus int

const (
	// StartupParseStatusSyntax leaves the status the dialect exits with
	// over the same failure in a script. The zero value, and bash's, dash's
	// and BusyBox ash's.
	StartupParseStatusSyntax StartupParseStatus = iota
	// StartupParseStatusKept leaves whatever the last command the file ran
	// left, as if the failure had not been there: zsh. Where none of the file
	// ran — the failure on its first line — it is 0, which is what a startup
	// file with nothing in it leaves there too, and at a prompt it is the
	// syntax-error status instead: measured 2026-10-04, `if` alone in a
	// `.zprofile` after a `.zshenv` of `false` leaves 0 for `zsh -l -c` and 1
	// for `zsh -l -i`, and `x=1` in front of it leaves 0 for both.
	StartupParseStatusKept
	// StartupParseStatusKeptUnlessInteractive is the first in an interactive
	// shell and the second in any other: ksh93.
	StartupParseStatusKeptUnlessInteractive
)

// StartupParseFailureStatusFor is the status a parse failure in a startup file
// leaves, given the status before it, whether any of the file ran before it,
// and whether the shell is interactive.
func (d *Diagnostics) StartupParseFailureStatusFor(err error, before int, ran, interactive bool) int {
	switch d.StartupParseFailureStatus {
	case StartupParseStatusKept:
		switch {
		case ran:
			return before
		case !interactive:
			return 0
		}
	case StartupParseStatusKeptUnlessInteractive:
		if !interactive {
			return before
		}
	}
	return d.StatusForParseErrorAfter(err, before)
}

// sourcedSyntaxStatus is SyntaxStatus for text `.` read from a file, which is
// the same number in every dialect but zsh.
func (d *Diagnostics) sourcedSyntaxStatus() int {
	if d.SourcedSyntaxErrorStatus == 0 {
		return d.SyntaxStatus()
	}
	return d.SourcedSyntaxErrorStatus
}

func (d *Diagnostics) dotNoOperandStatus() int {
	if d.DotNoOperandStatus == 0 {
		return 2
	}
	return d.DotNoOperandStatus
}

// ulimitResourceName is the label this dialect gives a resource, taken from
// the row `ulimit -a` prints it on rather than from a table beside it — the
// name bash puts in front of a refusal is the same text, and a second copy
// would be one more place for the two to drift apart.
//
// Everything from the parenthesis on is the unit and the letter, which the
// refusal does not carry, so the label is what stands before it.
func (d *Diagnostics) ulimitResourceName(res Resource) string {
	for _, row := range d.UlimitListing {
		if row.Fixed != "" || row.Res != res {
			continue
		}
		label := row.Prefix
		if i := strings.IndexByte(label, '('); i >= 0 {
			label = label[:i]
		}
		return strings.TrimSpace(label)
	}
	return ""
}

// reasonText renders a strerror string the way this dialect quotes one.
//
// The substrate capitalizes, because that is what the C string says and what
// every column but zsh prints. zsh lowercases everything, so it is one flag
// here rather than a lowercase spelling in every format that carries a
// reason.
//
// Re-measured 2026-09-20 across all seven columns with a file whose
// permissions are 000, because that is the one reason no column substitutes
// a wording for: `Permission denied` in bash 5.3, bash-as-`sh`, bash 3.2,
// dash, ksh93u+ and BusyBox ash, and `permission denied` in zsh 5.9.2.
// A missing file cannot decide it — dash writes `No such file` and BusyBox
// ash writes `no such file`, each its own sentence rather than the errno,
// so ash reads as a second lowercasing column on that probe alone.
func (d *Diagnostics) reasonText(s string) string {
	if !d.LowercaseReason || s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// redirectFailureStatus is RedirectFailureStatus with the substrate's own
// answer for zero.
func (d *Diagnostics) redirectFailureStatus() int {
	if d.RedirectFailureStatus == 0 {
		return 1
	}
	return d.RedirectFailureStatus
}

// redirectFailureStatus is the number a failed redirection leaves behind on
// the command it was written on, which one column answers differently for a
// `( … )`. See Diagnostics.SubshellRedirectFailureStatus.
//
// On the runner rather than on the vector because the owner is what decides,
// and the owner is a fact about the command being run rather than about the
// dialect — Runner.redirOwner is already what a here-document body's
// expansion is placed by.
func (r *Runner) redirectFailureStatus() int {
	if st := r.diag().SubshellRedirectFailureStatus; st != 0 && r.redirOwner == redirOwnerASubshell {
		return st
	}
	return r.diag().redirectFailureStatus()
}

// timeDecimals is TimeDecimals with the substrate's own answer for zero.
func (d *Diagnostics) timeDecimals() int {
	if d.TimeDecimals == 0 {
		return 3
	}
	return d.TimeDecimals
}

// timesDecimals is TimesDecimals with the substrate's own answer for zero.
func (d *Diagnostics) timesDecimals() int {
	if d.TimesDecimals == 0 {
		return 3
	}
	return d.TimesDecimals
}

func (d *Diagnostics) dotCannotOpenStatus() int {
	if d.DotCannotOpenStatus == 0 {
		return 1
	}
	return d.DotCannotOpenStatus
}

// PosixDiagnostics is dash's, which is also the substrate's own.
func PosixDiagnostics() Diagnostics { return Diagnostics{SyntaxErrorStatus: 2} }

// CoreDiagnostics is the substrate's own. Unlike [CoreSemantics] it refuses
// nothing: a status is not a claim about another shell.
func CoreDiagnostics() Diagnostics { return Diagnostics{} }

// coreDiagnostics is the core's vector, for a runner that has none. Read only:
// see diag.
var coreDiagnostics = CoreDiagnostics()

// diagVector is the runner's own vector, or the core's, without the
// location reading diag makes of it. For an axis no reading moves: every one
// diag can hand back is a Clone of this vector with the location fields and
// the prompt's wordings rewritten (ForPrompt, and the two body-location
// copies), so a field outside those reads the same through either. Two such
// fields are asked at every command, and working out which reading applies —
// a prompt, a borrowed file, a function's origin, eval text — was most of
// what asking them cost (#6423). TestALocationReadingMovesNoPerCommandAxis
// holds the two to it.
func (r *Runner) diagVector() *Diagnostics {
	if r.Diagnostics != nil {
		return r.Diagnostics
	}
	return &coreDiagnostics
}

// promptLocated reports whether a message belongs to a line the person typed
// rather than to a line of a file. One expression rather than two, because
// diag asks it twice — once to decide whether the runner's own vector can be
// handed back untouched, and once to make the adjustment — and two spellings
// of one question is how the fast path comes to disagree with the slow one.
func (r *Runner) promptLocated() bool {
	if r.locatedAsWritten {
		// A refusal being worded as the text it is in words it, for the
		// moment it takes. See Runner.interactiveSubstRefusal.
		return false
	}
	if r.speaksAsAtAPrompt() {
		return true
	}
	return r.AtPrompt && r.borrowedFiles == 0 && !r.functionKeepsItsFilesLocation() && !r.evalTextAtAPrompt(true) &&
		!r.evalTextKeepsItsLocationAtAPrompt()
}

// functionKeepsItsFilesLocation reports whether the body running now was read
// from a file, in a dialect whose prompt leaves such a body the file's
// location. See Diagnostics.PromptLocatesAFunctionReadFromAFile.
func (r *Runner) functionKeepsItsFilesLocation() bool {
	if r.Diagnostics != nil && r.Diagnostics.PromptLocatesAFunctionReadFromAFile {
		return false
	}
	return r.inFunctionReadFromAFile()
}

// evalTextKeepsItsLocationAtAPrompt reports whether the line being located is
// in `eval`'s text, in the dialect that locates that text at a prompt as it
// does anywhere. See Diagnostics.EvalTextAtAPromptKeepsItsLocation.
func (r *Runner) evalTextKeepsItsLocationAtAPrompt() bool {
	return r.Diagnostics != nil && r.Diagnostics.EvalTextAtAPromptKeepsItsLocation && r.evalTextFloor > 0
}

// evalTextAtAPrompt reports whether the line being located is in `eval`'s
// text at a prompt, in the dialect that tells that text apart there, with the
// eval inside a function or outside one as inFunction says. See
// Diagnostics.EvalTextAtAPromptSpeaksAsTheLine.
func (r *Runner) evalTextAtAPrompt(inFunction bool) bool {
	return r.locatesAsAPrompt() && r.borrowedFiles == 0 && r.Diagnostics != nil &&
		r.Diagnostics.EvalTextAtAPromptSpeaksAsTheLine && r.locationIsInsideEvalText() &&
		(r.inFunc != "") == inFunction
}

// locatesAsAPrompt reports whether the shell's own input is located the way a
// line typed at a prompt is: at a prompt, and on standard input in the
// dialect that locates that route the same way. See
// Diagnostics.StdinIsLocatedAsAPrompt.
func (r *Runner) locatesAsAPrompt() bool {
	return r.AtPrompt || r.stdinIsLocatedAsAPrompt()
}

// stdinIsLocatedAsAPrompt is the second half of locatesAsAPrompt.
func (r *Runner) stdinIsLocatedAsAPrompt() bool {
	return r.Diagnostics != nil && r.Diagnostics.locatedForStdin && r.Diagnostics.StdinIsLocatedAsAPrompt
}

// stdinTextLocatedAsAScript reports whether the line being located is one
// that standard input's route does not shape, in the dialect where that
// route is located as a prompt is: a file the text sourced, a function
// defined in one, or `eval`'s text inside a function. Those keep the
// location the script would have had. See Diagnostics.StdinIsLocatedAsAPrompt.
func (r *Runner) stdinTextLocatedAsAScript() bool {
	return r.stdinIsLocatedAsAPrompt() &&
		(r.borrowedFiles > 0 || r.inFunctionReadFromAFile() || r.evalTextAtAPrompt(true))
}

// speaksAsAtAPrompt is the dialect whose interactive shell words everything
// it says the way it words a line typed at its prompt. See
// Diagnostics.InteractiveShellSpeaksAsAtAPrompt.
func (r *Runner) speaksAsAtAPrompt() bool {
	return r.Interactive && r.Diagnostics != nil && r.Diagnostics.InteractiveShellSpeaksAsAtAPrompt
}

// diag reports the runner's diagnostics, defaulting to the substrate's own.
//
// **By pointer, and the caller may not write through it.** Diagnostics is 9112
// bytes and this is read a field at a time from several hundred places — 667
// of them in this package — so returning a value meant copying nine kilobytes
// to answer one question. It was worse than that: the old form was
// `d := CoreDiagnostics()` with the runner's own assigned over it, which is
// the zero value *written out* and then overwritten, so the common path moved
// eighteen kilobytes to read a bool. Measured on a real ~/.zshrc it was about
// a sixth of the whole startup (−92ms of 585ms, faster in 30 of 30 paired
// runs), and none of it appeared as anything but `memclrNoHeapPointers` and
// `memmove` in a profile.
//
// So the common path hands back the runner's own vector and copies nothing.
// The alias that creates is the price: a write through this pointer does not
// change one message, it changes the shell for the rest of the run. A caller
// that needs to move an axis takes a copy first — `d := r.diag().Clone()`, which is
// what locationPrefixNamed does — and TestNothingWritesThroughTheDiagnostics
// reads this package's source and fails on anything that does not.
//
// The prompt path below still builds a copy, because it is an adjustment to
// the vector rather than the vector, and a shell at a prompt is not in a
// loop.
func (r *Runner) diag() *Diagnostics {
	located := r.promptLocated()
	if r.Diagnostics != nil && !located {
		if r.locatedAsWritten && r.Diagnostics.writtenLocationKept {
			// The location the command string had before it was located as
			// a prompt. Copied, for the reason the prompt path below copies;
			// this is one refusal and not a loop. See
			// Runner.interactiveSubstRefusal.
			d := r.Diagnostics.Clone()
			d.Location, d.BuiltinLocation = d.writtenLocation, d.writtenBuiltinLocation
			return d
		}
		if r.stdinTextLocatedAsAScript() {
			// The script's location, which the route's shape replaced and
			// keepBodyLocation kept. Made once per vector, for the reason
			// the prompt's reading below is.
			if r.stdinScriptDiagnostics == nil || r.stdinScriptDiagnosticsOf != r.Diagnostics {
				d := r.Diagnostics.Clone()
				d.Location, d.BuiltinLocation = d.bodyLocation, d.bodyBuiltinLocation
				r.stdinScriptDiagnostics, r.stdinScriptDiagnosticsOf = d, r.Diagnostics
			}
			return r.stdinScriptDiagnostics
		}
		return r.Diagnostics
	}
	if located && r.promptDiagnostics != nil && r.promptDiagnosticsOf == r.Diagnostics {
		// The prompt's reading of the same vector, made once. Every
		// diagnostic question asked while a line typed at a prompt runs —
		// and a plugin manager's deferred loads run there — copied the whole
		// vector and rewrote it for the prompt, which was 50MB of a real
		// start's allocation (#5873). The answer depends on nothing but the
		// vector, so it is kept until the vector is replaced.
		return r.promptDiagnostics
	}
	if r.Diagnostics == nil && !located {
		// A runner with no vector of its own reads the core's, and the core's
		// is one value: building a copy per question cost a 2,000-iteration
		// `[ $i -lt N ]` loop 166 MB on a bare runner, where it now costs
		// under one — and a bare runner is every test and every embedder
		// that sets none (#6353). Shared for the reason the runner's
		// own vector is handed out above — nothing writes through what this
		// returns; TestNothingWritesThroughTheDiagnostics keeps that true.
		return &coreDiagnostics
	}
	d := &coreDiagnostics
	if r.Diagnostics != nil {
		d = r.Diagnostics
	}
	if located {
		// A line typed at a prompt is located the prompt's way — see
		// Runner.AtPrompt and Diagnostics.ForPrompt. Applied here rather
		// than once by the front end because it must *stop* applying inside
		// a sourced file, and only this package knows when the shell is in
		// one.
		//
		// A file is a file however it was reached, which is measured and is
		// not what a session does to everything else it runs: zsh 5.9.2
		// sourcing a file at a prompt reports `f.sh:cd:1: no such file or
		// directory`, keeping both the name and the line, where the same
		// `cd` typed at the prompt is `cd: no such file or directory`. Text
		// handed to `eval` is the other way and needs no exception — bash
		// 5.3.15 answers `bash: cd: …` for `eval "cd /nope"` at a prompt,
		// with no line, exactly as for the line itself (#2024).
		//
		// A function *defined* in a file is the same fact reached one step
		// later, and it needs a question of its own because the file is no
		// longer open by the time the call happens: borrowedFiles has already
		// gone back to zero, so only where the body came from can say.
		// Measured on zsh 5.9.2 with `myfunc` defined in a sourced `lib.zsh`
		// and called at a prompt: `myfunc:setopt:1: can't change option:
		// monitor`, keeping both the name and the line, exactly as the same
		// script reports it non-interactively. A function *typed* at the
		// prompt is the other answer — `myfunc:setopt:` with no line — which
		// is what makes this a question about the body's origin rather than
		// about being inside a function at all (#2052).
		d = d.ForPrompt()
		r.promptDiagnostics, r.promptDiagnosticsOf = d, r.Diagnostics
	}
	return d
}

// inFunctionReadFromAFile reports whether the body running now was read from
// a file, which a function remembers from where it was defined.
//
// Empty for a function defined at a prompt, by `-c`, or on standard input:
// Runner.funcOrigins stores currentFile at the definition, and currentFile
// falls back to the script file, which those three routes have not got. That
// emptiness is the whole distinction, which is why it is read here rather
// than off the call stack — pushFrame substitutes the shell's own name for an
// empty file, which is right for a frame and would answer yes to everything
// here.
func (r *Runner) inFunctionReadFromAFile() bool {
	return r.inFunc != "" && r.functionFile(r.inFunc) != ""
}

// RedirectLine is which line a failed redirect is reported at.
type RedirectLine uint8

const (
	// LineOfCommand is the line the command began on, which is where every
	// other diagnostic about it is reported. dash and zsh, always.
	//
	// It is also what every dialect does for a *simple* command, so this axis
	// only ever answers about a compound one. That took a command split by
	// backslash continuations to see: with `cat` on line 2 and its
	// `< missing` two lines below, all four name line 2, and reading the
	// redirect's own position there gave bash line 4.
	LineOfCommand RedirectLine = iota
	// LineOfRedirect is the redirect's own line, and applies to a compound
	// command: bash, whose `done < missing` on line 5 says 5 where the loop
	// opened on line 2.
	LineOfRedirect
	// LineBeforeRedirect is the line before that, and also applies to a
	// compound command: ksh93, which says 4 for that same loop — and says
	// line 1 for a compound written entirely on line 2, which prints no line
	// at all there.
	LineBeforeRedirect
)

// KillListingForm is the shape of `kill -l` with no operands.
type KillListingForm int

const (
	// KillListingPerLine is one name per line — ksh93's shape.
	KillListingPerLine KillListingForm = iota
	// KillListingNumbered is bash's: ` N) SIGNAME`, tab-separated, five to
	// a row.
	KillListingNumbered
	// KillListingSpaceJoined is zsh's single space-joined line.
	KillListingSpaceJoined
	// KillListingZeroFirst is dash's: a 0, then one name per line.
	KillListingZeroFirst
	// KillListingNumberedPerLine is BusyBox ash's: `%2d) NAME`, one entry
	// per line, with no `SIG` in front of the name.
	//
	// It shares a number column with bash's shape and nothing else: bash
	// writes `SIG` and packs five to a row, this writes the bare name one
	// to a line. Measured 2026-09-18 against BusyBox v1.37.0 in the pinned
	// Alpine image, `kill -l` from a script file under
	// `env -i PATH=/usr/bin:/bin LC_ALL=C`, the first three lines shown as
	// bytes: ` 1) HUP\n 2) INT\n 3) QUIT\n`.
	KillListingNumberedPerLine
)

// UlimitNumberedOption is a `ulimit` option that takes the kernel's own
// resource *number* as an operand, and the three complaints it makes.
//
// Nothing else in the panel has a two-token option here: every other limit is
// spelled by a letter of its own, and this one exists because that shell has a
// row its letters do not cover — the real-time CPU limit, which its `ulimit
// -a` prints as `-N 15: rt cpu time (microseconds)`.
//
// Measured 2026-09-18 on zsh 5.9.2 (macOS arm64) and zsh 5.9 in the pinned
// Alpine image (linux/arm64), each probe a script file under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`:
//
//	probe                 macOS                                  Linux
//	ulimit -N             number required after -N, 1            the same
//	ulimit -aN            the same                               the same
//	ulimit -N x           invalid number: x, 1                   the same
//	ulimit -N 7           10666 (processes)                      1024 (open files)
//	ulimit -N7            10666 — attached is the same option    —
//	ulimit -N 0           the limit numbered nought              —
//	ulimit -N ""          the same, so an empty operand is nought —
//	ulimit -N 08          the limit numbered eight, not a refusal —
//	ulimit -N 7 2000      sets it, and reading gives 2000        —
//	ulimit -N 15          can't read limit: invalid argument, 1  unlimited
//
// The `-N 7` pair is the discriminator: seven is a different resource on the
// two kernels and that shell prints each one's, so the operand is the
// platform's number rather than an index into a table of the shell's.
// Runner.RlimitOrder is what holds that numbering.
//
// **Two rows are a read past the end of the kernel's table and are not
// modeled.** `ulimit -N 99` prints 8176 on macOS and 8192 on Linux, and
// `ulimit -N -1` prints `unlimited` on both — numbers nothing put there. The
// one defined out-of-range answer is macOS's for 15, a kernel that numbers
// nine limits, and that is what OutOfRange writes.
type UlimitNumberedOption struct {
	// Letter is the option, and zero means the dialect has no such option.
	Letter byte
	// NeedsNumber is the complaint when the letter ends the word with
	// nothing behind it. One verb, the letter.
	NeedsNumber string
	// BadNumber is the complaint for an operand that is not a number. One
	// verb, the operand as it was written.
	BadNumber string
	// OutOfRange is the complaint for a number this kernel has no limit at.
	// No verbs.
	OutOfRange string
}
