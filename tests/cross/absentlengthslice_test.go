// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A length of a name with no value, and a slice of an array with no elements,
// read nothing in bash: the subscript, the offset and the length are never
// evaluated, so their side effects never happen and their refusals are never
// said. ksh93 evaluates all of them.
//
// Measured 2026-12-01 under `-c`, bash 5.3.20 and ksh93u+ (#7195):
//
//	program                               bash   ksh93
//	i=0; : ${#x[i++]}; echo $i            0      1
//	x=(); i=0; : ${#x[i++]}; echo $i      1      1
//	x=(a); i=0; : ${#x[i++]}; echo $i     1      1
//	i=0; : ${x[@]:i++}; echo $i           0      1
//	x=(); i=0; : ${x[@]:i++}; echo $i     0      1
//	i=0; : ${x[@]:0:i++}; echo $i         0      1
//	x=(a b); i=0; : ${x[@]:i++}; echo $i  1      1
//	set --; i=0; : ${@:i++}; echo $i      1      1
//
// The rows a value or an element reaches, and the positional list, are the
// controls: they read their operands in both shells.
func TestAnAbsentLengthOrEmptySliceReadsNothing(t *testing.T) {
	for _, tc := range []struct{ src, bash, ksh string }{
		{`i=0; : ${#x[i++]}; echo $i`, "0\n", "1\n"},
		{`x=(); i=0; : ${#x[i++]}; echo $i`, "1\n", "1\n"},
		{`x=(a); i=0; : ${#x[i++]}; echo $i`, "1\n", "1\n"},
		{`i=0; : ${x[@]:i++}; echo $i`, "0\n", "1\n"},
		{`x=(); i=0; : ${x[@]:i++}; echo $i`, "0\n", "1\n"},
		{`i=0; : ${x[@]:0:i++}; echo $i`, "0\n", "1\n"},
		{`x=(a b); i=0; : ${x[@]:i++}; echo $i`, "1\n", "1\n"},
		{`set --; i=0; : ${@:i++}; echo $i`, "1\n", "1\n"},
	} {
		for name, want := range map[string]string{"bash": tc.bash, "ksh": tc.ksh} {
			t.Run(name+"/"+tc.src, func(t *testing.T) {
				out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
				if err != nil {
					t.Fatal(err)
				}
				if out != want {
					t.Errorf("%s answered %q, want %q", tc.src, out, want)
				}
			})
		}
	}
}

// The refusal an unread operand would have said is not said.
func TestAnAbsentLengthOrEmptySliceSaysNothing(t *testing.T) {
	for _, src := range []string{`: ${#x[1/0]}; echo st=$?`, `x=(); : ${x[@]:1/0}; echo st=$?`} {
		out, _, err := presets["bash"].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if err != nil {
			t.Fatal(err)
		}
		if out != "st=0\n" {
			t.Errorf("%s answered %q, want st=0", src, out)
		}
	}
}
