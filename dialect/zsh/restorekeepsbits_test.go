// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"testing"

	"github.com/blairham/sh/interp"
)

// freshOptionBits reads every live option through its getter, ignoring any
// kept bits.
func freshOptionBits(r *interp.Runner) optionBits {
	var on optionBits
	for _, i := range liveOptions {
		if zshOptions[i].get(r) {
			on.set(i)
		}
	}
	return on
}

// A restore that keeps the saved bits as the table's keeps only bits the
// table really reads: every option flipped one at a time, and every
// emulation mode and the way back from it, each restored and then read again
// through the getters. `exec` and `restricted` refuse to move back, and
// keeping the bits there anyway is the mutant this kills (#6423).
func TestARestoreKeepsBitsThatReadTrue(t *testing.T) {
	kept, checked := 0, 0
	check := func(t *testing.T, what string, r *interp.Runner, s optionState) {
		t.Helper()
		checked++
		s.restore(r)
		bits, ok := r.CachedOptionBits()
		if !ok {
			return
		}
		kept++
		if fresh := freshOptionBits(r); optionBits(bits) != fresh {
			for _, i := range liveOptions {
				if optionBits(bits).on(i) != fresh.on(i) {
					t.Errorf("%s: kept %s=%v, reads %v", what, zshOptions[i].base, optionBits(bits).on(i), fresh.on(i))
				}
			}
		}
	}
	for i := range zshOptions {
		o := &zshOptions[i]
		if o.set == nil {
			continue
		}
		r := optionStateRunner(t)
		s := saveOptionState(r)
		_ = o.set(r, !o.get(r))
		check(t, "flip "+o.base, r, s)
	}
	for _, mode := range []string{"sh", "ksh", "csh", "zsh"} {
		for _, strict := range []bool{false, true} {
			r := optionStateRunner(t)
			s := saveOptionState(r)
			planFor(mode, strict).apply(r)
			check(t, "emulate "+mode, r, s)
			// And from inside the emulation back to it.
			s2 := saveOptionState(r)
			planFor("zsh", true).apply(r)
			check(t, "emulate "+mode+" then zsh", r, s2)
		}
	}
	// Most restores put every option back and keep their bits. A restore
	// that never kept any would pass every check above while checking
	// nothing, so the count is part of the test.
	if kept*2 < checked {
		t.Errorf("only %d of %d restores kept their bits", kept, checked)
	}
	t.Logf("%d of %d restores kept their bits", kept, checked)
}
