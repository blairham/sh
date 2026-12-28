// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// A declaration's plain words, expanded ahead of its assignment operands.
//
// **The kind of word decides, not where it is written.** In one column every
// word of a declaration that is not an assignment operand expands first, in
// written order, and only then the assignment prefix and the operands, each at
// its turn. Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`), five runs
// each from `-c` and from a script file under `env -i PATH=/usr/bin:/bin
// LC_ALL=C`:
//
//	typeset c=$(echo A >&2) $(echo W >&2)w           W A
//	typeset $(echo W >&2)w c=$(echo A >&2)           W A
//	typeset a$(echo W1 >&2) c=$(echo A >&2) x$(echo W2 >&2)
//	                                                 W1 W2 A
//	typeset c=$(echo A >&2) d=$(echo B >&2) $(echo W >&2)w e=$(echo C >&2) $(echo X >&2)x
//	                                                 W X A B C
//	typeset c=(x=$(echo A >&2)) d=$(echo B >&2) $(echo W >&2)w
//	                                                 W A B
//	typeset d=$(echo B >&2) c=(x=$(echo A >&2)) $(echo W >&2)w
//	                                                 W B A
//	v=$(echo P >&2) typeset c=$(echo A >&2) $(echo W >&2)w
//	                                                 W P A
//	c=x; typeset c=$(echo A >&2) $(echo "W$c" >&2)w  Wx A
//	typeset c=$(echo A >&2) w$(echo W >&2) ${u?gone} W, then the complaint
//	typeset -r c=1; typeset c=$(echo A >&2) $(echo W >&2)w
//	                                                 W A, then `is read only`
//	typeset c=$(echo A >&2) $(echo W >&2)w 2>$(echo R >&2; echo /dev/null)
//	                                                 W A R
//
// The first two rows are the minimal pair: the same two words, written in
// either order, and W comes first both times. `export`, `readonly`, a
// `function`-form body, `command typeset`, `typeset -i`, `typeset -n`,
// `c[1]=`, `c+=`, `-a c=(…)` and `-A m=([k]=…)` answer as `typeset` does, and
// under `set -x` the substitutions' trace lines come in the same order, with
// each operand's own line behind its value. A word is an operand only as it
// is written: `typeset "c=$(echo A >&2)" $(echo W >&2)w` and `typeset
// c$(echo N >&2)=$(echo A >&2) $(echo W >&2)w` expand in written order, and
// so does `t=typeset; $t c=$(echo A >&2) $(echo W >&2)w`, whose name is not a
// declaration's until it runs. Nothing changes where the redirections open:
// they still open behind every word, the prefix and the stores
// (Semantics.DeclarationStoredBeforeTheRedirections).
//
// bash 5.3.20, zsh 5.9.3, dash and BusyBox ash expand the words in written
// order (`A W`, `W1 A W2`, `A B W`). This shell did that in ksh93 too (#8100).

// plainWordsAhead is a declaration's plain words, expanded ahead of its first
// assignment operand, by their place among the command's written words.
type plainWordsAhead struct {
	asked  bool
	held   []bool
	fields [][]string
}

// expandThePlainWordsAhead expands, in the dialect that does, every plain word
// written behind the assignment operand at i, before the command reaches that
// operand: before the prefix walked ahead of it and before its value. Asked
// once per command, at its first assignment operand. It reports whether the
// command goes on: false where an expansion failed or the dialect gave no
// answer.
func (r *Runner) expandThePlainWordsAhead(c *syntax.SimpleCmd, argv []string, i int, ahead *plainWordsAhead) bool {
	if ahead.asked {
		return true
	}
	ahead.asked = true
	if !r.ask(r.sem().DeclarationPlainWordsExpandFirst,
		"a declaration's plain words against its assignment operands") {
		return !r.unspecified
	}
	for j := i + 1; j < len(c.Args); j++ {
		w := c.Args[j]
		if _, _, appends, shaped := r.declarationNameSplit(w); shaped && (!appends || r.lang().AppendAssign) {
			// An operand, reached at its turn.
			continue
		}
		if _, plain := r.plainLiteralWord(w); plain {
			// Nothing in it can run or read anything, so its turn is as good
			// as any.
			continue
		}
		if ahead.held == nil {
			ahead.held = make([]bool, len(c.Args))
			ahead.fields = make([][]string, len(c.Args))
		}
		restore := func() {}
		if r.equalsOpensATildeContextFor(c, argv, j) {
			restore = r.equalsTildeContextWord()
		}
		ahead.fields[j] = r.expandWordEscaped(w)
		restore()
		ahead.held[j] = true
		if r.expandErr || r.ctl == controlExit {
			return false
		}
	}
	return true
}

// take hands back the fields word i was expanded to ahead of the operands, if
// it was.
func (a *plainWordsAhead) take(i int) ([]string, bool) {
	if i >= len(a.held) || !a.held[i] {
		return nil, false
	}
	return a.fields[i], true
}
