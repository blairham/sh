// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"slices"
	"strings"

	"github.com/blairham/sh/syntax"
)

// A declaration's operands are **stored** ahead of its redirections in one
// shell, and only its attributes wait for the utility behind them.
//
// Measured 2026-12-28 from script files and `-c` alike under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`, five runs each, AT&T ksh93u+ 2012-08-01
// (`/bin/ksh`) against bash 5.3.20 and zsh 5.9.3:
//
//	                                                  ksh93u+        bash, zsh
//	typeset c=(a=$(echo S >&2)) 2>/dev/null           S on stderr    (no compound)
//	command typeset c=(a=1) >/nope/x; echo ${c.a}     1              (no compound)
//	function f { command typeset c=(a=1) >/nope/x;
//	  typeset -p c; }; c=(z=9); f                     c=(a=1;), local (no compound)
//	command typeset -A m=(p=1) >/nope/x; typeset -p m -A m=([0]=(p=1))
//	command typeset -a e=(1 2) >/nope/x               e=(1 2)        bash: (1 2)
//	x=0; command typeset x=1 >/nope/x; echo $x        1              0
//	f() { command typeset c=1 >/nope/x; }; c=9; f     1              9
//	command typeset -i n=1+1 >/nope/x; typeset -p n   n=1+1          bash: empty
//	command typeset -u z=abc >/nope/x                 abc
//	command typeset -x y=2 >/nope/x                   y=2, not exported
//	command typeset -r r=(a=1) >/nope/x; r.a=2        0, r.a is 2
//	set -x; typeset c=(a=1) 2>/dev/null               `+ c.a=1` `+ typeset c` `+ 2> /dev/null`
//
// So what decides is **the store, not the letter**: ksh93 performs the
// declaration's operands as the assignments they are — in the cell the
// declaration makes, so a `function`-form body gets its local, and with the
// container letters `-a`, `-A` and `-C`, which say what kind of cell it is —
// and only then opens the redirections and runs the utility, which applies
// the attributes to names already holding their values. The minimal pair is
// `command typeset -A m=(p=1) >/nope/x`, whose table is left standing, against
// `command typeset -i n=1+1 >/nope/x`, whose value is left unevaluated: the
// same failed redirection, one letter taken and one not. The trace says so
// too — its command line is `+ typeset c`, the names alone.
//
// bash leaves a scalar where it was, and keeps the array literal only by the
// route Semantics.DeclarationArrayOperandsAreStoredInTurn describes; zsh
// leaves both. That is the axis, Semantics.DeclarationStoredBeforeTheRedirections.
//
// # Why this is not a reordering of the trace
//
// interp/compoundoperandorder.go holds a compound operand's command line
// until the members are performed, and says why the store itself could not
// move in front of the utility: the members have to land in the scope the
// declaration decides. That reasoning stands, and this keeps it — the store
// made here *is* the declaration, run as the utility over the operands with
// the attribute letters taken off. It decides the scope exactly as it always
// did. What it does not do is the attributes, which the utility then applies
// behind the redirections over the bare names, as the reference's own trace
// line spells it. The held line is released by the first half, which is
// where the members are; no line is moved.

// declarationAhead is the command the route behind the redirections runs
// once a declaration has been stored ahead of them: the utility over its
// attribute letters and the bare names.
type declarationAhead struct {
	c    *syntax.SimpleCmd
	argv []string
	made bool
	// nothingBehind says the store took every letter and the line has no
	// prefix, so the utility behind the redirections would be handed bare
	// names it has already declared and nothing to apply to them. The route
	// then ends at the redirections rather than running the builtin a second
	// time over nothing, which is what keeps a redirected declaration from
	// costing two.
	nothingBehind bool
}

// Letters a ksh93 declaration applies in front of its redirections, with the
// store — the kind of cell it makes.
const lettersStoredAhead = "aAC"

// Letters that wait for the utility. Anything outside the two sets keeps the
// command on the route it always took: a listing, a reference, a type, a
// function, an option this has not measured.
const lettersBehind = "ilurxEFLRZXHt"

// Letters that take a number, written in the same word or the next one.
const numberedLetters = "iEFLRZX"

// storeTheDeclarationAheadOfTheRedirections stores a declaration's operands
// in front of the command's redirections, where the dialect does that, and
// hands back the command the builtin route runs behind them. Reports whether
// the command is over: the store refused, failed or ended the shell, in which
// case nothing is opened. holdsItsLine is whether the command's own trace line
// is waiting for a compound operand, which the store releases.
func (r *Runner) storeTheDeclarationAheadOfTheRedirections(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
	holdsItsLine bool,
) (declarationAhead, bool) {
	if len(c.Redirs) == 0 || (len(r.arrayOperands) == 0 && len(r.declarationOperands) == 0) {
		return declarationAhead{}, false
	}
	pre, post, dropped, ok := r.declarationSplitForTheRedirections(argv)
	if !ok {
		return declarationAhead{}, false
	}
	fn, isBuiltin := r.lookupBuiltin(argv[0])
	if _, isFunc := r.funcs[r.namespaceFuncLookup(argv[0])]; isFunc || !isBuiltin {
		return declarationAhead{}, false
	}
	if !r.ask(r.sem().DeclarationStoredBeforeTheRedirections,
		"a declaration's operands stored before the command's redirections") {
		return declarationAhead{}, r.unspecified
	}
	// The positions the operands stand at in the shorter word list. Every
	// letter taken off stands in front of every operand.
	removed := len(argv) - len(pre)
	for i := range r.arrayOperands {
		r.arrayOperands[i].at -= removed
	}
	for i := range r.declarationOperands {
		r.declarationOperands[i] -= removed
	}
	r.declarationArgv = pre
	// Not the builtin's redirection being opened: a complaint the store makes
	// is the declaration's own, as Runner.storeThePrefixAheadOfTheRedirections
	// says of the prefix's.
	forBuiltin, forWord := r.redirectForBuiltin, r.redirForCommandWord
	r.redirectForBuiltin, r.redirForCommandWord = "", ""
	err := r.runABuiltinUnderItsLinesRecords(ctx, c, pre, fn, holdsItsLine)
	r.redirectForBuiltin, r.redirForCommandWord = forBuiltin, forWord
	if err != nil || r.status != 0 || r.ctl == controlExit || r.unspecified {
		return declarationAhead{}, true
	}
	// The utility behind the redirections stores nothing: it has names.
	r.arrayOperands, r.declarationOperands, r.declarationArgv = nil, nil, post
	behind := *c
	behind.Assigns = nil
	for _, a := range c.Assigns {
		if !a.Operand {
			behind.Assigns = append(behind.Assigns, a)
		}
	}
	return declarationAhead{
		c: &behind, argv: post, made: true,
		nothingBehind: !dropped && len(behind.Assigns) == 0,
	}, false
}

// declarationSplitForTheRedirections splits a `typeset` line — written alone
// or behind `command` — into the store made ahead of the redirections and the
// utility run behind them: pre keeps the container letters and the operands
// as written, post every letter and the operands' bare names. dropped says a
// letter was left for post to apply; ok is false for a line this does not
// split, which keeps the route it always took.
func (r *Runner) declarationSplitForTheRedirections(argv []string) (pre, post []string, dropped, ok bool) {
	u := 0
	if len(argv) > 1 && argv[0] == "command" {
		u = 1
	}
	if argv[u] != "typeset" {
		return nil, nil, false, false
	}
	pre = append(make([]string, 0, len(argv)), argv[:u+1]...)
	i := u + 1
	for ; i < len(argv); i++ {
		w := argv[i]
		if w == "--" {
			break
		}
		if len(w) < 2 || w[0] != '-' {
			break
		}
		kept, numbered, letters := lettersOfADeclarationWord(w[1:])
		if !letters {
			return nil, nil, false, false
		}
		if kept != "" {
			pre = append(pre, "-"+kept)
		}
		if len(kept) != len(w)-1 {
			dropped = true
		}
		if numbered && i+1 < len(argv) && argv[i+1] != "" && allDigits(argv[i+1]) {
			// The number is the dropped letter's own word.
			i++
		}
	}
	pre = append(pre, argv[i:]...)
	post = slices.Clone(argv)
	for _, at := range r.declarationOperands {
		if at < len(post) {
			post[at] = declarationOperandName(post[at])
		}
	}
	return pre, post, dropped, true
}

// lettersOfADeclarationWord reads one option word's letters, without its
// dash: kept is the letters the store takes, numbered whether the word ends on
// a letter that takes a number, and ok false where a letter is one neither set
// knows.
func lettersOfADeclarationWord(w string) (kept string, numbered, ok bool) {
	for j := 0; j < len(w); j++ {
		ch := w[j]
		switch {
		case ch >= '0' && ch <= '9':
			// A number written onto the letter in front of it.
			continue
		case strings.IndexByte(lettersStoredAhead, ch) >= 0:
			kept += string(ch)
		case strings.IndexByte(lettersBehind, ch) < 0:
			return "", false, false
		}
		numbered = strings.IndexByte(numberedLetters, ch) >= 0
	}
	return kept, numbered, true
}

// declarationOperandName is the name an operand word assigns: `x=1`, `x+=1`
// and `a[k]=1` are `x`, `x` and `a`.
func declarationOperandName(w string) string {
	if eq := strings.IndexByte(w, '='); eq >= 0 {
		w = strings.TrimSuffix(w[:eq], "+")
	}
	if br := strings.IndexByte(w, '['); br >= 0 {
		w = w[:br]
	}
	return w
}
