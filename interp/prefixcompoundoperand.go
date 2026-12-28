// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// A command's assignment prefix that would not expand, in front of a
// declaration whose operand is a parenthesized body rather than a word.
//
// The prefix is worked through ahead of the operand in the dialects that say
// so (Semantics.PrefixExpandedBeforeADeclarationsOperand), and where the
// operand is a word that happens while the words are read, so the
// failed-expansion test behind the word walk sees the failure and gives the
// command up. An array literal or a compound body is not a word: its prefix
// is walked after that test has passed, and nothing behind it looked again.
// An array literal still stopped, because its own elements refuse to expand
// behind a failure; a compound body expands its members as it stores them and
// has no such step, so the declaration ran and the script carried on at 0.
//
// Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`), five runs each
// from `-c` and from a script file, `echo st=$?` behind each:
//
//	v=$((1/0)) typeset c=(a=1)            the division, and nothing more
//	v=$((1/0)) typeset c=1                the same
//	v=$((1/0)) typeset -a c=(1 2)         the same
//	v=$((1/0)) readonly c=(a=1)           the same
//	v=$((1/0)) command typeset c=(a=1)    the same
//	v=${u?boom} typeset c=(a=1)           `u: boom`, and nothing more
//	v=$((1/0)) echo x                     the division, then st=1
//
// So the scalar row is the minimal pair: the same prefix with a word operand
// already ended the script here, and only the body's route went on (#8052).
// How far the failure reaches is the ordinary prefix question, answered by
// Runner.givesUpForAFailedPrefix for every other route — this is that call,
// made where this route's walk ends.

// prefixFailedInFrontOfTheOperands gives the command up where the prefix
// walked ahead of its parenthesized operands would not expand, and reports
// whether it did. walk is the snapshot taken before that walk, so a failure
// already on the record is not counted as this one.
func (r *Runner) prefixFailedInFrontOfTheOperands(walk prefixWalk, argv []string) bool {
	return r.givesUpForAFailedPrefix(walk, r.prefixCommandOf(argv))
}
