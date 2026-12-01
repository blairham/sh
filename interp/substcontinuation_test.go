// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"testing"

	"github.com/blairham/sh/interp"
)

// Diagnostics.SubstitutionBodySkipsTheCommandsContinuations and
// SubstitutionBodyCountsAnAssignmentsContinuations, each way, on the rows
// that part them (#7105). The body's echo is on physical line 4.
func TestASubstitutionBodysLinesByTheCommandsContinuations(t *testing.T) {
	const word = ":\necho a \\\n$(\necho L=$LINENO\n)\n"
	const assign = ":\nx=\\\n$(\necho L=$LINENO\n) eval 'echo $x'\n"
	for _, c := range []struct {
		name         string
		skip, assign bool
		src, want    string
	}{
		{"counted", false, false, word, "a L=4\n"},
		{"skipped", true, false, word, "a L=3\n"},
		{"skipped in an assignment", true, false, assign, "L=3\n"},
		{"kept in an assignment", true, true, assign, "L=4\n"},
		{"kept only in an assignment", true, true, word, "a L=3\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runUnderBashWith(t, c.src, func(r *interp.Runner) {
				r.Diagnostics.SubstitutionBodySkipsTheCommandsContinuations = c.skip
				r.Diagnostics.SubstitutionBodyCountsAnAssignmentsContinuations = c.assign
				r.SetProgramText(c.src)
			})
			if out != c.want {
				t.Errorf("%q: wrote %q, want %q", c.src, out, c.want)
			}
		})
	}
}
