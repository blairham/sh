// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// A write through a reference to a function's self reference says what its
// route says. **The route decides**, and the chain is the same in every row:
// the declaration that makes locals reaches the self reference and aims it,
// and every other route writes through the name, lands nowhere, and says the
// assignment's depth warning beside whatever the route's own look at the name
// says.
//
// Each row is a transcript measured 2026-12-28 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, five runs a row with every run identical. Before this the
// arithmetic said the depth warning alone, the loop re-aimed z at q, the
// prefix said nothing and handed the child z=1, `export` and `readonly` put
// their letter on z, and the declarations said the depth warning at 0 (#8008).
//
// The minimal pair is the first two rows: the same value written to the same
// name, by the declaration (x aimed at y) and by the plain assignment (the
// depth warning, x untouched).
func TestAWriteThroughAReferenceToASelfReferenceSaysWhatItsRouteSays(t *testing.T) {
	t.Parallel()
	const (
		pre  = "x=5; f() { local -n x=x; local -n z=x; "
		decl = "X: line 1: local: warning: x: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n"
		cz    = "X: line 1: warning: z: circular name reference\n"
		cx    = "X: line 1: warning: x: circular name reference\n"
		depth = "X: line 1: warning: z: maximum nameref depth (8) exceeded\n"
		bad   = ": `1': invalid variable name for name reference\n"
		after = `echo "st=$?"; declare -p x z; }; f; echo "out=$x"`
		kept  = "declare -n x=\"x\"\ndeclare -n z=\"x\"\nout=5\n"
	)
	for _, c := range []struct{ name, src, want string }{
		{
			"pair: the declaration aims the self reference",
			pre + "typeset z=y; " + after,
			decl + cz + cx + "st=0\ndeclare -n x=\"y\"\ndeclare -n z=\"x\"\nout=5\n",
		},
		{"pair: the assignment lands nowhere", pre + "z=y; " + after, decl + depth + "st=0\n" + kept},
		{"declare with a value no name", pre + "declare z=1; " + after, decl + cz + cx + "X: line 1: declare" + bad + "st=1\n" + kept},
		{"local with a value no name", pre + "local z=1; " + after, decl + cz + cx + "X: line 1: local" + bad + "st=1\n" + kept},
		{
			"a longer chain",
			`x=5; f() { local -n x=x; local -n y=x; local -n z=y; declare z=1; echo "st=$?"; }; f`,
			decl + cz + cx + "X: line 1: declare" + bad + "st=1\n",
		},
		{"arithmetic", pre + "((z=3)); " + after, decl + cz + depth + "st=0\n" + kept},
		{"arithmetic that reads first", pre + "((z+=3)); " + after, decl + cz + cz + depth + "st=0\n" + kept},
		{"let", pre + "let z=3; " + after, decl + cz + depth + "st=0\n" + kept},
		{"a for loop", pre + `for z in q; do echo "[$z]"; done; ` + after, decl + depth + cz + "[5]\nst=0\n" + kept},
		{"a prefix", pre + "z=1 true; " + after, decl + cz + "st=0\n" + kept},
		{
			"a prefix hands the child the self reference's name",
			pre + `z=1 /usr/bin/env | while read -r l; do case $l in x=*|z=*) echo "$l";; esac; done; }; f`,
			decl + cz + "x=1\n",
		},
		{"export", pre + "export z=1; " + after, decl + depth + cz + "st=0\n" + kept},
		{"readonly", pre + "readonly z=1; " + after, decl + depth + cz + "st=0\n" + kept},
		{"export with no value", pre + "export z; " + after, decl + cz + "st=0\n" + kept},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var both bytes.Buffer
			code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", c.src, "X"})
			if got := both.String(); got != c.want || code != 0 {
				t.Errorf("%q at %d, want %q at 0", got, code, c.want)
			}
		})
	}
}
