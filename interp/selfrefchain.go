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

// selfReferenceTheReadReaches walks the references from name and answers the
// reference aimed at its own name the walk reaches first, where that is not
// name itself and the walk gets there inside the dialect's depth. A read
// through name reads what that self reference reads.
//
// **Whether the walk meets a self reference decides the read**, and not the
// depth the walk would otherwise give up at. Measured 2026-12-28 on bash
// 5.3.20, script files, five runs a row, every run identical:
//
//	x=5; f() { local -n x=x; local -n z=x; echo "[$z]"; }; f
//	                    `warning: z: circular name reference`, then `[5]`
//	x=5; f() { local -n x=x; local -n y=x; local -n z=y; echo "[$z]"; }; f
//	                    the same: the walk passes y on its way to x
//	f() { declare -gn q=q; local -n w=q; echo "[$w]"; }; q=4; f
//	                    `w: circular`, and `[]`: q is the shell's own
//	                    self reference, whose read is empty
//	declare -n a=b b=a; echo "[$a]"
//	                    a cycle with no self reference on it, untouched
//
// So the read reaches the self reference and answers as a read of it does,
// warning about the name it started from. A write through the same chain
// still says the depth warning and lands nowhere in this shell: `z=7` there
// leaves the shell's own x at 5 (#7987).
func (r *Runner) selfReferenceTheReadReaches(name string) (string, bool) {
	limit := r.sem().NamerefDepthLimit
	if limit <= 0 {
		// A dialect with no depth of its own already walks the chain to the
		// self reference and reads it there (#7979).
		return "", false
	}
	seen := name
	for range limit + 1 {
		next, ok := r.nameref[seen]
		if !ok || next == "" || next == name {
			return "", false
		}
		if next == seen {
			return seen, seen != name
		}
		seen = next
	}
	return "", false
}

// chainReachesASelfReference reports whether a read through name reads a self
// reference further along its chain, which is said as a circular reference
// however far the walk would have gone. See Runner.selfReferenceTheReadReaches.
func (r *Runner) chainReachesASelfReference(name string) bool {
	_, ok := r.selfReferenceTheReadReaches(name)
	return ok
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
