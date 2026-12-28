// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// The prompt-escape language: one table, and the two readers that read it.
//
// A shell answers the same question twice. A **prompt** is drawn from it, and
// a **script** asks for the same expansion by name — `${(%)…}` and its other
// spelling `print -P`, which #1091 established are one expansion rather than
// two. Both are the escape language, so both must be the same table.
//
// They were not. `interp` carried four escapes and refused everything else by
// name; `repl.PromptStyle` carried about forty, filled in by the dialect, and
// the prompt drawer read that one. So the shell answered `%F{196}` when
// drawing a prompt and refused it when a script wrote
// `print -P '%F{196}…'` — one question, two answers, and the larger table was
// the one a script could not reach (#1090).
//
// The table lives here, in the package both readers can see, and it is
// supplied by a dialect the way [Semantics] and [Diagnostics] are —
// [Runner.SetPromptStyle]. `repl.PromptStyle` is an *alias* for this type
// rather than a copy of it, so there is one table by construction and not by
// upkeep.
//
// **What is still two is the resolver, and that is the point.** A code's
// *value* can differ between the two readers, because a drawer knows things a
// script's expansion does not: which line of the session's history is about
// to be typed, what the terminal is called, what construct the parser is
// still inside. Those are facts about a session and not about a shell, so
// this package answers what a Runner holds, refuses the rest **by name**, and
// leaves the session's answers to the drawer. Two codes differ deliberately
// and are measured either way: `%{` and `%}` are nothing at all to a script
// and are the drawer's width markers in a prompt, and a newline is `\n` to a
// script where a prompt drawn in raw mode needs the carriage return with it.
//
// Everything above the resolver — which letters exist, what a bare escape
// does, where a color argument ends, what an unknown code becomes — is this
// one table and this one walker.

// PromptExpandsAlways is [PromptStyle.Expand] for a shell that expands a
// prompt unconditionally, which is three of the four in the panel.
func PromptExpandsAlways(*Runner) bool { return true }

// PromptStyle is what a dialect does to a prompt parameter's value before it
// is drawn.
//
// The value is not the prompt. Every shell in the panel transforms it first
// and no two transform it the same way, so the transformation is data a caller
// supplies rather than a rule this package holds — the treatment syntax.Layout
// gets, and for the same reason: a rendering with a shell's taste baked into
// it is a rendering that belongs to that shell.
//
// The zero value draws the value as it stands. That is what a caller without a
// dialect gets, and it is the substrate's own answer rather than a borrowed
// one: told nothing about how to transform the text, it does not transform it.
type PromptStyle struct {
	// Expand says whether the value goes through parameter and command
	// expansion each time the prompt is drawn, so `PS1='$PWD> '` follows the
	// directory and `PS1='$(date +%H:%M) '` follows the clock.
	//
	// **Asked at every draw rather than read once**, and that is the whole
	// reason it is a function. Three of the four shells expand always, and
	// the fourth lets a *running script* change the answer: `setopt
	// PROMPT_SUBST` turns it on and `unsetopt` turns it back off, so a value
	// settled when the shell started is the wrong answer for every prompt
	// after the one that moved it.
	//
	// It cost a whole prompt theme to leave as a constant. A theme's entire
	// `PROMPT` is `${…}` that only means anything expanded, it sets the
	// option in its own setup, and this shell — answering no, forever, from
	// a value read at startup — drew the raw text of the parameter at every
	// prompt, with nothing reported.
	//
	// nil is never, which is the zero value and what a caller with no
	// dialect gets. [PromptExpandsAlways] is the other constant answer.
	Expand func(*Runner) bool

	// ExpandBeforeEscapes runs the expansion *first* and lets the escape
	// table read what it produced, instead of expanding what the table
	// already rewrote.
	//
	// A real disagreement rather than an ordering nobody thought about, and
	// both halves are measured. In bash, with `C='\u'` and
	// `PS1='A${C}B\u C '`, the prompt draws `A\uBbhamilton C` — the `\u`
	// that came out of the parameter is **not** decoded, so the escapes are
	// read before the expansion runs. In zsh, with `C='%F{red}'` and
	// `PROMPT='A${C}B%F{blue}C '` under `setopt prompt_subst`, both colors
	// arrive — so there the expansion runs first and the table reads its
	// result. The vendor manual says the same in as many words: zsh's
	// prompt string "is first subjected to parameter expansion".
	//
	// It is the difference between a prompt theme working and not. A theme
	// builds its whole prompt out of parameters whose values are `%F{…}`
	// and `%K{…}`; with the table run first there is nothing in the string
	// for it to find, and the escapes arrive afterwards as text nobody will
	// read again — which is exactly what this shell drew.
	ExpandBeforeEscapes bool

	// ExpansionSkipsTheEscapes keeps the escape pairs out of the expansion
	// that runs in front of the table, so that what the table reads is what
	// was written.
	//
	// Only asked where [PromptStyle.ExpandBeforeEscapes] is set, and it is the
	// difference between an expansion that *quotes* with the escape character
	// and one that merely runs before it. Measured 2026-09-18 on BusyBox ash
	// 1.37.0, where the escape is a backslash and the expansion is the pass
	// that would otherwise eat it:
	//
	//	written        drawn            what it says
	//	`\$`           `#` at uid 0     the pair reached the table, so the
	//	                                expansion did not take the backslash
	//	`\$HOME`       `#HOME`          …and the `$` it was in front of did
	//	                                not expand either
	//	`\\$HOME`      `/root`          a doubled escape collapses and the
	//	                                `$` behind it *does* expand
	//	`\\B`          `B`              one backslash reaches the table,
	//	                                which has no field for it
	//	`\\\\B`        `\B`             two do, and the first eats the second
	//
	// So a doubled escape collapses in the expansion and every other pair is
	// handed to the table whole, which is what expandAroundTheEscapes does.
	// Without it the shell's own default `PS1` of `\w \$ ` draws `$` for root,
	// because the expansion had already turned `\$` into a literal dollar
	// before the table could ask who is typing.
	//
	// The other dialect that expands first spells its escape `%`, so a
	// backslash there is an ordinary character of the value and this question
	// does not arise.
	ExpansionSkipsTheEscapes bool

	// FailedExpansionKeepsWhatItDrew hands back the text in front of the
	// **first** substitution when the expansion pass gives up partway,
	// instead of the text as it stood when the pass began.
	//
	// The other half of the boundary in promptabandon.go: that one says the
	// script carries on, and this one says what the rendering is worth. Both
	// halves are measured, on the same value in two shells, and they
	// disagree. With `s='PRE-$((nofunc()))-POST'` and the function not
	// registered, zsh's `${(%%)s}` draws `PRE-` — and draws it for
	// `PRE-${V}-$((nofunc()))-POST` too, so the `${V}` that succeeded is
	// **not** kept and the rule is about the first substitution rather than
	// about the failing one. bash's `${v@P}` on the same value draws
	// `PRE-$((nofunc()))-POST`, the text unchanged, with the substitutions
	// simply not performed.
	//
	// The escape pass is not affected either way: measured with `%B` and
	// `\e[1m` in front of the failure, both shells draw the escape and then
	// stop, so what a given-up pass hands back is read by the table exactly
	// as a finished one would be.
	//
	// It is here rather than on [Semantics] because it is a question only a
	// prompt asks: nothing outside a prompt rendering has a *pass* to give
	// up, and a dialect with no prompt language never reads it.
	FailedExpansionKeepsWhatItDrew bool

	// Escape introduces a code in the prompt: a backslash in bash and ksh93,
	// a percent sign in zsh, and nothing at all in dash. Zero means the
	// dialect has no escape language and the rest of these are never read.
	Escape rune

	// Codes is what each letter after the escape draws. The table is the
	// dialect's, entirely — the same letter means different things in
	// different shells, and most mean nothing in most of them.
	//
	// The escape character doubled belongs in here too, mapped to
	// FieldEscape: all three languages spell "one of these" that way, but it
	// is a row of the table rather than a rule above it.
	Codes map[rune]PromptField

	// Sequences is what a code draws that the substrate has no name for: a
	// fixed string the dialect supplies, written to the terminal as it stands.
	//
	// bash's `\e` and `\a` are two of these — measured, they draw one byte
	// each, 1b and 07 — and so is the whole of zsh's visual language, where
	// `%B` draws `\e[1m` and `%U` draws `\e[4m`. They are here rather than in
	// Codes because there is nothing to compute: the dialect knows what it
	// wants written, and a PromptField for "bold" would be the substrate
	// learning one shell's vocabulary for what is really a terminal's.
	//
	// Read after Codes, so a letter in both is the field.
	Sequences map[rune]string

	// SequenceCapabilities names, for a Sequences code, the capability of the
	// terminal's description it draws instead of its fixed string — by
	// termcap code, since that is how the one shell with the table asks. A
	// terminal with no such capability, or no description at all, draws
	// nothing and changes no visual state.
	//
	// zsh's attribute codes are the reason. Measured on zsh 5.9.2 with
	// `print -rnP '%B|%b|%U|%u|%S|%s|%E|%F{red}'`: under `TERM=xterm` the
	// codes write `\e[1m`, `\e[0m`, `\e[4m`, `\e[24m`, `\e[7m`, `\e[27m` and
	// `\e[K`; under `TERM=screen` the standout pair is `\e[3m` and `\e[23m`,
	// that entry's own; and with TERM unset, `dumb` or naming no entry they
	// write nothing at all, while `%F{red}` is `\e[31m` in every one of them
	// (#5289). Read through [FieldTerminalCapability].
	SequenceCapabilities map[rune]string

	// Visual is which of those sequences change the terminal's visual state,
	// and how. See [PromptVisual]: it is what lets a bold-off write the
	// color back that clearing the bold took with it.
	//
	// Consulted for Sequences codes only. A Colors code always sets its own
	// layer and never restores, which is measured — `%F{red}%Ba` restores
	// and `%Ba%F{blue}` does not — so there is nothing for a dialect to say
	// about one.
	//
	// A dialect that leaves this empty has no visual state kept for it and
	// its sequences are written as they stand, which is every dialect but
	// one: bash and ksh93 spell their colors as raw escape bytes a person
	// wrote, so there is no code for the shell to know the meaning of.
	Visual map[rune]PromptVisual

	// RestoreLeavesColors writes back only the attributes a restore finds in
	// effect, and never a color.
	//
	// zsh's prompt and its completion explanations share a language and part
	// company here. Measured on zsh 5.9.2, 2026-10-05, through a pty with
	// `compadd -X` against `${(%)…}` over the same text:
	//
	//	%F{red}a%bz      prompt \e[31ma\e[0m\e[31mz   explanation \e[31ma\e[0mz
	//	%U%S%Ba%bc       both write \e[0m\e[7m\e[4m after the a
	//	%Bx%Uy%u         both write \e[24m\e[1m after the y
	//
	// So an explanation keeps track of boldface, standout and underline and
	// not of the colors. dialect/zsh/compexplain.go is the reader.
	RestoreLeavesColors bool

	// Colors is the codes that set a color, and which half of the screen each
	// sets. The code takes an argument in braces — zsh spells the foreground
	// `%F{red}` — and the sequence itself is the terminal's rather than the
	// dialect's, which is why only the layer is asked for here.
	//
	// Read after Sequences. A code in here with no braces after it takes the
	// empty argument, which is measurable rather than an omission: zsh draws
	// `%F` and `%F{}` alike as `\e[30m`, and `%Fred` as `\e[30m` and then the
	// three letters.
	Colors map[rune]PromptColor

	// Formats is the codes that take a `strftime` format in braces, in place
	// of the fixed shape their Codes entry draws. zsh spells one:
	// `%D{%H:%M}` is the clock through that format where a bare `%D` is the
	// numeric date.
	//
	// A set rather than a field per code, because the argument is read the
	// same way a color's is and handed to the same resolver — see
	// [Runner.Strftime], which is the formatter `printf '%(fmt)T'` already
	// writes through, so a shell whose embedder pins the clock pins these
	// too.
	//
	// Read after Colors, and only for a code already in Codes: the braces
	// change what the code draws rather than making the code exist. A code
	// in here whose braces are absent draws what its Codes entry says, which
	// is measured — `%D` alone is the plain date.
	Formats map[rune]bool

	// Conditional and ConditionalEnd are the characters that open and close
	// a `%(x.true.false)` — the one code that decides rather than draws, and
	// so the one that is not a row of Codes. zsh spells them `(` and `)`;
	// a dialect that names one names both, and a dialect that names neither
	// has no such construct and never asks Conditions anything.
	//
	// The pair is here rather than assumed from the opening character
	// because the closing one is read in three places — it ends the false
	// arm, it ends a nested construct being skipped, and written after the
	// escape it draws itself — and deriving it would be a rule about
	// parentheses in a table that is otherwise entirely the dialect's.
	Conditional, ConditionalEnd rune

	// Conditions is what each test letter asks. See [PromptCondition] and
	// interp/promptconditional.go, which is the whole of the construct.
	//
	// The table is paired with the refusal the way Codes is: a letter *in*
	// here that this reader cannot answer is refused by name, and a letter
	// not in here is one the dialect's prompt language does not have —
	// measured, zsh draws nothing at all for `%(a.T.F)` and swallows both
	// arms, at status 0 and with nothing on standard error.
	Conditions map[rune]PromptCondition

	// Octal says octal digits after the escape are the byte they name, which
	// is how a shell spells a character it has no letter for. The two
	// dialects that have it disagree about how many digits that is, so it is
	// a value rather than a flag — see [PromptOctal].
	Octal PromptOctal

	// Hex says an `x` after the escape introduces **one or two** hexadecimal
	// digits naming a byte, the way the octal run names one.
	//
	// BusyBox ash alone in this panel; bash and ksh93 have no hex spelling and
	// draw `\x41` as `\x41` and `x41` respectively. Measured 2026-09-18 in the
	// digest-pinned Alpine image, BusyBox v1.37.0, one probe per prompt:
	// `\x41` drew `A`, `\x4` drew 04, `\xA1` drew the byte a1, and `\x411`
	// drew `A` and then `1` — so two digits at most and one is enough.
	Hex bool

	// HexWithNoDigits is what an `x` with no hexadecimal digit after it draws.
	//
	// A string rather than a rule because the one shell that has the spelling
	// substitutes a character of its own: `\xg` drew `?g` and `\x|` drew `?|`,
	// measured the same way. Empty draws nothing, which is the zero value and
	// what a dialect with no hex spelling never reaches.
	HexWithNoDigits string

	// CwdBaseAtRootIsEmpty draws nothing for the last component of the root
	// directory, instead of the separator itself.
	//
	// Measured 2026-09-18: in `/`, bash 5.3.20 draws `\W` as `/` and BusyBox
	// ash 1.37.0 draws nothing at all, while both draw `usr` in `/usr` and the
	// home directory's `~` in `$HOME`. So it is the root alone, and it is what
	// "the text after the last slash" produces where "the last component"
	// produces the separator.
	CwdBaseAtRootIsEmpty bool

	// CwdIsTheShellsOwnDirectory reads the directory codes from the directory
	// the shell is in rather than from the `PWD` parameter, so a script that
	// assigns `PWD` moves what the prompt draws in one dialect and not in the
	// others.
	//
	// A real disagreement about identical syntax, measured 2026-09-26 with the
	// shell moved to a directory and `PWD` then written over:
	//
	//	cd <dir>; PWD=/bogus; <the prompt's directory code>
	//
	//	bash 5.3.20  \\w  /bogus              the parameter
	//	zsh 5.9.2    %~   <dir>               the shell's own directory
	//	BusyBox ash  \\w  <dir>               the shell's own directory
	//
	// The control is the same line without the assignment: all three draw
	// <dir>, so the probe can produce either answer and the row is about the
	// assignment and nothing else. ash was read in the panel's own image,
	// `alpine@sha256:28bd5f…`, BusyBox v1.37.0, whose prompt goes to a pipe
	// (see dialect/ash.PromptStyle); its controls are that `cd` afterwards
	// *does* move the prompt and that `$PWD` really held `/bogus`.
	//
	// ksh93 and dash have no directory code in a prompt at all, so they cannot
	// reach this and hold the zero value by construction rather than by
	// measurement.
	//
	// Only the *abbreviating* codes are asked. `%d` and `%/` are the whole path
	// and are read the same way, which is measured too: after the assignment
	// zsh's `%d` still draws the shell's own directory.
	CwdIsTheShellsOwnDirectory bool

	// NumericArgument says a run of digits between the escape and the code is
	// an argument to that code rather than a code of its own.
	//
	// One dialect spells its prompt fields with `%` and takes a count in front
	// of the ones that have components to count; the other spells them `\w`
	// and has no such shape, so this is asked rather than assumed. Without it
	// the walker reads the first digit as the code, finds no field for `2`,
	// and refuses `%2~` by name.
	//
	// The digits are handed to the resolver as the argument, unbraced, and a
	// code that also takes a `{…}` group takes whichever of the two was
	// written — the group where there is one. So the two share one parameter
	// rather than widening the resolver, and the third result of
	// promptArgument is what says which spelling arrived.
	//
	// This used to say that nothing takes both, on the grounds that the codes
	// with a group are the colors and the clock and neither counts anything.
	// The colors do: `%2F` is the color `%F{2}` paints and `%30F` is
	// `%F{30}`, measured, and the count reaching them is #2087. The clock is
	// still the case the sentence described — `%D` counts nothing — but one
	// example is not the rule it was written as.
	NumericArgument bool

	// TrailingEscapeIsDropped says an escape character with nothing after it
	// is removed rather than drawn.
	//
	// Measured on both of one shell's readers and they agree, which is what
	// makes this a row of the table rather than a difference between them:
	// zsh drew `PS1='x%'` as `x` through a pty and `print -P 'x%'` as `x`
	// too, and `${(%)v}` on `%` alone is empty. bash and ksh93 draw the
	// character itself, which is the zero value.
	//
	// It is worth a row because writing the character through is what an
	// implementation that only looks at complete pairs does, and it is
	// silently one character wrong on every prompt that ends in the escape.
	TrailingEscapeIsDropped bool

	// ClockFormat is what a braced date code's format is written with, where
	// the dialect's language has more than the standard conversions — zsh's
	// `%D{%N}` is the nanoseconds and `%D{%3.}` the fraction, the same
	// extras its `strftime` builtin has. Nil is the standard set.
	ClockFormat func(format string, t time.Time) string

	// Truncation is `%N<string<` and `%N>string>`: what follows is cut to N
	// columns with string in place of the cut. See prompttruncate.go.
	Truncation bool

	// Unknown is what happens to an escape whose code is not in Codes,
	// Sequences or Colors. The three shells that have a language give three
	// different answers.
	Unknown UnknownCode

	// Unbuilt is every code the reference shell has an escape for that this
	// table does not answer. Where it is set, a code in no part of the table
	// and not in it is one the reference has no escape for at all, and a
	// script's expansion draws it the way the prompt does — by Unknown —
	// instead of refusing it by name. The refusal is kept for these codes
	// alone, because it is true of them: the escape exists and is not carried
	// here. Nil keeps the refusal for every code outside the table.
	Unbuilt map[rune]bool

	// History is a character that draws the history number on its own and
	// itself when doubled. ksh93 spells it `!`, where `<!>` drew 1, 2, 3 on
	// successive prompts and `<!!>` drew `<!>`; bash, dash and zsh draw a
	// bare `!` as a bare `!`.
	//
	// Separate from Codes because it is not a code: nothing introduces it,
	// and it is read in a second pass over what the table has already
	// produced. That order is measurable — ksh93 draws `\!` as the number,
	// which is the backslash being dropped by the table and the `!` left
	// behind being read after.
	History rune

	// Privilege is what FieldPrivilege draws for an ordinary user. bash draws
	// a dollar and zsh draws a percent, which is why the character is here
	// rather than in the mechanism. Root is `#` in both.
	//
	// Empty draws nothing, for a dialect without the notion.
	Privilege string

	// NoLoginName is what FieldUser draws when the system has no name for the
	// uid this process runs as — a container started `--user 99999`, and any
	// other uid with no password-database entry.
	//
	// A dialect's own word and not an axis, because the two shells that have
	// the escape simply say different things. Measured 2026-09-12 at uid 99999
	// with no `/etc/passwd` entry, through `PS4` in the bash images and
	// `${(%%)…}` in the zsh one: bash 5.3.15, bash 3.2.57 and bash under an
	// `argv[0]` of `sh` all draw the words `I have no name!`, and zsh 5.9
	// draws nothing at all. So zsh's answer is the zero value here and is
	// asserted in dialect/zsh beside the measurement rather than left to look
	// like a field nobody filled in.
	//
	// This is **not** the same as a Runner nobody told who it is running as.
	// That one is still refused by name — see FieldUser — and the two used to
	// be one empty string, which is what #1451 was: a uid with no entry drew
	// nothing in both dialects, and an empty prompt component announces
	// nothing.
	NoLoginName string

	// Version and VersionFull are what FieldVersion and FieldVersionFull
	// draw: bash's `\v` is 5.3 and its `\V` is 5.3.15. The strings are the
	// dialect's own, because the version a dialect claims is part of what it
	// claims to be — it is the same number its prelude puts in BASH_VERSION,
	// and the two disagreeing would be a shell lying to one of two questions.
	Version, VersionFull string

	// OpenWords is what this dialect calls each thing the parser can still be
	// inside, for FieldOpenState to draw. A word with no entry is not drawn,
	// which is how one shell says nothing about a loop's `do`.
	OpenWords map[string]OpenWord

	// Default and DefaultContinued are what this dialect prompts with when
	// nothing has been assigned. They are read the same way an assigned value
	// is, so a default may hold codes: bash's is `\s-\v\$ `, which is how
	// it comes to say `bash-5.3$`.
	//
	// Empty means the dialect has not said, and the substrate's own `$ ` and
	// `> ` stand. It does not mean a prompt of nothing — that is a thing only
	// an assignment can ask for.
	//
	// A dialect that names them also *assigns* them, into PS1 and PS2, in an
	// interactive shell — see [PromptStyle.DefaultsFollowTheStartupFiles] for
	// when. That is what makes `[ -z "$PS1" ] && return` at the top of a
	// person's run-commands file mean what they wrote it to mean: measured
	// through a pty with no rc at all, five of the six panel columns have
	// PS1 set before the file runs and the sixth has it by the time a prompt
	// is drawn, and none of them leaves it empty. A shell that draws a
	// prompt from a value nobody can read has the shape right and the
	// parameter wrong, which is invisible to every probe that watches the
	// screen.
	Default, DefaultContinued string

	// RightPrompt and RightContinued name the parameters this dialect draws
	// against the right-hand edge of the row being typed on: the first for a
	// fresh line, the second for a continuation line. Several names are
	// spellings of one prompt, read in order, and the first one set and
	// non-empty is drawn. None means the dialect has no right prompt, which
	// is every column but zsh.
	//
	// zsh's are `RPS1` or `RPROMPT`, and `RPS2` or `RPROMPT2` at a
	// continuation. Measured 2026-10-04 through a pseudo-terminal against
	// zsh 5.9.2, either name of either pair is drawn, and the value is read
	// as PS1 is, codes and `%{ %}` included. The two names of a pair are not
	// two spellings of one stored value there — see
	// dialect/zsh/promptnames.go — and with both set the one assigned last
	// is drawn, which an order of names cannot say; that case is the only
	// one this list answers differently.
	RightPrompt, RightContinued []string

	// RightIndent names the integer parameter holding how many columns the
	// right prompt keeps clear of the right-hand edge, `ZLE_RPROMPT_INDENT`
	// in zsh. Unset, empty or unnamed is 1, and a negative value is 0 —
	// both measured against zsh 5.9.2.
	RightIndent string

	// DefaultTrace is what this dialect puts in PS4, the prefix `set -x`
	// writes in front of a traced line. Empty means the dialect has not said,
	// and the substrate's own prefix stands as the thing the tracer falls
	// back to rather than a value it wrote down.
	//
	// It is assigned whether or not there is anybody to prompt, which is the
	// whole reason it is a field of its own rather than a third column of the
	// two above: measured 2026-09-17 with nothing inherited, on `-c` and
	// under `-i` alike, every column in the panel has it set — `+ ` in bash
	// 5.3.20, ksh93u+, dash 0.5.12 and BusyBox ash 1.37.0, and `+%N:%i> ` in
	// zsh 5.9.2 — where PS1 is unset in two of them and PS2 in one.
	//
	// The value is read the same way an assigned one is, so it may hold
	// codes, and the one column whose prefix is a location spells that
	// location in its own prompt language. That is what makes the ordinary
	// idiom work:
	//
	//	PS4="$PS4"'[$LINENO] '
	//
	// which extends the prefix rather than replacing it, and which lost the
	// `+ ` entirely while the parameter was unset (#2928).
	//
	// Not exported: measured, a child of any column in the panel has no PS4
	// in its environment unless one was inherited.
	DefaultTrace string
	// TraceTakesNoEscapes reads `PS4` with expansion alone, where the prompt
	// parameters read this style's escapes as well: BusyBox ash. Measured
	// 2026-10-03 in the pinned image, `PS4='<\u|\w|\h|\e|\101|\x41|\[|\$|\\|$((1+1))> '`
	// traces `<\u|\w|\h|\e|\101|\x41|\[|$|\|2> ` — every escape written
	// back as it stands, and only what expansion does to a backslash done to
	// it — where the same codes in PS1 draw the user, the directory and the
	// rest. So the trace prefix is dash's there, and the prompt is not.
	TraceTakesNoEscapes bool
	// DefaultTraceUnderEmulation is DefaultTrace for a shell *started* in one
	// of TraceEmulations, whitespace-separated mode words. Measured
	// 2026-10-02 on zsh 5.9.2 with nothing inherited: started as `sh` or
	// `ksh`, by `--emulate` or by the name, PS4 is `+ `, and started as
	// itself or as `csh` it is `+%N:%i> `; a later `emulate` moves neither
	// (#5336).
	DefaultTraceUnderEmulation, TraceEmulations string

	// DefaultsFollowTheStartupFiles says this dialect assigns Default and
	// DefaultContinued *after* its startup files rather than before them.
	//
	// The value is the same either way and only the moment differs, which is
	// why it is a row of this table rather than an axis of Semantics: there
	// is no disagreement about whether there is a default.
	//
	// Measured through a pty, `$ENV` pointing at a file that prints
	// `${PS1+set}`, with PS1 unset in the parent. bash 5.3.15, bash 3.2.57,
	// bash under argv[0] `sh`, dash and zsh 5.9.2 all have PS1 in hand while
	// the file runs — `\s-\v\$ `, `$ ` and `%m%# ` respectively. ksh93
	// alone has it *unset* there and reads `$ ` by the time a prompt is
	// drawn, while its PS2 and PS4 are already set. So the one column that
	// waits waits only for PS1, and an rc guarding on PS1 in that shell sees
	// nothing to guard on.
	DefaultsFollowTheStartupFiles bool

	// AssignsWithNobodyToPrompt says this dialect puts PS1 and PS2 in a
	// *non*-interactive shell too, and DefaultWithNobodyToPrompt and
	// DefaultContinuedWithNobodyToPrompt are what it puts there. The two
	// values are read only when the flag is on, which is what lets a dialect
	// assign the empty string — a set-but-empty PS1 and an unset one are
	// different answers, and the guard at the top of a person's rc file is
	// written to tell them apart.
	//
	// The panel gives three answers on `-c` and on a script file alike, with
	// nothing inherited:
	//
	//	bash 5.3.15, bash 3.2.57, bash as `sh`, ksh93   PS1 unset
	//	dash                                            PS1 `$ `, PS2 `> `
	//	zsh 5.9.2                                       PS1 and PS2 set, empty
	//
	// The first row is why this is a flag rather than the default. `[ -z
	// "$PS1" ] && return` is how a real `~/.bashrc` detects that there is
	// nobody to prompt; a shell that assigned a prompt to every script would
	// have the value right and would stop the guard ever firing, which is the
	// same bug as an empty PS1 seen from the other side.
	AssignsWithNobodyToPrompt bool

	// ContinuedAssignedWithNobodyToPrompt says this dialect puts PS2 in a
	// non-interactive shell even though it leaves PS1 unset there, which is
	// one column and is why the two parameters need two answers.
	//
	// Measured 2026-09-17 on `-c` and on a script file with nothing
	// inherited: ksh93u+ has PS1 *unset* and PS2 `> `. Every other column
	// answers the pair alike, so AssignsWithNobodyToPrompt covers both for
	// them and this is read as well, never instead.
	//
	// The split used to be unrepresentable, and the answer taken was the one
	// PS1 gives — because PS1 is what a startup file guards on — which left
	// that shell's `printf '%s' "$PS2"` empty where the real one writes `> `
	// (#2928).
	ContinuedAssignedWithNobodyToPrompt bool

	// The values for that case. See AssignsWithNobodyToPrompt.
	DefaultWithNobodyToPrompt, DefaultContinuedWithNobodyToPrompt string
}

// OpenWord is what a dialect calls one thing the parser is inside.
type OpenWord struct {
	// Text is the word to draw.
	Text string

	// Replaces says this word stands in place of the one before it rather
	// than following it.
	//
	// Measured: zsh draws `if` as `if` and then, once `then` has been typed,
	// as `then` — the clause instead of the construct. An operator does not
	// do that: `true &&` inside a `then` draws `then cmdand`, both of them.
	// So it is a property of the word and not a rule about clauses.
	Replaces bool
}

// PromptOctal is how many octal digits after the escape name a byte.
//
// Two shells in this panel spell a byte that way and they read the run
// differently, so a flag would have had to be one of them. Measured 2026-09-18
// over the same eight probes, bash 5.3.20 through `${PS1@P}` and BusyBox ash
// 1.37.0 in the digest-pinned Alpine image through an interactive shell on a
// pipe:
//
//	written  bash 5.3.20       BusyBox ash 1.37.0
//	`\007`    the bell          the bell
//	`\101`    `A`               `A`
//	`\1`      the two written   01
//	`\10`     the two written   08
//	`\0101`   `A` then `1`      08 then `1`
//	`\400`    a NUL             a space then `0`
//	`\8`      the two written   `8`
type PromptOctal int

const (
	// NoOctalEscape is a dialect with no octal spelling, which is the zero
	// value: a run of digits is then whatever the table says about the first
	// of them.
	NoOctalEscape PromptOctal = iota
	// OctalExactlyThree reads three digits and nothing else — a shorter run is
	// not a shorter number, it is not a number at all and falls through to the
	// dialect's Unknown. The low byte is taken, so `\400` is a NUL.
	OctalExactlyThree
	// OctalUpToThree reads one, two or three digits, stopping before a fourth
	// and before a digit that would carry the value past 255 — which is what
	// makes `\400` a space followed by the character `0`.
	OctalUpToThree
)

// UnknownCode is what becomes of an escape whose code is not in the table.
//
// Measured with a code no shell defines: bash draws `\q` for `\q`, ksh93 draws
// `q`, and zsh draws nothing at all for `%q`. Three shells, three answers, so
// it is asked rather than assumed.
//
// The zero value keeps both characters. That is not bash's answer borrowed: a
// style with no Escape never reaches this question, so the zero value of the
// whole struct has no escape language for it to be about.
type UnknownCode int

const (
	// KeepBoth leaves the escape and its code as they were written, which is
	// what bash does.
	KeepBoth UnknownCode = iota
	// DropEscape keeps the code and drops the escape before it, which is what
	// ksh93 does — and is the whole of ksh93's language, since it has no
	// table behind it at all.
	DropEscape
	// DropBoth removes both, which is what zsh does.
	DropBoth
)

// UnknownText is what the style's Unknown draws for code, an escape in no part
// of its table. One function for the three readers that obey it — the
// prompt's drawer, the trace prefix and the walker itself — so that the three
// answers cannot drift apart.
func (st PromptStyle) UnknownText(code string) string {
	switch st.Unknown {
	case DropEscape:
		return code
	case DropBoth:
		return ""
	default: // KeepBoth
		return string(st.Escape) + code
	}
}

// PromptField is something a prompt draws that is not literal text.
//
// A field rather than a function, so that a dialect's table stays data: a map
// from letters to these can be read, compared and tested, and nothing in a
// dialect package has to know how a shell finds out its own host name.
type PromptField int

// The PromptField values. A comment that names two or more of them describes
// each one it names, and one introducing a group covers the constants under
// it.
const (
	// FieldNone draws nothing. It is the zero value so that a letter missing
	// from a table cannot quietly become something else.
	FieldNone PromptField = iota
	// FieldUser is who the shell is running as.
	FieldUser
	// FieldHost is the host name up to its first dot; FieldHostFull is all of
	// it. bash and zsh both distinguish the two.
	//
	// FieldHost counts, and the two directions are the opposite way round
	// from a path's: a positive count keeps that many dot-components from the
	// *left* and a negative one that many from the right. A host name reads
	// most-specific first where a path reads it last, so the count follows the
	// name rather than the punctuation. FieldHostFull takes no count at all.
	// See countedHostComponents.
	FieldHost
	FieldHostFull
	// FieldCwd is the working directory with the home directory written `~`
	// and FieldCwdFull is the path untouched. Both count: the argument keeps
	// that many components from the right, or — written with a minus — that
	// many from the left.
	FieldCwd
	FieldCwdFull
	// FieldCwdBase is the last component of the abbreviated path and
	// FieldCwdBaseFull the last component of the untouched one. Neither
	// counts: this is bash's `\W`, which has no numeric argument at all.
	//
	// The two differ only at the home directory itself, and there they differ
	// every time a prompt is drawn there: measured in it, bash's `\W` draws
	// `~` where the directory's own name is what the unabbreviated reading
	// gives. Two readings of one path disagreeing is what says this is two
	// fields.
	FieldCwdBase
	FieldCwdBaseFull
	// FieldCwdCounted and FieldCwdCountedFull are FieldCwd and FieldCwdFull
	// with the count defaulting to **one** instead of to the whole path:
	// zsh's `%c`/`%.` and `%C`.
	//
	// A separate pair rather than a flag on the first two, and separate from
	// FieldCwdBase as well, because all three answers are different and two
	// shells hold them at once. Measured 2026-09-12 in `/tmp`: bash's `\W`
	// draws `tmp`, and zsh's `%c` and `%C` both draw `/tmp` — because a
	// single leading component keeps the `/` in front of it, which is the
	// same rule `%1d` follows and which taking the *basename* cannot express.
	// One directory down all three agree, which is why sharing the field
	// looked right for as long as it did (#1699).
	//
	// `%Nc` for N of 1 or more is exactly `%N~`, and `%0c` is `%1c`; the only
	// thing separating `%c` from `%~` is what an absent count means.
	FieldCwdCounted
	FieldCwdCountedFull
	// FieldPrivilege says whether this is root: `#` when it is, and the
	// dialect's own character when it is not.
	FieldPrivilege
	// FieldShellName is what the shell calls itself.
	FieldShellName
	// FieldNewline is a newline, and it, FieldReturn and FieldTab are the
	// characters a prompt cannot hold literally.
	//
	// Note that FieldTab is not what bash's `\t` draws: that is the time.
	// The letters mean what the dialect's table says they mean and nothing
	// carries over from C.
	FieldNewline
	FieldReturn
	FieldTab
	// FieldTime24 and the four after it are the clock, in the shapes the
	// panel draws it. Measured rather than
	// chosen: bash's `\t` is 21:55:53, its `\T` is 09:55:56, its `\A` is
	// 21:55 and its `\@` is 09:56 PM; zsh's `%t` is " 9:56PM", padded to two
	// characters of hour, and its `%*` is 21:56:51.
	FieldTime24
	FieldTime12
	FieldTime24HM
	FieldTime12AMPM
	FieldTime12Padded
	// FieldTime24Unpadded and FieldTime24HMUnpadded are the same two clocks
	// with the hour not padded at all, which is a
	// difference between the shells rather than between the codes: measured
	// against both at six in the morning, bash's `\t` drew 06:11:40 and zsh's
	// `%*` drew 6:11:43, and bash's `\A` drew 06:11 against zsh's `%T` 6:11.
	FieldTime24Unpadded
	FieldTime24HMUnpadded
	// FieldDate is the date as bash's `\d` draws it, "Wed Sep 02", and
	// FieldDateShort as zsh's `%w` does, "Wed 2".
	FieldDate
	FieldDateShort
	// FieldDateMonthDayYear and FieldDateYearMonthDay are zsh's two numeric
	// dates, measured on the sixth of September 2026: `%W` drew 09/06/26 and
	// `%D` drew 26-09-06.
	FieldDateMonthDayYear
	FieldDateYearMonthDay
	// FieldSourceFile is the file being read: the sourced file, the script,
	// or — under `-c`, where there is no file — what the shell calls itself.
	// FieldUnitName is the *name* of the function, sourced file or script
	// being read, where FieldSourceFile stays a function's defining file.
	//
	// The two a script reaches for, and the reason this table needed them:
	// they were the whole of the four escapes this package carried before
	// there was one table, and a merge that dropped them would have turned
	// `${(%):-%x}` — the wild idiom for a file's own path — from an answer
	// into a silently dropped code.
	FieldSourceFile
	FieldUnitName
	// FieldLineNumber is the line being read, counted from the start of the
	// function, sourced file or script the reader is in — the same number a
	// diagnostic from that line carries, and the same number the trace
	// prefix that names a location writes.
	//
	// It is a row of this table because one dialect's *default* trace prefix
	// spells it: `+%N:%i> ` is what that shell's PS4 holds, so a prefix
	// drawn from the parameter and a prefix drawn from a built-in string are
	// the same text only if the code is here. Measured 2026-09-17, zsh
	// 5.9.2 over a script file: `print -P '%i'` on the first line draws `1`,
	// and on the first line of a function body draws `0` — which is the
	// offset [Runner.locationNameAndLine] already computes for the prefix
	// (#2928).
	FieldLineNumber
	// FieldFileLineNumber is the line being read counted in the *file* the
	// source-file code names, where FieldLineNumber counts from the start of
	// the unit: the two agree at a script's or a sourced file's top level and
	// part inside a function and inside `eval`. Measured 2026-10-01, zsh 5.9.2
	// over a script file: `print -P '%I:%i'` on the second line of a function
	// written on line 3 draws `4:1`, and text `eval` runs on line 17 draws
	// `18:0` on its first line and `19:1` on its second. See
	// Runner.fileLineNow.
	FieldFileLineNumber
	// FieldEscape is the escape character itself, for the table row that
	// spells it doubled.
	FieldEscape
	// FieldOpenState is what the shell is still inside, drawn in this
	// dialect's words: `for`, or `for then`, or `quote`. Empty at a prompt
	// that is not a continuation, because nothing is waiting.
	FieldOpenState
	// FieldPromptArrayElement is one element of the array the prompt-array
	// conditions read, chosen by the code's count: nought or none is the
	// first, a negative count counts from the end, and one past either end
	// draws nothing. Measured 2026-10-01 on zsh 5.9.2 with
	// `psvar=(caesar adsum jam forte)`: `%v` `%0v` `%1v` are caesar, `%4v`
	// and `%-v` and `%-1v` are forte, `%-4v` is caesar, `%5v` and `%-5v` are
	// empty — and with nothing set, empty.
	FieldPromptArrayElement
	// FieldVersion and FieldVersionFull are the version the dialect claims,
	// short and long. bash draws 5.3 for one and 5.3.15 for the other.
	FieldVersion
	FieldVersionFull
	// FieldHistoryNumber is the number the line about to be typed will have
	// in the history, and FieldCommandNumber is how many commands this
	// session has run. They look alike and are not: measured with three
	// lines already in the history file, bash drew 4 for the first and 1 for
	// the second, because the history carries over between sessions and the
	// count of commands does not.
	FieldHistoryNumber
	FieldCommandNumber
	// FieldJobCount is how many jobs the shell is looking after — 0 before a
	// background command and 1 after it, until it is reaped.
	FieldJobCount
	// FieldTerminalName is the terminal's name without its directory:
	// `ttys013` rather than `/dev/ttys013`.
	FieldTerminalName
	// FieldExitStatus is what the last command exited with, which zsh spells
	// `%?` and bash leaves to `$?` and an expansion.
	FieldExitStatus
	// FieldNonPrintingStart and FieldNonPrintingEnd bracket text that
	// instructs the terminal rather than filling any of it. bash spells them
	// `\[` and `\]`, zsh `%{` and `%}`.
	//
	// They are the most consequential rows in the table and the least visible.
	// Everything the editor does with a line — which row the cursor is on,
	// how far back a redraw has to come, whether the line wrapped at all —
	// counts from how wide the prompt is, and a color is bytes that are not a
	// column. Miscount them and every long line is drawn over itself, which
	// reads to a person as a broken shell rather than as a wrong prompt.
	//
	// Codes rather than a rule above the table for the usual reason: the
	// letters are the dialect's, and a dialect without the notion says
	// nothing and gets nothing.
	FieldNonPrintingStart
	FieldNonPrintingEnd
	// FieldCountedColumn draws nothing and occupies a column. zsh spells it
	// `%G`, and it is what a prompt uses to tell the shell that bytes the
	// markers above have hidden do reach the screen after all — measured,
	// `%G` alone leaves the text empty and the line one column along, and
	// `%{a%Gb%}`, where the markers say nothing is drawn, is one column
	// rather than none.
	//
	// A field rather than a Sequences entry because a sequence is bytes the
	// terminal reads and never a column, which is exactly the distinction
	// this code exists to cross.
	FieldCountedColumn
	// FieldShellLevel is how deep this shell is nested in others — `$SHLVL`,
	// which zsh spells `%L` in a prompt.
	//
	// The same fact [ConditionShellLevel] tests, and read the same way: the
	// *parameter*, not a count of this code's own. Measured 2026-09-27 on
	// zsh 5.9.2 with `-f`, and the second row is what settles it —
	// `SHLVL=42; print -P '%L'` draws 42, so an assignment moves the escape
	// and the escape is not counting shells for itself.
	//
	// One measured edge is not modeled, and it belongs to the parameter
	// rather than to this row: `unset SHLVL; print -P '%L'` still draws the
	// real level there, because zsh's `SHLVL` is a special parameter tied to
	// an integer the shell keeps and unsetting unbinds the name without
	// clearing the integer. Here the parameter is the only copy, so an unset
	// one draws nought — which is what [ConditionShellLevel] has always
	// answered for `%(L.…)` and is a property of the tying, not of the
	// escape.
	FieldShellLevel
	// FieldTerminalCapability is one string of the terminal's description,
	// named by its termcap code in the argument — what a code listed in
	// [PromptStyle.SequenceCapabilities] draws. The runner answers it through
	// the reader a dialect installs with [Runner.SetTerminalCapabilityReader],
	// and a runner with no reader has no answer, so the code's fixed
	// Sequences string is drawn instead.
	FieldTerminalCapability
	// FieldNearestColor is the palette index a 24-bit color, given as
	// `#rrggbb` in the argument, is written as — answered only where the
	// runner writes hex triplets that way. See Runner.SetNearestColors.
	FieldNearestColor
)

// PromptColor is which half of the screen a color code paints.
//
// The sequence itself is not asked for, because it is the terminal's answer
// rather than the dialect's: see promptcolor.go.
type PromptColor int

const (
	// Foreground is the text's own color, and the zero value so that a code
	// listed without a layer is the common one.
	Foreground PromptColor = iota
	// Background is the color behind it.
	Background
)

// PromptAttribute is one setting of the terminal's visual state, for the
// walker to keep while it draws.
//
// It has to keep one, because on this terminal there is no way to turn a
// single attribute off. Measured against zsh 5.9.2 under
// `TERM=xterm-256color`, `%b` writes `\e[0m` — select-graphic-rendition
// nought, which clears *everything*, colors included — and then writes the
// color that was in effect again, so the text after it is still red:
//
//	${(%%)'%F{red}%Bbold%b still'}
//	\e[31m \e[1m\e[31m bold \e[0m\e[31m  still
//
// Without the second half a prompt loses its color at the first bold-off,
// which a theme that writes `%b%k` between segments does on every segment.
//
// The names are the terminal's rather than a shell's, in the way
// [PromptColor] and the numbers in promptcolor.go already are: bold,
// standout and underline are terminfo's `bold`, `smso` and `smul`, and a
// second dialect with a visual language gets the machinery without saying
// any of it again.
//
// **The constants are in the order a restore writes them**, which is
// measured rather than chosen: `%U%S%F{red}%K{blue}a%b` restored
// `\e[7m\e[4m\e[31m\e[44m` — standout before underline whichever order they
// were turned on in — and `%B%S...%u` restored `\e[1m\e[7m`.
type PromptAttribute int

// The PromptAttribute values, in restore order. AttributeBold,
// AttributeStandout and AttributeUnderline are the three attributes their
// names say.
const (
	// AttributeNone is the zero value, so a [PromptVisual] that names no
	// attribute changes none. A code can still restore without owning a
	// setting of its own; nothing in the panel does, and the zero value is
	// what says so.
	AttributeNone PromptAttribute = iota
	AttributeBold
	AttributeStandout
	AttributeUnderline
	// AttributeForeground and AttributeBackground are the two [PromptColor]
	// layers, as settings to be restored. A Colors code sets its own layer
	// without being named here; these are for the codes that *clear* one,
	// which a dialect spells as a fixed sequence — zsh's `%f` is `\e[39m` —
	// and which the walker would otherwise have no way to know had cleared
	// anything.
	AttributeForeground
	AttributeBackground
)

// attributeOf is the setting a color layer occupies. The two enumerations
// are parallel by construction rather than by upkeep, which this is the
// only place that needs.
func attributeOf(layer PromptColor) PromptAttribute {
	if layer == Background {
		return AttributeBackground
	}
	return AttributeForeground
}

// PromptVisual is what one [PromptStyle.Sequences] code does to the terminal's
// visual state, for the dialects whose visual language has codes that disturb
// more than they name.
//
// A code not in [PromptStyle.Visual] is bytes and nothing more, which is what
// every code was before this and what most still are.
type PromptVisual struct {
	// Attribute is the setting this code owns. Setting it records the
	// code's own sequence as what is in effect; see Off for the other half.
	Attribute PromptAttribute

	// Off says the code clears its attribute rather than setting it.
	Off bool

	// Restores says the sequence disturbs settings other than its own, so
	// everything still in effect is written again after it — in the order
	// the [PromptAttribute] constants are in, and skipping this code's own
	// attribute, which the code has just written for itself.
	//
	// Which codes need it is measured and is not the tidy answer. Against
	// zsh 5.9.2 the four that restore are `%B`, `%b`, `%u` and `%s` —
	// bold-on and the three attribute-offs — while `%U`, `%S`, `%f`, `%k`,
	// `%F{…}` and `%K{…}` write their sequence and nothing else:
	//
	//	%F{red}%Ba   \e[31m \e[1m\e[31m a      bold-on restores
	//	%F{red}%Ua   \e[31m \e[4m a           underline-on does not
	//	%B%F{red}a%f \e[1m\e[31m a \e[39m     foreground-off does not
	//	%B%Sa%u      \e[1m\e[7m a \e[24m\e[1m\e[7m
	//
	// So it is a row of the table rather than a rule over it: a reader that
	// derived it from "this sequence turns something off" would write the
	// restore after `%f` too, and one that derived it from "this sequence
	// resets everything" would leave it off `%u`, whose `\e[24m` resets
	// nothing but the underline.
	Restores bool
}

// PromptResolver is what one code draws, for the reader that holds the facts.
//
// arg is what stood in braces after the code — a color, or a `strftime`
// format — and braced says whether there were braces at all. The two are a
// measured difference and not belt and braces: zsh draws `%D` as the plain
// date and `%D{}` as nothing, so an empty format is not the absence of one.
// A color code reads them the same way round — `%F` and `%F{}` both draw
// `\e[30m` — which is why the distinction is the resolver's to make.
//
// The second result says whether this reader has an answer at all. False is
// not an error: it is the honest half of the split this file opens with, and
// the caller decides what to do with it. A script's expansion refuses the
// escape by name; a prompt drawer falls through to the table's Unknown.
type PromptResolver func(f PromptField, arg string, braced bool) (string, bool)

// ExpandPromptStyle walks a prompt's text and draws each code in it.
//
// The one walker over the one table, called by the prompt drawer and by the
// `%` expansion flag alike — so `print -P '%F{196}red%f'` and a drawn prompt
// agree by construction rather than by two implementations staying in step.
//
// The string result is the escape the resolver had no answer for, spelled the
// way a script wrote it — `e` for a plain code and `(e` for a conditional's
// test letter — and is meaningful only when ok is false. The text returned
// with it is what had been drawn up to that point, which no caller uses and
// which is returned rather than dropped so that a caller wanting to report
// *where* in the prompt it stopped can.
//
// quantity answers the conditional's tests and may be nil for a reader with
// no answers to them; a style with no [PromptStyle.Conditional] never asks it.
func ExpandPromptStyle(
	st PromptStyle,
	text string,
	field PromptResolver,
	quantity PromptQuantityResolver,
) (string, string, bool) {
	var visual promptVisualState
	return expandPromptStyle(st, text, field, quantity, &visual)
}

// expandPromptStyle is [ExpandPromptStyle] over a visual state the caller
// keeps, which is every caller inside this package: the state is the shell's
// and outlives one rendering. See [promptVisualState].
func expandPromptStyle(
	st PromptStyle,
	text string,
	field PromptResolver,
	quantity PromptQuantityResolver,
	visual *promptVisualState,
) (string, string, bool) {
	if st.Escape == 0 || text == "" {
		return text, "", true
	}
	w := promptWalk{st: st, field: field, quantity: quantity, width: unaskedWidth, visual: *visual}
	w.walk([]rune(text))
	w.endTruncation()
	// Written back whether or not the walk was refused: what it drew before
	// the refusal has reached the terminal, so the sequences it wrote are in
	// effect either way.
	*visual = w.visual
	return w.b.String(), w.refused, w.refused == ""
}

// RenderPromptValue turns a prompt parameter's value into the text it stands
// for: the escape table over it, and parameter and command expansion over it,
// in the order this style draws them.
//
// One place rather than three, which is the point. There are three readers of
// the same value — the prompt drawer, `PS4` in front of a trace line, and
// bash's `${v@P}` — and each of them has to run *both* passes in
// [PromptStyle.ExpandBeforeEscapes]'s order. Written out per reader, a reader
// added later gets one pass, or gets both in the order its author assumed;
// this repository's recurring failure is a second helper that omits half of a
// rule the first one carries, and an ordering measured in both directions is
// exactly the kind of rule that goes missing.
//
// The style is a parameter rather than read from the runner because the
// drawer holds its own copy — a front end may draw with a table the
// interpreter was never given — and so are the resolvers, which is what the
// three readers really differ by: the drawer answers every code, a trace
// falls through to the dialect's policy for an unknown one, and a script's
// expansion refuses by name what the runner has no answer for.
//
// A refusal stops both passes. The second result is the escape that was
// refused, spelled as [ExpandPromptStyle] spells it, and the text comes back
// as it was written: there is no drawing on past an escape whose value is
// unknown, and no running a command substitution for a value that is going to
// be refused either. A reader with a resolver that answers everything never
// sees it.
//
// r may be nil, which is a value with no shell behind it: the escapes are
// drawn and nothing is expanded.
func RenderPromptValue(
	st PromptStyle,
	r *Runner,
	text string,
	field PromptResolver,
	quantity PromptQuantityResolver,
) (string, string, bool) {
	expand := func(v string) string {
		if r == nil || st.Expand == nil || !st.Expand(r) {
			return v
		}
		// Not Runner.Expand: this pass is a boundary, and a failure inside
		// it costs the rendering rather than the script. See
		// interp/promptabandon.go, which is where the one catch lives so
		// that every reader of this helper gets it.
		return r.expandPromptText(v)
	}
	escapes := func(v string) (string, string, bool) {
		visual := &promptVisualState{}
		if r != nil {
			visual = &r.promptVisual
			if r.promptPercentOff {
				// Every `%` is itself, which the walker reads `%%` as.
				v = strings.ReplaceAll(v, "%", "%%")
			}
			if r.promptBang {
				v = promptBangText(v)
			}
		}
		return expandPromptStyle(st, v, field, quantity, visual)
	}
	if st.ExpandBeforeEscapes {
		if st.ExpansionSkipsTheEscapes {
			return escapes(expandAroundTheEscapes(st, text, expand))
		}
		return escapes(expand(text))
	}
	out, code, ok := escapes(text)
	if !ok {
		return text, code, false
	}
	return expand(out), "", true
}

// expandAroundTheEscapes expands a value while keeping its escape pairs out of
// the expansion, collapsing a doubled escape as it goes.
//
// See [PromptStyle.ExpansionSkipsTheEscapes] for what was measured. The walk
// has three cases and each of them is a row of that measurement:
//
//   - An **escape pair** at the top level is written through untouched, so the
//     table reads what the value held; the escape **doubled** is written once,
//     which is the one collapse and is why `\\$HOME` expands the parameter
//     where `\$HOME` does not.
//   - A **substitution** — `$( … )`, a backquoted body, `$(( … ))` or a plain
//     `$name` — is handed to the expansion whole, because what a *command*
//     inside it does with a backslash is that command's own business:
//     measured, `$(echo \w)` draws `w` and “ `echo \w` “ draws `w`, where
//     splitting at the escape would hand the expander half a substitution and
//     refuse the value outright.
//   - An **expansion's operand** — `${ … }` — is handed over whole as well,
//     with the pairs the *expander* would otherwise read as quoting written
//     twice: measured, `${x:-\w}` draws the directory, `${x-a\wb}` draws it
//     between `a` and `b`, `${x:-\$}` draws the privilege character and
//     `${x:-\\w}` draws the directory again — so an operand reads its
//     backslashes exactly as the text around it does, and only the doubled
//     escape collapses. See protectOperandEscapes.
//
// Expanding the ordinary runs separately rather than the value as a whole is
// the point and not a shortcut: a `$` the value quoted must not be expanded,
// and the only thing that says it was quoted is the escape in front of it.
func expandAroundTheEscapes(st PromptStyle, text string, expand func(string) string) string {
	var out, run strings.Builder
	flush := func() {
		if run.Len() > 0 {
			out.WriteString(expand(run.String()))
			run.Reset()
		}
	}
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '$', '`':
			n := promptSubstitutionRun(runes, i)
			part := string(runes[i : i+n])
			if runes[i] == '$' && i+1 < len(runes) && runes[i+1] == '{' {
				part = protectOperandEscapes(st, part)
			}
			run.WriteString(part)
			i += n - 1
		case st.Escape:
			flush()
			out.WriteRune(st.Escape)
			if i+1 < len(runes) && runes[i+1] != st.Escape {
				// The code, written through so the table reads what the value
				// held. A doubled escape falls through to the next iteration
				// instead, having written one of the pair.
				out.WriteRune(runes[i+1])
			}
			i++
		default:
			run.WriteRune(runes[i])
		}
	}
	flush()
	return out.String()
}

// promptSubstitutionRun is how many runes the construct beginning at i spans —
// a backquoted body, a `$( … )`, a `$(( … ))`, a `${ … }` or a plain `$name`.
//
// Bracket depth rather than a parse: this is deciding which bytes to hand to
// the expander unbroken, and the expander is the thing that reads them
// properly. An unclosed construct runs to the end of the value, which hands
// the expander the same unclosed text the value held and lets it say so.
func promptSubstitutionRun(runes []rune, i int) int {
	if runes[i] == '`' {
		for n := i + 1; n < len(runes); n++ {
			if runes[n] == '\\' {
				n++
				continue
			}
			if runes[n] == '`' {
				return n - i + 1
			}
		}
		return len(runes) - i
	}
	if i+1 >= len(runes) {
		return 1
	}
	open, closing := '(', ')'
	if runes[i+1] == '{' {
		open, closing = '{', '}'
	} else if runes[i+1] != '(' {
		// `$name`, `$1`, `$?` and the rest: one rune of name at least, and
		// a run of them where the name is a word. Nothing in here can hold
		// an escape, so the length only has to be right enough not to eat
		// one that follows.
		n := i + 2
		for n < len(runes) && (runes[n] == '_' || isPromptNameRune(runes[n])) {
			n++
		}
		if n == i+2 {
			return 2
		}
		return n - i
	}
	depth := 0
	for n := i + 1; n < len(runes); n++ {
		switch runes[n] {
		case open:
			depth++
		case closing:
			depth--
			if depth == 0 {
				return n - i + 1
			}
		}
	}
	return len(runes) - i
}

// isPromptNameRune reports whether a rune may stand in a parameter's name.
func isPromptNameRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

// protectOperandEscapes writes an escape pair twice where the expander would
// otherwise read it as quoting, so that the pair reaches the prompt's table.
//
// Only inside an expansion's operand, and only in front of a dollar, which is
// where the two readers actually part. Measured on BusyBox ash 1.37.0, five
// operands:
//
//	${x:-\w}        the directory        the escape is not consumed
//	${x:-\$}        the privilege char   nor in front of a dollar
//	${x:-\\w}       the directory        a doubled escape still collapses
//	${x:-\\$HOME}   the home directory   …and the `$` behind it expands
//	${x:-a`+"`"+`b}      a backtick between   in front of a backquote it **is**
//
// The expander here agrees about all of those but the second, which is the
// whole of what this repairs — and the last row is why the backquote is not
// repaired with it: escaping one for the expander would leave a bare backquote
// opening a substitution that never closes.
//
// A command substitution gets none of this on purpose: what the command it
// holds does with a backslash is the command's own, and `$(echo \w)` draws
// `w` in the reference because the command printed `w`.
func protectOperandEscapes(st PromptStyle, text string) string {
	if !strings.ContainsRune(text, st.Escape) {
		return text
	}
	var b strings.Builder
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		b.WriteRune(runes[i])
		if runes[i] != st.Escape || i+1 >= len(runes) {
			continue
		}
		switch runes[i+1] {
		case st.Escape:
			// The pair the expander already collapses the way this shell
			// does. Written through, both characters.
			b.WriteRune(runes[i+1])
			i++
		case '$':
			// The pair the expander would eat. Escaped for it, so what comes
			// back out is the pair the table has to read.
			b.WriteRune(st.Escape)
			b.WriteRune(runes[i+1])
			i++
		}
	}
	return b.String()
}

// promptWalk is the walker's state: what has been drawn, and where on the
// line it has reached.
//
// The column is here rather than counted afterwards because a prompt can ask
// about it *while* it is being drawn — `%(l.…)` is "at least n columns have
// been printed on this line", and powerlevel10k's own prompt-length routine
// binary-searches on it — so the count has to be the one this walk has
// produced so far and not one taken from the finished text. Measured, and it
// is the whole reason this is a struct: `ab%2(l.T.F)cd%4(l.T.F)` draws `abTcdT`,
// so the first conditional's own output is part of what the second one counts.
type promptWalk struct {
	st       PromptStyle
	field    PromptResolver
	quantity PromptQuantityResolver
	b        strings.Builder

	// col is how many columns have been drawn on the current line, and width
	// is what the line wraps at — asked of the reader once, and lazily, so a
	// prompt with no conditional in it never asks at all.
	col   int
	width int

	// hidden is the depth of `%{ … %}`, where what is drawn occupies no
	// column: measured, `%{XY%}ab` has drawn two columns and not four.
	hidden int

	// trunc is the truncation segment open now, and zero the byte ranges of
	// the buffer drawn inside `%{ … %}`, which a truncation counts as no
	// width. See prompttruncate.go.
	trunc *promptTruncation
	zero  [][2]int

	// visual is the terminal's visual state as the shell has set it — see
	// [promptVisualState], which this walk is handed and hands back.
	visual promptVisualState

	// refused is the escape this reader had no answer for, empty until one is
	// met. It stops the walk: there is no drawing on past an escape whose
	// value is unknown, because whatever follows would be in the wrong place.
	refused string
}

// promptVisualState is the sequence currently in effect for each
// [PromptAttribute], empty where nothing is. It is what a restoring code
// writes back — see [PromptVisual.Restores].
//
// **It belongs to the shell and not to the walk.** A rendering leaves the
// terminal however its last code left it, and the next rendering restores
// from there, which is measured on zsh 5.9.2 under `TERM=xterm-256color`:
//
//	v=%F{070}; w=%b
//	print -rn -- "${(%%)v}"; print -rn -- "${(%%)w}"
//	\e[38;5;70m  \e[0m\e[38;5;70m
//
// The `%b` is alone in its own rendering and still writes the color back,
// because the `%F{070}` of the rendering before it is still in effect. Two
// separate walks each starting empty answer `\e[0m` and lose the color — and
// that is not an edge: powerlevel10k measures its own width through
// `${(%%)…}` many times per prompt, so by the time the prompt itself is drawn
// the state is never empty, and every `%b%k%F{…}` between its segments came
// out one escape short (#2113).
//
// It accumulates rather than being replaced: `%U` in one rendering and
// `%K{021}` in another are both written back by a `%b` in a third. What
// clears an entry is a code that turns that attribute off — zsh's `%f` is
// `\e[39m` and leaves the foreground with nothing to restore.
//
// A subshell's renderings do not reach the parent, which is [Runner.clone]'s
// answer already: this is a value in the struct the clone copies, so
// `(print -rn -- "${(%%)v}")` leaves the parent's state alone, as measured.
type promptVisualState [AttributeBackground + 1]string

// unaskedWidth is a width no terminal has, so that nought — which is a width
// a reader really does report, and which zsh treats as its own case — is not
// mistaken for "not asked yet".
const unaskedWidth = -1 << 30

// walk draws one run of prompt text, which is the whole of it or one arm of a
// conditional. Recursive for the arm, so that the column an arm draws is the
// same column the next conditional counts.
func (w *promptWalk) walk(runes []rune) {
	for i := 0; i < len(runes); i++ {
		if w.refused != "" {
			return
		}
		if runes[i] != w.st.Escape {
			w.draw(string(runes[i]))
			continue
		}
		if i+1 >= len(runes) {
			// An escape with nothing after it. There is no code to look up,
			// so none of the answers below applies — and the two readers
			// measured *differ* here, which is why the table decides: a
			// prompt draws the character itself and the expansion flag drops
			// it. See PromptStyle.TrailingEscapeIsDropped.
			if !w.st.TrailingEscapeIsDropped {
				w.draw(string(runes[i]))
			}
			return
		}
		// The count in front of the code, where the dialect takes it. A run
		// that reaches the end of the text has no code to be an argument to,
		// and draws nothing: measured, a bare `%2` is the empty string in zsh
		// 5.9.2, which is neither the digits nor a refusal (#1592).
		num, j := w.countAt(runes, i+1)
		if j >= len(runes) {
			return
		}
		i = j
		code := runes[i]
		if w.st.Conditional != 0 && code == w.st.Conditional {
			i = w.conditional(runes, i, num)
			continue
		}
		if w.st.Truncation && (code == '<' || code == '>') {
			i = w.truncationAt(runes, i, num)
			continue
		}
		if w.st.Conditional != 0 && code == w.st.ConditionalEnd {
			// The character that closes a conditional, written after an
			// escape, is itself — which is how an arm holds one at all.
			// Measured, and it is not only an arm's rule: `a%)b` draws `a)b`
			// wherever it stands, and the column counts it.
			w.draw(string(code))
			continue
		}
		if fld, ok := w.st.Codes[code]; ok {
			var refused bool
			if i, refused = w.fieldCode(runes, i, num, code, fld); refused {
				return
			}
			continue
		}
		if name, ok := w.st.SequenceCapabilities[code]; ok && w.capabilityCode(code, name) {
			continue
		}
		if seq, ok := w.st.Sequences[code]; ok {
			// Bytes the terminal reads rather than draws, so they are written
			// and not counted: measured, `%F{red}abc` has drawn three
			// columns.
			w.b.WriteString(seq)
			w.visualWritten(code, seq)
			continue
		}
		if layer, ok := w.st.Colors[code]; ok {
			i = w.colorCode(runes, i, num, layer)
			continue
		}
		if v, n, ok := promptOctalByte(w.st.Octal, runes, i); ok {
			// The byte itself and not the rune it names: `\\377` is one byte
			// on the wire, where writing it as a rune would be the two bytes
			// its UTF-8 spelling takes.
			w.b.WriteByte(v)
			i += n - 1
			continue
		}
		if v, n, ok := promptHexByte(w.st, runes, i); ok {
			if n > 1 {
				w.b.WriteByte(v)
			} else {
				// An `x` with nothing readable after it, which is the one
				// shell with the spelling substituting a character of its own
				// rather than falling through to Unknown.
				w.b.WriteString(w.st.HexWithNoDigits)
			}
			i += n - 1
			continue
		}
		// In no part of the table. Handed to the resolver as FieldNone —
		// "this table has no field for it" — with the code as the argument,
		// because the two readers want different things from it and both are
		// right.
		//
		// A **prompt** has to draw something, and what it draws is the
		// dialect's Unknown: bash writes both characters, ksh93 drops the
		// escape and zsh drops the pair. A **script's expansion** has no such
		// obligation and refuses the escape **by name**, which is the
		// convention that let this shell's prompt-escape surface be
		// enumerated exactly rather than guessed at — `${(%):-%q}` says
		// which escape it could not answer, where the shell it copies drops
		// it silently at status 0. A prompt quietly short of a field is the
		// kind of wrong answer nobody reports, and dropping a code because
		// the *drawer's* policy says to would have made every unbuilt escape
		// silent the moment there was one table.
		//
		// So Unknown is read by the resolver that has to obey it rather than
		// by this walker, and the refusal is read by the one that can afford
		// it.
		if w.st.Unbuilt != nil && !w.st.Unbuilt[code] {
			// No escape the reference has: what it draws is Unknown's
			// answer in every reader, a script's expansion included. See
			// PromptStyle.Unbuilt.
			w.draw(w.st.UnknownText(string(code)))
			continue
		}
		v, answered := w.field(FieldNone, string(code), false)
		if !answered {
			w.refused = string(code)
			return
		}
		w.draw(v)
	}
}

// fieldCode draws a code the table answers with a field, reading the braced
// argument after it where the code takes one. It returns where the walk goes
// on from, and true where the resolver refused the field, which ends the walk.
func (w *promptWalk) fieldCode(runes []rune, i int, num string, code rune, fld PromptField) (int, bool) {
	arg, braced := num, false
	if w.st.Formats[code] {
		var next int
		group, next, hasGroup := promptArgument(runes, i+1)
		i = next
		if hasGroup {
			arg, braced = group, true
		}
	}
	v, answered := w.field(fld, arg, braced)
	if !answered {
		w.refused = string(code)
		return i, true
	}
	switch fld {
	case FieldNonPrintingStart:
		w.hidden++
	case FieldNonPrintingEnd:
		if w.hidden > 0 {
			w.hidden--
		}
	case FieldCountedColumn:
		// Draws nothing and occupies a column, which is what it is
		// for: measured, `%G` alone leaves the text empty and puts
		// the line one column along, and `%{a%Gb%}` — where the
		// markers say nothing is drawn — is one column and not none.
		w.b.WriteString(v)
		w.cell(' ')
		return i, false
	}
	w.draw(v)
	return i, false
}

// capabilityCode writes the terminal's own string for a code, where the dialect
// draws one and the runner can read it; none at all writes nothing and
// restores nothing, measured: under `TERM=dumb`, `%F{red}%Ba` is `\e[31m` and
// `a`. False is a runner that cannot read the capability, and the walk asks
// the rest of the table.
func (w *promptWalk) capabilityCode(code rune, name string) bool {
	seq, known := w.field(FieldTerminalCapability, name, false)
	if !known {
		return false
	}
	if seq != "" {
		w.unmeasured(seq)
		if v, ok := w.st.Visual[code]; ok && v.Attribute == AttributeStandout {
			w.cookie()
		}
		w.visualWritten(code, seq)
	}
	return true
}

// colorCode writes a color code's sequence and records it as the setting in
// effect for the layer it paints. It returns where the walk goes on from.
func (w *promptWalk) colorCode(runes []rune, i int, num string, layer PromptColor) int {
	// A count in front of a color code is the index it paints, and
	// braces after it win over the count: measured, `%2F` is
	// `\e[32m`, `%30F` is `\e[38;5;30m` and `%2F{red}` is `\e[31m`.
	// The two are read here in the order the Codes branch above reads
	// them, and for the same reason — a code takes one argument, and
	// which spelling it arrived in is what the third result says.
	//
	// This branch dropped the count until #2087, so every unbraced
	// numeric color drew the *empty* argument, which colorIndex reads
	// as nought and paints black. A wrong color at status 0 with
	// nothing said.
	arg, next, braced := promptArgument(runes, i+1)
	i = next
	if !braced {
		if promptCount(num) < 0 {
			// A *negative* index is not a color out of range, it is
			// no color at all: measured, `%-2F` and `%-1F` write
			// nothing whatever — where `%F{-1}` writes the terminal's
			// default. So the two readings of the argument part
			// company here and only here, and a bare `%-F` is minus
			// one and writes nothing too.
			//
			// It still **clears the layer**, which is the half that
			// cannot be inferred from "it writes nothing" and is
			// measured on its own: `%F{red}a%-2Fb%b` restores nothing
			// after the reset, where `%F{red}ab%b` restores the red —
			// and `%K{blue}%F{red}%-2Ka%b` restores the foreground
			// alone, so it is that layer and not both. #1699.
			w.visual[attributeOf(layer)] = ""
			return i
		}
		arg = num
	}
	if arg != "" && arg[0] == '#' {
		// A 24-bit color the shell writes as a palette one instead,
		// where it does. See Runner.SetNearestColors.
		if n, near := w.field(FieldNearestColor, arg, true); near {
			arg = n
		}
	}
	seq := colorSequence(layer, arg)
	w.b.WriteString(seq)
	// A color code is the one that is always a setting: it names the
	// layer it paints, so the walker knows what is in effect without
	// the dialect saying anything. It never restores; see
	// PromptStyle.Visual.
	w.visual[attributeOf(layer)] = seq
	return i
}

// visualWritten records what a sequence did to the terminal's visual state,
// and writes back whatever it disturbed on the way.
//
// This is the whole of the restore, and it is here — in the walker both
// readers share — rather than in a second pass over the finished text,
// because the sequence to write back is the one that was in effect *at that
// point* in the walk. A pass over the result would have to parse the escapes
// back out to know, which is reading our own output to learn what we meant.
func (w *promptWalk) visualWritten(code rune, seq string) {
	v, ok := w.st.Visual[code]
	if !ok {
		return
	}
	if v.Attribute != AttributeNone {
		if v.Off {
			w.visual[v.Attribute] = ""
		} else {
			w.visual[v.Attribute] = seq
		}
	}
	if !v.Restores {
		return
	}
	for a := AttributeBold; a <= AttributeBackground; a++ {
		// Its own attribute is skipped rather than written twice: this code
		// has just written it, and measured, `%F{red}%B%Ba` is
		// `\e[31m \e[1m\e[31m \e[1m\e[31m` — one bold per `%B` and the color
		// after each, never `\e[1m\e[1m`.
		if a == v.Attribute {
			continue
		}
		if w.st.RestoreLeavesColors && (a == AttributeForeground || a == AttributeBackground) {
			continue
		}
		w.unmeasured(w.visual[a])
		if a == AttributeStandout && w.visual[a] != "" {
			w.cookie()
		}
	}
}

// cookie counts the columns a standout sequence takes on a terminal with the
// magic-cookie glitch, whose description says how many in `xmc` (termcap
// `sg`): the sequence is stored in the screen as cells of its own.
//
// Measured 2026-10-07, zsh 5.9.2 under `TERM=tvi912`, whose `xmc#1`: the
// mark `%S>%s` is padded to 76 columns where `>` is padded to 78, and
// `%S%U>%u%s` — which writes standout, underline, `>`, the underline's end,
// standout again and its end — to 75. Underline takes none, and a standout
// inside `%{ %}` takes none, being said not to be drawn.
func (w *promptWalk) cookie() {
	if w.hidden > 0 {
		return
	}
	v, _ := w.field(FieldTerminalCapability, "sg", false)
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return
	}
	for range n {
		col, _ := w.field(FieldCountedColumn, "", false)
		w.b.WriteString(col)
		w.cell(' ')
	}
}

// unmeasured writes bytes the terminal reads rather than draws, bracketed by
// the non-printing markers where a drawer puts them.
//
// A sequence out of the terminal's description is not always one a reader of
// the prompt can recognize as a sequence: hp2621's bold is `\E&dB` and its
// reset `\E&d@`, which are not CSI and have no length anybody can read off
// them, so a measurer that skips an escape and the byte after it counted
// `dB` as two columns. Measured 2026-10-07, zsh 5.9.2 under `TERM=hp2621`
// with `PS1='%B>%b '` puts the line at column 2, where this shell put it at
// 4, and pads its `%B%S%#%s%b` mark to 78 columns where this shell padded
// 72 (#6342). The markers say so instead of leaving it to be guessed: the
// drawer answers them with bytes it takes back out, and print -P with
// nothing, so what reaches the terminal is unchanged.
func (w *promptWalk) unmeasured(seq string) {
	if seq == "" {
		return
	}
	if w.hidden > 0 {
		// Inside `%{ %}` already, where a second start would end the
		// region at its own end.
		w.b.WriteString(seq)
		return
	}
	open, _ := w.field(FieldNonPrintingStart, "", false)
	shut, _ := w.field(FieldNonPrintingEnd, "", false)
	w.b.WriteString(open)
	w.b.WriteString(seq)
	w.b.WriteString(shut)
}

// draw writes text the terminal shows, and counts what it costs.
func (w *promptWalk) draw(v string) {
	if w.hidden > 0 && v != "" {
		w.zero = append(w.zero, [2]int{w.b.Len(), w.b.Len() + len(v)})
	}
	w.b.WriteString(v)
	if w.st.Conditional == 0 || w.hidden > 0 {
		// Nothing can ask about the column, or nothing drawn here reaches
		// one. Either way the arithmetic below is work with no reader.
		return
	}
	for _, r := range v {
		w.cell(r)
	}
}

// promptArgument reads the braces after a code, and says where the code
// ended.
//
// No braces is the empty argument and the code ends where it was, which is
// measured: zsh drew `%Fred` as the color for an empty argument and then the
// three letters, so the letters after an unbraced code are text.
//
// An opening brace with no closing one is the rest of the prompt, for the
// reason an unterminated anything is: there is no later text for it to be
// text of.
func promptArgument(runes []rune, i int) (string, int, bool) {
	if i >= len(runes) || runes[i] != '{' {
		return "", i - 1, false
	}
	for j := i + 1; j < len(runes); j++ {
		if runes[j] == '}' {
			return string(runes[i+1 : j]), j, true
		}
	}
	return string(runes[i+1:]), len(runes) - 1, true
}

// promptOctalByte reads a run of octal digits as the byte they name, and says
// how many runes it consumed.
//
// Named apart from transform.go's octalByte, which goes the other way: that
// one writes a byte as `\NNN` for a quoted listing, and this one reads the
// digits a prompt was written with.
//
// See [PromptOctal] for the two measured readings of "a run".
func promptOctalByte(mode PromptOctal, runes []rune, i int) (byte, int, bool) {
	switch mode {
	case OctalExactlyThree:
		if i+2 >= len(runes) {
			return 0, 0, false
		}
		acc := 0
		for _, r := range runes[i : i+3] {
			if r < '0' || r > '7' {
				return 0, 0, false
			}
			acc = acc*8 + int(r-'0')
		}
		return byte(acc), 3, true
	case OctalUpToThree:
		acc, n := 0, 0
		for n < 3 && i+n < len(runes) {
			r := runes[i+n]
			if r < '0' || r > '7' || acc*8+int(r-'0') > 255 {
				break
			}
			acc = acc*8 + int(r-'0')
			n++
		}
		if n == 0 {
			return 0, 0, false
		}
		return byte(acc), n, true
	}
	return 0, 0, false
}

// promptHexByte reads `x` and one or two hexadecimal digits as the byte they
// name, and says how many runes it consumed.
//
// A run of one is read, so `\x4` is 04. A run of *none* is consumed too — one
// rune, the `x` — and reported with n == 1, because the shell that has the
// spelling draws a substitute for it rather than leaving the escape to
// Unknown. See [PromptStyle.HexWithNoDigits].
func promptHexByte(st PromptStyle, runes []rune, i int) (byte, int, bool) {
	if !st.Hex || i >= len(runes) || runes[i] != 'x' {
		return 0, 0, false
	}
	acc, digits := 0, 0
	for digits < 2 && i+1+digits < len(runes) {
		r := runes[i+1+digits]
		if r > 0x7f || !isHexDigit(byte(r)) {
			break
		}
		acc = acc*16 + hexValue(byte(r))
		digits++
	}
	return byte(acc), digits + 1, true
}

// What a prompt's color code writes to the terminal.
//
// The dialect says which half of the screen its code paints and what was
// written in the braces; everything below is the terminal's own arithmetic —
// the select-graphic-rendition parameters, where 30 to 37 are the eight
// foreground colors, 90 to 97 their bright halves, 39 the default, `38;5;n`
// the 256-color extension and `38;2;r;g;b` the direct-color one. Those
// numbers belong to the terminal in the same way the cell widths in
// repl/cellwidth.go do, so a second dialect with a color code gets them
// without saying them again.
//
// Measured against zsh 5.9.2, `TERM=xterm-256color`, 93 arguments in both
// layers — the whole grid is in interp/promptcolor_test.go and the rule it
// yields is in colorIndex below.
//
// **One thing here is deliberately not the shell's answer, and it is
// recorded rather than matched: the count of colors the *terminal* claims.**
// Measured, `%F{9}` is `\e[91m` under `TERM=xterm-256color` and `\e[39m` —
// the default — under `TERM=xterm`, which reports eight; `%F{200}` is
// `\e[38;5;200m` and `\e[39m` the same way round. So an index above seven is
// answered by asking terminfo how many colors there are, and below eight it
// is not. This models the 256-color terminal unconditionally, which is what
// every terminal a person runs this in reports, and it is the wrong answer
// on a genuinely eight-color one. Matching it means reading terminfo, which
// is a capability database rather than a shell behavior and is a seam this
// substrate has not got — the `#rrggbb` form below is the evidence that the
// two questions are separate, since it draws the same direct-color sequence
// under *every* TERM including `dumb`.
func colorSequence(layer PromptColor, arg string) string {
	if arg != "" && arg[0] == '#' {
		if rgb, ok := directColor(arg); ok {
			// The direct-color form, which is its own answer rather than an
			// index into anything: `%F{#ff8800}` drew `\e[38;2;255;136;0m`
			// and `%K{#ff8800}` drew `\e[48;2;…`, and both did so under
			// every TERM measured.
			return "\x1b[" + strconv.Itoa(colorExtended(layer)) + ";2;" +
				strconv.Itoa(rgb[0]) + ";" + strconv.Itoa(rgb[1]) + ";" +
				strconv.Itoa(rgb[2]) + "m"
		}
		// A `#` that is not that form splits two ways, and the split is
		// measured rather than tidy: a run of hex digits that *starts* badly
		// is no number at all and comes to nought, which is the first color
		// — `%F{#}`, `%F{#g}` and `%F{#ggg}` all drew `\e[30m`. A run that
		// starts well and is the wrong length or ends badly is a malformed
		// number, and that is the default — `%F{#0}`, `%F{#0000}` and
		// `%F{#00g}` drew `\e[39m`.
		if len(arg) > 1 && isHexDigit(arg[1]) {
			return sgr(defaultColor(layer))
		}
		return sgr(colorBase(layer))
	}
	n, ok := colorIndex(arg)
	if !ok {
		// Anything the names and the number range both refuse is the
		// terminal's default. Measured: `%F{bogus}`, `%F{Red}` — the names are
		// lower case and only lower case — `%F{256}` and `%F{-1}` all drew
		// `\e[39m`, which is the same answer `%f` gives.
		return sgr(defaultColor(layer))
	}
	switch {
	case n < 8:
		return sgr(colorBase(layer) + n)
	case n < 16:
		// The bright half, which is its own run of parameters rather than a
		// modifier on the first eight.
		return sgr(colorBright(layer) + n - 8)
	default:
		return "\x1b[" + strconv.Itoa(colorExtended(layer)) + ";5;" + strconv.Itoa(n) + "m"
	}
}

// directColor reads the `#rrggbb` and `#rgb` forms, and reports whether the
// argument was one at all.
//
// Three hex digits or six, and each of the three doubled in the short form:
// `%F{#fff}` drew `38;2;255;255;255` and `%F{#abc}` drew `38;2;170;187;204`.
// No other length is one — `#0`, `#00`, `#0000`, `#f`, `#ff`, `#ffff` and
// `#fffff` all drew the plain default — and the case of the letters does not
// matter, since `#FF8800` and `#ff8800` drew the same bytes.
//
// The second result is false for an argument that is not this form, which
// includes a `#` whose digits are not hex at all: `%F{#ggg}` and `%F{#}` drew
// `\e[30m`, the *first* color, where `%F{#00g}` drew the default. That split
// is measured and is the reason this counts the leading hex digits rather
// than only checking the length — a run that starts badly is no number, and
// falls to colorIndex's reading of a string with no digits in it, which is
// nought. A run that starts well and ends badly is a malformed number, and
// that is the default.
// isHexDigit and hexValue are builtin.go's, shared rather than written twice:
// `$'\x41'` and `%F{#ff8800}` read the same digits.
func directColor(arg string) ([3]int, bool) {
	if arg == "" || arg[0] != '#' {
		return [3]int{}, false
	}
	h := arg[1:]
	digits := 0
	for digits < len(h) && isHexDigit(h[digits]) {
		digits++
	}
	if digits != len(h) || (digits != 3 && digits != 6) {
		return [3]int{}, false
	}
	var rgb [3]int
	for i := range rgb {
		if digits == 3 {
			// Each digit doubled, which is the usual reading and is what was
			// measured: `#f` in a channel is 255 and not 15.
			v := hexValue(h[i])
			rgb[i] = v*16 + v
			continue
		}
		rgb[i] = hexValue(h[2*i])*16 + hexValue(h[2*i+1])
	}
	return rgb, true
}

// colorIndex reads an argument that is not the direct-color form as an index
// into the terminal's palette, and reports whether it is one at all.
//
// The rule, derived from 93 measured arguments in both layers rather than
// guessed at, and it is three readings rather than one:
//
//	#…       the direct-color form and its two malformed readings, all three
//	         answered by colorSequence before this is called.
//	a letter a *name*, matched by prefix.
//	anything the digits at the front of it, and nought where there are none.
//
// The middle one is the surprise and it is measured twice over: `%F{re}` drew
// red and `%F{b}` drew *black* rather than being ambiguous with blue, so a
// prefix matches the first of the eight in the order the terminal numbers
// them. The name ends at the first character that is not a letter — `%F{red,}`,
// `%F{red bold}` and `%F{red;bold}` all drew red — and a run of letters that
// is not a prefix of any of them is the default, which is why `%F{bogus}`,
// `%F{grey}` and `%F{x9}` draw no color while `%F{,red}` draws black.
//
// The last reading is C's `strtol` and is measured as such: leading
// whitespace is skipped (`%F{  9}` is 9), a sign is taken (`%F{+9}` is 9),
// trailing junk is ignored (`%F{9x}` is 9 and `%F{1red}` is 1), and a string
// with no digits at the front is nought rather than an error — which is what
// makes `%F{-}`, `%F{,}`, `%F{ }`, `%F{0x9}` and `%F{ red }` all draw the
// first color. Out of the range 0 to 255 is the default: `%F{256}` and
// `%F{-1}` drew `\e[39m`.
func colorIndex(arg string) (int, bool) {
	if arg != "" && isLetter(arg[0]) {
		return colorNamed(arg)
	}
	n, ok := decimalAtTheFront(arg)
	if !ok || n < 0 || n >= TerminalColors {
		return 0, false
	}
	return n, true
}

// TerminalColors is how many colors this shell's own color codes can name:
// the indices 0 to 255, which colorIndex above accepts and colorSequence
// paints.
//
// Exported because it is the answer to a question a script can ask directly.
// `$terminfo[colors]` and `$termcap[Co]` are that question — a prompt reads
// one of them and picks a palette by it — and the count they report has to be
// the count this shell will actually paint, or a theme takes the 256-color
// branch on a shell whose `%F{200}` draws the default. One constant, read by
// the renderer and by the capability alike, rather than a second `256`
// somewhere that agrees today.
//
// It is deliberately **not** the terminal's own count, and the note above
// colorSequence is where that choice is recorded: measured, real zsh answers
// 8 under `TERM=xterm` and nothing at all under `TERM=dumb`, because it reads
// terminfo. This shell paints the 256-color sequences under every TERM
// including `dumb`, so 256 is what it has to report — the number is a fact
// about this shell, arrived at honestly, rather than a claim about the
// screen.
const TerminalColors = 256

// colorNamed matches a run of letters against the eight names by prefix, the
// first in the terminal's own numbering winning an ambiguous one.
func colorNamed(arg string) (int, bool) {
	end := 0
	for end < len(arg) && isLetter(arg[end]) {
		end++
	}
	name := arg[:end]
	for i, full := range colorNames {
		if strings.HasPrefix(full, name) {
			return i, true
		}
	}
	return 0, false
}

// colorNames is the eight the terminal names, in the order it numbers them.
//
// A slice and not a map, because the order decides an ambiguous prefix:
// `%F{b}` drew black and not blue.
var colorNames = [8]string{
	"black", "red", "green", "yellow",
	"blue", "magenta", "cyan", "white",
}

// decimalAtTheFront reads the number a C `strtol` would: leading whitespace,
// an optional sign, then digits, and whatever follows is ignored.
//
// The second result is false only for an overflow that cannot be a color
// anyway. No digits at all is nought and *true*, which is measured — see
// colorIndex — and is the one place this differs from every other numeric
// reading in this package.
func decimalAtTheFront(arg string) (int, bool) {
	i := 0
	for i < len(arg) && (arg[i] == ' ' || arg[i] == '\t' || arg[i] == '\n') {
		i++
	}
	sign := 1
	if i < len(arg) && (arg[i] == '+' || arg[i] == '-') {
		if arg[i] == '-' {
			sign = -1
		}
		i++
	}
	n := 0
	for i < len(arg) && arg[i] >= '0' && arg[i] <= '9' {
		n = n*10 + int(arg[i]-'0')
		if n > 1<<20 {
			// Far past any color, and stopping here keeps the loop from
			// overflowing on a long run of digits.
			return 0, false
		}
		i++
	}
	return sign * n, true
}

func colorBase(layer PromptColor) int {
	if layer == Background {
		return 40
	}
	return 30
}

func colorBright(layer PromptColor) int {
	if layer == Background {
		return 100
	}
	return 90
}

func colorExtended(layer PromptColor) int {
	if layer == Background {
		return 48
	}
	return 38
}

func defaultColor(layer PromptColor) int {
	if layer == Background {
		return 49
	}
	return 39
}

func sgr(n int) string { return "\x1b[" + strconv.Itoa(n) + "m" }

// promptField is this reader's half of the split: what a Runner can answer
// about a prompt code, and what it refuses by name.
//
// A Runner holds a working directory, a status, a job table, a clock and the
// file it is reading, so it answers those. It does not hold a session: there
// is no history to number, no terminal to name, and nothing open in a script
// that has already parsed. Those are refused, not guessed — a prompt quietly
// short of a field is the kind of wrong answer nobody reports, which is the
// reason the by-name refusal was the whole of this package's answer before
// there was one table.
//
// Three answers here differ from the drawer's on purpose, and each is
// measured against real zsh:
//
//	%_       the open state, which is empty in a script — `print -P '%_'` is
//	         empty, and the drawer names the construct being continued.
//	%{ %}    nothing at all — `print -P '%{X%}'` is `X` — where the drawer
//	         needs its width markers there.
//	newline  `\n`, where a prompt drawn in raw mode needs `\r\n` with it.
//
// askPromptUser is the login name, asked of whoever carried it in, and whether
// anybody carried one in at all.
//
// One accessor rather than a nil check at each use, because a reader that
// forgot the check would panic on every runner nobody told, which is most of
// them.
//
// **The two empties are told apart, and that is the whole of #1451.** They used
// to be one string: a Runner nobody told and a uid the password database has no
// entry for both answered `""`, and the caller refused on the string without
// having to know which it met. They want different answers — the first is a
// gap in how this Runner was set up and is still refused by name, the second is
// a real state of a real machine and is the dialect's own word for it — so the
// second result says which, and only the caller decides what either means.
func (r *Runner) askPromptUser() (string, bool) {
	if r.promptUser == nil {
		return "", false
	}
	return r.promptUser(), true
}

// askPromptHost is the machine's name, asked the same way and for the same
// reason.
func (r *Runner) askPromptHost() string {
	if r.promptHost == nil {
		return ""
	}
	return r.promptHost()
}

// promptHostName is what `%m` and `%M` report the machine to be, and whether
// this runner has any idea at all.
//
// Two sources and not one, because the dialects measure differently. bash
// carries the answer in — `\h` is the system's name however `$HOSTNAME` is
// set — and a Runner nobody carried one into refuses the escape by name. zsh
// reads a *parameter*, so the answer is looked up on every draw and an empty
// one is a real answer rather than a gap: measured 2026-09-13 on zsh 5.9.2,
// `unset HOST; print -rP "[%m]"` writes `[]` and reports 0, where a Runner
// with no host at all says the escape is not implemented.
func (r *Runner) promptHostName() (string, bool) {
	if r.promptHostParam != "" {
		return r.promptVar(r.promptHostParam), true
	}
	full := r.askPromptHost()
	return full, full != ""
}

// arg is the braces after the code, for the Formats entries.
func (r *Runner) promptField(f PromptField, arg string, braced bool) (string, bool) {
	st := r.promptStyle
	switch f {
	case FieldNearestColor:
		colors := r.NearestColors()
		if colors == 0 {
			return "", false
		}
		if rgb, ok := directColor(arg); ok {
			if n, ok := NearestColor(colors, rgb[0], rgb[1], rgb[2]); ok {
				return strconv.Itoa(n), true
			}
			// A terminal neither palette fits: the channel's default,
			// measured — `%F{#ff0000}` is `ESC[39m` under TERM=xterm.
			return "-1", true
		}
		return "", false
	case FieldTerminalCapability:
		if r.terminalCapability == nil {
			return "", false
		}
		return r.terminalCapability(r, arg), true
	case FieldEscape:
		return string(st.Escape), true
	case FieldUser:
		// Answered only where somebody told this runner who that is
		// (SetPromptUser); a runner nobody told refuses it with the rest
		// rather than expanding to nothing, which would be a wrong answer
		// wearing a success.
		name, told := r.askPromptUser()
		if !told {
			return "", false
		}
		if name == "" {
			// Told, and the system had no answer — a uid with no
			// password-database entry. That is a fact about the machine
			// rather than a gap in this Runner, and what to draw for it is
			// the dialect's: bash says so in words and zsh says nothing.
			// #1451.
			return st.NoLoginName, true
		}
		return name, true
	case FieldHost:
		full, told := r.promptHostName()
		return countedHostComponents(full, arg), told
	case FieldHostFull:
		// No count: `%1M`, `%2M` and `%-1M` are all the whole name, measured
		// in the same run as the FieldHost table. arg is dropped on purpose.
		full, told := r.promptHostName()
		return full, told
	case FieldCwd:
		return countedComponents(r.abbreviatedDirectory(r.promptCwd(st)), arg, 0), true
	case FieldCwdFull:
		return countedComponents(r.promptCwd(st), arg, 0), true
	case FieldCwdBase:
		return lastPathComponent(r.abbreviatedDirectory(r.promptCwd(st)), st), true
	case FieldCwdBaseFull:
		return lastPathComponent(r.promptCwd(st), st), true
	case FieldCwdCounted:
		return countedComponents(r.abbreviatedDirectory(r.promptCwd(st)), arg, 1), true
	case FieldCwdCountedFull:
		return countedComponents(r.promptCwd(st), arg, 1), true
	case FieldPrivilege:
		// A read of the process's identity, which is the class AGENTS.md's forbidigo note
		// blesses beside `$$` and `$UID`: nothing a script does changes it,
		// and two Runners in one program genuinely share it.
		if os.Geteuid() == 0 {
			return "#", true
		}
		return st.Privilege, true
	case FieldShellName:
		return path.Base(r.name()), true
	case FieldNewline:
		return "\n", true
	case FieldReturn:
		return "\r", true
	case FieldTab:
		return "\t", true
	case FieldSourceFile:
		// Counted the way the directory's codes are: measured 2026-10-02 on
		// zsh 5.9.2, `%1x` in a file read as /a/b/px.zsh is `px.zsh` and
		// `%2x` is `b/px.zsh` (#5148).
		if fl := r.currentFile(); fl != "" {
			return countedComponents(fl, arg, 0), true
		}
		return r.name(), true
	case FieldUnitName:
		return r.promptUnitName(), true
	case FieldLineNumber:
		// The same reader the location-naming trace prefix uses, so a PS4
		// holding this code draws what the built-in prefix draws. A function
		// counts, which is what the true is: the number is an offset into
		// the body there.
		_, line, _ := r.locationNameAndLine(true)
		if line < 0 {
			line = 0
		}
		return itoa(line), true
	case FieldFileLineNumber:
		return itoa(r.fileLineNow()), true
	case FieldPromptArrayElement:
		elems, _ := r.GetArray(promptArray)
		n := promptCount(arg)
		switch {
		case n == 0:
			n = 1
		case n < 0:
			n = len(elems) + n + 1
		}
		if n < 1 || n > len(elems) {
			return "", true
		}
		return elems[n-1], true
	case FieldOpenState:
		// Nothing is open to the parser — a script that reached an expansion
		// has parsed — so what is drawn is what the running command is
		// inside. See openruntime.go.
		return r.openRuntimeText(st.OpenWords), true
	case FieldVersion:
		return st.Version, st.Version != ""
	case FieldVersionFull:
		return st.VersionFull, st.VersionFull != ""
	case FieldJobCount:
		n := 0
		for _, j := range r.Jobs() {
			if !j.Finished() {
				n++
			}
		}
		return itoa(n), true
	case FieldExitStatus:
		return itoa(r.ExitStatus()), true
	case FieldShellLevel:
		// Through promptNumber and back, rather than the parameter's own
		// text: it is the one reader [ConditionShellLevel] uses for the same
		// fact, so a value the shell would not count as a number draws
		// nought in both places instead of being written out in one of them.
		return itoa(promptNumber(r.promptVar("SHLVL"))), true
	case FieldHistoryNumber:
		// The list is a fact a Runner has — a script can fill it with `fc
		// -R` or `history -r` — so this is answered where the dialect said
		// how to count it, and refused with the rest where nobody did. The
		// arithmetic is the dialect's because the two shells count from
		// different ends of it; see SetPromptHistoryNumber.
		if r.histPromptNumber == nil {
			return "", false
		}
		return itoa(r.histPromptNumber(r)), true
	case FieldNonPrintingStart, FieldNonPrintingEnd:
		// Nothing, measured: `print -P '%{X%}'` is `X` and neither marker
		// reaches the output. The drawer puts its width markers here instead.
		return "", true
	case FieldCountedColumn:
		// Nothing either, and both readers agree: what this code is for is
		// the *column* it occupies, which the walker counts rather than the
		// resolver. Measured, `${(%):-a%Gb}` is `ab`.
		return "", true
	}
	if v, ok := r.promptClockField(f, arg, braced); ok {
		return v, true
	}
	// The session's own facts, which a Runner has not got: how many commands
	// this session has run, and the terminal's name. Refused by name rather
	// than answered with a plausible zero.
	return "", false
}

// promptQuantity is this reader's half of the conditional's split: what a
// Runner can count, and what it refuses by name.
//
// The same line the fields are split along, and drawn from the same state —
// a Runner holds a status, a job table, a working directory, a clock and its
// own variables, so it answers those. The one refusal is the eval depth:
// `%(e.…)` counts the function calls and evals an expansion is inside, and
// this shell's frames are not that count — an `eval` adds to zsh's depth and
// nothing to the frames here, so an answer taken from them would be right
// for a function and wrong for the construct the letter is mostly used with.
// A drawer answers it as nought, which is not a guess: nothing is running
// while a prompt is drawn.
//
// The number is what the condition counts and never the answer; the
// comparison belongs to the condition and is made by the walker. See
// [PromptQuantityResolver].
func (r *Runner) promptQuantity(c PromptCondition, n int) (int, bool) {
	switch c {
	case ConditionExitStatus:
		return r.ExitStatus(), true
	case ConditionJobs:
		live := 0
		for _, j := range r.Jobs() {
			if !j.Finished() {
				live++
			}
		}
		return live, true
	case ConditionEffectiveUser:
		// A read of the process's identity, which is the class AGENTS.md's forbidigo note
		// blesses beside `$$` and `$UID`: nothing a script does changes it,
		// and two Runners in one program genuinely share it.
		return os.Geteuid(), true
	case ConditionEffectiveGroup:
		return os.Getegid(), true
	case ConditionPrivileged:
		// Root, which is the reading every measurement taken as an ordinary
		// user agrees with and none of them can tell from another: `%(!.…)`
		// answered `F` with the shell's own privileged option both off and
		// on, so it is not that option, and it ignores the count where
		// `%(#.…)` compares against it. What is left is the identity, and
		// this shell reads it the way FieldPrivilege does.
		if os.Geteuid() == 0 {
			return 1, true
		}
		return 0, true
	case ConditionShellLevel:
		return promptNumber(r.promptVar("SHLVL")), true
	case ConditionSeconds:
		return promptNumber(r.promptVar("SECONDS")), true
	case ConditionLineWidth:
		// The shell's own COLUMNS rather than the terminal's, which is what
		// makes powerlevel10k's prompt-length routine work at all: it sets
		// `local -i COLUMNS=1024` and measures inside that.
		return promptNumber(r.promptVar("COLUMNS")), true
	case ConditionOpenConstructs:
		// Nothing is open: a script that reached an expansion has parsed.
		// The same answer FieldOpenState gives, and measured the same way —
		// every count above nought answers `F` in a script.
		return 0, true
	case ConditionPromptArrayCount:
		elems, _ := r.GetArray(promptArray)
		return len(elems), true
	case ConditionPromptArrayElement:
		elems, _ := r.GetArray(promptArray)
		if n < 0 {
			n = -n
		}
		if n == 0 {
			// A count of nought names the first element, measured: with
			// `psvar=(a b '')` a bare `%(V.…)` answers `T` and it answers
			// `F` with the array empty.
			n = 1
		}
		if n > len(elems) || elems[n-1] == "" {
			return 0, true
		}
		return 1, true
	case ConditionCwdComponents:
		return pathComponents(r.promptCwd(r.promptStyle)), true
	case ConditionCwdComponentsHome:
		return pathComponents(r.abbreviatedDirectory(r.promptCwd(r.promptStyle))), true
	}
	if v, ok := promptClockQuantity(c, r.promptNow()); ok {
		return v, true
	}
	return 0, false
}

// promptArray is the name of the array `%(v.…)` and `%(V.…)` ask about.
//
// A constant here rather than a field on the style because it is the one
// thing about these two conditions that is not the shell's state: the array
// is *named* in the dialect that has the letters, and a dialect without them
// never reaches this. It is spelled the way the shell that has it spells it,
// and the tie between that name and its scalar is the dialect's own.
const promptArray = "psvar"

// promptClockQuantity is the conditions drawn from the clock, through
// Runner.Now so that an embedder who pinned the clock pinned these too.
//
// Measured on the tenth of September 2026 at 11:09 on a Thursday: the month
// answered a count of 8 and not 9, which is the months already gone rather
// than the month's number, and the day of the week answered 4 with Sunday as
// nought.
func promptClockQuantity(c PromptCondition, now time.Time) (int, bool) {
	switch c {
	case ConditionMonth:
		return int(now.Month()) - 1, true
	case ConditionDayOfMonth:
		return now.Day(), true
	case ConditionHour:
		return now.Hour(), true
	case ConditionMinute:
		return now.Minute(), true
	case ConditionDayOfWeek:
		return int(now.Weekday()), true
	}
	return 0, false
}

// promptNumber reads one of the shell's variables as a count, and nothing at
// all as nought.
//
// Lenient on purpose: `COLUMNS` and `SECONDS` are the shell's to assign and a
// script may have put anything in them. Measured, zsh reads a `COLUMNS` that
// is not a number as nought — `COLUMNS=abc` behaves exactly as `COLUMNS=0`
// does.
func promptNumber(v string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	return n
}

// pathComponents counts the parts of a path, with the home directory's `~`
// as one of them.
//
// Measured: `/` has none, `/tmp/a/b/c` has four, `/Users/bhamilton` has two
// and `~` on its own has one — so the marker is a component where the
// leading slash is not, which is the same asymmetry trailingComponents was
// measured to have.
func pathComponents(dir string) int {
	n := 0
	for _, part := range strings.Split(dir, "/") {
		if part != "" {
			n++
		}
	}
	return n
}

// promptClockField is the codes drawn from the clock, through Runner.Now so
// that an embedder who pinned the clock pinned these too.
//
// The braces after a Formats code are a `strftime` format and replace the
// shape the code would otherwise draw: measured through a pty, `%D` is
// `26-09-07`, `%D{%H:%M}` is `04:25` and `%D{}` is nothing — so the braces
// being *there* is the question and not what is in them.
func (r *Runner) promptClockField(f PromptField, arg string, braced bool) (string, bool) {
	layout := ""
	switch f {
	case FieldTime24:
		layout = "15:04:05"
	case FieldTime12:
		layout = "03:04:05"
	case FieldTime24HM:
		layout = "15:04"
	case FieldTime12AMPM:
		layout = "03:04 PM"
	case FieldTime12Padded, FieldTime24Unpadded, FieldTime24HMUnpadded:
	case FieldDate:
		layout = "Mon Jan 02"
	case FieldDateShort:
		layout = "Mon 2"
	case FieldDateMonthDayYear:
		layout = "01/02/06"
	case FieldDateYearMonthDay:
		layout = "06-01-02"
	default:
		return "", false
	}
	now := r.promptNow()
	if braced {
		// The braces replace the shape the code would otherwise draw, and an
		// empty format is a format: measured, `%D` is `26-09-07` and `%D{}`
		// is nothing at all, which is what strftime of an empty format
		// answers anyway.
		if format := r.promptStyle.ClockFormat; format != nil {
			return format(arg, now), true
		}
		return strftime(arg, now), true
	}
	switch f {
	case FieldTime12Padded:
		return padHourWithASpace(now.Format("3:04PM")), true
	case FieldTime24Unpadded:
		return strings.TrimPrefix(now.Format("15:04:05"), "0"), true
	case FieldTime24HMUnpadded:
		return strings.TrimPrefix(now.Format("15:04"), "0"), true
	}
	return now.Format(layout), true
}

// padHourWithASpace is what zsh's `%t` does to an hour below ten: a space
// rather than a zero, so nine o'clock is " 9:56PM" and ten is "10:08PM".
// Go's layouts have no space-padded hour — `_` pads a day and nothing else.
func padHourWithASpace(clock string) string {
	if len(clock) > 1 && clock[1] == ':' {
		return " " + clock
	}
	return clock
}

// promptVar reads one of the shell's own variables, and the shell's rather
// than the process's: a session that assigned PWD or HOME meant it, and
// asking the operating system instead would answer about a different shell.
func (r *Runner) promptVar(name string) string {
	if v, ok := r.GetVar(name); ok {
		return v
	}
	return ""
}

// lastPathComponent is the final component of a path, and nothing at all for
// no path — where path.Base answers `.`, which is a directory and not the
// absence of one.
func lastPathComponent(dir string, st PromptStyle) string {
	if dir == "" {
		return ""
	}
	if st.CwdBaseAtRootIsEmpty && dir == "/" {
		// The text after the last slash, which is nothing — see
		// PromptStyle.CwdBaseAtRootIsEmpty for the pair this was measured on.
		return ""
	}
	return path.Base(dir)
}

// abbreviateHome writes the home directory as `~`, and is the whole of the
// answer in every dialect but one.
func abbreviateHome(dir, home string) string {
	return abbreviatedAgainst(dir, home, "~")
}

// abbreviatedDirectory is how a prompt writes a directory: the home directory
// as `~`, and — in the one shell that has the table — a *named* directory as
// `~name`.
//
// Measured on zsh 5.9.2, 2026-09-26, with `hash -d` filling the table:
//
//	table                       directory   drawn
//	jd=<nd>                     <nd>        ~jd
//	jd=<nd>                     <nd>/a/b    ~jd/a/b
//	(none)                      <nd>/a/b    the path
//	jd=<nd>, ab=<nd>/a          <nd>/a/b    ~ab/b
//	xxxxx=<nd>/a, y=<nd>        <nd>/a/b    ~y/a/b
//	HOME=<nd>, x=<nd>/a         <nd>/a/b    ~x/b
//	HOME=<nd>, longname=<nd>/a  <nd>/a/b    ~/a/b
//	HOME=<nd>, ab=<nd>/a        <nd>/a/b    ~/a/b
//	z1=<nd>, a1=<nd>            <nd>/a      ~a1/a
//	a1=<nd>, z1=<nd>            <nd>/a      ~a1/a
//
// The control is the third row, which is the same lines with the table left
// empty and draws the path in both shells.
//
// So the winner is **the candidate that draws the shortest string**, not the
// longest matching value: rows five and seven each have a longer match losing
// to a shorter one because the name it would be written under is longer. Rows
// eight and nine say what a tie does — `~/a/b` and `~ab/b` are both five
// characters and the home wins, and two names of equal length go to the
// alphabetically first one whichever was written first, which is why the
// names are walked in sorted order.
//
// **The lookup is the dialect's and needs no axis, because the table is
// empty everywhere else by construction**: only `hash -d` fills it and only
// one dialect has that spelling. The falsifiable half of that claim is that
// this function is the one the other four reach, and it returns
// abbreviateHome's answer for an empty table.
func (r *Runner) abbreviatedDirectory(dir string) string {
	drawn := abbreviateHome(dir, r.promptVar("HOME"))
	// Whether anything has shortened it yet, which decides what a *tie* does
	// and is the one thing a length comparison alone cannot say. Measured
	// 2026-09-26 on zsh 5.9.2, with `HOME` somewhere else entirely:
	//
	//	hash -d foo=/tmp;    print -D /tmp/x    ~foo/x    both six characters
	//	hash -d foo=/tmp;    print -D /tmp      ~foo      both four
	//	hash -d xyzw=/us;    print -D /us/q     /us/q     seven against five
	//
	// So a name ties with the *unshortened path* and wins, and loses to it
	// when it would draw more — which is the same "shortest string" rule the
	// table above records, with the path itself as the candidate of last
	// resort rather than as an incumbent that holds a draw. It still loses a
	// tie to the home and to an earlier name, which are rows eight to ten up
	// there, so the two comparisons are not one.
	shortened := drawn != dir
	for _, name := range r.namedDirNames() {
		against, ok := r.namedDir(name)
		if !ok {
			continue
		}
		under := abbreviatedAgainst(dir, against, "~"+name)
		if under == dir {
			// This name is no directory of the path at all.
			continue
		}
		if len(under) < len(drawn) || (!shortened && len(under) == len(drawn)) {
			drawn, shortened = under, true
		}
	}
	// A function's own name for a leading part of the path is weighed by how
	// much of the path it claims, not by how short it draws — see
	// dynamicdir.go for the rows: it beats a named directory that claims no
	// more, and loses to the home on a tie.
	if under, claimed, ok := r.dynamicDirectoryPrefix(dir); ok {
		static := 0
		if shortened {
			static = len(dir) - len(drawnTail(drawn))
		}
		home := shortened && (drawn == "~" || strings.HasPrefix(drawn, "~/"))
		if !shortened || claimed > static || (claimed == static && !home) {
			drawn = under
		}
	}
	return drawn
}

// drawnTail is what follows a shortened directory's tilde word.
func drawnTail(drawn string) string {
	if i := strings.IndexByte(drawn, '/'); i >= 0 {
		return drawn[i:]
	}
	return ""
}

// promptCwd is the directory a prompt's abbreviating codes are about, read
// from wherever this dialect reads it — see PromptStyle.CwdIsTheShellsOwnDirectory.
func (r *Runner) promptCwd(st PromptStyle) string {
	if st.CwdIsTheShellsOwnDirectory {
		return r.Dir
	}
	return r.promptVar("PWD")
}

// abbreviatedAgainst writes one directory as `prefix`, or as `prefix` and the
// rest of the path, and leaves everything else alone.
//
// The directory exactly, or a path inside it — not any path that merely starts
// with the same letters, which is why the boundary is checked.
//
// **A value ending in `/` abbreviates nothing at all**, which is the rule and
// not a guard against the root. Measured 2026-09-26 against zsh 5.9.2 and bash
// 5.3.20, which agree on every row of it:
//
//	HOME       directory     drawn
//	/          /usr/local    /usr/local
//	/          /             /
//	//         /usr          /usr
//	/usr/      /usr/local    /usr/local
//	/usr/      /usr          /usr
//	/usr       /usr/local    ~/local
//	/usr       /usr          ~
//
// The last two rows are the control and they are the point: the helper is
// right for an ordinary value, so what the first five say is that a trailing
// separator switches the abbreviation off rather than that abbreviation is
// wrong. Written as a prefix test alone, every absolute path on the machine
// has `/` in front of it and `HOME=/` abbreviated all of them — `~usr` for
// `/usr` (#4539).
//
// The same rule reaches a named directory's value, where it is reachable by
// an ordinary script: `hash -d jd=/` draws `/usr` for `/usr` in zsh, and
// `hash -d jd=$d/` draws the path untouched.
func abbreviatedAgainst(dir, against, prefix string) string {
	if against == "" || dir == "" || strings.HasSuffix(against, "/") {
		return dir
	}
	if dir == against {
		return prefix
	}
	if strings.HasPrefix(dir, against) && dir[len(against)] == '/' {
		return prefix + dir[len(against):]
	}
	return dir
}

// countedHostComponents is what a count in front of a host-name code means.
//
// It is the mirror of countedComponents and shares nothing with it, because
// the two point opposite ways. Measured on zsh 5.9.2, 2026-09-13, with `HOST`
// set to `a.b.c.d` so that four components can tell "the leading n" apart from
// "the whole of it once n is large enough" — a two-component name, which is
// what this machine has, answers both readings alike and cannot:
//
//	%m %0m %-0m %1m  a          %-m %-1m  d
//	%2m              a.b        %-2m      c.d
//	%3m              a.b.c      %-3m      b.c.d
//	%4m %5m          a.b.c.d    %-4m      a.b.c.d
//
// So a positive count keeps that many components from the **left** where a
// path's keeps them from the right, a negative one keeps them from the right,
// and nought — with or without a minus in front of it — is one from the left.
// A count at or past the number of components is the whole name.
//
// The dot is a separator and not a marker, so there is no pathLeader analog
// here and no unit that is not a component: `a.b.` is three components, the
// last of them empty, and measured `%3m` draws `a.b.` while `%-1m` draws
// nothing. A name with no dot in it is one component and every count draws all
// of it, which is why the bare `%m` this shell already answered was right for
// every host name that is not fully qualified.
func countedHostComponents(host, arg string) string {
	if host == "" {
		return host
	}
	n := promptCount(arg)
	if n == 0 {
		n = 1
	}
	parts := strings.Split(host, ".")
	if n < 0 {
		if -n >= len(parts) {
			return host
		}
		return strings.Join(parts[len(parts)+n:], ".")
	}
	if n >= len(parts) {
		return host
	}
	return strings.Join(parts[:n], ".")
}

// countedComponents is the whole of what a count in front of a path code
// means: from the right for a positive one and from the left for a negative
// one.
//
// Measured on zsh 5.9.2, 2026-09-12, in `/tmp/a/b/c` and in a directory three
// levels under a home. `%2~` is `b/c` and `%-2~` is `/tmp/a` — trailing and
// leading halves of the same path — and a bare minus is minus one, which is
// promptCount's reading and the same one the conditional already took.
//
// whenNought is what a count of nought means, and it is the *only* thing that
// separates the two families of path code. `%~` and `%d` read it as no limit;
// `%c`, `%C` and `%.` read it as one, so `%c` is the last component and `%0c`
// is the same component again. Measured both ways round, including the
// spellings that reach nought sideways: `%-0c` is the trailing component and
// not the leading one.
//
// The minus was refused by name everywhere but the conditional until #1699, on
// the grounds that a plausible wrong answer is worse than a gap. It is not a
// gap any more, so the refusal has nothing left to protect.
func countedComponents(pathname, arg string, whenNought int) string {
	n := promptCount(arg)
	if n == 0 {
		n = whenNought
	}
	switch {
	case n < 0:
		return leadingComponents(pathname, -n)
	case n == 0:
		return pathname
	default:
		return trailingComponents(pathname, n)
	}
}

// leadingComponents keeps the first n components of a path, which is what a
// *negative* count in front of a path code asks for.
//
// The mirror of trailingComponents and measured the same way, in `/tmp/a/b/c`
// and in `~/tmpprobe/x/y` on zsh 5.9.2, 2026-09-12. Two rules, and the second
// is the asymmetry this shares with its sibling rather than one of its own:
//
//   - `n` counts components from the left, with the leading marker kept:
//     `%-1~` of `/tmp/a/b/c` is `/tmp` and `%-2~` is `/tmp/a`.
//   - **The tilde is a unit and the slash is not.** `%-1~` of `~/tmpprobe/x/y`
//     is `~` alone, where `%-1d` of the same directory spelled out is
//     `/Users` — the first *segment* with its slash in front of it. So a home
//     path of three segments is four units and an absolute one of five
//     segments is five, and `n` at or past that count is the whole path.
func leadingComponents(pathname string, n int) string {
	if pathname == "" || n <= 0 {
		return pathname
	}
	lead, rest := pathLeader(pathname)
	if rest == "" {
		return pathname
	}
	parts := strings.Split(rest, "/")
	if strings.HasPrefix(lead, "~") {
		// The tilde — with a named directory's name behind it where there is
		// one — is the first unit, so `%-1~` is the marker on its own and the
		// segments start at two.
		if n > len(parts) {
			return pathname
		}
		if n == 1 {
			return lead
		}
		return lead + "/" + strings.Join(parts[:n-1], "/")
	}
	if n >= len(parts) {
		return pathname
	}
	return lead + strings.Join(parts[:n], "/")
}

// pathLeader splits a path's leading marker off the segments after it.
//
// One reader for both directions of the count, because the marker's two
// readings are exactly what the two of them share: a `~` is a unit and a `/`
// is not, and a helper each is how one of them would come to disagree.
//
// **A named directory's whole marker is the unit, not the tilde in front of
// it.** Measured on zsh 5.9.2, 2026-09-26, in `~jd/a/b`: `%3~` is `~jd/a/b`
// and `%-1~` is `~jd`, which are the same two answers `~/a/b` gives for a home
// — so `~jd` counts as one thing exactly as `~` does, and the segments start
// after it. Reading only the tilde made `%-1~` `~` and `%c` at a named root
// `jd`, neither of which is a directory anybody could type back (#4541).
func pathLeader(pathname string) (lead, rest string) {
	switch {
	case strings.HasPrefix(pathname, "~"):
		named := pathname[1:]
		if cut := strings.IndexByte(named, '/'); cut >= 0 {
			return "~" + named[:cut], named[cut+1:]
		}
		return "~" + named, ""
	case strings.HasPrefix(pathname, "/"):
		return "/", pathname[1:]
	}
	return "", pathname
}

// trailingComponents keeps the last n components of a path, where n is the
// numeric argument a prompt code was written with.
//
// Measured on zsh 5.9.2, 2026-09-09, in a ten-segment directory. Three rules,
// and the second is the one worth writing down because it is not what
// "keep the last n" alone would do:
//
//   - `n` counts components from the right: `%2~` of `…/a/b/c/d` is `c/d`.
//   - **`n` at or past the count is the whole path, with its leading marker
//     back.** `%9d` of a ten-segment path is nine segments and no leading
//     `/`; `%10d` of the same path is all ten *with* it. A shell that only
//     joined the last n would answer the tenth case without the slash, which
//     is a plausible path to the wrong place rather than a visible failure.
//     The tilde is one of the units on the abbreviated side, so `%9~` of a
//     six-unit path is the whole thing, tilde included.
//   - `0`, and no argument at all, mean no limit — which countedComponents
//     answers before this is called, since `%c` reads nought as one instead.
func trailingComponents(pathname string, n int) string {
	if pathname == "" || n <= 0 {
		return pathname
	}
	// The leading marker is not a component to be counted from the right, but
	// it is one of the units that decides whether the whole path is asked
	// for: `/` and `~` each stand for a level above the segments after them.
	lead, rest := pathLeader(pathname)
	if rest == "" {
		return pathname
	}
	parts := strings.Split(rest, "/")
	if strings.HasPrefix(lead, "~") {
		// The tilde — with a named directory's name behind it where there is
		// one — is a unit of its own, so a path of five segments under a home
		// is six things and `%6~` is all of it.
		if n > len(parts) {
			return pathname
		}
	} else if n >= len(parts) {
		return pathname
	}
	return strings.Join(parts[len(parts)-n:], "/")
}

// promptNow is the clock a prompt reads, in the script's `$TZ` where one is
// set: measured on zsh 5.9.2, `TZ=UTC; print -P %D{%H:%Z}` draws UTC on a
// machine in another zone. With no TZ the clock is left in whatever zone it
// carries, which is the process's for the real clock and the embedder's own
// for a pinned one.
func (r *Runner) promptNow() time.Time {
	now := r.Now()
	if _, set := r.getVar("TZ"); set {
		return now.In(r.timeZone())
	}
	return now
}

// RenderPrompt is a prompt parameter's value as this shell draws it: the
// dialect's codes and the expansion, in the dialect's order. For a front end
// that draws a prompt outside the line editor — see the driver's
// scriptReadAtAPrompt. An escape it cannot answer is drawn as written.
func (r *Runner) RenderPrompt(value string) string {
	out, _, _ := RenderPromptValue(r.promptStyle, r, value, r.promptField, r.promptQuantity)
	return out
}
