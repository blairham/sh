// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **A substitution among `exec -a`'s words starts its program under that
// name in zsh alone** — Semantics.ExecNameReachesTheProgramsItsCommandStarts.
// Measured 2026-12-25 under `env -i PATH=/usr/bin:/bin`: zsh 5.9.3 writes
// `zz`, GNU bash 5.3.20, bash 3.2.57 and ksh93u+ write `/bin/sh` (#7121).
// The replacement itself is `zz` in all three, which the second line holds.
func TestExecNameReachesASubstitutionInItsWords(t *testing.T) {
	src := "PATH=/usr/bin:/bin\n(exec -a zz /bin/echo $(/bin/sh -c 'echo $0'))\n(exec -a zz /bin/sh -c 'echo $0')\n"
	for name, want := range map[string]string{
		"bash": "/bin/sh\nzz\n",
		"ksh":  "/bin/sh\nzz\n",
		"zsh":  "zz\nzz\n",
	} {
		out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("%s: got %q, want %q", name, out, want)
		}
	}
}
