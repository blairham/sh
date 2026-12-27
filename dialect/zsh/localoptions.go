// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// LOCAL_OPTIONS: options a function changes go back when it returns.
//
// # What was measured
//
// Every row below is a probe against zsh 5.9.2, and together they say the
// mechanism is one rule rather than the four or five it first looks like:
//
//  1. Every function call saves the option table as its body starts.
//     Measured: `f() { setopt extendedglob; setopt localoptions }` restores
//     extendedglob, even though it moved *before* the line that asked for the
//     scoping. So the save cannot wait for `setopt localoptions` to run.
//  2. On return, the whole table goes back if `localoptions` is on **at that
//     moment**. Measured both ways: `f() { setopt localoptions; setopt
//     extendedglob; unsetopt localoptions }` leaks the glob option, and with
//     `localoptions` already on globally a function that never mentions it
//     still restores everything it moved.
//  3. `localoptions` itself comes back whatever else does not. Measured, and
//     it is the one row that cannot be explained by rule 2: with the option
//     on globally, `f() { unsetopt localoptions }` leaves it *on* afterwards,
//     though at the return it was off and nothing else was restored.
//  4. A nested call is not special. Each call has a save of its own and asks
//     the same question at its own return, so an inner function with no
//     `setopt` of its own still restores while the outer one runs, as long as
//     `localoptions` is on when it returns.
//  5. `emulate -L` is this and nothing else. Measured: inside `emulate -L
//     zsh` the option reads on, and at the top level — where there is no call
//     to return from — `emulate -L zsh` leaves it on globally, so the *next*
//     function call localizes. See emulate.go, where the letter is now one
//     line.
//
// Rule 5 is why this file exists rather than a second mechanism beside the
// one `emulate -L` already had. That one saved at its own line and restored
// unconditionally, which is rules 1 and 2 both slightly wrong; folding the
// two fixed `f() { setopt extendedglob; emulate -L zsh }` on the way past.
//
// What is *not* localized: traps and patterns have options of their own —
// `localtraps` and `localpatterns` — and measured, `setopt localoptions`
// leaves a trap set in the function installed. The emulation mode travels
// with the table, because a plain `emulate` resets every option and so turns
// `localoptions` off, which is what makes rule 2 answer "no" for it.

// optionBits is one bit per entry in zshOptions, which is what a saved table
// is: a value, so a copy is a snapshot, and small enough that taking one at
// every function call costs nothing worth measuring. TestOptionBitsHoldTheTable
// fails if the table outgrows it.
type optionBits [4]uint64

func (b *optionBits) set(i int) { b[i/64] |= 1 << uint(i%64) }

func (b optionBits) on(i int) bool { return b[i/64]&(1<<uint(i%64)) != 0 }

// optionState is this dialect's whole option namespace at a moment: the
// semantics vector three of the names are, the emulation mode, the store the
// recorded names share, and one bit for each of the rest.
//
// Nothing here is a live pointer into the runner's option state. The vector
// is taken with interp.Runner.KeepSemantics, after which the runner copies it
// before its next change — see swapAxes and setAxis — so holding it as it
// stands is holding what it *was*, and it does not have to be copied to be
// saved. setAxis declining to swap at all when an axis is already where it is
// being put does not weaken that: what it skips is making a copy nobody would
// be able to tell from the one already held. The recorded store is the one
// part that is copied: interp.Runner.GetAssoc hands back a map of its own,
// and restore hands it to SetAssoc, which builds the table afresh.
type optionState struct {
	sem *interp.Semantics
	// dialect is the grammar, and it is saved for the reason the vector is:
	// an emulation replaces it per mode (see emulategrammar.go), so a scope
	// that put the *mode* back and left the grammar behind would be a restore
	// that restores the wrong half of one thing. Held as it stands rather than
	// copied, like the vector and for the same reason — it is swapped
	// copy-on-write and never written through.
	//
	// Options that reach the grammar — `rcquotes`, `extendedglob` — are put
	// back by the loop below as well; that is a second write of a value
	// already restored rather than a disagreement, since the loop's answer is
	// taken from the same moment this pointer is.
	dialect *syntax.Dialect
	// options is the recorded names and the emulation mode, which the
	// runner keeps by value — see interp.DialectOptions — so this is a
	// snapshot as it stands and putting it back is an assignment.
	options interp.DialectOptions
	on      optionBits
	// localOptions is where `localoptions` itself stood, which rule 3 needs
	// separately: it goes back even on the return that restores nothing else.
	localOptions bool
	// gen is interp.Runner.OptionGeneration when the table was taken. A
	// restore that finds the count unmoved has nothing to put back, because
	// every write to anything an option reads moves it — see
	// interp/optiongeneration.go and optionwriters_test.go (#6423).
	gen uint64
}

// localOptionsIndex is where `localoptions` sits in the table, resolved once.
var localOptionsIndex = zshOptionIndex["localoptions"]

func localOptionsOn(r *interp.Runner) bool { return zshOptions[localOptionsIndex].get(r) }

// turnOnLocalOptions sets `localoptions`, which is the only direction any
// caller moves it in.
func turnOnLocalOptions(r *interp.Runner) {
	_ = zshOptions[localOptionsIndex].set(r, true)
}

// shOptionLettersIndex is where `shoptionletters` sits, resolved once for the
// same reason localOptionsIndex is. Read by restore above, which has to ask
// the option what state it was put back into rather than what it was doing.
var shOptionLettersIndex = zshOptionIndex["shoptionletters"]

// localPatternsIndex is where `localpatterns` sits, resolved once for the
// same reason localOptionsIndex is.
var localPatternsIndex = zshOptionIndex["localpatterns"]

// setLocalPatterns moves `localpatterns`, which `emulate -L` turns on beside
// the other two — see emulate.go for why it is three names and for what the
// option does and does not reach here.
func setLocalPatterns(r *interp.Runner, on bool) {
	_ = zshOptions[localPatternsIndex].set(r, on)
}

// liveOptions is every name a save reads one at a time: the ones that can
// move and keep their state somewhere other than the recorded bits, which
// the save takes whole. restoredOptions is the same less the four the
// vector restore already has — `shwordsplit`, `nomatch`, `ksharrays` and
// `localtraps` — since re-setting them would swap in a fresh copy of the
// vector for nothing. Both are indexes into zshOptions, worked out once
// rather than by testing every entry of the table on every function call.
//
// The stored names are left out of both for the same reason the recorded
// ones are (#6423): each reads its bit in the store, the restore writes the
// store back before its loop, so the loop found every one of them already
// where the save had it and called nothing — two dozen reads at every
// function call and every restore, for no write. That holds only while a
// stored name's reading is the store and no name the loop sets moves one;
// TestAStoredNameIsTheStoreAndNothingElse and
// TestNoNameTheRestoreSetsMovesAStoredName hold both.
var liveOptions, restoredOptions []int

func init() {
	// Sized for the whole table up front: most names are live, and growing
	// two slices by doubling from nothing was allocation after allocation at
	// every start for a list whose upper bound is known (#6360).
	liveOptions = make([]int, 0, len(zshOptions))
	restoredOptions = make([]int, 0, len(zshOptions))
	for i := range zshOptions {
		o := &zshOptions[i]
		if o.set == nil || o.recorded || o.stored {
			continue
		}
		liveOptions = append(liveOptions, i)
		switch o.base {
		case "shwordsplit", "nomatch", "ksharrays", "localtraps":
			continue
		}
		restoredOptions = append(restoredOptions, i)
	}
}

// saveOptionState takes the table as it stands.
//
// The three axis-backed names are read like the rest and put back with the
// vector rather than one at a time — see restore — but their bits are still
// recorded, because the loop that reads them is the same loop and skipping
// them would only buy a branch.
//
// The per-name reads are taken once per option write rather than once per
// call: the runner keeps the bits this read last and the write count it read
// them at, and a call that finds the count where it was takes the kept bits.
// Nearly every function call in a plugin moves no option, so nearly every
// save is a copy (#6423).
func saveOptionState(r *interp.Runner) optionState {
	s := optionState{
		sem: r.KeepSemantics(), dialect: r.Dialect, options: r.DialectOptions,
		gen: r.OptionGeneration(),
	}
	if bits, ok := r.CachedOptionBits(); ok {
		s.on = optionBits(bits)
	} else {
		for _, i := range liveOptions {
			if zshOptions[i].get(r) {
				s.on.set(i)
			}
		}
		r.CacheOptionBits(s.on)
	}
	s.localOptions = localOptionsOn(r)
	return s
}

// restore puts the whole table back.
//
// Nothing at all when no option has been written since the save: every
// part of the state below is written only by code that counts the write, so
// an unmoved count is a table already where the save had it.
func (s optionState) restore(r *interp.Runner) {
	if r.OptionGeneration() == s.gen {
		return
	}
	r.MarkOptionsMoved()
	r.RestoreSemantics(s.sem)
	r.Dialect = s.dialect
	// The recorded names and the mode together, which the old code put
	// back as two writes at either end of the loop below. Nothing in the
	// loop reads the mode, so where in the restore it lands is not
	// observable; the recorded names have to be back before the loop for
	// the reason shoptionletters gives below.
	r.DialectOptions = s.options
	// Whether every name the loop wrote now reads what it was written to. A
	// set can be refused -- `exec` and `restricted` keep their state in a
	// shell that is already past the point of moving them -- and then the
	// saved bits are not the table any more.
	settled := true
	for _, i := range restoredOptions {
		o := &zshOptions[i]
		if want := s.on.on(i); o.get(r) != want {
			_ = o.set(r, want)
			settled = settled && o.get(r) == want
		}
	}
	// And the letter set, which is a *table* rather than a bit and so is not
	// put back by the loop above. `shoptionletters` keeps its state in the
	// recorded store, which the wholesale write two lines up has already put
	// back — so the loop reads the name where it is being put, calls nothing,
	// and the tables the option installs stay as the body left them.
	//
	// Measured before this was here: `emulate sh -c ':'; set -f` turned
	// globbing off afterwards, where the reference reads `-f` as `norcs`
	// again, and a function whose body ran `emulate -L sh` left sh's letters
	// standing in its caller (#4518).
	installOptionLetters(r, zshOptions[shOptionLettersIndex].get(r))
	// The table now reads what the save read, so the bits the save took are
	// kept as the table's, and the next save -- the next function call, in a
	// plugin that opens every function with `emulate -L` -- copies them
	// rather than reading every option again (#6423).
	if settled {
		r.CacheOptionBits(s.on)
	}
}

// restoreIfLocal is what a function return does with the table its own entry
// saved: rule 2, and rule 3 for the return that answers it "no".
//
// The second branch writes only when there is something to write. A return
// that restores nothing is the overwhelmingly common one, and the store is
// rebuilt on every write, so asking for a state it already holds would put an
// allocation on the way out of every function call in the shell.
func (s optionState) restoreIfLocal(r *interp.Runner) {
	if localOptionsOn(r) {
		s.restore(r)
		return
	}
	if s.localOptions {
		turnOnLocalOptions(r)
	}
}

// registerLocalOptions hangs the save on every function call this runner
// makes. Once per shell; the moment is the substrate's and the table is ours.
func registerLocalOptions(r *interp.Runner) {
	r.AtEveryFunctionCall(func(r *interp.Runner) func() {
		saved := saveOptionState(r)
		return func() { saved.restoreIfLocal(r) }
	})
}
