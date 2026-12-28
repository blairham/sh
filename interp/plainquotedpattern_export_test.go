// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// SetPlainQuotedPatternShortcutForTest switches the comparison of a
// condition's all-quoted pattern operand as a literal on or off and returns
// what it was, so a test can run the same script both ways.
func SetPlainQuotedPatternShortcutForTest(on bool) (was bool) {
	was, plainQuotedPatternShortcut = plainQuotedPatternShortcut, on
	return was
}

// PlainQuotedPatternsForTest is how many pattern operands were compared that
// way.
func PlainQuotedPatternsForTest(r *Runner) int { return r.plainQuotedPatterns }
