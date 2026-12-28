// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// selfRefChainRow is one `-c` transcript, both streams on one pipe.
type selfRefChainRow struct{ name, src, want string }

// runSelfRefChainRows runs each row as `bash -c SRC X` and wants its
// transcript byte for byte, at 0.
func runSelfRefChainRows(t *testing.T, rows []selfRefChainRow) {
	t.Helper()
	for _, c := range rows {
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

// A write through the call's own reference to a self reference with no cell
// of the shell's behind it is a write over a reference that resolves
// outward. **Whether the shell has a cell of the self reference's name
// decides**: the same chain aims the self reference when there is one, and
// aims the reference written when there is none.
//
// Each row is a transcript measured 2026-12-28 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, five runs a row with every run identical, and the same as
// script files. Before this every declaration row said the depth warning at 0
// and aimed nothing, `export` and `readonly` put their letter on w and said
// one warning, and the shell's own x with no cell was aimed as if it had one
// (#8018).
//
// The minimal pair is the first two rows: the same line with and without
// `x=5` in front of it.
func TestAWriteThroughAChainToASelfReferenceWithNoCellAimsTheReferenceWritten(t *testing.T) {
	t.Parallel()
	const (
		own   = "f() { local -n x=x; local -n z=x; declare z=y; echo \"st=$?\"; declare -p x z; }; f"
		xpair = "X: line 1: local: warning: x: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n"
		cx    = "X: line 1: warning: x: circular name reference\n"
		cz    = "X: line 1: warning: z: circular name reference\n"
		zd    = "X: line 1: warning: z: maximum nameref depth (8) exceeded\n"
		pre   = "f() { declare -gn q=q; local -n w=q; "
		after = `echo "st=$?"; declare -p w; }; f`
		qpair = "X: line 1: declare: warning: q: circular name reference\n" +
			"X: line 1: warning: q: circular name reference\n"
		cw    = "X: line 1: warning: w: circular name reference\n"
		depth = "X: line 1: warning: w: maximum nameref depth (8) exceeded\n"
		bad   = ": `1': invalid variable name for name reference\nst=1\n"
		kept  = "declare -n w=\"q\"\n"
		aimsZ = "st=0\ndeclare -n x=\"x\"\ndeclare -n z=\"y\"\n"
		aimsX = "st=0\ndeclare -n x=\"y\"\ndeclare -n z=\"x\"\n"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{"pair: no cell aims the reference written", own, xpair + cz + cz + aimsZ},
		{"pair: a cell aims the self reference", "x=5; " + own, xpair + cz + cx + aimsX},
		{"a declared cell is a cell", "declare x; " + own, xpair + cz + cx + aimsX},
		{"a caller's local is no cell", "g() { local x; " + own + "; }; g", xpair + cz + cz + aimsZ},
		{"the shell's own self reference", pre + "declare w=y; " + after, qpair + cw + cw + "st=0\ndeclare -n w=\"y\"\n"},
		{"a value no name", pre + "declare w=1; " + after, qpair + cw + cw + "X: line 1: declare" + bad + kept},
		{"local with a value no name", pre + "local w=1; " + after, qpair + cw + cw + "X: line 1: local" + bad + kept},
		{"a refused letter", pre + "declare -x w=1; " + after, qpair + cw + cw + "X: line 1: declare" + bad + kept},
		{"a letter with a name", pre + "declare -x w=y; " + after, qpair + cw + cw + "st=0\ndeclare -nx w=\"y\"\n"},
		{"no value", pre + "declare w; " + after, qpair + cw + cw + "st=0\n" + kept},
		{"the reference letter with no value", pre + "declare -n w; " + after, qpair + cw + cw + cw + "st=0\n" + kept},
		{"an append", pre + "declare w+=y; " + after, qpair + cw + cw + "st=0\ndeclare -n w=\"qy\"\n"},
		{"the integer letter", pre + "declare -i w=y; " + after, qpair + cw + cw + "st=1\ndeclare -in w=\"q\"\n"},
		{"export", pre + "export w=1; " + after, qpair + depth + cw + depth + "st=0\n" + kept},
		{"readonly", pre + "readonly w=1; " + after, qpair + depth + cw + depth + "st=0\n" + kept},
		{"export with no value", pre + "export w; " + after, qpair + cw + depth + "st=0\n" + kept},
		{"export -n", pre + "export -n w; " + after, qpair + cw + "st=0\n" + kept},
		{
			"export with no cell behind the call's own",
			`f() { local -n x=x; local -n z=x; export z=1; echo "st=$?"; declare -p z; }; f`,
			xpair + zd + cz + zd + "st=0\ndeclare -n z=\"x\"\n",
		},
		{
			"export with a cell behind the call's own",
			`x=5; f() { local -n x=x; local -n z=x; export z=1; echo "st=$?"; declare -p z; }; f`,
			xpair + zd + cz + "st=0\ndeclare -n z=\"x\"\n",
		},
		{
			"a caller's self reference",
			`g() { local -n w=q; declare w=y; echo "st=$?"; declare -p w; }; f() { local -n q=q; g; }; f`,
			"X: line 1: local: warning: q: circular name reference\nX: line 1: warning: q: circular name reference\n" +
				cw + cw + "st=0\ndeclare -n w=\"y\"\n",
		},
		{
			"control: a reference the call did not make",
			`f() { declare -gn q=q; declare -gn w=q; declare w=y; echo "st=$?"; declare -p w; }; f`,
			qpair + cw + cw + "st=0\ndeclare -- w=\"y\"\n",
		},
	})
}

// A declaration refused over a chain to the call's own self reference leaves
// no letter anywhere. **The refusal decides whether the letters land**: the
// value is refused before them. Measured 2026-12-28 on GNU bash 5.3.20, as
// above. Before this the letter was left on z (`declare -nx z="x"`, #8018).
func TestARefusedDeclarationOverAChainToASelfReferenceLeavesNoLetter(t *testing.T) {
	t.Parallel()
	const (
		pre  = "x=5; f() { local -n x=x; local -n z=x; "
		post = `echo "st=$?"; declare -p x z; }; f`
		warn = "X: line 1: local: warning: x: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n" +
			"X: line 1: warning: z: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n"
		bad  = ": `1': invalid variable name for name reference\nst=1\n"
		kept = "declare -n x=\"x\"\ndeclare -n z=\"x\"\n"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{"declare -x", pre + "declare -x z=1; " + post, warn + "X: line 1: declare" + bad + kept},
		{"declare -i", pre + "declare -i z=1; " + post, warn + "X: line 1: declare" + bad + kept},
		{"declare -r", pre + "declare -r z=1; " + post, warn + "X: line 1: declare" + bad + kept},
		{"typeset -t", pre + "typeset -t z=1; " + post, warn + "X: line 1: typeset" + bad + kept},
	})
}

// A reference letter with a value over a reference in a call's own cycle
// says the name's circular warning twice and then re-aims it, as it does over
// the shell's own cycle. **The reference letter's value decides**: a name says
// the pair, the name itself says the self reference's pair first, and a value
// that is no name says nothing but its refusal. Measured 2026-12-28 on GNU
// bash 5.3.20, as above. Before this the call's own cycle said nothing
// (#8018).
func TestAReferenceLetterOverACallsOwnCycleSaysThePair(t *testing.T) {
	t.Parallel()
	const (
		chain = "x=5; f() { local -n x=x; local -n z=x; "
		post  = `echo "st=$?"; declare -p x z; }; f`
		xpair = "X: line 1: local: warning: x: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n"
		cz    = "X: line 1: warning: z: circular name reference\n"
		ca    = "X: line 1: warning: a: circular name reference\n"
		aimsZ = "st=0\ndeclare -n x=\"x\"\ndeclare -n z=\"y\"\n"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{"declare -n over a chain", chain + "declare -n z=y; " + post, xpair + cz + cz + aimsZ},
		{"local -n over a chain", chain + "local -n z=y; " + post, xpair + cz + cz + aimsZ},
		{
			"a value no name",
			chain + "declare -n z=1; " + post,
			xpair + "X: line 1: declare: `1': invalid variable name for name reference\n" +
				"st=1\ndeclare -n x=\"x\"\ndeclare -n z=\"x\"\n",
		},
		{
			"a cycle",
			`f() { declare -n a=b b=a; declare -n a=c; echo "st=$?"; declare -p a; }; f`,
			ca + ca + "st=0\ndeclare -n a=\"c\"\n",
		},
		{
			"aimed at itself",
			`f() { declare -n a=b b=a; typeset -n a=a; echo "st=$?"; declare -p a; }; f`,
			"X: line 1: typeset: warning: a: circular name reference\n" + ca + ca + ca + "st=0\ndeclare -n a=\"a\"\n",
		},
		{
			"from a callee",
			`g() { declare -n a=c; echo "st=$?"; declare -p a; }; f() { declare -n a=b b=a; g; }; f`,
			ca + ca + "st=0\ndeclare -n a=\"c\"\n",
		},
		{
			"over the call's own self reference",
			`f() { local -n x=x; declare -n x=c; echo "st=$?"; declare -p x; }; f`,
			xpair + "X: line 1: warning: x: circular name reference\nX: line 1: warning: x: circular name reference\n" +
				"st=0\ndeclare -n x=\"c\"\n",
		},
	})
}
