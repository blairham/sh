// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// Every row in this file is a script run from -c in a directory of its own on
// 2026-12-26 against bash 5.3.20, ksh93u+ 2012-08-01 and, where countedReadRow
// runs it, BusyBox ash 1.37.0 in the pinned alpine image; the wanted output is
// what that shell printed, five runs a row, every run alike (#7216).

// fourLines is the file most rows read.
const fourLines = `printf 'abcdef\nxyz\nqrs\ntuv\n' >f; exec 3<f; `

// TestACountedReadThatStopsOnItsCountTurnsTheNextNewlineIntoANul: a `read -n`
// of a regular file that stops on its count turns the next newline ksh93
// holds of the file into a NUL, which a line read drops, joining two lines.
// bash and BusyBox ash leave it. A program, a `sleep` and a copy of the
// descriptor let go of what ksh93 holds; a builtin and a subshell do not, and
// a pipe is never held. See
// interp.Semantics.CountedReadStopTurnsTheNextNewlineIntoANul.
func TestACountedReadThatStopsOnItsCountTurnsTheNextNewlineIntoANul(t *testing.T) {
	for _, tc := range []countedReadRow{
		{
			"the next two lines join",
			fourLines + `read -r -n 4 -u3 a; read -r -u3 m; read -r -u3 n; echo "$a|$m|$n"`,
			"abcd|ef|xyz\n",
			"abcd|efxyz|qrs\n",
		},
		{
			"each stop takes the next newline",
			fourLines + `read -r -n 2 -u3 a; read -r -n 2 -u3 b; read -r -u3 m; echo "$m"`,
			"ef\n",
			"efxyzqrs\n",
		},
		{
			"a counted read meets the NUL",
			fourLines + `read -r -n 4 -u3 a; read -r -n 9 -u3 k; read -r -u3 m; echo "[$k]$m"`,
			"[ef]xyz\n",
			"[ef]qrs\n",
		},
		{
			"a stop on the newline plants nothing",
			`printf 'ab\ncd\n' >f; exec 3<f; read -r -n 3 -u3 a; read -r -u3 m; echo "$a|$m"`,
			"ab|cd\n",
			"ab|cd\n",
		},
		{
			"a builtin keeps it",
			fourLines + `read -r -n 2 -u3 a; : >/dev/null; read -r -u3 m; echo "$m"`,
			"cdef\n",
			"cdefxyz\n",
		},
		{
			"a subshell reads it",
			fourLines + `read -r -n 2 -u3 a; (read -r -u3 m; echo "in $m"); read -r -u3 m; echo "$m"`,
			"in cdef\nxyz\n",
			"in cdefxyz\nqrs\n",
		},
		{
			"a program lets go",
			fourLines + `read -r -n 2 -u3 a; env >/dev/null; read -r -u3 m; echo "$m"`,
			"cdef\n",
			"cdef\n",
		},
		{
			"sleep lets go",
			fourLines + `read -r -n 2 -u3 a; sleep 0; read -r -u3 m; echo "$m"`,
			"cdef\n",
			"cdef\n",
		},
		{
			"a copy of the descriptor lets go",
			fourLines + `read -r -n 2 -u3 a; : <&3; read -r -u3 m; echo "$m"`,
			"cdef\n",
			"cdef\n",
		},
		{
			"a copy of another descriptor keeps it",
			fourLines + `read -r -n 2 -u3 a; : <&0; read -r -u3 m; echo "$m"`,
			"cdef\n",
			"cdefxyz\n",
		},
		{
			"a pipe is not held",
			`printf 'abcdef\nxyz\n' | { read -r -n 4 a; read -r m; echo "$m"; }`,
			"ef\n",
			"ef\n",
		},
	} {
		tc.run(t)
	}
}

// bashKshRow is a row BusyBox ash is left out of: it has no `read -N`, and it
// drops a NUL a count takes, an answer neither axis gives.
type bashKshRow struct{ name, src, bash, ksh string }

func (tc bashKshRow) run(t *testing.T) {
	t.Helper()
	for _, d := range []string{"bash", "ksh"} {
		want := tc.bash
		if d == "ksh" {
			want = tc.ksh
		}
		t.Run(d+"/"+tc.name, func(t *testing.T) {
			t.Parallel()
			out, st, err := presets[d].Combined(t, dialecttest.Base{
				Dir: t.TempDir(), Env: []string{"PATH=/usr/bin:/bin"},
			}, tc.src)
			if err != nil || st != 0 || out != want {
				t.Errorf("got %q (status %d, err %v), want %q", out, st, err, want)
			}
		})
	}
}

// TestACountedReadEndsItsValueAtANul: a NUL a `read -n` or `read -N` takes is
// counted and ends the value in ksh93 — `-n` keeps what came before it and
// reads on, `-N` keeps nothing — where bash drops it uncounted. See
// interp.Semantics.CountedReadEndsItsValueAtANul.
func TestACountedReadEndsItsValueAtANul(t *testing.T) {
	const nul = `printf 'ef\000xyz\nqrs\n' >z; exec 3<z; `
	for _, tc := range []bashKshRow{
		{
			"-n stops on its count",
			nul + `read -r -n 3 -u3 m; read -r -u3 n; echo "$m|$n"`,
			"efx|yz\n",
			"ef|xyzqrs\n",
		},
		{
			"-n stops on the newline",
			nul + `read -r -n 9 -u3 m; read -r -u3 n; echo "$m|$n"`,
			"efxyz|qrs\n",
			"ef|qrs\n",
		},
		{
			"-N keeps nothing",
			nul + `read -r -N 5 -u3 m; read -r -u3 n; echo "[$m]$n"`,
			"[efxyz]\n",
			"[]z\n",
		},
		{
			"-N short of the NUL",
			nul + `read -r -N 2 -u3 m; read -r -u3 n; echo "[$m]$n"`,
			"[ef]xyz\n",
			"[ef]xyz\n",
		},
		{
			"a line read drops it",
			nul + `read -r -u3 m; echo "$m"`,
			"efxyz\n",
			"efxyz\n",
		},
		{
			"-N meets a planted NUL",
			fourLines + `read -r -n 4 -u3 a; read -r -N 5 -u3 k; read -r -u3 m; echo "[$k]$m"`,
			"[ef\nxy]z\n",
			"[]z\n",
		},
	} {
		tc.run(t)
	}
}

// TestTheNewlineACountedReadTurnsIsInTheBlockKsh93Holds: the newline must lie
// in the 64 KiB block ksh93 read last, counted from where it first read the
// file. Each row prints the length of the line read after a `read -n 4`, which
// takes the next line with it where the newline was turned. See
// interp.Semantics.CountedReadStopTurnsTheNextNewlineIntoANul.
func TestTheNewlineACountedReadTurnsIsInTheBlockKsh93Holds(t *testing.T) {
	for _, tc := range []bashKshRow{
		{
			"the last byte of the first block",
			`printf 'abcd%065531d\nxyz\n' 0 >f; exec 3<f; read -r -n 4 -u3 a; read -r -u3 m; echo ${#m}`,
			"65531\n",
			"65534\n",
		},
		{
			"the first byte of the next",
			`printf 'abcd%065532d\nxyz\n' 0 >f; exec 3<f; read -r -n 4 -u3 a; read -r -u3 m; echo ${#m}`,
			"65532\n",
			"65532\n",
		},
		{
			"a read in the first block, a newline in the second",
			`printf '%059999d\n%09999d\nxyz\n' 0 0 >f; exec 3<f; read -r -u3 x; read -r -n 4 -u3 a; read -r -u3 m; echo ${#m}`,
			"9995\n",
			"9995\n",
		},
		{
			"a read and a newline in the second",
			`printf '%069999d\n%09999d\nxyz\n' 0 0 >f; exec 3<f; read -r -u3 x; read -r -n 4 -u3 a; read -r -u3 m; echo ${#m}`,
			"9995\n",
			"9998\n",
		},
	} {
		tc.run(t)
	}
}
