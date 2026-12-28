// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"bytes"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestEveryReadOptionPathFills walks the paths a `read` takes through the
// builtin in this dialect — each option letter, the stream it reads, how the
// line is split and what end it reached — and reads back what each left in its
// names and its status.
//
// It exists for #7907, so that the builtin can be split into its steps with a
// row standing on each one; the letters here are the ones this dialect answers
// differently from bash: -A clearing the names after the array, -n keeping its
// blanks, -N dropping a short read, -p as the coprocess, and the
// `name?prompt` operand.
//
// Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`) under `env -i
// PATH=/usr/bin:/bin`, invoked as `ksh -c` with argv[0] `ksh`, one line per
// row.
func TestEveryReadOptionPathFills(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, out, errs string }{
		{"-r keeps the backslashes", `read -r x y <<< 'a\b c\d e'; print -r -- "[$x][$y] st=$?"`, `[a\b][c\d e] st=0`, ""},
		{"a backslash escapes", `read x y <<< 'a\ b\\c d'; print -r -- "[$x][$y] st=$?"`, `[a b\c][d] st=0`, ""},
		{"a backslash-newline joins", `printf 'a\\\nb c\n' | { read x y; print -r -- "[$x][$y] st=$?"; }`, `[ab][c] st=0`, ""},
		{"-d", `read -d : x <<< 'ab cd:ef'; echo "[$x] st=$?"`, `[ab cd] st=0`, ""},
		{"-n", `read -n 2 x <<< 'abcd'; echo "[$x] st=$?"`, `[ab] st=0`, ""},
		{"-n keeps the blanks", `read -n 4 x <<< '  pq'; echo "[$x] st=$?"`, `[  pq] st=0`, ""},
		{"-N", `read -N 3 x y <<< 'a b c'; echo "[$x][$y] st=$?"`, `[a b][] st=0`, ""},
		{"-N short at the end", `printf 'ab' | { read -N 4 x; echo "[$x] st=$?"; }`, `[] st=1`, ""},
		{"-t with the line there", `read -t 1 x y <<< 'ab cd'; echo "[$x][$y] st=$?"`, `[ab][cd] st=0`, ""},
		{"-u", `exec 3<<< 'p q'; read -u 3 x y; echo "[$x][$y] st=$?"`, `[p][q] st=0`, ""},
		{"-u on a closed descriptor", `read -u 7 x; echo "st=$?"`, `st=1`, "ksh: read: bad file unit number [Bad file descriptor]"},
		{"-A", `read -A arr <<< ' p  q r '; echo "${#arr[@]} [${arr[0]}][${arr[2]}] st=$?"`, `3 [p][r] st=0`, ""},
		{"-A clears the names after it", `b=keep; read -A arr b <<< 'p q'; echo "[${arr[*]}] [$b] st=$?"`, `[p q] [] st=0`, ""},
		{"-A into an element", `read -A 'A[0]' <<< 'x y'; echo "[${A[*]}] st=$?"`, `[x y] st=0`, ""},
		{"-A with no name fills REPLY", `read -A <<< 'p q'; echo "[$REPLY] st=$?"`, `[p q] st=0`, ""},
		{"the prompt operand", `read 'v?P: ' <<< 'val'; echo "[$v] st=$?"`, `[val] st=0`, ""},
		{"-p with no coprocess", `read -p x; echo "st=$?"`, `st=1`, "ksh: read: no query process"},
		{"-s", `read -s x <<< 'secret'; echo "[$x] st=$?"`, `[secret] st=0`, ""},
		{"IFS splits", `IFS=: read -r a b <<< 'x:y:z'; echo "[$a][$b] st=$?"`, `[x][y:z] st=0`, ""},
		{"IFS with a trailing separator", `IFS=: read -r a b <<< 'x:y:'; echo "[$a][$b] st=$?"`, `[x][y] st=0`, ""},
		{"the last name takes the remainder", `read -r a b <<< '  x  y  z  '; echo "[$a][$b] st=$?"`, `[x][y  z] st=0`, ""},
		{"fewer fields than names", `x=keep; read -r a x <<< 'one'; echo "[$a][$x] st=$?"`, `[one][] st=0`, ""},
		{"the end with a partial line", `printf 'abc' | { read x; echo "[$x] st=$?"; }`, `[abc] st=1`, ""},
		{"the end with nothing", `x=keep; read x < /dev/null; echo "[$x] st=$?"`, `[] st=1`, ""},
		{"a bare read trims REPLY", `read <<< '  hi  '; echo "[$REPLY] st=$?"`, `[hi] st=0`, ""},
		{"a bad first name", `read 1bad <<< 'x'; echo "st=$?"`, `st=1`, "ksh: read: 1bad: invalid variable name"},
		{"a bad later name", `read a 1bad c <<< 'X Y Z'; echo "[$a][$c] st=$?"`, `[X][] st=1`, "ksh: read: 1bad: invalid variable name"},
		{"a readonly name", `readonly ro; read ro <<< 'x'; echo "st=$?"`, `st=1`, "ksh: read: warning: ro: is read only"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			driver.MainArgs(kshShell(&out, &errs), []string{"ksh", "-c", c.src})
			if want := readRowLine(c.out); out.String() != want {
				t.Errorf("out %q, want %q", out.String(), want)
			}
			if want := readRowLine(c.errs); errs.String() != want {
				t.Errorf("errs %q, want %q", errs.String(), want)
			}
		})
	}
}

// readRowLine is a row's text with its closing newline, or nothing.
func readRowLine(s string) string {
	if s == "" {
		return ""
	}
	return s + "\n"
}
