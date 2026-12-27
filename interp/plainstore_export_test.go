// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// SetPlainScalarStoreShortcutForTest switches the plain store on or off and
// returns what it was, so a test can run the same script both ways.
func SetPlainScalarStoreShortcutForTest(on bool) (was bool) {
	was, plainScalarStoreShortcut = plainScalarStoreShortcut, on
	return was
}

// StoresAPlainScalarForTest is storesAPlainScalar, for a test that has to show
// the shortcut is reached at all.
func StoresAPlainScalarForTest(r *Runner, a *syntax.Assign) bool {
	return r.storesAPlainScalar(a)
}

// SetAssignmentsAloneShortcutForTest switches assignmentsAloneCommand on or
// off and returns what it was, so a test can run the same script both ways.
func SetAssignmentsAloneShortcutForTest(on bool) (was bool) {
	was, assignmentsAloneShortcut = assignmentsAloneShortcut, on
	return was
}

// SetPlainArithShortcutForTest switches plainArithValue on or off and returns
// what it was, so a test can run the same script both ways.
func SetPlainArithShortcutForTest(on bool) (was bool) {
	was, plainArithShortcut = plainArithShortcut, on
	return was
}

// PlainStoreHandedOnForTest is how many assignments the plain store handed to
// the full road after expanding their value.
func PlainStoreHandedOnForTest(r *Runner) int { return r.plainStoreHandedOn }

// SetPlainAssignValueShortcutForTest switches plainAssignValue on or off and
// returns what it was, so a test can run the same script both ways.
func SetPlainAssignValueShortcutForTest(on bool) (was bool) {
	was, plainAssignValueShortcut = plainAssignValueShortcut, on
	return was
}

// PlainAssignValueForTest is plainAssignValue, for a test that has to show the
// route is reached at all.
func PlainAssignValueForTest(r *Runner, w *syntax.Word) (string, bool) {
	return r.plainAssignValue(w)
}

// SetPlainArithStoreShortcutForTest switches the plain arithmetic and loop
// stores on or off and returns what they were, so a test can run the same
// script both ways.
func SetPlainArithStoreShortcutForTest(on bool) (was bool) {
	was, plainArithStoreShortcut = plainArithStoreShortcut, on
	return was
}

// PlainArithStoresForTest and PlainLoopStoresForTest are how many stores the
// two routes in interp/plainarithstore.go made.
func PlainArithStoresForTest(r *Runner) int { return r.plainArithStores }

func PlainLoopStoresForTest(r *Runner) int { return r.plainLoopStores }

// SetPlainQuotedShortcutForTest switches plainQuotedValue on or off and
// returns what it was, so a test can run the same script both ways.
func SetPlainQuotedShortcutForTest(on bool) (was bool) {
	was, plainQuotedShortcut = plainQuotedShortcut, on
	return was
}

// PlainQuotedValueForTest is plainQuotedValue, for a test that has to show the
// route is reached at all.
func PlainQuotedValueForTest(r *Runner, w *syntax.Word) (string, bool) {
	return r.plainQuotedValue(w)
}

// PlainUnsplitParamValueForTest is plainUnsplitParamValue, for the reach test.
func PlainUnsplitParamValueForTest(r *Runner, w *syntax.Word) (string, bool) {
	return r.plainUnsplitParamValue(w)
}

// SetPlainElementShortcutForTest switches plainElementRead on or off and
// returns what it was, so a test can run the same script both ways.
func SetPlainElementShortcutForTest(on bool) (was bool) {
	was, plainElementShortcut = plainElementShortcut, on
	return was
}

// PlainElementReadForTest is plainElementRead of a word that is one
// expansion, for a test that has to show the route is reached at all.
func PlainElementReadForTest(r *Runner, w *syntax.Word) (string, bool) {
	if w == nil || len(w.Spans) != 1 || w.Spans[0].Param == nil {
		return "", false
	}
	return r.plainElementRead(w.Spans[0].Param, false)
}
