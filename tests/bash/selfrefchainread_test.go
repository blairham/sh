// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// A read through a reference to a function's self reference reads what the
// self reference reads, with the circular warning about the name the script
// wrote. **Whether the walk meets a self reference decides**, and not the
// depth the walk would otherwise give up at: a chain into a cycle with no self
// reference on it is still the depth's.
//
// Each row is a transcript measured 2026-12-28 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, five runs a row with every run identical. Before this the walk
// from z gave up at the depth, said `maximum nameref depth (8) exceeded` and
// read nothing, and `unset z` removed z itself (#7987).
//
// The minimal pair is the first row and the last: the same read, through a
// reference to a self reference (circular, the shell's own value) and through
// a reference into a cycle of two (depth, empty).
func TestAReadThroughAReferenceToASelfReferenceReadsWhatItReads(t *testing.T) {
	t.Parallel()
	const (
		pre  = "x=5; f() { local -n x=x; local -n z=x; "
		decl = "X: line 1: local: warning: x: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n"
		cz = "X: line 1: warning: z: circular name reference\n"
	)
	for _, c := range []struct{ name, src, want string }{
		{"pair: a read through it", pre + `echo "[$z]"; }; f; echo "out=$x"`, decl + cz + "[5]\nout=5\n"},
		{"a longer chain", `x=5; f() { local -n x=x; local -n y=x; local -n z=y; echo "[$z]"; }; f`, decl + cz + "[5]\n"},
		{"an element, a length and a default", pre + `echo "[${z[0]}] [${#z}] [${z:-d}]"; }; f`, decl + cz + cz + cz + cz + "[5] [1] [5]\n"},
		{"a replacement", pre + `: "${z/5/six}"; }; f`, decl + cz + cz + cz},
		{"the caller's self reference", `h() { local -n x=x; k; }; k() { local -n z=x; echo "[$z]"; }; x=6; h`, decl + cz + "[6]\n"},
		{
			"the shell's own self reference",
			`f() { declare -gn q=q; local -n w=q; echo "[$w]"; }; q=4; f`,
			"X: line 1: declare: warning: q: circular name reference\n" +
				"X: line 1: warning: q: circular name reference\n" +
				"X: line 1: warning: w: circular name reference\n[]\n",
		},
		{"a write still lands nowhere", pre + `z=7; }; f; echo "out=$x"`, decl + "X: line 1: warning: z: maximum nameref depth (8) exceeded\nout=5\n"},
		{
			"unset removes the self reference",
			pre + `unset z; declare -p x z; }; f; echo "out=$x"`,
			decl + cz + "X: line 1: warning: x: circular name reference\n" +
				"declare -- x\ndeclare -n z=\"x\"\nout=5\n",
		},
		{"pair: a chain into a cycle", `declare -n a=b b=a c=a; echo "[$c]"`, "X: line 1: warning: c: maximum nameref depth (8) exceeded\n[]\n"},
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
