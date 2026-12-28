// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"strings"

	"github.com/blairham/sh/syntax"
)

// The DEBUG firing each assignment makes, in the dialect where every entry of
// an assignment prefix, and every assignment of a command of assignments
// alone, fires the trap again once it is stored. See
// Semantics.DebugTrapFiresForEachPrefixAssignment.

// debugFiresForEachAssignment reports whether a stored assignment fires the
// DEBUG trap here. Not from inside a DEBUG action, which fires nothing.
func (r *Runner) debugFiresForEachAssignment() bool {
	return r.debugTrap != nil && *r.debugTrap != "" && !r.inDebugTrap &&
		r.sem().DebugTrapFiresForEachPrefixAssignment == Yes
}

// fireDebugTrapOverAnAssignment makes the firing for the assignment a that
// has just been stored under name, whose value before it was before. The
// action reads it as `name=value` or `name+=value`, the value as the word
// expanded and not as it was stored. It reports whether the command goes on.
func (r *Runner) fireDebugTrapOverAnAssignment(ctx context.Context, a *syntax.Assign, name, before string) bool {
	return r.fireDebugTrapOverAssignmentText(ctx, assignmentFiringText(r, a, name, before))
}

// assignmentOperatorText is an assignment's name and operator, `x=` or `x+=`.
func assignmentOperatorText(a *syntax.Assign) string {
	if a.Append {
		return a.Name + "+="
	}
	return a.Name + "="
}

// fireDebugTrapOverAssignmentText makes an assignment's firing with word, the
// assignment as the action reads it.
func (r *Runner) fireDebugTrapOverAssignmentText(ctx context.Context, word string) bool {
	flags := r.saveCommandFlags()
	defer r.restoreCommandFlags(flags)
	if r.inTrapBody {
		// A trap body's commands record nothing, as Runner.recordRunning
		// says, and the firing that is running keeps its record.
		r.runDebugTrap(ctx)
		return r.ctl == controlNone
	}
	saved := r.running
	r.running = RunningCommand{Cmd: saved.Cmd, Words: []string{word}, Assignment: true}
	r.runDebugTrap(ctx)
	r.running = saved
	return r.ctl == controlNone
}

// assignmentFiringText is an assignment as its firing names it. An array is
// its elements between `( ` and ` )`, and an appending one the part it
// appended, which is the stored value past what was there before.
func assignmentFiringText(r *Runner, a *syntax.Assign, name, before string) string {
	if a.IsArray && a.Index == nil {
		elems, _ := r.arrayElems(name)
		return assignmentOperatorText(a) + "( " + strings.Join(elems, " ") + " )"
	}
	v, _ := r.getVar(name)
	if a.Append {
		v = strings.TrimPrefix(v, before)
	}
	return assignmentOperatorText(a) + v
}

// fireDebugTrapOverTheAssignments makes the firings a command of assignments
// alone waited for, once its values are stored: one for each assignment where
// each fires on its own, or one for the command, naming every `name=value`,
// where it does not. An appending assignment names the word it appended where
// that word is a literal, since the value before it is gone by now.
func (r *Runner) fireDebugTrapOverTheAssignments(ctx context.Context, started RunningCommand, as []*syntax.Assign) {
	if !r.debugFiresForEachAssignment() {
		r.fireDebugTrapOverTheWords(ctx, started, r.storedAssignmentWords(as))
		return
	}
	if r.ctl != controlNone || r.expandErr {
		// See Runner.fireDebugTrapOverTheWords.
		return
	}
	if !r.inTrapBody {
		r.running = started
	}
	for _, a := range as {
		before := ""
		if a.Append && a.Value != nil {
			if lit := a.Value.Literal(); lit != "" {
				v, _ := r.getVar(a.Name)
				before = strings.TrimSuffix(v, lit)
			}
		}
		if !r.fireDebugTrapOverAnAssignment(ctx, a, a.Name, before) {
			return
		}
	}
}

// valueBeforeAnAssignment is what an appending assignment's firing measures
// its part against: the value under name before the store. Read only where
// the firing will be made and the assignment appends.
func (r *Runner) valueBeforeAnAssignment(a *syntax.Assign, name string) string {
	if !a.Append || !r.debugFiresForEachAssignment() {
		return ""
	}
	v, _ := r.getVar(name)
	return v
}

// fireDebugTrapOverAFunctionPrefixEntry is a function prefix's firing. An
// entry scoped to the call, in front of a `function`-form call, is the call's
// own: the action reads its text and still sees the value the caller had.
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, five runs, every run
// identical: `function g { :; }; x=1 g` fires `[g] x=`, then `[x=1] x=` (and
// that shell then dies of a segmentation fault, which is not modeled).
func (r *Runner) fireDebugTrapOverAFunctionPrefixEntry(
	ctx context.Context,
	a *syntax.Assign,
	name, before string,
	scoped bool,
	undo []savedVar,
) {
	text := assignmentFiringText(r, a, name, before)
	if !scoped {
		r.fireDebugTrapOverAssignmentText(ctx, text)
		return
	}
	for i := len(undo) - 1; i >= 0; i-- {
		if undo[i].name != name {
			continue
		}
		now := r.saveVar(name)
		r.restoreVar(undo[i])
		r.fireDebugTrapOverAssignmentText(ctx, text)
		r.restoreVar(now)
		return
	}
	r.fireDebugTrapOverAssignmentText(ctx, text)
}

// debugFiresBehindThePrefix reports whether this command's own DEBUG firing,
// the one that waits for the words, waits as well for its assignment prefix:
// a prefix stored ahead of the redirections, in front of a special builtin or
// a function, fires each entry first and the command after them. Measured
// 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script, five runs a row, every
// run identical (#8019):
//
//	x=1 y=2 true      [true], [x=1], [y=2]
//	x=1 y=2 :         [x=1], [y=2], [:]
//	f() { :; }; x=1 f [x=1], [f], then the body's [:]
func (r *Runner) debugFiresBehindThePrefix(c *syntax.SimpleCmd, argv []string) bool {
	if len(argv) == 0 || !aPrefixIsWritten(c.Assigns) || !r.debugFiresForEachAssignment() {
		return false
	}
	return r.persistingPrefixStoredAhead(c.Assigns, argv, r.prefixCommandOf(argv))
}
