// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// An assignment prefix to one of bash's produced parameters is a plain
// exported cell for the length of the command: the command sees the value it
// was given, nothing is seeded, and the parameter is producing again
// afterwards — with RANDOM's generator one draw further on, whatever the
// command and however many entries name it. The prefix decides, not the
// command: a builtin, a function, `eval` and a program all answer alike.
//
// Measured 2026-12-27 on bash 5.3.20 and 3.2.57, `-c`, three runs a row,
// identical every run; seed 7 draws 19344 26956 7409 in both (#7851). The
// two-entry row `RANDOM=3 RANDOM=4 true` costs one draw in 5.3.20 and two in
// 3.2.57, and is graded by the program route only, where both agree.
func TestAPrefixToAProducedParameterIsPlain(t *testing.T) {
	const seed = `RANDOM=7; a=$RANDOM; b=$RANDOM; c=$RANDOM; RANDOM=7; `
	for _, c := range []struct{ name, src, want string }{
		{"builtin costs one draw", seed + `RANDOM=3 true; echo $RANDOM`, "26956\n"},
		{"two commands cost two", seed + `RANDOM=3 true; RANDOM=3 true; echo $RANDOM`, "7409\n"},
		{"another entry costs nothing", seed + `RANDOM=3 x=1 true; echo $RANDOM`, "26956\n"},
		{"program costs one draw", seed + `RANDOM=3 /usr/bin/true; echo $RANDOM`, "26956\n"},
		{"two entries on a program", seed + `RANDOM=3 RANDOM=4 /usr/bin/true; echo $RANDOM`, "26956\n"},
		{
			"function sees a plain exported cell",
			seed + `f(){ echo in=$RANDOM $RANDOM; declare -p RANDOM; }; RANDOM=3 f; echo $RANDOM`,
			"in=3 3\ndeclare -x RANDOM=\"3\"\n26956\n",
		},
		{
			"an assignment inside is plain too",
			`f(){ RANDOM=9; echo in=$RANDOM; }; RANDOM=3 f; RANDOM=7; echo out=$RANDOM`,
			"in=9\nout=19344\n",
		},
		{"eval reads the value", `RANDOM=3 eval 'echo $RANDOM $RANDOM'`, "3 3\n"},
		{"the child is handed it", `RANDOM=3 /usr/bin/printenv RANDOM`, "3\n"},
		{
			"a later entry reads it, one draw in all",
			seed + `RANDOM=3 x=$RANDOM /usr/bin/printenv x; echo $RANDOM`,
			"3\n26956\n",
		},
		{"SECONDS does not count", `f(){ /bin/sleep 1; echo $SECONDS; }; SECONDS=100 f`, "100\n"},
		{"SECONDS reaches a child", `SECONDS=50 /usr/bin/printenv SECONDS`, "50\n"},
		{"LINENO", `f(){ echo $LINENO; }; LINENO=100 f`, "100\n"},
		{"SRANDOM", `f(){ echo $SRANDOM $SRANDOM; }; SRANDOM=5 f`, "5 5\n"},
		{"BASHPID", `f(){ echo $BASHPID; }; BASHPID=77 f`, "77\n"},
		{"EPOCHSECONDS", `f(){ declare -p EPOCHSECONDS; }; EPOCHSECONDS=5 f`, "declare -x EPOCHSECONDS=\"5\"\n"},
		// Controls: a plain assignment still seeds, and under posix mode a
		// prefix to a special builtin is kept, so it seeds as well.
		{"a plain assignment seeds", seed + `echo $RANDOM`, "19344\n"},
		{"posix mode keeps the prefix", `set -o posix; RANDOM=7; a=$RANDOM; RANDOM=7; RANDOM=3 eval :; echo $RANDOM`, "17653\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, st := runBash(t, t.TempDir(), c.src)
			if out != c.want || st != 0 {
				t.Errorf("%s\n got %q (status %d)\nwant %q", c.src, out, st, c.want)
			}
		})
	}
}
