// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// The integer base table, asked through a filter of the names ever written
// to it.
//
// Every integer declaration asks Runner.integerBase about its name five times
// or so: whether the empty shadow may take it, whether a base is already
// standing before one is learned from the value, which base the value renders
// in, and again on the way back out. The table is never empty in zsh, which
// records base ten for its own integer parameters, so each of those questions
// was a hashed probe of a table of a dozen names, about an ordinary name that
// was never in it. A highlighter declares some forty integers a call (#6423).
//
// So every write to the table goes through setIntegerBase, which records the
// name in integerBaseNames first, and the reads on the declaration path ask the
// filter before the table. The filter only grows: a deleted name is still held,
// which costs a probe and answers rightly. A clone copies it with the rest of
// the runner (`c := *r`), beside its copy of the table.
//
// TestEveryIntegerBaseWriteGoesThroughTheFilter fails when a write to the table
// appears anywhere but here, which is the one way this can go wrong.

// setIntegerBase records base as name's.
func (r *Runner) setIntegerBase(name string, base int) {
	if r.integerBase == nil {
		r.integerBase = map[string]int{}
	}
	r.integerBaseNames.add(name)
	r.integerBase[name] = base
}

// putIntegerBase is setIntegerBase where present, and the record taken away
// where not: what a scope's return puts back.
func (r *Runner) putIntegerBase(name string, base int, present bool) {
	if !present {
		delete(r.integerBase, name)
		return
	}
	r.setIntegerBase(name, base)
}

// integerBaseOf is name's recorded base and whether it has one, asking the
// filter before the table.
func (r *Runner) integerBaseOf(name string) (int, bool) {
	if !r.integerBaseNames.mayHold(name) {
		return 0, false
	}
	base, ok := r.integerBase[name]
	return base, ok
}

// integerBaseNamed is integerBaseOf's base alone, zero where there is none.
func (r *Runner) integerBaseNamed(name string) int {
	base, _ := r.integerBaseOf(name)
	return base
}
