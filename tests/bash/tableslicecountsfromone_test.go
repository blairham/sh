// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestATableSliceCountsItsWordsFromOne holds where a slice of a whole table
// starts and how much a length of 0 takes: the words count from one, so
// offset 1 starts at the first as 0 does, a negative offset one before the
// first starts at the first, and a length of 0 takes one word. An indexed
// array counts from zero. A table lists its words in an order no script can
// ask for, so the rows of more than one key count fields rather than read
// them. See interp.Semantics.TableSliceCountsFromOne (#7982).
//
// Measured 2026-12-28 on GNU bash 5.3.20, `-c`, five runs a row with every
// run identical.
func TestATableSliceCountsItsWordsFromOne(t *testing.T) {
	t.Parallel()
	const one = `declare -A x=([k]=ab); `
	const three = `declare -A m=([a]=1 [b]=2 [c]=3); `
	rows := []struct{ name, src, want string }{
		{"offsets", one + `echo "[${x[@]:0}] [${x[@]:1}] [${x[@]:2}]"`, "[ab] [ab] []\n"},
		{"negative offsets", one + `echo "[${x[@]: -1}] [${x[@]: -2}] [${x[@]: -3}]"`, "[ab] [ab] []\n"},
		{
			"a length of 0",
			one + `echo "[${x[@]:0:0}] [${x[@]:1:0}] [${x[@]:1:1}] [${x[@]:2:0}] [${x[@]: -2:0}]"`,
			"[ab] [ab] [ab] [] [ab]\n",
		},
		{"joined", one + `echo "[${x[*]:1}] [${x[*]:1:0}]"`, "[ab] [ab]\n"},
		{"through a reference", one + `declare -n r=x; echo "[${r[@]:1}]"`, "[ab]\n"},
		{"a call's own table", `f(){ local -A t=([k]=ab); echo "[${t[@]:1}]"; }; f`, "[ab]\n"},
		{"two keys", `declare -A y=([k]=ab [0]=); echo "[${y[@]:1}] [${y[@]:2}]"`, "[ ab] [ab]\n"},
		{
			"three keys by offset",
			three + `for o in 0 1 2 3 4 -1 -3 -4 -5; do set -- "${m[@]:o}"; printf '%s:%s ' "$o" "$#"; done; echo`,
			"0:3 1:3 2:2 3:1 4:0 -1:1 -3:3 -4:3 -5:0 \n",
		},
		{
			"three keys by length",
			three + `set -- "${m[@]:0:0}"; echo $#; set -- "${m[@]:3:0}"; echo $#; ` +
				`set -- "${m[@]:1:2}"; echo $#; set -- "${m[@]:2:5}"; echo $#`,
			"1\n1\n2\n2\n",
		},
		{
			"an indexed array counts from zero",
			`a=(p q r); echo "[${a[@]:1}] [${a[@]:0:0}] [${a[@]: -4}]"`,
			"[q r] [] []\n",
		},
		{"an empty table", `declare -A e=(); echo "[${e[@]:1}] [${e[@]:0:0}] [${e[@]: -1}]"`, "[] [] []\n"},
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
