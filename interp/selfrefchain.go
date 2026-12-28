// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// chainEndsAtAnOutwardSelfReference reports whether target, the name a write
// through a reference resolved to, is a call's reference aimed at its own
// name and refers out to the shell's own name, in the dialect where a write
// through the chain lands there. Measured 2026-12-27 on ksh93u+, `x=5;
// function f { typeset -n x=x; typeset -n z=x; z=3; }; f; echo $x` prints 3,
// where bash 5.3.20 leaves 5 (#7979). See
// Semantics.WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName.
func (r *Runner) chainEndsAtAnOutwardSelfReference(target string) bool {
	return r.referenceResolvesOutward(target) &&
		r.sem().WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName == Yes
}

// outwardSelfReferenceAtTheEnd walks the references from name and answers
// the call's self reference the walk ends on, where that is not name itself
// and a write through the chain lands where it reads. The walk stops at the
// first name aimed at itself, and at the dialect's depth.
func (r *Runner) outwardSelfReferenceAtTheEnd(name string) (string, bool) {
	seen := name
	for range namerefDepth {
		next, ok := r.nameref[seen]
		if !ok {
			return "", false
		}
		if next == seen {
			return seen, seen != name && r.chainEndsAtAnOutwardSelfReference(seen)
		}
		seen = next
	}
	return "", false
}

// elementWriteThroughAChainToASelfReference is an element written through a
// reference aimed at a call's self reference: the write is the self
// reference's own, so it is handed on as one. Measured 2026-12-27 on ksh93u+,
// `x=(a b); function f { typeset -n x=x; typeset -n z=x; z[2]=c; }; f; echo
// ${x[@]}` is `a b c` (#7979).
func (r *Runner) elementWriteThroughAChainToASelfReference(a *syntax.Assign) (*syntax.Assign, bool) {
	if a.Index == nil {
		return nil, false
	}
	end, ok := r.outwardSelfReferenceAtTheEnd(a.Name)
	if !ok {
		return nil, false
	}
	copied := *a
	copied.Name = end
	return &copied, true
}
