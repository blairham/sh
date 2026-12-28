// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"

	"github.com/blairham/sh/syntax"
)

// headFiresOnItsExpansion reports whether a compound command's head fires
// once its own words are expanded, naming them, rather than ahead of them.
// See Semantics.DebugTrapHeadFiresOnItsExpansion.
func (r *Runner) headFiresOnItsExpansion() bool {
	return r.sem().DebugTrapHeadFiresOnItsExpansion == Yes
}

// firesOnItsExpansion reports whether c is a head that fires from its own
// site, once it is expanded, rather than from the dispatcher ahead of it.
func (r *Runner) firesOnItsExpansion(c syntax.Command) bool {
	if !r.headFiresOnItsExpansion() {
		return false
	}
	switch c.(type) {
	case *syntax.CaseClause, *syntax.ArithCmdClause, *syntax.TestClause:
		// A `[[ … ]]` fires once per primary it evaluates. See condFiring.
		return true
	}
	return false
}

// fireTheExpandedHead makes the firing a head makes once it is expanded, with
// head what it expanded to, and reports whether the command goes on.
//
// Fired with the command's redirections in place, since the site is inside
// them: `case a in a) …;; esac 2>/dev/null` fires `[2> /dev/null]` and then
// `[case a in]`.
func (r *Runner) fireTheExpandedHead(ctx context.Context, c syntax.Command, head string) bool {
	r.recordRunning(c, WholeCommand)
	r.nameTheHead(head)
	r.runDebugTrap(ctx)
	r.nameTheHead()
	return !r.debugTrapStopped()
}

// nameTheHead writes what a head expanded to into the record, or with no
// argument takes it away again. A trap body's commands record nothing, as
// Runner.recordRunning says.
func (r *Runner) nameTheHead(head ...string) {
	if r.inTrapBody {
		return
	}
	r.running.Head = head
}

// fireTheExpandedArithPart is fireTheExpandedHead for one of an arithmetic
// `for`'s three parts, which fires as a pass rather than as the command, with
// text the part's expanded text: `for (( i=$x ; … ))` fires `((  i=2 ))`.
// The condition fires even where none was written, as a `1`.
func (r *Runner) fireTheExpandedArithPart(
	ctx context.Context,
	c *syntax.ForArithClause,
	part CommandPart,
	text string,
) bool {
	r.debugPassOf(ctx, c, part, text)
	return !r.debugTrapStopped()
}
