// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// SetPlainArithSpanShortcutForTest switches the plain read of an expansion
// inside arithmetic on or off and returns what it was, so a test can run the
// same script both ways.
func SetPlainArithSpanShortcutForTest(on bool) (was bool) {
	was, plainArithSpanShortcut = plainArithSpanShortcut, on
	return was
}

// PlainArithReadsForTest is how many expansions inside arithmetic came to by
// the plain read.
func PlainArithReadsForTest(r *Runner) int { return r.plainArithReads }
