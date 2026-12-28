// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"testing"

	"github.com/blairham/sh/syntax"
)

// TestAWalkForgetsWhatTheOldClassMembersSaid: when a replacement moves what a
// class reads, the rest of the walk must not be answered from what was worked
// out under the old members (#7991). The matcher remembers a dead end by its
// absolute span. Over `a zq:z`, the first trial's longest span asks whether
// `[[:IFS:]]z` matches the `:z` at 4 and remembers no; it then matches `a z`,
// and the replacement makes `:` a separator. The trial from the `q` asks the
// same question about the same span, and a memo kept across the move answers
// the stale no and leaves `<>q:z` where the walk with no memo gives `<><>`.
//
// Through a binary the compiled program takes over before the memo engages
// and a new reading is interpreted afresh, so the hazard is reached here with
// the program off and the memo engaged from the first question. The pattern
// is bounded and has no bar, so neither the end analysis nor the arm search
// stands between the walk and the memo.
func TestAWalkForgetsWhatTheOldClassMembersSaid(t *testing.T) {
	wasMemo, wasCompile := memoThreshold, patternCompiles
	t.Cleanup(func() { memoThreshold, patternCompiles = wasMemo, wasCompile })
	patternCompiles = false

	const pattern = "?(#c0,4)[[:IFS:]]z"
	const value = "a zq:z"
	run := func(threshold int) string {
		memoThreshold = threshold
		o := memoTestOpts(pattern)
		o.counted = true
		o.classes = patternClasses{names: "IFS", ifs: " \t\n"}
		flipped := false
		reread := func(o *patternOpts) bool {
			if flipped {
				return false
			}
			flipped = true
			o.classes.ifs = ":"
			return true
		}
		return replaceRereading(value, pattern, &syntax.ParamExpr{All: true}, o, armOrder{},
			func() EmptyMatchDeclinedPolicy { return EmptyMatchDeclinedAfterAMatch },
			func(matchReport, string) string { return "<>" }, reread)
	}
	want := run(1 << 30)
	if want != "<><>" {
		t.Fatalf("with no memo the walk gave %q, want %q: the case does not exercise the reread", want, "<><>")
	}
	if got := run(0); got != want {
		t.Errorf("with the memo engaged the walk gave %q, want %q", got, want)
	}
}
