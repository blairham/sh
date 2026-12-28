// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"

	"github.com/blairham/sh/syntax"
)

// debugTrapWaitsForTheWords reports whether this simple command's DEBUG
// firing waits until its words are expanded rather than going ahead of them.
// fired says the firing was already made. See
// Semantics.DebugTrapFiresOnceTheWordsAreExpanded.
func (r *Runner) debugTrapWaitsForTheWords(fired bool) bool {
	return !fired && r.debugTrap != nil && *r.debugTrap != "" &&
		r.sem().DebugTrapFiresOnceTheWordsAreExpanded == Yes
}

// fireDebugTrapOverTheWords makes the firing debugTrapWaitsForTheWords held,
// with running the record the command started with, since a substitution in
// its words recorded commands of its own, and words what it came to. It
// reports whether the command goes on.
func (r *Runner) fireDebugTrapOverTheWords(ctx context.Context, running RunningCommand, words []string) bool {
	return r.fireDebugTrapOverTheOperands(ctx, running, words, nil)
}

// fireDebugTrapOverTheOperands is fireDebugTrapOverTheWords for a command
// whose `name=value` operands stand at operandAt in words, the positions the
// expansion read as assignments. See Runner.fireTheDeclarationsAssignments.
func (r *Runner) fireDebugTrapOverTheOperands(
	ctx context.Context,
	running RunningCommand,
	words []string,
	operandAt []int,
) bool {
	if r.ctl != controlNone || r.expandErr {
		// A word that failed to expand ended the command before any firing:
		// measured, `trap "echo T" DEBUG; echo ${x?boom}` is the refusal
		// alone. The command goes on to its own handling of the failure,
		// which is what ends a trap action at `: $((1/0))`.
		return true
	}
	// The command's own words are expanded already, so what the action's
	// commands leave in the per-command flags is theirs and not this
	// command's: a `: $((1/0))` that ends the action must not read as this
	// command's failed expansion. Runner.startSimpleCommand clears the same
	// flags after the firing it makes ahead of the words.
	flags := r.saveCommandFlags()
	defer r.restoreCommandFlags(flags)
	if r.inTrapBody {
		// A trap body's commands record nothing, as Runner.recordRunning
		// says, and must not clear what the firing that is running set.
		r.runDebugTrap(ctx)
		return !r.debugTrapStopped()
	}
	// A declaration's own assignments fire first, where each one does, and
	// the command is then named without their values.
	r.running = running
	words, undo, goOn := r.fireTheDeclarationsAssignments(ctx, words, operandAt)
	defer r.restoreVars(undo)
	if !goOn {
		return false
	}
	running.Words = words
	r.running = running
	r.runDebugTrap(ctx)
	r.running.Words = nil
	return !r.debugTrapStopped()
}

// commandFlags is what one simple command records about its own expansion,
// the flags Runner.startSimpleCommand clears.
type commandFlags struct {
	unspecified, expandErr, badSubscript, assignFailed, badRange      bool
	lettersRefusedTheOperand, arithNounsetNamedTheParameter, substRan bool
}

func (r *Runner) saveCommandFlags() commandFlags {
	return commandFlags{
		r.unspecified, r.expandErr, r.badSubscript, r.assignFailed, r.badRange,
		r.lettersRefusedTheOperand, r.arithNounsetNamedTheParameter, r.substRan,
	}
}

func (r *Runner) restoreCommandFlags(f commandFlags) {
	r.unspecified, r.expandErr = f.unspecified, f.expandErr
	r.badSubscript, r.assignFailed = f.badSubscript, f.assignFailed
	r.badRange, r.lettersRefusedTheOperand = f.badRange, f.lettersRefusedTheOperand
	r.arithNounsetNamedTheParameter, r.substRan = f.arithNounsetNamedTheParameter, f.substRan
}

// storedAssignmentWords is what a command of assignments alone came to, each
// `name=value` as stored, for the firing that waits for them.
func (r *Runner) storedAssignmentWords(as []*syntax.Assign) []string {
	words := make([]string, 0, len(as))
	for _, a := range as {
		v, _ := r.getVar(a.Name)
		words = append(words, a.Name+"="+v)
	}
	return words
}
