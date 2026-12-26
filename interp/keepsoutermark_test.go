// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"testing"

	"github.com/blairham/sh/interp"
)

// TestAMarkThatKeepsTheOuterValueIsFoundThroughTheFilter: a declaration asks
// the registered-name filter before it asks whether a dialect marked the name
// as one whose valueless local keeps the outer value, so the mark has to set
// the filter's bits itself (#6423). The name here is marked and registered
// nowhere else, which is the case where a mark that forgot the filter would
// be read as no mark at all; the unmarked name beside it is the control.
func TestAMarkThatKeepsTheOuterValueIsFoundThroughTheFilter(t *testing.T) {
	out, status := run(t, `KEPT=5 OTHER=5
f() { local KEPT OTHER; echo "[${KEPT-unset}] [${OTHER-unset}]"; }
f
echo "[$KEPT] [$OTHER]"`, func(r *interp.Runner) {
		r.Semantics.ValuelessDeclarationHidesTheOuterValue = interp.Yes
		r.MarkLocalKeepsTheOuterValue("KEPT")
	})
	if want := "[5] [unset]\n[5] [5]\n"; out != want || status != 0 {
		t.Errorf("got %q (status %d), want %q", out, status, want)
	}
}
