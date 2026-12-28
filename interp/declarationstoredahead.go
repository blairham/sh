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
//
// # An export over a compound
//
// The same store stands in front of a refusal that has no redirection to
// wait for: an export letter over a compound literal (#8064). Measured
// 2026-12-28 on the same panel, five runs each from a file and from `-c`:
//
//	                                                   ksh93u+          ours, before
//	command export c=(a=1) d=2; echo ${c.a} $d; env    1 2, d exported  (empty) (empty)
//	trap 'echo "$c $d"' EXIT; export c=(a=1) d=2       both stored      neither
//	command typeset -x c=(a=1) d=2                     both, d not exp. neither
//	c=(a=1); d=2; e=3; command export e c d            e exported, d not  the same
//	f() { command export y=1 >/nope/x; }; f; echo $y   1                (empty)
//	set -x; command export c=(a=1) d=2                 `+ c.a=1` `+ d=2` `+ command export c d`
//
// Every row refuses `c` in the same words as before. So the store is made
// first — `export`'s exports its scalars as it stores them, which is why `d`
// is exported though the utility stops at `c` — and the utility, run over
// the bare names, refuses the compound and stops there, as the fourth row
// shows it stopping when the compound was already standing. bash 5.3.20,
// zsh 5.9.3 and dash have no compound, and leave `y` unset in the fifth row;
// the same axis is asked.
//
// `export`'s store passes over the compound's name rather than refusing it
// (Runner.exportPassesOverCompounds): the literal is performed by the operand
// store behind the builtin, in the scope `export` gives it, and only the
// utility behind the store refuses it. A line writing a letter to `export`
// keeps its old route.

// declarationAhead is the command the route behind the redirections runs
// once a declaration has been stored ahead of them: the utility over its
// attribute letters and the bare names.
type declarationAhead struct {
	c    *syntax.SimpleCmd
	argv []string
	made bool
	// nothingBehind says the store took every letter and every word and the
	// line has no prefix, so the utility behind the redirections would be handed bare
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
	if len(r.arrayOperands) == 0 && len(r.declarationOperands) == 0 {
		return declarationAhead{}, false
	}
	if len(c.Redirs) == 0 && (!exportsOnThisLine(argv) || !r.namesACompound(argv)) {
		return declarationAhead{}, false
	}
	pre, post, preAt, split, ok := r.declarationSplitForTheRedirections(argv)
	if !ok || (len(c.Redirs) == 0 && !split.exports) {
		// With no redirection, only the refusal of a compound an export
		// letter meets puts anything behind the store: see "An export over a
		// compound" above.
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
	// The positions the operands stand at in the shorter word list.
	for i := range r.arrayOperands {
		r.arrayOperands[i].at = preAt[r.arrayOperands[i].at]
	}
	for i := range r.declarationOperands {
		r.declarationOperands[i] = preAt[r.declarationOperands[i]]
	}
	r.declarationArgv = pre
	// Not the builtin's redirection being opened: a complaint the store makes
	// is the declaration's own, as Runner.storeThePrefixAheadOfTheRedirections
	// says of the prefix's.
	forBuiltin, forWord := r.redirectForBuiltin, r.redirForCommandWord
	r.redirectForBuiltin, r.redirForCommandWord = "", ""
	// `export`'s store passes over a compound's name, which the operand
	// store behind it then performs; the utility behind refuses the name.
	r.exportPassesOverCompounds = split.export
	err := r.runABuiltinUnderItsLinesRecords(ctx, c, pre, fn, holdsItsLine)
	r.exportPassesOverCompounds = false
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
		nothingBehind: !split.dropped && !split.exports && len(behind.Assigns) == 0,
	}, false
}

// declarationSplit is what declarationSplitForTheRedirections found besides
// the two word lists.
type declarationSplit struct {
	// dropped says a letter or a bare word was left for the utility behind.
	dropped bool
	// export says the utility is `export`.
	export bool
	// exports says the line exports a compound literal operand — `export`,
	// or an `x` letter — which the utility behind the store refuses.
	exports bool
}

// exportsOnThisLine is the cheap half of declarationSplit.exports, asked of
// a line with no redirection before anything is split: the utility is
// `export`, or a `typeset` writing an `x` letter.
func exportsOnThisLine(argv []string) bool {
	u := 0
	if len(argv) > 1 && argv[0] == "command" {
		u = 1
	}
	switch argv[u] {
	case "export":
		return true
	case "typeset":
		for _, w := range argv[u+1:] {
			if len(w) < 2 || w[0] != '-' {
				break
			}
			if strings.IndexByte(w, 'x') >= 0 {
				return true
			}
		}
	}
	return false
}

// declarationSplitForTheRedirections splits a `typeset` line — written alone
// or behind `command` — into the store made ahead of the redirections and the
// utility run behind them: pre keeps the container letters and the operands
// that carry a value, post every word with each value taken off its name.
// preAt maps a position in argv to its position in pre. dropped says a letter
// or a bare word was left for post; ok is false for a line this does not split,
// which keeps the route it always took.
//
// Only a valued operand is the store's. A bare word is the utility's to read
// and to refuse, behind the redirections: `typeset -El 3 c=1.5 2>&1` stores
// `c` and refuses `3` into the redirection, and a detached number a letter
// takes is the same bare word to the store.
//
// `export` takes no letter here: a line writing one keeps its old route.
func (r *Runner) declarationSplitForTheRedirections(
	argv []string,
) (pre, post []string, preAt []int, split declarationSplit, ok bool) {
	u := 0
	if len(argv) > 1 && argv[0] == "command" {
		u = 1
	}
	switch argv[u] {
	case "typeset":
	case "export":
		split.export = true
	default:
		return nil, nil, nil, split, false
	}
	valued := make([]bool, len(argv))
	for _, at := range r.declarationOperands {
		if at >= len(argv) {
			continue
		}
		if eq := strings.IndexByte(argv[at], '='); eq > 0 && argv[at][eq-1] == '+' {
			// `x+=5` written as an assignment word is refused by the utility
			// as the name `x+`, and that refusal belongs behind the
			// redirections — the store ahead would make it in front of them.
			// The line keeps its old route. See interp/appendoperandread.go.
			return nil, nil, nil, split, false
		}
		valued[at] = true
	}
	var appended []bool
	for _, op := range r.arrayOperands {
		if op.at >= len(argv) {
			continue
		}
		valued[op.at] = true
		if op.assign.Append {
			if appended == nil {
				appended = make([]bool, len(argv))
			}
			appended[op.at] = true
		}
	}
	pre = append(make([]string, 0, len(argv)), argv[:u+1]...)
	preAt = make([]int, len(argv))
	i := u + 1
	for ; i < len(argv); i++ {
		w := argv[i]
		if w == "--" || len(w) < 2 || w[0] != '-' || valued[i] {
			break
		}
		kept, letters := lettersOfADeclarationWord(w[1:])
		if !letters || split.export {
			return nil, nil, nil, split, false
		}
		if kept != "" {
			pre = append(pre, "-"+kept)
		}
		if len(kept) != len(w)-1 {
			split.dropped = true
		}
		if strings.IndexByte(w, 'x') >= 0 {
			split.exports = true
		}
	}
	split.exports = (split.exports || split.export) && r.namesACompound(argv[i:])
	post = slices.Clone(argv)
	for ; i < len(argv); i++ {
		if !valued[i] {
			// A bare word is left for post, which may refuse it.
			split.dropped = true
			continue
		}
		preAt[i] = len(pre)
		pre = append(pre, argv[i])
		post[i] = declarationOperandName(argv[i])
		if i < len(appended) && appended[i] {
			// `c+=(b=1)` is stored at its turn ahead, under its name, and the
			// utility behind refuses the name `c+` into the redirections
			// (#8096).
			pre[len(pre)-1] = strings.TrimSuffix(post[i], "+")
			split.dropped = true
		}
	}
	return pre, post, preAt, split, true
}

// compoundsPassedOver is `export`'s operands without the compound literals
// its store ahead passes over — stored behind the builtin, and refused by the
// utility behind the store — or the operands as they are where passOver is
// false.
func (r *Runner) compoundsPassedOver(args []string, passOver bool) []string {
	if !passOver {
		return args
	}
	kept := make([]string, 0, len(args))
	for _, a := range args {
		if name, _, _, _ := r.declarationOperand(a); !r.compoundOperands[name] {
			kept = append(kept, a)
		}
	}
	return kept
}

// namesACompound reports whether a declaration's words name a compound an
// export letter refuses: a compound literal operand, or a bare word naming
// one that stands. Cheap enough to ask before anything is split: an option
// or an assignment word is never a compound's name.
func (r *Runner) namesACompound(words []string) bool {
	for _, op := range r.arrayOperands {
		if op.assign.Members != nil {
			return true
		}
	}
	if len(r.compoundVariable) == 0 {
		return false
	}
	for _, w := range words {
		if w != "" && w[0] != '-' && strings.IndexByte(w, '=') < 0 && r.isCompoundVariable(w) {
			return true
		}
	}
	return false
}

// lettersOfADeclarationWord reads one option word's letters, without its
// dash: kept is the letters the store takes, and ok false where a letter is
// one neither set knows. A digit is a number written onto its letter.
func lettersOfADeclarationWord(w string) (kept string, ok bool) {
	for j := 0; j < len(w); j++ {
		ch := w[j]
		switch {
		case ch >= '0' && ch <= '9':
		case strings.IndexByte(lettersStoredAhead, ch) >= 0:
			kept += string(ch)
		case strings.IndexByte(lettersBehind, ch) < 0:
			return "", false
		}
	}
	return kept, true
}

// declarationOperandName is the name an operand word assigns: `x=1` and
// `a[k]=1` are `x` and `a`.
func declarationOperandName(w string) string {
	if eq := strings.IndexByte(w, '='); eq >= 0 {
		w = w[:eq]
	}
	if br := strings.IndexByte(w, '['); br >= 0 {
		w = w[:br]
	}
	return w
}
