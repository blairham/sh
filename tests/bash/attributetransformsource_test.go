// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestTheTransformsThatDescribeANameDescribeTheCellAReferenceIsAimedAt holds
// which cell @a, @A, @K and @k describe, and what a name holding no value
// answers over every element. A reference's target decides, never the
// reference's own cell; and whether the name holds a value decides the field,
// not whether it has elements (#7982).
//
// Measured 2026-12-28 on GNU bash 5.3.20, `-c`, five runs a row with every
// run identical.
func TestTheTransformsThatDescribeANameDescribeTheCellAReferenceIsAimedAt(t *testing.T) {
	t.Parallel()
	rows := []struct{ name, src, want string }{
		// The target answers, at the shell's level and through a chain.
		{"an exported target", `export y=1; declare -n x=y; echo "[${x@a}]"`, "[x]\n"},
		{"an integer target over every element", `declare -i z; declare -n w=z; echo "[${w@a}] [${w[@]@a}]"`, "[i] [i]\n"},
		{"a list target", `y=(1 2); declare -n x=y; echo "[${x@a}] [${x[@]@a}] [${x[1]@a}]"`, "[a] [a a] [a]\n"},
		{"a table target", `declare -A t=([k]=v); declare -n u=t; echo "[${u@a}] [${u[@]@a}]"`, "[A] [A]\n"},
		{"a chain", `y=1; declare -n x=y; declare -n w=x; export y; echo "[${w@a}] [${w@A}]"`, "[x] [declare -x y='1']\n"},
		{"the statement names the target", `declare -ir y=1; declare -n x=y; echo "[${x@A}]"`, "[declare -ir y='1']\n"},
		{
			"the list statement names the target",
			`y=(1 2); declare -n x=y; echo "[${x[@]@A}]"`,
			`[declare -a y=([0]="1" [1]="2")]` + "\n",
		},
		{
			"the pairs are the target's",
			`declare -A t=([k]=v); declare -n u=t; echo "[${u[@]@A}] [${u[@]@K}]"`,
			`[declare -A t=([k]="v" )] [k "v" ]` + "\n",
		},
		{"an element target names no cell", `a=(p q); declare -n x="a[1]"; echo "[${x@a}] [${x@A}] [$x]"`, "[] [] [q]\n"},
		// A local reference inherits the export letter of the global it
		// shadows; that letter is the reference's own and never answers.
		{"a dangling local reference", `export x=e; h(){ declare -n x=y; echo "[${x@a}] [${x[0]@a}]"; }; h`, "[] []\n"},
		{"a dangling local reference's statement", `export x=e; h(){ declare -n x=y; echo "[${x@A}]"; }; h`, "[]\n"},
		{
			"a local reference to a valueless local",
			`export x=e; h(){ declare -n x=y; local -i y; echo "[${x@a}] [${x[@]@a}]"; }; h`,
			"[i] [i]\n",
		},
		{"a local reference to a set target", `export x=e; h(){ declare -n x=y; x=3; echo "[${x@a}]"; }; h`, "[]\n"},
		// A name holding no value answers once over every element; an empty
		// list answers with nothing.
		{
			"valueless names over every element",
			`declare -a a; declare -A b; declare -i c; export d; ` +
				`echo "[${a[@]@a}] [${b[@]@a}] [${c[@]@a}] [${d[@]@a}]"`,
			"[a] [A] [i] [x]\n",
		},
		{"a valueless list joined", `declare -a a; echo "[${a[*]@a}]"`, "[a]\n"},
		{
			"fields",
			`declare -a a; set -- "${a[@]@a}"; echo $#; set -- ${a[@]@a}; echo $#; ` +
				`declare -a e=(); set -- "${e[@]@a}"; echo $#; declare z; set -- "${z[@]@a}"; echo $#`,
			"1\n1\n0\n0\n",
		},
		{"a local that inherits the export letter", `export x=1; f(){ local x; echo "[${x[@]@a}]"; }; f`, "[x]\n"},
		// A call's valueless list is still declared one.
		{
			"a local valueless list",
			`f(){ local -a q; local -A t; echo "[${q@a}] [${t@a}] [${q[@]@a}]"; }; f`,
			"[a] [A] [a]\n",
		},
		{
			"a local valueless list's statement",
			`f(){ local -a q; set -- "${q[@]@A}"; echo $# "$@"; echo "[${q@A}]"; }; f`,
			"3 declare -a q\n[declare -a q]\n",
		},
		{"an emptied local list", `f(){ local -a q; unset q; echo "[${q@a}]"; }; f`, "[]\n"},
		{"a valueless table's statement", `declare -A h; set -- "${h[@]@A}"; echo $# "$@"`, "3 declare -A h\n"},
		{"an empty table's statement", `declare -A g=(); set -- "${g[@]@A}"; echo $# "$@"`, "3 declare -A g=()\n"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			var both bytes.Buffer
			driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", row.src, "X"})
			if both.String() != row.want {
				t.Errorf("%s\n%q, want %q", row.src, both.String(), row.want)
			}
		})
	}
}
