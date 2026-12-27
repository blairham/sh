// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"testing"

	"github.com/blairham/sh/interp"
)

// A stored name is left out of the save and the restore loop, because its
// state is the recorded store, which both take whole (#6423). That is sound
// on two conditions, and each is held here from every base state:
//
//   - its reading is the store and nothing else, so putting the store back
//     puts it back, whatever its setter moved beside it;
//   - no name the loop does set moves it, so the loop's writes cannot undo
//     what the store put back.
func TestAStoredNameIsTheStoreAndNothingElse(t *testing.T) {
	stored := 0
	for i := range zshOptions {
		if zshOptions[i].stored {
			stored++
			if zshOptions[i].recorded {
				t.Errorf("%s is both stored and recorded", zshOptions[i].base)
			}
		}
	}
	if want := 20; stored < want {
		t.Fatalf("only %d stored names, want at least %d: the rows below would check too little", stored, want)
	}
	for _, state := range optionBaseStates {
		moved := 0
		for i := range zshOptions {
			o := &zshOptions[i]
			if !o.stored {
				continue
			}
			r, _ := optionRunnerIn(t, state)
			was, store := o.get(r), r.DialectOptions
			_ = o.set(r, !was)
			if o.get(r) == was {
				continue
			}
			moved++
			r.DialectOptions = store
			if got := o.get(r); got != was {
				t.Errorf("from %q: %s reads %v once the store is put back, want %v", state, o.base, got, was)
			}
		}
		if moved < stored {
			t.Errorf("from %q: only %d of %d stored names moved", state, moved, stored)
		}
	}
}

func TestNoNameTheRestoreSetsMovesAStoredName(t *testing.T) {
	storedStates := func(r *interp.Runner) []bool {
		var on []bool
		for i := range zshOptions {
			if zshOptions[i].stored {
				on = append(on, zshOptions[i].get(r))
			}
		}
		return on
	}
	same := func(a, b []bool) bool {
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	for _, state := range optionBaseStates {
		for _, i := range restoredOptions {
			o := &zshOptions[i]
			if o.stored {
				t.Fatalf("%s is stored and still in the restore loop", o.base)
			}
			r, _ := optionRunnerIn(t, state)
			before := storedStates(r)
			_ = o.set(r, !o.get(r))
			if !same(before, storedStates(r)) {
				t.Errorf("from %q: setting %s moved a stored name", state, o.base)
			}
		}
	}
	// The control: the comparison sees a stored name move, so the rows above
	// are not passing because it is blind.
	r, _ := optionRunnerIn(t, ``)
	o := &zshOptions[zshOptionIndex["autolist"]]
	before := storedStates(r)
	_ = o.set(r, !o.get(r))
	if same(before, storedStates(r)) {
		t.Fatal("control: flipping autolist did not register")
	}
}
