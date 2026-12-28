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
	if r.ctl != controlNone || r.expandErr {
		// A word that failed to expand ended the command before any firing:
		// measured, `trap "echo T" DEBUG; echo ${x?boom}` is the refusal
		// alone.
		return false
	}
	if r.inTrapBody {
		// A trap body's commands record nothing, as Runner.recordRunning
		// says, and must not clear what the firing that is running set.
		r.runDebugTrap(ctx)
		return !r.debugTrapStopped()
	}
	running.Words = words
	r.running = running
	r.runDebugTrap(ctx)
	r.running.Words = nil
	return !r.debugTrapStopped()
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
