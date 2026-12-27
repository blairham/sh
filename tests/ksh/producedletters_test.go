// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"regexp"
	"testing"
)

// A script's own letters reach a produced parameter: a float letter's places
// and format are what SECONDS is written and listed in, and a type letter
// other than the stated one — or the stated one taken off — ends the
// producer, leaving an ordinary variable holding the reading it gave at that
// moment through the new letters (#6854). See
// Semantics.RetypingEndsAProducedParameter.
//
// Measured 2026-10-27 on ksh93u+ 2012-08-01 under `-c`. The rows are
// patterns: a clock's fraction and a drawn RANDOM are not values to compare,
// and a row that must not tick reads the name twice instead of sleeping.
func TestAScriptsLettersReachAProducedParameter(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`typeset -F 5 SECONDS; echo ${#SECONDS}; typeset -p SECONDS`, "7\ntypeset -F 5 SECONDS=0\\.\\d{5}\n"},
		{`typeset -F 5 SECONDS; SECONDS=1; echo ${SECONDS%.*}; echo ${#SECONDS}`, "1\n7\n"},
		{`typeset -F 1 SECONDS; echo $SECONDS; typeset -F 3 SECONDS; echo $SECONDS`, "0\\.\\d\n0\\.\\d{3}\n"},
		{`typeset -F SECONDS; echo ${#SECONDS}`, "12\n"},
		{`typeset -F 5 SECONDS; a=$SECONDS; b=$SECONDS; typeset -F 2 SECONDS; typeset -p SECONDS`, "typeset -F 2 SECONDS=0\\.\\d{2}\n"},
		// The stated three places are read first, so the listing never has
		// more than three: a raw clock in `-E 2` would list `0.00042`. How
		// many milliseconds a slow runner has spent by then is not the row.
		{`typeset -E 2 SECONDS; typeset -p SECONDS; SECONDS=1.23456; echo $SECONDS`, "typeset -E 2 SECONDS=0(\\.\\d{1,3})?\n1.2\n"},
		{`typeset +F SECONDS; a=$SECONDS; b=$SECONDS; [ "$a" = "$b" ] && echo frozen; SECONDS=3; echo "[$SECONDS]"`, "frozen\n\\[3\\]\n"},
		{`typeset -i SECONDS; typeset -p SECONDS; echo "[$SECONDS]"`, "typeset -i SECONDS=0\n\\[0\\]\n"},
		{`typeset -i16 SECONDS; typeset +i SECONDS; typeset -p SECONDS; SECONDS=5; echo "[$SECONDS]"`, "SECONDS=16#0\n\\[5\\]\n"},
		{`typeset +i RANDOM; a=$RANDOM; b=$RANDOM; [ "$a" = "$b" ] && echo frozen; RANDOM=7; echo $RANDOM; typeset -p RANDOM`, "frozen\n7\nRANDOM=7\n"},
		{`typeset -i8 RANDOM; typeset +i RANDOM; typeset -p RANDOM`, "RANDOM=\\d+\n"},
		{`typeset -u RANDOM; a=$RANDOM; b=$RANDOM; [ "$a" = "$b" ] && echo frozen; typeset -p RANDOM`, "frozen\ntypeset -u RANDOM=\\d+\n"},
		{"typeset +i LINENO\ntypeset -p LINENO\necho $LINENO\necho $LINENO", "LINENO=1\n1\n1\n"},
		{`typeset -F 5 SECONDS; function f { typeset -p SECONDS; }; SECONDS=1 f; typeset -p SECONDS`, "typeset -x -F 3 SECONDS=1\\.\\d{3}\ntypeset -F 5 SECONDS=0\\.\\d{5}\n"},
		{`typeset -i SECONDS; function f { typeset -p SECONDS; }; SECONDS=5 f; typeset -p SECONDS`, "typeset -x SECONDS=5\ntypeset -i SECONDS=0\n"},
		// The controls: the stated letter's own base keeps RANDOM drawing,
		// a letter that is not a type moves nothing, and the shapes nobody
		// declared are the stated ones.
		{`typeset -i16 RANDOM; a=$RANDOM; b=$RANDOM; [ "$a" != "$b" ] && echo drawing; typeset -p RANDOM`, "drawing\ntypeset -i 16 RANDOM=\\d+\n"},
		{`typeset -x SECONDS; typeset -p SECONDS`, "typeset -x -F 3 SECONDS=0\\.\\d{3}\n"},
		{`typeset -p SECONDS; typeset -p LINENO`, "typeset -F 3 SECONDS=0\\.\\d{3}\ntypeset -i LINENO=1\n"},
	} {
		out, _ := runKsh(t, t.TempDir(), tc.src)
		if !regexp.MustCompile("^" + tc.want + "$").MatchString(out) {
			t.Errorf("%s\n got %q\nwant %q", tc.src, out, tc.want)
		}
	}
}

// A value on the declaration that ends RANDOM is heard by the producer first,
// as an assignment would be, so it seeds the generator and the name ends up
// holding the first draw after that seed, through the new letters — not the
// value itself. An assignment after the declaration reaches the ordinary
// variable the declaration left and is stored (#7810).
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01 under `-c`, where each first row
// reads `13479.0000000000` twice, `13479` being the draw `RANDOM=100` gives.
// The rows compare against that draw in the same shell rather than against
// the number.
func TestADeclarationValueSeedsTheRandomItEnds(t *testing.T) {
	const seed = `RANDOM=100; s=$RANDOM; `
	for _, tc := range []struct{ src, want string }{
		{seed + `typeset -F RANDOM=100; a=$RANDOM; b=$RANDOM; [ "$a" = "$s.0000000000" ] && [ "$a" = "$b" ] && echo seeded`, "seeded\n"},
		{seed + `typeset -F 2 RANDOM=100; [ "$RANDOM" = "$s.00" ] && echo seeded`, "seeded\n"},
		{seed + `typeset -E RANDOM=100; a=$RANDOM; b=$RANDOM; [ "$a" = "$s" ] && [ "$a" = "$b" ] && echo seeded`, "seeded\n"},
		{seed + `typeset -u RANDOM=100; [ "$RANDOM" = "$s" ] && echo seeded`, "seeded\n"},
		{seed + `typeset +i RANDOM=100; [ "$RANDOM" = "$s" ] && echo seeded`, "seeded\n"},
		{seed + `typeset -F RANDOM=100.7; [ "$RANDOM" = "$s.0000000000" ] && echo seeded`, "seeded\n"},
		{`RANDOM=100; s=$RANDOM; typeset -F RANDOM=100; [ "$(typeset -p RANDOM)" = "typeset -F RANDOM=$s.0000000000" ] && echo listed`, "listed\n"},
		// The controls: an assignment after the declaration is stored, the
		// stated letter keeps the producer and so keeps drawing, and a fresh
		// local's value is the call's own.
		{`typeset -F RANDOM; RANDOM=100; echo $RANDOM $RANDOM`, "100.0000000000 100.0000000000\n"},
		{`typeset -F RANDOM=100; RANDOM=5; echo $RANDOM`, "5.0000000000\n"},
		{seed + `t=$RANDOM; typeset -i RANDOM=100; a=$RANDOM; b=$RANDOM; [ "$a $b" = "$s $t" ] && echo drawing`, "drawing\n"},
		{`function f { typeset -F RANDOM=100; echo $RANDOM; }; f`, "100.0000000000\n"},
	} {
		out, _ := runKsh(t, t.TempDir(), tc.src)
		if out != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, out, tc.want)
		}
	}
}

// A `function` body's own declaration of RANDOM is an ordinary local: it
// holds its value, draws nothing, and leaves the shell's RANDOM producing
// from where it was after the call — on every route, the float one
// included. SECONDS is the control: its local goes on producing (#7829).
//
// Measured 2026-12-27 on ksh93u+ 2012-08-01 under `-c`, five runs a row. The
// "kept" rows compare against a draw from the same seed in the same shell.
func TestAFunctionsOwnRandomIsAnOrdinaryLocal(t *testing.T) {
	const kept = `RANDOM=7; s=$RANDOM; RANDOM=7; `
	const check = `; [ "$RANDOM" = "$s" ] && echo kept`
	for _, tc := range []struct{ src, want string }{
		{`function f { typeset RANDOM=100; echo $RANDOM $RANDOM; RANDOM=5; echo $RANDOM; }; f`, "100 100\n5\n"},
		{`function f { typeset RANDOM=100; typeset -p RANDOM; }; f`, "RANDOM=100\n"},
		{`function f { typeset -i RANDOM=100; typeset -p RANDOM; }; f`, "typeset -i RANDOM=100\n"},
		{`function f { typeset -F RANDOM=100; echo $RANDOM; }; f; [ -n "$RANDOM" ] && echo drawing`, "100.0000000000\ndrawing\n"},
		{`function f { typeset -F RANDOM; echo "[$RANDOM]"; }; f; [ -n "$RANDOM" ] && echo drawing`, "[]\ndrawing\n"},
		{kept + `function f { typeset RANDOM=100; }; f` + check, "kept\n"},
		{kept + `function f { typeset -F RANDOM=1; }; f` + check, "kept\n"},
		{kept + `function f { typeset -u RANDOM=1; unset RANDOM; }; f` + check, "kept\n"},
		// The controls: a POSIX-form body makes no local, so the value
		// seeds.
		{`RANDOM=100; s=$RANDOM; f() { typeset RANDOM=100; [ "$RANDOM" = "$s" ] && echo seeded; }; f`, "seeded\n"},
		// And SECONDS's local still lists as the shell's own, with
		// its places, where a plain local would list as `SECONDS=5`.
		{`function f { typeset SECONDS=5; l=$(typeset -p SECONDS); echo "${l%.*}"; }; f`, "typeset -F 3 SECONDS=5\n"},
	} {
		out, _ := runKsh(t, t.TempDir(), tc.src)
		if out != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, out, tc.want)
		}
	}
}
