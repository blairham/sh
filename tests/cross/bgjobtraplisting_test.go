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

// In ksh93 a pipeline element or a background job takes the ignores it was
// started with as a process takes a signal ignored on entry: a handler set
// over one leaves it ignored, and the listing shows an inherited one only
// for a signal at or below the highest one trapped on this side. The
// signals are HUP, INT, ALRM and TERM, which number alike on every platform
// this runs on, so the order the listing reads holds everywhere.
//
// Measured 2026-12-25 on ksh93u+, bash 5.3.20 and dash under `-c` (#7564).
func TestAForkedBoundaryTakesItsIgnoresAsArrived(t *testing.T) {
	for _, tc := range []struct {
		dialect, src, want string
	}{
		// Nothing listed until something is trapped.
		{"ksh", "trap '' HUP; (trap) & wait", ""},
		{"ksh", "trap '' HUP; trap & wait", ""},
		{"ksh", "trap '' INT; (trap) & wait", ""},
		{"ksh", "trap '' HUP; trap | /bin/cat", ""},
		{"ksh", "trap '' HUP; { trap; } | /bin/cat", ""},
		{"ksh", "trap '' HUP; ( (trap) ) & wait", ""},
		// The highest trapped signal decides, in one job: ALRM reaches HUP
		// and not TERM, TERM reaches both, and a reset trap still counts.
		{"ksh", "trap '' HUP TERM; (trap 'echo a' ALRM; trap) & wait", "trap -- 'echo a' ALRM\ntrap -- '' HUP\n"},
		{"ksh", "trap '' HUP ALRM; (trap 'echo t' TERM; trap) & wait", "trap -- 'echo t' TERM\ntrap -- '' ALRM\ntrap -- '' HUP\n"},
		{"ksh", "trap '' HUP; (trap x TERM; trap - TERM; trap) & wait", "trap -- '' HUP\n"},
		{"ksh", "trap '' TERM; (trap x ALRM; trap - ALRM; trap 'echo h' HUP; trap) & wait", "trap -- 'echo h' HUP\n"},
		// A handler over an ignore the boundary was crossed with stays an
		// ignore; over one it was not, it is the handler.
		{"ksh", "trap '' TERM; (trap 'echo t' TERM; trap) & wait", "trap -- '' TERM\n"},
		{"ksh", "trap '' TERM; { trap 'echo t' TERM; trap; } | /bin/cat", "trap -- '' TERM\n"},
		{"ksh", "(trap 'echo y' INT; trap) & wait", "trap -- '' INT\n"},
		{"ksh", "{ (trap 'echo y' INT; trap); } & wait", "trap -- '' INT\n"},
		{"ksh", "{ trap 'echo y' INT; trap 'echo t' TERM; trap; } & wait", "trap -- 'echo t' TERM\ntrap -- '' INT\n"},
		{"ksh", "{ trap - INT; trap; } & wait", ""},
		// The controls: `( … )` alone, a substitution and the element the
		// shell runs itself are no fork, a pipeline element arrives with no
		// INT ignore, and the other dialects list what was set.
		{"ksh", "trap '' HUP; (trap)", "trap -- '' HUP\n"},
		{"ksh", "trap '' HUP; echo \"$(trap)\"", "trap -- '' HUP\n"},
		{"ksh", "trap '' HUP; : | trap", "trap -- '' HUP\n"},
		{"ksh", "trap '' TERM; (trap 'echo t' TERM; trap)", "trap -- 'echo t' TERM\n"},
		{"ksh", "trap '' TERM; : | { trap 'echo t' TERM; trap; }", "trap -- 'echo t' TERM\n"},
		{"ksh", "{ trap 'echo y' INT; trap; } | /bin/cat", "trap -- 'echo y' INT\n"},
		{"bash", "trap '' HUP; (trap) & wait", "trap -- '' SIGHUP\n"},
		{"bash", "(trap 'echo y' INT; trap) & wait", "trap -- 'echo y' SIGINT\n"},
		{"dash", "trap '' HUP; (trap) & wait", "trap -- '' HUP\n"},
		{"dash", "trap '' TERM; (trap 'echo t' TERM; trap) & wait", "trap -- 'echo t' TERM\n"},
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
