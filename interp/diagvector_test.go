// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "testing"

// TestALocationReadingMovesNoPerCommandAxis holds Runner.diagVector to its
// premise: the two axes every command asks through it read the same in every
// vector diag can hand back, so skipping diag's location reading for them
// changes no answer (#6423).
//
// Each axis is set in the source vector and then read through every route
// reading — script, standard input, prompt, and a copy — and through diag on a
// runner at a prompt, which builds the prompt's reading. The control is that
// the prompt's reading really is a different vector with a different location,
// so the comparison is not between one vector and itself.
func TestALocationReadingMovesNoPerCommandAxis(t *testing.T) {
	t.Parallel()
	axes := []struct {
		name string
		read func(*Diagnostics) bool
	}{
		{"CommandIsLocatedWhereItsFirstWordEnds", func(d *Diagnostics) bool {
			return d.CommandIsLocatedWhereItsFirstWordEnds
		}},
		{"KilledNoticeIsLocatedAtTheEnclosingMark", func(d *Diagnostics) bool {
			return d.KilledNoticeIsLocatedAtTheEnclosingMark
		}},
	}
	for _, want := range []bool{true, false} {
		d := &Diagnostics{
			CommandIsLocatedWhereItsFirstWordEnds:   want,
			KilledNoticeIsLocatedAtTheEnclosingMark: want,
			Location:                                LocationColonLine,
			PromptLocation:                          LocationNameOnly,
			StdinLocation:                           LocationNameOnly,
		}
		r := newTestRunner(t, &Runner{Diagnostics: d})
		r.AtPrompt = true
		atPrompt := r.diag()
		if atPrompt == d || atPrompt.Location == d.Location {
			t.Fatalf("diag at a prompt handed back the source vector (location %v): the control did not fire", atPrompt.Location)
		}
		readings := map[string]*Diagnostics{
			"ForScript": d.ForScript(), "ForStdin": d.ForStdin(), "ForPrompt": d.ForPrompt(),
			"Clone": d.Clone(), "diag at a prompt": atPrompt,
		}
		for _, a := range axes {
			if got := a.read(r.diagVector()); got != want {
				t.Errorf("diagVector reads %s as %v, want %v", a.name, got, want)
			}
			for route, v := range readings {
				if got := a.read(v); got != want {
					t.Errorf("%s reads %s as %v, want %v: diagVector would answer differently from diag", route, a.name, got, want)
				}
			}
		}
	}
}
