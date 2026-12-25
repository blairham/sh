// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// valuelessLocalKeepsTheFreeze reports whether a `local` operand with no
// value, over a name that is frozen, is taken without a word and leaves the
// frozen binding standing — see Semantics.ValuelessLocalKeepsAFrozenBinding.
//
// Asked only where the operand carries no value, the name is frozen, the
// running call has not declared it already, and the dialect refuses a
// declaration's shadow of a freeze at all: everywhere else the shadow or the
// refusal it already meets is the whole answer. The binding a dash `local`
// makes starts as a copy of the outer one, freeze and value alike, and is put
// back at the return; with nothing written in between the copy and the
// original cannot be told apart, so the operand declares nothing at all.
func (r *Runner) valuelessLocalKeepsTheFreeze(name string, hasValue bool) bool {
	if hasValue || len(r.scopes) == 0 || !r.attrHas(name, attrReadonly) {
		return false
	}
	if sc := r.scopes[len(r.scopes)-1]; sc != nil && sc.shadowsValue(name) {
		// The running call's own cell: no shadow is refused there, see
		// declarationShadowRefused.
		return false
	}
	if r.sem().DeclarationMayShadowAReadonly != No {
		// The shadow is taken, or the question above it is unanswered and
		// declarationShadowRefused says so.
		return false
	}
	return r.ask(r.sem().ValuelessLocalKeepsAFrozenBinding,
		"a valueless `local` over a readonly name")
}
