// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// Each row in this file is a transcript measured 2026-12-28 on GNU bash
// 5.3.20, `-c` with `X` as `$0`, five runs a row with every run identical,
// and the same read as a script file (#8050).

const (
	// depthIn is the call's own chain to its own self reference, with a cell
	// of the shell's behind the self reference.
	depthIn = "x=5; f() { local -n x=x; local -n z=x; "
	// depthXPair is what the two declarations in depthIn say.
	depthXPair = "X: line 1: local: warning: x: circular name reference\n" +
		"X: line 1: warning: x: circular name reference\n"
	depthCZ = "X: line 1: warning: z: circular name reference\n"
	depthDZ = "X: line 1: warning: z: maximum nameref depth (8) exceeded\n"
)

// An `export` or `readonly` operand over the call's own chain to a self
// reference the shell has a cell behind splits in two. **The self
// reference's cell takes the letter, the operand's takes the value**: the
// shell's own x is exported or frozen, past every call that shadowed it, and
// the shell's own z gets the value with no letter on it. Before this neither
// landed anywhere: x stayed plain and z was not found.
//
// The minimal pair is the first two rows: with no value nothing lands on z.
func TestAnExportOverAChainToASelfReferenceWithACellSplitsTheLetterFromTheValue(t *testing.T) {
	t.Parallel()
	const (
		bare = "; }; f; declare -p x; echo \"${z-unset}\""
		both = "; }; f; declare -p z x"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{"export with no value", depthIn + "export z" + bare, depthXPair + depthCZ + "declare -x x=\"5\"\nunset\n"},
		{
			"export with a value", depthIn + "export z=1" + both,
			depthXPair + depthDZ + depthCZ + "declare -- z=\"1\"\ndeclare -x x=\"5\"\n",
		},
		{"readonly with no value", depthIn + "readonly z" + bare, depthXPair + depthCZ + "declare -r x=\"5\"\nunset\n"},
		{
			"readonly with a value", depthIn + "readonly z=1" + both,
			depthXPair + depthDZ + depthCZ + "declare -- z=\"1\"\ndeclare -r x=\"5\"\n",
		},
		{
			"export -n with a value", depthIn + "export -n z=1" + both,
			depthXPair + depthDZ + depthCZ + "declare -- z=\"1\"\ndeclare -- x=\"5\"\n",
		},
		{
			"export -n takes the letter off", "export " + depthIn + "export -n z" + bare,
			depthXPair + depthCZ + "declare -- x=\"5\"\nunset\n",
		},
		{
			"two operands", depthIn + "export z=1 z=2" + both,
			depthXPair + depthDZ + depthCZ + depthDZ + depthCZ + "declare -- z=\"2\"\ndeclare -x x=\"5\"\n",
		},
		{
			"a caller's self reference",
			"x=5; f() { local -n z=x; export z=1; }; g() { local -n x=x; f; }; g; declare -p z x",
			depthXPair + depthDZ + depthCZ + "declare -- z=\"1\"\ndeclare -x x=\"5\"\n",
		},
		{
			"past a caller's local",
			"x=5; h() { local x=H; f; declare -p x; }; f() { local -n x=x; local -n z=x; export z; }; h; declare -p x",
			depthXPair + depthCZ + "declare -- x=\"H\"\ndeclare -x x=\"5\"\n",
		},
		{
			"a child of the call is handed it", depthIn + "export z; env | grep ^x=; }; f",
			depthXPair + depthCZ + "x=5\n",
		},
	})
}

// A write through a chain to a self reference, which says the depth warning,
// lands on the shell's own cell of the name written, past every call that
// shadowed it, and leaves the reference aimed where it was. **The name
// written decides where the value goes**, not the self reference the chain
// reaches: x is 5 afterwards in every row. Before this the value landed
// nowhere and z was not found after the call.
func TestAWriteThroughAChainToASelfReferenceLandsOnTheShellsOwnCell(t *testing.T) {
	t.Parallel()
	const (
		out = "; }; f; declare -p z x"
		x5  = "declare -- x=\"5\"\n"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{
			"an assignment", depthIn + "z=7; declare -p z" + out,
			depthXPair + depthDZ + "declare -n z=\"x\"\ndeclare -- z=\"7\"\n" + x5,
		},
		{"read", depthIn + "read z <<< 7" + out, depthXPair + depthDZ + "declare -- z=\"7\"\n" + x5},
		{"printf -v", depthIn + "printf -v z 7" + out, depthXPair + depthDZ + "declare -- z=\"7\"\n" + x5},
		{"a for loop", depthIn + "for z in 7; do :; done" + out, depthXPair + depthDZ + "declare -- z=\"7\"\n" + x5},
		{"let", depthIn + "let z=7" + out, depthXPair + depthCZ + depthDZ + "declare -- z=\"7\"\n" + x5},
		{
			"an append joins the shell's value", "z=G; " + depthIn + "z+=1" + out,
			depthXPair + depthDZ + "declare -- z=\"G1\"\n" + x5,
		},
		{
			"the shell's letters decide an append", "declare -i z=2; " + depthIn + "z+=5" + out,
			depthXPair + depthDZ + "declare -i z=\"7\"\n" + x5,
		},
		{
			"the shell's letters stay", "export z=E; " + depthIn + "z=7" + out,
			depthXPair + depthDZ + "declare -x z=\"7\"\n" + x5,
		},
		{
			"set -a marks it", depthIn + "set -a; z=7; set +a" + out,
			depthXPair + depthDZ + "declare -x z=\"7\"\n" + x5,
		},
		{
			"past a caller's local",
			depthIn + "z=7; }; h() { local z=H; f; declare -p z; }; h; declare -p z x",
			depthXPair + depthDZ + "declare -- z=\"H\"\ndeclare -- z=\"7\"\n" + x5,
		},
		{
			"with no cell behind the self reference", "f() { local -n x=x; local -n z=x; z=7; }; f; declare -p z",
			depthXPair + depthDZ + "declare -- z=\"7\"\n",
		},
	})
}
