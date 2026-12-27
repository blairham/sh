// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// optionSnapshot is everything an option setter can be seen to have moved:
// every name's state, the recorded names and the mode, the semantics vector
// and the grammar.
type optionSnapshot struct {
	on      []bool
	options interp.DialectOptions
	sem     interp.Semantics
	dialect syntax.Dialect
}

func snapshotOptions(r *interp.Runner) optionSnapshot {
	s := optionSnapshot{options: r.DialectOptions, sem: *r.Semantics}
	if r.Dialect != nil {
		s.dialect = *r.Dialect
	}
	for i := range zshOptions {
		if zshOptions[i].get != nil {
			s.on = append(s.on, zshOptions[i].get(r))
		}
	}
	return s
}

// optionBaseStates are the states a plan is applied from: a fresh shell, one
// whose emulation has already moved every name a mode resets, and one with a
// handful of plugin-style options turned around.
var optionBaseStates = []string{
	``,
	`emulate sh`,
	`emulate ksh`,
	`emulate csh`,
	`emulate -R sh`,
	`setopt extendedglob rcquotes warncreateglobal typesetsilent noshortloops ksharrays shwordsplit nonomatch localtraps`,
}

// sameSnapshot compares two snapshots, a func-valued field by identity:
// reflect.DeepEqual calls every two non-nil funcs different, so the vector's
// width and delimiter hooks would read as moved on any comparison at all.
func sameSnapshot(a, b optionSnapshot) bool {
	return reflect.DeepEqual(a.on, b.on) && reflect.DeepEqual(a.options, b.options) &&
		sameFields(reflect.ValueOf(a.sem), reflect.ValueOf(b.sem)) &&
		sameFields(reflect.ValueOf(a.dialect), reflect.ValueOf(b.dialect))
}

func sameFields(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Func:
		return a.Pointer() == b.Pointer()
	case reflect.Struct:
		for i := range a.NumField() {
			if !sameFields(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	}
	if !a.CanInterface() {
		return fmt.Sprint(a) == fmt.Sprint(b)
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

func optionRunnerIn(t *testing.T, state string) (*interp.Runner, *bytes.Buffer) {
	t.Helper()
	r := optionStateRunner(t)
	var out bytes.Buffer
	r.Stdout, r.Stderr = &out, &out
	if state != "" {
		f, err := syntax.Parse(state, Dialect())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(context.Background(), f); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	return r, &out
}

// emulationPlan.apply sets only the names that are not already where the plan
// puts them. That is sound only if setting a name to the state it holds does
// nothing at all, so every setter a plan can reach is held to it here, from
// every base state: nothing written, and nothing an option can move moved.
func TestSettingAnOptionToItsOwnStateChangesNothing(t *testing.T) {
	for _, state := range optionBaseStates {
		// Every settable name that is not recorded, and not liveOptions: that
		// list leaves the stored names out (#6423), and a plan can still set
		// one of them.
		for i := range zshOptions {
			o := &zshOptions[i]
			if o.set == nil || o.recorded {
				continue
			}
			r, out := optionRunnerIn(t, state)
			before := snapshotOptions(r)
			_ = o.set(r, o.get(r))
			if after := snapshotOptions(r); !sameSnapshot(before, after) {
				t.Errorf("from %q: setting %s to its own state moved the option table", state, o.base)
			}
			if out.Len() != 0 {
				t.Errorf("from %q: setting %s to its own state wrote %q", state, o.base, out.String())
			}
		}
	}
	// The control: the snapshot sees a setter that does move something, so
	// the rows above are not passing because it is blind.
	r, _ := optionRunnerIn(t, ``)
	o := &zshOptions[zshOptionIndex["extendedglob"]]
	before := snapshotOptions(r)
	_ = o.set(r, !o.get(r))
	if sameSnapshot(before, snapshotOptions(r)) {
		t.Fatal("control: flipping extendedglob did not register in the snapshot")
	}
}

// And the plan as a whole lands every runner exactly where setting all of
// its names unconditionally — what apply did before it skipped any — lands
// it, for every mode, both forms, from every base state.
func TestAPlanThatSkipsSettledNamesLandsWhereSettingThemAllDoes(t *testing.T) {
	for _, state := range optionBaseStates {
		for mode := range emulations {
			for _, strict := range []bool{false, true} {
				p := planFor(mode, strict)
				skip, skipOut := optionRunnerIn(t, state)
				p.apply(skip)

				all, allOut := optionRunnerIn(t, state)
				opts := all.DialectOptions
				opts.Merge(&p.value, &p.mask)
				for _, o := range p.over {
					opts.Set(o.i, o.on != zshOptions[o.i].over(all))
				}
				all.DialectOptions = opts
				for _, o := range p.set {
					_ = zshOptions[o.i].set(all, o.on)
				}

				if !sameSnapshot(snapshotOptions(skip), snapshotOptions(all)) {
					t.Errorf("from %q, emulate %s (strict %v): the plan landed elsewhere than setting every name does",
						state, mode, strict)
				}
				if skipOut.String() != allOut.String() {
					t.Errorf("from %q, emulate %s (strict %v): wrote %q, setting every name writes %q",
						state, mode, strict, skipOut.String(), allOut.String())
				}
			}
		}
	}
}
