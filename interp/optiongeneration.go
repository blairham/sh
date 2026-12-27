// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// A count of option writes, so that a dialect saving its option table at
// every function call can tell "nothing has moved since I last read it"
// without reading it again.
//
// zsh's LOCAL_OPTIONS is the reader (dialect/zsh/localoptions.go). It saves
// the whole table as every function body starts and, when the option is on
// at the return, compares the whole table again to put back what moved. That
// is about ninety option getters each way, spread over the fields below and
// the semantics vector, and in a highlighter that calls small functions by
// the hundred per keystroke almost none of those calls moves an option.
// Measured on main before this (#6423): the save alone was 3.8k instructions
// a call and the compare 7k a return, against real zsh's few hundred for both.
//
// So every write to option state counts itself here — MarkOptionsMoved — and
// a reader holds the count it read at. Equal counts mean equal state, which
// is what lets the save reuse the bits it read last time and the restore do
// nothing at all.
//
// **The count is only as good as its coverage.** A write that does not mark
// is a save that reuses stale bits and a restore that skips a put-back the
// script can see. dialect/zsh/optionwriters_test.go holds the coverage: it
// finds every field an option setter moves, and fails on any write to one of
// them, anywhere in the tree, from a function that does not mark.

// optionCache is what a dialect last read of its option table, and the count
// it read at. Held on the runner rather than by the dialect so that a clone
// carries the copy that is true of it: clone copies both fields, and a
// subshell's own writes then move its own count.
type optionCache struct {
	gen  uint64
	ok   bool
	bits [4]uint64
}

// MarkOptionsMoved records that option state is about to change, or has.
// Every write to a field an option reads calls it, in the function that
// writes — see dialect/zsh/optionwriters_test.go, which fails on one that
// does not.
func (r *Runner) MarkOptionsMoved() { r.optionGen++ }

// OptionGeneration is the count of option writes so far. Two equal readings
// mean nothing an option reads has been written between them.
func (r *Runner) OptionGeneration() uint64 { return r.optionGen }

// CachedOptionBits returns the bits last given to CacheOptionBits, when no
// option has been written since.
func (r *Runner) CachedOptionBits() ([4]uint64, bool) {
	if r.optionCache.ok && r.optionCache.gen == r.optionGen {
		return r.optionCache.bits, true
	}
	return [4]uint64{}, false
}

// CacheOptionBits keeps bits as what the option table reads now, until the
// next option write.
func (r *Runner) CacheOptionBits(bits [4]uint64) {
	r.optionCache = optionCache{gen: r.optionGen, ok: true, bits: bits}
}
