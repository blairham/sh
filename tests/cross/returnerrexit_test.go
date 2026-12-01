// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A `return` with a non-zero status is a failing command in the frame it
// returns from in dash, ash and zsh, so a `set -e` in force there ends the
// shell; bash and ksh93 judge only the call. A tested call exempts the
// `return` as it exempts the call.
//
// Measured 2026-12-01 against dash, BusyBox ash (the pinned alpine), zsh 5.9.2
// -f, GNU bash 5.3.20 and ksh93u+ 2012-08-01 (#7083).
// Semantics.FailingReturnIsJudgedInItsFrame has the rest of the rows.
func TestAFailingReturnIsJudgedInItsFrame(t *testing.T) {
	const local = `trap 'echo T' EXIT; f() { local -; set -e; return 1; }; f; echo after`
	const zshLocal = `trap 'echo T' EXIT; f() { setopt localoptions errexit; return 1; }; f; echo after`
	const tested = `f() { local -; set -e; return 1; }; if f; then :; fi; f || echo caught; ! f; echo after`
	for _, c := range []struct {
		dialect, src, want string
		status             int
	}{
		{"dash", local, "T", 1},
		{"ash", local, "T", 1},
		{"zsh", zshLocal, "", 1},
		{"bash", local, "after T", 0},
		{"ksh", `function f { set -e; return 1; }; f; echo after`, "after", 0},
		{"dash", `f() { local -; set -e; false || return; }; f; echo after`, "", 1},
		{"dash", tested, "caught after", 0},
		{"zsh", `f() { setopt localoptions errexit; return 1; }; if f; then :; fi; f || echo caught; echo after`, "caught after", 0},
		{"dash", `f() { local -; set -e; return 0; }; f; echo after`, "after", 0},
	} {
		out, st, err := presets[c.dialect].Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if err != nil {
			t.Fatalf("%s: %s: %v", c.dialect, c.src, err)
		}
		if got := strings.Join(strings.Fields(out), " "); got != c.want || st != c.status {
			t.Errorf("%s: %s\n got %q at %d\nwant %q at %d", c.dialect, c.src, got, st, c.want, c.status)
		}
	}
}
