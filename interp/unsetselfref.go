// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// unsetLandsOnTheShellsOwnName is a plain `unset` of a call's reference aimed
// at its own name, in the dialect where that removes the shell's own name the
// reference reads rather than the reference. The shadow is lifted for the
// length of the removal, so the ordinary unset runs on the shell's own cell,
// and put back over whatever that left — a name that is no longer there, or
// an array with an element fewer. The call's reference stays standing and
// aimed, which is what a write after the `unset` says: it lands on the
// shell's own name again. See
// Semantics.UnsetThroughASelfReferenceReachesTheShellsOwnName (#7961).
//
// It reports whether it took the operand; unset is the removal it runs, which
// is unsetName or an element's removal, so both spellings share the route.
func (r *Runner) unsetLandsOnTheShellsOwnName(name string, unset func() int) (int, bool) {
	if r.sem().UnsetThroughASelfReferenceReachesTheShellsOwnName != Yes || !r.referenceResolvesOutward(name) {
		return 0, false
	}
	putBack := r.liftToTheShellsOwnCell(name)
	if putBack == nil {
		return 0, false
	}
	defer putBack()
	// The freeze the shell's own name carries is that name's, so it is
	// asked again here: the operand loop asked it of the call's reference,
	// which is not frozen. Measured 2026-12-27, `x=5; readonly x; function f {
	// typeset -n x=x; unset x; }; f` is `unset: warning: x: is read only` at
	// 1 with x still 5.
	if code := r.unsetReadonly(name); code != 0 {
		return code, true
	}
	return unset(), true
}
