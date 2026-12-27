// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// A function's own `local` of a produced scalar is an ordinary local, for
// every one of them: it holds its value, lists without the producer's
// letters, and leaves the shell's parameter producing after the call. A
// RANDOM local costs the generator four draws, whatever it is given (#7838).
//
// Measured 2026-12-27 on bash 5.3.20 under `-c`, five runs a row. The draw
// rows compare against draws from the same seed in the same shell.
func TestALocalOfAProducedParameterIsAnOrdinaryLocal(t *testing.T) {
	dir := t.TempDir()
	type row struct{ src, want string }
	rows := make([]row, 0, 17)
	for _, name := range []string{
		"RANDOM", "SECONDS", "LINENO", "BASHPID", "SRANDOM", "HISTCMD",
		"EPOCHSECONDS", "EPOCHREALTIME", "BASH_COMMAND",
	} {
		rows = append(rows, row{
			`f() { local ` + name + `=100; echo $` + name + ` $` + name + `; declare -p ` + name + `; }; f`,
			"100 100\ndeclare -- " + name + "=\"100\"\n",
		})
	}
	// The draw-th value from seed 7, in the same shell.
	const nth = `RANDOM=7; for i in 1 2 3 4 5 6 7 8 9; do d[i]=$RANDOM; done; RANDOM=7; `
	rows = append(rows,
		row{`f() { local -i RANDOM=7; declare -p RANDOM; }; f`, "declare -i RANDOM=\"7\"\n"},
		row{`f() { local RANDOM; echo "[$RANDOM]"; RANDOM=5; echo $RANDOM; }; f`, "[]\n5\n"},
		row{nth + `f() { local RANDOM=100; }; f; [ $RANDOM = ${d[5]} ] && echo fifth`, "fifth\n"},
		row{nth + `f() { local RANDOM; }; f; [ $RANDOM = ${d[5]} ] && echo fifth`, "fifth\n"},
		row{nth + `f() { local RANDOM=1; local RANDOM=2; }; f; [ $RANDOM = ${d[5]} ] && echo fifth`, "fifth\n"},
		row{nth + `f() { local RANDOM; }; f; f; [ $RANDOM = ${d[9]} ] && echo ninth`, "ninth\n"},
		// The controls: a local of another name draws nothing, and the
		// local of LINENO leaves the line counting after the call.
		row{nth + `f() { local x; }; f; [ $RANDOM = ${d[1]} ] && echo first`, "first\n"},
		row{`f() { local LINENO=50; }; f; echo $LINENO`, "1\n"},
	)
	for _, c := range rows {
		out, _ := runBash(t, dir, c.src)
		if out != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
