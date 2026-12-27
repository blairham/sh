// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "fmt"

// SetEmptyShadowShortcutForTest switches the route for a `local` operand over
// a name with nothing to shadow on or off and returns what it was, so a test
// can run the same script both ways.
func SetEmptyShadowShortcutForTest(on bool) (was bool) {
	was, emptyShadowShortcut = emptyShadowShortcut, on
	return was
}

// EmptyShadowsForTest is how many `local` operands took that route.
func EmptyShadowsForTest(r *Runner) int { return r.emptyShadows }

// CellStateForTest is what name's cell holds — its slots, its attributes and
// its scalar — or "none", so a test can compare the state two roads leave
// where nothing a script can print tells them apart.
func CellStateForTest(r *Runner, name string) string {
	c := r.cell(name)
	if c == nil {
		return name + ":none"
	}
	return fmt.Sprintf("%s:has=%b attrs=%b scalar=%q", name, c.has, c.attrs, c.scalar)
}

// SetPlainScalarShadowShortcutForTest switches the route for a `local`
// operand over a plain scalar on or off and returns what it was.
func SetPlainScalarShadowShortcutForTest(on bool) (was bool) {
	was, plainScalarShadowShortcut = plainScalarShadowShortcut, on
	return was
}

// PlainScalarShadowsForTest is how many `local` operands took that route.
func PlainScalarShadowsForTest(r *Runner) int { return r.plainScalarShadows }

// EmptyReturnsForTest is how many names a scope's return put back through
// the route for an empty shadow over a still-plain name.
func EmptyReturnsForTest(r *Runner) int { return r.emptyReturns }
