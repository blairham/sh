// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// SetInfixConditionLoaded installs the question of whether an infix condition
// this package answers — `-regex-match`, named with its leading dash — is
// present right now, as opposed to whether this shell has it at all
// (KnownInfixCondition).
//
// The two part where a dialect keeps the condition in a module that has to be
// loaded: measured on zsh 5.9.2, 2026-12-01, a fresh `zsh -f -c '[[ x
// -regex-match x ]]'` is `unknown condition: -regex-match` at status 2, and
// the same line after `zmodload zsh/regex` is 0. The load state is the
// dialect's, so the answer is a hook; nothing installed is a condition that is
// always present (#7140).
func (r *Runner) SetInfixConditionLoaded(loaded func(r *Runner, op string) bool) {
	r.infixConditionLoaded = loaded
}

// SetRegexOperatorLoads installs what a use of `=~` does to that load state.
// The same dialect loads the module the operator lives in on its first use,
// so `[[ x =~ x ]]; [[ x -regex-match x ]]` is 0 there, and so is `[[ x =~ x
// && x -regex-match x ]]` — the operator loads it before the primary after it
// is reached.
func (r *Runner) SetRegexOperatorLoads(loads func(r *Runner)) {
	r.regexOperatorLoads = loads
}

// infixConditionPresent reports whether the infix condition op may be
// answered now. See SetInfixConditionLoaded.
func (r *Runner) infixConditionPresent(op string) bool {
	return r.infixConditionLoaded == nil || r.infixConditionLoaded(r, op)
}

// regexOperatorUsed tells the dialect that `=~` ran. See
// SetRegexOperatorLoads.
func (r *Runner) regexOperatorUsed() {
	if r.regexOperatorLoads != nil {
		r.regexOperatorLoads(r)
	}
}
