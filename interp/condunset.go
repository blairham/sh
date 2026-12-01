// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// unsetOperandFinishesTheCondition reports that a parameter `set -u` refuses
// inside a `[[ ]]` operand is, in the dialect whose condition runs to its end
// over a failed operand, one more failed operand rather than the end of the
// shell: the complaint is written, the expansion's flag is set, and the
// condition takes it from there exactly as it does for any other operand that
// would not expand. See Semantics.ConditionFinishesAfterAFailure.
//
// Measured 2026-12-01 on zsh 5.9.2 under `-c`: `set -u; [[ -z $nosuch ]]`
// writes `nosuch: parameter not set` and ends at 0, `[[ -n "" || -z $nosuch
// ]]` at 0 and `[[ -z $nosuch && -z "" ]]` at 1 — the refused word read as
// empty for its own primary and every later primary answering nothing — while
// a script file ends at 1 on all three, as it does for `${(P)'a b'}`, which
// the same door already handles. `${x?}` is not this: it ends the shell at 1
// inside the brackets too (#7139).
//
// Read rather than asked, because this runs at a refusal the shell has
// already decided to make; a vector that leaves the axis open keeps that
// refusal.
func (r *Runner) unsetOperandFinishesTheCondition() bool {
	if !r.expandingCondOperand || r.sem().ConditionFinishesAfterAFailure != Yes {
		return false
	}
	r.expandErr = true
	return true
}
