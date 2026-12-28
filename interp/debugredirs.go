// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"io"

	"github.com/blairham/sh/syntax"
)

// redirFiring is the DEBUG firing one redirection makes, in the dialect where
// each redirection fires it again. See Semantics.DebugTrapFiresForEachRedirection.
//
// It keeps time with redirTrace and for the same reason. The firing is held
// once the target is expanded, with the three streams as they stand then, and
// made when the next redirection starts or the list ends: the redirection is
// in place by then, so a failed one has returned before and fires nothing,
// and the action runs under the streams it was held with, which is what
// "after the open and before the install" looks like to a script. The next
// target is expanded after the firing, so an action sees none of it.
type redirFiring struct {
	on     bool
	held   bool
	rd     *syntax.Redirect
	target string
	out    io.Writer
	in     io.Reader
	errw   io.Writer
}

// beginRedirFiring says whether this list fires the DEBUG trap for each of
// its redirections. Not from inside a DEBUG action, which fires nothing.
func (r *Runner) beginRedirFiring() redirFiring {
	if r.debugTrap == nil || *r.debugTrap == "" || r.inDebugTrap ||
		r.sem().DebugTrapFiresForEachRedirection != Yes {
		return redirFiring{}
	}
	return redirFiring{on: true}
}

// hold records the firing for the redirection being made, whose target
// expanded to target.
func (f *redirFiring) hold(r *Runner, rd *syntax.Redirect, target string) {
	if !f.on {
		return
	}
	f.held, f.rd, f.target = true, rd, target
	f.out, f.in, f.errw = r.Stdout, r.Stdin, r.Stderr
}

// fire makes the firing held, if one is. It reports whether the list goes on:
// an action that ended the shell or left a function ends the command too.
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs, every run
// identical: `trap 'case ${.sh.command} in 2*) exit 7;; esac' DEBUG; echo a
// 2>&1; print after` writes nothing and exits 7. A status of 2, which skips
// the command at its own firing, skips nothing here: `trap 'case
// ${.sh.command} in 1*) (exit 2);; esac' DEBUG; echo a >&2` writes `a`.
func (f *redirFiring) fire(ctx context.Context, r *Runner) bool {
	if !f.held {
		return true
	}
	f.held = false
	held := r.holdRedirState()
	r.Stdout, r.Stdin, r.Stderr = f.out, f.in, f.errw
	if !r.inTrapBody {
		// A trap body's commands record nothing, as Runner.recordRunning
		// says, and the firing that is running keeps its record.
		r.running = RunningCommand{Cmd: held.running.Cmd, Redirect: f.rd, Words: []string{f.target}}
	}
	r.runDebugTrap(ctx)
	r.restoreRedirState(held)
	f.rd, f.out, f.in, f.errw = nil, nil, nil, nil
	return r.ctl == controlNone
}

// heldRedirState is what a command's redirection list has recorded about
// itself so far, and what its caller reads once the list is made. A DEBUG
// action fired in the middle of the list runs commands, whose own lists
// begin by clearing all of it, so it is set aside around the action and put
// back after.
type heldRedirState struct {
	out, errw                      io.Writer
	in                             io.Reader
	running                        RunningCommand
	flags                          commandFlags
	redirFds                       []int
	fdVarStores                    []fdVarStore
	openedStdin                    io.Reader
	stderrBeforeRedirs             io.Writer
	redirectForBuiltin, forCommand string
	openedName                     string
	outputClosed                   bool
	redirectTargetWord             bool
	line                           int
}

func (r *Runner) holdRedirState() heldRedirState {
	return heldRedirState{
		out: r.Stdout, errw: r.Stderr, in: r.Stdin,
		running:            r.running,
		flags:              r.saveCommandFlags(),
		redirFds:           r.redirFds,
		fdVarStores:        r.fdVarStores,
		openedStdin:        r.openedStdin,
		stderrBeforeRedirs: r.stderrBeforeRedirs,
		redirectForBuiltin: r.redirectForBuiltin,
		forCommand:         r.redirForCommandWord,
		openedName:         r.openedName,
		outputClosed:       r.outputClosedByThisCommand,
		redirectTargetWord: r.redirectTargetWord,
		line:               r.line,
	}
}

func (r *Runner) restoreRedirState(h heldRedirState) {
	r.Stdout, r.Stderr, r.Stdin = h.out, h.errw, h.in
	r.running = h.running
	r.restoreCommandFlags(h.flags)
	r.redirFds, r.fdVarStores, r.openedStdin = h.redirFds, h.fdVarStores, h.openedStdin
	r.stderrBeforeRedirs = h.stderrBeforeRedirs
	r.redirectForBuiltin, r.redirForCommandWord = h.redirectForBuiltin, h.forCommand
	r.openedName, r.outputClosedByThisCommand = h.openedName, h.outputClosed
	r.redirectTargetWord, r.line = h.redirectTargetWord, h.line
	r.redirErr, r.badDupTarget, r.redirFailureStatusOfItsOwn = false, false, 0
}

// RedirectionText writes a redirection the way the dialect that shows one
// back writes it: the descriptor always, the operator, a space, and target,
// which the caller has already written as it wants it read.
func RedirectionText(rd *syntax.Redirect, target string) string {
	return redirTracePiece(rd, target)
}
