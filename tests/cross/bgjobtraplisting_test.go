// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// In zsh the INT and QUIT ignores a background job takes on are entries of
// its own trap table: listed, taken back by `trap - INT`, replaced by a trap
// of the job's own. bash and dash list nothing of the kind.
//
// Measured 2026-12-02 on zsh 5.9.2, bash 5.3.20 and dash under `-c` (#7505).
func TestABackgroundJobsInterruptIgnoresInItsListing(t *testing.T) {
	both := "trap -- '' INT\ntrap -- '' QUIT\n"
	for _, tc := range []struct {
		dialect, src, want string
	}{
		{"zsh", "(trap) & wait", both},
		{"zsh", "{ trap; } & wait", both},
		{"zsh", "trap & wait", both},
		{"zsh", "trap 'echo x' INT; (trap) & wait", both},
		{"zsh", "trap '' USR1; (trap) & wait", both},
		{"zsh", "(trap '' TERM; trap) & wait", both + "trap -- '' TERM\n"},
		{"zsh", "(trap - INT; trap) & wait", "trap -- '' QUIT\n"},
		{"zsh", "(trap 'echo y' INT; trap) & wait", "trap -- 'echo y' INT\ntrap -- '' QUIT\n"},
		// The controls: a subshell of the job inherits the ignores and
		// hides them, and the other dialects list none.
		{"zsh", "( (trap) ) & wait", ""},
		{"zsh", "{ (trap); } & wait", ""},
		{"bash", "(trap) & wait", ""},
		{"dash", "(trap) & wait", ""},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString}, tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
