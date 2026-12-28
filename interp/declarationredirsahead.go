// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"io"

	"github.com/blairham/sh/syntax"
)

// A declaration's redirections, opened at its first assignment operand.
//
// **The first assignment operand decides.** In one column a declaration's
// redirections are already open when that operand expands, and so is
// everything walked from there: the assignment prefix, which that column
// walks ahead of the operand (Semantics.PrefixExpandedBeforeADeclarationsOperand),
// and every word written behind it. The words written ahead of it expand
// first, as an ordinary command's arguments do. Measured 2026-12-28 on zsh
// 5.9.3 (`/opt/homebrew/bin/zsh -f`), five runs each from `-c` and from a
// script file:
//
//	typeset c=$((1/0)) 2>/dev/null                 nothing written
//	typeset $((1/0)) 2>/dev/null                   the division
//	v=$((1/0)) typeset c=1 2>/dev/null             nothing written
//	typeset a$(echo W >&2) c=1 2>/dev/null         `W`
//	typeset c=1 a$(echo W >&2) 2>/dev/null         nothing written
//	typeset -a c=(1) a$(echo W >&2) 2>/dev/null    nothing written
//	typeset -a b$(echo W >&2) c=(1) 2>/dev/null    `W`
//	v=$(echo P >&2) typeset a$(echo W >&2) c=$(echo A >&2) 2>/dev/null
//	                                               `W` alone
//	typeset c=$(echo s >&2) 2>/dev/null            nothing written
//	typeset c=$(echo A >&2) >/nope/x               the file's complaint alone
//	typeset c=$([ -e f ] && echo yes) >f           c is `yes`
//
// The fourth and fifth rows are the minimal pair: the same two words, and only
// the order decides whether `W` is written. `local` in a function, `export`,
// `readonly`, `integer`, `float`, `declare`, `typeset -a c=($((1/0)))`,
// `c+=` and `${u?boom}` answer as `typeset` does. `builtin typeset` and
// `command typeset` are not declarations there and write the division, and
// so do `v=$((1/0)) true 2>/dev/null`'s ordinary prefix walk and `echo
// $((1/0)) 2>/dev/null`'s argument, which were already right.
//
// **The trace stays where it was.** `set -x; v=1 typeset c=$(echo t >&2)
// 2>/dev/null` writes `+zsh:1> v=1 +zsh:1> echo t` and the command's line on
// the stderr the command started with, and only the `t` goes to /dev/null;
// the line a failure holds, `+zsh:1> v=1 `, goes there too.
//
// bash 5.3.20, ksh93u+ 2012-08-01, dash and BusyBox ash expand every word
// first and write each row's complaint or letter. This shell did that in
// zsh too (#8089).

// redirectionsOpenedAhead is a declaration's redirections, opened at its first
// assignment operand and held until the command reaches the point where it
// would have opened them.
type redirectionsOpenedAhead struct {
	redirs      []*syntax.Redirect
	closers     []io.Closer
	err         error
	fdStores    []fdVarStore
	openedStdin io.Reader
	wroteFds    []int
	// traceOuter is what Runner.traceAheadTo held before the open.
	traceOuter io.Writer
}

// openTheRedirectionsAtTheOperand opens a declaration's redirections where its
// first assignment operand is reached, in the dialect that opens them there,
// and reports whether the command stops: an open that failed, or a dialect
// that gave no answer. A command already holding them open, or with none,
// asks nothing.
//
// The trace is kept on the stream it had before the open, for this command's
// lines and for a substitution's child, which inherits Runner.traceAheadTo.
func (r *Runner) openTheRedirectionsAtTheOperand(
	ctx context.Context,
	c *syntax.SimpleCmd,
	argv []string,
) bool {
	if len(c.Redirs) == 0 || r.redirsOpenedAhead != nil || len(argv) == 0 {
		return false
	}
	if !r.ask(r.sem().RedirectionsOpenAtADeclarationsFirstAssignment,
		"a declaration's redirections against its first assignment operand") {
		return r.unspecified
	}
	dest := r.traceDestination()
	owner := redirOwnerThisShell
	if !r.commandRunsInThisShell(argv) {
		owner = redirOwnerTheCommand
	}
	r.fdVarStores, r.openedStdin = nil, nil
	closers, err := r.applyRedirs(ctx, c.Redirs, false, owner)
	ahead := &redirectionsOpenedAhead{
		redirs:      c.Redirs,
		closers:     closers,
		err:         err,
		fdStores:    r.fdVarStores,
		openedStdin: r.openedStdin,
		wroteFds:    r.redirFds,
		traceOuter:  r.traceAheadTo,
	}
	r.fdVarStores, r.openedStdin = nil, nil
	r.redirectForBuiltin, r.redirForCommandWord = "", ""
	if err == nil && (r.redirErr || closers == nil && r.status == 126) {
		// The open failed, or the gate refused it, and the status is set:
		// nothing behind the open is expanded and the command does not
		// run, as where the redirections open behind every word.
		if r.redirErr {
			r.giveUpOverAFailedRedirection(ctx, c, argv, owner)
		}
		r.putACommandsRedirectionsBack(ctx, c.Redirs, closers, ahead.wroteFds)
		return true
	}
	// An error is handed back where the redirections would have opened.
	r.redirsOpenedAhead = ahead
	r.traceAheadTo = dest
	return false
}

// anArrayOperandIsWrittenAhead reports whether a declaration's array operand
// is written before w, which makes w a word behind the first assignment
// operand: the array operands are expanded after every word, but they are
// written where they are.
func anArrayOperandIsWrittenAhead(c *syntax.SimpleCmd, w *syntax.Word) bool {
	for _, a := range c.Assigns {
		if a.Operand && w.Pos().After(a.Pos()) {
			return true
		}
	}
	return false
}

// takeTheRedirectionsOpenedAhead hands Runner.openTheRedirectionsAndTakeTheRoute
// the redirections its operand opened, as applyRedirs would have left them,
// and reports whether there were any.
func (r *Runner) takeTheRedirectionsOpenedAhead() ([]io.Closer, bool, error) {
	a := r.redirsOpenedAhead
	if a == nil {
		return nil, false, nil
	}
	r.redirsOpenedAhead = nil
	r.traceAheadTo = a.traceOuter
	r.fdVarStores, r.openedStdin, r.redirFds = a.fdStores, a.openedStdin, a.wroteFds
	return a.closers, true, a.err
}

// holdTheRedirectionsOpenedAhead puts an enclosing command's held
// redirections aside while a command runs inside it — a DEBUG trap's, say —
// and hands them back for Runner.putBackTheRedirectionsOpenedAhead.
func (r *Runner) holdTheRedirectionsOpenedAhead() *redirectionsOpenedAhead {
	outer := r.redirsOpenedAhead
	r.redirsOpenedAhead = nil
	return outer
}

// putBackTheRedirectionsOpenedAhead closes what this command's operand opened
// where the command gave up before reaching its route, and puts back the
// enclosing command's.
func (r *Runner) putBackTheRedirectionsOpenedAhead(ctx context.Context, outer *redirectionsOpenedAhead) {
	if a := r.redirsOpenedAhead; a != nil {
		r.redirsOpenedAhead = nil
		r.traceAheadTo = a.traceOuter
		r.putACommandsRedirectionsBack(ctx, a.redirs, a.closers, a.wroteFds)
	}
	r.redirsOpenedAhead = outer
}
