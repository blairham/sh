// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "context"

// adoptTheEmptyLocals is what a declaration inside an unforked `( … )` or
// `$( … )` leaves in the call around it, in the dialect where it leaves
// anything: an empty, unfrozen local of that name, as a bare `typeset name`
// written in the call would make. The value and the attributes stay in the
// subshell; the binding does not. See
// Semantics.SubshellDeclarationLeavesAnEmptyLocal for the rows (#6489).
func (r *Runner) adoptTheEmptyLocals(ctx context.Context, sub *Runner) {
	if !sub.subshellUnforked || r.sem().SubshellDeclarationLeavesAnEmptyLocal != Yes {
		return
	}
	n := len(r.scopes)
	if n == 0 || len(sub.scopes) < n || !r.scopes[n-1].keyword {
		return
	}
	here, there := r.scopes[n-1], sub.scopes[n-1]
	var names []string
	for _, rec := range there.records {
		if there.shadows(rec.name) && !here.shadows(rec.name) {
			names = append(names, rec.name)
		}
	}
	if len(names) == 0 {
		return
	}
	typeset, ok := r.lookupBuiltin("typeset")
	if !ok {
		return
	}
	status := r.status
	for _, name := range names {
		r.callBuiltin(ctx, "typeset", typeset, []string{name})
	}
	r.status = status
}
