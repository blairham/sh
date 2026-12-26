// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// ksh93u+ reads a `<( )` body with the read that holds it, though a `$( )`
// body waits for the run: at the top level that is the line, so a body that
// will not parse refuses the line before any of it runs, and inside a `$( )`
// it is that substitution's read, made as it runs and under its brace rule
// (#7106). Measured 2026-12-26 on ksh93u+ 2012-08-01 at /bin/ksh with `-c`,
// standard input on the null device; each row is that run's output and status.
func TestAProcessSubstitutionIsReadWithTheReadThatHoldsIt(t *testing.T) {
	const (
		fi    = "syntax error at line 1: `fi' unexpected"
		brace = "syntax error at line 1: `}' unexpected"
	)
	for _, c := range []struct {
		src, out, err string
		status        int
	}{
		// With the line: nothing on it runs, a branch nothing takes included.
		{"echo pre; echo <(fi); echo post", "", fi, 3},
		{"echo pre; false && echo <(fi); echo post", "", fi, 3},
		{"echo pre; echo hi > >(fi); echo post", "", fi, 3},
		// With a `$( )` body, read when it runs.
		{"echo pre; echo $(read l < <(fi)); echo post", "pre\n", fi, 3},
		{"echo pre; echo $(echo <(echo })); echo post", "pre\n", brace, 3},
		{"echo $(echo <(echo }x))", "", brace, 3},
		{"echo $(read l < <(read m < <(echo })))", "", brace, 3},
		{"false && echo $(echo <(echo })); echo s=$?", "s=1\n", "", 0},
		// The controls: the top level, a group open in the body, a brace not
		// beginning the word, a quoted one.
		{"read l < <(echo }); echo $l", "}\n", "", 0},
		{"echo $( { read l < <(echo }); echo $l; } )", "}\n", "", 0},
		{"echo $(read l < <(echo x}); echo $l)", "x}\n", "", 0},
		{`echo $(read l < <(echo "}"); echo $l)`, "}\n", "", 0},
	} {
		out, st := runKsh(t, t.TempDir(), c.src)
		bad := st != c.status
		if c.err != "" {
			bad = bad || !strings.HasPrefix(out, c.out) ||
				!strings.HasSuffix(strings.TrimSuffix(out, "\n"), c.err)
		} else {
			bad = bad || out != c.out
		}
		if bad {
			t.Errorf("%q: %q (status %d), want %q then %q at %d", c.src, out, st, c.out, c.err, c.status)
		}
	}
}
