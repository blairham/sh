// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import (
	"strings"
	"sync"
	"sync/atomic"
)

// The option names a script spells, resolved once each.
//
// `setopt extended_glob warn_create_global typeset_silent ...` opens nearly
// every function a zsh plugin defines, so the same handful of spellings are
// resolved over and over: each one case-folded and stripped of underscores
// into a new string, then looked up through the alias table and the index,
// and again without a `no` where the whole name missed. The answer is a fact
// about the spelling and the two tables, and neither table changes after the
// package is initialized, so it is kept by spelling, exactly as written
// (#6423).
//
// Only a spelling that resolves is kept. A name that is no option is
// diagnosed where it is used, and a script can write any number of those.
// The count bounds what is kept, so a script cannot grow the map without
// limit by spelling names that do resolve: past it, a spelling is resolved
// and not kept.

// resolvedOption is a kept answer: the entry's index, and whether the
// spelling asked for the entry's opposite state.
type resolvedOption struct {
	i   int
	inv bool
}

var (
	resolvedOptions     sync.Map
	resolvedOptionCount atomic.Int32
)

// resolvedOptionLimit is how many spellings are kept.
const resolvedOptionLimit = 4096

// lookupOption is resolveOptionName(normalizeOption(name)), kept by
// spelling. The entry is the table's own, so a caller reads it and does not
// write it.
func lookupOption(name string) (*zshOption, bool, bool) {
	if v, hit := resolvedOptions.Load(name); hit {
		ro, _ := v.(resolvedOption)
		return &zshOptions[ro.i], ro.inv, true
	}
	i, inv, ok := resolveOptionIndex(normalizeOption(name))
	if !ok {
		return nil, false, false
	}
	if resolvedOptionCount.Load() < resolvedOptionLimit {
		if _, loaded := resolvedOptions.LoadOrStore(strings.Clone(name), resolvedOption{i, inv}); !loaded {
			resolvedOptionCount.Add(1)
		}
	}
	return &zshOptions[i], inv, true
}

// resolveOptionIndex is resolveOptionName answering with the entry's index.
func resolveOptionIndex(name string) (int, bool, bool) {
	if i, inv, ok := exactOptionIndex(name); ok {
		return i, inv, true
	}
	rest, ok := strings.CutPrefix(name, "no")
	if !ok {
		return 0, false, false
	}
	i, inv, ok := exactOptionIndex(rest)
	return i, !inv, ok
}

// exactOptionIndex is exactOptionName answering with the entry's index.
func exactOptionIndex(name string) (int, bool, bool) {
	inv := false
	if a, ok := zshOptionAliases[name]; ok {
		name, inv = a.base, a.inv
	}
	i, ok := zshOptionIndex[name]
	return i, inv, ok
}
